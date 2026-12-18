package runstore

import (
	"errors"
	"testing"
	"time"
)

func TestSettingsRoleBatchAndRecording(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test")); err != nil {
		t.Fatal(err)
	}
	profile := &LLMProfile{Name: "zero", Format: "openai", APIKey: "fixture", Model: "local", Priced: true, PoolExclude: true}
	id, err := store.SaveLLMProfile(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	profile, err = store.GetLLMProfile(ctx, id)
	if err != nil || !profile.Priced || profile.PoolExclude {
		t.Fatalf("explicit zero price or primary route lost: %v", err)
	}
	for _, key := range []string{"", "changed"} {
		profile.APIKey = key
		profile.Priced = false
		if _, err = store.SaveLLMProfile(ctx, profile); err != nil {
			t.Fatal(err)
		}
		saved, err := store.GetLLMProfile(ctx, id)
		if err != nil || saved.Priced {
			t.Fatalf("expected unpriced: %v", err)
		}
	}
	p, err := store.CreateProject(ctx, "Settings", "settings")
	if err != nil {
		t.Fatal(err)
	}
	slot, err := store.SaveAgentRole(ctx, p.ID, AgentRole{Key: "worker.2", Kind: "worker", Label: "Custom", Tools: AgentTools{}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate stale legacy slot data. It must neither route nor lock the model.
	if _, err := pool.ExecContext(ctx, `UPDATE public.agent_versions SET model='old',model_locked=true WHERE project_id=$1 AND role_key=$2`, p.ID, slot.Key); err != nil {
		t.Fatal(err)
	}
	batch := []RoleModel{{Key: "main", Version: 1}, {Key: "worker", Version: 2, Model: "fixed", Locked: true}}
	if _, err := store.SaveRoleModels(ctx, batch); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	batch[1].Version = 1
	result, err := store.SaveRoleModels(ctx, batch)
	if err != nil || len(result) != 2 || result[0].Version != 2 {
		t.Fatalf("batch: %+v %v", result, err)
	}
	other, err := store.CreateProject(ctx, "Other", "other")
	if err != nil {
		t.Fatal(err)
	}
	for _, project := range []int64{p.ID, other.ID} {
		roles, err := store.ListAgentRoles(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, r := range roles {
			if r.Kind == "worker" && (r.Model != "fixed" || !r.Locked) {
				t.Fatalf("worker: %+v", r)
			}
			if r.Key == slot.Key {
				found = r.Tools != nil && r.Version == 1 && r.Label == "Custom"
			}
		}
		if found != (project == p.ID) {
			t.Fatalf("slot metadata: %+v", roles)
		}
	}
	refs, err := store.ModelBindings(ctx)
	if err != nil || len(refs) != 1 || refs[0].Model != "fixed" || !refs[0].Locked {
		t.Fatalf("refs: %+v %v", refs, err)
	}
	locked := &LLMProfile{Name: "fixed", Model: "upstream", Format: "openai", APIKey: "test"}
	lockedID, err := store.SaveLLMProfile(ctx, locked)
	if err != nil {
		t.Fatal(err)
	}
	locked.Name = "rename"
	if _, err = store.SaveLLMProfile(ctx, locked); !errors.Is(err, ErrLockedModel) {
		t.Fatalf("rename: %v", err)
	}
	if err = store.DeleteLLMProfile(ctx, lockedID); !errors.Is(err, ErrLockedModel) {
		t.Fatalf("delete: %v", err)
	}
	if err := store.ReorderModels(ctx, []RouteChange{{ID: lockedID, From: 0, To: 3}, {ID: id, From: 0, To: 4}}); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	if got, err := store.GetLLMProfile(ctx, lockedID); err != nil || got.Priority != 0 {
		t.Fatal("priority transaction did not roll back")
	}
	if err := store.SetRecording(ctx, true, 15); err != nil {
		t.Fatal(err)
	}
	enabled, until, err := store.RecordingStatus(ctx)
	if err != nil || !enabled || until == nil || !until.After(time.Now()) {
		t.Fatalf("status: %v %v %v", enabled, until, err)
	}
	if _, err = pool.ExecContext(ctx, "UPDATE public.system_settings SET value='2000-01-01T00:00:00Z' WHERE key='llm_record_until'"); err != nil {
		t.Fatal(err)
	}
	if store.LLMRecordingEnabled(ctx) {
		t.Fatal("expired recording still active")
	}
	for _, status := range []string{"ok", "error"} {
		if err := store.InsertLLMRecord(ctx, &LLMRecord{ProjectID: &p.ID, Model: "example", Status: status, SessionID: "one"}); err != nil {
			t.Fatal(err)
		}
	}
	_, total, err := store.FilterLLMRecords(ctx, p.ID, 0, "example", "one", 0, 40, RecordFilter{Status: "error", From: time.Now().Add(-time.Hour), To: time.Now().Add(time.Hour)})
	if err != nil || total != 1 {
		t.Fatalf("filtered rows %d: %v", total, err)
	}
}
