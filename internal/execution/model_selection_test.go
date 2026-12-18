package execution

import (
	"context"
	"slices"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestPlanningModelExclusionAndExplicitSelection(t *testing.T) {
	e := Engine{PlanningModels: []PlanningModel{
		{Name: "primary"},
		{Name: "first-fallback"},
		{Name: "excluded", Excluded: true},
	}}
	if got := planningModelNames(e.ResolvePlanningModels(context.Background(), db.AgentRole{})); !slices.Equal(got, []string{"primary", "first-fallback"}) {
		t.Fatalf("automatic chain = %v", got)
	}
	if got := planningModelNames(e.AvailableModels()); !slices.Equal(got, []string{"primary", "first-fallback", "excluded"}) {
		t.Fatalf("available models = %v", got)
	}
	if got := planningModelNames(e.ResolvePlanningModels(context.Background(), db.AgentRole{Model: "excluded"})); !slices.Equal(got, []string{"excluded", "primary", "first-fallback"}) {
		t.Fatalf("explicit chain = %v", got)
	}
	if got := planningModelNames(e.ResolvePlanningModels(context.Background(), db.AgentRole{Model: "excluded", Locked: true})); !slices.Equal(got, []string{"excluded"}) {
		t.Fatalf("locked chain = %v", got)
	}
}

func TestChatModelSelection(t *testing.T) {
	e := Engine{PlanningModels: []PlanningModel{
		{Name: "primary", InstanceModelID: "LLM"},
		{Name: "alternate", InstanceModelID: "LLM_ALTERNATE", Excluded: true},
	}}
	chat := &db.Conversation{InstanceModelID: "LLM_ALTERNATE"}
	check := func(want ...string) {
		t.Helper()
		_, models := e.ResolveChatPool(context.Background(), chat)
		if got := planningModelNames(models); !slices.Equal(got, want) {
			t.Fatalf("chat model order = %v, want %v", got, want)
		}
	}
	check("alternate", "primary")
	e.PlanningModels[0].ProfileID = 12
	e.PlanningModels[1].ProfileID = 13
	e.PlanningModels[1].Name = "linked"
	check("linked", "primary")
	chat.InstanceModelID = "removed"
	check("primary")
	id := int64(13)
	chat = &db.Conversation{LLMProfileID: &id}
	check("linked", "primary")
	chat = &db.Conversation{}
	check("primary")
}

func planningModelNames(models []PlanningModel) []string {
	names := make([]string, 0, len(models))
	for _, model := range models {
		names = append(names, model.Name)
	}
	return names
}

func TestRolePrefersProfileNameOverImportedUpstreamID(t *testing.T) {
	models := []PlanningModel{
		{ProfileID: 1, Name: "same (LLM)", ModelID: "same", InstanceModelID: "LLM"},
		{ProfileID: 2, Name: "same", ModelID: "other"},
	}
	got := orderResolvedModels(models, db.AgentRole{Model: "same", Locked: true}, nil)
	if len(got) != 1 || got[0].ProfileID != 2 {
		t.Fatal("environment upstream ID shadowed the explicit role binding")
	}
}
