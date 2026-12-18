#!/usr/bin/env python3
"""Exercise P09 hybrid recall, project isolation and correction-driven rechecks."""
import argparse
from collections import defaultdict
import http.client
from http.server import BaseHTTPRequestHandler
import json
import os
from pathlib import Path
import runpy
import secrets
import socket
import subprocess
import tempfile

p07 = runpy.run_path(str(Path(__file__).with_name("smoke-review-research.py")))
Client, wait_for, wait_state, local_service = (p07[key] for key in ("Client", "wait_for", "wait_state", "local_service"))
projects = "/api/v1/projects"
password = "aegiss-p09-" + secrets.token_hex(10)
review = p07["review"]


class Fixtures:
    def __init__(self):
        self.uses = defaultdict(list)
        self.embedding_queries = []
        self.offline = False

    def models(self):
        fixture = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                assert self.path == "/v1/chat/completions"
                scope = json.loads(request["messages"][-1]["content"])
                p07["p06"]["check_decision_tools"](request,scope)
                goal = scope["goal"]
                facts = scope.get("project_memory", [])
                if scope.get("worker_state"):
                    plan = {"execute": True, "summary": "approve verified proposal"}
                elif scope.get("planning_state", {}).get("role") == "planner":
                    fixture.uses[goal].append(facts)
                    # Only the planner has the recalled facts. Pass the chosen text to the worker.
                    text = facts[0]["text"] if facts else "empty context"
                    plan = {"workers": [{"key": "produce", "goal": text, "outputs": scope["outputs"]}]}
                else:
                    plan = [{"key": "summary", "operation": "write_text", "text": goal,
                             "outputs": [scope["outputs"][0]]}]
                response = {"id": goal, "object": "chat.completion", "model": "memory-planner",
                            "choices": [{"index": 0, "message": {"role": "assistant", "content": json.dumps(plan)}, "finish_reason": "stop"}],
                            "usage": {"prompt_tokens": 35, "completion_tokens": 24, "total_tokens": 59}}
                if request.get("stream"):
                    response["object"] = "chat.completion.chunk"
                    choice = response["choices"][0]
                    choice["delta"] = choice.pop("message")
                    data = f"data: {json.dumps(response)}\n\ndata: [DONE]\n\n".encode()
                else:
                    data = json.dumps(response).encode()
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream" if request.get("stream") else "application/json")
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *_):
                pass
        return Handler

    def embeddings(self):
        fixture = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                model, phrase = req["model"], req["input"]
                assert (self.path, model) in (("/embed-v1", "memory-two"), ("/embed-v2", "memory-three"))
                fixture.embedding_queries.append((model, phrase))
                if fixture.offline:
                    self.send_error(503)
                    return
                latency = any(word in phrase.lower() for word in ("delay", "延迟", "响应速度", "latency"))
                vector = [1.0, 0.0] if latency else [0.0, 1.0]
                if model == "memory-three":
                    vector = [0.0, *vector]
                raw = json.dumps({"model": model, "data": [{"index": 0, "embedding": vector}]}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(raw)

            def log_message(self, *_):
                pass
        return Handler


def create(client, project, key, title, text, **extra):
    return client.post(project + "/memories", {"key": key, "title": title, "text": text, "classification": "fact", "conditions": "", **extra})


def search(client, project, text, **fields):
    return client.post(project + "/search", {"query": text, **fields}, 200)


def index_ready(client, project, binding, expected_id):
    path = project + "/memory/index"
    while client.post(path, {"binding": binding}, 200)["indexed"]:
        pass
    client.post(path, {"binding": binding, "probes": [{"query": "响应速度", "expected_memory_id": expected_id}]}, 204)


def t23(client, home, other, fixtures, extension):
    hello = "Service delay metrics · 延迟监控"
    target = create(client, home, "service-latency", hello, "Delay budget per request")
    foreign = create(client, other, "service-latency", hello, "Private other project")
    search_home = search(client, home, "延迟监测")
    assert search_home["mode"] == "lexical" and search_home["items"][0]["id"] == target["id"]
    assert all(row["id"] != foreign["id"] for row in search_home["items"])
    assert search(client, home, "service-latency")["items"][0]["exact"]
    client.request(home + "/memories/" + foreign["id"], 404)
    anchor = client.post(home + "/memory/notes", {"title": "Project service note", "text": "Graph observation anchor"})
    anchored = client.post(home + "/search", {"query": "", "entity": anchor["id"]}, 200)
    assert anchored["items"][0]["source_entity"] == anchor["id"] and anchored["items"][0]["graph"]
    client.post(other + "/search", {"query": "", "entity": anchor["id"]}, 404)

    plan = client.request(home + "/memory/settings")
    assert plan["vector_ready"] is extension
    first, second = plan["available_indexes"]
    assert (first["dimensions"], second["dimensions"]) == (2, 3)
    if extension:
        index_ready(client, home, first["binding"], target["id"])
        semantic = search(client, home, "回应快慢 latency")
        assert semantic["mode"] == "hybrid" and semantic["index"]["dimensions"] == 2
        assert semantic["items"][0]["id"] == target["id"] and semantic["items"][0]["semantic"]
        assert search(client, other, "回应快慢 latency")["mode"] == "lexical"
        client.post(home + "/memory/index", {"binding": second["binding"], "probes": [{"query": "响应速度", "expected_memory_id": foreign["id"]}]}, 409)
        assert search(client, home, "响应速度")["index"]["dimensions"] == 2
        index_ready(client, home, second["binding"], target["id"])
        after = search(client, home, "响应速度")
        assert after["mode"] == "hybrid" and after["index"]["dimensions"] == 3 and after["items"][0]["id"] == target["id"]
        fixtures.offline = True
        degraded = search(client, home, "service-latency")
        assert degraded["mode"] == "lexical" and degraded["reason"] == "semantic_query_unavailable" and degraded["items"][0]["id"] == target["id"]
        fixtures.offline = False
        assert all("Private other project" not in text for _, text in fixtures.embedding_queries)
    else:
        assert search_home["reason"] == "semantic_index_not_ready"
        client.post(home + "/memory/index", {"binding": first["binding"]}, 503)
    print("T23 project scope, graph, Chinese lexical, semantic synonyms, index switch and degradation passed."
          if extension else "T23 lexical fallback with pgvector extension absent passed.", flush=True)


def t24(client, home, other, fixtures, workspace):
    settings = home + "/memory/settings"
    client.request(settings, 200, "PUT", {"curator_enabled": True})
    old = create(client, home, "handoff-channel", "Handoff channel", "handoff channel old-contact", locked=True)
    row = home + "/memories/" + old["id"]
    goal = "Handoff channel"
    task = client.post(home + "/tasks", {"goal": goal, "outputs": ["note.txt"], "criteria": [{"key": "delivery", "kind": "assertion", "validator": "files.readable", "required": True}]})
    source = client.post(home + "/tasks/" + task["id"] + "/runs", {"task_revision": task["revision"], "mode": "auto"})
    source_path = home + "/runs/" + source["id"]
    wait_state(client, source_path, "completed")
    assert fixtures.uses[goal][-1][0]["id"] == old["id"]
    assert client.request(source_path + "/artifacts/note.txt", raw=True) == b"handoff channel old-contact"
    wait_for(lambda: next((item for item in client.items(home + "/memories")
                            if item.get("source_run") == source["id"] and item["source"] == "curator"), None),
             "background Curator did not retain accepted provenance")
    form = {"title": "Handoff channel", "text": "handoff channel inconsistent-contact", "classification": "fact", "conditions": ""}
    observation = {"key": old["key"], **form}
    task2 = client.post(home + "/tasks", {"goal": "Produce a conflicting observation for review", "outputs": ["memory-observation.json"],
                        "steps": [{"key":"observe","operation":"write_text","outputs":["memory-observation.json"],"text":json.dumps(observation)}],
                        "criteria": [{"key": "delivery", "kind": "assertion", "validator": "files.readable", "required": True}]})
    observer = client.post(home + "/tasks/" + task2["id"] + "/runs", {"task_revision": task2["revision"], "mode": "auto"})
    observer_path = home + "/runs/" + observer["id"]
    wait_state(client, observer_path, "completed")
    observation_evidence = client.items(observer_path + "/reviews")[0]
    proposed = wait_for(lambda: next(iter(client.items(row + "/proposals")),None),
                        "background Curator did not submit an accepted observation")
    assert proposed["base_revision"] == proposed["origin_revision"] == 1
    assert proposed["source_run"] == observer["id"] and proposed["source_sha256"] == observation_evidence["sha256"]
    client.post(other + "/memories/" + old["id"] + "/proposals", {**form,"source_run":observer["id"]}, 404, revision=1)
    unchanged = client.request(row)
    assert unchanged["revision"] == 1 and unchanged["locked"] and unchanged["conflicted"] and unchanged["text"] == old["text"]
    assert all(item["id"] != old["id"] for item in search(client, home, "handoff channel")["items"])
    corrected = dict(form, text="handoff channel verified-contact")
    client.request(row, 412, "PATCH", {"content": corrected}, revision=2, key="wrong-revision")
    new = client.request(row, 200, "PATCH", {"content": corrected}, revision=1, key="correct")
    assert new["revision"] == 2 and new["locked"] and not new["conflicted"]
    assert [v["text"] for v in client.items(row + "/versions")] == [old["text"], new["text"]]
    assert client.items(row + "/proposals")[0]["state"] == "dismissed"
    assert client.items(row + "/uses")[0] == {"run_id": source["id"], "memory_revision": 1, "current_revision": 2}
    assert client.items(source_path + "/memory")[0]["revision"] == 1
    assert search(client, home, goal)["items"][0]["revision"] == 2

    recheck = client.post(row + "/rechecks", {"run_id": source["id"]}, 202, revision=2, key="recheck")
    assert client.post(row + "/rechecks", {"run_id": source["id"]}, 202, revision=2, key="recheck")["id"] == recheck["id"]
    assert recheck["mode"] == "auto"
    recheck_path = home + "/runs/" + recheck["id"]
    wait_state(client, recheck_path, "completed")
    assert client.items(recheck_path + "/memory")[0]["revision"] == 2
    assert {session["id"] for session in client.items(source_path + "/agents")}.isdisjoint(
        session["id"] for session in client.items(recheck_path + "/agents"))
    assert fixtures.uses[goal][-1][0]["text"] == new["text"]
    assert client.request(recheck_path + "/artifacts/note.txt", raw=True) == b"handoff channel verified-contact"
    assert client.request(source_path + "/artifacts/note.txt", raw=True) == b"handoff channel old-contact"

    expired = create(client, home, "expired-history", "Expired anchor", "Expired content", valid_until="2000-01-01T00:00:00Z")
    assert all(item["id"] != expired["id"] for item in search(client, home, "Expired anchor")["items"])
    client.post(home + "/memory/projection", {}, 204)
    projection = workspace / "projects" / home.rsplit("/", 1)[1] / "memory"
    fact = projection / "facts" / (old["id"] + ".md")
    original_fact = fact.read_bytes()
    assert b"verified-contact" in original_fact and b"old-contact" not in original_fact
    fact.rename(fact.with_suffix(".lost"))
    client.post(home + "/memory/projection", {}, 204)
    assert fact.read_bytes() == original_fact and (projection / "memory.md").is_file()
    print("T24 curator evidence and conflict, immutable lock/history, impact-driven fresh session and atomic file rebuild passed.", flush=True)
    return new["id"], source["id"], recheck["id"]


def run(args, dsn, root):
    if not args.no_extension:
        subprocess.check_call(["psql", dsn, "-X", "-qc", "CREATE EXTENSION IF NOT EXISTS vector"])
    fixtures = Fixtures()
    cert, key = root / "cert.pem", root / "key.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost",
                    "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", key, "-out", cert], check=True, capture_output=True)
    with local_service(fixtures.models()) as model, local_service(fixtures.embeddings(), (cert, key)) as embedding, socket.socket() as probe:
        probe.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{probe.getsockname()[1]}"
        probe.close()
        client = Client("http://" + address)
        env = {name: value for name, value in os.environ.items() if not name.startswith("AEGISS_")}
        env.update(AEGISS_PG_DSN=dsn, AEGISS_LLM_PROVIDER="openai", AEGISS_LLM_BASE_URL=model + "/v1",
                   AEGISS_LLM_MODEL="memory-planner", OPENAI_API_KEY="fixture")
        for prefix, path, identifier, dims in (("AEGISS_EMBEDDING", "embed-v1", "memory-two", "2"),
                                               ("AEGISS_EMBEDDING_STANDBY", "embed-v2", "memory-three", "3")):
            env.update({prefix + "_PROJECT": "1", prefix + "_URL": embedding + "/" + path, prefix + "_MODEL": identifier,
                        prefix + "_DIMENSIONS": dims, prefix + "_CA_FILE": str(cert)})
        log = root / "instance.log"
        workspace = root / "workspace"
        with log.open("wb") as stream, subprocess.Popen([args.binary.resolve(), "-addr", address, "-data", workspace],
                                                        env=env, stdout=stream, stderr=stream) as child:
            try:
                def ready():
                    if child.poll() is not None:
                        raise RuntimeError(log.read_text())
                    try:
                        return client.request("/api/health")
                    except (OSError, http.client.HTTPException):
                        return None
                wait_for(ready, "P09 instance did not start")
                client.post("/api/v1/setup", {"password": password})
                client.post("/api/v1/sessions", {"password": password})
                home = projects + "/" + client.post(projects, {"name": "Memory acceptance"})["id"]
                other = projects + "/" + client.post(projects, {"name": "Other project"})["id"]
                t23(client, home, other, fixtures, not args.no_extension)
                if not args.no_extension:
                    memory_id, source, recheck = t24(client, home, other, fixtures, workspace)
                    if args.browser:
                        browser_env = dict(os.environ, AEGISS_P09_BROWSER=json.dumps({
                            "base": client.base, "project": home.rsplit("/", 1)[1], "password": password,
                            "memory": memory_id, "source_run": source, "recheck": recheck,
                        }))
                        subprocess.run(["node", args.browser], env=browser_env, check=True)
            except Exception:
                print(log.read_text(), flush=True)
                raise
            finally:
                child.terminate()
                child.wait(8)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--browser", type=Path)
    parser.add_argument("--no-extension", action="store_true")
    args = parser.parse_args()
    if not (dsn := os.environ.get("AEGISS_HTTP_TEST_DSN")):
        parser.error("provide a fresh PostgreSQL database in AEGISS_HTTP_TEST_DSN")
    with tempfile.TemporaryDirectory(prefix="aegiss-p09-") as root:
        run(args, dsn, Path(root))
