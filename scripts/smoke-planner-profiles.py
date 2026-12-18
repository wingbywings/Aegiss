#!/usr/bin/env python3
"""P11 L4: qualify, roll out, pin and restore planner profiles against synthetic models."""
import argparse
from collections import Counter
from contextlib import ExitStack
from http.server import BaseHTTPRequestHandler
import json
import os
from pathlib import Path
import runpy
import socket
import subprocess
import tempfile

p = runpy.run_path(str(Path(__file__).with_name("smoke-agent-runtime.py")))
Client, wait_for, wait_state, task, start = (p[n] for n in ("Client", "wait_for", "wait_state", "task", "start"))
local_service = runpy.run_path(str(Path(__file__).with_name("smoke-review-research.py")))["local_service"]
calls = Counter()
PREFIX = "/api/v1/projects"
PASSWORD = "profile-fixture-secret"


def planner(model):
    class Endpoint(BaseHTTPRequestHandler):
        def do_POST(self):
            data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            scope = json.loads(data["messages"][-1]["content"])
            p["check_decision_tools"](data,scope)
            goal, outputs = scope["goal"], scope["outputs"]
            guidance = scope.get("project_planning_guidance", "")
            state = scope.get("planning_state", {})
            if state.get("role") == "planner" and not scope.get("worker_state"):
                calls[model, goal] += 1
            if goal.startswith("Copy input:101"):
                plan = [{"key": "copy", "operation": "copy", "inputs": ["input:101"], "outputs": outputs}]
            elif goal.startswith("Join input:102"):
                plan = [{"key": "join", "operation": "concat", "inputs": ["input:102", "input:101"], "outputs": outputs}]
            elif outputs == ["a.txt", "b.txt"]:
                plan = [{"key": name, "operation": "write_text", "outputs": [out], "text": name.upper()}
                        for name, out in zip(("a", "b"), outputs)]
            else:
                text = "OK-27\n" if model == "qualified" and guidance == "Honor exact delimiters" else f"{model}: {goal}"
                plan = [{"key": "render", "operation": "write_text", "outputs": outputs, "text": text}]
            if guidance == "break output":
                plan = []
            if scope.get("worker_state"):
                plan = {"execute": True, "summary": "approve verified proposal"}
            elif state.get("role") == "planner":
                plan = {"workers": [{"key": "produce", "goal": goal, "outputs": outputs}]}
            reply = {"id": "trial", "model": model, "choices": [{"index": 0, "finish_reason": "stop",
                "message": {"content": json.dumps(plan), "role": "assistant"}}],
                "usage": {"prompt_tokens": 22, "completion_tokens": 34, "total_tokens": 56}}
            if data.get("stream"):
                reply["object"] = "chat.completion.chunk"
                choice = reply["choices"][0]
                choice["delta"] = choice.pop("message")
                body = f"data: {json.dumps(reply)}\n\ndata: [DONE]\n\n".encode()
            else:
                body = json.dumps(reply).encode()
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream" if data.get("stream") else "application/json")
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass
    return Endpoint


