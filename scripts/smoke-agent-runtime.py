#!/usr/bin/env python3
"""Exercise P06 T15–T17 with PostgreSQL and two local model endpoints."""
import argparse
import collections
import concurrent.futures
import contextlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import runpy
import secrets
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

client_module = runpy.run_path(str(Path(__file__).with_name("smoke-project-workbench.py")))
Client = client_module["Client"]
PASSWORD = "aegiss-p06-" + secrets.token_hex(10)
TOKEN = secrets.token_hex(32)
BASE = "/api/v1"
PROJECTS = BASE + "/projects"


def check_decision_tools(request,scope):
    state = scope.get("planning_state")
    tools = [t["function"] for t in request.get("tools", [])]
    names = {t["name"] for t in tools}
    files = {"copy", "write_text", "concat", "merge_csv", "normalize_orders", "market_report", "market_settlement"}
    if scope.get("messages"):
        assert names <= {"read_files","read_session"}
        return
    if scope.get("stage"):
        assert names == ({"extract_source"} if scope["stage"]=="extract" else {"compare_sources"})
        return
    if scope.get("evidence"):
        assert names == {"review_evidence"}
        return
    if state and state["role"] == "planner":
        assert not names.intersection(files | {"submit_steps", "playwright_cli", "read_public", "use_skill"})
        for tool in tools:
            if tool["name"] == "execute_plan":
                assert "steps" not in tool["parameters"]["properties"]
    if scope.get("worker_state"):
        assert "add_intent" in names
        assert "prove_goal" not in names
        return
    if not state or (state.get("trigger") == "delegation" and "request_input" not in names):
        assert not names or names == files | {"submit_steps"}
        return
    if scope.get("goal_review"):
        assert [t["name"] for t in tools] == ["prove_goal"]
        return
    expected = {"request_input", "submit_steps"}
    if "playwright_cli" in names:
        schema = next(t for t in tools if t["name"] == "playwright_cli")["parameters"]
        assert "browser" in schema["required"]
        expected.add("playwright_cli")
    if state["role"] == "planner":
        expected.add("add_intent")
        assert state["intent_only"]
        if "search_project" in names:
            assert not scope.get("research_context", {}).get("searched")
            expected.add("search_project")
        expected.remove("submit_steps")
    if scope.get("allow_model_read") and not scope.get("read_results") and (scope.get("input_versions") or scope.get("verified_artifacts")):
        expected.add("read_files")
    if "submit_steps" in expected: expected.update(files)
    assert {t["name"] for t in tools} == expected and len(tools)==len(expected)
    assert all(t["parameters"]["additionalProperties"] is False for t in tools)


class Models:
    def __init__(self):
        self.lock = threading.Lock()
        self.counts = collections.Counter()
        self.release = threading.Event()
        self.called = threading.Event()

    def count(self, prefix=None):
        with self.lock:
            return sum(amount for (_, goal), amount in self.counts.items() if prefix is None or goal.startswith(prefix))

    @contextlib.contextmanager
    def serve(self, model):
        fixtures = self

        class Fake(BaseHTTPRequestHandler):
            def do_POST(self):
                request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                assert self.path.endswith("/chat/completions")
                scope = json.loads(request["messages"][-1]["content"])
                check_decision_tools(request,scope)
                goal = scope["goal"]
                with fixtures.lock:
                    fixtures.counts[model, goal] += 1
                    count = fixtures.counts[model, goal]
                if (goal == "transient-switch" and model == "primary" and scope["planning_state"]["trigger"] == "start" or
                        goal == "transient-once" and count == 1 or
                        goal == "transient-twice" and count <= 2 or goal == "transient-always"):
                    # A temporary upstream overload reaches the intent layer without
                    # waiting for the fixed 120s deadline (tested with Go synctest).
                    self.send_error(529, "Overloaded")
                    return
                if goal == "transient-partial" and count == 1:
                    assert not request.get("stream")
                    self.send_response(200)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", "100")
                    self.end_headers()
                    self.wfile.write(b'{"choices":[')
                    self.close_connection = True
                    return
                if goal.startswith("parallel-child") and not fixtures.release.is_set():
                    fixtures.called.set()
                    fixtures.release.wait(3)
                steps = [] if goal == "stagnant" and "known result" not in scope.get("owner_hints", []) else [
                    {"key": goal, "operation": "write_text", "outputs": [scope["outputs"][0]], "text": goal},
                ]
                if scope.get("worker_state"):
                    steps = {"execute": True, "summary": "approve verified proposal"}
                elif steps and scope["planning_state"]["role"] == "planner":
                    assignment = "stagnant-resolved" if goal == "stagnant" else goal
                    steps = {"workers": [{"key": "produce", "goal": assignment, "outputs": scope["outputs"]}]}
                usage = {"prompt_tokens": 1500, "completion_tokens": 3500, "total_tokens": 5000} if goal.startswith("parallel-child") else {
                    "prompt_tokens": 18, "completion_tokens": 12, "total_tokens": 30,
                }
                response = {"id": goal, "object": "chat.completion", "model": model, "usage": usage,
                            "choices": [{"index": 0, "message": {"role": "assistant", "content": json.dumps(steps)}, "finish_reason": "stop"}]}
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                try:
                    self.wfile.write(json.dumps(response).encode())
                except BrokenPipeError:
                    pass

            def log_message(self, *_):
                pass

        server = ThreadingHTTPServer(("127.0.0.1", 0), Fake)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}/v1"
        finally:
            server.shutdown()
            server.server_close()
            thread.join()


