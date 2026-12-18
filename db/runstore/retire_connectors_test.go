package runstore

import (
	"encoding/json"
	"testing"
)

func TestRetireConnectorsFrom61(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "Upgrade", "project")
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.SaveProjectTask(ctx, p.ID, 0, 0, json.RawMessage(`{"goal":"keep","steps":[{"key":"first","operation":"write_text","text":"hello","outputs":["result.txt"]}]}`), "task")
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateProjectRun(ctx, p.ID, task.ID, task.Revision, "run")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := s.ClaimRunPlanning(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.FinishRunPlanning(ctx, plan, plan.Definition.Steps, ""); err != nil {
		t.Fatal(err)
	}
	step, err := s.ClaimRunStep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err = pool.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version>=62;
 INSERT INTO runner_invites(project_id,label,token_hash,expires_at) SELECT id,'old','abc',now()+interval '1 day' FROM projects;
 INSERT INTO managed_runners(project_id,label,token_hash,hello) SELECT id,'old','abc','{}' FROM projects;
 INSERT INTO managed_operations(project_id,run_id,attempt_id,generation,operation,digest,operation_ref,request,state,lease_until,expires_at)
 SELECT project_id,run_id,id,generation,'op','digest','{}','pending','leased',now()+interval '1 hour',now()+interval '1 hour' FROM run_attempts;
 INSERT INTO device_operations(project_id,run_id,run_revision,binding,actor,owner,control,expected_revision,operation_key,status,expires_at)
 SELECT project_id,id,revision,'old','manual','abc','test',1,'k','executing',now()+interval '1 hour' FROM runs;`); err != nil {
		t.Fatal(err)
	}
	upgraded, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var ok bool
	err = pool.QueryRowContext(ctx, `SELECT (SELECT expires_at<=now() FROM runner_invites)
 AND (SELECT revoked_at IS NOT NULL FROM managed_runners)
 AND (SELECT state='expired' AND request IS NULL AND lease_until IS NULL FROM managed_operations WHERE attempt_id=$1)
 AND (SELECT status='unknown' FROM device_operations WHERE run_id=$2)
 AND EXISTS(SELECT FROM runs WHERE id=$2)`, step.ID, run.ID).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("incorrect retirement", err)
	}
}
