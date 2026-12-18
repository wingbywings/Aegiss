package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// SessionTools applies to ReAct and standalone chats. Legacy run roles use AgentTools.
type SessionTools []string

func (t SessionTools) Allows(key string) bool {
	if t == nil || slices.Contains(t, key) {
		return true
	}
	kind, _, scoped := strings.Cut(key, ":")
	return scoped && slices.Contains(t, kind+":*")
}

func (s *AegissStore) SessionToolSettings(ctx context.Context, project int64, key string) (SessionTools, int, error) {
	if !validCustomKey(key) {
		return nil, 0, ErrInvalidChatAgent
	}
	var raw []byte
	var revision int
	err := s.pool.QueryRowContext(ctx, `SELECT COALESCE(session_tools -> $2::text,'null'::jsonb),session_tools_revision FROM public.projects WHERE id=$1`, project, key).Scan(&raw, &revision)
	if err != nil {
		return nil, 0, err
	}
	var settings SessionTools
	err = json.Unmarshal(raw, &settings)
	return settings, revision, err
}

func (s *AegissStore) SaveSessionTools(ctx context.Context, project int64, revision int, key string, tools SessionTools) error {
	if !validCustomKey(key) {
		return ErrInvalidChatAgent
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	err = s.pool.QueryRowContext(ctx, `UPDATE public.projects SET
		session_tools=CASE WHEN $4::jsonb='null'::jsonb THEN session_tools - $3::text
			ELSE jsonb_set(session_tools,ARRAY[$3::text],$4::jsonb) END,
		session_tools_revision=session_tools_revision+1
		WHERE id=$1 AND session_tools_revision=$2 AND EXISTS (SELECT 1 FROM public.chat_agents WHERE project_id=$1 AND agent_key=$3) RETURNING session_tools_revision`, project, revision, key, raw).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}

// GlobalToolSettings uses the session key, including mainagent. Custom chat
// templates have no global row and are governed solely by their domain.
func (s *AegissStore) GlobalToolSettings(ctx context.Context, agent string) (SessionTools, int, error) {
	role := globalToolRole(agent)
	if role == "" {
		return nil, 0, nil
	}
	var selection AgentTools
	var revision int
	err := s.pool.QueryRowContext(ctx, `SELECT session_tools,tools_revision FROM public.global_role_models WHERE role_key=$1`, role).Scan(&selection, &revision)
	return SessionTools(selection), revision, err
}

func (s *AegissStore) SaveGlobalTools(ctx context.Context, agent string, revision int, tools SessionTools) error {
	role := globalToolRole(agent)
	if role == "" {
		return ErrInvalidRoleModel
	}
	raw, err := json.Marshal(tools)
	if err != nil {
		return err
	}
	err = s.pool.QueryRowContext(ctx, `UPDATE public.global_role_models SET session_tools=NULLIF($3::jsonb,'null'::jsonb),
		tools_revision=tools_revision+1 WHERE role_key=$1 AND tools_revision=$2 RETURNING tools_revision`, role, revision, raw).Scan(&revision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	return err
}

func (s *AegissStore) EffectiveSessionTools(ctx context.Context, project int64, agent string) (SessionTools, error) {
	// Old project rows may still contain built-in keys. Never apply those overrides.
	if globalToolRole(agent) != "" || project == 0 {
		tools, _, err := s.GlobalToolSettings(ctx, agent)
		return tools, err
	}
	tools, _, err := s.SessionToolSettings(ctx, project, agent)
	return tools, err
}