def wait_for(predicate, message, timeout=15):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        result = predicate()
        if result:
            return result
        time.sleep(.08)
    raise AssertionError(message)


def use_nonstreaming_fixtures(client):
    # These fixtures serve complete JSON documents, not SSE.
    for profile in client.items(BASE + "/llm/profiles"):
        if profile.get("instance_model_id"):
            edit = {key: profile[key] for key in ("id", "name", "instance_model_id")}
            edit["streaming"] = False
            client.request(BASE + "/settings", 200, "PATCH", {
                "revision": client.request(BASE + "/settings")["revision"], "changes": {}, "linked_model": edit,
            })


def wait_state(client, run, state, timeout=15):
    current = None

    def get():
        nonlocal current
        current = client.request(run)
        return current if current["state"] == state else None

    try:
        return wait_for(get, f"run did not become {state}: {run}", timeout)
    except AssertionError as error:
        raise AssertionError(current, client.request(run + "/model-calls")) from error


def write_step(key, out, text="fixture"):
    return {"key": key, "operation": "write_text", "outputs": [out], "text": text}


def task(client, project, goal, outputs, **fields):
    # These routing and concurrency fixtures explicitly require output readability.
    if not fields.get("steps") and not fields.get("evaluation") and "criteria" not in fields:
        fields["criteria"] = [{"key": "delivery", "kind": "assertion", "validator": "files.readable", "required": True}]
    return client.post(project + "/tasks", {"goal": goal, "outputs": outputs, **fields})


def start(client, project, item, mode="auto"):
    queued = client.post(project + "/tasks/" + item["id"] + "/runs", {"task_revision": item["revision"], "mode": mode})
    return project + "/runs/" + queued["id"]


def control(client, run, action):
    current = client.request(run)
    return client.post(run + "/controls", {"action": action, "reason": "P06 acceptance"}, 202, revision=current["revision"])


