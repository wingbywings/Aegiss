package resource

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
)

var ErrHTTPSource = errors.New("configured HTTP resource could not be read")
var ErrHTTPResourceLimit = errors.New("HTTP resource exceeds byte limit")

type HTTPSource struct {
	ProjectID int64
	endpoint  string
	client    *http.Client
}

// OpenHTTPSource reads public, uncredentialed HTTPS pages.
func OpenHTTPSource(project int64, endpoint string) (*HTTPSource, error) {
	address, client, err := fixedHTTPS(project, endpoint, nil)
	if err != nil {
		return nil, err
	}
	return &HTTPSource{ProjectID: project, endpoint: address, client: client}, nil
}

func fixedHTTPS(project int64, endpoint string, roots *x509.CertPool) (string, *http.Client, error) {
	if project <= 0 {
		return "", nil, errors.New("HTTPS resource requires a project")
	}
	return httpsEndpoint(endpoint, roots)
}

func httpsEndpoint(endpoint string, roots *x509.CertPool) (string, *http.Client, error) {
	address, err := url.Parse(endpoint)
	if err != nil || address.Scheme != "https" || address.Hostname() == "" || address.User != nil || address.Fragment != "" || address.Opaque != "" {
		return "", nil, errors.New("HTTPS resource requires a valid endpoint")
	}
	return address.String(), httpsClient(roots), nil
}

func httpsClient(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			Proxy: egressproxy.ProxyFunc(""),
			ForceAttemptHTTP2: true, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
			IdleConnTimeout: 30 * time.Second, TLSClientConfig: &tls.Config{RootCAs: roots}, MaxResponseHeaderBytes: 32 << 10,
		},
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (s *HTTPSource) Close() { s.client.CloseIdleConnections() }

func (s *HTTPSource) Identity() string { return s.endpoint }

func (s *HTTPSource) Read(ctx context.Context, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.endpoint, nil)
	if err != nil {
		return nil, ErrHTTPSource
	}
	result, err := s.client.Do(request)
	if err != nil {
		return nil, ErrHTTPSource
	}
	defer result.Body.Close()
	if result.StatusCode != http.StatusOK {
		return nil, ErrHTTPSource
	}
	if result.ContentLength > limit {
		return nil, ErrHTTPResourceLimit
	}
	body, err := io.ReadAll(io.LimitReader(result.Body, limit+1))
	if err != nil {
		return nil, ErrHTTPSource
	}
	if int64(len(body)) > limit {
		return nil, ErrHTTPResourceLimit
	}
	return body, nil
}
