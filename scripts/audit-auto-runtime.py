"""Observe Plan, Auto and Execute against a fresh private database and local stub.

Run from the repository root with Python 3, Go and PostgreSQL 16 tools.
Fail on false completion, repeated execution, or missing autonomous repair.
"""
import json
import os
from pathlib import Path
import runpy
import secrets
import shutil
import socket
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = Path(__file__).resolve().parents[1]
helpers = runpy.run_path(str(ROOT / "scripts/smoke-agent-runtime.py"))
Client = helpers["Client"]
inputs = [b"order_id,amount\n001,10\n002,20\n003,30\n",
          b"order_id,amount\n002,20\n003,32\n004,40\n"]
expected = {"merged.csv": "order_id,amount\n001,10\n002,20\n004,40\n",
            "conflicts.csv": "order_id,amount,_source\n003,30,1\n003,32,2\n"}


class Fixture(BaseHTTPRequestHandler):
    def do_POST(self):
        req = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.server.calls.append(req)
        plan = self.server.plan
        if req.get("tools"):
            getattr(self.server, "check_tools", helpers["check_decision_tools"])(req, json.loads(req["messages"][-1]["content"]))
        scope = json.loads(req["messages"][-1]["content"]) if req["messages"][-1]["role"]!="tool" else {"tool_result":req["messages"][-1]["content"]}
        if work := scope.get("worker_state"):
            if hasattr(self.server, "coordinate"):
                plan = self.server.coordinate(scope)
            elif any(i["state"] in ("running","open") for i in work["intents"]):
                plan = "wait_work", {"summary":"waiting for concurrent work", "wait_work":True}
            elif any(i["state"] == "waiting" for i in work["intents"]):
                assert "execute_plan" not in {t["function"]["name"] for t in req["tools"]}
                plan = "request_input", {"wait": "\n".join(i["question"] for i in work["intents"] if i["state"] == "waiting")}
            else:
                plan = "execute_plan", {"summary":"independent proposals ready", "execute":True, "more":work["more"]}
        elif scope.get("evidence"):
            assert req["model"] == "audit"
            evidence = json.loads(req["messages"][-1]["content"])
            value = evidence["artifact_excerpts"][0]
            plan = "review_evidence", {"decision": "pass" if value["text"] == "OK" else "fail",
                    "reason": "require exact OK", "cites": [value["evidence_id"]]}
        elif (review := scope.get("goal_review")):
            files = review["delivery"]
            if "wrong" in files.values():
                plan = {"gaps": ["answer must be OK"]}
            else:
                proofs = []
                for target in review["targets"]:
                    name = target if target in files else next(iter(files))
                    quote = files[name]
                    if quote == "Review by line":
                        quote = "Review paraphrase"
                    elif quote == "[L1] Review by line":
                        quote = "[L1]"
                    proofs.append(dict(target=target, evidence_id=name, quote=quote, reason="verified result"))
                plan = "prove_goal", {"proofs": proofs, "gaps":[]}
        elif callable(plan):
            plan = plan(scope)
        response = {"id": "audit", "model": "audit", "object": "chat.completion",
                    "usage": {"prompt_tokens": 100, "completion_tokens": 50, "total_tokens": 150},
                    "choices": [{"index": 0, "finish_reason": "stop", "message": {
                        "role": "assistant", "content": plan if isinstance(plan, str) else json.dumps(plan)}}]}
        if isinstance(plan, tuple):
            name, arguments = plan
            if name == "truncated":
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", "100")
                self.end_headers()
                self.wfile.write(b'{"choices":[')
                self.close_connection = True
                return
            if name == "unsupported":
                self.send_error(400, "Tools are not supported")
                return
            assert name in {t["function"]["name"] for t in req["tools"]}
            response["choices"][0] = {"index": 0, "finish_reason": "tool_calls", "message": {
                "role": "assistant", "content": "private commentary",
                "tool_calls": [{"id": "decision", "type": "function", "function": {
                    "name": name, "arguments": json.dumps(arguments)}}]}}
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        try:
            self.wfile.write(json.dumps(response).encode())
        except BrokenPipeError:
            assert scope.get("goal") == "obsolete"

    def log_message(self, *_):
        pass