def t15(client, project, foreign):
    role = client.post(project + "/roles", {"key": "research", "kind": "subplanner", "label": "Research assistant"})
    definition = {
        "steps": [{"key": "join", "operation": "concat", "inputs": ["artifact:left.txt", "artifact:right.txt"], "outputs": ["joined.txt"]}],
        "delegations": [
            {"key": "left", "goal": "Collect left", "role": "research", "outputs": ["left.txt"], "children": [
                {"key": "leaf", "goal": "Write left", "outputs": ["left.txt"], "steps": [write_step("left-worker", "left.txt", "left")]},
            ]},
            {"key": "right", "goal": "Write right", "outputs": ["right.txt"], "steps": [write_step("right-worker", "right.txt", "right")]},
        ],
    }
    root = {"goal": "Assemble two project documents", "outputs": ["joined.txt"], **definition}
    preview = client.post(project + "/planner/preview", root, 200)
    assert "join" in [step["key"] for step in preview]
    invalid = json.loads(json.dumps(root))
    invalid["delegations"][0]["children"][0]["children"] = [{"key": "deeper", "goal": "Too deep", "outputs": ["left.txt"]}]
    client.post(project + "/tasks", invalid, 422)
    invalid = json.loads(json.dumps(root))
    invalid["delegations"][0]["children"][0]["input_versions"] = ["900001"]
    client.post(project + "/tasks", invalid, 422)
    item = task(client, project, root["goal"], root["outputs"], **definition)
    run = start(client, project, item)
    wait_state(client, run, "completed")
    assert client.request(run + "/artifacts/joined.txt", raw=True) == b"leftright"
    agents = client.items(run + "/agents")
    roots = [row for row in agents if row["path"] == "planner"]
    assert len(roots) == 1 and roots[0]["state"] == "completed"
    assert max(row["depth"] for row in agents) == 2
    research = next(row for row in agents if row["role"]["key"] == role["key"])
    assert research["role"]["version"] == 1 and research["parent_id"] == roots[0]["id"]
    assigned = [t for t in client.request(run + "/activity")["trace"] if t["kind"] == "subgoal.assigned"]
    assert len(assigned) == 6
    assert sorted(t["ref"] for t in assigned if "@" not in t["ref"]) == ["planner/left", "planner/left/leaf", "planner/right"]
    assert all(t["ref"] == next(s["path"] for s in agents if s["id"] == t["session"]) for t in assigned)
    graph = client.request(run + "/graph")
    assert len(graph["proposals"]) == 6 and all(p["state"] == "committed" for p in graph["proposals"])
    join = next(step for step in graph["steps"] if step["key"] == "join")
    assert join["after"] == ["left-worker", "right-worker"]
    workers = [row["id"] for row in agents if row["role"]["kind"] == "worker" and row.get("attempt_id")]
    assert len(workers) == 3
    trace = client.items(run + "/trace?exclude_session=" + workers[0] + "&q=attempt.succeeded")
    assert {row["session_id"] for row in trace} == set(workers[1:])
    inbox = run + f"/agents/{research['id']}/messages"
    assert any(row["body"] == "Proposal ready." for row in client.items(inbox))
    body = {"body": "Record only the assigned inputs", "ttl_seconds": 600}
    with concurrent.futures.ThreadPoolExecutor(4) as executor:
        items = list(executor.map(lambda _: client.post(inbox, body, key="same-message"), range(4)))
    assert len({msg["id"] for msg in items}) == 1
    client.post(inbox, {**body, "ttl_seconds": 700}, 409, key="same-message")
    ack = client.post(inbox + "/" + items[0]["id"] + "/ack", {}, 200)
    assert ack["acknowledged_at"]
    client.request(foreign + "/runs/" + run.rsplit("/", 1)[1] + "/agents", 404)
    updated = client.request(project + "/roles", 200, "PUT", {"key": "research", "kind": "subplanner", "label": "Revised research assistant"}, revision=1)
    assert updated["version"] == 2
    second = start(client, project, item)
    wait_state(client, second, "completed")
    next_role = next(row for row in client.items(second + "/agents") if row["role"]["key"] == role["key"])
    assert next_role["role"]["version"] == 2 and next_role["id"] != research["id"]
    assert not any(msg["body"] == body["body"] for msg in client.items(second + f"/agents/{next_role['id']}/messages"))
    print("T15 nested proposals, one root dispatch, dependency release, trace exclusion, message deduplication, and session isolation passed.", flush=True)


def webhook(client, project, key, version="v1", token=TOKEN, expected=201):
    id = project.rsplit("/", 1)[1]
    request = urllib.request.Request(client.base + BASE + f"/webhooks/projects/{id}",
                                     json.dumps({"source": "release-feed", "event_id": key, "version": version}).encode(),
                                     {"Content-Type": "application/json", "Authorization": "Bearer " + token}, method="POST")
    try:
        response = urllib.request.urlopen(request, timeout=5)
    except urllib.error.HTTPError as error:
        response = error
    with response:
        result = json.loads(response.read())
        assert response.status == expected, result
        return result


