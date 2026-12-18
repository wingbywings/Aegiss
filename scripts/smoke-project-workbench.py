#!/usr/bin/env python3
"""Run T13 against a disposable PostgreSQL database."""

import argparse
import contextlib
import hashlib
import http.client
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer


PASSWORD = "aegiss-p05-" + secrets.token_hex(8)
@contextlib.contextmanager
def fixture_server():
    class Site(BaseHTTPRequestHandler):
        def do_POST(self):
            request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            assert self.path.endswith("/chat/completions")
            system = request["messages"][0]["content"]
            names = [t["function"]["name"] for t in request.get("tools", [])]
            assert "read-only project discussion" in system and names in ([], ["read_files"]), (system[:100], names)
            answer = "Start by pinning the inputs and checking the regression."
            body = json.dumps({"id": "fixture", "object": "chat.completion", "model": "fixture",
                               "choices": [{"index": 0, "message": {"role": "assistant", "content": answer},
                                            "finish_reason": "stop"}]}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Site)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f"http://127.0.0.1:{server.server_port}"
    finally:
        server.shutdown()
        server.server_close()
        thread.join()


class Client:
    def __init__(self, base, timeout=150):
        self.base = base
        self.timeout = timeout
        self.cookie = ""

    def request(self, path, expected=200, method="GET", data=None, revision=None, key=None, name=None, raw=False):
        headers = {}
        if self.cookie:
            headers["Cookie"] = self.cookie
        if revision is not None:
            headers["If-Match"] = f'"{revision}"'
        if isinstance(data, bytes):
            headers["Content-Type"] = "application/octet-stream"
            if name:
                headers["X-File-Name"] = urllib.parse.quote(name)
        elif data is not None:
            headers["Content-Type"] = "application/json"
            data = json.dumps(data).encode()
        if method == "POST" or key is not None:
            headers["Idempotency-Key"] = key or secrets.token_hex(12)
        request = urllib.request.Request(self.base + path, data, headers, method=method)
        try:
            response = urllib.request.urlopen(request, timeout=self.timeout)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            body = response.read()
            assert response.status == expected, (path, response.status, body)
            if response.headers.get("Set-Cookie"):
                self.cookie = response.headers["Set-Cookie"].split(";", 1)[0]
        return body if raw else (json.loads(body) if body else None)

    def post(self, path, data, expected=201, **kwargs):
        return self.request(path, expected, "POST", data, **kwargs)

    def items(self, path):
        return self.request(path)["items"]


def counts(dsn):
    sql = """SELECT (SELECT count(*) FROM tasks), (SELECT count(*) FROM task_revisions),
        (SELECT count(*) FROM uploads), (SELECT count(*) FROM project_entity_versions),
        (SELECT count(*) FROM runs), (SELECT count(*) FROM request_keys)"""
    return subprocess.check_output(["psql", dsn, "-Atqc", sql])


def wait_run(client, path):
    for _ in range(100):
        result = client.request(path)
        if result["state"] == "completed":
            return
        assert result["state"] not in ("failed", "blocked", "cancelled"), result
        time.sleep(.1)
    raise AssertionError("run did not complete")


