package runstore

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type ChatAgent struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	Prompt       string `json:"prompt"`
	LLMProfileID *int64 `json:"llm_profile_id,omitempty"`
}

var chatAgentKey = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)
var ErrInvalidChatAgent = errors.New("invalid_chat_agent")

func validCustomKey(key string) bool {
	switch key {
	case "auto", "assistant", "research_planner", "main", "mainagent", "planner", "subplanner", "worker", "human", "system", "goals":
		return false
	}
	return chatAgentKey.MatchString(key)
}

func (s *AegissStore) ListChatAgents(ctx context.Context, project int64) ([]ChatAgent, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT agent_key,name,prompt,llm_profile_id FROM public.chat_agents WHERE project_id=$1 ORDER BY name,agent_key`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ChatAgent{}
	for rows.Next() {
		var item ChatAgent
		if err := rows.Scan(&item.Key, &item.Name, &item.Prompt, &item.LLMProfileID); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *AegissStore) SaveChatAgent(ctx context.Context, project int64, item ChatAgent, create bool) (ChatAgent, error) {
	item.Name, item.Prompt = strings.TrimSpace(item.Name), strings.TrimSpace(item.Prompt)
	if project <= 0 || (create && slices.Contains(globalRoleKeys, item.Key)) || !validCustomKey(item.Key) || item.Name == "" || item.Prompt == "" ||
		utf8.RuneCountInString(item.Name) > 64 || utf8.RuneCountInString(item.Prompt) > 12000 ||
		strings.ContainsRune(item.Name, 0) || strings.ContainsRune(item.Prompt, 0) {
		return item, ErrInvalidChatAgent
	}
	query := `UPDATE public.chat_agents SET name=$3,prompt=$4,llm_profile_id=$5 WHERE project_id=$1 AND agent_key=$2`
	if create {
		query = `INSERT INTO public.chat_agents(project_id,agent_key,name,prompt,llm_profile_id) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`
	}
	res, err := s.pool.ExecContext(ctx, query, project, item.Key, item.Name, item.Prompt, item.LLMProfileID)
	if err != nil {
		return item, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if create {
			return item, ErrAegissConflict
		}
		return item, sql.ErrNoRows
	}
	return item, nil
}

func (s *AegissStore) DeleteChatAgent(ctx context.Context, project int64, key string) error {
	if !validCustomKey(key) {
		return ErrInvalidChatAgent
	}
	return s.pool.QueryRowContext(ctx, `DELETE FROM public.chat_agents WHERE project_id=$1 AND agent_key=$2 RETURNING agent_key`, project, key).Scan(&key)
}

// Include saved conversations so permissions remain manageable after a
// template is removed. Do not expose prompts through role pickers.
func (s *AegissStore) ChatAgentKeys(ctx context.Context, project int64) ([]string, error) {
	rows, err := s.pool.QueryContext(ctx, `SELECT agent_key FROM public.chat_agents WHERE project_id=$1
        UNION SELECT agent_key FROM public.conversations WHERE project_id=$1 AND agent_kind='custom' ORDER BY agent_key`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{"assistant", "auto", "research_planner"}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
