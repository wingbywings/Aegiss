package runstore

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/wingbywings/Aegiss/internal/credential"
	dt "github.com/wingbywings/Aegiss/internal/domaintransfer"
)

func TestDomainTransferRoundTrip(t *testing.T) {
	ctx, s, p, _ := m2Store(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	vault, err := credential.FromKey(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)))
	check(err)
	const previous, current = "test-only-retired-opaque-value", "test-only-active-opaque-value"
	cred, err := s.CreateCredential(ctx, vault, p, "demo", "http.bearer", []byte(previous), "create")
	check(err)
	_, err = s.RotateCredential(ctx, vault, p, cred.ID, cred.Version, []byte(current))
	check(err)
	dir := t.TempDir()
	e, err := s.CreateExplorationWithPolicy(ctx, p, nil, "domain notes", "test", 1, 0, false, nil, "en", true, false)
	check(err)
	_, err = s.CreateExplorationWithPolicy(ctx, p, nil, "standard", "test", 1, 0, true, nil, "en", false, false)
	check(err)
	_, err = s.CreateExplorationWithPolicy(ctx, p, nil, "restricted", "test", 1, 0, true, nil, "en", false, true)
	check(err)
	root := filepath.Join(dir, "tasks", fmt.Sprint(e.ID))
	check(os.MkdirAll(filepath.Join(root, "selected"), 0700))
	for k, v := range map[string]string{"selected/previous": previous, "selected/current": current, "selected/big.data": "preserve", "selected/.env": "private", "selected/hidden": "BGWKEYhidden", "selected/copy.txt": "withdrawn bytes", "selected/edited.txt": "different bytes", "irrelevant.py": "ignore", "result.md": "updated", "input.bin": "user"} {
		check(os.WriteFile(filepath.Join(root, k), []byte(v), 0600))
	}
	pin := dt.Pin{Scope: "exploration", Owner: e.ID, Path: "selected"}
	_, err = s.TransferPins(ctx, p, &pin, true)
	check(err)
	bad := pin
	bad.Owner += 100
	if _, err = s.TransferPins(ctx, p, &bad, true); err == nil {
		t.Fatal("foreign owner accepted")
	}
	a, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "result", Path: "result.md", Kind: ArtifactMaterial, Task: &e.ID}, []byte("original"))
	check(err)
	_, err = s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "excluded", Path: "hidden.bgwkey", Kind: ArtifactWallet}, []byte("BGWKEYhidden"))
	check(err)
	old, err := s.PublishDomainArtifact(ctx, p, DomainArtifact{Name: "old", Path: "old.txt", Kind: ArtifactMaterial, Task: &e.ID}, []byte("withdrawn bytes"))
	check(err)
	check(s.WithdrawDomainArtifact(ctx, p, old.ID))
	_, err = s.SaveChatAgent(ctx, p, ChatAgent{Key: "tester", Name: "Worker", Prompt: "test"}, true)
	check(err)
	c, err := s.CreateConversation(ctx, &p, "tester", "test", nil)
	check(err)
	check(s.AppendConvActivity(ctx, c.ID, &Activity{Kind: "user", Summary: "hello " + previous, Detail: "hello " + current}))
	check(s.AppendConvActivity(ctx, c.ID, &Activity{Kind: "tool_result", Detail: "sensitive output"}))
	g := s.ExplorationGraph(e.ID)
	goal, err := g.AddNode(ctx, "goal", map[string]any{"summary": "done"}, 0, "met", "user")
	check(err)
	fact, err := g.AddNode(ctx, "fact", map[string]any{"summary": "yes"}, 0, "confirmed", "worker")
	check(err)
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := s.pool.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO domain_profiles(project_id,goal) VALUES($1,'demo')", p)
	exec("INSERT INTO domain_references(project_id,exploration_id,artifact_id) VALUES($1,$2,$3)", p, e.ID, a.ID)
	if _, err = s.ExportDomain(ctx, p, vault, nil, dir, true, nil); !errors.Is(err, dt.ErrBusy) {
		t.Fatalf("active task accepted: %v", err)
	}
	exec("UPDATE explorations SET status='paused',dependencies=$2 WHERE id=$1", e.ID, transferJSON([]TaskDependency{{DependencyChoice: DependencyChoice{ArtifactID: a.ID}, Name: "result", Digest: a.Digest}}))
	exec("INSERT INTO exploration_deliveries(exploration_id,revision,goal_id,fact_id,name,digest,content) SELECT $1,1,$2,$3,'result.md',digest,content FROM domain_artifacts WHERE id=$4", e.ID, goal, fact, a.ID)
	exec("INSERT INTO task_activities(exploration_id,worker,kind,detail) VALUES($1,'human','attachments',$2)", e.ID, `[{"path":"input.bin"}]`)
	exec("INSERT INTO task_activities(exploration_id,worker,kind,detail) VALUES($1,'human','attachments',$2)", e.ID, transferJSON([]TaskFile{{ArtifactID: old.ID, Path: "selected/edited.txt"}}))
	exec("INSERT INTO exploration_edges(exploration_id,src_id,dst_id,rel) VALUES($1,$2,$3,'proves')", e.ID, fact, goal)
	exec("INSERT INTO task_constraints(exploration_id,mode,rule) VALUES($1,'deny','no writes')", e.ID)
	exec("INSERT INTO exploration_revisions(exploration_id,revision,goal,description,inputs,constraints) VALUES($1,1,'old','desc','{}','[]')", e.ID)
	exec("INSERT INTO workbench_triggers(project_id,root_id,kind,enabled,config) VALUES($1,$2,'continuous',true,$3)", p, e.ID, `{"kind":"continuous","turbo_mode":true}`)
	exec("INSERT INTO research_fires(project_id,trigger_id,plan_revision,config,event_key,state,reason,exploration_id,frozen_input) SELECT project_id,id,1,config,'demo','started','manual',root_id,$2 FROM workbench_triggers WHERE root_id=$1", e.ID, `{"turbo_mode":false,"restricted_writes":false,"event":"private-event-fixture"}`)
	exec("INSERT INTO knowledge_entities(project_id,kind,label,canonical) VALUES($1,'concept','demo','demo')", p)
	exec("INSERT INTO knowledge_versions(project_id,subject_id,predicate,category,body,evidence,source_task,source_node,artifact_id,state) SELECT $1,id,'has','fact','demo','yes',$2,$3,$4,'verified' FROM knowledge_entities WHERE project_id=$1", p, e.ID, fact, a.ID)
	key, err := age.GenerateX25519Identity()
	check(err)
	var packet bytes.Buffer
	check(dt.Write(ctx, &packet, key.Recipient(), func(w *dt.Writer) (*dt.Manifest, error) { return s.ExportDomain(ctx, p, vault, w, dir, true, nil) }))
	stage := t.TempDir()
	m, err := dt.Read(ctx, bytes.NewReader(packet.Bytes()), key, stage)
	check(err)
	if text := transferJSON(m); strings.Contains(text, previous) || strings.Contains(text, current) || strings.Contains(text, "private-event-fixture") {
		t.Fatal("credential in metadata")
	}
	if m.Warnings["unavailable_reference"] == 0 || len(m.Files) != 3 || len(m.Rows["domain_artifacts"]) != 1 || len(m.Rows["conversation_activities"]) != 1 {
		t.Fatalf("files=%v warnings=%v", m.Files, m.Warnings)
	}
	check(m.Stage(ctx, stage))
	newID, err := s.ImportDomain(ctx, m, "duplicate", stage, dir, true)
	check(err)
	if newID == p {
		t.Fatal("overwrote domain")
	}
	pins, err := s.TransferPins(ctx, newID, nil, false)
	check(err)
	if len(pins) != 1 || pins[0].Owner == e.ID {
		t.Fatal(pins)
	}
	target := pins[0].Owner
	imported, err := s.GetExploration(ctx, target)
	check(err)
	if imported.Status != "cancelled" || !imported.TurboMode || imported.RestrictedWrites || len(imported.Dependencies) != 1 || imported.Dependencies[0].ArtifactID == a.ID {
		t.Fatal(imported)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tasks", fmt.Sprint(target), "result.md"))
	check(err)
	if string(data) != "updated" {
		t.Fatal("edited copy lost")
	}
	var content []byte
	check(s.pool.QueryRowContext(ctx, "SELECT content FROM exploration_deliveries WHERE exploration_id=$1", target).Scan(&content))
	if string(content) != "original" {
		t.Fatal("snapshot lost")
	}
	var ok bool
	check(s.pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM knowledge_versions k JOIN domain_artifacts a ON a.id=k.artifact_id AND a.project_id=k.project_id JOIN exploration_nodes n ON n.id=k.source_node AND n.exploration_id=k.source_task WHERE k.project_id=$1 AND k.source_task=$2) AND NOT EXISTS (SELECT FROM workbench_triggers WHERE project_id=$1 AND enabled)`, newID, target).Scan(&ok))
	if !ok {
		t.Fatal("unmapped source or active trigger")
	}
	checkModes := func(store *AegissStore, project int64) {
		t.Helper()
		var valid bool
		check(store.pool.QueryRowContext(ctx, `
 SELECT (SELECT count(*)=3
        AND count(*) FILTER (WHERE description='domain notes' AND turbo_mode AND NOT restricted_writes)=1
        AND count(*) FILTER (WHERE description='standard' AND NOT turbo_mode AND NOT restricted_writes)=1
        AND count(*) FILTER (WHERE description='restricted' AND NOT turbo_mode AND restricted_writes)=1
        AND bool_and(status='cancelled') FROM explorations WHERE project_id=$1)
   AND EXISTS(SELECT FROM workbench_triggers WHERE project_id=$1 AND NOT enabled AND config->>'turbo_mode'='true')
   AND EXISTS(SELECT FROM research_fires WHERE project_id=$1 AND config->>'turbo_mode'='true'
              AND frozen_input='{"turbo_mode":false,"restricted_writes":false}'::jsonb)`, project).Scan(&valid))
		if !valid {
			t.Fatal("task modes, trigger settings or disabled execution changed")
		}
	}
	checkModes(s, newID)
	// A second instance starts with no domains and uses a different workspace layout.
	otherCtx, dsn, _ := newAegissTestDatabase(t)
	other, err := OpenAegiss(otherCtx, dsn)
	check(err)
	defer other.Close()
	otherStage, otherRoot := t.TempDir(), t.TempDir()
	copyManifest, err := dt.Read(otherCtx, bytes.NewReader(packet.Bytes()), key, otherStage)
	check(err)
	check(copyManifest.Stage(otherCtx, otherStage))
	copyID, err := other.ImportDomain(otherCtx, copyManifest, "standalone", otherStage, otherRoot, false)
	check(err)
	checkModes(other, copyID)
	copyPins, err := other.TransferPins(otherCtx, copyID, nil, false)
	check(err)
	if len(copyPins) != 1 {
		t.Fatal(copyPins)
	}
	copyData, err := os.ReadFile(filepath.Join(otherRoot, "explorations", fmt.Sprint(copyPins[0].Owner), "selected", "big.data"))
	check(err)
	if string(copyData) != "preserve" {
		t.Fatal("cross-instance copy lost")
	}
	m.Rows["exploration_edges"][0]["src_id"] = json.Number("999999")
	if _, err = s.ImportDomain(ctx, m, "invalid", stage, dir, true); err == nil {
		t.Fatal("accepted foreign id")
	}
	check(s.pool.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT FROM projects WHERE name='invalid')").Scan(&ok))
	if !ok {
		t.Fatal("partial domain")
	}
}
