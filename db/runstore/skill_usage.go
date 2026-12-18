package runstore

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

type SkillStats struct {
	SkillCounts
	Agents []SkillAgentStats `json:"agents,omitempty"`
}

type SkillAgentStats struct {
	AgentKey string `json:"agent_key"`
	SkillCounts
}

type SkillCounts struct {
	Calls        int64 `json:"calls"`
	Tasks        int64 `json:"tasks"`
	BrowserCalls int64 `json:"browser_calls"`
}

type SkillUse struct {
	ID           int64     `json:"id,string"`
	TaskID       int64     `json:"task_id,string"`
	Task         string    `json:"task"`
	RunID        int64     `json:"run_id,string"`
	SessionID    int64     `json:"session_id,string"`
	AgentKey     string    `json:"agent_key"`
	AgentLabel   string    `json:"agent_label"`
	AgentVersion int       `json:"agent_version"`
	Kind         string    `json:"kind"`
	BrowserCalls int64     `json:"browser_calls"`
	UsedAt       time.Time `json:"used_at"`
}

// A skill is loaded once per Agent session. Reuse the existing browser
// receipts, including historical ones, even when a Worker used only the CLI.
// Keep the first trace ID stable as later browser commands arrive.
const skillUses = `WITH events AS (
    SELECT coalesce(c.merged_into,c.id) skill_id,t.id,t.run_id,t.session_id,t.kind,t.created_at
    FROM public.agent_trace t JOIN public.skill_candidates c
        ON c.id::text=t.reference
    WHERE coalesce(c.merged_into,c.id) BETWEEN $1 AND $2 AND t.kind IN ('skill.pinned','skill.guidance')
    UNION ALL
    SELECT c.id,t.id,t.run_id,t.session_id,t.kind,t.created_at
    FROM public.agent_trace t JOIN public.skill_candidates c
        ON c.merged_into IS NULL AND c.upload_id IS NULL AND c.archive IS NULL AND c.manifest->>'name'='playwright-cli'
    WHERE c.id BETWEEN $1 AND $2 AND t.kind='browser.started'
), uses AS (
    SELECT min(id) id,skill_id,run_id,session_id,coalesce(max(kind) FILTER (WHERE kind <> 'browser.started'),'browser.started') kind,min(created_at) used_at,
        count(*) FILTER (WHERE kind='browser.started') browser_calls
    FROM events GROUP BY skill_id,run_id,session_id
) `

func (s *AegissStore) SkillStats(ctx context.Context, first, last int64) (map[int64]SkillStats, error) {
	rows, err := s.pool.QueryContext(ctx, skillUses+`
        SELECT u.skill_id,coalesce(a.role_key,''),count(*),count(DISTINCT r.task_id),sum(u.browser_calls)
        FROM uses u JOIN public.runs r ON r.id=u.run_id
        JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.id)=(r.project_id,r.id,u.session_id)
        GROUP BY GROUPING SETS ((u.skill_id),(u.skill_id,a.role_key))
        ORDER BY u.skill_id,count(*) DESC,a.role_key`, first, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int64]SkillStats{}
	for rows.Next() {
		var id int64
		var row SkillAgentStats
		if err := rows.Scan(&id, &row.AgentKey, &row.Calls, &row.Tasks, &row.BrowserCalls); err != nil {
			return nil, err
		}
		stats := result[id]
		if row.AgentKey == "" {
			stats.SkillCounts = row.SkillCounts
		} else {
			stats.Agents = append(stats.Agents, row)
		}
		result[id] = stats
	}
	return result, rows.Err()
}

