// aegiss-monitor is optional. It has no database, trading credentials or signer.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/wingbywings/Aegiss/internal/arbfeed"
	"github.com/wingbywings/Aegiss/internal/arbitrage"
	"github.com/wingbywings/Aegiss/internal/monitor"
)

type settings struct {
	Pair         arbitrage.Config `json:"pair"`
	Stream       string           `json:"stream,omitempty"`
	PollMS       int64            `json:"poll_ms,omitempty"`
	ConfirmTicks int              `json:"confirm_ticks,omitempty"`
	CooldownMS   int64            `json:"cooldown_ms,omitempty"`
}

func decode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

type detector struct {
	settings
	direction, lastID         string
	lastObservation, lastSent time.Time
	ticks                     int
	send                      func(monitor.Envelope) error
}

func (d *detector) consume(s arbfeed.Snapshot, now time.Time) error {
	o, err := arbitrage.Evaluate(d.Pair, s, now)
	if err != nil {
		d.ticks = 0
		if errors.Is(err, arbitrage.ErrNoOpportunity) {
			return nil
		}
		return err
	}
	dir := o.Legs[0].Venue + "/" + o.Legs[0].Outcome
	if !o.ObservedAt.After(d.lastObservation) {
		return nil
	}
	if dir != d.direction || o.ObservedAt.Sub(d.lastObservation) > time.Duration(d.Pair.MaxAgeMS)*time.Millisecond {
		d.ticks = 0
	}
	d.lastObservation = o.ObservedAt
	d.direction = dir
	d.ticks++
	if d.ticks < d.ConfirmTicks || now.Sub(d.lastSent) < time.Duration(d.CooldownMS)*time.Millisecond {
		return nil
	}
	e := monitor.Report(o)
	if d.lastID == e.EventID {
		return nil
	}
	if err = d.send(e); err != nil {
		return err
	}
	d.lastID = e.EventID
	d.lastSent = now
	return nil
}

func run(ctx context.Context, args []string, out io.Writer) error {
	f := flag.NewFlagSet("aegiss-monitor", flag.ContinueOnError)
	file := f.String("config", "", "operator-reviewed pair JSON")
	replay := f.String("replay", "", "offline snapshots NDJSON, never sends events")
	endpoint := f.String("publish", "", "explicit Aegiss event endpoint (default stdout)")
	once := f.Bool("once", false, "read one snapshot and exit")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *file == "" || f.NArg() != 0 || (*replay != "" && *endpoint != "") {
		return errors.New("require -config, and never combine -replay with -publish")
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	d := detector{}
	if err = decode(raw, &d.settings); err != nil {
		return err
	}
	if err = d.Pair.Validate(); err != nil {
		return err
	}
	if d.PollMS == 0 {
		d.PollMS = 2000
	}
	if d.ConfirmTicks == 0 {
		d.ConfirmTicks = 1
	}
	if d.PollMS < 500 || d.PollMS > 3600000 || d.ConfirmTicks < 1 || d.ConfirmTicks > 1000 || d.CooldownMS < 0 || d.CooldownMS > 86400000 {
		return errors.New("invalid monitor cadence")
	}
	encoder := json.NewEncoder(out)
	d.send = func(e monitor.Envelope) error { return encoder.Encode(e) }
	if *replay != "" {
		input, err := os.Open(*replay)
		if err != nil {
			return err
		}
		defer input.Close()
		scanner := bufio.NewScanner(input)
		scanner.Buffer(nil, 4<<20)
		var last int64
		for scanner.Scan() {
			var s arbfeed.Snapshot
			if err = decode(scanner.Bytes(), &s); err != nil {
				return err
			}
			if s.Sequence <= last {
				return errors.New("out of order replay")
			}
			if s.Sequence != last+1 {
				d.ticks = 0
			}
			last = s.Sequence
			var now time.Time
			for _, book := range s.Books {
				if book.At.After(now) {
					now = book.At
				}
			}
			if err = d.consume(s, now); err != nil {
				return err
			}
			if *once {
				break
			}
		}
		if last == 0 {
			return errors.New("empty replay")
		}
		return scanner.Err()
	}
	if *endpoint != "" {
		pub, err := monitor.NewPublisher(*endpoint, os.Getenv("AEGISS_EXTENSION_TOKEN"))
		if err != nil {
			return err
		}
		d.send = func(e monitor.Envelope) error { return pub.Send(ctx, e) }
	}
	if d.Stream != "" {
		streamCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var last int64
		var done bool
		err = arbfeed.Stream(streamCtx, d.Stream, func(s arbfeed.Snapshot) error {
			if last+1 != s.Sequence {
				d.ticks = 0
			}
			last = s.Sequence
			err := d.consume(s, time.Now())
			if *once && err == nil {
				done = true
				cancel()
			}
			return err
		})
		if done {
			return nil
		}
		return err
	}
	for ctx.Err() == nil {
		snap, e := arbfeed.Poll(ctx, d.Pair.KSTicker, d.Pair.PMYes, d.Pair.PMNo)
		if e == nil {
			e = d.consume(snap, time.Now())
		}
		if *once {
			return e
		}
		if e != nil {
			d.ticks = 0
			log.Print("snapshot or delivery unavailable, retrying on next poll")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(d.PollMS) * time.Millisecond):
		}
	}
	return ctx.Err()
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
