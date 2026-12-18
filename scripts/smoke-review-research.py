#!/usr/bin/env python3
"""Run T18–T20 with disposable PostgreSQL and a local model fixture."""
import argparse
import collections
from contextlib import contextmanager, ExitStack
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import math
import os
from pathlib import Path
import runpy
import secrets
import socket
import ssl
import subprocess
import tempfile
import threading

p06 = runpy.run_path(str(Path(__file__).with_name("smoke-agent-runtime.py")))
Client, wait_for, wait_state = (p06[key] for key in ("Client", "wait_for", "wait_state"))
task, start, write_step, control = (p06[key] for key in ("task", "start", "write_step", "control"))
PASSWORD = "aegiss-p07-" + secrets.token_hex(8)


@contextmanager
def local_service(handler, tls_paths=None):
    server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
    if tls_paths:
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(*tls_paths)
        server.socket = context.wrap_socket(server.socket, server_side=True)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"{'https' if tls_paths else 'http'}://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


class JudgeFixture:
    def __init__(self, name):
        self.name = name
        self.calls = collections.Counter()

    def handler(self):
        fixture = self

        class Judge(BaseHTTPRequestHandler):
            def do_POST(self):
                req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                assert self.path.endswith("/chat/completions") and [t["function"]["name"] for t in req["tools"]] == ["review_evidence"]
                scope = json.loads(req["messages"][-1]["content"])
                evidence = scope["evidence"]
                assert evidence["checks"] and all(item["passed"] for item in evidence["checks"])
                reason = "The content supports the specified goal."
                result = "pass"
                if any("disputed" in item["text"] for item in scope["artifact_excerpts"]):
                    reason = "The cited deliverable still lacks agreement."
                    result = "fail"
                verdict = {"decision": result, "cites": [evidence["artifacts"][0]["id"]], "reason": reason}
                generation = (evidence["run_id"], evidence["generation"])
                fixture.calls[generation] += 1
                stream = req.get("stream", False)
                choice = {"index": 0, "finish_reason": "stop",
                          "delta" if stream else "message": {"role": "assistant", "content": json.dumps(verdict)}}
                body = json.dumps({"id": "local-judge", "model": fixture.name, "choices": [choice],
                                   "object": "chat.completion.chunk" if stream else "chat.completion"}).encode()
                if stream:
                    body = b"data: " + body + b"\n\ndata: [DONE]\n\n"
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream" if stream else "application/json")
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):
                pass

        return Judge


def review(client, run, record, action, *, body=None, status=200, key=None):
    current = client.request(run)
    payload = {"evidence_sha256": record["sha256"], "action": action, "note": "Owner fixture decision"}
    if body:
        payload.update(body)
    return client.post(run + "/reviews", payload, status, revision=current["revision"], key=key)


def t18(client, project, workspace, models):
    target = task(client, project, "Deliver evidence-backed result", ["result.txt"],
                  steps=[write_step("produce", "result.txt", "disputed candidate")],
                  evaluation={"judge": True})
    run = start(client, project, target)
    wait_state(client, run, "awaiting_input")
    first = client.items(run + "/reviews")[0]
    assert first["program_passed"] and not first["judges_passed"]
    assert {item["decision"] for item in first["verdicts"]} == {"fail"}
    review(client, run, first, "accept", status=422)
    review(client, run, first, "rework", body={"step": "produce", "text": "verified new evidence"})
    wait_state(client, run, "completed")
    packages = client.items(run + "/reviews")
    latest = packages[0]
    assert latest["sha256"] != first["sha256"] and packages[1]["review"] == "rework"
    assert latest["program_passed"] and latest["judges_passed"]
    assert client.request(run + f"/reviews/{first['id']}/artifacts/result.txt", raw=True) == b"disputed candidate"
    review(client, run, first, "rework", status=409, key="already-finished")
    review(client, run, latest, "accept", status=422)
    assert client.request(run + "/artifacts/result.txt", raw=True) == b"verified new evidence"

    plain = task(client, project, "Verify stored digest", ["plain.txt"],
                 steps=[write_step("plain", "plain.txt", "valid file")])
    rejected = start(client, project, plain)
    wait_state(client, rejected, "completed")
    record = client.items(rejected + "/reviews")[0]
    ref = record["evidence"]["artifacts"][0]
    disk = workspace / "projects" / project.rsplit("/", 1)[1] / "runs" / rejected.rsplit("/", 1)[1] / "attempts" / ref["attempt_id"] / "out/plain.txt"
    disk.chmod(0o600)
    disk.write_bytes(b"stale artefact")
    disk.chmod(0o400)
    client.request(rejected + f"/reviews/{record['id']}/artifacts/plain.txt",409,raw=True)
    assert len(models[0].calls) == 2 and len(models) == 1
    print("T18 planner failure, automatic completion after rework and tamper detection passed.", flush=True)
    return run