def observe(client, model):
    password = secrets.token_hex(16)
    for path in ("setup", "sessions"):
        client.post("/api/v1/" + path, {"password": password})
    p = "/api/v1/projects"
    p += "/" + client.post(p, {"name": "T06 audit"})["id"]
    print("Initial tasks", len(client.items(p + "/tasks")), "model calls", len(model.calls))
    ids = [client.post(p + "/uploads", data, name=f"{i}.csv")["id"] for i, data in enumerate(inputs)]
    draft = {"goal": "按 order_id 合并两份订单，冲突行单列并保留各自来源", "input_versions": ids,
             "outputs": list(expected), "criteria": [{"key": "coverage", "kind": "assertion",
                                                       "validator": "orders.reconcile", "required": True}]}
    step = {"key": "merge", "operation": "merge_csv", "column": "order_id",
            "inputs": ["input:" + i for i in ids], "outputs": list(expected)}
    model.plan = [step]
    preview = client.post(p + "/planner/preview", draft, 200)
    print("Preview calls", len(model.calls), "payload keys",
          sorted(json.loads(model.calls[-1]["messages"][-1]["content"])),
          "tools", len(model.calls[-1].get("tools", [])))
    saved = client.post(p + "/tasks", dict(draft, steps=preview))
    bare = client.post(p + "/tasks", draft)

    def trial(label, task, mode="auto", existing=None):
        before = len(model.calls)
        run = existing or helpers["start"](client, p, task, mode)
        for _ in range(400):
            state = client.request(run)["state"]
            if state not in ("queued", "planning", "running", "evaluating"):
                break
            time.sleep(.05)
        else:
            raise TimeoutError(run)
        events = [e["kind"] for e in client.items(run + "/timeline")]
        print(label, mode, state, "model calls", len(model.calls) - before,
              "ledger", len(client.items(run + "/model-calls")), "events", events)
        files = {a["name"]: client.request(run + "/artifacts/" + a["name"], raw=True).decode()
                 for a in client.request(run + "/artifacts")}
        if files:
            result = {name: files.get(name) for name in expected}
            print("T06 match", result == expected, "" if result == expected else result)
        for review in client.items(run + "/reviews"):
            print("program_passed", review["program_passed"], "checks", review["evidence"]["checks"])

        if state == "completed":
            assert all(files.get(k) == v for k, v in expected.items()), (label, files)
        return state, events, run

    # Planner declares input and output ownership. Only the Worker proposes operations.
    def assign(q, outputs=None, goal="merge orders"):
        return {"workers": [{"key": "delivery", "goal": goal, "input_versions": q.get("input_versions", []),
                             "outputs": outputs or q["outputs"]}]}

    def delivery(q):
        return assign(q) if q["planning_state"]["role"] == "planner" else [step]

    model.plan = delivery
    for task, name in [(saved, "saved"), (bare, "no_steps")]:
        for mode in ("execute", "auto"):
            if mode == "execute" and name == "no_steps":
                client.post(p + "/tasks/" + task["id"] + "/runs", {"task_revision": 1, "mode": mode}, 422)
                continue
            assert trial(name, task, mode)[0] == "completed"
    # Mirror the workbench's saved-template edit with only the goal changed.
    edited = dict(saved["definition"], goal="不要再合并订单，改为只交付金额汇总 total.txt")
    client.request(p + "/tasks/" + saved["id"], 422, "PATCH", edited,
                              revision=saved["revision"])
    assert client.request(p + "/tasks/" + saved["id"])["revision"] == 1
    model.plan = lambda q: assign(q, ["stage.csv", *expected]) if q["planning_state"]["role"] == "planner" else [{"key": "stage", "operation": "copy", "inputs": step["inputs"][:1],
                   "outputs": ["stage.csv"]},
                  dict(step, inputs=["artifact:stage.csv", step["inputs"][1]])]
    assert trial("dependent_steps", bare)[0] == "completed"
    model.plan = [dict(step, inputs=[step["inputs"][0]] * 2)]
    bad = client.post(p + "/tasks", dict(draft, steps=model.plan))
    state, events, path = trial("duplicate_A", bad)
    assert state == "awaiting_input" and not client.items(path + "/reviews")[0]["program_passed"]
    invalid = model.plan
    model.plan = lambda q: assign(q) if q["planning_state"]["role"] == "planner" else invalid
    state, events, path = trial("repeated_invalid", bare)
    assert state == "waiting" and events.count("step.claimed") == 1
    assert client.request(path + "/model-calls")["wait"]["reason"] == "unchanged_rejected_proposal"
    def bad_column(q):
        if q["planning_state"]["role"] == "planner":
            return assign(q, goal="correct column" if q.get("feedback") else "first try")
        return [dict(step, column="missing_key")] if q["goal"] == "first try" else [step]
    model.plan = bad_column
    state, events, path = trial("bad_column", bare)
    assert state == "completed" and events.count("run.replanning") == 1
    model.plan = lambda q: assign(q) if q["planning_state"]["role"] == "planner" else "Here is the requested plan.\n```json\n" + json.dumps({"steps": [step]}) + "\n```"
    assert trial("single_fence", bare)[0] == "completed"
    for problem, first in [
        ("invalid_planner_json", "not a valid plan"),
        ("delegate_required", [step]),
        ("invalid_worker_scope", {"workers": [{"key": "w", "goal": "check", "outputs": ["a.txt"], "input_versions": ["99999"]}]}),
        ("duplicate_output_owner", {"workers": [{"key": key, "goal": "check", "outputs": ["merged.csv"]} for key in ("a", "b")]})
    ]:
        model.plan = lambda q: delivery(q) if q["planning_state"]["role"] == "worker" or problem in q.get("feedback", "") else first
        state, events, path = trial(problem, bare)
        assert state == "completed" and events.count("step.claimed") == 1
        assert len(client.items(path + "/model-calls")) == 4
    # Reproduce the three distinct failures of task 4 without using user data.
    bad = {"workers": [{"key": "w", "inputs": [], "operation": "write_text", "text": "private"}]}
    multiple = "```json\n{}\n```\nprivate\n```json\n{}\n```"
    def interrupted(q):
        state = q["planning_state"]
        if state["attempt"] == 2:
            assert "worker_step_fields" in state["previous_issues"]
        if state["attempt"] == 3:
            assert "multiple_answers" in state["previous_issues"]
        return [bad, multiple, ""][state["attempt"] - 1]
    model.plan = lambda q: delivery(q) if q["planning_state"]["trigger"] in ("empty_followup","delegation") else interrupted(q)
    state,events,recovered=trial("nudge_after_two_format_errors",bare)
    assert state=="completed" and len(client.items(recovered+"/model-calls"))==6
    assert events.count("step.claimed")==1
    model.plan = interrupted
    state, _, failed = trial("interrupted_planner", bare)
    assert state == "waiting"
    view = client.request(failed + "/activity?turns=1")
    assert [view["turns"][c["id"]]["kind"] for c in view["calls"]] == ["worker_step_fields", "multiple_answers", "empty", "empty"]
    assert "private" not in str(view)
    def resumed(q):
        if q["planning_state"]["role"] == "worker":
            return [step]
        assert q["planning_state"]["trigger"] == "resume"
        assert set(q["planning_state"]["previous_issues"]) == {"empty_reply","worker_step_fields","multiple_answers"}
        assert "private" not in str(q)
        return assign(q)
    model.plan = resumed
    helpers["control"](client, failed, "resume")
    helpers["wait_state"](client, failed, "completed")
    assert len(client.items(failed+"/model-calls")) == 7

    before = len(model.calls)
    def no_tools(q):
        if model.calls[-1].get("tools"):
            return "unsupported", {}
        return delivery(q)
    model.plan = no_tools
    assert trial("text_only",bare)[0]=="completed" and len(model.calls)==before+5
    model.plan = []
    assert trial("empty_plan", bare)[0] == "waiting"
    state, _, stuck = trial("retry_cached", bare)
    before = len(model.calls)
    model.plan = delivery
    helpers["control"](client, stuck, "resume")
    helpers["wait_state"](client, stuck, "completed")
    assert len(model.calls) == before + 3
    model.plan = {"read": [step["inputs"][0]]}
    before = len(model.calls)
    assert trial("deny_read", bare)[0] == "waiting" and len(model.calls) == before + 1

    mixed = [ids[0], client.post(p + "/uploads", inputs[1].replace(b"order_id,amount", "订单号,金额".encode()), name="orders.csv")["id"]]
    refs = ["input:" + i for i in mixed]
    def respond(q):
        if q["goal"] == "normalize":
            if "read_results" not in q:
                return {"read": refs[1:]}
            assert list(q["read_results"]) == refs[1:]
            return [{"key": "stage", "operation": "normalize_orders", "inputs": refs[1:], "outputs": ["stage.csv"]}]
        if q["plan_round"] == 1:
            if "read_results" not in q:
                return {"read": refs}
            assert q["read_results"][refs[1]].startswith("订单号,金额")
            return {"workers": [{"key": "prep", "goal": "normalize", "input_versions": mixed[1:], "outputs": ["stage.csv"]}], "more": True}
        assert q["verified_artifacts"][0]["name"] == "stage.csv"
        if q["planning_state"]["role"] == "planner":
            if q["plan_round"] == 3:
                assert "orders_input_coverage" in q["feedback"]
            return assign(q)
        if q["plan_round"] == 2:
            return [dict(step, inputs=[refs[0]] * 2)]
        return [dict(step, inputs=[refs[0], "artifact:stage.csv"])]
    def read_then_correct(q):
        if q["planning_state"]["role"] == "worker": return [step]
        if not q.get("read_results"):
            return "read_files", {"read":[step["inputs"][0]]}
        assert step["inputs"][0] in q["read_results"]
        if q["planning_state"]["attempt"]==1:
            return "bad reply"
        return assign(q)
    model.plan = read_then_correct
    read_task = client.post(p+"/tasks",dict(draft,allow_model_read=True))
    state, _, read_path = trial("preserve_read_on_correction",read_task)
    assert state=="completed" and len(client.items(read_path+"/model-calls"))==5
    def repeated_read(q):
        if q["planning_state"]["role"] == "worker": return [step]
        if q["planning_state"]["attempt"] == 1:
            return {"read": [step["inputs"][0]]}
        assert list(q["read_results"]) == step["inputs"][:1]
        assert "invalid_read_request" in q["planning_state"]["previous_issues"]
        return assign(q)
    model.plan = repeated_read
    state, _, read_path = trial("repeated_read", read_task)
    assert state == "completed" and len(client.items(read_path + "/model-calls")) == 5
    model.plan = respond
    scoped = dict(draft, input_versions=mixed, allow_model_read=True, workers=1)
    queued = client.post(p + "/tasks/auto", scoped, key="launch")
    assert client.post(p + "/tasks/auto", scoped, key="launch")["id"] == queued["id"]
    state, events, path = trial("decompose_repair", None, existing=p + "/runs/" + queued["id"])
    assert state == "completed" and events.count("run.replanning") == 2 and events.count("step.claimed") == 3
    assert len(client.items(path + "/model-calls")) == 11
    assert client.request(path)["plan_round"] == 3
    assert len(client.items(path + "/reviews")) == 2
    assert any(item["run_id"] == queued["id"] and item["done"] == item["total"] == 2 for item in client.request("/api/v1/activity"))
    assert client.items(p + "/runs")[-1]["id"] == queued["id"]
    assert len([s for s in client.items(path + "/agents") if s["path"] == "main"]) == 1
    model.plan = lambda q: (delivery(q) if q["planning_state"]["role"] == "worker" or "proceed" in q.get("owner_hints", []) else {"wait": "need owner guidance"})
    state, _, path = trial("main_guidance", bare)
    assert state == "waiting"
    assert len(client.items(path + "/model-calls")) == 2
    main = next(s for s in client.items(path + "/agents") if s["path"] == "main")
    inbox = path + "/agents/" + main["id"] + "/messages"
    waiting = client.request(path)
    assert waiting["reply_resumes"]
    answer = {"body":"proceed","reply_revision":waiting["revision"]}
    assert client.post(inbox, answer, key="reply-first")["resumed"]
    helpers["wait_state"](client, path, "completed")
    assert client.items(inbox)[0]["context_round"] == 1
    resumed_state = json.loads(model.calls[-3]["messages"][-1]["content"])["planning_state"]
    assert "previous_input_request" in resumed_state["previous_issues"]
    assert "proposed_question" not in resumed_state
    assert not client.post(inbox,answer,key="reply-first").get("resumed")
    assert len(client.items(inbox))==1
    # A replay of an earlier message must never answer the next question.
    model.plan=lambda q: {"wait":"need more evidence"}
    state,_,paused=trial("new_question",bare)
    current=client.request(paused)
    main=next(s for s in client.items(paused+"/agents") if s["path"]=="main")
    inbox=paused+"/agents/"+main["id"]+"/messages"
    body={"body":"first","reply_revision":current["revision"]}
    assert client.post(inbox,body,key="one")["resumed"]
    current=helpers["wait_state"](client,paused,"waiting")
    assert not client.post(inbox,body,key="one").get("resumed")
    assert not client.post(inbox,body,key="stale").get("resumed")
    assert client.request(paused)["revision"]==current["revision"]
    helpers["control"](client,paused,"pause")
    assert not client.post(inbox,{"body":"stay paused"}).get("resumed")
    assert client.request(paused)["state"]=="paused"
    client.post(p + "/tasks/auto", dict(draft, planning_budget_micros=1), 400)
    client.request(p + "/budgets", 404, raw=True)
    client.request(paused + "/approvals", 404, raw=True)
    def reply(q):
        if q["planning_state"]["role"] == "planner":
            return assign(q, ["answer.txt"], "OK" if any(issue in q.get("feedback","") for issue in ("text_target_mismatch", "require exact OK")) else "wrong")
        return [{"key": "reply", "operation": "write_text", "outputs": ["answer.txt"], "text": q["goal"]}]
    goal = {"goal": "Reply OK", "outputs": ["answer.txt"]}
    def open_work(q):
        if q["planning_state"]["role"] == "planner":
            answer = "OK v2" if "owner_rework" in q.get("feedback", "") else (
                "OK" if "answer must be OK" in q.get("feedback", "") else "wrong")
            return "add_intent", {"workers":[{"key":"writer", "goal":answer, "outputs":["answer.txt"]}]}
        return "submit_steps", {"steps":[{"key":"write","operation":"write_text","text":q["goal"],"outputs":q["outputs"]}]}
    model.plan = open_work
    for route in ["/tasks", "/tasks/auto"]:
        item = client.post(p + route, goal)
        run = helpers["start"](client, p, item) if route == "/tasks" else p + "/runs/" + item["id"]
        assert helpers["wait_state"](client, run, "completed")["plan_round"] == 2
        assert client.request(run + "/artifacts/answer.txt", raw=True) == b"OK"
    client.post(p + "/tasks/auto", dict(goal, evaluation={"human":True}), 400)
    current = client.request(run)
    final, rejected = client.items(run + "/reviews")
    assert final["program_passed"] and not rejected["program_passed"]
    assert any(c["key"] == "goal:goal" and c["passed"] for c in final["evidence"]["checks"])
    assert client.request(run+f"/reviews/{rejected['id']}/artifacts/answer.txt",raw=True)==b"wrong"
    client.post(run+"/reviews",{"action":"accept", "note":"override", "evidence_sha256":final["sha256"]},422,revision=current["revision"])
    model.plan = reply
    goal["criteria"] = [{"key": "answer", "kind": "assertion", "validator": "text.equals", "required": True,
                         "output": "answer.txt", "expected": "OK"}]
    run = p + "/runs/" + client.post(p + "/tasks/auto", goal)["id"]
    assert helpers["wait_state"](client, run, "completed")["plan_round"] == 2
    assert client.request(run + "/artifacts/answer.txt", raw=True) == b"OK"
    model.plan = reply
    run = p + "/runs/" + client.post(p + "/tasks/auto", {"goal": "Reply OK", "evaluation": {"judge": True}})["id"]
    assert helpers["wait_state"](client, run, "completed")["plan_round"] == 2
    assert [record["judges_passed"] for record in client.items(run + "/reviews")] == [True, False]
    def native(q):
        if q["goal"]=="pair":
            return "add_intent", {"workers":[{"goal":k,"key":k,"outputs":[k+".txt"]} for k in ["left","right"]]}
        assert q["planning_state"]["role"]=="worker"
        return "submit_steps", {"steps":[{"key":"write","operation":"write_text","text":q["goal"],"outputs":q["outputs"]}]}
    model.plan = native
    pair=p+"/runs/"+client.post(p+"/tasks/auto",{"goal":"pair","workers":2,"outputs":["left.txt","right.txt"]})["id"]
    helpers["wait_state"](client,pair,"completed")
    assert len(client.items(pair+"/model-calls"))==5
    for name in ["left","right"]:
        assert client.request(pair+"/artifacts/"+name+".txt",raw=True)==name.encode()
    assert "private commentary" not in str(client.request(pair+"/activity?turns=1"))
    def both_blocked(q):
        if q["planning_state"]["role"] == "planner":
            return native(q)
        return {"wait": "请确认 " + q["goal"]}
    model.plan = both_blocked
    before = len(model.calls)
    pair = p+"/runs/"+client.post(p+"/tasks/auto",{"goal":"pair","workers":2,"outputs":["left.txt","right.txt"]})["id"]
    pending = helpers["wait_state"](client, pair, "waiting")
    assert pending["wait_reason"] == "请确认 left\n请确认 right" and pending["reply_resumes"]
    # Both workers and the coordinator reconsider their proposed questions.
    # A slower sibling may also cause an intermediate wait_work wake.
    calls = [json.loads(c["messages"][-1]["content"]) for c in model.calls[before:]]
    assert sum(c["planning_state"]["trigger"] == "input_review" for c in calls) == 3
    assert calls[-1]["planning_state"]["proposed_question"] == pending["wait_reason"]
    assert [e["kind"] for e in client.items(pair + "/timeline")].count("run.waiting") == 1
    # Identical task topics and file names in isolated projects. Check what
    # actually reaches the model, including the worker and final proof turn.
    other = "/api/v1/projects/" + client.post("/api/v1/projects",{"name":"isolated"})["id"]
    def deliver(q):
        if q["planning_state"]["role"]=="planner":
            return "add_intent", {"workers":[{"key":"writer","goal":q["goal"],"outputs":["comparison.md"]}]}
        return "submit_steps",{"steps":[{"key":"write","operation":"write_text","outputs":["comparison.md"],"text":q["goal"]}]}

    # Neither a planner's preference question nor a worker's should interrupt
    # the run if the assigned work can be completed without the answer.
    def minor(q):
        state = q["planning_state"]
        question = "请指定排版风格" if state["role"] == "planner" else "请指定标题"
        if state["attempt"] == 1:
            return "request_input", {"wait": question}
        assert state["trigger"] == "input_review" and state["proposed_question"] == question
        assert question not in model.calls[-1]["messages"][0]["content"]
        return deliver(q)
    model.plan = minor
    auto = p + "/runs/" + client.post(p + "/tasks/auto", {"goal": "整理为简短说明"})["id"]
    helpers["wait_state"](client, auto, "completed")
    assert not any(e["kind"] == "run.waiting" for e in client.items(auto + "/timeline"))
    assert len(client.items(auto + "/model-calls")) == 6
    assert client.request(auto + "/artifacts/comparison.md", raw=True).decode() == "整理为简短说明"

    def essential(q):
        if q["planning_state"]["trigger"] == "input_review":
            return {"wait": "请确认产品全名"}
        return {"wait": "请提供产品全名、价格、格式"}
    model.plan = essential
    blocked = p + "/runs/" + client.post(p + "/tasks/auto", {"goal": "核对同名产品"})["id"]
    pending = helpers["wait_state"](client, blocked, "waiting")
    assert pending["reply_resumes"] and pending["wait_reason"] == "请确认产品全名"
    assert len(client.items(blocked + "/model-calls")) == 2
    assert not client.request(blocked + "/artifacts")
    def automatic(base,goal,definition=None):
        model.plan=deliver
        item=client.post(base+"/tasks/auto",dict({"goal":goal},**(definition or {})))
        location=base+"/runs/"+item["id"]
        return location
    by_line = automatic(p, "Review by line")
    helpers["wait_state"](client, by_line, "completed")
    assert len(client.items(by_line + "/model-calls")) == 5
    assert [e["kind"] for e in client.items(by_line + "/timeline")].count("step.claimed") == 1
    assert client.request(by_line + "/artifacts/comparison.md", raw=True) == b"Review by line"
    secret="PROJECT_TWO_UNIQUE_RESULT"
    out=automatic(other,"原机器人清单 "+secret)
    foreign=helpers["wait_state"](client,out,"completed")["task_id"]
    baseline=automatic(p,"原机器人清单 Alpha Beta")
    local=helpers["wait_state"](client,baseline,"completed")["task_id"]
    # Task 8 wording used to miss automatic project recall. Neither the
    # planner nor its worker should have to ask for the list.
    description = "请把项目中已经分析过的智能机器人清单和其他harness进行对比"
    before = len(model.calls)
    reuse = automatic(p, "给出分析报告", {"description": description})
    helpers["wait_state"](client, reuse, "completed")
    for call in model.calls[before:]:
        context = json.loads(call["messages"][-1]["content"])["research_context"]
        assert context["history_status"] == "available" and "Alpha Beta" in str(context)
        assert not context.get("searched") and secret not in str(context)

    # Reproduce the follow-up {"wait":"user"} after a worker question.
    # The planner can still search, steer and prove the result in this run.
    def needs_list(q):
        if q["planning_state"]["role"] == "planner":
            return deliver(q)
        if "Alpha Beta" not in str(q.get("research_context")):
            return {"wait": "请提供原始清单"}
        return deliver(q)

    def recover(q):
        worker = q["worker_state"]["intents"][-1]
        state = q["planning_state"]
        tools = {t["function"]["name"] for t in model.calls[-1]["tools"]}
        if worker["state"] == "done":
            assert "request_input" not in tools and "proposed_question" not in state
            if state["attempt"] == 1:
                duplicate = {"key":"merge", "operation":"write_text", "outputs":["comparison.md"], "text":"duplicate"}
                return {"summary":"conflicting output", "execute":True, "steps":[duplicate]}
            assert "delegate_required" in q["feedback"]
            return "execute_plan", {"summary":"ready", "execute":True}
        assert worker["state"] == "waiting"
        if state["trigger"] == "project_results":
            assert "search_project" not in tools and "Alpha Beta" in str(q["research_context"])
            return "steer_work", {"summary":"found the list","steer":worker["key"],"goal":"use the verified list"}
        if state["attempt"] == 1:
            return "request_input", {"wait":"user"}
        if state["attempt"] == 2:
            assert "invalid_input_question" in state["previous_issues"]
            return {"wait":"请提供原始清单"}
        assert state["trigger"] == "input_review" and state["proposed_question"] == "请提供原始清单"
        assert "planning_state.proposed_question" in model.calls[-1]["messages"][0]["content"]
        return "search_project", {"search":"任务 #"+local}

    model.plan, model.coordinate = needs_list, recover
    recovered = p+"/runs/"+client.post(p+"/tasks/auto",{"goal":"write a short analysis"})["id"]
    helpers["wait_state"](client, recovered, "completed")
    assert not any(e["kind"] == "run.waiting" for e in client.items(recovered + "/timeline"))
    assert client.request(recovered + "/artifacts/comparison.md", raw=True) == b"use the verified list"
    assert "Alpha Beta" in json.loads(model.calls[-1]["messages"][-1]["content"])["research_context"]["project_results"][0]["text"]
    del model.coordinate
    before=len(model.calls)
    follow=automatic(p,"继续对比之前任务中的原机器人清单，增加 Gamma")
    helpers["wait_state"](client,follow,"completed")
    for call in model.calls[before:]:
        data=json.loads(call["messages"][-1]["content"])
        assert secret not in str(data)
        history=data["research_context"]["project_results"]
        assert any(h["task_id"]==local and "Alpha Beta" in h["text"] and h["completed"] for h in history)
    assert "project.provisional" not in str(client.request(follow+"/activity?turns=1"))
    # Replay a planner confusing context with an upload. The worker must
    # receive the verified text, without any new file access.
    def confused(q):
        op, data = deliver(q)
        if op == "add_intent":
            item = q["research_context"]["project_results"][0]
            data["workers"][0]["input_versions"] = [item["run_id"], item["name"]]
        else:
            assert not q.get("input_versions") and "Alpha Beta" in str(q["research_context"])
        return op, data
    model.plan = confused
    fixed = p + "/runs/" + client.post(p+"/tasks/auto",{"goal":"核对任务 #"+local+" 原清单"})["id"]
    helpers["wait_state"](client, fixed, "completed")
    assert len(client.items(fixed+"/model-calls")) == 4
    # Optional live public HTML, still using a local model and an isolated DB.
    if url := os.environ.get("AEGISS_AUDIT_PUBLIC_PAGE"):
        def linked(q):
            if not q.get("research_context", {}).get("public_pages"):
                return {"wait":"请提供官网"}
            assert q["research_context"]["public_pages"][0]["url"] == url
            return deliver(q)
        model.plan = linked
        linked_run = p + "/runs/" + client.post(p+"/tasks/auto",{"goal":"提炼页面"})["id"]
        waiting = helpers["wait_state"](client, linked_run, "waiting")
        main = next(a for a in client.items(linked_run+"/agents") if a["path"] == "main")
        assert client.post(linked_run+"/agents/"+main["id"]+"/messages",
                           {"body":"官网网址是"+url,"reply_revision":waiting["revision"]})["resumed"]
        helpers["wait_state"](client, linked_run, "completed")
        assert "source.extracted" in str(client.request(linked_run+"/activity"))
        assert url in str(json.loads(model.calls[-1]["messages"][-1]["content"])["research_context"]["public_pages"])
    before=len(model.calls)
    blocked=automatic(p,"读取任务 #"+foreign+" 原机器人清单")
    helpers["wait_state"](client,blocked,"completed")
    for call in model.calls[before:]:
        data=json.loads(call["messages"][-1]["content"])
        assert secret not in str(data) and not data["research_context"].get("project_results")
    client.post(p+"/tasks/auto",{"goal":"attach foreign task","options":{"name":"isolation","related":[foreign]}},404)
    def lookup(q):
        if q["planning_state"]["trigger"] == "start":
            return {"wait":"请提供原始清单"}
        if q["planning_state"]["role"]=="planner" and q["planning_state"]["trigger"]!="project_results":
            assert q["planning_state"]["trigger"] == "input_review"
            return "search_project",{"search":"任务 #"+local}
        assert "Alpha Beta" in str(q["research_context"])
        return deliver(q)
    model.plan=lookup
    searched=p+"/runs/"+client.post(p+"/tasks/auto",{"goal":"create a small file"})["id"]
    helpers["wait_state"](client,searched,"completed")
    def intermediate(q):
        op, data = deliver(q)
        if op=="add_intent": data["more"]=True
        return op, data
    model.plan=intermediate
    ready=p+"/runs/"+client.post(p+"/tasks/auto",{"goal":"one complete report"})["id"]
    helpers["wait_state"](client,ready,"completed")
    assert len(client.items(ready+"/model-calls"))==4
    assert [e["kind"] for e in client.items(ready+"/timeline")].count("step.claimed")==1
    assert client.request(ready+"/artifacts/comparison.md",raw=True)==b"one complete report"
    print("Main reply, retired budget and approval routes, proof, rework, worker tools, historical lookup, intermediate proof and project isolation passed.")


