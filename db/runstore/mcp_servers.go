package runstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

type MCPToolCache struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type MCPServer struct {
	Discovery     string            `json:"discovery,omitempty"`
	BearerID      int64             `json:"bearer_id,omitempty"`
	BearerVersion int64             `json:"bearer_version,omitempty"`
	ProjectIDs    []int64           `json:"project_ids"`
	SaveSnapshots bool              `json:"save_snapshots"`
	AllowedTools  []string          `json:"-"`
	Stamp         string            `json:"-"`
	ID            int64             `json:"id"`
	Name          string            `json:"name"`
	Transport     string            `json:"transport"`
	URL           string            `json:"url,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	Insecure      bool              `json:"insecure"`
	Enabled       bool              `json:"enabled"`
	Tools         []MCPToolCache    `json:"tools"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

func ValidAgentTemplateKey(key string) bool {
	return validCustomKey(key) && key != "memory" && key != "research_planner"
}

const mcpServerCols = `id,name,transport,url,command,args,env,insecure,enabled,tools_cache,created_at,updated_at,stamp::text,project_ids,save_snapshots,bearer_id,bearer_version`

func scanMCPServer(sc aegissScanner, extra ...any) (*MCPServer, error) {
	var m MCPServer
	var argsRaw, envRaw, toolsRaw, projects []byte
	fields := []any{
		&m.ID, &m.Name, &m.Transport, &m.URL, &m.Command,
		&argsRaw, &envRaw, &m.Insecure, &m.Enabled, &toolsRaw,
		&m.CreatedAt, &m.UpdatedAt, &m.Stamp, &projects, &m.SaveSnapshots, &m.BearerID, &m.BearerVersion,
	}
	if err := sc.Scan(append(fields, extra...)...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(projects, &m.ProjectIDs); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(argsRaw, &m.Args)
	_ = json.Unmarshal(envRaw, &m.Env)
	_ = json.Unmarshal(toolsRaw, &m.Tools)
	if m.Args == nil {
		m.Args = []string{}
	}
	if m.Env == nil {
		m.Env = map[string]string{}
	}
	if m.Tools == nil {
		m.Tools = []MCPToolCache{}
	}
	return &m, nil
}

func (s *AegissStore) sealMCPEnv(env map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for k, v := range env {
		sealed, err := s.sealSecretField("mcp_server.env:"+k, v)
		if err != nil {
			return nil, err
		}
		out[k] = sealed
	}
	return out, nil
}

func (s *AegissStore) openMCPEnv(env map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for k, v := range env {
		plain, err := s.openSecretField("mcp_server.env:"+k, v)
		if err != nil {
			return nil, err
		}
		out[k] = plain
	}
	return out, nil
}

// ListMCPServers is the management catalog. Callers must redact it before display.
func (s *AegissStore) ListMCPServers(ctx context.Context) ([]*MCPServer, error) {
	return s.mcpConnections(ctx, "", 0, 0, 0)
}

// A conversation key alone does not identify its agent. In particular, a
// legacy conversation may have an arbitrary key, including a built-in role.
const conversationAgentIdentity = `(
 (c.agent_kind IN ('auto','assistant') AND c.agent_kind=c.agent_key)
 OR (c.agent_kind='custom' AND EXISTS (
   SELECT 1 FROM public.chat_agents a WHERE a.project_id=c.project_id AND a.agent_key=c.agent_key
   AND a.instance_id=c.agent_instance_id
 )))`

// Only read credentials for services granted to the exact session identity.
func (s *AegissStore) AgentMCPServers(ctx context.Context, project int64, agent string, conversation int64) ([]*MCPServer, error) {
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return nil, err
	}
	return s.mcpConnections(ctx, agent, scope, project, conversation)
}

func agentBindingScope(project int64, agent string) (int64, error) {
	if globalToolRole(agent) != "" {
		return 0, nil
	}
	if project <= 0 || !ValidAgentTemplateKey(agent) {
		return 0, ErrInvalidChatAgent
	}
	return project, nil
}

func (s *AegissStore) mcpConnections(ctx context.Context, agent string, scope, project, conversation int64) ([]*MCPServer, error) {
	query := `SELECT ` + mcpServerCols + ` FROM public.mcp_servers ORDER BY id`
	var args []any
	if agent != "" {
		query = `SELECT m.*,b.stamp::text,b.tools FROM (SELECT ` + mcpServerCols + ` FROM public.mcp_servers WHERE enabled) m
 JOIN public.mcp_agent_bindings b ON b.server_id=m.id WHERE b.agent_key=$1 AND b.project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)
 AND (m.project_ids='[]' OR m.project_ids @> jsonb_build_array($4::bigint))
 AND ($3::bigint=0 OR EXISTS (
 SELECT 1 FROM public.conversations c WHERE c.id=$3 AND c.project_id IS NOT DISTINCT FROM NULLIF($4::bigint,0)
 AND c.agent_key=$1 AND ` + conversationAgentIdentity + `)) ORDER BY m.id`
		args = []any{agent, scope, conversation, project}
	}
	rows, err := s.pool.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*MCPServer{}
	for rows.Next() {
		var stamp string
		var raw []byte
		var fields []any
		if agent != "" {
			fields = []any{&stamp, &raw}
		}
		m, err := scanMCPServer(rows, fields...)
		if err != nil {
			return nil, err
		}
		if m.Env, err = s.openMCPEnv(m.Env); err != nil {
			return nil, err
		}
		if agent != "" {
			m.Stamp += ":" + stamp
			if raw != nil {
				if err = json.Unmarshal(raw, &m.AllowedTools); err != nil {
					return nil, err
				}
			}
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type MCPGrant struct {
	ID    int64    `json:"id"`
	Tools []string `json:"tools"`
}
type MCPChoice struct {
	ProjectIDs []int64        `json:"project_ids"`
	ID         int64          `json:"id"`
	Name       string         `json:"name"`
	Transport  string         `json:"transport"`
	Enabled    bool           `json:"enabled"`
	Tools      []MCPToolCache `json:"tools"`
	Bound      bool           `json:"bound"`
	Allowed    []string       `json:"allowed"`
}
type MCPSelection struct {
	Revision int         `json:"revision"`
	Items    []MCPChoice `json:"items"`
}

// Role-model, built-in tool and MCP edits have independent revisions.
func (s *AegissStore) MCPSelection(ctx context.Context, project int64, agent string) (MCPSelection, error) {
	result := MCPSelection{Items: []MCPChoice{}}
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return result, err
	}
	rows, err := s.pool.QueryContext(ctx, `WITH owner AS (
 SELECT mcp_revision FROM public.global_role_models WHERE role_key=$3 AND $2::bigint=0
 UNION ALL SELECT mcp_revision FROM public.chat_agents WHERE project_id=$2 AND agent_key=$1 AND $2>0
 ) SELECT owner.mcp_revision,coalesce(m.id,0),coalesce(m.name,''),coalesce(m.transport,''),coalesce(m.enabled,false),
 coalesce(m.project_ids,'[]'),coalesce(m.tools_cache,'[]'),b.server_id IS NOT NULL,b.tools FROM owner
 LEFT JOIN public.mcp_servers m ON true LEFT JOIN public.mcp_agent_bindings b ON b.server_id=m.id AND b.agent_key=$1
 AND b.project_id IS NOT DISTINCT FROM NULLIF($2,0) ORDER BY m.name`, agent, scope, globalToolRole(agent))
	if err != nil {
		return result, err
	}
	defer rows.Close()
	for rows.Next() {
		var c MCPChoice
		var tools, allowed, projects []byte
		if err = rows.Scan(&result.Revision, &c.ID, &c.Name, &c.Transport, &c.Enabled, &projects, &tools, &c.Bound, &allowed); err != nil {
			return result, err
		}
		if err = json.Unmarshal(projects, &c.ProjectIDs); err != nil {
			return result, err
		}
		if c.ID == 0 {
			continue
		}
		if err = json.Unmarshal(tools, &c.Tools); err != nil {
			return result, err
		}
		if allowed != nil {
			if err = json.Unmarshal(allowed, &c.Allowed); err != nil {
				return result, err
			}
		}
		result.Items = append(result.Items, c)
	}
	if err = rows.Err(); err != nil {
		return result, err
	}
	if result.Revision == 0 {
		return result, sql.ErrNoRows
	}
	return result, nil
}

var ErrInvalidMCPGrant = errors.New("invalid_mcp_grant")

func (s *AegissStore) SaveMCPSelection(ctx context.Context, project int64, agent string, revision int, grants []MCPGrant) error {
	scope, err := agentBindingScope(project, agent)
	if err != nil {
		return err
	}
	if grants == nil {
		return ErrInvalidMCPGrant
	}
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if scope == 0 {
		err = tx.QueryRowContext(ctx, `UPDATE public.global_role_models SET mcp_revision=mcp_revision+1 WHERE role_key=$1 AND mcp_revision=$2 RETURNING mcp_revision`, globalToolRole(agent), revision).Scan(&revision)
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE public.chat_agents SET mcp_revision=mcp_revision+1 WHERE project_id=$1 AND agent_key=$2 AND mcp_revision=$3 RETURNING mcp_revision`, scope, agent, revision).Scan(&revision)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAegissStale
	}
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(grants))
	for _, g := range grants {
		if g.ID <= 0 || slices.Contains(ids, g.ID) || (g.Tools != nil && len(g.Tools) == 0) {
			return ErrInvalidMCPGrant
		}
		ids = append(ids, g.ID)
		raw, err := json.Marshal(g.Tools)
		if err != nil {
			return err
		}
		// Keep an existing disabled grant or a temporarily undiscovered filter,
		// but never add a disabled service or an unknown tool.
		res, err := tx.ExecContext(ctx, `INSERT INTO public.mcp_agent_bindings AS b(server_id,project_id,agent_key,tools)
 SELECT m.id,NULLIF($2::bigint,0),$3,NULLIF($4::jsonb,'null')
 FROM public.mcp_servers m LEFT JOIN public.mcp_agent_bindings old ON old.server_id=m.id AND old.agent_key=$3
 AND old.project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0)
 WHERE m.id=$1 AND (m.enabled OR (old.server_id IS NOT NULL AND old.tools IS NOT DISTINCT FROM NULLIF($4::jsonb,'null')))
 AND NOT EXISTS (SELECT 1 FROM jsonb_array_elements_text(NULLIF($4::jsonb,'null')) wanted(name)
 WHERE NOT coalesce(old.tools ? wanted.name,false) AND NOT EXISTS (
 SELECT 1 FROM jsonb_array_elements(m.tools_cache) tool WHERE tool->>'name'=wanted.name))
 FOR SHARE OF m
 ON CONFLICT (agent_key,project_id,server_id) DO UPDATE SET tools=excluded.tools,stamp=CASE WHEN b.tools IS DISTINCT FROM excluded.tools THEN gen_random_uuid() ELSE b.stamp END`, g.ID, scope, agent, raw)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return ErrInvalidMCPGrant
		}
	}
	raw, _ := json.Marshal(ids)
	_, err = tx.ExecContext(ctx, `DELETE FROM public.mcp_agent_bindings WHERE agent_key=$1 AND project_id IS NOT DISTINCT FROM NULLIF($2::bigint,0) AND server_id NOT IN (SELECT jsonb_array_elements_text($3::jsonb)::bigint)`, agent, scope, raw)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) BeginMCPCall(ctx context.Context, p, task, conv, id int64, stamp, role, tool string) (int64, bool, error) {
	var call int64
	var allowed bool
	scope, err := agentBindingScope(p, role)
	if err != nil {
		return 0, false, err
	}
	err = s.pool.QueryRowContext(ctx, `INSERT INTO public.domain_mcp_calls(project_id,exploration_id,conversation_id,server_id,role,tool,status)
 SELECT NULLIF($1::bigint,0),NULLIF($2::bigint,0),NULLIF($3::bigint,0),$4,$5,$6,
 CASE WHEN EXISTS(SELECT 1 FROM public.mcp_agent_bindings b JOIN public.mcp_servers m ON m.id=b.server_id
 WHERE b.project_id IS NOT DISTINCT FROM NULLIF($8::bigint,0) AND b.server_id=$4 AND m.enabled AND b.agent_key=$5
 AND (m.project_ids='[]' OR m.project_ids @> jsonb_build_array($1::bigint))
 AND (m.bearer_id=0 OR EXISTS(SELECT FROM public.project_credentials pc
 WHERE pc.project_id=$1 AND pc.id=m.bearer_id AND pc.version=m.bearer_version AND pc.purpose='http.bearer' AND pc.revoked_at IS NULL))
 AND m.stamp::text||':'||b.stamp::text=$7 AND (b.tools IS NULL OR b.tools ? $6))
 THEN 'running' ELSE 'denied' END
 WHERE EXISTS(SELECT 1 FROM public.explorations WHERE project_id=$1 AND id=$2)
 OR EXISTS(SELECT 1 FROM public.conversations c WHERE c.project_id IS NOT DISTINCT FROM NULLIF($1,0) AND c.id=$3 AND c.agent_key=$5 AND `+conversationAgentIdentity+`)
 RETURNING id,status='running'`, p, task, conv, id, role, tool, stamp, scope).Scan(&call, &allowed)
	return call, allowed, err
}

func (s *AegissStore) EndMCPCall(ctx context.Context, id int64, ok bool) error {
	_, err := s.pool.ExecContext(ctx, `UPDATE public.domain_mcp_calls SET status=CASE WHEN $2 THEN 'ok' ELSE 'failed' END,finished_at=now() WHERE id=$1`, id, ok)
	return err
}

func (s *AegissStore) RecentMCPCalls(ctx context.Context) (json.RawMessage, error) {
	var raw json.RawMessage
	err := s.pool.QueryRowContext(ctx, `SELECT coalesce(json_agg(t),'[]') FROM (SELECT * FROM public.domain_mcp_calls ORDER BY id DESC LIMIT 100)t`).Scan(&raw)
	return raw, err
}

func (s *AegissStore) GetMCPServer(ctx context.Context, id int64) (*MCPServer, error) {
	m, err := scanMCPServer(s.pool.QueryRowContext(ctx, `SELECT `+mcpServerCols+` FROM public.mcp_servers WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if m.Env, err = s.openMCPEnv(m.Env); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *AegissStore) SaveMCPServer(ctx context.Context, m *MCPServer) (int64, error) {
	sealedEnv, err := s.sealMCPEnv(nonNilMap(m.Env))
	if err != nil {
		return 0, err
	}
	args, _ := json.Marshal(nonNilSlice(m.Args))
	env, _ := json.Marshal(sealedEnv)
	projects, _ := json.Marshal(nonNilSlice(m.ProjectIDs))
	params := []any{m.Name, m.Transport, m.URL, m.Command, args, env, m.Insecure, m.Enabled, projects, m.SaveSnapshots, m.BearerID, m.BearerVersion}
	// Count distinct existing IDs in the same statement as the write.
	const validScope = `(SELECT count(*) FROM public.projects WHERE id IN
 (SELECT jsonb_array_elements_text($9::jsonb)::bigint))=jsonb_array_length($9::jsonb)`
	query := `INSERT INTO public.mcp_servers(name,transport,url,command,args,env,insecure,enabled,project_ids,save_snapshots,bearer_id,bearer_version)
 SELECT $1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12 WHERE ` + validScope + ` RETURNING id`
	if m.ID != 0 {
		query = `UPDATE public.mcp_servers SET name=$1,transport=$2,url=$3,command=$4,args=$5,env=$6,insecure=$7,enabled=$8,project_ids=$9::jsonb,save_snapshots=$10,bearer_id=$11,bearer_version=$12,tools_cache='[]',updated_at=clock_timestamp(),stamp=gen_random_uuid()
 WHERE id=$13 AND updated_at=$14 AND ` + validScope + ` RETURNING id`
		params = append(params, m.ID, m.UpdatedAt)
	}
	if err := s.pool.QueryRowContext(ctx, query, params...).Scan(&m.ID); err != nil {
		return 0, err
	}
	return m.ID, nil
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func nonNilMap(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

func (s *AegissStore) DeleteMCPServer(ctx context.Context, id int64) error {
	return s.pool.QueryRowContext(ctx, `DELETE FROM public.mcp_servers WHERE id=$1 RETURNING id`, id).Scan(&id)
}

func (s *AegissStore) SetMCPEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.pool.QueryRowContext(ctx, `UPDATE public.mcp_servers SET enabled=$2,updated_at=clock_timestamp(),stamp=gen_random_uuid() WHERE id=$1 RETURNING id`, id, enabled).Scan(&id)
}

func (s *AegissStore) CacheMCPTools(ctx context.Context, m *MCPServer, tools []MCPToolCache) error {
	raw, _ := json.Marshal(append([]MCPToolCache{}, tools...))
	var id int64
	return s.pool.QueryRowContext(ctx, `UPDATE public.mcp_servers SET tools_cache=$2 WHERE id=$1 AND enabled AND stamp=$3 RETURNING id`, m.ID, raw, m.Stamp).Scan(&id)
}

// An automatic discovery cannot replace a catalog refreshed manually while
// the background connection was in flight.
func (s *AegissStore) CacheDiscoveredMCPTools(ctx context.Context, m *MCPServer, tools []MCPToolCache) error {
	raw, _ := json.Marshal(nonNilSlice(tools))
	var id int64
	return s.pool.QueryRowContext(ctx, `UPDATE public.mcp_servers SET tools_cache=$2 WHERE id=$1 AND enabled AND stamp=$3 AND tools_cache='[]'::jsonb RETURNING id`, m.ID, raw, m.Stamp).Scan(&id)
}
