package runstore

import (
	"encoding/json"
	"strings"
	"time"
)

// TodoItem represents one entry recorded by the agent's TodoWrite tool.
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// SessionTodos stores the latest valid TodoWrite snapshot for an agent session.
type SessionTodos struct {
	ID        int64      `json:"id"`
	Items     []TodoItem `json:"items"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// ParseTodoWriteInput parses the JSON input payload from a TodoWrite tool_use activity.
// It distinguishes missing "todos" fields from an explicit empty "todos": [] list.
func ParseTodoWriteInput(detail string) ([]TodoItem, bool) {
	var in struct {
		Todos []TodoItem `json:"todos"`
	}
	if err := json.Unmarshal([]byte(detail), &in); err != nil || in.Todos == nil {
		return nil, false
	}
	items := make([]TodoItem, 0, len(in.Todos))
	for _, item := range in.Todos {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(item.Status))
		if status == "" {
			status = "pending"
		}
		items = append(items, TodoItem{
			Content: content,
			Status:  status,
		})
	}
	return items, true
}
