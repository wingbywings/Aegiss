#!/usr/bin/env python3
"""Run the file-workflow smoke test against a fresh disposable PostgreSQL DB."""

import argparse
import base64
import hashlib
import io
import json
import os
import secrets
import socket
import subprocess
import tempfile
import time
import urllib.error
import urllib.request
import zipfile
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--workbench", action="store_true", help="check the embedded web entry point")
    parser.add_argument("--candidate", type=Path, help="check a candidate binary and roll back to the first binary")
    parser.add_argument("--control-approvals", action="store_true", help="exercise T10 run control through HTTP and MCP")
    parser.add_argument("--credentials", action="store_true", help="exercise project credential metadata and rotation")
    parser.add_argument("--checkpoints", action="store_true", help="exercise frozen file-run checkpoint replay")
    parser.add_argument("--capabilities", action="store_true", help="verify discovered file contracts and plan pins")
    parser.add_argument("--skills", action="store_true", help="verify global Skill import and dependency gating")
    args = parser.parse_args()
    dsn = os.environ.get("AEGISS_HTTP_TEST_DSN")
    if not dsn:
        parser.error("set AEGISS_HTTP_TEST_DSN to a fresh disposable PostgreSQL database")

    with tempfile.TemporaryDirectory(prefix="aegiss-smoke-") as directory:
        candidate = args.candidate.resolve() if args.candidate else None
        run_smoke(args.binary.resolve(), Path(directory), dsn, args.workbench, candidate,
                  args.control_approvals, args.credentials, args.checkpoints,
                  args.capabilities, args.skills)
    print("File workflow, verified download, restart, SSE, routes and global MCP passed.")
    if args.control_approvals:
        print("T10 run control passed for HTTP and global MCP.")
    if args.credentials:
        print("Project credential metadata, rotation, revocation and permanent deletion passed.")
    if args.checkpoints:
        print("Checkpoint captured frozen inputs and replayed verified artifacts in a separate run.")
    if args.capabilities:
        print("File capability discovery, persisted catalog pins, and digest mismatch rejection passed.")
    if args.skills:
        print("Skill archive integrity, dependency gating, and role isolation passed.")
    if candidate:
        print("Candidate replacement and rollback preserved the completed run and artifact.")


