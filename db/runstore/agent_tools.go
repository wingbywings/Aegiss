package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/wingbywings/Aegiss/internal/capability"
)

type AgentTools []string
type ParameterSetting struct {
	Description string `json:"description,omitempty"`
	Default     any    `json:"default,omitempty"`
}
type ToolSetting struct {
	Parameters  map[string]ParameterSetting `json:"parameters,omitempty"`
	Disabled    bool                        `json:"disabled,omitempty"`
	Description string                      `json:"description,omitempty"`
}
type ToolSettings map[string]ToolSetting

func scanTools(value any, target any) error {
	switch raw := value.(type) {
	case []byte:
		return json.Unmarshal(raw, target)
	case string:
		return json.Unmarshal([]byte(raw), target)
	}
	return ErrAegissConflict
}
func (t *AgentTools) Scan(value any) error {
	if value == nil {
		*t = nil
		return nil
	}
	return scanTools(value, t)
}
func (t *ToolSettings) Scan(value any) error { return scanTools(value, t) }

func (r AgentRole) Allows(name string) bool {
	if r.Settings[name].Disabled || !capability.AgentToolAllowed(r.Kind, name) {
		return false
	}
	if r.Tools == nil {
		return slices.Contains(capability.AgentTools(r.Kind), name)
	}
	return slices.Contains(r.Tools, name)
}

func (s *AegissStore) ProjectTools(ctx context.Context, project int64) (ToolSettings, int, error) {
	var settings ToolSettings
	var revision int
	err := s.pool.QueryRowContext(ctx, `SELECT agent_tool_settings,agent_tool_revision FROM public.projects WHERE id=$1`, project).Scan(&settings, &revision)
	return settings, revision, err
}

func (settings ToolSettings) Valid() bool {
	for name, override := range settings {
		if !capability.KnownAgentTool(name) || len(override.Description) > 1200 || strings.ContainsRune(override.Description, 0) {
			return false
		}
	}
	return settings != nil
}

func (s *AegissStore) SaveProjectTools(ctx context.Context, project int64, revision int, settings ToolSettings) error {
	if !settings.Valid() {
		return ErrAegissConflict
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	err = s.pool.QueryRowContext(ctx, `UPDATE public.projects SET agent_tool_settings=$3,agent_tool_revision=agent_tool_revision+1 WHERE id=$1 AND agent_tool_revision=$2 RETURNING agent_tool_revision`, project, revision, raw).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}
