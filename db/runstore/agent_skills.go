package runstore

import (
	"context"
	"database/sql"
	"errors"
)

type SkillBindings struct {
	Roles        []string `json:"roles,omitempty"`
	DomainAgents int      `json:"domain_agents"`
}

// The catalog is global. Count custom agents across domains without exposing
// their identities. Identical keys in different domains are separate agents.
func (s *AegissStore) SkillBindings(ctx context.Context, first, last int64) (map[int64]SkillBindings, error) {
	rows, err := s.pool.QueryContext(ctx, `
        SELECT skill_id, CASE WHEN project_id IS NULL THEN agent_key ELSE '' END AS role, count(*)
        FROM public.skill_agent_bindings WHERE skill_id BETWEEN $1 AND $2
        GROUP BY 1, 2 ORDER BY 1, 2`, first, last)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make(map[int64]SkillBindings)
	for rows.Next() {
		var id int64
		var role string
		var count int
		if err := rows.Scan(&id, &role, &count); err != nil {
			return nil, err
		}
		b := bindings[id]
		if role == "" {
			b.DomainAgents = count
		} else {
			b.Roles = append(b.Roles, role)
		}
		bindings[id] = b
	}
	return bindings, rows.Err()
}

type SkillChoice struct {
	ID          int64  `json:"id,string"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Enabled     bool   `json:"enabled"`
	Bound       bool   `json:"bound"`
}

type SkillSelection struct {
	Revision int           `json:"revision"`
	Items    []SkillChoice `json:"items"`
}

func (s *AegissStore) SkillSelection(ctx context.Context, project int64, agent string) (SkillSelection, error) {
	result := SkillSelection{Items: []SkillChoice{}}
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return result, err
	}
	rows, err := s.pool.QueryContext(ctx, `WITH owner AS (
 SELECT skill_revision FROM public.global_role_models WHERE role_key=$3 AND $2::bigint=0
 UNION ALL SELECT skill_revision FROM public.chat_agents WHERE project_id=$2 AND agent_key=$1 AND $2>0
 ), choices AS (
 SELECT c.id,c.manifest,c.review_state='enabled' enabled,b.skill_id IS NOT NULL bound
 FROM public.skill_candidates c LEFT JOIN public.skill_agent_bindings b ON b.skill_id=c.id
 AND b.agent_key=$1 AND b.project_id IS NOT DISTINCT FROM NULLIF($2,0)
 WHERE c.merged_into IS NULL AND (c.review_state='enabled' OR b.skill_id IS NOT NULL)
 )
 SELECT skill_revision,coalesce(id,0),coalesce(manifest->>'name',''),coalesce(manifest->>'description',''),
 coalesce(manifest->>'version',''),coalesce(enabled,false),coalesce(bound,false)
 FROM owner LEFT JOIN choices ON true ORDER BY manifest->>'name',id`, agent, scope, globalToolRole(agent))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var v SkillChoice
		if err = rows.Scan(&result.Revision, &v.ID, &v.Name, &v.Description, &v.Version, &v.Enabled, &v.Bound); err != nil {
			return result, err
		}
		if v.ID != 0 {
			result.Items = append(result.Items, v)
		}
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if result.Revision == 0 {
		return result, sql.ErrNoRows
	}
	return result, nil
}

var ErrInvalidSkillGrant = errors.New("invalid_skill_grant")

func (s *AegissStore) SaveSkillSelection(ctx context.Context, project int64, agent string, revision int, ids []int64) error {
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return err
	}
	if ids == nil {
		return ErrInvalidSkillGrant
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Previously selected disabled skills can be retained or removed but never newly granted.
	var count int
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT id FROM public.skill_candidates c
 WHERE merged_into IS NULL AND id=ANY($3::bigint[]) AND (review_state='enabled' OR EXISTS (
 SELECT FROM public.skill_agent_bindings WHERE skill_id=c.id AND agent_key=$1 AND project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)))
 ORDER BY id FOR SHARE) chosen`, agent, scope, ids).Scan(&count)
	if err != nil {
		return err
	}
	if count != len(ids) {
		return ErrInvalidSkillGrant
	}
	if scope == 0 {
		err = tx.QueryRowContext(ctx, `UPDATE public.global_role_models SET skill_revision=skill_revision+1 WHERE role_key=$1 AND skill_revision=$2 RETURNING skill_revision`, globalToolRole(agent), revision).Scan(&revision)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE public.chat_agents SET skill_revision=skill_revision+1 WHERE project_id=$1 AND agent_key=$2 AND skill_revision=$3 RETURNING skill_revision`, scope, agent, revision).Scan(&revision)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM public.skill_agent_bindings WHERE agent_key=$1 AND project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)`, agent, scope); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO public.skill_agent_bindings(agent_key,project_id,skill_id) SELECT $1,NULLIF($2::bigint,0),unnest($3::bigint[])`, agent, scope, ids); err != nil {
		return err
	}
	return tx.Commit()
}

const grantedSkill = `($4::bigint=0 OR EXISTS (SELECT FROM public.projects policy WHERE policy.id=$4 AND
 (policy.skill_allowlist IS NULL OR (manifest->>'name')=ANY(policy.skill_allowlist)))) AND merged_into IS NULL AND review_state='enabled' AND id IN (
 SELECT b.skill_id FROM public.skill_agent_bindings b WHERE b.agent_key=$1 AND b.project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)
 AND ($3::bigint=0 OR EXISTS (
 SELECT 1 FROM public.conversations c WHERE c.id=$3 AND c.project_id IS NOT DISTINCT FROM NULLIF($4::bigint,0)
 AND c.agent_key=$1 AND ` + conversationAgentIdentity + `)))`

func (s *AegissStore) AgentSkills(ctx context.Context, project int64, agent string, conversation int64) ([]SkillCandidate, error) {
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return nil, err
	}
	return s.querySkills(ctx, grantedSkill+" ORDER BY id", agent, scope, conversation, project)
}

func (s *AegissStore) AgentSkill(ctx context.Context, project int64, agent string, conversation, id int64) (SkillCandidate, error) {
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return SkillCandidate{}, err
	}
	return scanSkillCandidate(s.pool.QueryRowContext(ctx, `SELECT `+skillFields+` FROM public.skill_candidates WHERE `+grantedSkill+` AND id=$5`, agent, scope, conversation, project, id))
}

// Legacy worker slots and delegated planners share their global model role.
func (r AgentRole) SkillAgentKey() string {
	if r.Kind == "subplanner" {
		return "planner"
	}
	return SessionAgentKey(r.Kind)
}

func (s *AegissStore) EnabledBuiltinSkill(ctx context.Context, project int64, role AgentRole, name string) (SkillCandidate, error) {
	return scanSkillCandidate(s.pool.QueryRowContext(ctx, `SELECT `+skillFields+` FROM public.skill_candidates WHERE `+grantedSkill+`
 AND upload_id IS NULL AND archive IS NULL AND manifest->>'name'=$5`, role.SkillAgentKey(), 0, 0, project, name))
}

// AgentHasEnabledSkill reports whether the specified agent/conversation is granted
// an enabled skill matching name (used to auto-select specialized sandbox images).
func (s *AegissStore) AgentHasEnabledSkill(ctx context.Context, project int64, agent string, conversation int64, name string) bool {
	if s == nil || agent == "" || name == "" {
		return false
	}
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return false
	}
	var exists bool
	_ = s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM public.skill_candidates WHERE `+grantedSkill+` AND manifest->>'name'=$5)`, agent, scope, conversation, project, name).Scan(&exists)
	return exists
}
