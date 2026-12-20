package execution

import (
	"errors"
	"slices"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestSessionToolSelection(t *testing.T) {
	ctx, s := openStage1TestStore(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(s.SetInitialPassword(ctx, []byte("fixture")))
	p, err := s.CreateProject(ctx, "Tools", "session-tools")
	check(err)
	task, err := s.CreateExploration(ctx, p.ID, nil, "", "verify", 1, 0)
	check(err)
	cfg := AssemblyConfig{Store: s, ProjectID: p.ID, TaskID: task.ID, AgentRole: "worker", WorkDir: t.TempDir()}
	assemble := func(c AssemblyConfig) *SessionToolset {
		t.Helper()
		set, err := AssembleSessionTools(ctx, c)
		check(err)
		t.Cleanup(set.Cleanup)
		return set
	}
	has := func(set *SessionToolset, name string) bool {
		return slices.ContainsFunc(set.Tools, func(t actool.CoreTool) bool { return t.Name() == name })
	}
	defaults := assemble(cfg)
	if !has(defaults, "Bash") || len(defaults.DeferredNames) != 0 {
		t.Fatal(defaults.DeferredNames)
	}
	check(s.SaveGlobalTools(ctx, "worker", 1, db.SessionTools{"Read", "Bash"}))
	if !errors.Is(s.SaveGlobalTools(ctx, "worker", 1, nil), db.ErrAegissStale) {
		t.Fatal("stale update accepted")
	}
	set := assemble(cfg)
	if !has(set, "Read") || has(set, "Write") || has(set, "domain_library") || strings.Contains(set.DomainContext, "domain_library") || len(set.DeferredNames) != 0 || !has(set, "Bash") {
		t.Fatal(set.Deferred)
	}
	cfg.AgentRole = "planner"
	if !has(assemble(cfg), "Write") {
		t.Fatal("worker selection affected planner")
	}
	cfg.AgentRole = "worker"
	check(s.SaveGlobalTools(ctx, "worker", 2, db.SessionTools{}))
	// Skill bindings are independent. Clearing built-ins must remove the
	// executable browser but keep the explicitly granted guidance entry.
	if selected := assemble(cfg); len(selected.Tools) != 1 || !has(selected, "Skill") {
		t.Fatal("unexpected tools with only a skill grant")
	}
	check(s.SaveSkillSelection(ctx, 0, "worker", 1, []int64{}))
	empty := assemble(cfg)
	if empty.Tools == nil || len(empty.Tools) != 0 || empty.Selection.Allows("TodoWrite") || len(empty.DeferredNames) != 0 {
		t.Fatal("empty selection did not deny all tools")
	}
	check(s.SaveGlobalTools(ctx, "worker", 3, nil))
	if !has(assemble(cfg), "Write") {
		t.Fatal("reset failed")
	}
	cfg.AgentRole = "mainagent"
	mainDefaults := assemble(cfg)
	if !has(mainDefaults, "Read") || !has(mainDefaults, "Grep") || has(mainDefaults, "Write") || has(mainDefaults, "Edit") || has(mainDefaults, "Bash") || has(mainDefaults, "WebFetch") {
		t.Fatal("mainagent defaults should stay read-only")
	}
	check(s.SaveGlobalTools(ctx, "mainagent", 1, db.SessionTools{"Read", "Bash", "Write"}))
	granted := assemble(cfg)
	if !has(granted, "Bash") || !has(granted, "Write") || has(granted, "Grep") {
		t.Fatal("explicit mainagent grants ignored")
	}
	check(s.SaveGlobalTools(ctx, "mainagent", 2, nil))
	_, err = s.SaveChatAgent(ctx, p.ID, db.ChatAgent{Key: "reviewer", Name: "Reviewer", Prompt: "Read files."}, true)
	check(err)
	conv, err := s.CreateConversation(ctx, &p.ID, "reviewer", "review", nil)
	check(err)
	check(s.SaveSessionTools(ctx, p.ID, 1, "reviewer", db.SessionTools{"Read"}))
	cfg.AgentRole, cfg.TaskID, cfg.ConversationID = "reviewer", 0, conv.ID
	if got := assemble(cfg); len(got.Tools) != 1 || !has(got, "Read") {
		t.Fatal("chat selection ignored")
	}
}
