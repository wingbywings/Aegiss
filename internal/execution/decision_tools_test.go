package execution

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
	"github.com/wingbywings/Aegiss/internal/taskplan"
)

func TestInputQuestions(t *testing.T) {
	for _, s := range []string{"", "   ", "user", " User？ ", "HUMAN", "用户", "等待用户回复", "???", strings.Repeat("资", 601)} {
		if validInputQuestion(s) {
			t.Fatal("accepted placeholder or oversized question", s)
		}
	}
	for _, s := range []string{"币种？", "Which user?", "请补充原始清单", strings.Repeat("资", 320) + "？"} {
		if !validInputQuestion(s) {
			t.Fatal("rejected question", s)
		}
	}
}

func TestInputReviewLimits(t *testing.T) {
	request := db.RunWait{Kind: "stalled", NeedsInput: true, Reason: "choose a style"}
	for _, role := range []string{"planner", "worker"} {
		state := planningState{Role: role, Attempt: 1}
		for _, gate := range []db.RunWait{
			{Kind: "model", Reason: "required_model_unavailable"},
			{Kind: "stalled", Reason: "model_read_permission_or_limit"},
			{Kind: "stalled", Reason: "artifact_digest_mismatch"},
		} {
			if state.reviewInput(gate) || state.ProposedQuestion != "" {
				t.Fatalf("reconsidered host gate %+v", gate)
			}
		}
		if !state.reviewInput(request) || state.Trigger != "input_review" || state.ProposedQuestion != request.Reason {
			t.Fatal(state)
		}
		state.Trigger = "project_results"
		state.Attempt++
		if state.reviewInput(request) || strings.Contains(state.guidance(), request.Reason) {
			t.Fatal("review repeated or model text entered system instructions")
		}
		state = planningState{Role: role, Attempt: maxDecisionAttempts}
		if state.reviewInput(request) {
			t.Fatal("review exceeded attempt limit")
		}
	}
}

func TestIntermediateConflictBeforeDelegation(t *testing.T) {
	def := taskplan.Definition{Goal: "draft", Outputs: []string{"report.md"}}
	for _, d := range []decision{
		{Steps: []taskplan.Step{{Outputs: def.Outputs}}},
		{Workers: []taskplan.Subgoal{{Key: "writer", Goal: "draft", Outputs: def.Outputs}}},
	} {
		if issue := checkAssignment(def, d, nil); issue != "" {
			t.Fatal(issue)
		}
		d.More = true
		if issue := checkAssignment(def, d, nil); issue != "intermediate_overwrites_delivery" || correction(issue) == "" {
			t.Fatal(issue)
		}
	}
}

func TestDecisionRolesAndCalls(t *testing.T) {
	step := `{"steps":[{"key":"write","operation":"write_text","outputs":["a.md"],"text":"ok"}]}`
	work := `{"workers":[{"key":"a","goal":"draft","outputs":["a.md"]}]}`
	for _, tc := range []struct {
		name, raw        string
		worker, read, ok bool
	}{
		{"submit_steps", step, true, false, true},
		{"submit_steps", work, false, false, false},
		{"add_intent", work, false, false, true},
		{"add_intent", work, true, false, false},
		{"submit_steps", `{"steps":[{}],"more":true}`, true, false, false},
		{"add_intent", `{"workers":[{"key":"a","operation":"write_text"}]}`, false, false, false},
		{"read_files", `{"read":["input:1"]}`, true, false, false},
		{"read_files", `{"read":["input:1"]}`, true, true, true},
		{"request_input", `{"wait":"missing sources"}`, false, false, true},
		{"request_input", `{"wait":"one","wait":"two"}`, false, false, false},
		{"request_input", `{"wait":"need input","steps":[]}`, false, false, false},
		{"undeclared", step, false, false, false},
	} {
		call := llm.ContentBlock{Type: llm.BlockToolUse, Name: tc.name, Input: json.RawMessage(tc.raw)}
		msg := llm.Message{Content: []llm.ContentBlock{llm.TextBlock("private context"), call}}
		tools := decisionTools(tc.worker, tc.read)
		kind := "planner"
		if tc.worker {
			kind = "worker"
		}
		set := commandTools(db.AgentRole{Kind: kind}, tools)
		got := set.reply(context.Background(), msg)
		if (tc.ok && got != tc.raw) || (!tc.ok && got != rejectedTool) {
			t.Errorf("unexpected %s decision, worker=%v", tc.name, tc.worker)
		}
		msg.Content = append(msg.Content, call)
		if set.reply(context.Background(), msg) != rejectedTool {
			t.Fatal("accepted multiple decisions")
		}
	}
	if strings.Contains(decisionPrompt(true), "add_intent") || strings.Contains(DiscussionPrompt("worker"), plannerRole) {
		t.Fatal("role leakage")
	}
}

