"""D07: v38 upgrade, live ReAct scope, review, invalidation and recovery."""
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import urllib.parse

base = runpy.run_path(str(Path(__file__).with_name("smoke-domains.py")))
test_db, serve, sql, call, until = [base[k] for k in ("test_db", "serve", "sql", "call", "until")]
seen = {}
agent_tools = {}
api = "/api/v1/"
projects = api + "projects"
tasks = api + "explorations"
library = projects + "/1/knowledge"
other = projects + "/2/knowledge"


def respond(self, payload):
    msgs = payload.get("messages", [])
    context = json.dumps(msgs, ensure_ascii=False)
    names = {t["function"]["name"] for t in payload.get("tools", [])}
    if "semantic memory audit" in context:
        assert not names and "Private original" not in context and "DOMAIN-B-ONLY" not in context
        assert all(label not in context for label in ("candidate-only", "EXPIRED", "ONE-OFF", "reviewed source"))
        seen["audit-model"] = payload["model"]
        pairs = json.loads(msgs[-1]["content"])
        if any(x.get("structured_conflict") for x in pairs):
            assert len(pairs) == 1 and pairs[0]["hi"]["body"] == "rephrased"
            return self._text(json.dumps([dict(hi=pairs[0]["hi"]["id"], lo=pairs[0]["lo"]["id"],
                kind="duplicate", reason="Equivalent meaning", suggestion="Check sources", confidence=88)]))
        return self._text(json.dumps([dict(hi=x["hi"]["id"], lo=x["lo"]["id"], kind="conflict",
            reason="Review incompatible claims", suggestion="Clarify conditions", confidence=91) for x in pairs]))
    if "Aegiss memory agent" in context:
        assert not names and "Private original" not in context and "DOMAIN-B-ONLY" not in context
        data = json.loads(msgs[-1]["content"])
        if "Prefill one review form" in context:
            assert data == dict(category="warning", body="candidate-only", evidence="cli check")
            seen["prefill-model"] = payload["model"]
            draft = dict(subject="Atlas", kind="service", aliases=["地图集","Atlas Suite"], predicate="依赖",
                         object="Ledger", object_kind="system", object_aliases=["账本"], category="fact",
                         body="Draft relation", evidence="invented", applies="report", scope={"task_types":["data_analysis"],"exclude":["sandbox"]}, expires_at="2099-05-03T08:00:00Z",
                         source_task=12345, artifact_id=67890)
            return self._text(json.dumps({"reply":"请核对草稿","draft":draft}))
        message = data["message"]
        seen["draft-model"] = payload["model"]
        if message == "报表系统 report":
            ref, = data["references"]
            assert ref["subject"] == "Atlas" and ref["alias"] == "报表系统" and ref["body"] == "ATLAS-VERIFIED"
            assert "reviewed source" not in context and set(ref) <= {"subject","kind","predicate","object","object_kind","alias","body"}
        if message == "invalid-output":
            return self._text("invalid")
        if message == "Delivery":
            return self._text(json.dumps({"reply": "使用哪个区域？", "draft": None}))
        if message == "Europe":
            assert data["history"] == [{"user": "Delivery", "reply": "使用哪个区域？"}]
        if message == "West":
            assert data["previous"]["body"] == "Europe" and len(data["history"]) == 2
            message = "EU west"
        draft = dict(subject="Delivery", aliases=["配送"], predicate="Region", body=message, category="convention",
                     source_task=12345, artifact_id=67890)
        return self._text(json.dumps({"reply": "请核对草稿", "draft": draft}))
    if "domain_library" in names:
        for label in ("check-live", "check-new", "check-B", "check-off", "check-resumed-off", "check-again", "check-task-off"):
            if label in context and label not in seen:
                agent_tools[label] = names
                seen[label] = context
    if "set_goals" in names:
        if msgs[-1]["role"] == "tool":
            return self._text("ready")
        return self._tool("goals", "set_goals", {"goals": [{"summary": "verify"}]})
    if "domain_knowledge" in names and "check-live" in str(msgs[-1]) and msgs[-1]["role"] == "user":
        return self._tool("read1", "domain_knowledge", {"query": "Atlas"})
    return self._text("completed")


