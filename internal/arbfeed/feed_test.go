package arbfeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
)

func TestFixed(t *testing.T) {
	for _, price := range []string{"0", "-0.2", "1", "1.100", "2.123", "0.0000009", "1e-1", "0.", "0.2 ", "NaN", "+0.2"} {
		if _, err := parseLevel(price, "4.99"); err == nil {
			t.Errorf("invalid price %q", price)
		}
	}
	for _, qty := range []string{"-1", "9e2", "9223372036854775808", "1.", ".5", "12x"} {
		if _, err := parseLevel("0.3", qty); err == nil {
			t.Errorf("invalid quantity %q", qty)
		}
	}
	l, err := parseLevel("0.3000010", "4.9999999999999999")
	if err != nil || l.Price != 300001 || l.Qty != 4 {
		t.Fatal(l, err)
	}
}

func TestPublicPoll(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("KALSHI-ACCESS-KEY") != "" {
			t.Error("unexpected credentials or write")
		}
		switch r.URL.Path {
		case "/markets/DEMO-1/orderbook":
			fmt.Fprintln(w, `{"orderbook_fp":{"yes_dollars":[["0.3","1.99"],["0.480001","3.0"]],"no_dollars":[["0.6","6.01"]]}}`)
		case "/book":
			id := r.URL.Query().Get("token_id")
			fmt.Fprintf(w, `{"asset_id":"%s","timestamp":"1730000000123","asks":[{"price":"0.5","size":"1.3"},{"price":"0.2","size":"4.9"},{"price":"0.15","size":"0.88"}]}`, id)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	start := time.Now()
	s, err := poll(t.Context(), &kalshi.Client{ProdReadURL: ts.URL, HTTPClient: ts.Client(), Now: time.Now}, &polymarket.MarketClient{CLOBURL: ts.URL, HTTPClient: ts.Client()}, "DEMO-1", "123", "456")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validate(s); err != nil {
		t.Fatal(err)
	}
	if s.Books[0].Asks[0] != (Level{400000, 6}) || s.Books[1].Asks[0] != (Level{519999, 3}) || s.Books[0].At.Before(start) {
		t.Fatal(s)
	}
	if s.Books[2].Asks[0] != (Level{200000, 4}) || len(s.Books[2].Asks) != 2 || s.Books[3].At.UnixMilli() != 1730000000123 {
		t.Fatal(s)
	}
}

func TestRejectMissingAndEmpty(t *testing.T) {
	if _, err := readKalshi([]byte(`{"orderbook_fp":{"yes_dollars":[]}}`), "T", time.Now()); err == nil {
		t.Fatal("missing side accepted")
	}
	if _, err := readPM([]byte(`{"asset_id":"2","asks":[]}`), "1", "yes", time.Now()); err == nil {
		t.Fatal("token mismatch")
	}
	if _, err := readPM([]byte(`{"asset_id":"1","asks":null}`), "1", "yes", time.Now()); err == nil {
		t.Fatal("null depth")
	}
	b, err := readPM([]byte(`{"asset_id":"1","asks":[]}`), "1", "yes", time.Now())
	if err != nil || b.Asks == nil || len(b.Asks) != 0 {
		t.Fatal(b, err)
	}
}

func frame(seq int64) Snapshot {
	at := time.Unix(1700000000+seq, 0).UTC()
	return Snapshot{seq, []Book{
		{"kalshi", "T", "yes", at, []Level{{100000, 5}}},
		{"kalshi", "T", "no", at, []Level{}},
		{"polymarket", "123", "yes", at, []Level{{400000, 4}}},
		{"polymarket", "456", "no", at, []Level{{600000, 4}}},
	}}
}

func TestResumeGapDisconnectAndConsumerStop(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		enc := json.NewEncoder(w)
		switch requests.Add(1) {
		case 1:
			w.WriteHeader(503)
		case 2:
			enc.Encode(frame(1))
			enc.Encode(frame(1))
			enc.Encode(frame(3))
		case 3:
			if r.Header.Get("Last-Event-ID") != "1" {
				t.Error("wrong resume cursor")
			}
			enc.Encode(frame(1))
			enc.Encode(frame(3))
			fmt.Fprint(w, `{"sequence":4`)
		case 4:
			if r.Header.Get("Last-Event-ID") != "3" {
				t.Error("wrong resume cursor")
			}
			enc.Encode(frame(4))
		default:
			http.Error(w, "unexpected retry", 400)
		}
	}))
	defer ts.Close()
	var got []int64
	done := errors.New("consumer stop")
	err := stream(t.Context(), publicClient, ts.URL, func(s Snapshot) error {
		got = append(got, s.Sequence)
		if s.Sequence == 4 {
			return done
		}
		return nil
	}, time.Millisecond, time.Second)
	if !errors.Is(err, done) || fmt.Sprint(got) != "[1 3 4]" || requests.Load() != 4 {
		t.Fatal(got, err, requests.Load())
	}
}

func TestStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer ts.Close()
	if err := Stream(ctx, ts.URL, func(Snapshot) error { t.Fatal("unexpected callback"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRejectInvalidFrames(t *testing.T) {
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Books = s.Books[:3] },
		func(s *Snapshot) { s.Books[0].Asks = nil },
		func(s *Snapshot) { s.Books[1].Outcome = "yes" },
		func(s *Snapshot) { s.Books[2].At = time.Time{} },
		func(s *Snapshot) { s.Books[0].Asks = []Level{{1000001, 1}} },
		func(s *Snapshot) { s.Books[3].Instrument = s.Books[2].Instrument },
	} {
		s := frame(1)
		change(&s)
		if _, err := validate(s); err == nil {
			t.Fatal("malformed full book accepted")
		}
	}
	for _, v := range []string{"http://example.invalid", "https://user:pass@example.invalid", "file:///tmp/testing"} {
		if err := Stream(t.Context(), v, func(Snapshot) error { return nil }); err == nil || strings.Contains(err.Error(), "pass") {
			t.Fatal(err)
		}
	}
}