def isolated(check, executable=None, extra_env=None):
    with tempfile.TemporaryDirectory(prefix="aegiss-audit-", dir="/tmp") as directory:
        work = Path(directory)
        binary = work / "aegiss"
        if executable:
            shutil.copy2(executable, binary)
        else:
            subprocess.run(["go", "build", "-o", binary, "./cmd/aegiss"], cwd=ROOT, check=True)
        pg = ["pg_ctl", "-D", work / "pg"]
        subprocess.run(["initdb", "-D", work / "pg", "-A", "trust", "--locale=C", "-E", "UTF8"],
                       check=True, stdout=subprocess.DEVNULL)
        subprocess.run(pg + ["-l", work / "postgres.log", "-o", f"-k {work} -h '' -p 55419", "start"], check=True)
        try:
            with ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as model:
                model.calls = []
                threading.Thread(target=model.serve_forever, daemon=True).start()
                with socket.socket() as listener:
                    listener.bind(("127.0.0.1", 0))
                    addr = f"127.0.0.1:{listener.getsockname()[1]}"
                env = dict(PATH=os.environ["PATH"], HOME=str(work),
                           AEGISS_PG_DSN=f"postgresql:///postgres?host={work}&port=55419",
                           AEGISS_LLM_PROVIDER="openai", AEGISS_LLM_MODEL="audit",
                           OPENAI_API_KEY="local-test", AEGISS_LLM_API_KEY="local-test",
                           AEGISS_LLM_BASE_URL=f"http://127.0.0.1:{model.server_port}/v1")
                env.update(extra_env or {})
                if os.environ.get("AEGISS_AUDIT_PUBLIC_PAGE"):
                    env["AEGISS_PUBLIC_DNS_FALLBACK"] = os.environ.get("AEGISS_PUBLIC_DNS_FALLBACK", "")
                client = Client("http://" + addr, timeout=10)
                service = subprocess.Popen([binary, "-addr", addr, "-data", work / "data"], cwd=work, env=env)
                try:
                    for _ in range(100):
                        if service.poll() is not None:
                            raise RuntimeError("service exited")
                        try:
                            if client.request("/api/health")["setup_required"]:
                                break
                        except OSError:
                            pass
                        time.sleep(.1)
                    else:
                        raise TimeoutError("fresh setup")
                    check(client, model, work, "http://" + addr)
                finally:
                    service.terminate()
                    service.wait(10)
                    model.shutdown()
        finally:
            subprocess.run(pg + ["-m", "fast", "stop"], check=True)


if __name__ == "__main__":
    isolated(lambda client, model, *_: observe(client, model))