func (s *AegissStore) ListSkillUsage(ctx context.Context, skill, before int64, limit int, agent string) ([]SkillUse, error) {
	rows, err := s.pool.QueryContext(ctx, skillUses+`
        SELECT u.id,r.task_id,left(coalesce(nullif(tr.definition->'options'->>'name',''),tr.definition->>'goal',''),160),
            u.run_id,u.session_id,a.role_key,v.label,a.role_version,u.kind,u.browser_calls,u.used_at
        FROM uses u JOIN public.runs r ON r.id=u.run_id
        JOIN public.task_revisions tr ON (tr.project_id,tr.task_id,tr.revision)=(r.project_id,r.task_id,r.task_revision)
        JOIN public.agent_sessions a ON (a.project_id,a.run_id,a.id)=(r.project_id,r.id,u.session_id)
        JOIN public.agent_versions v ON (v.project_id,v.role_key,v.version)=(a.project_id,a.role_key,a.role_version)
        WHERE ($3::bigint=0 OR u.id<$3) AND ($5::text='' OR a.role_key=$5)
        ORDER BY u.id DESC LIMIT $4`, skill, skill, before, limit, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SkillUse{}
	for rows.Next() {
		var u SkillUse
		if err := rows.Scan(&u.ID, &u.TaskID, &u.Task, &u.RunID, &u.SessionID, &u.AgentKey, &u.AgentLabel, &u.AgentVersion, &u.Kind, &u.BrowserCalls, &u.UsedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Only the skill ID is written to the trace. A retry or second model turn
// reuses the session's load record.
func (s *AegissStore) RecordSkillLoad(ctx context.Context, claim RunPlanning, session AgentSession, skill int64, pinned bool) error {
	kind := "skill.guidance"
	if pinned {
		kind = "skill.pinned"
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = lockPlanningClaim(ctx, tx, claim); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
        SELECT a.project_id,a.run_id,a.id,$5,c.id::text FROM public.agent_sessions a
        JOIN public.skill_candidates c ON c.id=$6
        WHERE a.project_id=$1 AND a.run_id=$2 AND a.id=$3 AND a.claim_revision=$4 AND a.state='active'
        ON CONFLICT DO NOTHING`, claim.Run.ProjectID, claim.Run.ID, session.ID, claim.Run.Revision, kind, skill)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Replayed steps without a planning session load the pin in their own session.
func (s *AegissStore) RecordRestoredSkill(ctx context.Context, claim StepAttempt, skill int64) error {
	_, err := s.pool.ExecContext(ctx, `INSERT INTO public.agent_trace(project_id,run_id,session_id,kind,reference)
        SELECT a.project_id,a.run_id,a.id,'skill.pinned',c.id::text FROM public.agent_sessions a
        JOIN public.skill_candidates c ON c.id=$4
        WHERE a.project_id=$1 AND a.run_id=$2 AND a.attempt_id=$3 AND a.parent_id IS NULL AND a.state='active'
        ON CONFLICT DO NOTHING`, claim.Run.ProjectID, claim.Run.ID, claim.ID, skill)
	return err
}

// ReactSkillUsage tracks per-skill usage counts observed across ReAct sessions
// (Planner, Worker, MainAgent, Standalone Chat) without altering PostgreSQL schema.
type ReactSkillUsage struct {
	SkillID    int64     `json:"skill_id,string"`
	SkillName  string    `json:"skill_name"`
	Calls      int64     `json:"calls"`
	LastAgent  string    `json:"last_agent,omitempty"`
	LastSource string    `json:"last_source,omitempty"`
	LastUsedAt time.Time `json:"last_used_at,omitempty"`
}

type ReactSkillUseEvent struct {
	SkillID   int64     `json:"skill_id,string"`
	SkillName string    `json:"skill_name"`
	AgentRole string    `json:"agent_role"`
	Source    string    `json:"source"`
	UsedAt    time.Time `json:"used_at"`
}

type reactSkillUsageDoc struct {
	Stats  map[int64]ReactSkillUsage `json:"stats"`
	Events []ReactSkillUseEvent      `json:"events"`
}

var skillUsageMu sync.Mutex

func reactSkillUsageKey(projectID int64) string {
	return fmt.Sprintf("react_skill_usage:%d", projectID)
}

func (s *AegissStore) LoadReactSkillUsage(ctx context.Context, projectID int64) (map[int64]ReactSkillUsage, []ReactSkillUseEvent, error) {
	if s == nil || s.pool == nil || projectID < 0 {
		return map[int64]ReactSkillUsage{}, nil, nil
	}
	raw, ok, err := s.GetSystemSetting(ctx, reactSkillUsageKey(projectID))
	if err != nil || !ok || raw == "" {
		return map[int64]ReactSkillUsage{}, nil, err
	}
	var doc reactSkillUsageDoc
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return map[int64]ReactSkillUsage{}, nil, nil
	}
	if doc.Stats == nil {
		doc.Stats = map[int64]ReactSkillUsage{}
	}
	return doc.Stats, doc.Events, nil
}

func (s *AegissStore) GlobalSkillUsage(ctx context.Context) (map[int64]ReactSkillUsage, []ReactSkillUseEvent, error) {
	// Historical events keep the original package ID. Resolve aliases only for display.
	var aliases []byte
	if err := s.pool.QueryRowContext(ctx, `SELECT coalesce(jsonb_object_agg(id,merged_into),'{}') FROM public.skill_candidates WHERE merged_into IS NOT NULL`).Scan(&aliases); err != nil {
		return nil, nil, err
	}
	var merged map[int64]int64
	if err := json.Unmarshal(aliases, &merged); err != nil {
		return nil, nil, err
	}
	rows, err := s.pool.QueryContext(ctx, `SELECT value FROM public.system_settings WHERE key ~ '^react_skill_usage:[0-9]+$'`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	stats := map[int64]ReactSkillUsage{}
	var events []ReactSkillUseEvent
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, nil, err
		}
		var doc reactSkillUsageDoc
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		for id, v := range doc.Stats {
			if dest := merged[id]; dest != 0 {
				id = dest
				v.SkillID = dest
			}
			old := stats[id]
			total := old.Calls + v.Calls
			if v.LastUsedAt.After(old.LastUsedAt) {
				old = v
			}
			old.Calls = total
			stats[id] = old
		}
		for _, event := range doc.Events {
			if dest := merged[event.SkillID]; dest != 0 {
				event.SkillID = dest
			}
			events = append(events, event)
		}
	}
	slices.SortFunc(events, func(a, b ReactSkillUseEvent) int { return b.UsedAt.Compare(a.UsedAt) })
	return stats, events, rows.Err()
}

func (s *AegissStore) RecordReactSkillUse(ctx context.Context, projectID, skillID int64, skillName, agentRole, source string) error {
	if s == nil || s.pool == nil || projectID < 0 || skillID <= 0 {
		return nil
	}
	skillUsageMu.Lock()
	defer skillUsageMu.Unlock()

	stats, events, err := s.LoadReactSkillUsage(ctx, projectID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	cur := stats[skillID]
	cur.SkillID = skillID
	if skillName != "" {
		cur.SkillName = skillName
	}
	cur.Calls++
	cur.LastAgent = agentRole
	cur.LastSource = source
	cur.LastUsedAt = now
	stats[skillID] = cur

	events = append([]ReactSkillUseEvent{{
		SkillID:   skillID,
		SkillName: skillName,
		AgentRole: agentRole,
		Source:    source,
		UsedAt:    now,
	}}, events...)
	if len(events) > 50 {
		events = events[:50]
	}

	raw, err := json.Marshal(reactSkillUsageDoc{Stats: stats, Events: events})
	if err != nil {
		return err
	}
	return s.SetSystemSetting(ctx, reactSkillUsageKey(projectID), string(raw))
}