def t16(client, models, project, foreign, restart):
    definition = task(client, project, "Collect release feed", ["release.txt"], steps=[write_step("release", "release.txt")])
    task_id = definition["id"]
    base = project + "/objectives"
    config = {"name": "Release feed", "task_id": task_id, "task_revision": 1, "kind": "event",
              "event_kind": "webhook", "event_source": "release-feed"}
    item = client.post(base, config)
    url = base + "/" + item["id"]
    paused = client.request(url, 200, "PATCH", {"state": "paused"}, revision=item["revision"])
    old_calls = models.count()
    result = webhook(client, project, "release-42")
    assert result == webhook(client, project, "release-42")
    webhook(client, project, "release-42", version="modified", expected=409)
    webhook(client, foreign, "release-42", expected=401)
    webhook(client, project, "missing-token", token="not-the-token", expected=401)
    restart()
    assert client.request(url)["objective"]["state"] == "paused"
    time.sleep(.35)
    assert client.items(project + f"/tasks/{task_id}/runs") == [] and models.count() == old_calls
    client.request(url, 200, "PATCH", {"state": "active"}, revision=paused["revision"])
    queued = wait_for(lambda: client.items(project + f"/tasks/{task_id}/runs"), "objective never fired")
    assert len(queued) == 1
    wait_state(client, project + "/runs/" + queued[0]["id"], "completed")
    assert webhook(client, project, "release-42") == result
    time.sleep(.35)
    assert len(client.items(project + f"/tasks/{task_id}/runs")) == 1
    fires = client.request(url)["fires"]
    assert len(fires) == 1 and fires[0]["state"] == "queued" and fires[0]["event_id"] == result["id"]
    assert models.count() == old_calls
    schedule = {"timezone": "Asia/Shanghai", "at": "03:15", "window_minutes": 30, "misfire": "latest"}
    timer = client.post(base, {"name": "Shanghai daily", "task_id": task_id, "task_revision": 1, "kind": "schedule", "schedule": schedule})
    from datetime import datetime
    from zoneinfo import ZoneInfo
    local = datetime.fromisoformat(timer["next_due"]).astimezone(ZoneInfo(schedule["timezone"]))
    assert (local.hour, local.minute) == (3, 15)
    print("T16 authenticated Webhook isolation, replay, manual pause across restart, and Shanghai civil time passed.", flush=True)


def t17(client, models, project, restart):
    for goal, state, attempts in [
        ("transient-once", "completed", 2), ("transient-partial", "completed", 2),
        ("transient-twice", "completed", 3), ("transient-always", "waiting", 3),
    ]:
        item = task(client, project, goal, [goal + ".txt"], options={"chain": ["primary"]})
        run = start(client, project, item)
        wait_state(client, run, state)
        receipt = client.request(run + "/model-calls")
        calls = receipt["items"]
        assert models.count(goal) == len(calls) == len({c["id"] for c in calls}) == attempts + (2 if state == "completed" else 0), receipt
        assert all(c["model"] == "primary" for c in calls)
        failures = calls[:attempts - 1] if state == "completed" else calls
        assert all(c["state"] == "unknown" and c["reason"] == "model_transient" for c in failures)
        if state == "completed":
            assert all(c["state"] == "settled" for c in calls[attempts-1:])
            assert client.request(run + "/artifacts/" + goal + ".txt", raw=True) == goal.encode()
        else:
            assert receipt["wait"]["reason"] == "model_transient" and not receipt["wait"].get("needs_input")
            assert not client.request(run).get("reply_resumes")
    print("Single-model overload recovery, partial response interruption and three-attempt limit passed.", flush=True)

    # The three consecutive failures above have opened the primary breaker.
    primary = next(p for p in client.items(BASE + "/llm/profiles") if p["name"] == "primary")
    client.post(BASE + f"/llm/health/{primary['id']}/reset", {}, expected=200)
    switch = task(client, project, "transient-switch", ["transient-switch.txt"])
    run = start(client, project, switch)
    wait_state(client, run, "completed")
    calls = client.items(run + "/model-calls")
    assert len(calls) == 4 and all(x["state"] == "settled" for x in calls[2:]), calls
    assert [(x["model"], x["state"]) for x in calls[:2]] == [("primary", "unknown"), ("fallback", "settled")], calls
    assert calls[0]["reason"] == "model_transient"
    assert "reserved_micros" not in calls[0]
    client.request(project + "/budgets",404,raw=True)
    pair = task(client, project, "Concurrent pair", ["parallel-joined.txt"],
                criteria=[{"key": "joined", "kind": "assertion", "validator": "text.equals", "required": True,
                           "output": "parallel-joined.txt", "expected": "parallel-child-aparallel-child-b"}],
                steps=[{"key": "parallel-join", "operation": "concat", "inputs": ["artifact:parallel-a.txt", "artifact:parallel-b.txt"], "outputs": ["parallel-joined.txt"]}],
                delegations=[{"key": "parallel-a", "goal": "parallel-child-a", "outputs": ["parallel-a.txt"]},
                             {"key": "parallel-b", "goal": "parallel-child-b", "outputs": ["parallel-b.txt"]}])
    funded = start(client, project, pair)
    assert models.called.wait(5)
    wait_for(lambda: models.count("parallel-child") == 2, "expected both independent calls")
    models.release.set()
    wait_state(client, funded, "completed")
    restart()
    assert client.request(funded)["state"] == "completed" and models.count("parallel-child") == 2
    assert len(client.items(funded + "/model-calls")) == 2
    assert client.request(funded + "/artifacts/parallel-joined.txt", raw=True) == b"parallel-child-aparallel-child-b"

    stalled = start(client, project, task(client, project, "stagnant", ["repair.txt"]))
    wait_state(client, stalled, "waiting")
    receipt = client.request(stalled + "/model-calls")
    assert receipt["wait"]["kind"] == "stalled" and len(receipt["items"]) == 2
    time.sleep(.3)
    assert models.count("stagnant") == 2
    root = next(row for row in client.items(stalled + "/agents") if row["path"] == "planner")
    client.post(stalled + f"/agents/{root['id']}/messages", {"body": "known result"}, key="new-evidence")
    control(client, stalled, "resume")
    wait_state(client, stalled, "completed")
    assert models.count("stagnant") == 5
    print("T17 model error fallback, bounded stall, unmetered concurrent calls, restart, and exact unfinished-work resumption passed.", flush=True)


