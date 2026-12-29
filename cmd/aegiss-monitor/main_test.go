package main

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/wingbywings/Aegiss/internal/monitor"
	"testing"
)

func TestReplay(t *testing.T) {
	var out bytes.Buffer
	args := []string{"-config", "testdata/pair.json", "-replay", "testdata/quotes.ndjson"}
	if err := run(context.Background(), args, &out); err != nil {
		t.Fatal(err)
	}
	var e monitor.Envelope
	if err := json.Unmarshal(out.Bytes(), &e); err != nil || e.Payload.NetMicros != 602000 || len(e.EventID) != 64 || e.ObservedAt.Second() != 2 {
		t.Fatal(err, out.String())
	}
	if err := run(context.Background(), append(args, "-publish", "https://example.invalid"), &out); err == nil {
		t.Fatal("replay may not publish")
	}
}