def t19(client, foreign, other, project):
    # A branch with a failed required check remains actionable for takeover.
    parent = start(client, project, task(client, project, "Branch needing evidence", ["result.txt"],
                   steps=[write_step("produce", "result.txt", "disputed branch")], evaluation={"judge": True}))
    wait_state(client, parent, "awaiting_input")
    parent_before = client.request(parent)
    checkpoint = client.post(parent + "/checkpoints", {}, revision=parent_before["revision"], key="capture")
    branch = client.post(parent + "/forks", {"checkpoint_id": checkpoint["id"]}, key="branch")
    assert client.post(parent + "/forks", {"checkpoint_id": checkpoint["id"]}, key="branch")["id"] == branch["id"]
    branch_path = project + "/runs/" + branch["id"]
    wait_state(client, branch_path, "awaiting_input")
    graph = client.request(branch_path + "/graph")
    assert graph["fork"]["parent_run_id"] == parent_before["id"] and graph["fork"]["inherited_steps"] == 1
    assert graph["artifacts"][0]["source_run_id"] == parent_before["id"]
    sessions = client.items(branch_path + "/agents")
    assert [(a["role"]["kind"], a["path"]) for a in sessions] == [("planner", "planner/proof")], sessions
    assert {a["id"] for a in sessions}.isdisjoint(a["id"] for a in client.items(parent + "/agents"))
    assert client.request(branch_path + "/artifacts/result.txt", raw=True) == b"disputed branch"
    assert client.request(parent)["state"] == parent_before["state"]
    client.post(foreign + "/runs/" + branch["id"] + "/forks", {"checkpoint_id": checkpoint["id"]}, 404)

    paused = control(client, branch_path, "pause")
    lease = client.post(branch_path + "/takeover", {"reason": "Manual review"}, revision=paused["revision"], key="lease")
    assert lease["mine"] and not other.request(branch_path + "/takeover")["lease"]["mine"]
    leased = client.request(branch_path)
    other.post(branch_path + "/takeover", {"reason": "Second session"}, 409, revision=leased["revision"])
    other.post(branch_path + "/takeover/" + lease["id"] + "/inputs", {"text": "Reject other holder"}, 403)
    other.post(branch_path + "/controls", {"action": "resume"}, 409, revision=leased["revision"])
    client.post(branch_path + "/takeover/" + lease["id"] + "/inputs", {"text": "Manual follow-up"}, 204)
    assert client.request(branch_path)["state"] == "paused"
    assert client.request(branch_path + "/takeover")["inputs"][0]["text"] == "Manual follow-up"
    client.request(branch_path + "/takeover/" + lease["id"], 204, "DELETE")
    control(client, branch_path, "resume")
    wait_state(client, branch_path, "awaiting_input")

    one = client.request(branch_path + "/timeline")
    tail = client.request(branch_path + "/timeline?after=" + str(one["after"]))
    assert not tail["items"] and len({item["seq"] for item in one["items"]}) == len(one["items"])
    assert {"run.taken_over", "run.takeover_input", "run.takeover_released"} <= {item["kind"] for item in one["items"]}
    assert client.request(branch_path + "/timeline?after=999999", 400)["code"] == "invalid_event_cursor"
    all_items = client.items(project + "/inbox")
    notice = next(item for item in all_items if item["run_id"] == branch["id"] and item["kind"] == "run.review_needed")
    path = project + "/inbox/" + notice["id"] + "/read"
    assert client.post(path, {}, 200)["read_at"] == client.post(path, {}, 200)["read_at"]
    assert client.request(branch_path)["state"] == "awaiting_input"
    assert not any(item["id"] == notice["id"] for item in client.items(project + "/inbox?unread=1"))
    print("T19 checkpoint branch, inherited artifact, exclusive takeover, inbox and timeline watermarks passed.", flush=True)
    upload = client.post(project + "/uploads", b"documentary evidence", name="three-graphs.txt")
    note = client.post(project + "/memory/notes", {"title": "Project evidence anchor", "text": "Evidence linked to the root plan"})
    linked = task(client, project, "Connect the three graphs", ["linked.txt"], input_versions=[upload["id"]],
                  context_entities=[note["id"]], steps=[{"key": "linked-copy", "operation": "copy",
                  "inputs": ["input:" + upload["id"]], "outputs": ["linked.txt"]}])
    linked_path = start(client, project, linked)
    wait_state(client, linked_path, "completed")
    assert client.request(linked_path + "/graph")["knowledge"][0]["item"]["id"] == note["id"]
    return branch["id"], linked_path.rsplit("/", 1)[1]


