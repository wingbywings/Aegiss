package runstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

type Conversation struct {
	AgentKind       string     `json:"agent_kind"`
	AgentName       string     `json:"agent_name,omitempty"`
	AgentPrompt     string     `json:"-"`
	ID              int64      `json:"id"`
	ProjectID       *int64     `json:"project_id,omitempty"`
	AgentKey        string     `json:"agent_key"`
	Title           string     `json:"title"`
	LLMProfileID    *int64     `json:"llm_profile_id,omitempty"`
	InstanceModelID string     `json:"instance_model_id,omitempty"`
	SandboxScope    string     `json:"sandbox_scope"`
	SandboxOwnerID  string     `json:"sandbox_owner_id"`
	Pinned          bool       `json:"pinned"`
	PinnedAt        *time.Time `json:"pinned_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

type ServerLog struct {
	ID        int64     `json:"id"`
	Level     string    `json:"level"`
	Tag       string    `json:"tag"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

var ErrConversationNotFound = errors.New("conversation not found")

const convCols = `id, project_id, agent_key, agent_kind, agent_name, agent_prompt, title, llm_profile_id, instance_model_id, sandbox_scope, sandbox_owner_id, pinned_at, created_at, updated_at`

func scanConversation(sc aegissScanner, extra ...any) (*Conversation, error) {
	var c Conversation
	fields := []any{
		&c.ID, &c.ProjectID, &c.AgentKey, &c.AgentKind, &c.AgentName, &c.AgentPrompt, &c.Title, &c.LLMProfileID,
		&c.InstanceModelID, &c.SandboxScope, &c.SandboxOwnerID, &c.PinnedAt, &c.CreatedAt, &c.UpdatedAt,
	}
	if err := sc.Scan(append(fields, extra...)...); err != nil {
		return nil, err
	}
	c.Pinned = c.PinnedAt != nil
	return &c, nil
}

func (s *AegissStore) CreateConversation(ctx context.Context, projectID *int64, agentKey, title string, llmProfileID *int64) (*Conversation, error) {
	return s.CreateConversationWithModel(ctx, projectID, agentKey, title, ConversationModel{LLMProfileID: llmProfileID})
}

// An empty choice inherits the template. UseModelPool explicitly skips its preference.
type ConversationModel struct {
	LLMProfileID    *int64 `json:"llm_profile_id"`
	InstanceModelID string `json:"instance_model_id"`
	UseModelPool    bool   `json:"use_model_pool"`
}

func (s *AegissStore) CreateConversationWithModel(ctx context.Context, projectID *int64, agentKey, title string, model ConversationModel) (*Conversation, error) {
	if (model.LLMProfileID != nil && model.InstanceModelID != "") ||
		(model.UseModelPool && (model.LLMProfileID != nil || model.InstanceModelID != "")) {
		return nil, errors.New("invalid_conversation_model")
	}
	agentKey = strings.TrimSpace(agentKey)
	if agentKey == "" {
		agentKey = "assistant"
		if projectID != nil {
			agentKey = "auto"
		}
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "New conversation"
	}
	if agentKey != "assistant" && (projectID == nil || *projectID <= 0) {
		return nil, ErrInvalidChatAgent
	}
	// Snapshot the selected template atomically. Editing or deleting it must
	// never change the instructions of an existing transcript.
	if agentKey != "assistant" && agentKey != "auto" && agentKey != "research_planner" {
		c, err := scanConversation(s.pool.QueryRowContext(ctx, `
            INSERT INTO public.conversations(project_id,agent_key,agent_kind,agent_name,agent_prompt,agent_instance_id,title,llm_profile_id,instance_model_id)
            SELECT project_id,agent_key,'custom',name,prompt,instance_id,$3,
                   CASE WHEN $6 OR $5 <> '' THEN NULL ELSE coalesce($4,llm_profile_id) END, $5
            FROM public.chat_agents WHERE project_id=$1 AND agent_key=$2
            RETURNING `+convCols, projectID, agentKey, utf8Clean(title), model.LLMProfileID, model.InstanceModelID, model.UseModelPool))
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrInvalidChatAgent
		}
		return c, err
	}
	return scanConversation(s.pool.QueryRowContext(ctx, `
        INSERT INTO public.conversations(project_id, agent_key, agent_kind, title, llm_profile_id, instance_model_id)
        VALUES ($1, $2, $2, $3, $4, $5)
        RETURNING `+convCols, projectID, agentKey, utf8Clean(title), model.LLMProfileID, model.InstanceModelID))
}

