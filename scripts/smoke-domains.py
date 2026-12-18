"""Live D02-D06 checks against a temporary database, deterministic model and stdio MCP."""
import hashlib
import io
import zipfile
import json
import os
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from threading import Event

here = Path(__file__).parent
helpers = runpy.run_path(str(here / "smoke-recovery.py"))
test_db, serve, sql, call = [helpers[k] for k in ("test_db", "serve", "sql", "call")]
react = runpy.run_path(str(here / "smoke-react-runtime.py"))
model = react["StubOpenAIServer"]
mcp = """
import sys,json
for line in sys.stdin:
    q=json.loads(line)
    if "id" not in q: continue
    result={"initialize":{"capabilities":{"tools":{}},"protocolVersion":"2024-11-05","serverInfo":{"name":"local","version":"1"}},
        "tools/list":{"tools":[{"name":"ping","description":"ping","inputSchema":{"type":"object","properties":{}}}]},
        "tools/call":{"content":[{"type":"text","text":"echo-test-ok"}]}}.get(q.get("method"),{})
    print(json.dumps({"id":q["id"],"jsonrpc":"2.0","result":result}),flush=True)
"""


revocation_checked = Event()
seen_files = {k: Event() for k in ("goals", "first", "added", "resumed")}


def next_response(self, payload):
    names = {t["function"]["name"] for t in payload.get("tools", [])}
    messages = payload.get("messages", [])
    if "start-marker.txt" in str(messages) and "private-attachment-body" not in str(messages):
        if "set_goals" in names:
            seen_files["goals"].set()
        if "create_intent" in names:
            stage = "resumed" if "pause-marker.txt" in str(messages) else "added" if "runtime-marker.csv" in str(messages) else "first"
            seen_files[stage].set()
            return self._text("checked task attachments")
    if "domain_library" in names and "after-revocation" in str(messages):
        if messages[-1]["role"] == "tool":
            if "echo-test-ok" not in str(messages[-1]):
                revocation_checked.set()
            return self._text("blocked")
        if "ExecuteExtraTool" not in names:
            revocation_checked.set()
            return self._text("not bound")
        return self._tool("probe2", "ExecuteExtraTool", {"tool_name":"mcp__echo__ping","params":{}})
    if "set_goals" in names:
        if messages[-1]["role"] != "tool":
            return self._tool("g", "set_goals", {"goals":[{"summary":"test"}]})
        return self._text("ok")
    if "domain_library" in names:
        if messages[-1]["role"] == "tool":
            if "echo-test-ok" in str(messages[-1]):
                return self._text("echo verified")
            return self._text("reply: " + str(messages[-1])[:250])
        if "domain-marker" in str(messages) and "ExecuteExtraTool" in names:
            return self._tool("probe", "ExecuteExtraTool", {"tool_name":"mcp__echo__ping","params":{}})
    return self._text("idle")


def until(predicate, message):
    for _ in range(180):
        if predicate():
            return
        time.sleep(.1)
    raise AssertionError(message())


def materials(c, root):
    upload = root+"files/upload?path="
    library = root+"artifacts"
    c.post(upload+"../escape", b"x", 422)
    c.post(upload+".env", b"x", 422)
    c.post(upload+"bad", {}, 415)
    assert "version" not in c.post(upload+"draft.md", b"private-unpublished")
    assert c.items(library+"?q=private-unpublished") == []
    assert c.post(upload+"bad.docx&reference=true", b"broken")["reference_error"] == "invalid_document"
    assert c.items(library+"?q=bad.docx") == []
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as doc:
        doc.writestr("word/document.xml", "<document><p><t>"+"例"*12000+"body-only-marker</t></p></document>")
    original = buf.getvalue()
    version = c.post(upload+"guide.docx&reference=true", original)["version"]
    c.post(upload+"guide.docx&reference=true", b"overwrite", 409)
    assert c.request(root+"files/download?path=guide.docx", raw=True) == original
    item, = c.items(library+"?q=BODY-only-marker")
    assert item["id"] == version["id"] and item["match_offset"] > 32768
    assert c.items("/api/v1/projects/2/artifacts?q=body-only-marker") == []
    url = library+"/"+str(item["id"])
    assert c.request(url, raw=True) == original
    preview = c.request(url+"?preview="+str(item["match_offset"]))
    assert "body-only-marker" in preview["text"] and preview["eof"]
    ref = root+"files/reference?path=guide.docx"
    assert c.request(ref)["version"]["id"] == version["id"]
    newer = c.post(library, {"name":"guide.docx","source_path":"guide.docx","require_text":True})
    assert newer["version"] == 2
    c.request(ref,204,"DELETE")
    assert c.request(ref)["version"] is None
    assert all(v.get("withdrawn_at") for v in c.items(library+"?q=body-only-marker"))
    print("Materials draft, extraction, search, no overwrite, download and withdrawal passed", flush=True)


