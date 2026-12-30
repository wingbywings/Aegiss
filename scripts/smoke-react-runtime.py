#!/usr/bin/env python3
"""Smoke test for Stage 3 ReAct runtime: event-driven LiveEngine, SSE, Conversations & /btw."""
from datetime import datetime, timezone
import hashlib
import http.cookiejar
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
PG_BIN = Path("/opt/homebrew/opt/postgresql@16/bin")


def free_port():
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Client:
    def __init__(self, base):
        self.base = base
        cj = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(cj))

    def req(self, method, path, body=None, expected=200, revision=None):
        data = None if body is None else json.dumps(body).encode()
        headers = {"Content-Type": "application/json"} if data else {}
        if revision is not None:
            headers["If-Match"] = f'"{revision}"'
        if method in ("POST", "PUT", "PATCH"):
            headers["Idempotency-Key"] = secrets.token_hex(12)
        req = urllib.request.Request(self.base + path, data=data, headers=headers, method=method)
        try:
            with self.opener.open(req, timeout=30) as resp:
                raw = resp.read().decode()
                assert resp.status == expected or (expected == 200 and resp.status in (200, 201)), (resp.status, raw)
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as e:
            raw = e.read().decode()
            if e.code == expected:
                return json.loads(raw)
            raise AssertionError(f"{method} {path} -> {e.code}: {raw}")


class StubOpenAIServer:
    """Deterministic OpenAI SSE server driving Goals -> Planner -> Worker -> Done + Conversations + /btw."""

    def __init__(self):
        self.lock = threading.Lock()
        self.planner_round = 0
        self.worker_step = 0
        self.conv_turns = []

    def next_response(self, payload):
        msgs = payload.get("messages", [])
        all_msg_text = json.dumps(msgs, ensure_ascii=False)
        tool_names = {t["function"]["name"] for t in payload.get("tools", [])}

        if "approval-check-fixture" in all_msg_text:
            if not tool_names:
                assert "审查输入边界" in all_msg_text
                return self._text(json.dumps({"decision": "allow", "comment": "实际操作：写入报告；成功后的后果：保存本地文件；命中规则：A1"}, ensure_ascii=False))
            if msgs[-1]["role"] == "tool":
                return self._text("Approval checked.")
            return self._tool("approval-write", "Write", {"file_path": "approval.txt", "content": "approval-check-fixture"})

        # Side question prompt (verify captured checkpoint context is present!)
        if "Choose up to three read-only lookups" in all_msg_text:
            if tool_names == {"node"}:
                return self._tool("side-node", "node", {"id": self.side_fact})
            assert tool_names == {"trace", "receipts", "artifacts", "facts", "excerpt"}
            return self._tool("side-facts", "facts", {})
        if "旁路提问" in all_msg_text:
            assert not tool_names, tool_names
            if "Planner status check" in all_msg_text:
                assert "proof_gaps" in all_msg_text and "pause_report" in all_msg_text
                assert "lookups" in all_msg_text and "records" in all_msg_text
                return self._text("Planner records checked.")
            if "Worker snapshot check" in all_msg_text:
                assert "stage3 ok" in all_msg_text
                time.sleep(.6)
                return self._text(f"The worker wrote hello.txt. Fact #{self.side_fact}")
            assert "kiwi-77" in all_msg_text, f"side question missing captured checkpoint: {all_msg_text}"
            return self._text("Side answer: the secret is kiwi-77.")

        # Goals decomposer
        if "set_goals" in tool_names:
            if "Stage 3 ReAct test" in all_msg_text:
                assert payload["model"] == "instance-model"
            results = [m for m in msgs if m.get("role") == "tool"]
            if not results:
                return self._tool("call_goal_1", "set_goals", {"goals": [{"summary": "Write verification file"}]})
            if len(results) == 1 and "Stage 3 ReAct test" in all_msg_text:
                return self._tool("call_rules", "set_constraints", {"constraints": [
                    {"mode": "allow", "rule": "Write hello.txt"},
                    {"mode": "deny", "rule": "Delete hello.txt"},
                ]})
            return self._text("Goals decomposed.")

        # Compute tool results emitted during the CURRENT turn (after last user message)
        last_user_idx = -1
        for i, m in enumerate(msgs):
            if m.get("role") == "user":
                last_user_idx = i
        turn_tool_results = [m for m in msgs[last_user_idx + 1 :] if m.get("role") == "tool"]

        # Planner
        if "create_intent" in tool_names:
            if "Chat managed task" in all_msg_text:
                return self._text("Waiting for further guidance.")
            # No intent can wake the planner after this idle first round.
            if self.planner_round == 0:
                self.planner_round += 1
                return self._text("No dispatch yet.")
            if not turn_tool_results:
                if "UI verification" in all_msg_text:
                    time.sleep(1)
                return dict(self._tool("call_traces_1", "list_worker_traces", {}), content="Reviewing worker progress against the goal.")
            if len(turn_tool_results) == 1:
                return self._tool("call_read_1", "read_graph", {})
            last_tool = turn_tool_results[-1].get("content", "")
            if '"all_goals_met": true' in last_tool:
                time.sleep(0.4)
                return self._text("Exploration verified.")
            if '"facts"' in last_tool:
                graph = json.loads(last_tool)
                facts = [f for f in graph.get("facts") or [] if f["state"] == "confirmed" and "stage3 ok" in f["summary"]]
                if facts and any(i["id"] == facts[0].get("intent_id") and i["state"] == "done" for i in graph.get("intents") or []):
                    goal = graph["goals"][0]["id"]
                    proof = [facts[0]["id"]]
                    if "Stage 3 ReAct test" in all_msg_text:
                        review = next((i for i in graph["intents"] if i.get("review_of") == proof[0]), None)
                        if not review:
                            return self._tool("call_review", "create_intent", {"summary": "Review the observation independently",
                                "parent_id": goal, "review_of": proof[0]})
                        if review["state"] != "done":
                            return self._text("Waiting for independent review.")
                        proof.append(next(f["id"] for f in graph["facts"] if f.get("review_result") == "passed"))
                    return self._tool("call_prove_2", "prove_goal", {"goal_id": goal,
                        "fact_ids": proof, "summary": "Verified stage3 ok written by worker."})
            if '"intents": null' in last_tool or '"intents": []' in last_tool:
                return self._tool("call_intent_1", "create_intent", {"summary": "Create hello.txt with stage3 ok", "priority": 10})
            if "intent_id" in last_tool:
                return self._text("Dispatched worker intent.")
            return self._text("Waiting for worker completion.")

        # Worker
        if "record_fact" in tool_names:
            review = re.search(r"Independently review fact #(\d+)", all_msg_text)
            if review:
                if not turn_tool_results:
                    return self._tool("review_input", "node_detail", {"node_id": int(review[1])})
                if len(turn_tool_results) == 1:
                    assert "Write(hello.txt)" in turn_tool_results[0]["content"]
                    return self._tool("review_result", "record_fact", {"summary": "Checked original observation",
                        "evidence": "node_detail confirmed the recorded Write(hello.txt)", "review_result": "passed"})
                return self._text("Reviewed the write observation.")
            if len(turn_tool_results) == 0:
                return self._tool("call_overview_1", "graph_overview", {})
            if len(turn_tool_results) == 1:
                return dict(self._tool("call_write_1", "Write", {"file_path": "hello.txt", "content": "stage3 ok\n"}),
                            content="Checked the workspace. Writing hello.txt.")
            if len(turn_tool_results) == 2:
                return self._tool("call_fact_1", "record_fact", {"summary": "Wrote hello.txt containing stage3 ok", "evidence": "Write(hello.txt)"})
            # Stay active beyond the debounce window after recording a fact.
            time.sleep(1.5)
            return self._text("Worker finished writing hello.txt and recording fact.")

        if "spawn_task" in tool_names:
            assert "built-in Aegiss technical expert" in all_msg_text
            assert {"pause_task", "resume_task", "get_task_graph", "control_worker", "inspect_platform"} <= tool_names
            step = len(turn_tool_results)
            if step == 0:
                return self._tool("auto_spawn", "spawn_task", {"goal": "Chat managed task", "auto_start": False})
            task = json.loads(turn_tool_results[0]["content"])
            assert task["status"] == "paused"
            target = {"task_id": task["task_id"]}
            if step == 1:
                return self._tool("auto_resize", "resize_task", dict(target, max_workers=5))
            if step == 2:
                return self._tool("auto_list", "list_tasks", {})
            if step == 3:
                listing = json.loads(turn_tool_results[-1]["content"])
                assert listing[0]["max_workers"] == 5 and "foreign goal" not in str(listing)
                return self._tool("auto_foreign", "cancel_task", {"task_id": task["task_id"] - 1})
            if step == 4:
                assert "not found in this domain" in turn_tool_results[-1]["content"]
                return self._tool("auto_resume", "resume_task", target)
            result = json.loads(turn_tool_results[-1]["content"])
            if step == 5:
                assert result["status"] == "open"
                return self._tool("auto_goal", "add_task_goal", dict(target, summary="Verify an extra deliverable"))
            if step == 6:
                assert result["kind"] == "goal"
                return self._tool("auto_graph", "get_task_graph", target)
            if step == 7:
                assert "Verify an extra deliverable" in result["graph"]
                return self._tool("auto_pause", "pause_task", target)
            if step == 8:
                assert result["status"] == "paused"
                return self._tool("auto_cancel", "cancel_task", target)
            if step == 9:
                assert result["status"] == "cancelled"
                return self._tool("auto_agent", "create_chat_agent", dict(key="assistant_2", name="Helper", prompt="Summarize."))
            if step == 10:
                assert result["key"] == "assistant_2"
                return self._tool("auto_platform", "inspect_platform", {})
            assert step == 11 and result["chat_agents"]["assistant_2"] == "Helper" and "sk-stub" not in str(result)
            assert not any("task_schedule" in name for name in tool_names)
            return self._text("Expert actions verified.")
        if "custom-role-marker" in all_msg_text:
            assert not {"list_tasks", "cancel_task", "inspect_platform"} & tool_names
            if msgs[-1].get("content") == "Check empty selection":
                assert not tool_names, tool_names
            elif msgs[-1].get("content") == "Check read only":
                assert tool_names == {"Read"}, tool_names
            elif msgs[-1].get("content") == "Check defaults":
                assert {"Read", "Bash", "Write", "TodoWrite"} <= tool_names, tool_names
            return self._text("Custom instructions verified.")

        # Standalone Chat / AutoTitle
        user_txt = msgs[-1].get("content", "") if msgs else ""
        if "concise conversation title" in user_txt:
            return self._text("Stage 3 Chat")
        with self.lock:
            self.conv_turns.append(user_txt)
            turn = len(self.conv_turns)
        if turn == 1:
            return self._text("Chat turn 1 acknowledged: secret=kiwi-77.")
        all_text = json.dumps(msgs)
        assert "kiwi-77" in all_text, f"turn 2 missing turn 1 transcript history: {all_text}"
        return self._text("Chat turn 2 confirmed history has kiwi-77.")

    @staticmethod
    def _text(content):
        return {"type": "text", "content": content}

    @staticmethod
    def _tool(call_id, name, args):
        return {"type": "tool", "id": call_id, "name": name, "args": json.dumps(args)}


