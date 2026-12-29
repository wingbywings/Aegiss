// Package arbitrage evaluates read-only, whole-contract USD opportunities.
// Rule equivalence is an operator assertion identified by its review digest.
package arbitrage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/wingbywings/Aegiss/internal/arbfeed"
)

const dollar int64 = 1_000_000

var (
	ErrInvalidConfig   = errors.New("invalid arbitrage configuration")
	ErrInvalidSnapshot = errors.New("invalid arbitrage snapshot")
	ErrNoOpportunity   = errors.New("no executable opportunity")
)

type Config struct {
	PairID          string `json:"pair_id"`
	RulesDigest     string `json:"rules_digest"`
	KSTicker        string `json:"ks_ticker"`
	PMYes           string `json:"pm_yes"`
	PMNo            string `json:"pm_no"`
	Quantity        int64  `json:"quantity"`
	MaxAgeMS        int64  `json:"max_age_ms"`
	MaxSkewMS       int64  `json:"max_skew_ms"`
	BufferMicros    int64  `json:"buffer_micros"`     // per matched pair of contracts
	MinProfitMicros int64  `json:"min_profit_micros"` // total after both fees and buffer
	KSFeeMicros     *int64 `json:"ks_fee_micros"`
	PMFeeMicros     *int64 `json:"pm_fee_micros"`
}

type Leg struct {
	Venue       string `json:"venue"`
	Instrument  string `json:"instrument"`
	Outcome     string `json:"outcome"`
	BookDigest  string `json:"book_digest"`
	Quantity    int64  `json:"quantity"`
	LimitMicros int64  `json:"limit_micros"`
	CostMicros  int64  `json:"cost_micros"`
	FeeMicros   int64  `json:"fee_micros"`
}

type Opportunity struct {
	PairID      string    `json:"pair_id"`
	RulesDigest string    `json:"rules_digest"`
	Currency    string    `json:"currency"`
	ObservedAt  time.Time `json:"observed_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	Legs        [2]Leg    `json:"legs"`
	NetMicros   int64     `json:"net_micros"`
}

func (c Config) Validate() error {
	for _, v := range []string{c.PairID, c.KSTicker, c.PMYes, c.PMNo} {
		if v == "" || strings.TrimSpace(v) != v || strings.ContainsAny(v, "\x00\r\n") {
			return ErrInvalidConfig
		}
	}
	digest, err := hex.DecodeString(c.RulesDigest)
	if err != nil || len(digest) != sha256.Size || c.PMYes == c.PMNo {
		return ErrInvalidConfig
	}
	const maxMillis = math.MaxInt64 / int64(time.Millisecond)
	if c.MaxAgeMS <= 0 || c.MaxAgeMS > maxMillis || c.MaxSkewMS < 0 || c.MaxSkewMS > maxMillis || c.MinProfitMicros < 0 ||
		c.Quantity <= 0 || c.KSFeeMicros == nil || c.PMFeeMicros == nil {
		return ErrInvalidConfig
	}
	// Bound every possible intermediate value, including the losing direction.
	budget := int64(math.MaxInt64) / c.Quantity
	for _, n := range []int64{dollar, dollar, *c.KSFeeMicros, *c.PMFeeMicros, c.BufferMicros} {
		if n < 0 || n > budget {
			return ErrInvalidConfig
		}
		budget -= n
	}
	return nil
}

// quote sums exact price * quantity for each partial fill rather than rounding a
// VWAP and multiplying it back out. The limit is the worst consumed ask.
func quote(b arbfeed.Book, quantity, fee int64) (Leg, error) {
	l := Leg{Venue: b.Venue, Instrument: b.Instrument, Outcome: b.Outcome, Quantity: quantity, FeeMicros: fee * quantity}
	levels := slices.Clone(b.Asks)
	for _, a := range levels {
		if a.Price <= 0 || a.Price >= dollar || a.Qty <= 0 {
			return Leg{}, ErrInvalidSnapshot
		}
	}
	slices.SortFunc(levels, func(a, b arbfeed.Level) int {
		return int(a.Price - b.Price)
	})
	// The feed is aggregated by price. Repeating a level cannot be counted
	// as extra liquidity when replaying an externally supplied snapshot.
	for i := 1; i < len(levels); i++ {
		if levels[i-1].Price == levels[i].Price {
			return Leg{}, ErrInvalidSnapshot
		}
	}
	left := quantity
	for _, a := range levels {
		n := min(left, a.Qty)
		l.CostMicros += n * a.Price
		l.LimitMicros = a.Price
		left -= n
		if left == 0 {
			break
		}
	}
	if left != 0 {
		return Leg{}, ErrNoOpportunity
	}
	b.Asks = levels
	b.At = b.At.UTC()
	raw, err := json.Marshal(b)
	if err != nil {
		return Leg{}, ErrInvalidSnapshot
	}
	sum := sha256.Sum256(raw)
	l.BookDigest = hex.EncodeToString(sum[:])
	return l, nil
}

// Evaluate returns the most profitable complete direction; a tie favors
// Kalshi YES. No execution state, nonce, random value or system clock is read.
func Evaluate(c Config, s arbfeed.Snapshot, now time.Time) (Opportunity, error) {
	var best Opportunity
	if err := c.Validate(); err != nil {
		return best, err
	}
	if now.IsZero() {
		return best, ErrInvalidSnapshot
	}
	type instrument struct{ venue, token, outcome string }
	directions := [2][2]instrument{
		{{"kalshi", c.KSTicker, "yes"}, {"polymarket", c.PMNo, "no"}},
		{{"kalshi", c.KSTicker, "no"}, {"polymarket", c.PMYes, "yes"}},
	}
	maxAge := time.Duration(c.MaxAgeMS) * time.Millisecond
	maxSkew := time.Duration(c.MaxSkewMS) * time.Millisecond
	for _, pair := range directions {
		var books [2]arbfeed.Book
		var seen [2]bool
		for _, b := range s.Books {
			for i, k := range pair {
				if b.Venue == k.venue && b.Instrument == k.token && b.Outcome == k.outcome {
					if seen[i] {
						return Opportunity{}, ErrInvalidSnapshot
					}
					seen[i], books[i] = true, b
				}
			}
		}
		if !seen[0] || !seen[1] {
			continue
		}
		first, last := books[0].At.UTC(), books[1].At.UTC()
		if first.After(last) {
			first, last = last, first
		}
		expiry := first.Add(maxAge)
		if first.IsZero() || last.After(now) || !expiry.After(now) || last.Sub(first) > maxSkew {
			continue
		}
		o := Opportunity{PairID: c.PairID, RulesDigest: c.RulesDigest, Currency: "USD", ObservedAt: last, ExpiresAt: expiry,
			NetMicros: c.Quantity * (dollar - c.BufferMicros)}
		fees := [2]int64{*c.KSFeeMicros, *c.PMFeeMicros}
		for i, b := range books {
			l, err := quote(b, c.Quantity, fees[i])
			if errors.Is(err, ErrNoOpportunity) {
				o.NetMicros = 0
				break
			}
			if err != nil {
				return Opportunity{}, err
			}
			o.Legs[i] = l
			o.NetMicros -= l.CostMicros + l.FeeMicros
		}
		if o.NetMicros >= c.MinProfitMicros && o.NetMicros > best.NetMicros {
			best = o
		}
	}
	if best.NetMicros == 0 {
		return best, ErrNoOpportunity
	}
	return best, nil
}