def run_smoke(binary, workspace, dsn, workbench, candidate,
              control_approvals, credentials, checkpoints, capabilities, skills):
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    address = f"127.0.0.1:{port}"
    api = "/api/v1"
    cookie = ""
    auth_token = secrets.token_hex(32)
    write_token = secrets.token_hex(32)
    env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
    env.update(AEGISS_PG_DSN=dsn, AEGISS_MCP_READ_TOKEN=auth_token,
               AEGISS_MCP_WRITE_TOKEN=write_token)
    if credentials:
        env["AEGISS_CREDENTIAL_KEY"] = base64.b64encode(secrets.token_bytes(32)).decode()
    def request(path, method="GET", data=None, key=None, event=None, token=None, revision=None, authenticated=True):
        headers = {"Cookie": cookie} if cookie and authenticated else {}
        if revision is not None:
            headers["If-Match"] = f'"{revision}"'
        if isinstance(data, bytes):
            headers["Content-Type"] = "application/octet-stream"
        elif data is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(data).encode()
        if key:
            headers["Idempotency-Key"] = key
        if event:
            headers["Last-Event-ID"] = event
        if token:
            headers["Authorization"] = "Bearer " + token
        req = urllib.request.Request(f"http://{address}{path}", data, headers, method=method)
        try:
            return urllib.request.urlopen(req, timeout=3)
        except urllib.error.HTTPError as response:
            return response

    def call(path, status=200, **options):
        with request(path, **options) as response:
            body = response.read()
            assert response.status == status, (path, response.status, body)
            if "application/json" in response.headers.get("Content-Type", ""):
                body = json.loads(body)
            return body, response.headers

    def stop(process):
        if process.poll() is None:
            process.terminate()
            process.wait(timeout=8)

    def wait_for(path, state):
        for _ in range(600):
            run, _ = call(path)
            if run["state"] in ("completed", "failed", "blocked"):
                assert run["state"] == state, run
                return run
            time.sleep(0.1)
        raise RuntimeError(f"run did not finish: {run}")

    def check_routes_and_tools():
        for path in ("/api/update/check", "/api/tasks", "/api/mcp", "/dashboard", "/function/tasks",
                     "/function/assets", "/function/findings", "/function/findings/case", "/function/findings/detail",
                     "/function/repeater", "/function/sync", "/function/traffic", "/system/intercept/assets",
                     "/system/proxy"):
            call(path, 404)
        method = {"jsonrpc": "2.0", "id": 1, "method": "tools/list"}
        call(api + "/mcp", 401, method="POST", data=method)
        read_tools = ["list_projects", "list_tasks", "list_project_tasks", "get_task", "get_task_graph", "read_artifact", "get_run", "list_plan", "list_artifacts"]
        for token, expected in ((auth_token, read_tools), (write_token, [*read_tools, "create_task", "start_run", "control_run", "spawn_task", "pause_task", "resume_task", "cancel_task", "add_task_hint"])):
            response, _ = call(api + "/mcp", method="POST", token=token, data=method)
            assert sorted(tool["name"] for tool in response["result"]["tools"]) == sorted(expected)
            for tool in response["result"]["tools"]:
                assert ("project_id" in tool["inputSchema"].get("required", [])) == (tool["name"] != "list_projects")

    # Put service logs next to the actual data root so workspace validation
    # still catches accidental use of a pre-existing data directory.
    service_log = workspace / "service.log"
    workspace = workspace / "instance"
    process = None
    try:
        process = start_instance(binary, address, workspace, env, service_log, call)
        if workbench:
            assert "<title>Aegiss</title>" in call("/")[0].decode()
        assert call("/api/health")[0]["setup_required"], "expected a fresh database"
        password = secrets.token_urlsafe(32)
        call(api + "/setup", 201, method="POST", data={"password": password})
        _, headers = call(api + "/sessions", 201, method="POST", data={"password": password})
        cookie = headers["Set-Cookie"].split(";")[0]
        check_routes_and_tools()

        project = call(api + "/projects", 201, method="POST", data={"name": "File test"}, key="first")[0]["id"]
        other = call(api + "/projects", 201, method="POST", data={"name": "Other project"}, key="other")[0]["id"]
        project_path = f"{api}/projects/{project}"
        def invoke(token, name, **args):
            return call(api + "/mcp", method="POST", token=token, authenticated=False, data={
                "jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": name, "arguments": args},
            })[0]

        assert json.loads(invoke(auth_token, "list_projects")["result"]["content"][0]["text"]) == []
        for tool in ("list_tasks", "list_project_tasks", "create_task", "spawn_task", "get_run", "read_artifact", "control_run"):
            assert invoke(write_token, tool, project_id=other)["error"]["message"] == "project unavailable"
        def visibility(domain, visible, revision):
            path = f"{api}/projects/{domain}"
            item = call(path, method="PATCH", revision=revision, data={"mcp_visible": visible})[0]
            assert "kind" not in item and item["mcp_visible"] == visible
            assert item["revision"] == revision + 1
        for domain in (project, other):
            visibility(domain, True, 1)
        call(project_path, 412, method="PATCH", revision=1, data={"mcp_visible": False})
        global_token = call(api + "/tokens", 201, method="POST", data={"name": "global", "scopes": ["read"]})[0]["plaintext"]
        for token in (auth_token, write_token, global_token):
            listing = invoke(token, "list_projects")["result"]
            assert {p["id"] for p in json.loads(listing["content"][0]["text"])} == {project, other}
            assert "project_id" in invoke(token, "list_tasks")["error"]["message"]
            for domain in (project, other):
                assert not invoke(token, "list_tasks", project_id=domain)["result"]["isError"]

        scoped_token = call(api + "/tokens", 201, method="POST", data={
            "name": "scoped", "project_id": int(other), "scopes": ["read"],
        })[0]["plaintext"]
        listing = invoke(scoped_token, "list_projects")["result"]
        assert [p["id"] for p in json.loads(listing["content"][0]["text"])] == [other]
        assert not invoke(scoped_token, "list_tasks")["result"]["isError"]
        assert "forbidden" in invoke(scoped_token, "list_tasks", project_id=project)["error"]["message"]

        visibility(other, False, 2)
        assert json.loads(invoke(scoped_token, "list_projects")["result"]["content"][0]["text"]) == []
        for tool in ("list_tasks", "list_project_tasks"):
            assert invoke(scoped_token, tool)["error"]["message"] == "project unavailable"
            assert invoke(global_token, tool, project_id=other)["error"]["message"] == "project unavailable"
        visibility(other, True, 3)

        def react(token, tool, **kwargs):
            result = invoke(token, tool, **kwargs)["result"]
            assert not result["isError"], result
            return json.loads(result["content"][0]["text"])

        creator, control = [call(api + "/tokens", 201, method="POST", data={
            "name": scope, "project_id": int(other), "scopes": [scope],
        })[0]["plaintext"] for scope in ("run_create", "run_control")]
        for invalid in ({"auto_start": None}, {"definition": {}}, {"max_workers": 0}):
            assert "error" in invoke(creator, "spawn_task", goal="invalid", **invalid)
        task = react(creator, "spawn_task", goal="Private ReAct fixture", auto_start=False)
        tid = task["task_id"]
        assert task["status"] == "paused"
        assert "error" in invoke(creator, "start_run", task_id=tid)
        assert "error" in invoke(scoped_token, "get_task", task_id=str(tid))
        assert call(f"{api}/explorations/{tid}")[0]["goal"] == "Private ReAct fixture"
        assert react(scoped_token, "list_tasks")[0]["task_id"] == tid
        assert react(scoped_token, "list_project_tasks") == []
        assert react(scoped_token, "get_task", task_id=tid)["status"] == "paused"
        assert "graph" in react(scoped_token, "get_task_graph", task_id=tid)
        assert "error" in invoke(scoped_token, "resume_task", task_id=tid)
        assert "error" in invoke(creator, "cancel_task", task_id=tid)
        assert "error" in invoke(control, "spawn_task", goal="forbidden")
        assert invoke(auth_token, "get_task", project_id=project, task_id=tid)["result"]["isError"]
        assert invoke(write_token, "cancel_task", project_id=project, task_id=tid)["result"]["isError"]
        assert react(control, "resume_task", task_id=tid)["status"] == "open"
        assert react(control, "add_task_hint", task_id=tid, summary="Private hint")["node_id"]
        assert react(control, "pause_task", task_id=tid)["status"] == "paused"
        assert react(control, "cancel_task", task_id=tid)["status"] == "cancelled"
        audit = str(call(api + "/mcp/audit")[0])
        assert "add_task_hint" in audit and "Private hint" not in audit and "Private ReAct fixture" not in audit

        def removed(path):
            # With the static UI, the catch-all GET route makes ServeMux return
            # 405 for unknown POSTs. Neither build may have an active handler.
            with request(path, method="POST", data={}) as response:
                assert response.status in (404, 405) and "application/json" not in response.headers.get("Content-Type", ""), path

        removed(project_path + "/task-transfers")
        for route in ("ssh/snapshots", "http/snapshots", "mysql/snapshots", "postgres/snapshots",
                      "sqlite/snapshots", "scripts/snapshots", "browser/snapshots", "browser/browse",
                      "browser/downloads", "plugin/inspect"):
            removed(project_path + "/resources/" + route)
        for route in ("/runner/pair", "/runner/work", "/runner/settle"):
            removed(api + route)
        call(project_path + "/runners", 404)
        removed(project_path + "/runs/1/device")
        for domain in (project, other):
            assert len(call(f"{api}/projects/{domain}/capabilities")[0]["items"]) == 7
        for path in ("/resources/local/snapshots", "/resources/git/workspaces", "/app/changes", "/app/auto",
                     "/source-changes", "/experiments", "/experiment-datasets", "/promotions", "/candidates"):
            removed(project_path + path)
        for path in ("/app/changes", "/source-changes", "/experiments", "/candidates"):
            assert not call(project_path + path)[0]["items"]
        if credentials:
            verify_credentials(call, api, project_path, other, write_token)
        if skills:
            verify_skills(call, api, project_path, other)
        input_data = [
            b"order_id,amount\n001,10\n002,20\n003,30\n",
            b"order_id,amount\n002,20\n003,32\n004,40\n",
        ]
        uploads = [call(project_path + "/uploads", 201, method="POST", data=body)[0] for body in input_data]
        assert [u["sha256"] for u in uploads] == [hashlib.sha256(body).hexdigest() for body in input_data]
        definition = {
            "goal": "Reconcile order files",
            "input_versions": [u["id"] for u in uploads],
            "outputs": ["merged.csv", "conflicts.csv", "verified.csv"],
            "criteria": [{"key": "reconcile", "kind": "assertion", "validator": "orders.reconcile", "required": True}],
            "steps": [
                {"key": "merge", "operation": "merge_csv", "column": "order_id",
                 "inputs": [f"input:{u['id']}" for u in uploads], "outputs": ["merged.csv", "conflicts.csv"]},
                {"key": "final", "operation": "copy", "inputs": ["artifact:merged.csv"], "outputs": ["verified.csv"]},
            ],
        }
        draft, _ = call(project_path + "/planner/preview", method="POST", data=definition)
        assert draft[1]["after"] == ["merge"]
        if capabilities:
            catalog = project_path + "/capabilities"
            call(catalog, 401, authenticated=False)
            pins = {item["name"]: {"version": item["version"], "sha256": item["sha256"]}
                    for item in call(catalog)[0]["items"]}
            assert {"write_text", "copy", "concat", "merge_csv"} <= set(pins)
            assert all(pin["version"] == "1" and len(bytes.fromhex(pin["sha256"])) == 32 for pin in pins.values())
            assert all(step["capability"] == pins[step["operation"]] for step in draft)
            forged = {**draft[0], "capability": {**draft[0]["capability"], "sha256": "0" * 64}}
            rejected, _ = call(project_path + "/planner/preview", 422, method="POST",
                               data={**definition, "steps": [forged, *draft[1:]]})
            assert rejected["code"] == "plan_unavailable"
        task = call(project_path + "/tasks", 201, method="POST", data=definition, key="task")[0]["id"]

        def create_run(key):
            return call(f"{project_path}/tasks/{task}/runs", 201, method="POST", key=key,
                        data={"task_revision": 1, "mode": "execute"})[0]["id"]

        run = create_run("first")
        assert create_run("first") == run
        path = f"{project_path}/runs/{run}"
        settled = wait_for(path, "completed")
        if capabilities:
            stored_plan, _ = call(path + "/plan")
            assert [step["capability"] for step in stored_plan] == [step["capability"] for step in draft]
        merged = b"order_id,amount\n001,10\n002,20\n004,40\n"
        conflicts = b"order_id,amount,_source\n003,30,1\n003,32,2\n"
        for name, expected in [("merged.csv", merged), ("verified.csv", merged), ("conflicts.csv", conflicts)]:
            content, headers = call(path + "/artifacts/" + name)
            assert content == expected
            assert headers["ETag"].strip('"') == hashlib.sha256(expected).hexdigest()
        call(f"{api}/projects/{other}/runs/{run}/artifacts/merged.csv", 404)
        with request(path + "/events", event=f"{run}:{settled['last_seq']-1}") as stream:
            assert stream.readline().strip().decode() == f"id: {run}:{settled['last_seq']}"
            assert stream.readline().strip() == b"event: run.completed"

        tool, _ = call(api + "/mcp", method="POST", token=auth_token, data={
            "jsonrpc": "2.0", "id": 1, "method": "tools/call",
            "params": {"name": "get_run", "arguments": {"project_id": project, "run_id": run}},
        })
        assert json.loads(tool["result"]["content"][0]["text"])["state"] == "completed"

        undecided = call(project_path + "/tasks", 201, method="POST",
                         data={"goal": "Needs a plan"}, key="needs-plan")[0]
        other_run = call(f"{project_path}/tasks/{undecided['id']}/runs", 201, method="POST", key="needs-plan",
                         data={"task_revision": 1, "mode": "auto"})[0]
        blocked = wait_for(f"{project_path}/runs/{other_run['id']}", "blocked")
        control = {"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {
            "name": "control_run", "arguments": {
                "project_id": project, "run_id": blocked["id"], "revision": blocked["revision"], "key": "cancel", "action": "cancel",
            },
        }}
        denied, _ = call(api + "/mcp", method="POST", token=auth_token, data=control)
        assert "error" in denied
        cancelled, _ = call(api + "/mcp", method="POST", token=write_token, data=control)
        assert json.loads(cancelled["result"]["content"][0]["text"])["state"] == "cancelled"

        if control_approvals:
            verify_control_approvals(call, wait_for, api, project_path, other, undecided, write_token)

        replay_path = None
        if checkpoints:
            cp_path = path + "/checkpoints"
            checkpoint = call(cp_path, 201, method="POST", revision=settled["revision"], key="checkpoint")[0]
            assert checkpoint["event_seq"] == settled["last_seq"] and checkpoint["run_revision"] == settled["revision"]
            assert call(cp_path, 201, method="POST", revision=settled["revision"], key="checkpoint")[0] == checkpoint
            assert call(cp_path)[0]["items"] == [checkpoint]
            call(f"{api}/projects/{other}/runs/{run}/checkpoints/{checkpoint['id']}/replay", 404,
                 method="POST", key="replay-outside")
            replay_path = f"{cp_path}/{checkpoint['id']}/replay"
            replay = call(replay_path, 201, method="POST", key="replay")[0]
            assert replay["id"] != run
            assert call(replay_path, 201, method="POST", key="replay")[0]["id"] == replay["id"]
            replay_run_path = f"{project_path}/runs/{replay['id']}"
            wait_for(replay_run_path, "completed")
            assert call(replay_run_path + "/artifacts/verified.csv")[0] == merged
            replayed_events = request(replay_run_path + "/events")
            with replayed_events as events:
                assert events.readline().startswith(b"id: ")
                assert events.readline().strip() == b"event: run.created"
                assert checkpoint["id"].encode() in events.readline()
            settled = call(path)[0]

        for file in (workspace / "projects" / project / "inputs").iterdir():
            file.chmod(0o600)
            file.write_bytes(b"tampered")
        broken = f"{project_path}/runs/{create_run('tampered')}"
        wait_for(broken, "failed")
        assert call(broken + "/artifacts")[0] == []
        if replay_path:
            tampered_replay = call(replay_path, 201, method="POST", key="replay-tampered")[0]
            wait_for(f"{project_path}/runs/{tampered_replay['id']}", "failed")
        output = next((workspace / "projects" / project / "runs" / run / "attempts").glob("*/out/merged.csv"))
        output.chmod(0o600)
        output.write_bytes(b"tampered")
        call(path + "/artifacts/merged.csv", 409)

        for replacement in (candidate, binary) if candidate else (binary,):
            stop(process)
            process = start_instance(replacement, address, workspace, env, service_log, call)
            check_routes_and_tools()
            recovered, _ = call(path)
            assert recovered["state"] == "completed" and recovered["last_seq"] == settled["last_seq"]
            assert call(path + "/artifacts/verified.csv")[0] == merged
    finally:
        if process is not None:
            stop(process)


