package resource

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/webfetch"
)

const publicBrowserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Browser URLs are transient. Unlike recorded research sources they can
// contain search parameters and fragments, but never userinfo or custom ports.
func PublicBrowserURL(raw string) bool {
	if len(raw) > 4096 || !strings.HasPrefix(raw, "https://") || strings.ContainsAny(raw, "\\\x00\r\n\t ") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.Host == "" {
		return false
	}
	_, err = PublicPageURL("https://" + u.Host)
	return err == nil
}

// PublicBrowser is scoped to one browser session. It never receives a
// browser cookie, authorization header or request body. When no global/env
// proxy is active, connections are dialed directly with SSRF/Fake-IP checks.
type PublicBrowser struct {
	client      *http.Client
	proxyClient *http.Client
}

func OpenPublicBrowser(project int64) *PublicBrowser {
	client := httpsClient(nil)
	client.Timeout = 12 * time.Second
	transport := client.Transport.(*http.Transport)
	transport.MaxConnsPerHost = 6
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || port != "443" || !PublicBrowserURL("https://"+host) {
			return nil, ErrBrowserSite
		}
		return dialPublicHTTPS(ctx, project, network, host)
	}
	proxyClient := httpsClient(nil)
	proxyClient.Timeout = 12 * time.Second
	proxyTransport := proxyClient.Transport.(*http.Transport)
	proxyTransport.MaxConnsPerHost = 6
	proxyTransport.Proxy = egressproxy.ProxyFunc("")
	return &PublicBrowser{client: client, proxyClient: proxyClient}
}

func (b *PublicBrowser) Close() {
	b.client.CloseIdleConnections()
	if b.proxyClient != nil {
		b.proxyClient.CloseIdleConnections()
	}
}

type BrowserReply struct {
	Status      int    `json:"status,omitempty"`
	Location    string `json:"location,omitempty"`
	Media       string `json:"media,omitempty"`
	Body        []byte `json:"body,omitempty"`
	AllowOrigin string `json:"allowOrigin,omitempty"`
	Error       string `json:"error,omitempty"`
}

func (b *PublicBrowser) Fetch(ctx context.Context, target, kind string) BrowserReply {
	if !PublicBrowserURL(target) {
		return BrowserReply{}
	}
	switch kind {
	case "document", "stylesheet", "script", "image", "xhr", "fetch", "font":
	default:
		return BrowserReply{}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return BrowserReply{}
	}
	req.Header.Set("User-Agent", publicBrowserUserAgent)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.7")
	if kind == "document" {
		req.Header.Set("Accept", "text/html,application/xhtml+xml")
	}
	// Chromium handles document navigation in a new CLI step. For CDN
	// resources, follow only redirects that pass the same destination checks.
	client := *b.client
	useProxy := false
	if _, isStdTransport := b.client.Transport.(*http.Transport); isStdTransport && b.proxyClient != nil {
		if pu, perr := egressproxy.ResolveForRequest("", req); perr == nil && pu != nil {
			if verr := webfetch.ValidateProxyTarget(ctx, target); verr != nil {
				return BrowserReply{Error: "network_error"}
			}
			client = *b.proxyClient
			useProxy = true
		}
	}
	if kind != "document" {
		client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
			if len(via) > 5 || !PublicBrowserURL(next.URL.String()) {
				return ErrBrowserSite
			}
			if useProxy {
				if verr := webfetch.ValidateProxyTarget(next.Context(), next.URL.String()); verr != nil {
					return verr
				}
			}
			next.Header.Del("Referer")
			return nil
		}
	}
	res, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrSyntheticDNS) {
			return BrowserReply{Error: "synthetic_dns_blocked"}
		}
		if useProxy {
			lower := strings.ToLower(err.Error())
			if errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(lower, "connection refused") {
				return BrowserReply{Error: "proxy_refused"}
			}
			if strings.Contains(lower, "proxyconnect") || strings.Contains(lower, "socks connect") {
				return BrowserReply{Error: "proxy_network"}
			}
		}
		return BrowserReply{Error: "network_error"}
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 301, 302, 303, 307, 308:
		location, err := res.Location()
		if err != nil || !PublicBrowserURL(location.String()) {
			return BrowserReply{}
		}
		return BrowserReply{Status: res.StatusCode, Location: location.String()}
	case 200:
	default:
		return BrowserReply{Status: res.StatusCode, Error: fmt.Sprintf("http_%d", res.StatusCode)}
	}
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || !publicBrowserMedia(kind, typ) || res.Header.Get("Content-Disposition") != "" {
		return BrowserReply{Error: "blocked_content_type"}
	}
	const limit = 4 << 20
	if res.ContentLength > limit {
		return BrowserReply{}
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit {
		return BrowserReply{}
	}
	return BrowserReply{Status: 200, Media: res.Header.Get("Content-Type"), Body: body, AllowOrigin: res.Header.Get("Access-Control-Allow-Origin")}
}

func publicBrowserMedia(kind, typ string) bool {
	switch kind {
	case "fetch", "xhr":
		return typ == "application/json" || strings.HasSuffix(typ, "+json") || typ == "text/plain" || typ == "text/html"
	case "font":
		return typ == "font/woff" || typ == "font/woff2"
	default:
		return browserMedia(kind, typ)
	}
}
