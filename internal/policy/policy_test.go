package policy

import (
	"strings"
	"testing"
)

func operationFixture() Operation {
	return Operation{
		Scope: Scope{
			SubjectID: "person", ProjectID: "project-a", RunID: "run-1", Mode: Execute,
			ResourceID: "directory", NodeID: "local", CapabilityDigest: strings.Repeat("a", 64),
		},
		IntentID: "step-1", OperationID: "op-1", Action: "file.read", TargetVersion: "snapshot-1",
		ParametersDigest: strings.Repeat("b", 64), InputVersions: []string{"upload-1", "upload-2"},
	}
}

func snapshotFixture(op Operation) Snapshot {
	p := Snapshot{Scope: op.Scope, Revision: "policy-v1", Actions: map[string]Access{"file.read": Read, "file.write": Write}}
	for layer := range p.Layers {
		p.Layers[layer].Preset = Allow
	}
	return p
}

func TestPolicyCombinesSevenLayers(t *testing.T) {
	op := operationFixture()
	p := snapshotFixture(op)
	p.Layers[Project] = LayerPolicy{Preset: Deny, Rules: []Rule{{Action: op.Action, Effect: Allow}}}
	if decision := p.Evaluate(op); decision.Effect != Allow {
		t.Fatalf("specific action rule should override the layer preset: %+v", decision)
	}
	p.Layers[Role].Rules = []Rule{
		{Action: op.Action, ResourceID: "other-directory", Effect: Deny},
		{Action: op.Action, Effect: Deny},
		{Action: op.Action, ResourceID: op.ResourceID, Effect: Allow},
		{Action: op.Action, NodeID: op.NodeID, Effect: Deny},
	}
	decision := p.Evaluate(op)
	if decision.Effect != Deny || decision.Layer != Role {
		t.Fatalf("equally specific rules must use the stricter effect: %+v", decision)
	}
	p.Layers[Role].Rules = nil
	p.Layers[Runner].Preset = Deny
	decision = p.Evaluate(op)
	if decision.Effect != Deny || decision.Layer != Runner {
		t.Fatalf("runner denial must take precedence: %+v", decision)
	}
	op.Mode = Plan
	if decision := snapshotFixture(op).Evaluate(op); decision.Effect != Allow {
		t.Fatalf("an authorized read should be usable in Plan mode: %+v", decision)
	}
}

func TestPolicyRejectsInvalidContexts(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*Operation, *Snapshot)
		why  string
	}{
		{"project mismatch", func(op *Operation, _ *Snapshot) { op.ProjectID = "project-b" }, "scope_mismatch"},
		{"capability mismatch", func(op *Operation, _ *Snapshot) { op.CapabilityDigest = strings.Repeat("c", 64) }, "scope_mismatch"},
		{"unknown action", func(op *Operation, _ *Snapshot) { op.Action = "other" }, "unknown_action"},
		{"missing digest", func(op *Operation, _ *Snapshot) { op.ParametersDigest = "" }, "invalid_operation_or_policy"},
		{"chat cannot access resources", func(op *Operation, p *Snapshot) { op.Mode = Chat; p.Scope = op.Scope }, "mode_denied"},
		{"plan cannot write", func(op *Operation, p *Snapshot) { op.Mode = Plan; op.Action = "file.write"; p.Scope = op.Scope }, "mode_denied"},
		{"absent resource layer", func(_ *Operation, p *Snapshot) { p.Layers[Resource] = LayerPolicy{} }, "layer_denied"},
		{"invalid effect", func(_ *Operation, p *Snapshot) { p.Layers[Resource].Preset = Effect(255) }, "layer_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := operationFixture()
			p := snapshotFixture(op)
			tc.edit(&op, &p)
			if decision := p.Evaluate(op); decision.Effect != Deny || decision.Reason != tc.why {
				t.Fatalf("decision %+v, want Deny with %s", decision, tc.why)
			}
		})
	}
}

func TestRetiredApprovalEffectFailsClosed(t *testing.T) {
	op := operationFixture()
	p := snapshotFixture(op)
	p.Layers[Task].Preset = Effect(1)
	if d := p.Evaluate(op); d.Effect != Deny || d.Layer != Task {
		t.Fatal("legacy policy allowed a write", d)
	}
}
