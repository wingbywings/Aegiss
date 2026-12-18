package execution

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestProjectHistoryInDescription(t *testing.T) {
	query := "给出分析报告 请把项目中已经分析过的智能机器人清单和其他harness进行对比"
	score := historyScorer(query)
	target := db.ProjectDelivery{Description: "智能机器人清单"}
	other := db.ProjectDelivery{Description: "给出项目中已经分析过的销售报告"}
	if !refersToHistory(query) || score(target) <= score(other) {
		t.Fatalf("topic lost after generic prefix: target=%d other=%d", score(target), score(other))
	}
}

func TestProjectRecallBoundary(t *testing.T) {
	dir := t.TempDir()
	b := []byte("project two only")
	a := db.RunArtifact{Name: "report.md", Size: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), AttemptID: 3}
	linked := filepath.Join(dir, db.ArtifactPath(1, 1, a))
	other := filepath.Join(dir, db.ArtifactPath(2, 2, a))
	for _, file := range []string{linked, other} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(other, b, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadArtifact(dir, 2, 2, a); err != nil {
		t.Fatal(err)
	}
	target, err := filepath.Rel(filepath.Dir(linked), other)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, linked); err != nil {
		t.Skip(err)
	}
	if _, err := ReadArtifact(dir, 1, 1, a); err == nil {
		t.Fatal("read a file from a sibling project")
	}
}

func TestProjectLookupProtocol(t *testing.T) {
	if ids := selectedTasks(taskplan.Definition{Options: &taskplan.TaskOptions{Related: []string{"42"}}}, "任务 #4、任务4 / task 8"); !slices.Equal(ids, []int64{42, 4, 8}) {
		t.Fatal(ids)
	}
	for _, s := range []string{`{"search":"report","wait":"more"}`, `{"search":"foo","project_id":2}`, `{"search":"bar","read":["other"]}`} {
		if _, err := decodeDecision(s); err == nil {
			t.Fatal(s)
		}
	}
}

func TestOwnerLinkAndRecalledInputs(t *testing.T) {
	pages := ownerPages([]string{"官网网址是https://orca.dev。https://orca.dev/ [other](https://www.example.org/Docs)", "https://localhost/ https://example.org/private https://example.org/a?password=test"}, func(text string) string {
		if text == "https://example.org/private" {
			return "redacted"
		}
		return text
	})
	if len(pages) != 2 || pages[0].URL != "https://orca.dev" || pages[1].URL != "https://www.example.org/Docs" {
		t.Fatal(pages)
	}
	rc := &researchContext{History: []priorDelivery{{Task: 5, Run: 8, Name: "comparison.md", Text: "checked report"}}}
	d := decision{Workers: []taskplan.Subgoal{{Key: "writer", Goal: "update", Inputs: []string{"8", "comparison.md", "5"}, Outputs: []string{"report.md"}}}}
	dropContextInputs(nil, d.Workers, rc)
	if len(d.Workers[0].Inputs) != 0 || checkAssignment(taskplan.Definition{}, d, nil) != "" {
		t.Fatal(d)
	}
	d.Workers[0].Inputs = []string{"8", "comparison.md", "orca_info.md", "999"}
	dropContextInputs([]string{"8"}, d.Workers, rc)
	if !slices.Equal(d.Workers[0].Inputs, []string{"8", "orca_info.md", "999"}) || checkAssignment(taskplan.Definition{Inputs: []string{"8"}}, d, nil) != "invalid_worker_scope" {
		t.Fatal(d)
	}
}
