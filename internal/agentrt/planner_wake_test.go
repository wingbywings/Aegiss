package agentrt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/wingbywings/Aegiss/internal/sandbox"
)

func TestPlannerWakeSignals(t *testing.T) {
	store := newMemGraphStore("", "save report")
	id, _ := store.AddNode(t.Context(), "intent", map[string]any{"summary": "save report"}, 0, "running", "planner")
	ts := NewToolSet(store, "work#1")
	ts.SetOwnerNode(id)
	wakes := 0
	ts.SetNotify(func() { wakes++ })
	for range 3 {
		r, err := ts.recordFactTool().Call(t.Context(), json.RawMessage(`{"summary":"saved page","evidence":"report.txt"}`), nil)
		if err != nil || r.IsError {
			t.Fatalf("record_fact: %v %v", r, err)
		}
	}
	if wakes != 0 || ts.FactsWritten != 3 {
		t.Fatalf("ordinary facts: %d written, %d wakes", ts.FactsWritten, wakes)
	}
	r, err := ts.addHintTool().Call(t.Context(), json.RawMessage(`{"summary":"new dependency"}`), nil)
	if err != nil || r.IsError || wakes != 1 {
		t.Fatalf("add_hint: %v %v wakes=%d", r, err, wakes)
	}
	msg := buildPlannerWakePrompt(t.Context(), ts.ts, []TriggerEvent{
		{Kind: "hint", IntentID: 7, Detail: "check dependency"},
		{Kind: "blocked", IntentID: 8, Detail: "missing file"},
	}, false, nil)
	for _, want := range []string{"#7: check dependency", "new dependency", "#8 blocked: missing file"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in %s", want, msg)
		}
	}
}

func TestPlannerVisibleDirUsesContainerWorkDirInDockerSandbox(t *testing.T) {
	hostDir := "/data/tasks/42"
	if got := plannerVisibleDir(hostDir, nil); got != hostDir {
		t.Fatalf("nil sandbox visible dir = %q, want %q", got, hostDir)
	}
	localMgr, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeLocal})
	if err != nil {
		t.Fatal(err)
	}
	if got := plannerVisibleDir(hostDir, localMgr); got != hostDir {
		t.Fatalf("local sandbox visible dir = %q, want %q", got, hostDir)
	}
	dockerMgr, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeDocker, DockerHost: "http://127.0.0.1:2375"})
	if err != nil {
		t.Fatal(err)
	}
	if got := plannerVisibleDir(hostDir, dockerMgr); got != sandbox.ContainerWorkDir {
		t.Fatalf("docker sandbox visible dir = %q, want %q", got, sandbox.ContainerWorkDir)
	}
}
