package runstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestExtensionThrottleAndRestore(t *testing.T) {
	ctx, s, dsn, p := gitFixture(t)
	ext, token, err := s.CreateExtension(ctx, p, "fixture", "changes.v1")
	requireP0(t, err)
	now := time.Now().UTC()
	in := ExtensionEnvelope{Topic: ext.Topic, Schema: 1, ObservedAt: now, ExpiresAt: now.Add(time.Minute), Payload: json.RawMessage(`{"value":1}`)}
	for i := range 121 {
		in.EventID = fmt.Sprint(i)
		_, err = s.ReceiveExtensionEvent(ctx, ext.ID, token, in, now)
		if i < 120 {
			requireP0(t, err)
		} else if !errors.Is(err, ErrExtensionRate) {
			t.Fatal(err)
		}
	}
	restored := restoreGitFixture(t, ctx, dsn, p)
	entries, err := restored.Extensions(ctx, p)
	requireP0(t, err)
	if len(entries) != 1 || entries[0].Enabled {
		t.Fatal(entries)
	}
	if _, err = restored.ReceiveExtensionEvent(ctx, ext.ID, token, in, now); !errors.Is(err, ErrExtensionToken) {
		t.Fatal(err)
	}
}

func TestDeleteExtensionGuardsAndHistory(t *testing.T) {
	ctx, s, _, p := gitFixture(t)
	now := time.Now().UTC().Truncate(time.Second)

	other, err := s.CreateProject(ctx, "Other", "other")
	requireP0(t, err)
	ext, _, err := s.CreateExtension(ctx, p, "del-ext", "bridge.v1")
	requireP0(t, err)

	// Stale revision and wrong project/missing ID checks.
	if err = s.DeleteExtension(ctx, p, ext.ID, ext.Revision+1); !errors.Is(err, ErrAegissStale) {
		t.Fatalf("want ErrAegissStale, got %v", err)
	}
	if err = s.DeleteExtension(ctx, other.ID, ext.ID, ext.Revision); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("want sql.ErrNoRows for wrong project, got %v", err)
	}
	if err = s.DeleteExtension(ctx, p, ext.ID+9999, 1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("want sql.ErrNoRows for missing extension, got %v", err)
	}

	requireP0(t, s.DeleteExtension(ctx, p, ext.ID, ext.Revision))

	// Recreating with the same name succeeds.
	recreated, _, err := s.CreateExtension(ctx, p, "del-ext", "bridge.v1")
	requireP0(t, err)
	if recreated.ID == ext.ID {
		t.Fatal("expected new extension id")
	}

	// Event trigger with both a started derived execution and a waiting fire.
	root, err := s.CreateExploration(ctx, p, nil, "Root", "watch", 1, 0)
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, root.ID, "cancelled", ""))
	evExt, evToken, err := s.CreateExtension(ctx, p, "events-ext", "changes.v1")
	requireP0(t, err)
	cfg := TriggerConfig{Kind: "event", ExtensionID: evExt.ID, Topic: evExt.Topic, MinSeconds: 1, Limits: m3Config().Limits}
	sub, err := s.SaveTaskTrigger(ctx, p, root.ID, cfg, now)
	requireP0(t, err)
	sub, err = s.SwitchTaskTrigger(ctx, p, sub.ID, sub.Revision, true, now)
	requireP0(t, err)

	_, err = s.ReceiveExtensionEvent(ctx, evExt.ID, evToken, ExtensionEnvelope{
		Topic:      evExt.Topic,
		Schema:     1,
		EventID:    "ev-started",
		ObservedAt: now,
		ExpiresAt:  now.Add(time.Minute),
		Payload:    json.RawMessage(`{"n":1}`),
	}, now)
	requireP0(t, err)
	pending, err := s.PendingExtensionFires(ctx)
	requireP0(t, err)
	if len(pending) != 1 {
		t.Fatalf("expected 1 waiting fire, got %v", pending)
	}
	startedFire, err := s.DispatchExtensionFire(ctx, p, pending[0][1], now, nil)
	requireP0(t, err)
	if startedFire.Task == 0 || startedFire.State != "started" {
		t.Fatalf("unexpected started fire: %+v", startedFire)
	}

	later := now.Add(2 * time.Second)
	_, err = s.ReceiveExtensionEvent(ctx, evExt.ID, evToken, ExtensionEnvelope{
		Topic:      evExt.Topic,
		Schema:     1,
		EventID:    "ev-waiting",
		ObservedAt: later,
		ExpiresAt:  later.Add(time.Minute),
		Payload:    json.RawMessage(`{"n":2}`),
	}, later)
	requireP0(t, err)
	pending, err = s.PendingExtensionFires(ctx)
	requireP0(t, err)
	if len(pending) != 1 {
		t.Fatalf("expected 1 waiting fire before delete, got %v", pending)
	}
	waitingID := pending[0][1]

	requireP0(t, s.DeleteExtension(ctx, p, evExt.ID, evExt.Revision))

	var enabled bool
	var trigRev int64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT enabled,revision FROM public.workbench_triggers WHERE id=$1`, sub.ID).Scan(&enabled, &trigRev))
	if enabled || trigRev != sub.Revision+1 {
		t.Fatalf("expected disabled trigger with bumped revision, got enabled=%v rev=%d (was %d)", enabled, trigRev, sub.Revision)
	}

	var wState, wReason string
	var wEvent sql.NullInt64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state,reason,extension_event_id FROM public.research_fires WHERE id=$1`, waitingID).Scan(&wState, &wReason, &wEvent))
	if wState != "skipped" || wReason != "extension_deleted" || wEvent.Valid {
		t.Fatalf("unexpected waiting fire after delete: state=%s reason=%s event=%v", wState, wReason, wEvent)
	}

	var sState string
	var sExp, sEvent sql.NullInt64
	requireP0(t, s.pool.QueryRowContext(ctx, `SELECT state,exploration_id,extension_event_id FROM public.research_fires WHERE id=$1`, startedFire.ID).Scan(&sState, &sExp, &sEvent))
	if sState != "started" || !sExp.Valid || sExp.Int64 != startedFire.Task || sEvent.Valid {
		t.Fatalf("unexpected started fire after delete: state=%s exp=%v event=%v", sState, sExp, sEvent)
	}

	// Derived exploration must remain grouped under its root task, not orphaned.
	tasks, err := s.WorkbenchTasks(ctx, p)
	requireP0(t, err)
	for _, item := range tasks {
		if item.Key == fmt.Sprintf("react:%d", startedFire.Task) {
			t.Fatalf("derived exploration surfaced as orphaned root task: %+v", item)
		}
	}
	execs, err := s.WorkbenchExecutions(ctx, p, fmt.Sprintf("react:%d", root.ID))
	requireP0(t, err)
	if len(execs) != 2 {
		t.Fatalf("expected root + derived executions, got %+v", execs)
	}
}

