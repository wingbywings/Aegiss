package runstore

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// RoleModel versions are independent of domain tool and session versions.
type RoleModel struct {
	Key              string `json:"key"`
	Version          int    `json:"version"`
	Model            string `json:"model"`
	Locked           bool   `json:"model_locked"`
	ThinkingDisabled bool   `json:"thinking_disabled"`
}

func thinkingRole(key string) bool {
	return key == "memory" || key == "research_planner"
}

// RequestThinking maps the stored role switch to a per-request override.
func RequestThinking(disabled bool) string {
	if disabled {
		return "disabled"
	}
	return "enabled"
}

var ErrInvalidRoleModel = errors.New("invalid_role_model")

var globalRoleKeys = []string{"main", "goals", "planner", "worker", "auto", "assistant", "memory", "research_planner"}

// Model keys predate session identifiers. Drafting agents have no interactive tool registry.
func SessionAgentKey(role string) string {
	if role == "main" {
		return "mainagent"
	}
	if role == "memory" || role == "research_planner" || !slices.Contains(globalRoleKeys, role) {
		return ""
	}
	return role
}

func globalToolRole(agent string) string {
	if agent == "mainagent" {
		return "main"
	}
	if SessionAgentKey(agent) == agent {
		return agent
	}
	return ""
}

func (s *AegissStore) ListRoleModels(ctx context.Context) ([]RoleModel, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT role_key,version,model,model_locked,thinking_disabled FROM public.global_role_models ORDER BY role_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []RoleModel
	for rows.Next() {
		var r RoleModel
		if err := rows.Scan(&r.Key, &r.Version, &r.Model, &r.Locked, &r.ThinkingDisabled); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) != len(globalRoleKeys) {
		return nil, ErrInvalidRoleModel
	}
	return items, nil
}

func (s *AegissStore) GlobalRole(ctx context.Context, key string) (AgentRole, error) {
	role := AgentRole{Key: key, Kind: key}
	err := s.pool.QueryRowContext(ctx, `SELECT model,model_locked,thinking_disabled FROM public.global_role_models WHERE role_key=$1`, key).Scan(&role.Model, &role.Locked, &role.ThinkingDisabled)
	return role, err
}

func (s *AegissStore) SaveRoleModels(ctx context.Context, changes []RoleModel) ([]RoleModel, error) {
	if len(changes) == 0 || len(changes) > len(globalRoleKeys) {
		return nil, ErrInvalidRoleModel
	}
	items := slices.Clone(changes)
	// Lock rows in a consistent order even when two editors submit different subsets.
	slices.SortFunc(items, func(a, b RoleModel) int { return strings.Compare(a.Key, b.Key) })
	for i, r := range items {
		if !slices.Contains(globalRoleKeys, r.Key) || (i > 0 && items[i-1].Key == r.Key) || r.Version < 1 ||
			len(r.Model) > 120 || strings.TrimSpace(r.Model) != r.Model || strings.ContainsRune(r.Model, 0) || (r.Locked && r.Model == "") {
			return nil, ErrInvalidRoleModel
		}
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for i, r := range items {
		res, err := tx.ExecContext(ctx, `UPDATE public.global_role_models SET model=$3,model_locked=$4,
        thinking_disabled=CASE WHEN role_key IN ('memory','research_planner') THEN $5 ELSE thinking_disabled END,
        version=version+1 WHERE role_key=$1 AND version=$2`, r.Key, r.Version, r.Model, r.Locked, r.ThinkingDisabled)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, ErrAegissStale
		}
		items[i].Version++
		if !thinkingRole(r.Key) {
			items[i].ThinkingDisabled = true
		}
	}
	return items, tx.Commit()
}
