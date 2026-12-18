package runstore

import (
	"testing"
	"time"
)

func TestStage2MCPAndAPITokens(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	store, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}

	proj, err := store.CreateProject(ctx, "stage2-test", fmtUniqueKey("s2"))
	if err != nil {
		t.Fatal(err)
	}

	srvID, err := store.SaveMCPServer(ctx, &MCPServer{
		Name:      "echo_srv",
		Transport: "stdio",
		Command:   "echo",
		Args:      []string{"hi"},
		Enabled:   true,
	})
	if err != nil || srvID <= 0 {
		t.Fatalf("SaveMCPServer failed: id=%d err=%v", srvID, err)
	}
	srv, err := store.GetMCPServer(ctx, srvID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CacheMCPTools(ctx, srv, []MCPToolCache{{Name: "mcp__echo_srv__ping", Description: "ping"}}); err != nil {
		t.Fatalf("CacheMCPTools failed: %v", err)
	}
	gotSrv, err := store.GetMCPServer(ctx, srvID)
	if err != nil || gotSrv == nil || len(gotSrv.Tools) != 1 {
		t.Fatalf("GetMCPServer failed: got=%+v err=%v", gotSrv, err)
	}

	exp := time.Now().Add(24 * time.Hour)
	tok, plaintext, err := store.CreateAPIToken(ctx, &proj.ID, "ci-token", []string{APIScopeRead, APIScopeRunCtrl}, 2, &exp)
	if err != nil || tok == nil || plaintext == "" {
		t.Fatalf("CreateAPIToken failed: tok=%+v err=%v", tok, err)
	}
	lookedUp, err := store.APITokenByHash(ctx, HashAPIToken(plaintext))
	if err != nil || lookedUp == nil || lookedUp.ID != tok.ID || !lookedUp.Active(time.Now()) {
		t.Fatalf("APITokenByHash failed: %+v err=%v", lookedUp, err)
	}
	if err := store.InsertMCPAudit(ctx, MCPAuditEntry{
		ProjectID:  &proj.ID,
		TokenID:    tok.ID,
		TokenName:  tok.Name,
		Tool:       "list_tasks",
		OK:         true,
		Result:     "[]",
		DurationMS: 3,
	}); err != nil {
		t.Fatalf("InsertMCPAudit failed: %v", err)
	}
	audits, err := store.ListMCPAudit(ctx, proj.ID, tok.ID, 10)
	if err != nil || len(audits) != 1 {
		t.Fatalf("ListMCPAudit failed: len=%d err=%v", len(audits), err)
	}
}

func fmtUniqueKey(prefix string) string {
	return prefix + "-" + time.Now().UTC().Format("20060102150405.000000000")
}
