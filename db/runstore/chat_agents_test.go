package runstore

import (
	"errors"
	"testing"
)

func TestChatAgentBindingAndLegacyIsolation(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, "chat-test", fmtUniqueKey("chat-test"))
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := pool.QueryRowContext(ctx, `INSERT INTO conversations(project_id,agent_key) VALUES($1,'auto') RETURNING id`, project.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.GetConversation(ctx, id)
	if err != nil || legacy.AgentKind != "legacy" {
		t.Fatalf("free-form auto key acquired authority: %+v %v", legacy, err)
	}
	for _, key := range []string{"auto", "assistant", "mainagent", "planner", "worker", "worker.1", "bad key", ""} {
		if _, err := store.SaveChatAgent(ctx, project.ID, ChatAgent{Key: key, Name: "test", Prompt: "prompt"}, true); !errors.Is(err, ErrInvalidChatAgent) {
			t.Errorf("key %q: %v", key, err)
		}
	}
	item := ChatAgent{Key: "reader", Name: "Reader", Prompt: "Read the report."}
	if _, err := store.SaveChatAgent(ctx, project.ID, item, true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SaveChatAgent(ctx, project.ID, item, true); !errors.Is(err, ErrAegissConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	chat, err := store.CreateConversation(ctx, &project.ID, item.Key, "Test", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.DeleteChatAgent(ctx, project.ID, item.Key); err != nil {
		t.Fatal(err)
	}
	old, err := store.GetConversation(ctx, chat.ID)
	if err != nil || old.AgentKind != "custom" || old.AgentPrompt != item.Prompt || old.AgentName != item.Name {
		t.Fatalf("lost agent snapshot: %+v %v", old, err)
	}
	if _, err := store.CreateConversation(ctx, &project.ID, item.Key, "Test", nil); !errors.Is(err, ErrInvalidChatAgent) {
		t.Errorf("deleted agent: %v", err)
	}
}