def verify_skills(call, api, project_path, other):
    prefix = api + "/skills"
    grants = api + "/role-models/worker/skills"
    def select(*items):
        call(grants, method="PUT", revision=call(grants)[0]["revision"], data={"skills":[s["id"] for s in items]})
    copy = next(item for item in call(project_path + "/capabilities")[0]["items"] if item["name"] == "copy")
    selected = {"kind": "file", "name": "copy", "version": copy["version"], "sha256": copy["sha256"]}

    def upload_skill(name, requires, extra=None):
        buffer = io.BytesIO()
        with zipfile.ZipFile(buffer, "w", zipfile.ZIP_DEFLATED) as package:
            package.writestr("SKILL.md", f"---\nname: {name}\ndescription: Fixture skill\n---\n")
            package.writestr("aegiss.json", json.dumps({"schema_version": 1, "requires": requires}))
            if extra is not None:
                package.writestr(extra, "example")
        body = buffer.getvalue()
        upload = call(project_path + "/uploads", 201, method="POST", data=body)[0]
        assert upload["sha256"] == hashlib.sha256(body).hexdigest()
        return {"project_id":project_path.split("/")[-1], "input_version": upload["id"]}

    good_input = upload_skill("copy-fixture", [selected])
    good = call(prefix, 201, method="POST", data=good_input, key="skill-good")[0]
    assert good["state"] == "pending_review" and good["dependency_issues"] == []
    assert call(prefix, 201, method="POST", data=good_input, key="skill-good")[0] == good
    assert call(prefix, 201, method="POST", data=good_input, key="skill-good2")[0] == good
    broken_input = upload_skill("broken-fixture", [
        {"kind": "file", "name": "missing"},
        {**selected, "sha256": "0" * 64},
        {"kind": "mcp", "name": "mcp__external__fixture"},
    ], "scripts/sample.txt")
    blocked = call(prefix, 201, method="POST", data=broken_input, key="skill-broken")[0]
    assert blocked["state"] == "blocked" and {issue["reason"] for issue in blocked["dependency_issues"]} == {
        "missing", "version_mismatch", "unapproved"}
    assert call(f"{prefix}/{blocked['id']}")[0] == blocked
    builtin, = call(prefix)[0]["items"][:1]
    assert call(prefix)[0]["items"] == [builtin, good, blocked]
    assert builtin["builtin"] and builtin["manifest"]["name"] == "playwright-cli"
    assert builtin["state"] == "enabled" and builtin["dependency_issues"] == [] and "input_version" not in builtin
    def remove(skill,status,code=None):
        result=call(f"{prefix}/{skill['id']}",status,method="DELETE",revision=skill["review_revision"])[0]
        if code:
            assert result["code"]==code,result
        return result
    remove(builtin,409,"builtin_skill_readonly")
    call(f"{prefix}/{good['id']}",428,method="DELETE")
    removable = call(prefix+"/inline",201,method="POST",data={"name":"remove-me","description":"Temporary","enable":True,"content":"Delete test"})[0]
    remove({**removable,"review_revision":99},412,"revision_changed")
    dep = upload_skill("uses-remove-me", [{"kind":"skill","name":"remove-me","version":removable["manifest"]["version"]}])
    linked = call(prefix,201,method="POST",data=dep,key="reverse-dep")[0]
    assert "uses-remove-me" in remove(removable,409,"skill_required")["reason"]
    remove(linked,204)
    planner = api+"/role-models/planner/skills"
    call(planner,method="PUT",revision=call(planner)[0]["revision"],data={"skills":[removable["id"]]})
    remove(removable,409,"skill_bound")
    call(planner,method="PUT",revision=call(planner)[0]["revision"],data={"skills":[]})
    remove(removable,204)
    call(f"{prefix}/{removable['id']}",404)
    remove(removable,404)
    assert call(prefix)[0]["items"] == [builtin,good,blocked]
    package_path = f"{prefix}/{builtin['id']}/package"
    archive = call(package_path)[0]
    assert hashlib.sha256(archive).hexdigest() == builtin["sha256"]
    with zipfile.ZipFile(io.BytesIO(archive)) as package:
        assert b"playwright-cli snapshot" in package.read("SKILL.md")
        assert len([n for n in package.namelist() if n.startswith("references/")]) == 9
    call(f"{prefix}/{good['id']}/package", 404)
    call(prefix, 404, method="POST", data={**broken_input, "project_id":other}, key="foreign-skill")
    assert call(prefix+"?project_id="+other)[0]["items"][1:] == [good,blocked]
    traversal = upload_skill("traversal", [], "../outside.txt")
    call(prefix, 422, method="POST", data=traversal, key="invalid-package")
    for candidate in (good, blocked):
        call(project_path + "/planner/preview", 422, method="POST", data={
            "goal": "Invoke candidate", "outputs": ["out.txt"],
            "steps": [{"key": "candidate", "operation": candidate["manifest"]["name"], "outputs": ["out.txt"]}],
        })
    def review(candidate, decision, status=200, scope=prefix):
        return call(f"{scope}/{candidate['id']}/review", status, method="POST", revision=candidate["review_revision"],
                    data={"decision": decision, "sha256": candidate["sha256"]})[0]

    source = call(project_path + "/uploads", 201, method="POST", data=b"reviewed file capability\n")[0]["id"]
    plan = {
        "goal": "Use the reviewed file capability",
        "input_versions": [source],
        "outputs": ["reviewed.txt"],
        "steps": [{"key": "copy", "operation": "copy", "inputs": ["input:" + source], "outputs": ["reviewed.txt"]}],
    }
    def pin(item):
        return {"id": item["id"], "sha256": item["sha256"], "review_revision": item["review_revision"]}
    preview = project_path + "/planner/preview"
    example = {"goal": "Write a Playwright test", "outputs": ["steps.txt"], "skill": pin(builtin),
               "steps": [{"key": "test", "operation": "write_text", "outputs": ["steps.txt"], "text": "playwright-cli snapshot"}]}
    assert call(preview, method="POST", data=example)[0][0]["skill"] == pin(builtin)
    select()
    call(preview, 422, method="POST", data=example)
    select(builtin)
    assert call(preview, method="POST", data=example)[0][0]["skill"] == pin(builtin)
    call(preview, 422, method="POST", data={**plan, "skill": pin(builtin)})
    revoked = review(builtin, "revoke")
    call(preview, 422, method="POST", data=example)
    assert call(prefix+"?project_id="+other)[0]["items"][0]["state"] == "revoked"
    restored = review(revoked, "enable")
    assert restored["state"] == "enabled" and restored["review_revision"] > revoked["review_revision"]
    call(preview, 422, method="POST", data=example)
    assert call(preview, method="POST", data={**example, "skill": pin(restored)})[0][0]["skill"] == pin(restored)
    call(preview, 422, method="POST", data={**plan, "skill": pin(good)})
    review(blocked, "enable", 409)
    enabled = review(good, "enable")
    select(restored,enabled)
    assert enabled["state"] == "enabled" and enabled["review_revision"] == good["review_revision"] + 1
    review(good, "enable", 412)
    confirmed = {**plan, "skill": pin(enabled)}
    assert call(preview, 200, method="POST", data=confirmed)[0][0]["skill"] == pin(enabled)
    call(preview, 422, method="POST", data={**confirmed,
        "steps": [{"key": "write", "operation": "write_text", "text": "unreviewed", "outputs": ["reviewed.txt"]}],
    })
    task = call(project_path + "/tasks", 201, method="POST", data=confirmed, key="skill-task")[0]["id"]
    run_path = f"{project_path}/tasks/{task}/runs"
    def run(key, state):
        run_id = call(run_path, 201, method="POST", key=key, data={"task_revision": 1, "mode": "execute"})[0]["id"]
        endpoint = f"{project_path}/runs/{run_id}"
        for _ in range(150):
            result = call(endpoint)[0]
            if result["state"] in ("completed", "blocked", "failed"):
                assert result["state"] == state, result
                return endpoint
            time.sleep(0.05)
        raise AssertionError(result)
    complete = run("skill-enabled", "completed")
    assert call(complete + "/artifacts/reviewed.txt")[0] == b"reviewed file capability\n"
    done = call(complete)[0]
    checkpoint = call(complete + "/checkpoints", 201, method="POST", key="skill-checkpoint", revision=done["revision"])[0]
    item = prefix + "/" + enabled["id"]
    run("same-task", "completed")
    assert call(item)[0]["usage"] == {"calls": 2, "tasks": 1, "browser_calls": 0,
        "agents": [{"agent_key": "worker", "calls": 2, "tasks": 1, "browser_calls": 0}]}, call(item)[0]
    uses = call(item + "/usage")[0]["items"]
    assert len(uses) == 2 and all(u["task_id"] == task and u["agent_key"] == "worker" for u in uses)
    replay_path = f"{complete}/checkpoints/{checkpoint['id']}/replay"
    replay = call(replay_path, 201, method="POST", key="skill-replay")[0]
    for _ in range(150):
        result = call(f"{project_path}/runs/{replay['id']}")[0]
        if result["state"] == "completed":
            break
        time.sleep(0.05)
    assert result["state"] == "completed", result
    assert call(item + "/usage")[0]["items"][0]["run_id"] == replay["id"]
    delegated = {**confirmed, "delegations": [{"key": "section", "goal": "Copy file", "input_versions": [source],
                                              "outputs": ["reviewed.txt"], "steps": plan["steps"]}]}
    del delegated["steps"]
    call(preview, 200, method="POST", data=delegated)
    select(restored)
    call(preview, 422, method="POST", data=delegated)
    call(replay_path, 409, method="POST", key="hidden-checkpoint")
    call(complete + "/forks", 409, method="POST", key="hidden-fork", data={"checkpoint_id": checkpoint["id"]})
    call(preview, 422, method="POST", data=confirmed)
    run("skill-hidden", "blocked")
    assert call(item)[0]["usage"] == {"calls": 3, "tasks": 1, "browser_calls": 0,
        "agents": [{"agent_key": "worker", "calls": 3, "tasks": 1, "browser_calls": 0}]}
    select(restored,enabled)
    delegated_task = call(project_path + "/tasks", 201, method="POST", data=delegated, key="skill-delegated")[0]["id"]
    run_path = f"{project_path}/tasks/{delegated_task}/runs"
    run("skill-team", "completed")
    stats = call(item)[0]["usage"]
    assert stats["calls"] == 4 and stats["tasks"] == 2, stats
    assert [(r["agent_key"], r["calls"], r["tasks"]) for r in stats["agents"]] == [
        ("worker", 4, 2)]
    assert sum(u["task_id"] == delegated_task for u in call(item + "/usage?agent=worker")[0]["items"]) == 1
    run_path = f"{project_path}/tasks/{task}/runs"
    revoked = review(enabled, "revoke")
    assert revoked["state"] == "revoked"
    call(preview, 422, method="POST", data=confirmed)
    call(f"{complete}/checkpoints/{checkpoint['id']}/replay", 409, method="POST", key="revoked-checkpoint")
    run("skill-revoked", "blocked")
    remove(revoked,409,"skill_bound")
    select(restored)
    assert remove(revoked,409,"skill_pinned")["reason"] == task