func TestPlanningFailureFeedback(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"```json\n" + `{"workers":[{"key":"w","operation":"write_text","text":"private"}]}` + "\n```", "worker_step_fields"},
		{"```json\n{}\n```\nprivate\n```json\n{}\n```", "multiple_answers"},
		{"", "empty_reply"},
	} {
		_, err := decodeDecision(tc.raw)
		if err == nil {
			t.Fatal("accepted invalid decision")
		}
		issue := decisionIssue(tc.raw, err.Error())
		if tc.want != issue || correction(issue) == "" {
			t.Fatal(issue)
		}
		result := SummarizeTurn(tc.raw, "", func(s string) string { return s })
		if result.Kind != tc.want && !(tc.want == "empty_reply" && result.Kind == "empty") {
			t.Fatal(result)
		}
	}
	if !toolsUnsupported(errors.New("status 400: tools not supported")) || toolsUnsupported(errors.New("status 503: unsupported tools")) || toolsUnsupported(errors.New("timeout")) {
		t.Fatal("unexpected fallback")
	}
}

func TestIsolatedWorkerStepKeys(t *testing.T) {
	used := map[string]bool{"write": true, "worker.1.1": true}
	steps := []taskplan.Step{{Key: "write"}, {Key: "combine", After: []string{"write"}}}
	scopeWorkerKeys(steps, used)
	if steps[0].Key == "write" || steps[0].Key == "worker.1.1" || steps[1].After[0] != steps[0].Key || steps[1].Key != "combine" {
		t.Fatal(steps)
	}
}

func TestGenerationTimeout(t *testing.T) {
	if got := (Engine{}).ModelCallTimeout(); got != 120*time.Second {
		t.Fatalf("default request deadline = %v", got)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		timeout := (Engine{}).ModelCallTimeout()
		stream := callContextWithoutTotalCap(t.Context(), timeout, true)
		defer stream.cancel()
		call := callContextWithoutTotalCap(t.Context(), timeout, false)
		defer call.cancel()
		<-call.ctx.Done()
		if call.ctx.Err() != context.DeadlineExceeded || time.Since(start) != 120*time.Second || stream.ctx.Err() != nil {
			t.Fatalf("after %v: non-stream=%v, stream=%v", time.Since(start), call.ctx.Err(), stream.ctx.Err())
		}
	})
}

func TestIndependentWorkerQueue(t *testing.T) {
	def := taskplan.Definition{Goal: "deliver independent reports"}
	var d decision
	var list []*intent
	var steps []taskplan.Step
	for i := range 40 {
		key := fmt.Sprintf("part%d", i)
		g := taskplan.Subgoal{Key: key, Goal: key, Outputs: []string{key + ".txt"}}
		step := taskplan.Step{Key: key, Operation: "write_text", Outputs: g.Outputs, Text: key}
		d.Workers = append(d.Workers, g)
		list = append(list, &intent{goal: g, status: "done", steps: []taskplan.Step{step}})
		steps = append(steps, step)
	}
	if issue := checkAssignment(def, d, nil); issue != "" {
		t.Fatal(issue)
	}
	if parts, err := assembleProposals(def, nil, nil, list, &decision{}, 1); err != nil || len(parts) != len(list) {
		t.Fatal(err, len(parts))
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeDecision(string(raw)); err == nil {
		t.Fatal("accepted oversized individual proposal")
	}
	d.Workers[39].Outputs = d.Workers[0].Outputs
	if issue := checkAssignment(def, d, nil); issue != "duplicate_output_owner" {
		t.Fatal(issue)
	}
}

func TestWorkerSteeringRequiresChangedGoal(t *testing.T) {
	role := db.AgentRole{Kind: "planner"}
	w := &workState{Intents: []intentView{{Key: "report", Goal: "write the summary", Status: "running"}}}
	tools := workTools(role, w, nil)
	d := decision{Steer: "report", Summary: "include missing scope", Goal: " write the summary "}
	if validControl(d, tools, role, w) {
		t.Fatal("unchanged goal")
	}
	d.Goal = "write the summary for the requested period"
	if !validControl(d, tools, role, w) {
		t.Fatal("valid correction rejected")
	}
	d.Workers = []taskplan.Subgoal{{Key: "extra", Goal: "other"}}
	if d.validateControl() == nil {
		t.Fatal("new assignment mixed with steering")
	}
}