def task_uploads(c):
    tasks = "/api/v1/explorations"
    def upload(path, files, status=201):
        parts = []
        if path == tasks:
            parts.append(b'Content-Disposition: form-data; name="task"\r\n\r\n{"project_id":1,"goal":"Check inputs"}')
        for name in files:
            parts.append(f'Content-Disposition: form-data; name="files"; filename="{name}"\r\n\r\nprivate-attachment-body'.encode())
        body = b"".join(b"--test-boundary\r\n"+part+b"\r\n" for part in parts)+b"--test-boundary--\r\n"
        req = urllib.request.Request(c.base+path, data=body, headers={
            "Cookie":c.cookie, "Content-Type":"multipart/form-data; boundary=test-boundary"})
        try:
            resp = urllib.request.urlopen(req, timeout=10)
        except urllib.error.HTTPError as e:
            resp = e
        with resp:
            raw = resp.read()
            assert resp.status == status, (path, resp.status, raw)
            return json.loads(raw)

    task = tasks + "/" + str(upload(tasks, ["start-marker.txt"])["id"])
    append = task + "/files/upload"
    assert seen_files["goals"].wait(12) and seen_files["first"].wait(12), "initial files missing from model"
    upload(append, ["other.txt","start-marker.txt"], 409)
    c.request(task+"/files/content?path=other.txt",404)
    assert c.request(task+"/files/content?path=start-marker.txt")["content"] == "private-attachment-body"
    c.request(tasks+"/1/files/content?path=start-marker.txt",404)
    assert not c.items("/api/v1/projects/1/artifacts?q=start-marker")
    upload(append, ["runtime-marker.csv"])
    assert seen_files["added"].wait(12), "planner did not receive upload"
    c.post(task+"/pause",{},200)
    assert upload(append, ["pause-marker.txt"])["status"] == "paused"
    assert c.request(task)["status"] == "paused" and not seen_files["resumed"].is_set()
    c.post(task+"/resume",{},200)
    assert seen_files["resumed"].wait(12), "missing attachments on resume"
    c.post(task+"/cancel",{},200)
    upload(append, ["too-late.txt"], 409)
    print("Task attachments, planner wake, pause/resume, isolation and conflict rollback passed", flush=True)


