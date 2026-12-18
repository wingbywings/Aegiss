package execution

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/llm"
	db "github.com/wingbywings/Aegiss/db/runstore"
)

func TestToolVisibilityAndInvocation(t *testing.T) {
	role := db.AgentRole{Kind: "worker", Tools: db.AgentTools{"write_text", "copy", "submit_steps"}, Settings: db.ToolSettings{
		"copy": {Disabled: true}, "write_text": {Description: "Only draft the assigned file"},
	}}
	set := commandTools(role, scopedTools(role, decisionTools(true, true)))
	tools := set.Schemas()
	if len(tools) != 2 || tools[0].Name != "write_text" || tools[0].Description != role.Settings["write_text"].Description || tools[1].Name != "submit_steps" {
		t.Fatalf("unexpected tool set %+v", tools)
	}
	request := textProtocol(llm.CompletionRequest{Tools: tools})
	if len(request.Tools) != 0 || strings.Contains(strings.Join(request.System, " "), "copy") {
		t.Fatal("disabled operation leaked via batch enum or text fallback")
	}
	for _, tc := range []struct{ name, raw string }{
		{"copy", `{"key":"a","outputs":["a"],"inputs":["input:1"]}`},
		{"execute_plan", `{"summary":"skip","execute":true}`},
		{"submit_steps", `{"steps":[{"key":"a","operation":"copy","inputs":["input:1"],"outputs":["a"]}]}`},
		{"submit_steps", `{"steps":[{"key":"a","operation":"write_text","outputs":["a"],"role":"planner"}]}`},
		{"write_text", `{"key":"a","outputs":["a"]}`},
		{"write_text", `{"key":"a","key":"b","text":"b","outputs":["a"]}`},
	} {
		if _, err := set.Call(t.Context(), tc.name, json.RawMessage(tc.raw)); err == nil {
			t.Errorf("accepted %s %s", tc.name, tc.raw)
		}
		if d, err := decodeDecision(tc.raw); err == nil && allowedDecision(d, tools) {
			t.Errorf("accepted text fallback %s", tc.raw)
		}
	}
	raw, err := set.Call(t.Context(), "write_text", json.RawMessage(`{"key":"a","text":"b","outputs":["a"]}`))
	if err != nil {
		t.Fatal(err)
	}
	d, err := decodeDecision(raw)
	if err != nil || !allowedDecision(d, tools) || len(d.Steps) != 1 || d.Steps[0].Operation != "write_text" {
		t.Fatal(raw, err)
	}
	role.Tools = db.AgentTools{}
	if len(scopedTools(role, decisionTools(true, true))) != 0 {
		t.Fatal("empty binding inherited defaults")
	}
	role.Tools = nil
	if !role.Allows("read_files") || role.Allows("execute_plan") || role.Allows("copy") {
		t.Fatal("invalid default binding")
	}
}

func TestPlannerWakeOnlyOffersValidActions(t *testing.T) {
	role := db.AgentRole{Kind: "planner"}
	for _, status := range []string{"running", "open", "blocked"} {
		state := &workState{Intents: []intentView{{Key: "one", Status: status}, {Key: "two", Status: "waiting"}}}
		tools := workTools(role, state, nil)
		if hasTool(tools, "request_input") || validControl(decision{Wait: "please help"}, tools, role, state) {
			t.Fatalf("premature user wait with %s sibling", status)
		}
	}
	state := &workState{Intents: []intentView{{Key: "one", Status: "done"}, {Key: "two", Status: "waiting", Question: "Which source?"}}}
	tools := workTools(role, state, nil)
	if !hasTool(tools, "request_input") || hasTool(tools, "execute_plan") || hasTool(tools, "wait_work") || !hasTool(tools, "steer_work") {
		t.Fatal("blocked work should be resolved before delivery")
	}
	state.Intents[1].Status = "stopped"
	tools = workTools(role, state, nil)
	if !hasTool(tools, "execute_plan") || validControl(decision{Inspect: "two", Summary: "inspect"}, tools, role, state) {
		t.Fatal("stopped intent still visible to actions")
	}
	if _, err := commandTools(role, tools).Call(t.Context(), "kill_work", json.RawMessage(`{"kill":"two","summary":"stop"}`)); err == nil {
		t.Fatal("stopped intent accepted")
	}
}

