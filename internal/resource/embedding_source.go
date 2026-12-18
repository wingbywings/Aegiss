package resource

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/wingbywings/Aegiss/internal/credential"
)

const MaxIndexText = 16 << 10

var ErrEmbedding = errors.New("configured embedding resource returned an invalid result")

// EmbeddingError is a safe diagnostic code. Never propagate provider bodies,
// request headers or raw transport errors to the settings UI.
type EmbeddingError string

func (e EmbeddingError) Error() string { return string(e) }
func (e EmbeddingError) Unwrap() error { return ErrEmbedding }

func EmbeddingReason(err error) string {
	var code EmbeddingError
	if errors.As(err, &code) {
		return string(code)
	}
	return "embedding_invalid_response"
}

func embeddingEndpoint(endpoint string, allowHTTP bool) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || strings.ContainsAny(endpoint, "?#") {
		return "", EmbeddingError("embedding_url")
	}
	switch u.Scheme {
	case "https":
	case "http":
		ip, err := netip.ParseAddr(u.Hostname())
		if !allowHTTP || err != nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
			return "", EmbeddingError("embedding_http")
		}
	default:
		return "", EmbeddingError("embedding_url")
	}
	// A full custom endpoint (including its trailing slash) remains pinned.
	switch strings.TrimRight(u.EscapedPath(), "/") {
	case "", "/v1":
		u.Path = "/v1/embeddings"
	}
	return u.String(), nil
}

type EmbeddingSource struct {
	ProjectID  int64
	Model      string
	Dimensions int
	Binding    string
	endpoint   string
	client     *http.Client
	resolve    func(context.Context) (*credential.Secret, error)
}

// A positive ID denotes a legacy, domain-scoped service.
func (s *EmbeddingSource) Serves(project int64) bool {
	return s != nil && project > 0 && (s.ProjectID == 0 || s.ProjectID == project)
}

func OpenEmbeddingSource(project int64, endpoint, model string, dimensions int, roots *x509.CertPool, allowHTTP bool,
	resolve func(context.Context) (*credential.Secret, error)) (*EmbeddingSource, error) {
	if project < 0 || strings.TrimSpace(model) == "" || len(model) > 128 || dimensions < 2 || dimensions > 4096 {
		return nil, EmbeddingError("embedding_config")
	}
	endpoint, err := embeddingEndpoint(endpoint, allowHTTP)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(endpoint + "\x00" + model + "\x00" + strconv.Itoa(dimensions)))
	return &EmbeddingSource{ProjectID: project, Model: model, Dimensions: dimensions, Binding: hex.EncodeToString(sum[:]),
		endpoint: endpoint, client: httpsClient(roots), resolve: resolve}, nil
}

func (s *EmbeddingSource) Close() { s.client.CloseIdleConnections() }

// Embed accepts the caller's already-sanitized text. The connector additionally
// checks its own credential before it populates the outbound request.
func (s *EmbeddingSource) Embed(ctx context.Context, clean string) ([]float32, error) {
	if strings.TrimSpace(clean) == "" || len(clean) > MaxIndexText {
		return nil, ErrEmbedding
	}
	body, err := json.Marshal(map[string]string{"model": s.Model, "input": clean, "encoding_format": "float"})
	if err != nil {
		return nil, ErrEmbedding
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, ErrEmbedding
	}
	req.Header.Set("Content-Type", "application/json")
	if s.resolve != nil {
		key, err := s.resolve(ctx)
		if err != nil || key == nil {
			return nil, EmbeddingError("embedding_auth")
		}
		defer key.Clear()
		if key.Redact(clean) != clean {
			return nil, ErrEmbedding
		}
		value := key.Bytes()
		req.Header.Set("Authorization", "Bearer "+string(value))
		clear(value)
	}
	result, err := s.client.Do(req)
	if err != nil {
		return nil, EmbeddingError("embedding_network")
	}
	defer result.Body.Close()
	const maxResponse = 256 << 10
	switch result.StatusCode {
	case 401, 403:
		return nil, EmbeddingError("embedding_auth")
	case 404:
		return nil, EmbeddingError("embedding_not_found")
	case 400, 422:
		return nil, EmbeddingError("embedding_request")
	case http.StatusOK:
	default:
		return nil, EmbeddingError("embedding_provider")
	}
	if result.ContentLength > maxResponse {
		return nil, ErrEmbedding
	}
	raw, err := io.ReadAll(io.LimitReader(result.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return nil, ErrEmbedding
	}
	var wire struct {
		Model string `json:"model"`
		Data  []struct {
			Index int       `json:"index"`
			Vec   []float32 `json:"embedding"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &wire) != nil ||
		len(wire.Data) != 1 || wire.Data[0].Index != 0 {
		return nil, ErrEmbedding
	}
	if wire.Model != "" && wire.Model != s.Model {
		return nil, EmbeddingError("embedding_model")
	}
	if len(wire.Data[0].Vec) != s.Dimensions {
		return nil, EmbeddingError("embedding_dimensions")
	}
	var nonzero bool
	for _, value := range wire.Data[0].Vec {
		nonzero = nonzero || value != 0
	}
	if !nonzero {
		return nil, ErrEmbedding
	}
	return wire.Data[0].Vec, nil
}