func (s *AegissStore) GetConversation(ctx context.Context, id int64) (*Conversation, error) {
	c, err := scanConversation(s.pool.QueryRowContext(ctx, `SELECT `+convCols+` FROM public.conversations WHERE id=$1`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

type ConversationListItem struct {
	*Conversation
	LastModel       string `json:"last_model,omitempty"`
	ModelActivityID int64  `json:"model_activity_id,omitempty"`
	Running         bool   `json:"running,omitempty"`
}

func (s *AegissStore) ListConversations(ctx context.Context, projectID int64) ([]ConversationListItem, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT c.*, coalesce(m.summary, ''), coalesce(m.id, 0)
		FROM (
			SELECT `+convCols+` FROM public.conversations
			WHERE ($1::bigint = 0 OR project_id = $1)
			ORDER BY pinned_at DESC NULLS LAST, updated_at DESC, id DESC LIMIT 200
		) c
		LEFT JOIN LATERAL (
			SELECT id, summary FROM public.conversation_activities
			WHERE conversation_id = c.id AND kind = 'model'
			ORDER BY id DESC LIMIT 1
		) m ON true
		ORDER BY c.pinned_at DESC NULLS LAST, c.updated_at DESC, c.id DESC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConversationListItem{}
	for rows.Next() {
		var item ConversationListItem
		c, err := scanConversation(rows, &item.LastModel, &item.ModelActivityID)
		if err != nil {
			return nil, err
		}
		item.Conversation = c
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *AegissStore) UpdateConversationTitle(ctx context.Context, id int64, title string) error {
	_, err := s.pool.ExecContext(ctx, `UPDATE public.conversations SET title=$2, updated_at=now() WHERE id=$1`, id, utf8Clean(strings.TrimSpace(title)))
	return err
}

func (s *AegissStore) SetConversationPin(ctx context.Context, id int64, pinned bool) error {
	if pinned {
		_, err := s.pool.ExecContext(ctx, `UPDATE public.conversations SET pinned_at=coalesce(pinned_at,now()), updated_at=now() WHERE id=$1`, id)
		return err
	}
	_, err := s.pool.ExecContext(ctx, `UPDATE public.conversations SET pinned_at=NULL, updated_at=now() WHERE id=$1`, id)
	return err
}

func (s *AegissStore) DeleteConversation(ctx context.Context, id int64) error {
	res, err := s.pool.ExecContext(ctx, `DELETE FROM public.conversations WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConversationNotFound
	}
	return nil
}

func (s *AegissStore) AppendConvActivity(ctx context.Context, convID int64, a *Activity) error {
	tx, err := s.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO public.conversation_activities(
			conversation_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)
		RETURNING id, created_at
	`, convID, utf8Clean(a.Worker), utf8Clean(a.Kind), utf8Clean(a.Tool), utf8Clean(a.ToolUseID),
		a.IsError, utf8Clean(a.Summary), utf8Clean(a.Detail),
		a.InputTokens, a.OutputTokens, a.CacheReadTokens, a.CacheWriteTokens).Scan(&a.ID, &a.CreatedAt); err != nil {
		return err
	}
	a.ConversationID = convID
	_, err = tx.ExecContext(ctx, `UPDATE public.conversations SET updated_at=now() WHERE id=$1`, convID)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *AegissStore) ListConvActivities(ctx context.Context, convID, afterID int64, limit int) ([]Activity, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT id, conversation_id, worker, kind, tool, tool_use_id, is_error,
			summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
		FROM public.conversation_activities
		WHERE conversation_id=$1 AND id > $2
		ORDER BY id ASC LIMIT $3
	`, convID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ConversationID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ConvActivityPage returns up to limit transcript rows before the cursor
// (0 = newest) in chronological order. Model selections and usage rows are omitted.
func (s *AegissStore) ConvActivityPage(ctx context.Context, convID, before int64, limit int) ([]Activity, bool, error) {
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT * FROM (
			SELECT id, conversation_id, worker, kind, tool, tool_use_id, is_error,
				summary, detail, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, created_at
			FROM public.conversation_activities
			WHERE conversation_id=$1 AND kind NOT IN ('model','usage')
			  AND ($2::bigint=0 OR id<$2)
			ORDER BY id DESC LIMIT $3
		) recent ORDER BY id
	`, convID, before, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []Activity{}
	for rows.Next() {
		var a Activity
		if err := rows.Scan(
			&a.ID, &a.ConversationID, &a.Worker, &a.Kind, &a.Tool, &a.ToolUseID, &a.IsError,
			&a.Summary, &a.Detail, &a.InputTokens, &a.OutputTokens, &a.CacheReadTokens, &a.CacheWriteTokens, &a.CreatedAt,
		); err != nil {
			return nil, false, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[1:]
	}
	return out, more, nil
}

// ConvLatestTodos returns the latest valid TodoWrite snapshot for a conversation.
func (s *AegissStore) ConvLatestTodos(ctx context.Context, convID int64) (*SessionTodos, error) {
	rows, err := s.pool.QueryContext(ctx, `
		SELECT a.id, a.detail, a.created_at
		FROM public.conversation_activities a
		WHERE a.conversation_id=$1
		  AND a.kind='tool_use'
		  AND a.tool='TodoWrite'
		  AND NOT EXISTS (
			SELECT 1 FROM public.conversation_activities r
			WHERE r.conversation_id=$1
			  AND r.kind='tool_result'
			  AND r.tool_use_id=a.tool_use_id
			  AND a.tool_use_id<>''
			  AND r.is_error
		  )
		ORDER BY a.id DESC
	`, convID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id        int64
			detail    string
			createdAt time.Time
		)
		if err := rows.Scan(&id, &detail, &createdAt); err != nil {
			return nil, err
		}
		items, ok := ParseTodoWriteInput(detail)
		if !ok {
			continue
		}
		return &SessionTodos{
			ID:        id,
			Items:     items,
			UpdatedAt: createdAt,
		}, nil
	}
	return nil, rows.Err()
}

func (s *AegissStore) InsertServerLog(ctx context.Context, level, tag, text string) (int64, error) {
	var id int64
	err := s.pool.QueryRowContext(ctx, `
		INSERT INTO public.server_logs(level, tag, text)
		VALUES ($1, $2, $3) RETURNING id
	`, utf8Clean(level), utf8Clean(tag), utf8Clean(text)).Scan(&id)
	return id, err
}

func (s *AegissStore) RecentServerLogs(ctx context.Context, limit int) ([]ServerLog, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.pool.QueryContext(ctx, `
		SELECT id, level, tag, text, created_at
		FROM public.server_logs ORDER BY id DESC LIMIT $1
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServerLog{}
	for rows.Next() {
		var l ServerLog
		if err := rows.Scan(&l.ID, &l.Level, &l.Tag, &l.Text, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	// Reverse to chronological ascending order
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}
