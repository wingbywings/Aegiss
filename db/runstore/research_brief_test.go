package runstore

import (
	"errors"
	"strings"
	"testing"
)

func TestGeneralResearchBrief(t *testing.T) {
	valid := func() ResearchBrief {
		return ResearchBrief{
			Title:           " Polymarket × Kalshi 套利监控 ",
			Objective:       " 找出双平台存在对冲套利空间的盘口组合 ",
			DeliverableSpec: "输出盘口介绍、YES/NO描述、双平台链接、价格、利润与风险",
			Methodology:     "仅使用只读工具",
			RecordKey:       "pair_key",
			Sources:         []string{"https://example.org:8443/a,b"},
		}
	}
	b := valid()
	scope, err := b.Scope()
	if err != nil || scope.Objective != "找出双平台存在对冲套利空间的盘口组合" || scope.EffectiveContinuity() != ResearchContinuityCarryover || scope.EffectiveAdvancement() != ResearchAdvanceAuto || scope.Sources[0].ID != "s1" {
		t.Fatal(scope, err)
	}
	// Boundary values should pass.
	edge := valid()
	edge.Objective = strings.Repeat("目", MaxResearchObjective)
	edge.DeliverableSpec = strings.Repeat("交", MaxResearchDeliverable)
	edge.Methodology = strings.Repeat("方", MaxResearchInstructions)
	if _, err := edge.Scope(); err != nil {
		t.Fatalf("expected boundary values to pass, got %v", err)
	}
	for _, mutate := range []func(*ResearchBrief){
		func(b *ResearchBrief) { b.Title = " " },
		func(b *ResearchBrief) { b.Objective = "" },
		func(b *ResearchBrief) { b.Objective = strings.Repeat("目", MaxResearchObjective+1) },
		func(b *ResearchBrief) { b.DeliverableSpec = strings.Repeat("交", MaxResearchDeliverable+1) },
		func(b *ResearchBrief) { b.Methodology = strings.Repeat("方", MaxResearchInstructions+1) },
		func(b *ResearchBrief) { b.RecordKey = "123 bad" },
		func(b *ResearchBrief) { b.ContinuityMode = "unknown" },
		func(b *ResearchBrief) { b.AdvancementMode = "unknown" },
		func(b *ResearchBrief) { b.Weekly = &ResearchWeek{0, "12:33"} },
		func(b *ResearchBrief) { b.Weekly = &ResearchWeek{1, "24:01"} },
	} {
		bad := valid()
		mutate(&bad)
		if _, err := bad.Scope(); err == nil {
			t.Fatal("accepted bad brief")
		}
	}
	for _, src := range []string{"", "file:///x", "https://a.com/q?token=x", "https://me@host/", "https://site/#section", "https://host/a b"} {
		bad := valid()
		bad.Sources = []string{src}
		if _, err := bad.Scope(); err == nil {
			t.Fatal(src)
		}
	}

	multi := ResearchBrief{
		Title:           strings.Repeat("题", MaxResearchTitle+1),
		Objective:       strings.Repeat("目", MaxResearchObjective+1),
		DeliverableSpec: strings.Repeat("交", MaxResearchDeliverable+1),
		Methodology:     strings.Repeat("方", MaxResearchInstructions+1),
		RecordKey:       "9invalid",
		Sources:         []string{"https://example.com/a?x=1"},
		Weekly:          &ResearchWeek{Weekday: 1, At: "09:00"},
		Interval:        &ResearchInterval{Unit: "days", Every: 1, At: "09:00"},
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
	for _, want := range []string{"title", "objective", "deliverable_spec", "methodology", "record_key", "sources[0]", "schedule"} {
		if !paths[want] {
			t.Fatalf("missing expected issue path %q in %+v", want, ve.Issues)
		}
	}
}

func TestResearchBriefSourceItems(t *testing.T) {
	reqTrue := true
	reqFalse := false
	b := ResearchBrief{
		Title:     "Kalshi x Polymarket",
		Objective: "Scan hedge opportunities",
		SourceItems: []ResearchSourceInput{
			{Kind: ResearchSourceKindWebpage, URL: "https://docs.kalshi.com"},
			{Kind: ResearchSourceKindTool, Tool: "kalshi_market", Label: "Kalshi API", Required: &reqTrue},
			{Kind: ResearchSourceKindReference, URL: "https://kalshi.com", Required: &reqTrue},
			{Kind: ResearchSourceKindWebpage, URL: "https://example.org", Required: &reqFalse},
		},
	}
	scope, err := b.Scope()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(scope.Sources) != 4 {
		t.Fatalf("expected 4 sources, got %d", len(scope.Sources))
	}
	if !scope.Sources[0].NeedsCheck() || !scope.Sources[1].NeedsCheck() {
		t.Fatal("expected webpage and tool required sources to need checks")
	}
	if scope.Sources[2].NeedsCheck() || scope.Sources[3].NeedsCheck() {
		t.Fatal("expected reference and optional sources not to need checks")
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
