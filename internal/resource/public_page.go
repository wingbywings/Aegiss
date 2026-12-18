package resource

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/webfetch"
	"golang.org/x/net/publicsuffix"
)

var ErrSyntheticDNS = errors.New("synthetic DNS address blocked; set AEGISS_PUBLIC_DNS_FALLBACK=google or configure AEGISS_GLOBAL_PROXY")

// PublicPageURL is deliberately narrower than an administrator-configured
// connector. The URL is also recorded in the run, so reject query credentials.
func PublicPageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 500 || u.Scheme != "https" || u.User != nil || u.Host == "" || u.Host != u.Hostname() || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "#\\<>\r\n\t ") {
		return nil, ErrHTTPSource
	}
	u.Host = strings.ToLower(u.Host)
	if len(u.Host) > 253 || net.ParseIP(u.Host) != nil {
		return nil, ErrHTTPSource
	}
	for _, label := range strings.Split(u.Host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return nil, ErrHTTPSource
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return nil, ErrHTTPSource
			}
		}
	}
	if _, ok := publicsuffix.PublicSuffix(u.Host[strings.LastIndexByte(u.Host, '.')+1:]); !ok || !strings.Contains(u.Host, ".") {
		return nil, ErrHTTPSource
	}
	return u, nil
}

var syntheticDNS = netip.MustParsePrefix("198.18.0.0/15")
var reservedPages = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), syntheticDNS, netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var globalIPv6 = netip.MustParsePrefix("2000::/3")

func publicPageIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && (ip.Is4() || globalIPv6.Contains(ip)) &&
		!slices.ContainsFunc(reservedPages, func(p netip.Prefix) bool { return p.Contains(ip) })
}

// Explicit opt-in for network extensions that replace all DNS answers with
// benchmark addresses. Only the hostname goes to the fixed resolver.
func resolveSynthetic(ctx context.Context, project int64, host string) ([]netip.Addr, error) {
	resolver, err := OpenHTTPSource(project, "https://dns.google/resolve?type=A&name="+url.QueryEscape(host))
	if err != nil {
		return nil, err
	}
	defer resolver.Close()
	raw, err := resolver.Read(ctx, 32<<10)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Status int
		Answer []struct {
			Type int
			Data string
		}
	}
	if json.Unmarshal(raw, &reply) != nil || reply.Status != 0 {
		return nil, ErrHTTPSource
	}
	var ips []netip.Addr
	for _, a := range reply.Answer {
		if ip, err := netip.ParseAddr(a.Data); err == nil && ip.Is4() && a.Type == 1 {
			ips = append(ips, ip)
		}
	}
	return ips, nil
}

type proxyCheckTransport struct {
	base http.RoundTripper
}

func (t proxyCheckTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := webfetch.ValidateProxyTarget(req.Context(), req.URL.String()); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

// Resolve at connection time, dial the checked address literally, and keep
// the original domain for HTTPS certificate verification. No redirects.
// Routes through AEGISS_GLOBAL_PROXY / environment proxy when configured.
func OpenPublicPage(project int64, raw string) (*HTTPSource, error) {
	u, err := PublicPageURL(raw)
	if err != nil {
		return nil, err
	}
	s, err := OpenHTTPSource(project, u.String())
	if err != nil {
		return nil, err
	}
	tr := s.client.Transport.(*http.Transport)
	if pu, perr := egressproxy.ResolveForURL("", u); perr == nil && pu != nil {
		tr.Proxy = http.ProxyURL(pu)
		s.client.Transport = proxyCheckTransport{base: tr}
		return s, nil
	}
	tr.Proxy = nil
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != net.JoinHostPort(u.Host, "443") {
			return nil, ErrHTTPSource
		}
		return dialPublicHTTPS(ctx, project, network, u.Host)
	}
	return s, nil
}

// Dial only the vetted IP, including for a redirected page or a CDN request.
func dialPublicHTTPS(ctx context.Context, project int64, network, host string) (net.Conn, error) {
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil {
		return nil, ErrHTTPSource
	}
	allSynthetic := len(ips) > 0 && !slices.ContainsFunc(ips, func(a netip.Addr) bool { return !syntheticDNS.Contains(a.Unmap()) })
	if allSynthetic {
		if os.Getenv("AEGISS_PUBLIC_DNS_FALLBACK") != "google" {
			return nil, errors.Join(ErrHTTPSource, ErrSyntheticDNS)
		}
		ips, err = resolveSynthetic(ctx, project, host)
		if err != nil {
			return nil, err
		}
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	for _, ip := range ips {
		if !publicPageIP(ip) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), "443"))
		if err == nil {
			return conn, nil
		}
	}
	return nil, ErrHTTPSource
}
