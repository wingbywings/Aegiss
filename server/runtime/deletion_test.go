package runtimeapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/execution"
	"github.com/wingbywings/Aegiss/internal/sandbox"
	"github.com/wingbywings/Aegiss/sidequestion"
)

func TestDeletionFilesIsolatedAndReversible(t *testing.T) {
	base := t.TempDir()
	scope := db.DeletionScope{WholeProject: true, Project: 3, Explorations: []int64{7}, Conversations: []int64{5}}
	remove := []string{"projects/3/workspace/file", "explorations/7/input", "tasks/7/input", "sessions/conv-5/message",
		"transcripts/exp7-main.jsonl", "transcripts/exp7-worker-i23/subagents/agent-1.jsonl", "transcripts/conv-5.jsonl",
		"noa/exp7-planner/archive", "noa/conv-5/archive", ".aegiss-retention/3-1-2/receipt"}
	keep := []string{"projects/30/workspace/file", "transcripts/exp70-main.jsonl", "transcripts/conv-50.jsonl", "sessions/conv-50/message",
		"tasks/70/input", "explorations/70/input", "noa/exp70-planner/archive", ".aegiss-retention/30-1-2/receipt"}
	all := slices.Concat(remove, keep)
	for _, name := range all {
		path := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(base, "projects/30"), filepath.Join(base, "projects/3/link")); err != nil {
		t.Fatal(err)
	}
	check := func(paths []string, exist bool) {
		t.Helper()
		for _, path := range paths {
			_, err := os.Stat(filepath.Join(base, path))
			if exist && err != nil || !exist && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s exists=%v, err=%v", path, exist, err)
			}
		}
	}
	for _, commit := range []bool{false, true} {
		var files deletionFiles
		if err := files.stage(base, "", scope); err != nil {
			t.Fatal(err)
		}
		check(remove, false)
		check(keep, true)
		if err := files.finish(commit); err != nil {
			t.Fatal(err)
		}
		check(remove, !commit)
		check(keep, true)
		for _, move := range files.moves {
			check([]string{move.to}, false)
		}
	}
}

func TestDeleteJoinsOnlyAffectedWork(t *testing.T) {
	le := NewLiveEngine(nil, execution.Engine{}, nil)
	defer le.Shutdown()
	var joined atomic.Int32
	work := func(ctx context.Context) { <-ctx.Done(); joined.Add(1) }
	if !le.StartConversationTurn(t.Context(), 4, work) || !le.StartMainAgentTurn(t.Context(), 8, work) || !le.StartMainAgentTurn(t.Context(), 80, work) {
		t.Fatal("start turns")
	}
	ctx, finish := le.sideTurn(t.Context(), sidequestion.Parent{ExplorationID: 8})
	go func() { defer finish(); work(ctx) }()
	rt := &expRuntime{paused: true}
	rt.ctx, rt.cancel = context.WithCancel(t.Context())
	rt.renewExec()
	rt.wg.Go(func() { work(rt.ctx) })
	le.runtimes[8] = rt
	le.stopForDeletion(db.DeletionScope{WholeProject: true, Project: 1, Explorations: []int64{8}, Conversations: []int64{4}})
	if joined.Load() != 4 || !le.IsMainAgentRunning(80) || le.IsMainAgentRunning(8) || le.IsConversationRunning(4) {
		t.Fatalf("joined %d", joined.Load())
	}
}

func TestDeletionRemovesTaskAndChatSandboxes(t *testing.T) {
	var calls atomic.Int32
	docker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Query().Get("force") != "true" {
			t.Errorf("unexpected call %s %s", r.Method, r.URL)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/containers/aegiss-sbx-test-task-7"):
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/containers/aegiss-sbx-test-session-conv-5"):
			http.Error(w, "container not found", http.StatusNotFound)
		default:
			t.Errorf("wrong sandbox %s", r.URL.Path)
		}
		calls.Add(1)
	}))
	defer docker.Close()
	sb, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeDocker, InstanceID: "test", DockerHost: docker.URL})
	if err != nil {
		t.Fatal(err)
	}
	scope := db.DeletionScope{WholeProject: true, Project: 3, Explorations: []int64{7}, Conversations: []int64{5}}
	if err := removeSandboxes(t.Context(), sb, scope); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatal("expected task and chat container removal")
	}
}
