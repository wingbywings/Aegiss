package wallet

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditShardingSyncAndPagination(t *testing.T) {
	dir := t.TempDir()
	// Small shard size to verify rolling shard creation.
	store := NewAuditStore(dir, 300)

	ws := filepath.Join(dir, "tasks", "42")
	wsAuditDir := filepath.Join(ws, ".wallet-audit")
	if err := os.MkdirAll(wsAuditDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wsShard := filepath.Join(wsAuditDir, "audit-2026-12-23-001.jsonl")
	events := []AuditEvent{
		{
			EventID:       "ev-1",
			Timestamp:     "2026-12-23T10:00:00Z",
			Action:        "init",
			WalletAlias:   "research-1",
			WalletAddress: "0xabc",
			Status:        "ok",
		},
		{
			EventID:       "ev-2",
			Timestamp:     "2026-12-23T10:01:00Z",
			Action:        "swap",
			WalletAlias:   "research-1",
			WalletAddress: "0xabc",
			Chain:         "base",
			Status:        "ok",
			TxHash:        "0xdeadbeef",
			Error:         "private_key=0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80",
		},
		{
			EventID:       "ev-3",
			Timestamp:     "2026-12-23T10:02:00Z",
			Action:        "transfer",
			WalletAlias:   "research-1",
			WalletAddress: "0xabc",
			Chain:         "sol",
			Status:        "error",
			Error:         "insufficient balance",
		},
	}
	var buf strings.Builder
	for _, ev := range events {
		raw, _ := json.Marshal(ev)
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(wsShard, []byte(buf.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := store.SyncFromWorkspaces(7, []string{ws}); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	// Second sync must be idempotent.
	if err := store.SyncFromWorkspaces(7, []string{ws}); err != nil {
		t.Fatalf("second sync: %v", err)
	}

	page, err := store.Query(7, AuditFilter{Page: 1, PageSize: 2})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if page.Total != 3 {
		t.Fatalf("expected 3 events, got %d", page.Total)
	}
	if len(page.Shards) < 2 {
		t.Fatalf("expected shard rollover to create >=2 shards, got %d", len(page.Shards))
	}
	if len(page.Items) != 2 || page.Items[0].EventID != "ev-3" {
		t.Fatalf("unexpected page items: %+v", page.Items)
	}

	swaps, err := store.Query(7, AuditFilter{Action: "swap"})
	if err != nil {
		t.Fatalf("Query swap: %v", err)
	}
	if swaps.Total != 1 {
		t.Fatalf("expected 1 swap event, got %d", swaps.Total)
	}
	if strings.Contains(swaps.Items[0].Error, "ac0974be") {
		t.Fatalf("expected secret redacted in audit error, got %q", swaps.Items[0].Error)
	}
}
