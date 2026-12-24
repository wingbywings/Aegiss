package runstore

import (
	"errors"
	"strings"
	"testing"
)

func TestP15ResearchBrief(t *testing.T) {
	valid := func() ResearchBrief {
		return ResearchBrief{Title: " 研究 ", Subjects: []string{"价格, 基础版", "A:B"}, Metrics: []string{"月费"}, Sources: []string{"https://example.org:8443/a,b"}}
	}
	b := valid()
	scope, err := b.Scope()
	if err != nil || len(scope.Products) != 2 || scope.Products[0].Name != "价格, 基础版" || scope.Sources[0].ID != "s1" || b.Title != "研究" {
		t.Fatal(scope, err)
	}
	// Relaxed boundary values should pass.
	edge := valid()
	edge.Subjects = []string{strings.Repeat("字", MaxResearchItemName)}
	edge.Metrics = []string{strings.Repeat("标", MaxResearchItemName)}
	edge.Instructions = strings.Repeat("说", MaxResearchInstructions)
	if _, err := edge.Scope(); err != nil {
		t.Fatalf("expected relaxed boundary values to pass, got %v", err)
	}
	for _, mutate := range []func(*ResearchBrief){
		func(b *ResearchBrief) { b.Subjects = nil },
		func(b *ResearchBrief) { b.Subjects = []string{strings.Repeat("字", MaxResearchItemName+1)} },
		func(b *ResearchBrief) { b.Metrics = []string{"a", " A "} },
		func(b *ResearchBrief) { b.Metrics = []string{" "} },
		func(b *ResearchBrief) { b.Instructions = strings.Repeat("字", MaxResearchInstructions+1) },
		func(b *ResearchBrief) { b.Weekly = &ResearchWeek{0, "12:33"} },
		func(b *ResearchBrief) { b.Weekly = &ResearchWeek{1, "24:01"} },
	} {
		b := valid()
		mutate(&b)
		if _, err := b.Scope(); err == nil {
			t.Fatal("accepted bad brief")
		}
	}
	for _, src := range []string{"", "file:///x", "https://a.com/q?token=x", "https://me@host/", "https://site/#section", "https://host/a b"} {
		b := valid()
		b.Sources = []string{src}
		if _, err := b.Scope(); err == nil {
			t.Fatal(src)
		}
	}

	// Multiple violations must be reported together while preserving ErrResearch.
	multi := ResearchBrief{
		Title:        strings.Repeat("题", MaxResearchTitle+1),
		Instructions: strings.Repeat("长", MaxResearchInstructions+1),
		Subjects:     []string{"ok", strings.Repeat("对", MaxResearchItemName+1)},
		Metrics:      []string{"ok", strings.Repeat("指", MaxResearchItemName+1)},
		Sources:      []string{"https://example.com/a?x=1"},
		Weekly:       &ResearchWeek{Weekday: 1, At: "09:00"},
		Interval:     &ResearchInterval{Unit: "days", Every: 1, At: "09:00"},
	}
	_, err = multi.Scope()
	if !errors.Is(err, ErrResearch) {
		t.Fatalf("expected errors.Is(err, ErrResearch), got %v", err)
	}
	var ve *ResearchBriefValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected *ResearchBriefValidationError, got %T: %v", err, err)
	}
	paths := map[string]bool{}
	for _, issue := range ve.Issues {
		paths[issue.Path] = true
	}
	for _, want := range []string{"title", "instructions", "subjects[1]", "metrics[1]", "sources[0]", "schedule"} {
		if !paths[want] {
			t.Fatalf("missing expected issue path %q in %+v", want, ve.Issues)
		}
	}
}

func TestP15PlannerUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	s.Close()
	_, err = pool.ExecContext(ctx, `BEGIN;
 DELETE FROM public.global_role_models WHERE role_key='research_planner';
 ALTER TABLE public.global_role_models DROP CONSTRAINT global_role_models_role_key_check,
 ADD CONSTRAINT global_role_models_role_key_check CHECK (role_key IN ('main','goals','planner','worker','auto','assistant','memory'));
 UPDATE public.global_role_models SET model='memory-only',version=4,model_locked=true WHERE role_key='memory';
 DELETE FROM public.schema_migrations WHERE version>=71;COMMIT;`)
	requireP0(t, err)
	upgraded, err := OpenAegiss(ctx, dsn)
	requireP0(t, err)
	defer upgraded.Close()
	roles, err := upgraded.ListRoleModels(ctx)
	requireP0(t, err)
	found := map[string]RoleModel{}
	for _, role := range roles {
		found[role.Key] = role
	}
	if found["research_planner"] != (RoleModel{Key: "research_planner", Version: 1, ThinkingDisabled: true}) || found["memory"] != (RoleModel{Key: "memory", Version: 4, Model: "memory-only", Locked: true, ThinkingDisabled: true}) {
		t.Fatal(roles)
	}
}
