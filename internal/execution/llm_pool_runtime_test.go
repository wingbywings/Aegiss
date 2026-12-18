package execution

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/llmpool"
)

func openStage1TestStore(t *testing.T) (context.Context, *db.AegissStore) {
	t.Helper()
	dsn := os.Getenv("AEGISS_INTEGRATION_DSN")
	if dsn == "" {
		t.Skip("set AEGISS_INTEGRATION_DSN to run PG integration tests")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	name := "aegiss_s1_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	if len(name) > 55 {
		name = name[:55]
	}
	dbIdent := pgx.Identifier{name}.Sanitize()
	_, _ = admin.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbIdent)
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+dbIdent); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+dbIdent) })

	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	store, err := db.OpenAegiss(ctx, dsn+sep+"dbname="+name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return ctx, store
}

func TestPGLLMProfilesPoolFailoverAndRedactedRecording(t *testing.T) {
	ctx, store := openStage1TestStore(t)

	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":"insufficient_quota"}`))
	}))
	defer badSrv.Close()

	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello SECRET_VAL\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":4}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer goodSrv.Close()

	p1 := &db.LLMProfile{
		Name: "primary-exhausted", Format: "openai", BaseURL: badSrv.URL, Model: "m1",
		APIKey: "k1", IsDefault: true, Streaming: true,
	}
	if _, err := store.SaveLLMProfile(ctx, p1); err != nil {
		t.Fatal(err)
	}
	p2 := &db.LLMProfile{
		Name: "backup-ok", Format: "openai", BaseURL: goodSrv.URL, Model: "m2",
		APIKey: "k2", Priority: 10, Streaming: true,
	}
	if _, err := store.SaveLLMProfile(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLLMRecordingEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}

	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	proj, err := store.CreateProject(ctx, "Stage1Proj", "s1-proj")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an upgrade from a custom cooldown. The fixed one-minute
	// cooldown must apply and must survive rebuilding the registry.
	if err := store.SetSystemSetting(ctx, "llm_retry_policy", `{"breaker":{"attempts":1,"interval_ms":10}}`); err != nil {
		t.Fatal(err)
	}
	health := NewLLMHealthRegistry(ctx, store)
	engine := Engine{
		Store:       store,
		LLMHealth:   health,
		LLMLimiters: NewLimiterCache(),
		ProjectRedactor: func(context.Context, int64) (func(string) string, error) {
			return func(s string) string { return strings.ReplaceAll(s, "SECRET_VAL", "[REDACTED]") }, nil
		},
	}

	pool, models := engine.ResolveLLMPool(ctx, db.AgentRole{})
	if pool == nil || len(models) != 2 {
		t.Fatalf("pool=%v len=%d", pool, len(models))
	}

	callCtx, capt := withCallCapture(ctx, "s1-session")
	msg, _, usage, err := invokeModelCall(callCtx, pool, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("say SECRET_VAL")}}, true)
	if err != nil {
		t.Fatalf("failover stream failed: %v", err)
	}
	if !strings.Contains(msg.Text(), "hello") {
		t.Fatalf("unexpected text %q", msg.Text())
	}
	if !health.IsOpen(p1.ID) {
		t.Fatal("expected primary exhausted profile to be tripped open in llmpool registry")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		restored := NewLLMHealthRegistry(ctx, store).Get(p1.ID)
		if restored.Trips == 1 {
			if d := time.Until(restored.OpenUntil); d < 50*time.Second || d > time.Minute {
				t.Fatalf("restored cooldown = %v", d)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("breaker cooldown was not persisted")
		}
		time.Sleep(10 * time.Millisecond)
	}

	engine.RecordLLMWire(ctx, proj.ID, 0, "s1-session", "planner", "backup-ok", "m2", 15, usage, `{"prompt":"SECRET_VAL"}`, msg.Text(), capt, nil)
	recs, total, err := store.ListLLMRecords(ctx, proj.ID, 0, "", "", 0, 10)
	if err != nil || total != 1 || len(recs) != 1 {
		t.Fatalf("recs=%+v total=%d err=%v", recs, total, err)
	}
	full, err := store.GetLLMRecord(ctx, recs[0].ID)
	if err != nil || full == nil {
		t.Fatalf("GetLLMRecord err=%v", err)
	}
	if strings.Contains(full.RequestBody+full.ResponseBody+full.RawRequest+full.RawResponse, "SECRET_VAL") {
		t.Fatalf("secret leaked in llm_record: %+v", full)
	}
	if !strings.Contains(full.RawResponse, "[REDACTED]") {
		t.Fatalf("expected redacted raw response, got %q", full.RawResponse)
	}

	var _ = llmpool.RankActive
	var _ = sql.ErrNoRows
}

func TestPGDisabledModelsSkipPinnedSelections(t *testing.T) {
	ctx, store := openStage1TestStore(t)
	env := []db.LLMProfile{{Name: "env", InstanceModelID: "LLM", Model: "one", Format: "openai", APIKey: "env-key"}}
	if err := store.SyncInstanceModels(ctx, env, nil, nil); err != nil {
		t.Fatal(err)
	}
	primary, err := store.ActiveLLMProfile(ctx)
	if err != nil || primary == nil {
		t.Fatal(err)
	}
	webID, err := store.SaveLLMConnection(ctx, &db.LLMProfile{Name: "web", Model: "two", Format: "openai", APIKey: "key"})
	if err != nil {
		t.Fatal(err)
	}
	e := Engine{Store: store, InstanceProfiles: env, PlanningModels: []PlanningModel{{Name: "raw"}}}
	if err := store.SetLLMDisabled(ctx, primary.ID, true); err != nil {
		t.Fatal(err)
	}
	for _, chat := range []*db.Conversation{{InstanceModelID: "LLM"}, {LLMProfileID: &primary.ID}} {
		if _, models := e.ResolveChatPool(ctx, chat); len(models) != 1 || models[0].ProfileID != webID {
			t.Fatal("pinned chat did not skip disabled profile")
		}
	}
	if models := e.ResolvePlanningModels(ctx, db.AgentRole{Model: "env", Locked: true}); len(models) != 0 {
		t.Fatal("locked role bypassed disable")
	}
	if models := e.ResolvePlanningModels(ctx, db.AgentRole{Model: "env"}); len(models) != 1 || models[0].ProfileID != webID {
		t.Fatal("preferred role did not fall back")
	}
	if err := store.SetLLMDisabled(ctx, webID, true); err != nil {
		t.Fatal(err)
	}
	if len(e.ResolveAllPlanningModels(ctx)) != 0 {
		t.Fatal("raw configuration bypassed disabled profiles")
	}
}
