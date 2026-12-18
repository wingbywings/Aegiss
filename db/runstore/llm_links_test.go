package runstore

import (
	"errors"
	"testing"
)

func TestLinkInstanceModels(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	profiles := []LLMProfile{
		{InstanceModelID: "LLM_FALLBACK", Name: "first", Model: "first", Format: "openai", APIKey: "private", Proxy: "private", BaseURL: "private"},
		{InstanceModelID: "LLM", Name: "second", Model: "second", Format: "gemini", APIKey: "private"},
		{InstanceModelID: "LLM_ALTERNATE", Name: "manual", Model: "manual", Format: "anthropic", PoolExclude: true},
	}
	for _, want := range []int{3, 0} {
		n, err := store.LinkInstanceModels(ctx, profiles)
		if err != nil || n != want {
			t.Fatalf("added=%d want=%d err=%v", n, want, err)
		}
	}
	got, err := store.AllKeyedLLMProfiles(ctx)
	if err != nil || len(got) != 3 {
		t.Fatalf("profiles=%d err=%v", len(got), err)
	}
	for i, row := range got {
		if row.InstanceModelID != profiles[i].InstanceModelID || row.IsDefault != (i == 0) || row.PoolExclude != (i == 2) || row.APIKey != "" || row.BaseURL != "" || row.Proxy != "" {
			t.Fatalf("unexpected link at %d", i)
		}
	}
	if err := store.SetLLMRoute(ctx, got[1].ID, 8, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveLLMProfile(ctx, got[1]); !errors.Is(err, ErrLLMProfileNotFound) {
		t.Fatalf("overwrote link: %v", err)
	}
	if err := store.ActivateLLMProfile(ctx, got[2].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := store.LinkInstanceModels(ctx, profiles); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	rows, err := store.ListLLMProfiles(ctx)
	if err != nil || len(rows) != 3 || rows[0].ID != got[2].ID || rows[1].Priority != 8 || !rows[1].PoolExclude {
		t.Fatalf("routing lost: %v", err)
	}
	_, err = store.LinkInstanceModels(ctx, []LLMProfile{
		{InstanceModelID: "new", Name: "third", Model: "third", Format: "openai"},
		{InstanceModelID: "conflict", Name: "first", Model: "different", Format: "openai"},
	})
	if !errors.Is(err, ErrModelConflict) {
		t.Fatal(err)
	}
	rows, err = store.ListLLMProfiles(ctx)
	if err != nil || len(rows) != 3 {
		t.Fatalf("partial import: %d %v", len(rows), err)
	}
}

func TestSyncInstanceModels(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	webID, err := store.SaveLLMProfile(ctx, &LLMProfile{Name: "same", Model: "web", Format: "openai", APIKey: "web-key"})
	if err != nil {
		t.Fatal(err)
	}
	profiles := []LLMProfile{
		{InstanceModelID: "LLM", Name: "same", Model: "same", Format: "openai", APIKey: "secret", BaseURL: "private", Proxy: "private"},
		{InstanceModelID: "LLM_FALLBACK", Name: "backup", Model: "backup", Format: "gemini", APIKey: "secret"},
	}
	if err := store.SyncInstanceModels(ctx, profiles, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err := store.AllKeyedLLMProfiles(ctx)
	if err != nil || len(rows) != 3 || rows[0].ID != webID || !rows[0].IsDefault || rows[0].APIKey != "web-key" {
		t.Fatalf("Web default lost: %v", err)
	}
	linked := rows[1]
	if linked.Name == "same" || linked.InstanceModelID != "LLM" || linked.APIKey != "" || linked.BaseURL != "" || linked.Proxy != "" {
		t.Fatal("duplicate name or copied connection data")
	}
	edit := &LinkedModelSettings{ID: linked.ID, InstanceModelID: "LLM", Name: "renamed", RatePerMinute: 35, PoolExclude: true}
	fail := errors.New("settings write failed")
	if err := store.SyncInstanceModels(ctx, profiles, edit, func() error { return fail }); !errors.Is(err, fail) {
		t.Fatal(err)
	}
	unchanged, err := store.GetLLMProfile(ctx, linked.ID)
	if err != nil || unchanged.Name != linked.Name {
		t.Fatalf("failed update did not roll back: %v", err)
	}
	if err := store.SyncInstanceModels(ctx, profiles, edit, nil); err != nil {
		t.Fatal(err)
	}
	profiles[0].Model = "v2"
	profiles[0].APIKey = "rotated"
	if err := store.SyncInstanceModels(ctx, profiles, nil, nil); err != nil {
		t.Fatal(err)
	}
	rows, err = store.AllKeyedLLMProfiles(ctx)
	if err != nil || len(rows) != 3 || rows[0].ID != webID || rows[1].ID != linked.ID ||
		rows[1].Model != "v2" || rows[1].Name != "renamed" || rows[1].RatePerMinute != 35 ||
		rows[1].Priority != linked.Priority || !rows[1].PoolExclude || rows[1].APIKey != "" {
		t.Fatalf("sync did not preserve edits: %v", err)
	}
}

func TestLLMOrderAndDisable(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	env := []LLMProfile{{InstanceModelID: "LLM", Name: "env", Format: "openai", Model: "one"}}
	if err := store.SyncInstanceModels(ctx, env, nil, nil); err != nil {
		t.Fatal(err)
	}
	primary, err := store.ActiveLLMProfile(ctx)
	if err != nil || primary == nil {
		t.Fatal(err)
	}
	web := &LLMProfile{Name: "web", Model: "two", Format: "openai", APIKey: "web-key"}
	id, err := store.SaveLLMConnection(ctx, web)
	if err != nil {
		t.Fatal(err)
	}
	manual, err := store.SaveLLMConnection(ctx, &LLMProfile{Name: "manual", Model: "three", Format: "openai", APIKey: "key", PoolExclude: true})
	if err != nil {
		t.Fatal(err)
	}
	old, next := []int64{primary.ID, id}, []int64{id, primary.ID}
	for _, bad := range [][]int64{{id, id}, {id, manual}, {id}} {
		if err := store.SetLLMOrder(ctx, old, bad); !errors.Is(err, ErrAegissStale) {
			t.Fatal(err)
		}
	}
	if err := store.SetLLMOrder(ctx, old, next); err != nil {
		t.Fatal(err)
	}
	if err := store.SetLLMOrder(ctx, old, old); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	if err := store.SetLLMDisabled(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	web.Name = "edited"
	if _, err := store.SaveLLMConnection(ctx, web); err != nil {
		t.Fatal(err)
	}
	rows, err := store.AllKeyedLLMProfiles(ctx)
	if err != nil || len(rows) != 2 || rows[0].ID != primary.ID || rows[1].ID != manual {
		t.Fatalf("disabled Web model selected: %v", err)
	}
	if err := store.SetLLMDisabled(ctx, primary.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := store.SyncInstanceModels(ctx, env, nil, nil); err != nil {
		t.Fatal(err)
	}
	if pool, err := store.PoolLLMProfiles(ctx); err != nil || len(pool) != 0 {
		t.Fatalf("disabled models included after sync: %v", err)
	}
	if active, err := store.ActiveLLMProfile(ctx); err != nil || active != nil {
		t.Fatalf("unexpected primary: %v", err)
	}
	all, err := store.ListLLMProfiles(ctx)
	if err != nil || len(all) != 3 || !all[0].Disabled || !all[0].IsDefault || all[0].ID != id || !all[1].Disabled || !all[2].PoolExclude {
		t.Fatalf("lost order or status: %v", err)
	}
	for _, n := range next {
		if err := store.SetLLMDisabled(ctx, n, false); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := store.PoolLLMProfiles(ctx)
	if err != nil || len(pool) != 2 || pool[0].ID != id || pool[1].ID != primary.ID || pool[0].Priority <= pool[1].Priority {
		t.Fatalf("order lost: %v", err)
	}
}