def exercise(client, dsn):
    project = PREFIX + "/" + client.post(PREFIX, {"name": "Planner L4 audit"})["id"]
    other = PREFIX + "/" + client.post(PREFIX, {"name": "Unrelated project"})["id"]
    path = project + "/planner-profiles"
    status_path = path + "/rollout"
    assert client.request(status_path)["epoch"] == 1
    trial = client.post(path, {"label": "Exact file plans", "guidance": "Honor exact delimiters",
                               "preferred_model": "qualified", "workflow": "serial"})
    assert client.post(path + "/" + trial["id"] + "/checks", {}, 200)["state"] == "qualified"
    checks = path + "/" + trial["id"] + "/checks"
    evidence = client.items(checks)[0]
    assert evidence["report"]["baseline_microusd"] > 0
    assert len(evidence["report"]["cases"]) == 4 and all(x["candidate_passed"] for x in evidence["report"]["cases"])
    fixture = {"action": "activate", "check_id": evidence["id"], "check_sha256": evidence["sha256"], "rollout": 50}
    client.post(status_path, {**fixture, "check_sha256": "0" * 64}, 409, revision=1)
    client.post(other + "/planner-profiles/rollout", fixture, 404, revision=1)
    client.post(status_path, fixture, 428)
    before = start(client, project, task(client, project, "Default before approval", ["note.txt"]))
    wait_state(client, before, "completed")
    assert calls["baseline", "Default before approval"] == 1
    assert client.request(before + "/planner-profile")["epoch"] == 1
    regressed = client.post(path, {"label": "Regression", "guidance": "break output", "preferred_model": "qualified"})
    bad = client.post(path + "/" + regressed["id"] + "/checks", {}, 200)
    assert bad["state"] == "rejected"
    client.post(status_path, {**fixture, "check_id": bad["id"], "check_sha256": bad["sha256"]}, 409, revision=1)
    assert client.post(status_path, fixture, 200, revision=1)["rollout"] == 50
    client.post(status_path, fixture, 412, revision=1)
    serial = start(client, project, task(client, project, "parallel data test", ["a.txt", "b.txt"]))
    wait_state(client, serial, "completed")
    assert client.request(serial + "/planner-profile")["profile_id"] == trial["id"]
    assert client.request(serial + "/plan")[1]["after"] == ["a"]
    subprocess.run(["psql", dsn, "-XqAt", "-v", "ON_ERROR_STOP=1", "-c",
                    "SELECT setval(pg_get_serial_sequence('public.runs', 'id'), 49)"],
                   check=True, capture_output=True)
    outside = start(client, project, task(client, project, "Outside the rollout", ["note.txt"]))
    wait_state(client, outside, "completed")
    assert not client.request(outside + "/planner-profile").get("profile_id")
    assert calls["baseline", "Outside the rollout"] == 1
    client.post(status_path, {**fixture, "rollout": 100}, 200, revision=2)
    assert calls["baseline", "parallel data test"] == 1
    assert calls["qualified", "parallel data test"] == 0
    role = client.request("/api/v1/role-models", 200, "PATCH", {"items": [{"key": "planner", "version": 1, "model": "baseline", "model_locked": True}]})["items"][0]
    assert role["model_locked"]
    fixed = start(client, project, task(client, project, "Locked model precedence", ["note.txt"], planner_role=role["key"]))
    wait_state(client, fixed, "completed")
    assert calls["baseline", "Locked model precedence"] == 1
    client.post(status_path, {"action": "rollback"}, 200, revision=3)
    restored = start(client, project, task(client, project, "Route after rollback", ["note.txt"]))
    wait_state(client, restored, "completed")
    assert calls["baseline", "Route after rollback"] == 1
    assert client.request(serial + "/planner-profile")["profile_id"] == trial["id"]
    print("T27 L4 passed: sealed paired examples, failed-check gate, project isolation, exact evidence approval, serial rollout, model lock and rollback", flush=True)


def run(binary, dsn):
    with ExitStack() as stack:
        baseline = stack.enter_context(local_service(planner("baseline")))
        qualified = stack.enter_context(local_service(planner("qualified")))
        with socket.socket() as port:
            port.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{port.getsockname()[1]}"
        directory = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="aegiss-l4-")))
        env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
        env.update(AEGISS_PG_DSN=dsn)
        env["OPENAI_API_KEY"] = "fixture"
        for name, model, endpoint in (("AEGISS_LLM", "baseline", baseline), ("AEGISS_LLM_FALLBACK", "qualified", qualified)):
            env.update({name + "_PROVIDER": "openai", name + "_BASE_URL": endpoint + "/v1", name + "_MODEL": model,
                        name + "_API_KEY": "fixture", name + "_INPUT_MICROS": "2", name + "_OUTPUT_MICROS": "3"})
        with (directory / "service.log").open("w+") as log:
            process = subprocess.Popen([binary.resolve(), "-addr", address, "-data", directory / "data"], env=env, stdout=log, stderr=log)
            try:
                client = Client("http://" + address)
                def ready():
                    if process.poll() is not None:
                        log.seek(0)
                        raise RuntimeError(log.read())
                    try:
                        return client.request("/api/health")
                    except OSError:
                        return None
                wait_for(ready, "L4 instance did not start")
                client.post("/api/v1/setup", {"password": PASSWORD})
                client.post("/api/v1/sessions", {"password": PASSWORD})
                exercise(client, dsn)
            finally:
                process.terminate()
                process.wait(8)


if __name__ == "__main__":
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument("binary", type=Path)
    run(args.parse_args().binary, os.environ["AEGISS_HTTP_TEST_DSN"])
