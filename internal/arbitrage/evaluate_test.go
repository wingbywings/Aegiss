package arbitrage

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/wingbywings/Aegiss/internal/arbfeed"
)

func fixture() (Config, arbfeed.Snapshot, time.Time) {
	now := time.Date(2028, 2, 1, 18, 25, 0, 0, time.UTC)
	a, b := int64(1000), int64(500)
	c := Config{PairID: "pair", RulesDigest: strings.Repeat("a", 64), KSTicker: "KS-1", PMYes: "21", PMNo: "22",
		Quantity: 5, MaxAgeMS: 2000, MaxSkewMS: 200, BufferMicros: 500, MinProfitMicros: 20000, KSFeeMicros: &a, PMFeeMicros: &b}
	s := arbfeed.Snapshot{Sequence: 2, Books: []arbfeed.Book{
		{Venue: "kalshi", Instrument: "KS-1", Outcome: "yes", At: now.Add(-time.Second), Asks: []arbfeed.Level{{Price: 510001, Qty: 8}, {Price: 490000, Qty: 2}}},
		{Venue: "polymarket", Instrument: "22", Outcome: "no", At: now.Add(-900 * time.Millisecond), Asks: []arbfeed.Level{{Price: 485000, Qty: 3}, {Price: 490000, Qty: 9}}},
	}}
	return c, s, now
}

func TestOfflineReplay(t *testing.T) {
	c, s, now := fixture()
	o, err := Evaluate(c, s, now)
	if err != nil {
		t.Fatal(err)
	}
	if o.Legs[0].CostMicros != 2510003 || o.Legs[1].CostMicros != 2435000 || o.Legs[0].LimitMicros != 510001 ||
		o.Legs[1].LimitMicros != 490000 || o.Legs[0].FeeMicros != 5000 || o.Legs[1].FeeMicros != 2500 || o.NetMicros != 44997 {
		t.Fatal(o)
	}
	if o.Currency != "USD" || o.RulesDigest != c.RulesDigest || !o.ObservedAt.Equal(s.Books[1].At) || !o.ExpiresAt.Equal(now.Add(time.Second)) {
		t.Fatal(o)
	}
	if s.Books[0].Asks[0].Price != 510001 {
		t.Fatal("input mutated")
	}
	// Feed arrival order and evaluation time do not generate identity.
	s.Books[0], s.Books[1] = s.Books[1], s.Books[0]
	again, err := Evaluate(c, s, now.Add(time.Millisecond))
	if err != nil || again != o {
		t.Fatal(again, err)
	}
	s.Books[0].Asks[1].Qty++
	replay, err := Evaluate(c, s, now)
	if err != nil || replay.Legs[1].BookDigest == o.Legs[1].BookDigest || replay.NetMicros != o.NetMicros {
		t.Fatal(replay, err)
	}
}

func TestBothDirections(t *testing.T) {
	c, s, now := fixture()
	s.Books = append(s.Books,
		arbfeed.Book{Venue: "kalshi", Instrument: "KS-1", Outcome: "no", At: now, Asks: []arbfeed.Level{{Price: 400000, Qty: 5}}},
		arbfeed.Book{Venue: "polymarket", Instrument: "21", Outcome: "yes", At: now, Asks: []arbfeed.Level{{Price: 500000, Qty: 5}}})
	o, err := Evaluate(c, s, now)
	if err != nil || o.NetMicros != 490000 || o.Legs[0].Outcome != "no" || o.Legs[1].Outcome != "yes" {
		t.Fatal(o, err)
	}
	s.Books[3].At = now.Add(-time.Minute)
	o, err = Evaluate(c, s, now)
	if err != nil || o.Legs[0].Outcome != "yes" {
		t.Fatal(o, err)
	}
}

func TestRejectIncompleteOrUnsafeQuote(t *testing.T) {
	for name, change := range map[string]func(*Config, *arbfeed.Snapshot, time.Time){
		"missing":       func(_ *Config, s *arbfeed.Snapshot, _ time.Time) { s.Books = s.Books[:1] },
		"wrong token":   func(_ *Config, s *arbfeed.Snapshot, _ time.Time) { s.Books[1].Instrument = "21" },
		"wrong outcome": func(_ *Config, s *arbfeed.Snapshot, _ time.Time) { s.Books[1].Outcome = "yes" },
		"short":         func(_ *Config, s *arbfeed.Snapshot, _ time.Time) { s.Books[0].Asks[0].Qty = 2 },
		"future":        func(_ *Config, s *arbfeed.Snapshot, n time.Time) { s.Books[1].At = n.Add(time.Millisecond) },
		"expired":       func(_ *Config, s *arbfeed.Snapshot, n time.Time) { s.Books[0].At = n.Add(-2 * time.Second) },
		"skew":          func(c *Config, _ *arbfeed.Snapshot, _ time.Time) { c.MaxSkewMS = 99 },
		"fees":          func(c *Config, _ *arbfeed.Snapshot, _ time.Time) { *c.KSFeeMicros = 20000 },
		"buffer":        func(c *Config, _ *arbfeed.Snapshot, _ time.Time) { c.BufferMicros = 20000 },
		"threshold":     func(c *Config, _ *arbfeed.Snapshot, _ time.Time) { c.MinProfitMicros = 44998 },
	} {
		t.Run(name, func(t *testing.T) {
			c, s, now := fixture()
			change(&c, &s, now)
			if _, err := Evaluate(c, s, now); !errors.Is(err, ErrNoOpportunity) {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.RulesDigest = "not-reviewed" }, func(c *Config) { c.Quantity = math.MaxInt64 },
		func(c *Config) { c.KSFeeMicros = nil }, func(c *Config) { c.PMFeeMicros = nil },
		func(c *Config) { *c.PMFeeMicros = -1 }, func(c *Config) { *c.KSFeeMicros = math.MaxInt64 },
		func(c *Config) { c.MaxAgeMS = math.MaxInt64 }, func(c *Config) { c.MaxSkewMS = -1 },
		func(c *Config) { c.PMYes = c.PMNo }, func(c *Config) { c.BufferMicros = -1 },
	} {
		c, s, now := fixture()
		mutate(&c)
		if _, err := Evaluate(c, s, now); !errors.Is(err, ErrInvalidConfig) {
			t.Fatal(c, err)
		}
	}
	c, s, now := fixture()
	s.Books = append(s.Books, s.Books[0])
	if _, err := Evaluate(c, s, now); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatal(err)
	}
	s.Books = s.Books[:2]
	s.Books[0].Asks[0].Price = math.MaxInt64
	if _, err := Evaluate(c, s, now); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatal(err)
	}
}

func TestExplicitZeroFee(t *testing.T) {
	c, s, now := fixture()
	*c.PMFeeMicros = 0
	raw, err := json.Marshal(c)
	if err != nil || !strings.Contains(string(raw), `"pm_fee_micros":0`) {
		t.Fatal(string(raw), err)
	}
	var restored Config
	if err = json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	o, err := Evaluate(restored, s, now)
	if err != nil || o.NetMicros != 47497 {
		t.Fatal(o, err)
	}
}

func TestDuplicateLevelCannotCreateLiquidity(t *testing.T) {
	c, s, now := fixture()
	depth := s.Books[0].Asks[1]
	s.Books[0].Asks = []arbfeed.Level{depth, depth, depth}
	if _, err := Evaluate(c, s, now); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatal(err)
	}
}