def exercise(c, dsn, llm):
    api = "/api/v1/"
    tasks = api+"explorations"
    domains = api+"projects"
    skills = api+"skills"
    builtin, = c.items(skills)
    assert builtin["builtin"] and "visible_agents" not in builtin
    draft = c.post(skills+"/inline", {"name":"before-domain","description":"Global","content":"First","enable":True})
    grants = api+"role-models/assistant/skills"
    c.request(grants,200,"PUT",{"skills":[draft["id"]]},revision=1)
    updated = c.request(skills+"/"+draft["id"]+"/content",200,"PUT",{"content":"Second"},revision=draft["review_revision"])
    c.request(grants,412,"PUT",{"skills":[]},revision=2)
    assert [s["id"] for s in c.items(grants) if s["bound"]] == [updated["id"]]
    assert "Second" in c.request(skills+"/"+updated["id"]+"/content")["content"]
    c.request(skills+"/"+draft["id"]+"/content",412,"PUT",{"content":"Stale"},revision=draft["review_revision"])
    for name in ("A","B"):
        assert int(c.post(domains, {"name": name})["id"]) == (1 if name=="A" else 2)
    assert draft["bindings"] == {"domain_agents":0}
    assert updated["bindings"] == {"roles":["assistant"],"domain_agents":0}
    domain_skill = c.post(skills+"/inline", {"name":"domain-only","description":"Scoped","content":"Test","enable":True})
    for project in (1,2):
        agents = f"{domains}/{project}/chat-agents"
        c.post(agents, {"name":"Review","key":"review","prompt":"Review"})
        c.request(agents+"/review/skills",200,"PUT",{"skills":[domain_skill["id"]]},revision=1)
    def domain_bindings():
        return c.request(skills+"/"+domain_skill["id"])["bindings"]
    assert domain_bindings() == {"domain_agents":2}
    c.request(domains+"/1/chat-agents/review",204,"DELETE")
    assert domain_bindings() == {"domain_agents":1}
    root = domains+"/1/"
    profile = {"goal":"domain-marker","rules":"check sources","description":"research","revision":0}
    assert c.request(root+"profile",method="PUT",data=profile)["revision"] == 1
    c.request(root+"profile",409,"PUT",profile)
    assert c.request(domains+"/2/profile")["revision"]==0
    assert not any(key.startswith("catalog_") for key in c.request(root+"profile"))
    assert not any(f["group"] in ("MCP_RESOURCE", "MCP_STDIO") for f in c.request(api+"settings")["fields"])
    c.request(api+"resources/mcp/agents", 404, raw=True)
    for path in (api+"resources/mcp/discover", api+"resources/mcp/stdio/discover", root+"resources/mcp/documents/lookup"):
        # An embedded console registers a GET-only fallback for unknown paths.
        c.post(path, {}, 405 if os.environ.get("AEGISS_TEST_REACT_UI") == "1" else 404, raw=True)
    m = c.post(api+"llm/profiles",{"name":"stub","format":"openai","model":"test-domain",
        "base_url":f"http://127.0.0.1:{llm.server_port}/v1","api_key":"stub","is_default":True,"context_window_k":64},201)
    c.post(api+f"llm/profiles/{m['id']}/activate",{},200)
    c.request(api+"role-models", 200, "PATCH", {"items":[{"key":"worker","version":1,"model":"stub","model_locked":True}]})
    services=api+"mcp-servers"
    definition={"name":"echo","transport":"stdio","command":sys.executable,
                "args":["-u","-c",mcp],"env":{"X_SECRET":"do-not-return"}}
    for extra in ({"project_id":1},{"visible_agents":["worker"]}):
        c.post(services,dict(definition,**extra),400)
    test=c.post(services+"/test",definition,200)
    assert test["tools"][0]["name"]=="mcp__echo__ping" and not c.items(services)
    saved=c.post(services,definition,200)
    assert "do-not-return" not in str(saved) and "visible_agents" not in saved
    assert len(c.items(services))==1 and "project_id" not in saved
    until(lambda: bool(c.items(services)[0]["tools"]), lambda:c.items(services))
    assert c.items(services)[0]["tools"][0]["name"]=="mcp__echo__ping"
    c.post(services,definition,409)
    item=services+"/1"
    assert c.post(item+"/discover",{},200)["tools"][0]["name"]=="mcp__echo__ping"
    for role in ["worker","assistant","main","planner"]:
        path=api+"role-models/"+role+"/mcp"
        data=c.request(path)
        assert data["revision"]==1 and not data["items"][0]["bound"] and "env" not in str(data)
        updated=c.request(path,200,"PUT",{"services":[{"id":1}]},revision=1)
        assert updated["items"][0]["bound"] and updated["revision"]==2
    assert not c.request(api+"role-models/auto/mcp")["items"][0]["bound"]
    c.request(api+"role-models/memory/mcp",422)
    c.request(root+"chat-agents/worker/mcp",422)
    print("D03 global service discovery, role isolation and redaction passed",flush=True)
    for goal in ["Alpha","Beta","Gamma"]:
        c.post(tasks,{"project_id":1,"goal":goal})
    conv=c.post(api+"conversations",{"project_id":1,"agent_key":"assistant","llm_profile_id":m["id"]})
    c.post(api+f"conversations/{conv['id']}/messages",{"message":"check"},202)
    def audit():
        return c.items(api+"mcp-calls")
    def checked():
        calls=[i for i in audit() if i["status"]=="ok"]
        return {1,2,3} <= {i["exploration_id"] for i in calls} and any(i["conversation_id"]==conv["id"] for i in calls)
    until(checked,lambda:(audit(),sql(dsn,"SELECT summary FROM task_activities ORDER BY id DESC LIMIT 5")))
    assert all(i["project_id"]==1 for i in audit())
    for action in ["pause","resume"]:
        c.post(tasks+"/1/"+action,{},200)
    until(lambda:sum(i["exploration_id"]==1 and i["status"]=="ok" for i in audit())>=2,audit)
    print("D02 three concurrent tasks, chat and resumed task used one service",flush=True)
    c.request(item,200,"PATCH",{"enabled":False})
    c.post(item+"/discover",{},404)
    assert not c.items(services)[0]["enabled"]
    sql(dsn,"INSERT INTO approval_requests(project_id,exploration_id,tool) VALUES(1,1,'test')")
    for status in (200,409):
        c.post(api+"approvals/requests/1/approve",{},status)
    print("D04 disabled discovery and approval replay passed",flush=True)
    for i in [1,2]:
        c.request(tasks+f"/{i}/files/content",method="PUT",data={"path":"same.txt","content":f"private-{i}"})
    for i in [1,2]:
        assert c.request(tasks+f"/{i}/files/content?path=same.txt")["content"]==f"private-{i}"
        c.request(tasks+f"/{i}/files/content?path=../other/same.txt",422)
    c.request(tasks+"/99999/files",404)
    c.post(tasks,{"project_id":2,"auto_start":False,"goal":"foreign"})
    print("D05 workspace access and missing owner passed",flush=True)
    library=root+"artifacts"
    args={"name":"Findings","summary":"snapshot","source_path":"same.txt","source_task":1}
    a=c.post(library,args)
    assert a["version"]==1 and a["sha256"]==hashlib.sha256(b"private-1").hexdigest()
    c.post(library+"/1/reference",{"task":2},200)
    c.post(library+"/1/reference",{"task":4},404)
    c.post(domains+"/2/artifacts",args,404)
    c.request(domains+"/2/artifacts/1",404)
    c.request(tasks+"/1/files/content",method="PUT",data={"path":"same.txt","content":"updated"})
    assert c.post(library,args)["version"]==2
    c.post(library+"/1/withdraw",{},200)
    c.post(library+"/1/reference",{"task":3},404)
    versions=c.items(library+"?task=2&q=Findings")
    assert "referenced_at" not in versions[0] and versions[1]["referenced_at"] and versions[1]["withdrawn_at"]
    assert c.request(library+"/1",raw=True)==b"private-1"
    assert c.request(library+"/2",raw=True)==b"updated"
    assert c.items(domains+"/2/artifacts")==[]
    stream = api + "events/stream?project_id="
    c.request(stream+"invalid",400)
    request = urllib.request.Request(c.base+stream+"1", headers={"Cookie":c.cookie})
    with urllib.request.urlopen(request,timeout=8) as events:
        assert events.readline().strip()==b"event: ready"
        c.post(tasks, {"project_id":2,"auto_start":False,"goal":"other-domain-event"})
        c.post(tasks, {"project_id":1,"auto_start":False,"goal":"our-event"})
        for line in events:
            assert b"other-domain-event" not in line
            if b"our-event" in line:
                break
        else:
            raise AssertionError("missing current domain SSE")
    print("D05 live event stream filtered foreign task",flush=True)
    fresh=c.post(tasks, {"project_id":1,"goal":"after-revocation"})
    assert revocation_checked.wait(18), "new task still has access to a disabled service"
    assert not any(x["exploration_id"]==int(fresh["id"]) and x["status"]=="ok" for x in audit())
    print("D04 fresh task blocked after service revocation",flush=True)
    print("D06 version pin, withdrawal, source isolation and digest passed",flush=True)
    materials(c,root)
    task_uploads(c)
    if os.environ.get("AEGISS_TEST_REACT_UI")=="1":
        subprocess.run(["node","tests/p06/domains.mjs"],check=True,env=dict(os.environ,
            AEGISS_TEST_BASE=c.base,AEGISS_TEST_PASSWORD=helpers["PASSWORD"]))


