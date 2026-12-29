// Package arbfeed reads public full-depth binary market snapshots.
package arbfeed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wingbywings/Aegiss/internal/egressproxy"
	"github.com/wingbywings/Aegiss/internal/kalshi"
	"github.com/wingbywings/Aegiss/internal/polymarket"
)

type Level struct {
	Price int64 `json:"price_micros"`
	Qty   int64 `json:"quantity"`
}
type Book struct {
	Venue      string    `json:"venue"`
	Instrument string    `json:"instrument"`
	Outcome    string    `json:"outcome"`
	At         time.Time `json:"observed_at"`
	Asks       []Level   `json:"asks"`
}
type Snapshot struct {
	Sequence int64  `json:"sequence"`
	Books    []Book `json:"books"`
}

var tickerID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,120}$`)
var tokenID = regexp.MustCompile(`^[0-9]{1,80}$`)
var fixed = regexp.MustCompile(`^(0|[1-9][0-9]*)([.][0-9]+)?$`)

// Parse unsigned fixed-point strings without a float conversion or rounding.
// Fractions beyond the price scale must be zero. Quantity is floored per level.
func parseLevel(price, size string) (Level, error) {
	var level Level
	if len(price) > 32 || len(size) > 64 || !fixed.MatchString(price) || !fixed.MatchString(size) {
		return level, errors.New("invalid fixed-point level")
	}
	dollars, fraction, _ := strings.Cut(price, ".")
	if dollars != "0" || (len(fraction) > 6 && strings.Trim(fraction[6:], "0") != "") {
		return level, errors.New("invalid price precision or range")
	}
	p, err := strconv.ParseInt((fraction + "000000")[:6], 10, 64)
	if err != nil || p <= 0 || p >= 1000000 {
		return level, errors.New("price outside open unit interval")
	}
	whole, _, _ := strings.Cut(size, ".")
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return level, errors.New("invalid depth")
	}
	return Level{Price: p, Qty: n}, nil
}

func normalize(levels []Level) error {
	sort.Slice(levels, func(i, j int) bool { return levels[i].Price < levels[j].Price })
	for i, l := range levels {
		if l.Price <= 0 || l.Price >= 1000000 || l.Qty <= 0 || (i > 0 && levels[i-1].Price == l.Price) {
			return errors.New("invalid or duplicate ask level")
		}
	}
	return nil
}

func kalshiAsks(levels [][]string) ([]Level, error) {
	if levels == nil {
		return nil, errors.New("missing Kalshi bid side")
	}
	out := make([]Level, 0, len(levels))
	for _, pair := range levels {
		if len(pair) != 2 {
			return nil, errors.New("invalid Kalshi bid")
		}
		l, err := parseLevel(pair[0], pair[1])
		if err != nil {
			return nil, err
		}
		l.Price = 1000000 - l.Price
		if l.Qty > 0 {
			out = append(out, l)
		}
	}
	return out, normalize(out)
}

func readKalshi(raw []byte, ticker string, at time.Time) ([]Book, error) {
	type bids struct {
		Yes [][]string `json:"yes_dollars"`
		No  [][]string `json:"no_dollars"`
	}
	var body struct {
		FP     *bids `json:"orderbook_fp"`
		Legacy *bids `json:"orderbook"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	sides := body.FP
	if sides == nil {
		sides = body.Legacy
	}
	if sides == nil {
		return nil, errors.New("missing Kalshi fixed-point orderbook")
	}
	yes, err := kalshiAsks(sides.No)
	if err != nil {
		return nil, err
	}
	no, err := kalshiAsks(sides.Yes)
	if err != nil {
		return nil, err
	}
	return []Book{{"kalshi", ticker, "yes", at, yes}, {"kalshi", ticker, "no", at, no}}, nil
}

func readPM(raw []byte, asset, outcome string, at time.Time) (Book, error) {
	var body struct {
		Asset     string `json:"asset_id"`
		Token     string `json:"token_id"`
		Timestamp string `json:"timestamp"`
		Asks      []struct {
			Price string `json:"price"`
			Size  string `json:"size"`
		} `json:"asks"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return Book{}, err
	}
	if (body.Asset == "" && body.Token == "") || (body.Asset != "" && body.Asset != asset) || (body.Token != "" && body.Token != asset) || body.Asks == nil {
		return Book{}, errors.New("missing or mismatched Polymarket book")
	}
	if body.Timestamp != "" {
		ms, err := strconv.ParseInt(body.Timestamp, 10, 64)
		if err != nil || ms <= 0 || ms > 253402300799999 {
			return Book{}, errors.New("invalid book timestamp")
		}
		at = time.UnixMilli(ms).UTC()
	}
	asks := make([]Level, 0, len(body.Asks))
	for _, row := range body.Asks {
		level, err := parseLevel(row.Price, row.Size)
		if err != nil {
			return Book{}, err
		}
		if level.Qty > 0 {
			asks = append(asks, level)
		}
	}
	return Book{"polymarket", asset, outcome, at, asks}, normalize(asks)
}

func client() *http.Client {
	return &http.Client{Transport: &http.Transport{Proxy: egressproxy.ProxyFunc(""), ResponseHeaderTimeout: 10 * time.Second, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

var publicClient = client()
var lastSequence atomic.Int64

// Poll uses only the production read endpoints. No signer, environment URL
// override, auth headers, cookies, or redirect targets participate.
func Poll(ctx context.Context, ksTicker, pmYes, pmNo string) (Snapshot, error) {
	return poll(ctx, &kalshi.Client{ProdReadURL: kalshi.DefaultProdReadURL, HTTPClient: publicClient, Now: time.Now}, &polymarket.MarketClient{CLOBURL: polymarket.DefaultCLOBURL, HTTPClient: publicClient}, ksTicker, pmYes, pmNo)
}

func poll(ctx context.Context, ks *kalshi.Client, pm *polymarket.MarketClient, ticker, yes, no string) (Snapshot, error) {
	if !tickerID.MatchString(ticker) || !tokenID.MatchString(yes) || !tokenID.MatchString(no) || yes == no {
		return Snapshot{}, errors.New("invalid or duplicate instrument")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	books := make([]Book, 4)
	var wg sync.WaitGroup
	var errs [3]error
	wg.Go(func() {
		reqAt := time.Now().UTC()
		raw, err := ks.CallMarket(ctx, kalshi.EnvProd, "get_orderbook", map[string]any{"ticker": ticker})
		if err != nil {
			errs[0] = err
			return
		}
		pair, err := readKalshi(raw, ticker, reqAt)
		if err != nil {
			errs[0] = err
			return
		}
		copy(books[:2], pair)
	})
	for i, asset := range []string{yes, no} {
		wg.Go(func() {
			reqAt := time.Now().UTC()
			raw, err := pm.Call(ctx, "get_orderbook", map[string]any{"token_id": asset})
			if err != nil {
				errs[i+1] = err
				return
			}
			books[i+2], errs[i+1] = readPM(raw, asset, []string{"yes", "no"}[i], reqAt)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	for i, err := range errs {
		if err != nil {
			return Snapshot{}, fmt.Errorf("read %s: %w", []string{"kalshi", "polymarket yes", "polymarket no"}[i], err)
		}
	}
	for {
		prev := lastSequence.Load()
		next := max(prev+1, time.Now().UnixMicro())
		if lastSequence.CompareAndSwap(prev, next) {
			return Snapshot{Sequence: next, Books: books}, nil
		}
	}
}