def configure_model(c, llm):
    m = c.post(api+"llm/profiles", {"name":"stub","format":"openai","model":"test-memory",
        "base_url":f"http://127.0.0.1:{llm.server_port}/v1","api_key":"stub","is_default":True,"context_window_k":64})
    c.post(api+f"llm/profiles/{m['id']}/activate",{},200)
    return m


def enable_new_domain(c, path):
    assert c.request(path+"/recall") == {"mode":"basic", "enabled":False}
    cfg = c.request(path+"/settings")
    assert not cfg["recall"] and not cfg["extract"]
    c.request(path+"/settings", 200, "PUT", dict(cfg, recall=True))


def check(c, dsn, llm, legacy):
    assert sql(dsn, "SELECT max(version) FROM schema_migrations") == "66"
    assert c.request(tasks+"/1")["goal"] == "Private original"
    assert c.request(library+"/recall") == {"mode":"basic", "enabled":legacy}
    assert c.request(library) == []
    c.post(library+"/draft", {"locale":"zh","message":"Delivery"}, 503)
    cfg = c.request(library+"/settings")
    assert cfg["recall"] == legacy and not cfg["extract"]
    deps = library+"/dependencies"
    assert c.request(deps) == {"ready":False, "code":"no_llm_configured"}
    assert c.request(library+"/settings", 503, "PUT", dict(cfg, recall=True, extract=True))["code"] == "no_llm_configured"
    assert c.request(library+"/settings") == cfg
    off = c.request(library+"/settings", 200, "PUT", dict(cfg, recall=False))
    c.request(library+"/settings", 409, "PUT", cfg)
    assert c.request(library+"/settings", 503, "PUT", dict(off, recall=True))["code"] == "no_llm_configured"
    assert c.request(library+"/settings") == off
    assert c.request(library+"/settings", 403, "PUT", dict(off, extract=True))["code"] == "memory_disabled"
    assert c.post(library+"/audit", {}, 403)["code"] == "memory_disabled"
    audit_path = library+"/audit-settings"
    initial = c.request(audit_path)
    for key in ("daily", "weekly", "manual", "on_change"):
        assert c.request(audit_path, 403, "PUT", dict(initial, **{key: True}))["code"] == "memory_disabled"
    assert c.request(audit_path) == initial
    m = configure_model(c, llm)
    sql(dsn, "DELETE FROM global_role_models WHERE role_key='memory'")
    assert c.request(deps) == {"ready":False, "code":"memory_role_missing"}
    assert c.request(library+"/settings", 503, "PUT", dict(off, recall=True))["code"] == "memory_role_missing"
    sql(dsn, "INSERT INTO global_role_models(role_key) VALUES('memory')")
    assert c.request(deps) == {"ready":True, "model":"stub"}
    c.request(library+"/settings", 200, "PUT", dict(off, recall=True, extract=True))
    if not legacy:
        enable_new_domain(c, other)
    print("Memory dependencies, missing role, rejected enables and revision checks passed", flush=True)
    c.post(library+"/extract", {"task": 1}, 422)
    sql(dsn, """INSERT INTO exploration_nodes(exploration_id,kind,state,payload) VALUES
        (1,'fact','confirmed','{"summary":"candidate-only","evidence":"cli check","confidence":"observed"}'),
        (1,'fact','confirmed','{"summary":"inferred-only","evidence":"guess","confidence":"inferred"}'),
        (1,'hint','active','{"summary":"private-hint"}')""")
    c.post(tasks+"/1/cancel", {}, 200)
    candidates = c.request(library+"?status=pending")
    assert len(candidates)==1 and candidates[0]["body"]=="candidate-only"
    assert c.post(library+"/extract", {"task":1}, 200)["added"] == 0
    c.post(other+"/extract", {"task":1}, 404)
    assert c.request(library) == []
    print("D07 restart, task terminal hook, source filter and extraction replay passed", flush=True)
    item = dict(kind="service",subject="Atlas",aliases=["报表系统"],predicate="format",object="CSV",category="convention",
                applies="report",body="ATLAS-VERIFIED", evidence="reviewed source",source_task=1)
    c.post(other, item, 422)
    c.post(other, dict(item,source_task=0,body="DOMAIN-B-ONLY"), 200)
    version = c.post(library,item,200)["id"]
    c.post(library,dict(item,category="exception",body="ONE-OFF"),200)
    c.post(library,dict(item,expires_at="2020-01-01T00:00:00Z",body="EXPIRED"),200)
    c.post(other+f"/{version}/withdraw",{},409)
    assert len(c.request(library))==1
    def search(mode):
        return c.request(library+"?mode="+mode+"&q="+urllib.parse.quote("ATLAS-VERIFIED"))
    for mode in ("text","vector","graph","summary"):
        result = search(mode)
        assert len(result)==1 and result[0]["id"]==version, (mode,result)
    competing = c.post(library,dict(item,body="different claim"),200)["id"]
    assert len(c.request(library+"?status=conflict"))==2 and not c.request(library)
    c.post(library+f"/{competing}/withdraw",{},200)
    print("D07 conflict, relevance, expiry, exception and search passed", flush=True)
    draft_url = library + "/draft"
    c.post(draft_url, {"locale":"zh","message":"   "}, 422)
    c.post(draft_url, {"locale":"zh","message":"invalid-output"}, 502)
    c.post(projects+"/9999/knowledge/draft", {"locale":"zh","message":"Delivery"}, 404)
    before = c.request(library+"?status=all")
    c.post(draft_url, {"locale":"zh","message":"报表系统 report"}, 200)
    preview = c.post(library+"/align",dict(item,subject="报表系统",kind="服务"),200)
    assert preview["form"]["subject"]=="Atlas" and preview["matches"][0]["result"]=="duplicate"
    assert not c.request(library+"/alignment-check")
    assert not c.request(library+f"/{version}/uses")
    out = c.post(draft_url, {"locale":"en","message":"EU north"}, 200)["draft"]
    assert out["aliases"] == ["配送"]
    assert out["body"] == "EU north" and out["evidence"] == "User confirmation"
    assert out["source_task"] == 0 and out["artifact_id"] == 0
    assert c.request(library+"?status=all") == before
    assert seen["draft-model"] == "test-memory"
    prefill = f"/{candidates[0]['id']}/draft"
    opts = {"locale":"zh", "offset_minutes":480}
    c.post(other+prefill, opts, 409)
    c.post(library+f"/{version}/draft", opts, 409)
    c.post(library+prefill, dict(opts, body="override"), 400)
    draft = c.post(library+prefill, opts, 200)["draft"]
    assert draft["evidence"] == "cli check" and draft["category"] == "warning"
    assert not draft["source_task"] and not draft["artifact_id"] and draft["subject"] == "Atlas"
    assert seen["prefill-model"] == "test-memory" and c.request(library+"?status=all") == before
    print("Memory agent draft validation, source isolation and no implicit saves passed", flush=True)

    c.post(api+"llm/profiles", {"name":"draft-stub", "format":"openai", "model":"draft-only",
        "base_url":f"http://127.0.0.1:{llm.server_port}/v1", "api_key":"stub", "context_window_k":64})
    roles = api+"role-models"
    def bind_memory(model, locked):
        row = next(r for r in c.request(roles)["items"] if r["key"] == "memory")
        change = dict(row, model=model, model_locked=locked)
        saved = c.request(roles, 200, "PATCH", {"items":[change]})
        assert saved["items"] == [dict(change, version=row["version"]+1)]

    request = {"locale":"zh", "message":"Delivery"}
    bind_memory("draft-stub", False)
    c.post(draft_url, request, 200)
    assert seen["draft-model"] == "draft-only"
    bind_memory("missing", False)
    assert c.request(deps) == {"ready":True, "model":"stub"}
    enabled = c.request(audit_path, 200, "PUT", dict(initial, ai_enabled=True, daily=True, weekly=True))
    c.post(draft_url, request, 200)
    assert seen["draft-model"] == "test-memory"
    bind_memory("missing", True)
    assert c.request(deps) == {"ready":False, "code":"memory_locked_model_unavailable"}
    other_cfg = c.request(other+"/settings")
    assert c.request(other+"/settings", 503, "PUT", dict(other_cfg, extract=True))["code"] == "memory_locked_model_unavailable"
    for key in ("daily", "weekly", "manual", "on_change"):
        assert c.request(other+"/audit-settings", 503, "PUT", dict(initial, ai_enabled=True, **{key: True}))["code"] == "memory_locked_model_unavailable"
    # A missing locked model must not block local-only checks.
    local = c.request(other+"/audit-settings", 200, "PUT", dict(initial, manual=True, ai_enabled=False))
    c.request(other+"/audit-settings", 200, "PUT", dict(local, manual=False))
    partial = c.request(audit_path, 200, "PUT", dict(enabled, daily=False))
    blocked = c.request(audit_path, 503, "PUT", dict(partial, weekly=False, manual=True))
    assert blocked["code"] == "memory_locked_model_unavailable" and c.request(audit_path) == partial
    c.request(audit_path, 200, "PUT", dict(partial, weekly=False))
    off = c.request(library+"/settings", 200, "PUT", dict(c.request(library+"/settings"), recall=False))
    assert c.request(library+"/settings", 503, "PUT", dict(off, recall=True))["code"] == blocked["code"]
    c.post(draft_url, request, 503)
    c.post(library+prefill, opts, 503)
    bind_memory("draft-stub", True)
    assert c.request(deps) == {"ready":True, "model":"draft-stub"}
    c.request(library+"/settings", 200, "PUT", dict(off, recall=True))
    c.post(other+"/draft", request, 200)
    assert seen["draft-model"] == "draft-only"
    assert c.request(api+"models")["model"] == "stub"
    print("Memory model preference, fallback, lock and cross-domain selection passed", flush=True)

    audit = library + "/audit"
    settings = audit + "-settings"
    cfg = c.request(settings)
    assert not any(cfg[k] for k in ("daily","weekly","manual","on_change"))
    c.post(audit, {}, 403)
    cfg = c.request(settings, 200, "PUT", dict(cfg, on_change=True))
    alias = c.post(library, dict(item, subject="Reporting", predicate="export", body="No CSV"), 200)["id"]
    until(lambda: c.request(audit)["findings"], lambda: c.request(audit))
    finding, = c.request(audit)["findings"]
    assert seen["audit-model"] == "draft-only" and finding["confidence"] == 91
    assert len(c.request(library)) == 2 and not c.request(other+"/audit")["findings"]
    pair = dict(hi=alias,lo=version)
    c.post(other+"/audit/dismiss",pair,409)
    c.post(audit+"/dismiss",pair,200)
    assert not c.request(audit)["findings"]
    c.post(library+f"/{alias}/withdraw",{},200)
    revised = c.post(library, dict(item, body="rephrased"), 200)["id"]
    until(lambda: any(x["ai_checked"] for x in c.request(audit)["findings"]), lambda: c.request(audit))
    finding, = c.request(audit)["findings"]
    assert finding["local_kind"] == "conflict" and finding["kind"] == "duplicate"
    assert finding["hi"] == revised and finding["lo"] == version
    c.post(audit+"/dismiss", dict(hi=revised,lo=version),200)
    assert not c.request(audit)["findings"] and len(c.request(library+"?status=conflict")) == 2
    c.post(library+f"/{revised}/withdraw",{},200)
    c.request(settings,200,"PUT",dict(cfg,on_change=False,ai_enabled=False))
    print("Memory agent audit role lock, verification, domain isolation and dismissal passed",flush=True)

    def probe(label, project=1, conversation=None):
        conv = conversation or c.post(api+"conversations",{"project_id":project,"agent_key":"assistant","llm_profile_id":m["id"]})
        c.post(api+f"conversations/{conv['id']}/messages",{"message":"Atlas report "+label},202)
        until(lambda: label in seen, lambda: list(seen))
        for private in ["candidate-only","EXPIRED","ONE-OFF","private-hint","inferred-only","Private original"]:
            assert private not in seen[label], private
        return conv

    conv = probe("check-live")
    assert "domain_knowledge" in agent_tools["check-live"]
    assert "ATLAS-VERIFIED" in seen["check-live"] and "DOMAIN-B-ONLY" not in seen["check-live"]
    uses = library+f"/{version}/uses"
    until(lambda: {"context","search"} <= {x["channel"] for x in c.request(uses)},lambda:c.request(uses))
    assert any(x["reason"] == {"kind":"entity","label":"Atlas"} for x in c.request(uses))
    c.post(tasks,{"project_id":1,"goal":"报表系统 report"})
    until(lambda: any(x["exploration_id"] and x["role"]=="planner" for x in c.request(uses)),lambda:c.request(uses))
    assert any(x["role"]=="planner" and x["reason"]=={"kind":"alias","label":"报表系统","role_match":True} for x in c.request(uses))
    probe("check-B",2)
    assert "DOMAIN-B-ONLY" in seen["check-B"] and "ATLAS-VERIFIED" not in seen["check-B"]
    cfg=c.request(library+"/settings")
    cfg=c.request(library+"/settings",200,"PUT",dict(cfg,recall=False))
    probe("check-off")
    probe("check-resumed-off",conversation=conv)
    assert "check-live" in seen["check-resumed-off"]
    c.post(tasks,{"project_id":1,"goal":"Atlas report check-task-off"})
    until(lambda: "check-task-off" in seen, lambda: list(seen))
    for label in ("check-off", "check-resumed-off", "check-task-off"):
        assert "domain_knowledge" not in agent_tools[label]
        for fragment in ("ATLAS-VERIFIED", "Verified domain references", "domain_knowledge", "Historical result omitted"):
            assert fragment not in seen[label], (label, fragment)
    print("D07 disabled task, chat and resumed chat omit memory tools and prompts",flush=True)
    c.request(library+"/settings",200,"PUT",dict(cfg,recall=True))
    c.post(library+f"/{version}/withdraw",{},200)
    for mode in ("text","vector","graph","summary"):
        assert not search(mode)
    probe("check-new")
    assert "ATLAS-VERIFIED" not in seen["check-new"]
    probe("check-again",conversation=conv)
    assert "domain_knowledge" in agent_tools["check-again"]
    assert "ATLAS-VERIFIED" not in seen["check-again"]
    assert len(c.request(uses))>=3 and not c.request(other+f"/{version}/uses")
    print("D07 live planner, chat, tool search, usage and revocation on resume passed",flush=True)
    if os.environ.get("AEGISS_TEST_REACT_UI")=="1":
        sql(dsn, """INSERT INTO exploration_nodes(exploration_id,kind,state,payload) VALUES
            (1,'fact','confirmed','{"summary":"candidate-next","evidence":"cli check","confidence":"observed"}'),
            (1,'fact','confirmed','{"summary":"reject-me","evidence":"cli check","confidence":"observed"}')""")
        subprocess.run(["node","tests/p06/knowledge.mjs"],check=True,env=dict(os.environ,
            AEGISS_TEST_BASE=c.base,AEGISS_TEST_PASSWORD=base["helpers"]["PASSWORD"]))
        assert seen["draft-model"] == "draft-only"
        assert seen["prefill-model"] == "draft-only"
        c.post(library+prefill, opts, 409)
        reviewed, = c.request(library+"?status=all&q=Verified%20relation")
        assert reviewed["source_task"] == 1 and reviewed["source_node"] == candidates[0]["source_node"]
        assert reviewed["scope"] == {"task_types":["data_analysis"],"exclude":["sandbox"]}
        assert reviewed["evidence"] == "cli check" and reviewed["prior"] == candidates[0]["id"]


