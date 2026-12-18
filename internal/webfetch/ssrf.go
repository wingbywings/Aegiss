package webfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// ErrBlockedPrivateAddress indicates a fetch or redirect targeted a loopback,
// private, link-local, metadata, or otherwise non-public network address.
var ErrBlockedPrivateAddress = errors.New("webfetch: private or non-public network address blocked")

// ErrSyntheticDNS indicates DNS resolved strictly to the synthetic benchmark/Fake-IP
// range (198.18.0.0/15) without AEGISS_PUBLIC_DNS_FALLBACK=google enabled.
var ErrSyntheticDNS = errors.New("webfetch: synthetic DNS (198.18.0.0/15) blocked; set AEGISS_PUBLIC_DNS_FALLBACK=google or configure a global proxy (AEGISS_GLOBAL_PROXY)")

var reservedFetchPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6Prefix = netip.MustParsePrefix("2000::/3")
var syntheticDNSPrefix = netip.MustParsePrefix("198.18.0.0/15")

func allowPrivateFetch() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AEGISS_WEBFETCH_ALLOW_PRIVATE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	if ip.Is6() && !globalIPv6Prefix.Contains(ip) {
		return false
	}
	return !slices.ContainsFunc(reservedFetchPrefixes, func(p netip.Prefix) bool { return p.Contains(ip) })
}

func isBlockedLocalHostname(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	return h == "" ||
		h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal")
}

func validateFetchURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return errors.New("url must start with http:// or https://")
	}
	if u.User != nil {
		return errors.New("url must not contain user credentials")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("url host is required")
	}
	if allowPrivateFetch() {
		return nil
	}
	if isBlockedLocalHostname(host) {
		return fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(ip) {
			return fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, ip.Unmap().String())
		}
	}
	return nil
}

// AllowPrivateFetch reports whether private/loopback fetches are permitted.
func AllowPrivateFetch() bool {
	return allowPrivateFetch()
}

// ValidatePublicURL verifies rawURL uses http(s), contains no embedded credentials,
// and does not target private/loopback addresses unless AllowPrivateFetch is true.
func ValidatePublicURL(rawURL string) error {
	return validateFetchURL(rawURL)
}

// ValidateProxyTarget checks DNS resolution when using an HTTP proxy so
// private/loopback domain names are also rejected before leaving the host.
func ValidateProxyTarget(ctx context.Context, rawURL string) error {
	return validateProxyTarget(ctx, rawURL)
}

// DialPublicContext dials only public IP addresses unless AllowPrivateFetch is true.
func DialPublicContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return dialPublicContext(ctx, network, addr)
}

// validateProxyTarget checks DNS resolution when using an HTTP proxy so
// private/loopback domain names are also rejected before leaving the host,
// while tolerating DNS lookup failure in proxy-only environments and Fake-IP
// ranges handled by an upstream proxy.
func validateProxyTarget(ctx context.Context, rawURL string) error {
	if allowPrivateFetch() {
		return nil
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err == nil {
		return nil // already checked by validateFetchURL
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", host)
	if err != nil || len(ips) == 0 {
		return nil
	}
	allSynthetic := !slices.ContainsFunc(ips, func(a netip.Addr) bool {
		return !syntheticDNSPrefix.Contains(a.Unmap())
	})
	if allSynthetic {
		return nil
	}
	for _, ip := range ips {
		if isPublicIP(ip) {
			return nil
		}
	}
	return fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
}

var (
	lookupHostIPs = func(ctx context.Context, host string) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	}
	resolveSyntheticPublicIPs = resolveGoogleDoH
	dialAddress               = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, network, addr)
	}
)

func resolveGoogleDoH(ctx context.Context, host string) ([]netip.Addr, error) {
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dctx, http.MethodGet, "https://dns.google/resolve?type=A&name="+url.QueryEscape(host), nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil, errors.New("synthetic DNS lookup failed")
	}
	var reply struct {
		Status int `json:"Status"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Status != 0 {
		return nil, errors.New("synthetic DNS returned no valid answer")
	}
	var ips []netip.Addr
	for _, a := range reply.Answer {
		if a.Type == 1 {
			if ip, err := netip.ParseAddr(strings.TrimSpace(a.Data)); err == nil && ip.Is4() {
				ips = append(ips, ip)
			}
		}
	}
	return ips, nil
}

func dialPublicContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if allowPrivateFetch() {
		return dialAddress(ctx, network, addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBlockedPrivateAddress, err)
	}
	if isBlockedLocalHostname(host) {
		return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !isPublicIP(ip) {
			if syntheticDNSPrefix.Contains(ip.Unmap()) {
				return nil, fmt.Errorf("%w (%s)", ErrSyntheticDNS, ip.Unmap().String())
			}
			return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, ip.Unmap().String())
		}
		return dialAddress(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
	}
	ips, err := lookupHostIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	allSynthetic := len(ips) > 0 && !slices.ContainsFunc(ips, func(a netip.Addr) bool {
		return !syntheticDNSPrefix.Contains(a.Unmap())
	})
	if allSynthetic {
		if !strings.EqualFold(strings.TrimSpace(os.Getenv("AEGISS_PUBLIC_DNS_FALLBACK")), "google") {
			return nil, fmt.Errorf("%w (%s)", ErrSyntheticDNS, host)
		}
		realIPs, rerr := resolveSyntheticPublicIPs(ctx, host)
		if rerr != nil {
			return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
		}
		var verified []netip.Addr
		for _, ip := range realIPs {
			if isPublicIP(ip) {
				verified = append(verified, ip)
			}
		}
		if len(verified) == 0 {
			return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
		}
		var lastErr error
		for _, ip := range verified {
			conn, dialErr := dialAddress(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		// If TUN Fake-IP routing only accepts traffic sent to the synthetic address,
		// allow dialing it now that external DoH confirmed the domain points to public IPs.
		for _, ip := range ips {
			conn, dialErr := dialAddress(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
	}
	var lastErr error
	for _, ip := range ips {
		if !isPublicIP(ip) {
			continue
		}
		conn, dialErr := dialAddress(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w (%s)", ErrBlockedPrivateAddress, host)
}
