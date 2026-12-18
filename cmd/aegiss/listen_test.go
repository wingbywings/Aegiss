package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestHTTPMultipleListeners(t *testing.T) {
	listeners, err := listenHTTP("127.0.0.1:0, 127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range listeners {
		defer l.Close()
	}
	if len(listeners) != 2 {
		t.Fatalf("got %d listeners", len(listeners))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- serveHTTP(ctx, listeners, 27, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Test-Host", r.Host)
			w.WriteHeader(http.StatusNoContent)
		}))
	}()
	client := &http.Client{Timeout: 3 * time.Second}
	for i, l := range listeners {
		req, err := http.NewRequest("GET", "http://"+l.Addr().String()+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = []string{"one.example:8585", "two.example:8585"}[i]
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusNoContent || res.Header.Get("X-Test-Host") != req.Host {
			t.Fatalf("unexpected response for %s", req.Host)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("shutdown timed out")
	}
	for _, l := range listeners {
		rebound, err := net.Listen("tcp", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		rebound.Close()
	}
}

func TestListenHTTPRejectsPartialStartup(t *testing.T) {
	for _, addr := range []string{"", "127.0.0.1:0, ", "127.0.0.1:0,invalid"} {
		if listeners, err := listenHTTP(addr); err == nil || len(listeners) != 0 {
			t.Fatalf("unexpected success for %q", addr)
		}
	}
}