def semantic_recall(binary, maintenance, llm):
    if sql(maintenance, "SELECT count(*) FROM pg_available_extensions WHERE name='vector'") == "0":
        print("D07 pgvector unavailable, skipping semantic checks", flush=True)
        return
    memory = runpy.run_path(str(Path(__file__).with_name("smoke-memory.py")))
    fixtures = memory["Fixtures"]()
    with tempfile.TemporaryDirectory() as tmp, test_db(maintenance) as dsn:
        root = Path(tmp)
        cert, key = root / "cert.pem", root / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                        "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1",
                        "-keyout", key, "-out", cert], check=True, capture_output=True)
        with serve(binary, dsn, root/"source", root) as c:
            for name in ("A", "B"):
                c.post(projects, {"name": name})
            item = dict(subject="服务延迟", aliases=["耗时指标"], predicate="统计方法",
                        body="按第九十五百分位统计", evidence="EVIDENCE-ONLY", applies="prod")
            version = c.post(library, item, 200)["id"]
            c.post(library, dict(item, category="exception", body="PRIVATE"), 200)
            c.post(other, dict(item, body="DOMAIN-B-ONLY"), 200)
        sql(dsn, "CREATE EXTENSION vector")
        with memory["local_service"](fixtures.embeddings(), (cert, key)) as url:
            env = dict(AEGISS_EMBEDDING_URL=url+"/embed-v1",
                       AEGISS_EMBEDDING_MODEL="memory-two", AEGISS_EMBEDDING_DIMENSIONS="2",
                       AEGISS_EMBEDDING_CA_FILE=str(cert))
            with serve(binary, dsn, root/"source", root, extra_env=env) as c:
                m = configure_model(c, llm)
                enable_new_domain(c, library)
                enable_new_domain(c, other)
                until(lambda: c.request(library+"/recall").get("indexed")==1, lambda: c.request(library+"/recall"))
                until(lambda: c.request(other+"/recall").get("indexed")==1, lambda: c.request(other+"/recall"))
                assert c.request(other+"/recall")["mode"]=="hybrid"
                suffix = "?q=" + urllib.parse.quote("响应速度")
                second, = c.request(other+suffix)
                assert second["body"]=="DOMAIN-B-ONLY" and second["reason"]["kind"]=="semantic"
                assert c.request(library+suffix)[0]["id"]==version
                cfg = c.request(other+"/settings")
                c.request(other+"/settings",200,"PUT",dict(cfg,recall=False))
                before = len(fixtures.embedding_queries)
                assert not c.request(other+suffix)
                assert len(fixtures.embedding_queries)==before
                assert c.request(library+"/recall")["mode"]=="hybrid"
                c.post(projects, {"name": "C"})
                third = projects+"/3/knowledge"
                c.post(third, dict(item,body="DOMAIN-C-ONLY"), 200)
                enable_new_domain(c, third)
                until(lambda: c.request(third+"/recall").get("indexed")==1, lambda: c.request(third+"/recall"))
                h, = c.request(third+suffix)
                assert h["body"]=="DOMAIN-C-ONLY"
                print("Shared service, domain isolation, independent recall and new domain passed", flush=True)
                query = library + "?q=" + urllib.parse.quote("响应速度")
                hit, = c.request(query)
                assert hit["id"] == version and hit["reason"] == {"kind":"semantic","semantic":1}
                conv = c.post(api+"conversations", {"project_id":1,"agent_key":"assistant","llm_profile_id":m["id"]})
                c.post(api+f"conversations/{conv['id']}/messages", {"message":"prod 响应速度"}, 202)
                uses = library+f"/{version}/uses"
                until(lambda: c.request(uses), lambda: fixtures.embedding_queries)
                receipt = c.request(uses)[0]
                assert receipt["channel"]=="context" and receipt["reason"]==dict(hit["reason"],role_match=True)
                assert all(not any(x in text for x in ("PRIVATE","EVIDENCE-ONLY"))
                           for _, text in fixtures.embedding_queries)
                fixtures.offline = True
                assert not c.request(query)
                assert c.request(library+"/recall").get("degraded")
                assert c.request(third+"/recall")["mode"]=="hybrid"
                hit, = c.request(library+"?q="+urllib.parse.quote("耗时指标"))
                assert hit["reason"] == {"kind":"alias","label":"耗时指标"}
                print("D07 HTTPS embeddings, historical backfill, semantic chat receipt and offline fallback passed",flush=True)


