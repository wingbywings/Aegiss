package runstore

import "testing"

// Earlier upgrade fixtures rewind the migration ledger and schema together.
const approvalSchema59 = `
 ALTER TABLE public.mcp_servers DROP COLUMN bearer_id, DROP COLUMN bearer_version, DROP COLUMN save_snapshots, DROP COLUMN project_ids;
 DROP INDEX public.idx_approval_rules_priority;
 ALTER TABLE public.approval_rules ADD COLUMN project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE;
 CREATE INDEX idx_approval_rules_proj ON public.approval_rules(project_id,priority DESC,id);
`
const approvalSchema53 = mcpSchema57 + `
 DROP TABLE public.approval_judge_attempts;
 DROP INDEX public.idx_approval_req_scope,public.idx_approval_req_task,public.idx_approval_rules_proj;
 ALTER TABLE public.approval_requests DROP COLUMN decision_source,DROP COLUMN audit;
 ALTER TABLE public.approval_rules DROP COLUMN tool_match,DROP COLUMN match_type,DROP COLUMN message,
 DROP COLUMN timeout_enabled,DROP COLUMN timeout_seconds,DROP COLUMN timeout_action,
 ALTER COLUMN priority TYPE integer USING (100-priority)::integer,ALTER COLUMN priority SET DEFAULT 100;
 CREATE INDEX idx_approval_rules_proj ON public.approval_rules(project_id, priority ASC, id ASC);
`

func TestApprovalUpgradeFrom53(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err = pool.ExecContext(ctx, approvalSchema53+`
 DELETE FROM public.schema_migrations WHERE version>=54;
 INSERT INTO public.approval_rules(name,priority,action,enabled) VALUES ('first',2,'deny',true),('last',99,'ask',false);
 INSERT INTO public.approval_rules(name,priority,action,tool_pattern) VALUES
 ('[内置] Git 强制推送需人工审批',15,'ask','Bash,shell_open,shell_send'),('old web rule',10,'allow','Bash');
 INSERT INTO public.approval_requests(tool,status,decision_note) VALUES ('Read','denied','auto-denied by rule');
 `); err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rules, err := s.ListApprovalRules(ctx)
	if err != nil || len(rules) != 4 || rules[0].Name != "first" || rules[0].Priority != 98 || rules[1].Priority != 94 || rules[2].Priority != 90 || rules[3].Enabled || !rules[3].TimeoutEnabled || rules[3].TimeoutSeconds != 600 {
		t.Fatal(rules, err)
	}
	row, err := s.GetApprovalRequest(ctx, 1)
	if err != nil || row.DecisionSource != "rule" || row.Audit != nil {
		t.Fatal(row, err)
	}
}

func TestApprovalAttemptUpgrade(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = pool.ExecContext(ctx, mcpSchema57+`DROP TABLE public.approval_judge_attempts;
 DELETE FROM public.schema_migrations WHERE version>=55;
 INSERT INTO public.approval_requests(tool,status,audit)
 VALUES('Read','approved','{"model_fallback":true,"jev_id":"fixture","attempts":3,"input_tokens":42,"output_tokens":5}');`)
	if err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.JudgeUsageStats(ctx, 7, "jev:fixture")
	if err != nil || u.Calls != 1 || u.Attempts != 3 || u.Measured != 0 || u.InputTokens != 42 || len(u.Daily) != 1 {
		t.Fatalf("%+v %v", u, err)
	}
}

func TestApprovalAttemptPhaseUpgradeFrom55(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := pool.ExecContext(ctx, mcpSchema57+`
 ALTER TABLE public.approval_judge_attempts DROP COLUMN phase;
 DELETE FROM public.schema_migrations WHERE version>=56;
 INSERT INTO public.approval_judge_attempts(review_id,attempt,reviewer,model,status,failure,latency_ms,input_tokens,output_tokens) VALUES
 ('local',1,'jev:fixture','','error','instance_unavailable',1,0,0),
 ('old',1,'jev:fixture','old','ok','',500,12,3);`); err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.JudgeUsageStats(ctx, 7, "jev:fixture")
	if err != nil || u.LocalFailures != 1 || u.Measured != 1 || u.Latency != 500 || u.Calls != 2 || u.Attempts != 2 || u.Started != 0 || u.Failures != 0 || u.InputTokens != 12 {
		t.Fatalf("usage: %+v %v", u, err)
	}
}

func TestGlobalApprovalRulesUpgradeFrom59(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err = pool.ExecContext(ctx, approvalSchema59+`
 DELETE FROM public.schema_migrations WHERE version>=60;
 INSERT INTO public.projects(name) VALUES ('A');
 INSERT INTO public.approval_rules(project_id,name,action,enabled,timeout_action,priority) VALUES
 (NULL,'global','allow',true,'allow',0),
 (1,'grant','allow',true,'deny',5),
 (1,'manual','ask',true,'allow',6),
 (1,'block','deny',true,'deny',6),
 (1,'inactive','ask',false,'deny',1);
 INSERT INTO public.approval_requests(project_id,rule_id,tool,status) VALUES (1,3,'Read','pending');`); err != nil {
		t.Fatal(err)
	}
	s, err = OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	rules, err := s.ListApprovalRules(ctx)
	if err != nil || len(rules) != 5 {
		t.Fatal(rules, err)
	}
	for i, want := range []struct {
		name, action, timeout string
		enabled               bool
	}{
		{"manual", "ask", "deny", true},
		{"block", "deny", "deny", true},
		{"grant", "allow", "deny", false},
		{"inactive", "ask", "deny", false},
		{"global", "allow", "allow", true},
	} {
		r := rules[i]
		if r.Name != want.name || r.Action != want.action || r.TimeoutAction != want.timeout || r.Enabled != want.enabled {
			t.Fatalf("rule %d: %+v, want %+v", i, r, want)
		}
	}
	req, err := s.GetApprovalRequest(ctx, 1)
	if err != nil || req.RuleID == nil || *req.RuleID != rules[0].ID || req.ProjectID == nil || *req.ProjectID != 1 || req.Status != "pending" {
		t.Fatal(req, err)
	}
}
