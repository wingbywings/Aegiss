package runstore

import (
	"errors"
	"slices"
	"testing"
)

func TestGlobalMCPBindingLifecycle(t *testing.T) {
	ctx, dsn, _ := newAegissTestDatabase(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := OpenAegiss(ctx, dsn)
	must(err)
	defer s.Close()
	must(s.SetInitialPassword(ctx, []byte("test-hash")))
	a, err := s.CreateProject(ctx, "A", fmtUniqueKey("a"))
	must(err)
	b, err := s.CreateProject(ctx, "B", fmtUniqueKey("b"))
	must(err)
	conv, err := s.CreateConversation(ctx, &a.ID, "assistant", "check", nil)
	must(err)
	m := &MCPServer{Name: "shared", Enabled: true, Transport: "http", URL: "https://example.invalid/mcp"}
	id, err := s.SaveMCPServer(ctx, m)
	must(err)
	m, err = s.GetMCPServer(ctx, id)
	must(err)
	const tool = "mcp__shared__ping"
	must(s.CacheMCPTools(ctx, m, []MCPToolCache{{Name: tool}}))
	if err := s.CacheDiscoveredMCPTools(ctx, m, nil); err == nil {
		t.Fatal("background discovery replaced a manual refresh")
	}
	list := func(p int64, role string, n int) []*MCPServer {
		t.Helper()
		items, err := s.AgentMCPServers(ctx, p, role, 0)
		must(err)
		if len(items) != n {
			t.Fatalf("%s got %d, want %d", role, len(items), n)
		}
		return items
	}
	list(a.ID, "assistant", 0)
	panel, err := s.MCPSelection(ctx, 0, "assistant")
	must(err)
	if panel.Revision != 1 || len(panel.Items) != 1 || panel.Items[0].Bound || len(panel.Items[0].Tools) != 1 {
		t.Fatal(panel)
	}
	grants := []MCPGrant{{ID: id, Tools: []string{tool}}}
	for _, bad := range [][]MCPGrant{nil, {{ID: id, Tools: []string{}}}, {{ID: id}, {ID: id}}, {{ID: id, Tools: []string{"missing"}}}, {{ID: id + 99}}} {
		if err = s.SaveMCPSelection(ctx, 0, "assistant", 1, bad); !errors.Is(err, ErrInvalidMCPGrant) {
			t.Fatal(bad, err)
		}
	}
	must(s.SaveMCPSelection(ctx, 0, "assistant", 1, grants))
	if err = s.SaveMCPSelection(ctx, 0, "assistant", 1, []MCPGrant{}); !errors.Is(err, ErrAegissStale) {
		t.Fatal(err)
	}
	current := list(a.ID, "assistant", 1)[0]
	if !slices.Equal(current.AllowedTools, grants[0].Tools) {
		t.Fatal(current)
	}
	list(b.ID, "assistant", 1)
	list(0, "assistant", 1)
	list(a.ID, "worker", 0)
	call := func(stamp, name string, want bool) {
		t.Helper()
		_, ok, err := s.BeginMCPCall(ctx, a.ID, 0, conv.ID, id, stamp, "assistant", name)
		must(err)
		if ok != want {
			t.Fatalf("%s allowed=%t", name, ok)
		}
	}
	call(current.Stamp, tool, true)
	call(current.Stamp, "other", false)
	must(s.SaveMCPSelection(ctx, 0, "assistant", 2, []MCPGrant{}))
	must(s.SaveMCPSelection(ctx, 0, "assistant", 3, grants))
	call(current.Stamp, tool, false)
	custom := ChatAgent{Key: "research", Name: "Research", Prompt: "Review"}
	for _, p := range []int64{a.ID, b.ID} {
		_, err = s.SaveChatAgent(ctx, p, custom, true)
		must(err)
	}
	must(s.SaveMCPSelection(ctx, a.ID, custom.Key, 1, grants))
	list(a.ID, custom.Key, 1)
	list(b.ID, custom.Key, 0)
	previous, err := s.CreateConversation(ctx, &a.ID, custom.Key, "old", nil)
	must(err)
	oldAccess := func(want int) {
		t.Helper()
		got, err := s.AgentMCPServers(ctx, a.ID, custom.Key, previous.ID)
		must(err)
		if len(got) != want {
			t.Fatal("unexpected template access", len(got))
		}
	}
	oldAccess(1)
	must(s.DeleteChatAgent(ctx, a.ID, custom.Key))
	_, err = s.SaveChatAgent(ctx, a.ID, custom, true)
	must(err)
	list(a.ID, custom.Key, 0)
	must(s.SaveMCPSelection(ctx, a.ID, custom.Key, 1, grants))
	oldAccess(0)
	must(s.SetMCPEnabled(ctx, id, false))
	if err := s.CacheDiscoveredMCPTools(ctx, m, nil); err == nil {
		t.Fatal("background discovery updated a disabled connection")
	}
	list(b.ID, "assistant", 0)
	if err = s.SaveMCPSelection(ctx, 0, "worker", 1, grants); !errors.Is(err, ErrInvalidMCPGrant) {
		t.Fatal(err)
	}
	must(s.SetMCPEnabled(ctx, id, true))
	if err = s.CacheMCPTools(ctx, m, nil); err == nil {
		t.Fatal("cached with stale stamp")
	}
	list(a.ID, "assistant", 1)
	must(s.DeleteMCPServer(ctx, id))
	list(a.ID, "assistant", 0)
}

const skillSchema58 = approvalSchema59 + `
 DROP TABLE public.skill_agent_bindings;
 ALTER TABLE IF EXISTS public.chat_agents DROP COLUMN skill_revision;
 ALTER TABLE IF EXISTS public.global_role_models DROP COLUMN skill_revision;
 DROP INDEX public.global_skill_archive,public.one_enabled_skill_name,public.one_builtin_skill_name;
 ALTER TABLE public.skill_candidates DROP COLUMN archive,DROP COLUMN merged_into,DROP CONSTRAINT skill_candidates_upload_id_fkey,
 ADD COLUMN project_id bigint,ADD COLUMN visible_agents jsonb,ADD COLUMN visibility_revision bigint DEFAULT 1;
 ALTER TABLE public.skill_reviews DROP CONSTRAINT skill_reviews_pkey,DROP CONSTRAINT skill_reviews_skill_id_fkey,ADD COLUMN project_id bigint;
`
const mcpSchema57 = skillSchema58 + `
 DROP TABLE public.mcp_agent_bindings;
 ALTER TABLE IF EXISTS public.chat_agents DROP COLUMN mcp_revision,DROP COLUMN instance_id;
 ALTER TABLE public.conversations DROP COLUMN agent_instance_id;
 ALTER TABLE IF EXISTS public.global_role_models DROP COLUMN mcp_revision;
 ALTER TABLE public.mcp_servers DROP COLUMN stamp,DROP CONSTRAINT mcp_servers_name_key,ADD COLUMN project_id bigint REFERENCES public.projects(id) ON DELETE CASCADE, ADD COLUMN visible_agents jsonb DEFAULT '[]';
 CREATE TABLE public.domain_mcp_bindings(project_id bigint,server_id bigint,visible_agents jsonb);
`

func TestRetireMCPCatalogsFrom56(t *testing.T) {
	ctx, dsn, pool := newAegissTestDatabase(t)
	s, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.SetInitialPassword(ctx, []byte("test-hash")); err != nil {
		t.Fatal(err)
	}
	p, err := s.CreateProject(ctx, "domain", fmtUniqueKey("mcp"))
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = pool.ExecContext(ctx, mcpSchema57+`
 DELETE FROM public.schema_migrations WHERE version>=57;
 INSERT INTO public.mcp_servers(name,transport,url) VALUES ('shared','http','https://example.org/mcp');
 INSERT INTO public.mcp_servers(project_id,name,transport,env) SELECT id,'shared','stdio','{"TOKEN":"keep"}' FROM public.projects;
 INSERT INTO public.domain_mcp_bindings SELECT project_id,id,'["worker"]' FROM public.mcp_servers WHERE project_id IS NOT NULL;
 ALTER TABLE public.domain_profiles ADD COLUMN catalog_http boolean DEFAULT true, ADD COLUMN catalog_stdio boolean DEFAULT true;
 UPDATE public.mcp_servers SET visible_agents='["planner"]';
 INSERT INTO public.mcp_document_approvals(project_id,provider,binding,catalog_sha256,document_id,state)
 SELECT id,'http',repeat('1',64),repeat('2',64),'doc',st FROM public.projects CROSS JOIN (VALUES ('prepared'),('dispatched'),('succeeded')) states(st);`)
	if err != nil {
		t.Fatal(err)
	}
	upgraded, err := OpenAegiss(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	var ok bool
	err = pool.QueryRowContext(ctx, `SELECT NOT EXISTS(
 SELECT 1 FROM information_schema.columns WHERE table_schema='public' AND table_name='domain_profiles' AND column_name IN ('catalog_http','catalog_stdio'))
 AND (SELECT count(*) FROM public.mcp_document_approvals WHERE state='revoked')=2
 AND (SELECT count(*) FROM public.mcp_document_approvals WHERE state='succeeded')=1`).Scan(&ok)
	if err != nil || !ok {
		t.Fatal("catalog retirement failed", err)
	}
	defs, err := upgraded.ListMCPServers(ctx)
	if err != nil || len(defs) != 2 || defs[0].Name != "shared" || defs[1].Name == "shared" || defs[1].Env["TOKEN"] != "keep" {
		t.Fatal("lost connection", err)
	}
	bound, err := upgraded.AgentMCPServers(ctx, p.ID, "worker", 0)
	if err != nil || len(bound) != 0 {
		t.Fatal("expanded previous access", err)
	}
}