def verify_credentials(call, api, project_path, other, write_token):
    path = project_path + "/credentials"
    old = "t11-test-value-" + secrets.token_hex(16)
    new = "t11-test-value-" + secrets.token_hex(16)
    spec = {"name": "HTTP fixture", "purpose": "http.bearer", "value": old}
    call(path, 401, method="POST", data=spec, key="create-secret", authenticated=False, token=write_token)
    first, _ = call(path, 201, method="POST", data=spec, key="create-secret")
    assert first["version"] == 1 and "value" not in first
    assert call(path, 201, method="POST", data=spec, key="create-secret")[0] == first
    call(path, 409, method="POST", data={**spec, "value": new}, key="create-secret")
    target = f"{path}/{first['id']}"
    call(f"{api}/projects/{other}/credentials/{first['id']}", 404, method="PUT", data={"value": new}, revision=1)
    rotated, _ = call(target, method="PUT", data={"value": new}, revision=1)
    assert rotated["version"] == 2 and "value" not in rotated
    call(target, 412, method="PUT", data={"value": new}, revision=1)
    revoked, _ = call(target, method="DELETE", revision=2)
    assert revoked["version"] == 3 and revoked["revoked_at"]
    assert call(target, method="DELETE", revision=2)[0] == revoked
    metadata, _ = call(path)
    assert metadata["items"] == [revoked]
    assert all(marker not in json.dumps(metadata) for marker in (old, new))
    assert call(f"{api}/projects/{other}/credentials")[0]["items"] == []
    permanent = target + "/permanent"
    call(permanent, 401, method="DELETE", revision=3, authenticated=False, token=write_token)
    call(permanent, 428, method="DELETE")
    call(permanent, 412, method="DELETE", revision=2)
    call(f"{api}/projects/{other}/credentials/{first['id']}/permanent", 404, method="DELETE", revision=3)
    call(permanent, 204, method="DELETE", revision=3)
    assert call(path)[0]["items"] == []
    replacement, _ = call(path, 201, method="POST", data=spec, key="recreate-secret")
    assert replacement["id"] != first["id"]
    call(f"{path}/{replacement['id']}/permanent", 204, method="DELETE", revision=1)
    assert call(path)[0]["items"] == []


