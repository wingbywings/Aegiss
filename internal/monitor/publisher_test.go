package monitor

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPublisher(t *testing.T) {
	var first []byte
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing token")
		}
		b, _ := io.ReadAll(r.Body)
		n++
		if n == 1 {
			first = b
			w.WriteHeader(503)
			return
		}
		if !bytes.Equal(b, first) {
			t.Error("mutated retry")
		}
		w.WriteHeader(202)
	}))
	defer srv.Close()
	p, err := NewPublisher(srv.URL+"/api/v1/extensions/1/events", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	e := Envelope{ExpiresAt: time.Now().Add(time.Minute)}
	if err = p.Send(context.Background(), e); err != nil || n != 2 {
		t.Fatal(err, n)
	}
	e.ExpiresAt = time.Now().Add(-time.Minute)
	if err = p.Send(context.Background(), e); err == nil || n != 2 {
		t.Fatal("sent expired request")
	}
	for _, invalid := range []string{"http://example.org/api/v1/extensions/1/events", "https://user:pass@example.org/api/v1/extensions/1/events", "https://example.org/wrong"} {
		if _, err = NewPublisher(invalid, "test"); err == nil {
			t.Fatal(invalid)
		}
	}
}
