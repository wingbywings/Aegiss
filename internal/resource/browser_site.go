package resource

import (
	"context"
	"crypto/x509"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strings"
)

var ErrBrowserSite = errors.New("browser page is outside the configured site or could not be read")

type BrowserSite struct {
	Start string
	start *url.URL
	paths map[string]bool
	http  *http.Client
}

func OpenBrowserSite(project int64, start string, paths []string, roots *x509.CertPool) (*BrowserSite, error) {
	endpoint, client, err := fixedHTTPS(project, start, roots)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(endpoint)
	if err != nil || len(paths) > 64 || !validBrowserURL(u) {
		return nil, ErrBrowserSite
	}
	allowed := map[string]bool{u.Path: true}
	for _, item := range paths {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if !validBrowserPath(item) {
			return nil, ErrBrowserSite
		}
		allowed[item] = true
	}
	return &BrowserSite{Start: u.String(), start: u, paths: allowed, http: client}, nil
}

func validBrowserPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 || strings.ContainsAny(p, "%?#\\\r\n\t") {
		return false
	}
	clean := path.Clean(p)
	return p == clean || p == clean+"/" && clean != "/"
}

func validBrowserURL(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && u.RawQuery == "" && !u.ForceQuery &&
		u.Fragment == "" && u.RawPath == "" && u.Opaque == "" && validBrowserPath(u.Path)
}

func (s *BrowserSite) Close() { s.http.CloseIdleConnections() }

func (s *BrowserSite) Allows(target string) bool {
	u, err := url.Parse(target)
	return err == nil && validBrowserURL(u) && u.Host == s.start.Host && s.paths[u.Path]
}

func (s *BrowserSite) Fetch(ctx context.Context, target, kind string, limit int64) ([]byte, string, error) {
	if !s.Allows(target) || limit <= 0 {
		return nil, "", ErrBrowserSite
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, "", ErrBrowserSite
	}
	res, err := s.http.Do(req)
	if err != nil {
		return nil, "", ErrBrowserSite
	}
	defer res.Body.Close()
	typ, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if err != nil || res.StatusCode != http.StatusOK || !browserMedia(kind, typ) {
		return nil, "", ErrBrowserSite
	}
	if res.ContentLength > limit {
		return nil, "", ErrHTTPResourceLimit
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, "", ErrBrowserSite
	}
	if int64(len(body)) > limit {
		return nil, "", ErrHTTPResourceLimit
	}
	return body, typ, nil
}

func browserMedia(kind, typ string) bool {
	switch kind {
	case "document":
		return typ == "text/html"
	case "script":
		return typ == "text/javascript" || typ == "application/javascript"
	case "stylesheet":
		return typ == "text/css"
	case "image":
		switch typ {
		case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif":
			return true
		}

	}
	return false
}