def verify_control_approvals(call, wait_for, api, project_path, other, task, write_token):
    policy_path = project_path + "/control-policy"
    revision = call(policy_path)[0]["revision"]

    def change_policy(effect):
        nonlocal revision
        latest, _ = call(policy_path, method="PUT", revision=revision,
                         data={"pause": "allow", "resume": "allow", "cancel": effect})
        revision = latest["revision"]

    def blocked_run(key):
        task_path = f"{project_path}/tasks/{task['id']}/runs"
        run, _ = call(task_path, 201, method="POST", key=key,
                      data={"task_revision": task["revision"], "mode": "auto"})
        path = f"{project_path}/runs/{run['id']}"
        return path, wait_for(path, "blocked")

    def rest(path, run, key, status, reason="fixture reason"):
        return call(path + "/controls", status, method="POST", revision=run["revision"], key=key,
                    data={"action": "cancel", "reason": reason})[0]

    def mcp(run, key, reason="fixture reason"):
        payload = {"jsonrpc": "2.0", "id": 42, "method": "tools/call", "params": {
            "name": "control_run", "arguments": {"project_id": run["project_id"],
                                                  "run_id": run["id"], "revision": run["revision"],
                                                  "key": key, "action": "cancel", "reason": reason},
        }}
        result = call(api + "/mcp", method="POST", token=write_token, data=payload, authenticated=False)[0]["result"]
        return result["structuredContent"] if result["isError"] else json.loads(result["content"][0]["text"])

    change_policy("deny")
    path, run = blocked_run("t10-deny")
    assert rest(path, run, "deny-http", 403)["code"] == mcp(run, "deny-mcp")["code"] == "control_denied"
    assert call(path)[0]["state"] == "blocked"
    call(policy_path, 422, method="PUT", revision=revision,
         data={"pause":"allow", "resume":"allow", "cancel":"ask"})
    change_policy("allow")
    result = mcp(run, "mcp-allow")
    assert result["state"] == "cancelled" and mcp(run, "mcp-allow") == result
    assert rest(path, run, "mcp-allow", 409)["code"] == "conflict"
    path, run = blocked_run("t10-owner")
    result = rest(path, run, "fresh-allow", 202)
    assert result["state"] == "cancelled" and rest(path, run, "fresh-allow", 202) == result


def start_instance(binary, address, workspace, env, service_log, call):
    with service_log.open("ab") as log:
        process = subprocess.Popen(
            [binary, "-addr", address, "-data", workspace], env=env, stdout=log, stderr=log
        )
    try:
        for _ in range(80):
            if process.poll() is not None:
                break
            try:
                call("/api/health")
                return process
            except urllib.error.URLError:
                time.sleep(0.05)
        raise RuntimeError(service_log.read_text())
    except Exception:
        process.terminate()
        process.wait(timeout=8)
        raise


if __name__ == "__main__":
    main()