def run_suite(binary, dsn, root, browser):
    models = Models()
    with models.serve("primary") as primary, models.serve("fallback") as fallback, socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
        listener.close()
        env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
        env.update(AEGISS_PG_DSN=dsn, AEGISS_WEBHOOK_PROJECT="1", AEGISS_WEBHOOK_TOKEN=TOKEN,
                   AEGISS_LLM_PROVIDER="openai", OPENAI_API_KEY="test-key", AEGISS_LLM_BASE_URL=primary, AEGISS_LLM_MODEL="primary",
                   AEGISS_LLM_FALLBACK_PROVIDER="openai", AEGISS_LLM_FALLBACK_API_KEY="test-key",
                   AEGISS_LLM_FALLBACK_BASE_URL=fallback, AEGISS_LLM_FALLBACK_MODEL="fallback",
                   AEGISS_LLM_INPUT_MICROS="1", AEGISS_LLM_OUTPUT_MICROS="1",
                   AEGISS_LLM_FALLBACK_INPUT_MICROS="1", AEGISS_LLM_FALLBACK_OUTPUT_MICROS="1")
        client = Client("http://" + address)
        service = None
        log = root / "service.log"

        def launch():
            nonlocal service
            if service:
                service.terminate()
                service.wait(8)
            with log.open("ab") as stream:
                service = subprocess.Popen([binary, "-addr", address, "-data", root / "workspace"], env=env, stdout=stream, stderr=stream)

            def ready():
                if service.poll() is not None:
                    raise RuntimeError(log.read_text())
                try:
                    return client.request("/api/health")
                except (ConnectionError, urllib.error.URLError, http.client.HTTPException):
                    return None

            wait_for(ready, "instance did not initialize")

        try:
            launch()
            client.post(BASE + "/setup", {"password": PASSWORD})
            client.post(BASE + "/sessions", {"password": PASSWORD})
            project = PROJECTS + "/" + client.post(PROJECTS, {"name": "P06 Workbench"})["id"]
            foreign = PROJECTS + "/" + client.post(PROJECTS, {"name": "Other agents"})["id"]
            use_nonstreaming_fixtures(client)
            t15(client, project, foreign)
            t16(client, models, project, foreign, launch)
            t17(client, models, project, launch)
            if browser:
                browser_env = dict(os.environ, AEGISS_P06_BROWSER=json.dumps({
                    "base": client.base, "password": PASSWORD, "project": project.rsplit("/", 1)[1],
                }))
                subprocess.run(["node", browser], env=browser_env, check=True)
        except Exception:
            print(log.read_text(), flush=True)
            raise
        finally:
            if service and service.poll() is None:
                service.terminate()
                service.wait(8)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--browser", type=Path)
    args = parser.parse_args()
    dsn = os.environ.get("AEGISS_HTTP_TEST_DSN")
    if not dsn:
        parser.error("provide a fresh PostgreSQL database in AEGISS_HTTP_TEST_DSN")
    with tempfile.TemporaryDirectory(prefix="aegiss-p06-") as root:
        run_suite(args.binary.resolve(), dsn, Path(root), args.browser)
