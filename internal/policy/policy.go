// Package policy defines the authorization contract for project operations.
package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

type Effect uint8

const (
	Deny  Effect = 0
	Allow Effect = 2 // value 1 formerly requested approval and now fails closed
)

type Mode string

const (
	Chat    Mode = "chat"
	Plan    Mode = "plan"
	Execute Mode = "execute"
	Auto    Mode = "auto"
)

type Access uint8

const (
	Read Access = iota + 1
	Write
)

type Layer uint8

const (
	System Layer = iota
	Project
	Role
	Task
	Interaction
	Resource
	Runner
	layerCount
)

type Scope struct {
	SubjectID        string
	ProjectID        string
	RunID            string
	Mode             Mode
	ResourceID       string
	NodeID           string
	CapabilityDigest string
}

// Operation describes the resolved target and effect before dispatch. A
// capability supplies the digest of its normalized parameters. Runner lease and
// attempt identity are checked in the execution ledger, outside this contract.
type Operation struct {
	Scope
	IntentID         string
	OperationID      string
	Action           string
	TargetVersion    string
	ParametersDigest string
	InputVersions    []string
}

// Rule narrows a layer's preset for a known action. ResourceID and NodeID are
// optional exact matches. Among equally specific rules the strictest wins.
type Rule struct {
	Action     string
	ResourceID string
	NodeID     string
	Effect     Effect
}

type LayerPolicy struct {
	Preset Effect
	Rules  []Rule
}

// Snapshot contains the policy selected for the authenticated project and run.
// Revision changes whenever a contributing policy changes or is revoked.
type Snapshot struct {
	Scope    Scope
	Revision string
	Actions  map[string]Access
	Layers   [layerCount]LayerPolicy
}

type Decision struct {
	Effect Effect
	Layer  Layer
	Reason string
}

// Evaluate combines the trusted policy layers. An unrecognized action or an
// incomplete operation cannot be approved.
func (p Snapshot) Evaluate(op Operation) Decision {
	if p.Revision == "" || !op.valid() {
		return Decision{Effect: Deny, Reason: "invalid_operation_or_policy"}
	}
	if p.Scope != op.Scope {
		return Decision{Effect: Deny, Reason: "scope_mismatch"}
	}
	access := p.Actions[op.Action]
	if access != Read && access != Write {
		return Decision{Effect: Deny, Reason: "unknown_action"}
	}
	if op.Mode == Chat || (op.Mode == Plan && access != Read) {
		return Decision{Effect: Deny, Layer: Interaction, Reason: "mode_denied"}
	}
	decision := Decision{Effect: Allow}
	for layer, rules := range p.Layers {
		effect := rules.effect(op)
		if effect == Deny {
			return Decision{Effect: Deny, Layer: Layer(layer), Reason: "layer_denied"}
		}
	}
	return decision
}

func (p LayerPolicy) effect(op Operation) Effect {
	effect, best := safeEffect(p.Preset), -1
	for _, rule := range p.Rules {
		if rule.Action != op.Action || (rule.ResourceID != "" && rule.ResourceID != op.ResourceID) ||
			(rule.NodeID != "" && rule.NodeID != op.NodeID) {
			continue
		}
		specificity := 0
		if rule.ResourceID != "" {
			specificity++
		}
		if rule.NodeID != "" {
			specificity++
		}
		candidate := safeEffect(rule.Effect)
		if specificity > best || (specificity == best && candidate < effect) {
			effect, best = candidate, specificity
		}
	}
	return effect
}

func safeEffect(effect Effect) Effect {
	if effect != Allow {
		return Deny
	}
	return effect
}

func (op Operation) valid() bool {
	for _, value := range []string{op.SubjectID, op.ProjectID, op.RunID, op.IntentID, op.OperationID,
		op.Action, op.ResourceID, op.TargetVersion, op.NodeID} {
		if value == "" || strings.TrimSpace(value) != value {
			return false
		}
	}
	for _, version := range op.InputVersions {
		if version == "" || strings.TrimSpace(version) != version {
			return false
		}
	}
	return (op.Mode == Plan || op.Mode == Execute || op.Mode == Auto || op.Mode == Chat) &&
		validDigest(op.CapabilityDigest) && validDigest(op.ParametersDigest)
}

func validDigest(value string) bool {
	if len(value) != sha256.Size*2 || value != strings.ToLower(value) {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(value))
	return err == nil
}