def start_stub_llm():
    logic = StubOpenAIServer()

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *args):
            pass

        def do_GET(self):
            if self.path != "/v1/models":
                self.send_error(404)
                return
            if self.headers.get("Authorization") != "Bearer jev-stub-secret":
                self.send_error(401)
                return
            body = json.dumps({"models":[{"name":"jev-latest"},{"name":"jev-updated"}]}).encode()
            self.send_response(200)
            self.send_header("Content-Type","application/json")
            self.end_headers()
            self.wfile.write(body)

        def do_POST(self):
            try:
                self.respond()
            except (BrokenPipeError, ConnectionResetError):
                # Pausing an in-flight worker closes its model stream.
                pass

        def respond(self):
            ln = int(self.headers.get("Content-Length", "0"))
            wire = self.rfile.read(ln)
            payload = json.loads(wire or b"{}")
            assert "legacy_marker" not in json.dumps(payload) and "legacy_echo" not in json.dumps(payload)
            if self.path == "/v1/systemone":
                model = payload["model"]
                assert "decision" in payload["questions"]
                assert payload["state"]["tool_name"] in ("connection_test", "Write")
                assert model in ("jev-latest", "jev-updated")
                key = "jev-stub-updated" if model == "jev-updated" else "jev-stub-secret"
                if self.headers.get("Authorization") != "Bearer " + key:
                    self.send_error(401, "private-upstream-message")
                    return
                if payload["state"]["tool_name"] == "Write":
                    if model=="jev-updated" and not hasattr(self.server,"retried"):
                        self.server.retried = True
                        self.send_error(503,"private-upstream-message")
                        return
                    self.server.last_jev = wire
                    if payload["state"].get("background",{}).get("text")=="simulation-failure":
                        self.send_error(503,"private-upstream-message")
                        return
                body = json.dumps({"answers": {"decision": {"type":"choice", "choice":"allow", "confidence":0.96,
                      "probabilities":{"allow":0.96, "ask":0.02, "deny":0.02}}}, "usage":{"input_tokens":23,"output_tokens":6}}).encode()
                if payload["state"].get("background",{}).get("text")=="simulation-invalid":
                    body=body.replace(b'"choice": "allow"',b'"choice": "deny"')
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return
            if payload.get("model") == "instance-model":
                assert self.headers.get("Authorization") == "Bearer private-stub-key"
                names = {t["function"]["name"] for t in payload.get("tools", [])}
                if "Check global tools" in json.dumps(payload.get("messages", [])):
                    assert names == {"Read"}, names
                res = logic.next_response(payload) if "set_goals" in names else logic._text("OK")
            elif "simulate-primary-failure" in json.dumps(payload.get("messages", [])):
                self.send_error(402, "Test failover")
                return
            else:
                res = logic.next_response(payload)
            stream = payload.get("stream", False)
            if not stream:
                msg = {"role": "assistant", "content": res["content"]} if res["type"] == "text" else {
                    "role": "assistant",
                    "content": res.get("content"),
                    "tool_calls": [{"id": res["id"], "type": "function", "function": {"name": res["name"], "arguments": res["args"]}}],
                }
                body = json.dumps({
                    "id": "cmpl_stub",
                    "object": "chat.completion",
                    "choices": [{"index": 0, "message": msg, "finish_reason": "stop" if res["type"] == "text" else "tool_calls"}],
                    "usage": {"prompt_tokens": 12, "completion_tokens": 6, "total_tokens": 18},
                }).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)
                return

            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Cache-Control", "no-cache")
            self.end_headers()

            def emit(obj):
                self.wfile.write(("data: " + json.dumps(obj) + "\n\n").encode())
                self.wfile.flush()

            if res["type"] == "text":
                emit({"id": "c1", "object": "chat.completion.chunk", "choices": [{"index": 0, "delta": {"role": "assistant", "content": res["content"]}, "finish_reason": None}]})
                emit({"id": "c1", "object": "chat.completion.chunk", "choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}], "usage": {"prompt_tokens": 15, "completion_tokens": 7, "total_tokens": 22}})
            else:
                if res.get("content"):
                    emit({"id": "c1", "object": "chat.completion.chunk", "choices": [{"index": 0, "delta": {"role": "assistant", "content": res["content"]}, "finish_reason": None}]})
                emit({"id": "c1", "object": "chat.completion.chunk", "choices": [{"index": 0, "delta": {"role": "assistant", "tool_calls": [{"index": 0, "id": res["id"], "type": "function", "function": {"name": res["name"], "arguments": res["args"]}}]}, "finish_reason": None}]})
                emit({"id": "c1", "object": "chat.completion.chunk", "choices": [{"index": 0, "delta": {}, "finish_reason": "tool_calls"}], "usage": {"prompt_tokens": 15, "completion_tokens": 7, "total_tokens": 22}})
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()

    srv = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    srv.logic = logic
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    return srv


def main():
    tmp = Path(tempfile.mkdtemp(prefix="aegiss_react_smoke_"))
    pg_data = tmp / "pgdata"
    data_dir = tmp / "aegiss_data"
    data_dir.mkdir(parents=True)
    bin_path = tmp / "aegiss"
    pg_port = free_port()
    http_port = free_port()

    llm_srv = start_stub_llm()
    proc = None
    try:
        initdb = str(PG_BIN / "initdb") if (PG_BIN / "initdb").exists() else shutil.which("initdb")
        pg_ctl = str(PG_BIN / "pg_ctl") if (PG_BIN / "pg_ctl").exists() else shutil.which("pg_ctl")
        assert initdb and pg_ctl, "PostgreSQL 16 binaries not found"
        subprocess.run([initdb, "-D", str(pg_data), "-U", "postgres", "-A", "trust", "--locale=C", "-E", "UTF8"], check=True, stdout=subprocess.DEVNULL)
        subprocess.run([pg_ctl, "-D", str(pg_data), "-l", str(tmp / "pg.log"), "-o", f"-k {tmp} -p {pg_port} -c listen_addresses=127.0.0.1", "start"], check=True, stdout=subprocess.DEVNULL)

        check_ui = os.environ.get("AEGISS_TEST_REACT_UI") == "1"
        check_side = os.environ.get("AEGISS_TEST_SIDE_UI") == "1"
        tags = ["-tags", "embedui"] if check_ui or check_side else []
        subprocess.run(["go", "build", *tags, "-o", str(bin_path), "./cmd/aegiss"], cwd=ROOT, check=True)
        env = dict(os.environ)
        env["AEGISS_PG_DSN"] = f"postgresql://postgres@127.0.0.1:{pg_port}/postgres?sslmode=disable"
        env["AEGISS_DATA_DIR"] = str(data_dir)
        env["AEGISS_PLANNER_HEARTBEAT_S"] = "2"
        env.update(AEGISS_LLM_PROVIDER="openai", AEGISS_LLM_MODEL="instance-model",
                   AEGISS_LLM_BASE_URL=f"http://127.0.0.1:{llm_srv.server_port}/v1",
                   AEGISS_LLM_API_KEY="private-stub-key")
        proc = subprocess.Popen([str(bin_path), "-addr", f"127.0.0.1:{http_port}"], env=env, cwd=tmp)

        base = f"http://127.0.0.1:{http_port}"
        client = Client(base)
        for _ in range(50):
            try:
                if client.req("GET", "/api/health").get("status") == "ready":
                    break
            except Exception:
                time.sleep(0.1)
        else:
            raise AssertionError("aegiss server failed health check")

        pw = "smoke-react-" + secrets.token_hex(8)
        if check_ui:
            subprocess.run(["node", "tests/p06/react-workbench.mjs", "--setup"], cwd=ROOT,
                           env=dict(os.environ, AEGISS_TEST_BASE=base, AEGISS_TEST_PASSWORD=pw), check=True)
        else:
            client.req("POST", "/api/v1/setup", {"password": pw})
        client.req("POST", "/api/v1/sessions", {"password": pw})
        proj = client.req("POST", "/api/v1/projects", {"name": "ReAct Smoke"}, expected=201)
        pid = int(proj["id"])
        # Historical rows must not appear in catalogs, prompts or model requests.
        subprocess.run([str(PG_BIN / "psql"), env["AEGISS_PG_DSN"], "-v", "ON_ERROR_STOP=1", "-c",
                        f"""INSERT INTO public.custom_tools(project_id,key,kind,agents,enabled,description)
                            VALUES ({pid},'legacy_echo','command','[]',true,'legacy_marker'),
                                   ({pid},'legacy_hint','shell','[]',true,'legacy_marker')"""], check=True)
        catalog = client.req("GET", "/api/v1/role-models/worker/tools")["catalog"]
        assert all(entry["group"] not in ("custom", "shell") for entry in catalog)

        process_started = client.req("GET", "/api/v1/system/metrics")["started_at"]
        policy = client.req("GET", "/api/v1/llm/retry-policy")
        assert policy["connect"] == {"attempts": 3, "delays_ms": [500, 1000, 2000]}
        assert policy["empty"] == {"attempts": 2, "delays_ms": [500, 1000]}
        assert policy["intent"] == {"attempts": 2, "interval_ms": 3000}
        assert policy["breaker"] == {"attempts": 3, "cooldowns_ms": [60000, 300000, 1800000]}
        assert (policy["test_timeout_ms"], policy["planning_timeout_ms"], policy["heartbeat_ms"]) == (30000, 120000, 600000)
        for method, path, payload, code in [
            ("PUT", "/api/v1/llm/retry-policy", {"intent": {"attempts": 9}}, 405),
            ("POST", "/api/v1/llm/profiles", {"retry": {"connect": {"attempts": 8}}}, 400),
        ]:
            try:
                client.req(method, path, payload)
            except AssertionError as e:
                assert f" -> {code}:" in str(e), e
            else:
                raise AssertionError("model policy override accepted")
        # Deployment models join the pool at startup without a UI visit or import request.
        initial = client.req("GET", "/api/v1/llm/profiles")
        assert len(initial["items"]) == 1 and initial["items"][0]["from_environment"]
        assert initial["items"][0]["id"] in initial["usable"] and "private-stub-key" not in json.dumps(initial)
        assert client.req("GET", "/api/v1/models")["models"] == ["instance-model"]
        assert client.req("GET", "/api/v1/llm/profiles")["default_model"] == "instance-model"
        status_url = f"/api/v1/llm/profiles/{initial['items'][0]['id']}/status"
        client.req("PATCH", status_url, {"disabled": True}, expected=204)
        disabled = client.req("GET", "/api/v1/llm/profiles")
        assert disabled["items"][0]["disabled"] and disabled["items"][0]["from_environment"]
        assert disabled["usable"] == [] and not disabled["default_model"]
        assert client.req("GET", "/api/v1/models")["models"] == []
        client.req("PATCH", status_url, {"disabled": False}, expected=204)
        instance_chat = client.req("POST", "/api/v1/conversations", {
            "project_id": pid, "agent_key": "assistant", "title": "Instance selection", "instance_model_id": "LLM",
        })
        instance_path = f"/api/v1/conversations/{instance_chat['id']}"
        assert client.req("GET", instance_path)["instance_model_id"] == "LLM"
        client.req("POST", instance_path+"/messages", {"message": "Check model"}, expected=202)
        for _ in range(80):
            if not client.req("GET", instance_path)["running"]:
                break
            time.sleep(.1)
        instance_acts = client.req("GET", instance_path+"/activities")["items"]
        assert [a["summary"] for a in instance_acts if a["kind"] == "model"] == ["instance-model"]
        prof = client.req("POST", "/api/v1/llm/profiles", {
            "name": "stub-openai",
            "format": "openai",
            "base_url": f"http://127.0.0.1:{llm_srv.server_port}/v1",
            "model": "stub-model",
            "api_key": "sk-stub",
            "context_window_k": 64,
            "priority": 1,
            "is_default": True,
        }, expected=200)
        client.req("POST", f"/api/v1/llm/profiles/{prof['id']}/activate", {})

        assert client.req("GET", "/api/v1/models")["models"] == ["stub-openai", "instance-model"]

        def set_role_models(keys, model):
            path = "/api/v1/role-models"
            rows = client.req("GET", path)["items"]
            changes = [dict(r, model=model, model_locked=bool(model)) for r in rows if r["key"] in keys]
            assert len(changes) == len(keys)
            client.req("PATCH", path, {"items": changes})

        # Goals must route independently of Planner.
        set_role_models(["goals"], "instance-model")
        # 1. Exploration + SSE
        exp = client.req("POST", "/api/v1/explorations", {
            "project_id": pid,
            "description": "Stage 3 ReAct test",
            "goal": "Write verification file",
            "max_workers": 2,
        }, expected=201)
        exp_id = exp["id"]

        sse_events = []
        stop_sse = threading.Event()

        def read_sse():
            req = urllib.request.Request(f"{base}/api/v1/explorations/{exp_id}/events")
            with client.opener.open(req, timeout=20) as resp:
                while not stop_sse.is_set():
                    line = resp.readline().decode()
                    if not line:
                        break
                    if line.startswith("data: "):
                        sse_events.append(json.loads(line[6:]))
                        if sse_events[-1].get("status") == "achieved":
                            return

        sse_thr = threading.Thread(target=read_sse, daemon=True)
        sse_thr.start()
        # Apply instance settings with a live subscription and an active exploration.
        state = client.req("GET", "/api/v1/settings")
        client.req("PATCH", "/api/v1/settings", {
            "revision": state["revision"],
            "changes": {"AEGISS_EMBEDDING_DIMENSIONS": "512"},
        })

        # A short environment override must not cause continuous planning.
        exp_path = f"/api/v1/explorations/{exp_id}"
        for _ in range(100):
            if any(e.get("summary") == "No dispatch yet." for e in sse_events):
                break
            time.sleep(.1)
        else:
            raise AssertionError("first planner round never completed")
        time.sleep(3.2)
        assert client.req("GET", exp_path)["round_no"] == 1, sse_events
        assert sse_events[-1].get("planner_phase") == "waiting", sse_events
        client.req("POST", exp_path + "/pause", {})
        client.req("POST", exp_path + "/resume", {})
        deadline = time.time() + 25
        status = ""
        while time.time() < deadline:
            cur = client.req("GET", f"/api/v1/explorations/{exp_id}")
            status = cur["status"]
            if status == "achieved":
                break
            time.sleep(0.2)
        if status != "achieved":
            acts = client.req("GET", f"/api/v1/explorations/{exp_id}/activities")
            gr = client.req("GET", f"/api/v1/explorations/{exp_id}/graph")
            raise AssertionError(f"exploration did not achieve goal in time (status={status})\nacts={acts}\ngraph={gr}")
        sse_thr.join(timeout=2)
        stop_sse.set()
        phases = [e["planner_phase"] for e in sse_events if "planner_phase" in e]
        assert {"planning", "waiting", "verifying"}.issubset(phases), phases
        rounds = [e["summary"].split()[-1] for e in sse_events if e.get("kind") == "round"]
        assert rounds == ["start", "resume", "done", "done"], rounds

        graph = client.req("GET", f"/api/v1/explorations/{exp_id}/graph")
        facts = [n for n in graph["nodes"] if n["kind"] == "fact" and n["state"] == "confirmed"]
        assert any("stage3 ok" in json.dumps(n["payload"]) for n in facts), f"missing worker fact: {graph['nodes']}"
        assert len(facts) == 2 and facts[1]["payload"]["review_result"] == "passed", facts
        assert facts[1]["payload"]["review_of"] == facts[0]["id"]
        assert facts[0]["payload"]["intent_id"] != facts[1]["payload"]["intent_id"]
        assert {e["src_id"] for e in graph["edges"] if e["rel"] == "proves"} == {f["id"] for f in facts}
        assert all(n["state"] == "met" for n in graph["nodes"] if n["kind"] == "goal")
        assert len(sse_events) >= 3, f"expected live SSE events, got {len(sse_events)}"
        assert any(e.get("mainagent") == "stub-model" for e in sse_events)
        selections = [e for e in sse_events if e.get("kind") == "model"]
        assert any(e["worker"] == "planner" and e["summary"] == "stub-model" for e in selections), selections
        intent_id = next(n["id"] for n in graph["nodes"] if n["kind"] == "intent")
        assert any(e.get("node_id") == intent_id and e["summary"] == "stub-model" for e in selections), selections

        set_role_models(["goals"], "")
        if check_side:
            llm_srv.logic.side_fact = facts[0]["id"]
            subprocess.run(["node", "tests/p06/react-workbench.mjs", "--side"], cwd=ROOT,
                           env=dict(os.environ, AEGISS_TEST_BASE=base, AEGISS_TEST_PASSWORD=pw,
                                    AEGISS_TEST_PROJECT=str(pid), AEGISS_TEST_TASK=str(exp_id)), check=True)
            assert client.req("GET", exp_path)["status"] == "achieved"
            assert client.req("GET", exp_path + "/graph")["nodes"] == graph["nodes"]
            return
        # 2. Conversations + resume + /btw Side Question
        conv = client.req("POST", "/api/v1/conversations", {"project_id": pid, "agent_key": "assistant"}, expected=201)
        cid = conv["id"]
        for message in ("Remember secret kiwi-77.", "What was the secret?"):
            path = f"/api/v1/conversations/{cid}"
            started = client.req("POST", path+"/messages", {"message": message}, expected=202)
            assert started["status"] == "running"
            for _ in range(120):
                if not client.req("GET", path)["running"]:
                    break
                time.sleep(.1)
            else:
                raise AssertionError("conversation did not settle")
            activities = client.req("GET", path+"/activities")["items"]
            selection = [a for a in activities if a["kind"] == "model"][-1]
            listed = client.req("GET", f"/api/v1/conversations?project_id={pid}")["items"]
            row = next(c for c in listed if c["id"] == cid)
            assert row["last_model"] == selection["summary"] == "stub-model", row
            assert row["model_activity_id"] == selection["id"], row
            replies = [a for a in activities if a["kind"] in ("text","result")]
            assert replies and "kiwi-77" in replies[-1].get("detail","") and activities[-1]["kind"]!="error", activities

        sq = client.req("POST", f"/api/v1/conversations/{cid}/side-questions", {"question": "Quick check?"})
        assert sq["status"] == "completed" and "Side answer" in sq["answer"], sq
        assert sq["context"]["answer_model"] == "stub-model", sq
        history = client.req("GET", f"/api/v1/conversations/{cid}/side-questions")
        assert history["default_model"] == "stub-model" and history["items"][-1]["context"] == sq["context"]

        logs = client.req("GET", "/api/v1/logs?limit=20")
        assert len(logs["items"]) > 0
        if check_ui:
            subprocess.run(["node", "tests/p06/react-workbench.mjs"], cwd=ROOT,
                           env=dict(os.environ, AEGISS_TEST_BASE=base, AEGISS_TEST_PASSWORD=pw,
                                    AEGISS_TEST_JEV_URL=f"http://127.0.0.1:{llm_srv.server_port}"), check=True)
        # Exercise the real chat tool assembly, domain binding and agent snapshots.
        other = int(client.req("POST", "/api/v1/projects", {"name": "Other domain"})["id"])
        foreign = client.req("POST", "/api/v1/explorations", {"project_id": other, "goal": "foreign goal", "auto_start": False})
        def turn(c, expected, message="Run chat checks."):
            path = f"/api/v1/conversations/{c['id']}"
            client.req("POST", path+"/messages", {"message": message}, expected=202)
            for _ in range(150):
                if not client.req("GET", path)["running"]:
                    break
                time.sleep(.1)
            acts = client.req("GET", path+"/activities")["items"]
            assert acts[-1].get("summary") == expected, acts
            return acts

        # Run the real session hook, approval endpoints, judge provider, and result correlation.
        root = "/api/v1/approvals"
        client.req("POST", root+"/rules", {"project_id":pid, "name":"legacy", "action":"allow"}, expected=400)
        rule = client.req("POST", root+"/rules", {"name":"confirm report", "tool_pattern":"Write",
                          "arg_pattern":"approval-check-fixture","match_type":"string","action":"ask","timeout_enabled":False})
        assert "project_id" not in rule
        client.req("PUT", root+"/rules/"+str(rule["id"]), {**rule, "project_id":pid}, expected=400)
        def review_chat():
            return client.req("POST", "/api/v1/conversations", {"project_id":pid,"agent_key":"assistant",
                              "title":"Approval check", "llm_profile_id":prof["id"]})
        check = review_chat()
        path = f"/api/v1/conversations/{check['id']}"
        if check_ui:
            subprocess.run(["node", "tests/p06/react-workbench.mjs", "--global-approvals"], cwd=ROOT,
                           env=dict(os.environ, AEGISS_TEST_BASE=base, AEGISS_TEST_PASSWORD=pw,
                                    AEGISS_TEST_PROJECT=str(pid), AEGISS_TEST_CHAT=str(check["id"])), check=True)
        else:
            client.req("POST", path+"/messages", {"message":"approval-check-fixture"}, expected=202)
        for _ in range(100):
            rows = client.req("GET",root+f"/requests?status=pending&conversation_id={check['id']}")
            if rows["pending"]:
                break
            time.sleep(.1)
        assert rows["pending"] == 1, rows
        assert rows["items"][0]["project_id"] == pid
        summary=client.req("GET",root+"/pending-summary")
        assert sum(summary["workers"].values())==summary["pending"]==1,summary
        detail = root+"/requests/"+str(rows["items"][0]["id"])
        client.req("POST",detail+"/approve",{"note":"approved in smoke"})
        for _ in range(100):
            if not client.req("GET",path)["running"]:
                break
            time.sleep(.1)
        result = client.req("GET",detail)
        assert result["decision_source"]=="manual" and result["audit"]["execution_status"]=="succeeded",result
        assert result["audit"]["tool_use_id"]=="approval-write",result
        client.req("DELETE",root+"/rules/"+str(rule["id"]))
        cfg = client.req("GET",root+"/config")["config"]
        client.req("PUT",root+"/config",dict(cfg,tools="Write",judge=dict(cfg["judge"],enabled=True,profile_id=prof["id"])))
        checked = review_chat()
        turn(checked,"Approval checked.","approval-check-fixture")
        rows = client.req("GET",root+f"/requests?source=model&conversation_id={checked['id']}")
        assert rows["total"]==1 and rows["items"][0]["status"]=="approved",rows
        judged = client.req("GET",root+"/requests/"+str(rows["items"][0]["id"]))["audit"]
        assert judged["execution_status"]=="succeeded" and judged["model_input"]["tool_name"]=="Write",judged
        assert client.req("PUT",root+"/config",cfg)["usage"]["calls"]==1
        print("Approval API, manual decision, model review and execution audit passed.",flush=True)
        # Create an approval-only instance, then rotate its key and model on the
        # running server. Both calls must go through the selected Jev instance.
        jev = root + "/jev"
        draft = dict(name="Approval fixture", base_url=f"http://127.0.0.1:{llm_srv.server_port}", model="jev-latest",
                     api_key="jev-stub-secret")
        probe=client.req("POST",jev+"/test",draft)
        assert probe["latency_ms"]>=0 and probe["choice"]=="allow" and probe["confidence"]==0.96 and probe["model"]=="jev-latest"
        assert probe["probabilities"]["ask"]==0.02 and "jev-stub" not in json.dumps(probe)
        assert client.req("POST",jev+"/models",draft)["models"]==["jev-latest","jev-updated"]
        assert client.req("GET",root+"/requests?from=2026-03-02&to=2026-03-01",expected=400)["code"]=="invalid_date_range"
        assert client.req("GET",root+"/requests?from=2026-02-31",expected=400)["code"]=="invalid_date"
        assert not client.req("GET",jev)["items"]
        entry = client.req("POST",jev,draft)["items"][0]
        assert "api_key" not in entry and "proxy" not in entry
        assert b"jev-stub-secret" not in (data_dir/".approval-jev.enc").read_bytes()
        config_jev=dict(cfg,tools="Write",judge=dict(cfg["judge"],enabled=True,jev=True,jev_id=entry["id"],
                       retry_count=1,retry_interval_ms=1,fail_action="deny"))
        long_config=dict(config_jev,judge=dict(config_jev["judge"],prompt="审"*2001))
        assert "6000" in client.req("PUT",root+"/config",long_config,expected=400)["code"]
        # Preview uses the draft and never calls a provider. An explicit run
        # applies the live threshold but never runs the tool or persists a ticket.
        sim=jev+"/simulate"
        sample_cfg=dict(config_jev,judge=dict(config_jev["judge"],confidence_threshold=0.99,prompt="模拟写入需谨慎"))
        sample=dict(mode="preview",config=sample_cfg,project_id=pid,tool="Write",
                    arguments_json='{"file_path":"sample.txt","content":"sample"}',background="Test only")
        before=client.req("GET",root+"/requests")["total"]
        preview=client.req("POST",sim,sample)
        assert preview["phase"]=="preview" and not preview["attempts"] and not preview["action"],preview
        assert "模拟写入需谨慎" in preview["request"] and "jev-stub" not in json.dumps(preview)
        assert json.loads(preview["request"])["state"]["background"]["text"]=="Test only"
        tested=client.req("POST",sim,dict(sample,mode="run"))
        assert tested["action"]=="ask" and tested["verdict"]["choice"]=="allow" and tested["verdict"]["confidence"]==0.96,tested
        assert tested["request"]==preview["request"] and tested["request"].encode()==llm_srv.last_jev
        assert tested["phase"]=="response" and tested["attempts"][0]["input_tokens"]==23
        fail_open=dict(sample_cfg,judge=dict(sample_cfg["judge"],fail_action="allow",confidence_threshold=0.5))
        for bg,code in (("simulation-invalid","invalid_jev_response"),("simulation-failure","jev_http_503")):
            data=dict(sample,mode="run",config=fail_open,background=bg)
            if bg=="simulation-failure":
                data["arguments_json"]=json.dumps({"content":"x"*25000})
            simulated=client.req("POST",sim,data)
            assert simulated["action"]=="ask" and simulated["failure"]==code and not simulated["verdict"],code
            assert len(simulated["attempts"])==2 and all(a["failure"]==code for a in simulated["attempts"])
            assert "private-upstream-message" not in json.dumps(simulated)
        blocked=client.req("POST",sim,dict(sample,mode="run",arguments_json='{"content":"DROP TABLE fixture"}'))
        assert blocked["source"]=="rule" and blocked["action"]=="deny" and not blocked["attempts"]
        skipped=client.req("POST",sim,dict(sample,mode="run",tool="Read"))
        assert skipped["source"]=="skipped" and not skipped["attempts"]
        client.req("POST",sim,dict(sample,arguments_json='{"x":1,"x":2}'),expected=400)
        assert client.req("GET",root+"/requests")["total"]==before
        assert client.req("GET",root+"/config")["config"]==cfg
        print("Jev policy preview, live simulation, threshold, rules and isolated history passed.",flush=True)
        saved = client.req("PUT",root+"/config",config_jev)
        assert saved["config"]["judge"]["jev_id"] == entry["id"]
        assert "Approval fixture" not in json.dumps(client.req("GET", "/api/v1/llm/profiles"))
        assert client.req("DELETE",jev+"/"+entry["id"],revision=entry["revision"],expected=409)["code"]=="jev_in_use"
        for model in ("jev-latest", "jev-updated"):
            if model == "jev-updated":
                entry = client.req("PUT",jev+"/"+entry["id"],dict(draft,model=model,revision=entry["revision"],
                                   api_key="jev-stub-updated"))["items"][0]
            checked = review_chat()
            turn(checked,"Approval checked.","approval-check-fixture")
            rows = client.req("GET",root+f"/requests?source=model&conversation_id={checked['id']}")
            assert rows["total"]==1 and rows["items"][0]["status"]=="approved", rows
            item_path=root+"/requests/"+str(rows["items"][0]["id"])
            detail=client.req("GET",item_path)
            audit=detail["audit"]
            assert audit["jev_verdict"]["confidence"]==0.96 and audit["jev_verdict"]["choice"]=="allow"
            assert audit["phase"]=="response" and all(x["phase"]=="response" for x in detail["judge_attempts"])
            assert audit["jev_request"].encode()==llm_srv.last_jev
            assert audit["request_digest"]==hashlib.sha256(llm_srv.last_jev).hexdigest()
            assert "private-upstream-message" not in json.dumps(detail)
            assert len(detail["judge_attempts"])==(2 if model=="jev-updated" else 1)
            if model=="jev-updated":
                assert detail["judge_attempts"][0]["failure"]=="jev_http_503"
                assert detail["judge_attempts"][0]["request_digest"]==audit["request_digest"]
            pair=client.req("GET",item_path+"/execution")
            assert pair["run_id"]==audit["run_id"] and pair["tool_use_id"]=="approval-write"
            assert pair["status"]=="succeeded" and pair["input"]["file_path"]=="approval.txt"
            day=datetime.fromisoformat(detail["created_at"].replace("Z", "+00:00")).astimezone(timezone.utc).date().isoformat()
            assert client.req("GET",root+f"/requests?from={day}&to={day}&conversation_id={checked['id']}")["total"]==1
            assert audit["model_name"] == model and audit["execution_status"] == "succeeded", audit
            assert audit["jev_id"]==entry["id"] and audit["jev_revision"]==entry["revision"]
            assert audit["input_tokens"]==23 and "jev-stub" not in json.dumps(audit)
        client.req("PUT", root+"/config", cfg)
        usage=client.req("GET",root+"/usage?days=7&reviewer=jev:"+entry["id"])
        assert usage["calls"]==2 and usage["attempts"]==3 and usage["failures"]==1,usage
        assert usage["started"]==usage["responses"]==3 and usage["local_failures"]==0
        assert usage["measured"]==3 and sum(day["input_tokens"] for day in usage["daily"])==46,usage
        if check_ui:
            subprocess.run(["node", "tests/p06/react-workbench.mjs", "--approval-audit"], cwd=ROOT,
                           env=dict(os.environ, AEGISS_TEST_BASE=base, AEGISS_TEST_PASSWORD=pw,
                                    AEGISS_TEST_APPROVAL=str(detail["id"]), AEGISS_TEST_JEV_ID=entry["id"],
                                    AEGISS_TEST_PROJECT=str(pid), AEGISS_TEST_DAY=day), check=True)
        jev_saved = entry
        print("Jev approval, encrypted instance storage and live key/model rotation passed.",flush=True)
        expert = client.req("POST", "/api/v1/conversations", {"project_id": pid, "title": "Expert"})
        assert expert["agent_kind"] == expert["agent_key"] == "auto"
        turn(expert, "Expert actions verified.")
        assert client.req("GET", f"/api/v1/explorations/{foreign['id']}")["status"] == "paused"
        managed = client.req("GET", f"/api/v1/explorations?project_id={pid}")["items"][0]
        assert managed["status"] == "cancelled" and managed["max_workers"] == 5
        agents = f"/api/v1/projects/{pid}/chat-agents"
        item = dict(key="review_bot", name="Reviewer", prompt="custom-role-marker", llm_profile_id=prof["id"])
        assert client.req("POST", agents, item) == item
        assert item in client.req("GET", agents)["items"]
        assert not client.req("GET", f"/api/v1/projects/{other}/chat-agents")["items"]
        custom = client.req("POST", "/api/v1/conversations", {"project_id": pid, "agent_key": item["key"], "title": "Review"})
        assert custom["agent_name"] == item["name"] and custom["llm_profile_id"] == prof["id"]
        client.req("PUT", agents+"/review_bot", dict(item, prompt="changed"))
        # Only custom agents can be configured from this domain.
        tools_path = f"/api/v1/projects/{pid}/session-tools?agent=review_bot"
        tools = client.req("GET", tools_path)
        assert tools["tools"] is None and "review_bot" in tools["agents"]
        assert not set(tools["agents"]) & {"mainagent", "planner", "worker", "goals", "assistant", "auto"}
        for body, message in [({"tools": ["Read"]}, "Check read only"), ({"tools": []}, "Check empty selection"),
                              ({"reset": True}, "Check defaults")]:
            tools = client.req("PUT", tools_path, body, revision=tools["revision"])
            assert tools["tools"] == body.get("tools")
            turn(custom, "Custom instructions verified.", message)
        client.req("DELETE", agents+"/review_bot", expected=204)
        assert "review_bot" not in client.req("GET", f"/api/v1/projects/{pid}/session-tools").get("agents", [])
        # Both shared chat roles must honor the global lock and tool list on the wire.
        chat_roles = ["auto", "assistant"]
        set_role_models(chat_roles, "instance-model")
        preview = client.req("GET", "/api/v1/llm/profiles")["chat_roles"]
        for key in chat_roles:
            assert preview[key] == {"model": "instance-model", "locked": True}, preview
            path = f"/api/v1/role-models/{key}/tools"
            revision = client.req("GET", path)["revision"]
            saved = client.req("PUT", path, {"tools": ["Read"]}, revision=revision)
            c = client.req("POST", "/api/v1/conversations", {
                "project_id": pid, "agent_key": key, "title": "Global " + key, "llm_profile_id": prof["id"],
            })
            acts = turn(c, "OK", "Check global tools")
            assert [a["summary"] for a in acts if a["kind"] == "model"] == ["instance-model"], acts
            client.req("PUT", path, {"reset": True}, revision=saved["revision"])
        set_role_models(chat_roles, "")

        for method, path, body in [
            ("POST", agents, dict(item, key="auto")),
            ("DELETE", agents+"/assistant", None),
            ("POST", "/api/v1/conversations", {"project_id": other, "agent_key": item["key"]}),
            ("POST", "/api/v1/conversations", {"agent_key": "auto"}),
        ]:
            try:
                client.req(method, path, body)
            except AssertionError as e:
                assert " -> 400:" in str(e), e
            else:
                raise AssertionError("invalid agent accepted")
        assert client.req("GET", "/api/v1/system/metrics")["started_at"] == process_started
        assert client.req("GET", "/api/v1/llm/retry-policy") == policy
        original = client.req("GET", "/api/v1/sandbox/status")
        overridden = client.req("PUT", "/api/v1/sandbox/config", {"image": "example:fixture", "network": "fixture"})
        assert overridden["image"] == "example:fixture" and overridden["network"] == "fixture"
        restored = client.req("PUT", "/api/v1/sandbox/config", {"image": "", "network": ""})
        assert all(restored[k] == original[k] for k in ("image", "network"))
        proxy_path = "/api/v1/system/update/proxy"
        client.req("PUT", proxy_path, {"proxy": "http://sample:private-value@127.0.0.1:1"})
        status = client.req("GET", "/api/v1/system/update/status")
        assert status["proxy_set"] and "private-value" not in json.dumps(status)
        assert not client.req("PUT", proxy_path, {"proxy": ""})["proxy_set"]
        settings = client.req("GET", "/api/v1/settings")
        assert not any(f["group"].endswith("_RESOURCE") or f["group"] in ("RUNNER", "SSH") for f in settings["fields"])
        assert not any(f["group"] in ("DIRECTORY", "VERIFIERS") for f in settings["fields"])
        for retired in ("AEGISS_HTTP_RESOURCE_URL", "AEGISS_FILE_RUNNER", "AEGISS_SSH_DIRECTORY",
                        "AEGISS_GIT_WORKSPACES", "AEGISS_GIT_DIRECT", "AEGISS_DIRECTORY_ROOT", "AEGISS_DIRECTORY_PROJECT",
                        "AEGISS_SOURCE_VERIFIER_IMAGE_ID", "AEGISS_APP_VERIFIER_IMAGE_ID",
                        "AEGISS_EXPERIMENT_VERIFIER_IMAGE_ID", "AEGISS_EVOLUTION_VERIFIER_IMAGE_ID"):
            client.req("PATCH", "/api/v1/settings", {"revision": settings["revision"], "changes": {retired: "1"}}, expected=422)
        assert client.req("GET", "/api/v1/settings")["revision"] == settings["revision"]
        secret = next(f for f in settings["fields"] if f["key"] == "AEGISS_LLM_API_KEY")
        assert secret["set"] and not secret.get("value")
        assert client.req("GET", "/api/v1/models")["models"] == ["stub-openai", "instance-model"]
        assert client.req("POST", "/api/v1/llm/profiles/import", {})["added"] == 0
        catalog = client.req("GET", "/api/v1/llm/profiles")
        assert catalog["source"] == "pool" and "private-stub-key" not in json.dumps(catalog)
        assert catalog["items"][0]["name"] == "stub-openai" and catalog["items"][0]["is_default"]
        linked = catalog["items"][1]
        assert linked["id"] == initial["items"][0]["id"] and linked["from_environment"]
        assert not catalog["items"][0].get("from_environment")
        if check_ui:
            assert linked["rate_per_minute"] == 120 and linked["input_micros"] == 7
        assert linked["instance_model_id"] == "LLM" and linked["id"] in catalog["usable"]
        assert client.req("GET", "/api/v1/models")["models"] == ["stub-openai", "instance-model"]
        assert client.req("POST", f"/api/v1/llm/profiles/{linked['id']}/test", {})["reply"] == "OK"
        turn(instance_chat, "OK")
        # Deadline settlement must not allow a fresh intent or mark the goal achieved.
        due = client.req("POST", "/api/v1/explorations", {
            "project_id": pid, "goal": "Deadline case", "deadline_unix": int(time.time())-1,
        }, expected=201)
        due_path = f"/api/v1/explorations/{due['id']}"
        for _ in range(80):
            result = client.req("GET", due_path)
            if result["status"] != "open":
                break
            time.sleep(.1)
        assert result["status"] == "cancelled" and "deadline" in result["summary"], result
        assert not any(n["kind"] == "intent" for n in client.req("GET", due_path+"/graph")["nodes"])
        # A main turn should record the actual fallback even with wire recording off.
        client.req("POST", exp_path + "/chat", {"message": "simulate-primary-failure"}, expected=202)
        for _ in range(80):
            acts = client.req("GET", exp_path + "/activities")["items"]
            main = [a for a in acts if a.get("worker") == "mainagent"]
            if main and main[-1]["kind"] == "result":
                break
            time.sleep(.1)
        assert [a["summary"] for a in main if a["kind"] == "model"] == ["stub-model", "instance-model"], main
        assert main[-1]["summary"] == "OK", main
        # The parent snapshot contains the failure marker. Force the side
        # question to fail over independently, then verify its stored answer.
        client.req("POST", f"/api/v1/llm/health/{prof['id']}/reset", {})
        side_path = exp_path + "/side-questions"
        side = client.req("POST", side_path, {"role": "mainagent", "question": "simulate-primary-failure"})
        assert side["answer"] == "OK" and side["context"]["answer_model"] == "instance-model", side
        history = client.req("GET", side_path + "?role=mainagent")
        assert history["items"][-1]["context"]["answer_model"] == "instance-model", history
        # Chat lists keep the last actual model per conversation, even after failover.
        client.req("POST", f"/api/v1/llm/health/{prof['id']}/reset", {})
        chat = turn(conv, "OK", "simulate-primary-failure")
        assert [a["summary"] for a in chat if a["kind"] == "model"][-2:] == ["stub-model", "instance-model"]
        listed = client.req("GET", f"/api/v1/conversations?project_id={pid}")["items"]
        models = {c["id"]: c.get("last_model") for c in listed}
        assert models[cid] == "instance-model" and models[expert["id"]] == "stub-model", models
        # Old encrypted Web connections are also managed in the same catalog.
        client.req("PATCH", "/api/v1/settings", {
            "revision": settings["revision"], "changes": {
                "AEGISS_LLM_FALLBACK_PROVIDER": "openai", "AEGISS_LLM_FALLBACK_MODEL": "saved-web",
                "AEGISS_LLM_FALLBACK_BASE_URL": f"http://127.0.0.1:{llm_srv.server_port}/v1",
                "AEGISS_LLM_FALLBACK_API_KEY": "private-web-key",
            },
        })
        catalog = client.req("GET", "/api/v1/llm/profiles")
        assert len(catalog["items"]) == 3 and "private-web-key" not in json.dumps(catalog)
        legacy = next(p for p in catalog["items"] if p["name"] == "saved-web")
        assert not legacy.get("from_environment") and legacy["id"] in catalog["usable"]
        client.req("PATCH", status_url, {"disabled": True}, expected=204)
        catalog = client.req("GET", "/api/v1/llm/profiles")
        assert initial["items"][0]["id"] not in catalog["usable"]
        # Restart the isolated process with the same database and settings.
        proc.terminate()
        proc.wait(timeout=8)
        proc = subprocess.Popen([str(bin_path), "-addr", f"127.0.0.1:{http_port}"], env=env, cwd=tmp)
        for _ in range(80):
            try:
                if client.req("GET", "/api/health").get("status") == "ready":
                    break
            except (OSError, AssertionError):
                pass
            time.sleep(.1)
        else:
            raise AssertionError("server restart failed")
        client.req("POST", "/api/v1/sessions", {"password": pw})
        restored_jev = client.req("GET", "/api/v1/approvals/jev")["items"]
        assert restored_jev == [jev_saved]
        test_saved = {k:v for k,v in jev_saved.items() if k!="has_proxy"}
        assert client.req("POST", "/api/v1/approvals/jev/test",test_saved)["latency_ms"]>=0
        assert not client.req("DELETE","/api/v1/approvals/jev/"+jev_saved["id"],revision=jev_saved["revision"])["items"]
        print("Jev settings reload and connection test after restart passed.",flush=True)
        restored = client.req("GET", "/api/v1/llm/profiles")
        assert restored["items"] == catalog["items"] and restored["usable"] == catalog["usable"]
        assert restored["items"][0]["id"] == prof["id"] and restored["items"][0]["is_default"]
        print("ReAct runtime smoke passed: LiveEngine Planner->Worker->SSE + Conversations + /btw side-questions.")
    finally:
        if proc is not None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
        pg_ctl = str(PG_BIN / "pg_ctl") if (PG_BIN / "pg_ctl").exists() else shutil.which("pg_ctl")
        if pg_ctl and pg_data.exists():
            subprocess.run([pg_ctl, "-D", str(pg_data), "stop"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        llm_srv.shutdown()
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