def t20(client, project, foreign):
    fixtures = Path(__file__).resolve().parents[1] / "tests/p07"
    raw = json.loads((fixtures / "market-snapshot.json").read_bytes())
    frozen = client.post(project + "/uploads", json.dumps(raw).encode(), name="market.json")
    client.post(foreign + "/research/market", {"snapshot_id": frozen["id"]}, 404)
    queued = client.post(project + "/research/market", {"snapshot_id": frozen["id"]}, key="forecast")
    assert client.post(project + "/research/market", {"snapshot_id": frozen["id"]}, key="forecast")["id"] == queued["id"]
    run = project + "/runs/" + queued["id"]
    wait_state(client, run, "completed")
    data = client.request(run + "/artifacts/forecast.json", raw=True)
    report = json.loads(data)
    assert report["snapshot_sha256"] == frozen["sha256"]
    accepted = report["candidates"][0]
    assert accepted["rank"] == 1 and accepted["cost_micros"] == 420000 and accepted["expected_net_micros"] == 40000
    for metric, value in [("point", 9.52380952), ("low", -9.52380952), ("high", 28.57142857)]:
        assert math.isclose(accepted["roi_percent"][metric], value, abs_tol=1e-7)
    assert {pick["exclusion"] for pick in report["candidates"][1:]} == {
        "stale_evidence", "missing_executable_depth", "ambiguous_or_closed_resolution", "future_evidence"}
    scores = json.loads((fixtures / "market-settlement.json").read_bytes())
    outcome = client.post(project + "/uploads", json.dumps(scores).encode(), name="settlements.json")
    follow = client.post(project + "/research/market", {"snapshot_id": frozen["id"], "settlement_id": outcome["id"],
                                                         "forecast_run_id": queued["id"]})
    follow_path = project + "/runs/" + follow["id"]
    wait_state(client, follow_path, "completed")
    result = client.request(follow_path + "/artifacts/settlement.json")
    assert result["forecast_sha256"] == hashlib.sha256(data).hexdigest() and result["sample_count"] == 1
    assert math.isclose(result["mean_brier"], .2916) and result["calibration"][0]["count"] == 1
    assert result["scored"][0]["realized_net_micros"] == 580000
    assert client.request(follow_path + "/graph")["research"]["forecast_run_id"] == queued["id"]
    assert client.request(run + "/artifacts/forecast.json", raw=True) == data
    print("T20 frozen market evidence, expected return bands, negative controls, settlement and calibration passed.", flush=True)
    return queued["id"]


def run_suite(binary, dsn, root, browser):
    judges = [JudgeFixture("planner")]
    with ExitStack() as stack:
        endpoints = [stack.enter_context(local_service(judge.handler())) for judge in judges]
        with socket.socket() as socket_:
            socket_.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{socket_.getsockname()[1]}"
        client, other = Client("http://" + address), Client("http://" + address)
        env = {name: value for name, value in os.environ.items() if not name.startswith("AEGISS_")}
        env.update(AEGISS_PG_DSN=dsn, AEGISS_LLM_PROVIDER="openai", AEGISS_LLM_BASE_URL=endpoints[0] + "/v1",
                   AEGISS_LLM_MODEL="planner", AEGISS_LLM_API_KEY="fixture")

        log = root / "instance.log"
        workspace = root / "workspace"
        with log.open("wb") as stream, subprocess.Popen([binary, "-addr", address, "-data", workspace],
                                                        env=env, stdout=stream, stderr=stream) as p:
            try:
                def ready():
                    if p.poll() is not None:
                        raise RuntimeError(log.read_text())
                    try:
                        return client.request("/api/health")
                    except (OSError, http.client.HTTPException):
                        return None
                wait_for(ready, "P07 instance did not start")
                client.post("/api/v1/setup", {"password": PASSWORD})
                client.post("/api/v1/sessions", {"password": PASSWORD})
                other.post("/api/v1/sessions", {"password": PASSWORD})
                prefix = "/api/v1/projects"
                project = prefix + "/" + client.post(prefix, {"name": "Review and research"})["id"]
                foreign = prefix + "/" + client.post(prefix, {"name": "Other research"})["id"]
                parent = t18(client, project, workspace, judges)
                branch, linked = t19(client, foreign, other, project)
                forecast = t20(client, project, foreign)
                if browser:
                    browser_env = dict(os.environ, AEGISS_P07_BROWSER=json.dumps({
                        "base": client.base, "project": project.rsplit("/", 1)[1], "password": PASSWORD,
                        "run": branch, "forecast": forecast, "parent": parent.rsplit("/", 1)[1], "linked": linked,
                    }))
                    subprocess.run(["node", browser], env=browser_env, check=True)
            except Exception:
                print(log.read_text(), flush=True)
                raise
            finally:
                p.terminate()
                p.wait(8)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--browser", type=Path)
    args = parser.parse_args()
    dsn = os.environ.get("AEGISS_HTTP_TEST_DSN")
    if not dsn:
        parser.error("provide a fresh PostgreSQL database in AEGISS_HTTP_TEST_DSN")
    with tempfile.TemporaryDirectory(prefix="aegiss-p07-") as root:
        run_suite(args.binary.resolve(), dsn, Path(root), args.browser)