def recovery(tool,dsn,root,maintenance):
    key=root/"key"
    recipient=call(tool,dsn,"keygen","-output",key)
    for scope in ("whole","single"):
        file=root/(scope+".age")
        opts=[] if scope=="whole" else ["-project","1"]
        call(tool,dsn,"backup","-data",root/"source","-output",file,"-recipient",recipient,*opts)
        with test_db(maintenance) as restored:
            call(tool,restored,"restore","-data",root/scope,"-input",file,"-identity",key)
            assert sql(restored,"SELECT convert_from(content,'UTF8') FROM domain_artifacts WHERE id=1")=="private-1"
            assert sql(restored,"SELECT count(*) FROM domain_artifacts WHERE is_material AND source_path='guide.docx' AND body LIKE '%body-only-marker%'")=="2"
            if os.environ.get("AEGISS_TEST_REACT_UI")=="1":
                assert sql(restored,"SELECT count(*) FROM domain_artifacts WHERE is_material AND source_path='参考.DOCX' AND body LIKE '%body-only-marker%'")=="1"
            assert sql(restored,"SELECT count(*) FROM domain_references WHERE artifact_id=1")=="1"
            assert sql(restored,"SELECT count(*) FROM global_role_models")=="7"
            assert sql(restored,"SELECT model FROM global_role_models WHERE role_key='worker'")==("stub" if scope=="whole" else "")
            assert sql(restored,"SELECT goal FROM domain_profiles WHERE project_id=1")=="domain-marker"
            assert sql(restored,"SELECT count(*) FROM mcp_servers WHERE env ? 'X_SECRET'")==("1" if scope=="whole" else "0")
            assert sql(restored,"SELECT count(*) FROM mcp_agent_bindings")==("4" if scope=="whole" else "0")
            assert sql(restored,"SELECT count(*) FROM skill_agent_bindings WHERE agent_key='assistant'")==("1" if scope=="whole" else "0")
            assert sql(restored,"SELECT count(*) FROM skill_candidates WHERE archive IS NOT NULL AND review_state='enabled' AND manifest->>'name'='before-domain'")==("1" if scope=="whole" else "0")
            assert sql(restored,"SELECT count(*) FROM projects")==("2" if scope=="whole" else "1")
            assert int(sql(restored,"SELECT count(*) FROM domain_mcp_calls WHERE project_id=1"))>=5
        print(scope,"encrypted restoration verified",flush=True)


if __name__=="__main__":
    model.next_response=next_response
    llm=react["start_stub_llm"]()
    maintenance=os.environ["AEGISS_INTEGRATION_DSN"]
    try:
        with tempfile.TemporaryDirectory() as tmp, test_db(maintenance) as dsn:
            root=Path(tmp)
            with serve(Path(sys.argv[1]).resolve(),dsn,root/"source",root) as client:
                exercise(client,dsn,llm)
            recovery(Path(sys.argv[2]).resolve(),dsn,root,maintenance)
            # Emulate an enabled service saved before automatic discovery existed.
            sql(dsn, "UPDATE mcp_servers SET enabled=true,tools_cache='[]' WHERE name='echo'")
            with serve(Path(sys.argv[1]).resolve(),dsn,root/"source",root) as client:
                def echo():
                    return next(s for s in client.items("/api/v1/mcp-servers") if s["name"]=="echo")
                until(lambda: bool(echo()["tools"]), echo)
                assert echo()["tools"][0]["name"]=="mcp__echo__ping"
                print("MCP discovery on restart passed",flush=True)
    finally:
        llm.shutdown()