def restore(tool, dsn, root, maintenance):
    key=root/"key"
    recipient=call(tool,dsn,"keygen","-output",key)
    for scope in ("whole","single"):
        file=root/(scope+".age")
        opts=[] if scope=="whole" else ["-project","1"]
        call(tool,dsn,"backup","-data",root/"source","-output",file,"-recipient",recipient,*opts)
        with test_db(maintenance) as restored:
            call(tool,restored,"restore","-data",root/scope,"-input",file,"-identity",key)
            assert sql(restored,"SELECT model FROM global_role_models WHERE role_key='memory'")==("draft-stub" if scope=="whole" else "")
            for table in ("knowledge_entities","knowledge_versions","knowledge_uses","knowledge_settings","knowledge_audit_settings","knowledge_audit_runs","knowledge_audit_pairs"):
                query=f"SELECT count(*) FROM {table} WHERE project_id=1"
                assert sql(restored,query)==sql(dsn,query)
            assert sql(restored,"SELECT count(*) FROM knowledge_audit_settings WHERE manual OR on_change OR daily_at IS NOT NULL OR weekly_at IS NOT NULL")=="0"
            assert sql(restored,"SELECT count(*) FROM knowledge_versions WHERE project_id=2")==("1" if scope=="whole" else "0")
            assert sql(restored,"SELECT count(*) FROM knowledge_live WHERE project_id=1 AND status='active' AND body='ATLAS-VERIFIED'")=="0"
            assert int(sql(restored,"SELECT count(*) FROM knowledge_versions WHERE source_node IS NOT NULL"))>=1
            assert int(sql(restored,"SELECT count(*) FROM knowledge_uses WHERE reason->>'kind'='alias'"))>=1
            assert int(sql(restored,"SELECT count(*) FROM knowledge_versions WHERE '报表系统'=ANY(aliases)"))>=1
        print("D07 "+scope+" recovery of knowledge, sources and usage passed",flush=True)


if __name__=="__main__":
    new, recovery = (Path(arg).resolve() for arg in sys.argv[1:3])
    old = Path(sys.argv[3]).resolve() if len(sys.argv)>3 else None
    base["model"].next_response=respond
    llm=base["react"]["start_stub_llm"]()
    maintenance=os.environ["AEGISS_INTEGRATION_DSN"]
    try:
        semantic_recall(new, maintenance, llm)
        with tempfile.TemporaryDirectory() as tmp,test_db(maintenance) as dsn:
            root=Path(tmp)
            with serve(old or new,dsn,root/"source",root) as c:
                assert sql(dsn,"SELECT max(version) FROM schema_migrations")==("38" if old else "66")
                print("D07 baseline", "v38" if old else "v66 (upgrade skipped)", flush=True)
                for name in ("A","B"):
                    c.post(projects,{"name":name})
                c.post(tasks,{"project_id":1,"goal":"Private original","auto_start":False})
            with serve(new,dsn,root/"source",root) as c:
                check(c,dsn,llm,legacy=old is not None)
            restore(recovery,dsn,root,maintenance)
    finally:
        llm.shutdown()