func TestParameterDefaultsRespectExplicitValues(t *testing.T) {
	settings := db.ToolSettings{
		"write_text": {Parameters: map[string]db.ParameterSetting{
			"text":    {Description: "body", Default: "fallback"},
			"outputs": {Description: "delivery"},
		}},
		"add_intent": {Parameters: map[string]db.ParameterSetting{"more": {Default: true}}},
	}
	if !ValidToolParameters(settings) {
		t.Fatal("valid settings rejected")
	}
	for _, tc := range []struct {
		name, key string
		value     any
	}{
		{"write_text", "outputs", "a"}, {"submit_steps", "more", "false"},
		{"write_text", "other", true}, {"read_session", "project", float64(3)},
		{"execute_plan", "execute", false}, {"review_evidence", "decision", "approve"},
	} {
		if ValidToolParameters(db.ToolSettings{tc.name: {Parameters: map[string]db.ParameterSetting{tc.key: {Default: tc.value}}}}) {
			t.Errorf("invalid default %+v", tc)
		}
	}
	role := db.AgentRole{Kind: "worker", Settings: settings}
	schemas := scopedTools(role, decisionTools(true, false))
	before, _ := json.Marshal(schemas)
	set := commandTools(role, schemas)
	after, _ := json.Marshal(schemas)
	if string(before) != string(after) {
		t.Fatal("overrides leaked to another role")
	}
	for _, tc := range []struct{ extra, want string }{
		{"", "fallback"}, {`,"text":""`, "fallback"}, {`,"text":null`, "fallback"}, {`,"text":"explicit"`, "explicit"},
	} {
		args := `{"key":"a","outputs":["a"]` + tc.extra + `}`
		got, err := set.Call(t.Context(), "write_text", json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		d, err := decodeDecision(got)
		if err != nil || len(d.Steps) != 1 || d.Steps[0].Text != tc.want {
			t.Fatalf("wrong default %s", got)
		}
	}
	set = commandTools(db.AgentRole{Kind: "planner", Settings: settings}, decisionTools(false, false))
	for _, suffix := range []string{"", `,"more":false`} {
		args := `{"workers":[{"key":"a","goal":"ok","outputs":["a"]}]` + suffix + `}`
		native, err := set.Call(t.Context(), "add_intent", json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		for _, got := range []string{native, set.reply(t.Context(), llm.UserText(args))} {
			d, err := decodeDecision(got)
			if err != nil || d.More != (suffix == "") {
				t.Fatalf("wrong boolean default %s", got)
			}
		}
	}
}

func TestDynamicToolDefaultsRemainScoped(t *testing.T) {
	role := db.AgentRole{Kind: "planner", Settings: db.ToolSettings{"kill_work": {Parameters: map[string]db.ParameterSetting{"kill": {Default: "stale"}}}}}
	set := commandTools(role, workTools(role, &workState{Intents: []intentView{{Key: "current", Status: "running"}}}, nil))
	for _, raw := range []string{`{"summary":"stop"}`, `{"summary":"stop","kill":"current","kill":null}`} {
		if _, err := set.Call(t.Context(), "kill_work", json.RawMessage(raw)); err == nil {
			t.Fatal("default bypassed the current intent scope")
		}
	}
}

func TestExplicitToolsReplaceDefaultsWithinTurnScope(t *testing.T) {
	child := db.AgentSession{ID: 2, Role: db.AgentRole{Kind: "subplanner"}}
	if child.Role.Allows("recall_memory") {
		t.Fatal("child inherited project memory without opting in")
	}
	child.Role.Tools = db.AgentTools{"recall_memory", "write_text", "copy"}
	role := child.Role
	if !role.Allows("recall_memory") || role.Allows("read_session") || role.Allows("write_text") {
		t.Fatal("selection must replace defaults and respect the role boundary")
	}
	if result, err := BoundTool(t.Context(), role, "recall_memory", func() (int, error) { return 42, nil }); err != nil || result != 42 {
		t.Fatal("explicit non-default selection was lost", result, err)
	}
	child.Role.Settings = db.ToolSettings{"recall_memory": {Disabled: true}}
	if child.Role.Allows("recall_memory") {
		t.Fatal("selection overrode project disable")
	}
	worker := db.AgentRole{Kind: "worker", Tools: db.AgentTools{"execute_plan", "copy"}}
	tools := scopedTools(worker, decisionTools(true, true))
	if len(tools) != 1 || tools[0].Name != "copy" {
		t.Fatal("a binding must not add a planner handler to a worker turn")
	}
}
