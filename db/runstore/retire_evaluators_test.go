package runstore

import (
	"errors"
	"testing"
)

func TestRetireEvaluatorsFrom62(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetInitialPassword(ctx, []byte("fixture")); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = pool.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version>=63;
 INSERT INTO projects(name) VALUES ('archive');
 INSERT INTO experiment_datasets(project_id,kind,digest,content) VALUES(1,'development','a','{}'),(1,'holdout','b','{}');
 INSERT INTO experiments(project_id,development_id,holdout_id,title,template,hypothesis,protocol,verifier) VALUES(1,1,2,'test','quant','test','{}','image');
 INSERT INTO experiment_baselines(project_id,experiment_id,revision,strategy) VALUES(1,1,1,'{}');
 INSERT INTO experiment_trials(project_id,experiment_id,baseline_revision,hypothesis,candidate,state,lease_until,verdict_digest) VALUES
 (1,1,1,'a','{}','queued',NULL,NULL),(1,1,1,'b','{}','evaluating',now(),NULL),(1,1,1,'c','{}','completed',NULL,'proof');
 INSERT INTO tasks(project_id) VALUES(1);
 INSERT INTO task_revisions(project_id,task_id,revision,definition) VALUES(1,1,1,'{}');
 INSERT INTO runs(project_id,task_id,task_revision,state) VALUES(1,1,1,'completed');
 INSERT INTO evolution_candidates(project_id,source_run,source_generation,source_state,source_evidence,kind,stable_key,definition,digest,state)
 VALUES(1,1,1,'completed','evidence','skill','csv','{}','a','proposed');
 INSERT INTO evolution_checks(project_id,candidate_id,based_on,verifier,lease_until) VALUES(1,1,1,'image',now()+interval '1 hour');
 INSERT INTO evolution_bindings(project_id,stable_key,kind,local_candidate,workflow) VALUES(1,'csv','skill',1,'{}');
 INSERT INTO tasks(project_id) VALUES(1);
 INSERT INTO task_revisions(project_id,task_id,revision,definition) VALUES(1,2,1,'{"app_target":{}}');
 INSERT INTO runs(project_id,task_id,task_revision,state) VALUES(1,2,1,'queued'),(1,1,1,'queued');
 INSERT INTO git_workspaces(project_id,base_revision) VALUES(1,repeat('a',40)),(1,repeat('b',40));
 INSERT INTO tasks(project_id) VALUES (1);
 INSERT INTO task_revisions(project_id,task_id,revision,definition) VALUES(1,3,1,'{}');
 INSERT INTO runs(project_id,task_id,task_revision,state) VALUES(1,3,1,'queued');
 INSERT INTO memories(project_id,stable_key,revision) VALUES (1,'legacy',2);
 INSERT INTO memory_versions(project_id,memory_id,revision,title,body,classification,conditions,source,source_digest)
 SELECT 1,1,v,'title','body','fact','','owner','sample' FROM generate_series(1,2) AS v;
 INSERT INTO memory_contexts VALUES (1,2,1);
 INSERT INTO memory_uses VALUES (1,2,1,1,1,1);
 INSERT INTO evolution_task_bindings VALUES (1,3,1,1);
 INSERT INTO evolution_binding_runs VALUES (1,4,1,1);
 INSERT INTO objectives(project_id,task_id,task_revision,name,kind,event_kind,event_source)
 VALUES (1,1,1,'local','event','file','snapshot-local-file:foo'),(1,1,1,'external','event','webhook','foo'),
 (1,2,1,'app','event','webhook','bar'),(1,3,1,'evolution','event','webhook','baz');
 INSERT INTO project_entities(project_id,kind,source_key) VALUES (1,'app_assessment','app');
 INSERT INTO project_entity_versions(project_id,entity_id,version_key,evidence) VALUES(1,1,'v1','{}');
 INSERT INTO app_changes(project_id,assessment_id,workspace_id,selection_sha256,selection,verifier,state)
 VALUES (1,1,1,'digest','{}','image','verifying'),(1,1,2,'digest','{}','image','accepted');
 INSERT INTO git_direct_writes(project_id,workspace_id,token,path,base_mode,base_content,candidate_mode,candidate_content,state)
 VALUES(1,1,'key','a.txt','','','100644','test','dispatched');
 INSERT INTO source_changes(project_id,workspace_id,base_revision,verifier,hypothesis,rollback,patch,patch_digest,state)
 VALUES(1,1,repeat('a',40),'image','test','reset','patch',encode(sha256('patch'::bytea),'hex'),'approved'),
 (1,2,repeat('b',40),'image','test','reset','patch',encode(sha256('patch'::bytea),'hex'),'checking');`)
	if err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	trials, err := s.ListExperimentTrials(ctx, 1, 1, 0, 10)
	if err != nil || len(trials) != 3 || trials[0].State != "stopped" || trials[1].Reason != "verifier_retired" || trials[2].State != "completed" || trials[2].Digest != "proof" {
		t.Fatalf("trials: %+v %v", trials, err)
	}
	checks, err := s.EvolutionChecks(ctx, 1, 1, 0, 10)
	if err != nil || len(checks) != 1 || checks[0].State != "unavailable" {
		t.Fatalf("checks: %+v %v", checks, err)
	}
	bindings, err := s.EvolutionBindings(ctx, 1, 0, 10)
	if err != nil || len(bindings) != 1 || !bindings[0].Revoked {
		t.Fatalf("bindings: %+v %v", bindings, err)
	}

	var ok bool
	err = pool.QueryRowContext(ctx, `SELECT (SELECT state='cancelled' FROM runs WHERE id=2)
 AND (SELECT state='queued' FROM runs WHERE id=3)
 AND (SELECT state='cancelled' FROM runs WHERE id=4)
 AND (SELECT state='active' FROM objectives WHERE id=2)
 AND (SELECT count(*)=3 FROM objectives WHERE state='blocked' AND reason='evaluator_retired')
 AND (SELECT state='blocked' FROM app_changes WHERE id=1)
 AND (SELECT state='accepted' FROM app_changes WHERE id=2)
 AND EXISTS(SELECT FROM run_events WHERE run_id=2 AND kind='run.cancelled')
 AND (SELECT state='unknown' FROM git_direct_writes WHERE id=1)
 AND (SELECT state='blocked' FROM source_changes WHERE id=2)`).Scan(&ok)
	if err != nil || !ok {
		t.Fatalf("legacy recovery: %v %v", ok, err)
	}
	if _, err := s.RecheckMemoryRun(ctx, 1, 1, 2, 2, "recheck"); !errors.Is(err, ErrAegissConflict) {
		t.Fatal("memory recheck scheduled retired App work", err)
	}
	for _, task := range []int64{2, 3} {
		obj := Objective{Task: task, TaskRevision: 1, Kind: "event", EventKind: "webhook", EventSource: "hook"}
		if _, err := s.CreateObjective(ctx, 1, obj, "objective"); !errors.Is(err, ErrAegissConflict) {
			t.Fatal("created objective for retired task", task, err)
		}
		if _, err := s.CreateProjectRun(ctx, 1, task, 1, "retired"); !errors.Is(err, ErrAegissConflict) {
			t.Fatal("restart", task, err)
		}
	}
	if _, err := s.ControlObjective(ctx, 1, 1, 2, "active"); !errors.Is(err, ErrAegissConflict) {
		t.Fatal("reactivated retired objective", err)
	}
	if _, err := s.ControlObjective(ctx, 1, 1, 2, "closed"); err != nil {
		t.Fatal("archive retired objective", err)
	}
	patch, _, err := s.SourcePatch(ctx, 1, 1, true)
	if err != nil || string(patch) != "patch" {
		t.Fatalf("approved patch: %s %v", patch, err)
	}
	if _, _, err = s.SourcePatch(ctx, 1, 2, true); err == nil {
		t.Fatal("released unapproved patch")
	}
	if _, _, err = s.SourcePatch(ctx, 2, 1, false); err == nil {
		t.Fatal("cross-domain patch")
	}
}
