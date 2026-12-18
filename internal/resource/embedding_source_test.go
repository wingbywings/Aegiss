package resource

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wingbywings/Aegiss/internal/credential"
)

func TestEmbeddingEndpoint(t *testing.T) {
	for _, endpoint := range []string{"http://8.8.8.8:80", "http://example.com", "http://169.254.169.254", "http://127.0.0.1?key=test", "https://abc@localhost", "ftp://127.0.0.1"} {
		if _, err := embeddingEndpoint(endpoint, true); err == nil {
			t.Error("accepted", endpoint)
		}
	}
	if _, err := embeddingEndpoint("http://192.168.50.134:8217", false); err == nil {
		t.Fatal("LAN HTTP must be opt-in")
	}
	for base, want := range map[string]string{
		"http://192.168.50.134:8217":     "http://192.168.50.134:8217/v1/embeddings",
		"http://[::1]:1234/v1/":          "http://[::1]:1234/v1/embeddings",
		"https://provider/v1/embeddings": "https://provider/v1/embeddings",
		"https://provider/custom/":       "https://provider/custom/",
	} {
		if got, err := embeddingEndpoint(base, true); err != nil || got != want {
			t.Errorf("%s: %s %v", base, got, err)
		}
	}
}
func TestInstanceEmbeddingResponse(t *testing.T) {
	for _, tc := range []struct {
		status       int
		body, reason string
	}{
		{200, `{"model":"m","data":[{"index":0,"embedding":[1,2]}]}`, ""},
		{200, `{"model":"m","data":[{"embedding":[0,0]}]}`, "embedding_invalid_response"},
		{200, `{"model":"other","data":[{"embedding":[1,2]}]}`, "embedding_model"},
		{200, `{"model":"m","data":[{"embedding":[1,2,3]}]}`, "embedding_dimensions"},
		{401, "sensitive", "embedding_auth"}, {404, "sensitive", "embedding_not_found"}, {503, "sensitive", "embedding_provider"},
		{307, "sensitive", "embedding_provider"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer fixture-key" {
					t.Error("incorrect request")
					w.WriteHeader(500)
					return
				}
				var data map[string]string
				if json.NewDecoder(r.Body).Decode(&data) != nil || data["model"] != "m" || data["input"] != "text" || data["encoding_format"] != "float" {
					t.Error("invalid embedding input")
				}
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			source, err := OpenEmbeddingSource(0, srv.URL, "m", 2, nil, true, func(context.Context) (*credential.Secret, error) { return credential.FromSettings("fixture-key"), nil })
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			if !source.Serves(1) || !source.Serves(2) || source.Serves(0) {
				t.Fatal("invalid shared scope")
			}
			vector, err := source.Embed(context.Background(), "text")
			if tc.reason == "" {
				if err != nil || len(vector) != 2 {
					t.Fatal(vector, err)
				}
			} else if !errors.Is(err, ErrEmbedding) || EmbeddingReason(err) != tc.reason {
				t.Fatal(err)
			}
		})
	}
}