func TestExtensionByTokenAndListEvents(t *testing.T) {
	ctx, s, _, p := gitFixture(t)
	now := time.Now().UTC().Truncate(time.Second)

	other, err := s.CreateProject(ctx, "Other2", "other2")
	requireP0(t, err)
	ext, token, err := s.CreateExtension(ctx, p, "mcp-ext", "changes.v1")
	requireP0(t, err)

	// Malformed / unknown tokens fail closed.
	if _, err = s.ExtensionByToken(ctx, "ext_short"); !errors.Is(err, ErrExtensionToken) {
		t.Fatalf("expected ErrExtensionToken for short token, got %v", err)
	}
	if _, err = s.ExtensionByToken(ctx, "aegiss_mcp_invalid"); !errors.Is(err, ErrExtensionToken) {
		t.Fatalf("expected ErrExtensionToken for wrong prefix, got %v", err)
	}

	got, err := s.ExtensionByToken(ctx, token)
	requireP0(t, err)
	if got.ID != ext.ID || got.Project != p || got.Topic != ext.Topic {
		t.Fatalf("unexpected extension from token: %+v", got)
	}

	// Wrong project or missing extension returns sql.ErrNoRows.
	if _, err = s.ListExtensionEvents(ctx, other.ID, ext.ID, 20); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for wrong project, got %v", err)
	}
	if _, err = s.ListExtensionEvents(ctx, p, ext.ID+9999, 20); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected sql.ErrNoRows for missing extension, got %v", err)
	}

	// Ingest two events and bind a trigger so fire_count reflects enqueueing.
	root, err := s.CreateExploration(ctx, p, nil, "Root", "watch", 1, 0)
	requireP0(t, err)
	requireP0(t, s.SetExplorationStatus(ctx, root.ID, "cancelled", ""))
	sub, err := s.SaveTaskTrigger(ctx, p, root.ID, TriggerConfig{Kind: "event", ExtensionID: ext.ID, Topic: ext.Topic, MinSeconds: 1, Limits: m3Config().Limits}, now)
	requireP0(t, err)
	_, err = s.SwitchTaskTrigger(ctx, p, sub.ID, sub.Revision, true, now)
	requireP0(t, err)

	_, err = s.ReceiveExtensionEvent(ctx, ext.ID, token, ExtensionEnvelope{
		EventID: "ev-old", Topic: ext.Topic, Schema: 1, ObservedAt: now, ExpiresAt: now.Add(time.Minute), Payload: json.RawMessage(`{"seq":1}`),
	}, now)
	requireP0(t, err)
	_, err = s.ReceiveExtensionEvent(ctx, ext.ID, token, ExtensionEnvelope{
		EventID: "ev-new", Topic: ext.Topic, Schema: 1, ObservedAt: now.Add(time.Second), ExpiresAt: now.Add(2 * time.Minute), Payload: json.RawMessage(`{"seq":2}`),
	}, now.Add(time.Second))
	requireP0(t, err)

	events, err := s.ListExtensionEvents(ctx, p, ext.ID, 20)
	requireP0(t, err)
	if len(events) != 2 || events[0].EventID != "ev-new" || events[1].EventID != "ev-old" || events[0].FireCount != 1 || events[1].FireCount != 1 {
		t.Fatalf("unexpected events list: %+v", events)
	}

	// Rotation invalidates the old token and activates the new token.
	ext, newToken, err := s.ChangeExtension(ctx, p, ext.ID, ext.Revision, true)
	requireP0(t, err)
	if _, err = s.ExtensionByToken(ctx, token); !errors.Is(err, ErrExtensionToken) {
		t.Fatalf("expected old token invalidated after rotate, got %v", err)
	}
	got, err = s.ExtensionByToken(ctx, newToken)
	requireP0(t, err)
	if got.Revision != ext.Revision {
		t.Fatalf("unexpected revision after rotate: %+v", got)
	}

	// Revocation and deletion invalidate the token.
	ext, _, err = s.ChangeExtension(ctx, p, ext.ID, ext.Revision, false)
	requireP0(t, err)
	if _, err = s.ExtensionByToken(ctx, newToken); !errors.Is(err, ErrExtensionToken) {
		t.Fatalf("expected token invalidated after revoke, got %v", err)
	}
	ext, latestToken, err := s.ChangeExtension(ctx, p, ext.ID, ext.Revision, true)
	requireP0(t, err)
	requireP0(t, s.DeleteExtension(ctx, p, ext.ID, ext.Revision))
	if _, err = s.ExtensionByToken(ctx, latestToken); !errors.Is(err, ErrExtensionToken) {
		t.Fatalf("expected token invalidated after delete, got %v", err)
	}
}