def test_task_modes(client, dsn, app, other, source):
    assert all("kind" not in p and not p["mcp_visible"] for p in client.items("/api/v1/projects"))
    client.request("/api/v1/projects?kind=temporary", 422)
    client.post("/api/v1/projects", {"name": "Retired", "kind": "temporary"}, 400)
    keep = client.post(source + "/uploads", b"consented contents", name="input.txt")
    omit = client.post(source + "/uploads", b"private contents", name="private.txt")
    client.post(source + "/memory/notes", {"title": "Private note", "text": "Keep in this domain only"})
    policy = client.request(source + "/control-policy")
    client.request(source + "/control-policy", 200, "PUT", {"pause": "deny", "resume": "deny", "cancel": "deny"}, revision=policy["revision"])
    draft = {
        "goal": "Copy the approved input", "input_versions": [keep["id"], omit["id"]], "outputs": ["result.txt"],
        "steps": [{"key": "copy", "operation": "copy", "inputs": ["input:" + keep["id"]], "outputs": ["result.txt"]}],
    }
    snapshot = counts(dsn)
    reply = client.post(source + "/chat", {"messages": [{"role": "user", "text": "How should I proceed?"}]}, 200)
    assert reply["model_configured"] and "regression" in reply["reply"]
    chat = {"messages": [{"role": "user", "text": "Summarize this attachment."}], "input_versions": [keep["id"]]}
    client.post(source + "/chat", chat, 422)
    client.post(other + "/chat", dict(chat, allow_model_read=True), 404)
    client.post(source + "/chat", dict(chat, allow_model_read=True), 200)
    assert client.request(source + "/chat") == []
    steps = client.post(source + "/planner/preview", draft, 200)
    assert steps[0]["key"] == "copy" and counts(dsn) == snapshot
    client.post(app + "/planner/preview", draft, 404)
    task = client.post(source + "/tasks", {**draft, "steps": steps})
    task_url = source + "/tasks/" + task["id"]
    client.request(task_url, 422, "PATCH", {**draft, "goal": "Copy verified bytes"}, revision=task["revision"])
    task = client.request(task_url+"?reviewed_revision=1", 200, "PATCH", {**draft, "goal": "Copy verified bytes"}, revision=task["revision"])
    assert task["revision"] == 2
    client.post(task_url + "/runs", {"task_revision": 1, "mode": "execute"}, 412)
    for mode in ("execute", "auto"):
        run = client.post(task_url + "/runs", {"task_revision": 2, "mode": mode}, key="new-" + mode)
        run_path = source + "/runs/" + run["id"]
        wait_run(client, run_path)
        graph = client.request(run_path + "/graph")
        assert graph["steps"][0]["inputs"] == ["input:" + keep["id"]]
        assert {item["id"] for item in graph["inputs"]} == {keep["id"], omit["id"]}
        assert graph["artifacts"][0]["step_key"] == "copy"
        artifact = client.request(run_path + "/artifacts")[0]
        assert artifact["name"] == "result.txt" and artifact["step_key"] == "copy"
        assert client.request(run_path + "/artifacts/result.txt", raw=True) == b"consented contents"

    assert client.items(other + "/uploads") == []
    assert client.items(other + "/entities?kind=memory_note") == []
    assert client.items(other + "/tasks") == []
    print("T13 mode isolation, stale revision rejection and domain isolation passed.", flush=True)


def run(binary, dsn, workspace):
    with fixture_server() as model:
        with socket.socket() as listener:
            listener.bind(("127.0.0.1", 0))
            address = f"127.0.0.1:{listener.getsockname()[1]}"
        env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
        env.update(AEGISS_PG_DSN=dsn,
                   AEGISS_LLM_PROVIDER="openai", AEGISS_LLM_BASE_URL=model + "/v1", AEGISS_LLM_MODEL="fixture", OPENAI_API_KEY="local-fixture")
        client = Client("http://" + address)
        log = workspace / "server.log"
        with log.open("wb") as stream, subprocess.Popen([binary, "-addr", address, "-data", workspace / "aegiss"],
                                                        env=env, stdout=stream, stderr=stream) as process:
            try:
                for _ in range(150):
                    if process.poll() is not None:
                        raise RuntimeError(log.read_text())
                    try:
                        client.request("/api/health")
                        break
                    except (urllib.error.URLError, http.client.HTTPException):
                        time.sleep(.1)
                else:
                    raise AssertionError("service did not become healthy")
                client.post("/api/v1/setup", {"password": PASSWORD})
                client.post("/api/v1/sessions", {"password": PASSWORD})
                # The fixture returns complete JSON chat responses.
                for profile in client.items("/api/v1/llm/profiles"):
                    edit = {key: profile[key] for key in ("id", "name", "instance_model_id")}
                    edit["streaming"] = False
                    client.request("/api/v1/settings", 200, "PATCH", {
                        "revision": client.request("/api/v1/settings")["revision"], "changes": {}, "linked_model": edit,
                    })
                projects = "/api/v1/projects"
                app = projects + "/" + client.post(projects, {"name": "Pocket Pantry"})["id"]
                other = projects + "/" + client.post(projects, {"name": "Destination"})["id"]
                source = projects + "/" + client.post(projects, {"name": "QA"})["id"]
                test_task_modes(client, dsn, app, other, source)
            except Exception:
                print(log.read_text(), flush=True)
                raise
            finally:
                process.terminate()
                process.wait(timeout=10)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    dsn = os.environ.get("AEGISS_HTTP_TEST_DSN")
    if not dsn:
        parser.error("set AEGISS_HTTP_TEST_DSN to a fresh disposable database")
    with tempfile.TemporaryDirectory(prefix="aegiss-p05-") as root:
        run(args.binary.resolve(), dsn, Path(root))
