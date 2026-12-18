"""Planner wakeups, late cancellation, custom worker bindings and text denial."""
from pathlib import Path
import json
import runpy
import secrets
import time

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))
wait = audit["helpers"]["wait_state"]


def check(client, model, *_):
    password = secrets.token_hex(16)
    for path in ("setup", "sessions"):
        client.post("/api/v1/" + path, {"password": password})
    p = "/api/v1/projects"
    p += "/" + client.post(p, {"name": "Intent scheduling"})["id"]
    roles = p + "/roles"
    bindings = client.request(roles)
    catalog = bindings["catalog"]
    available = bindings["available"]
    assert len(set(available)) == len(available)
    for kind, defaults in catalog.items():
        assert set(defaults) < set(available)
        role = dict(key="custom." + kind, kind=kind, label=kind, tools=available)
        client.post(roles, role, 422)
        allowed = bindings["allowed"][kind]
        assert set(defaults) <= set(allowed)
        assert client.post(roles, dict(role, tools=allowed))["tools"] == allowed
        if kind in ("planner", "subplanner"):
            assert not set(allowed).intersection({"playwright_cli", "write_text", "submit_steps", "read_public", "use_skill"})
    assert "execute_plan" in catalog["planner"] and "execute_plan" not in catalog["worker"]
    custom = dict(key="worker.1", kind="worker", label="Writer", tools=["write_text"])
    for bad in [["missing"], ["write_text"] * 2]:
        client.post(roles, dict(custom, tools=bad), 422)
    assert client.post(roles, custom)["tools"] == ["write_text"]
    assert next(i for i in client.items(roles) if i["key"] == "worker.1")["tools"] == ["write_text"]

    config = client.request(p + "/tools")
    assert config["available"] == available and config["catalog"] == catalog
    assert config["parameters"]["write_text"]["text"]["type"] == "string"
    for param in [{"fake": {"description": "bad"}}, {"text": {"default": True}},
                  {"outputs": {"default": ["wrong.txt"]}}]:
        client.request(p + "/tools", 422, "PUT", {"write_text": {"parameters": param}}, revision=config["revision"])
    options = {"write_text": {"description": "Custom writer instructions",
                              "parameters": {"text": {"description": "Delivery body", "default": "extra"}}}}
    assert client.request(p + "/tools", 200, "PUT", options, revision=config["revision"])["settings"] == options
    client.request(p + "/tools", 412, "PUT", options, revision=config["revision"])
    client.request(p + "/tools", 422, "PUT", {"missing": {}}, revision=2)

    def check_tools(request, scope):
        if scope.get("goal","").startswith("unit ") and len(request["tools"]) == 1:
            assert request["tools"][0]["function"]["name"] == "write_text"
        elif scope.get("goal") in {"first", "corrected", "restricted"}:
            assert [t["function"]["name"] for t in request["tools"]] == ["write_text"]
        else:
            audit["helpers"]["check_decision_tools"](request, scope)
    model.check_tools = check_tools

    def intent(key, goal):
        return dict(key=key, goal=goal, outputs=[key + ".txt"])

    def start(goal):
        return p + "/runs/" + client.post(p + "/tasks/auto", {"goal": goal, "workers": 2})["id"]

    def produce(q):
        if q["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [intent("one", "first"), intent("slow", "obsolete")]}
        if q["goal"] == "obsolete":
            time.sleep(2)
        args = {"key": "write", "outputs": q["outputs"]}
        if q["goal"] != "extra":
            args["text"] = q["goal"]
        return "write_text", args

    def coordinate(q):
        w = q["worker_state"]
        keys = {i["key"]: i["state"] for i in w["intents"]}
        if keys["slow"] != "stopped":
            assert keys == {"one": "done", "slow": "running"}, keys
            return "kill_work", {"summary": "stop obsolete work", "kill": "slow"}
        if w["intents"][0]["goal"] == "first":
            return "steer_work", {"summary": "redirect first", "steer": "one", "goal": "corrected"}
        if "extra" not in keys:
            return "add_intent", {"summary": "add missing result", "workers": [intent("extra", "extra")]}
        if not w.get("worker_output"):
            return "get_worker_output", {"summary": "inspect additional work", "inspect": "extra"}
        assert w["worker_output"][0]["text"] == "extra"
        return "execute_plan", {"summary": "deliver both results", "execute": True}

    model.plan, model.coordinate = produce, coordinate
    run = start("prepare separate files")
    wait(client, run, "completed")
    assert all(not c["pricing"]["priced"] and "reserved_micros" not in c for c in client.items(run + "/model-calls"))
    detail = client.request(run + "/activity?turns=1")
    assert {s["role"] for s in detail["sessions"] if s.get("step")} == {"worker"}
    assert {s["path"] for s in detail["sessions"] if s["state"] == "interrupted"} == {"planner/slow"}
    assert len([s for s in detail["sessions"] if s.get("step")]) == 2
    assignments = [s for s in detail["sessions"] if s["role"] == "worker" and not s.get("step")]
    assert [s["path"] for s in assignments] == ["planner/one", "planner/slow", "planner/extra"]
    assert assignments[0]["worker_goal"] == "corrected"
    assert len([c for c in detail["calls"] if c["session"] == assignments[0]["id"]]) == 2
    assert any(e["session"] == assignments[0]["id"] and e["kind"] == "intent.steered" for e in detail["trace"])
    assert len({s["worker_id"] for s in assignments}) == 3
    for name, expected in [("one", b"corrected"), ("extra", b"extra")]:
        assert client.request(run + "/artifacts/" + name + ".txt", raw=True) == expected
    for request in model.calls:
        scope = json.loads(request["messages"][-1]["content"])
        prompt = request["messages"][0]["content"]
        if scope.get("worker_state"):
            assert "已创建并排队" in prompt
        elif scope.get("planning_state", {}).get("intent_only"):
            assert "不限制创建总数" in prompt and scope["planning_state"]["worker_slots"] == 2
        elif scope.get("planning_state", {}).get("role") == "worker":
            assert "不限制创建总数" not in prompt
        if scope.get("goal") in {"first", "corrected"}:
            assert [t["function"]["name"] for t in request["tools"]] == ["write_text"]
            assert request["tools"][0]["function"]["description"] == "Custom writer instructions"
            field = request["tools"][0]["function"]["parameters"]["properties"]["text"]
            assert field["default"] == "extra" and field["description"] == "Delivery body"
            assert "merge_csv" not in request["messages"][0]["content"]

    # Independent workers may outnumber both slots and the static subplanner tree.
    import threading
    total = 34
    gate = threading.Event()
    started = threading.Event()
    def many(q):
        if q["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [intent("unit"+str(i), "unit "+str(i)) for i in range(total)]}
        if q["goal"] == "unit 1":
            started.set()
        if q["goal"] in {"unit 0", "unit 1"}:
            assert gate.wait(10)
        if q["goal"] != "unit 1":
            assert not q.get("owner_hints")
        body = q["goal"] + " corrected" if q.get("owner_hints") else q["goal"]
        return "write_text", {"key":"write", "text":body, "outputs":q["outputs"]}
    del model.coordinate
    model.plan = many
    queued = start("independent goals")
    for _ in range(100):
        activity = client.request(queued+"/activity?turns=1")
        entries = [s for s in activity["sessions"] if s["role"] == "worker" and not s.get("step")]
        if sum(s.get("worker_state")=="running" for s in entries)==2:
            break
        time.sleep(.05)
    assert [s["worker_state"] for s in entries] == ["running"]*2 + ["open"]*(total-2), entries
    assert len({s["worker_id"] for s in entries})==total
    assert started.wait(5)
    inbox = queued+"/agents/"+entries[1]["id"]+"/messages"
    client.post(inbox, {"body":"Correct the wording for unit 1."})
    gate.set()
    wait(client,queued,"completed")
    sessions = client.request(queued+"/activity?turns=1")["sessions"]
    assert len({s["worker_id"] for s in sessions if s.get("step")})==total
    assert len(client.request(queued+"/artifacts"))==total
    assert client.request(queued+"/artifacts/unit1.txt",raw=True)==b"unit 1 corrected"
    assert [s["id"] for s in sessions if s.get("path")=="planner/unit1" and not s.get("step")]==[entries[1]["id"]]

    # A single worker, followed by an inspect and an approval. Only
    # one file operation may be dispatched, under the original worker role.
    calls = []
    def writer(q):
        calls.append(q["planning_state"]["role"])
        if calls[-1] == "planner":
            return "add_intent", {"workers":[intent("one","first")]}
        return "write_text", {"key":"report","outputs":["one.txt"],"text":"original"}
    def echo(q):
        if not q["worker_state"].get("worker_output"):
            return "get_worker_output", {"inspect":"one","summary":"inspect"}
        return "execute_plan", {"execute":True, "summary":"publish"}
    model.plan,model.coordinate=writer,echo
    single=start("accept the worker delivery")
    wait(client,single,"completed")
    assert calls == ["planner","worker"]
    sessions=client.request(single+"/activity")["sessions"]
    ops=[s for s in sessions if s.get("step")]
    assert len(ops)==1 and ops[0]["role_key"]=="worker.1" and ops[0]["worker_slot"]==1
    assert ops[0]["parent"]==next(s["id"] for s in sessions if s["path"]=="planner/one")
    assert client.request(single+"/artifacts/one.txt",raw=True)==b"original"

    attempts=[]
    def conflict(q):
        attempts.append(time.monotonic())
        if len(attempts)>1:
            assert "delegate_required" in q["feedback"]
        return {"execute":True,"summary":str(len(attempts)),"steps":[
            {"key":"report","operation":"write_text","outputs":["one.txt"],"text":"changed"}]}
    calls.clear()
    model.coordinate=conflict
    interrupted=start("preserve a worker delivery")
    assert wait(client,interrupted,"waiting")["wait_reason"]=="delegate_required"
    assert len(attempts)==2 and attempts[1]-attempts[0]>=3
    assert not client.request(interrupted+"/artifacts")
    assert "worker_drafts" not in str(client.items(interrupted+"/agents"))
    def approve(q):
        assert q["planning_state"]["trigger"]=="worker_recovered"
        assert q["worker_state"]["intents"][0]["state"]=="done"
        return "execute_plan", {"execute":True,"summary":"use worker result"}
    model.coordinate=approve
    audit["helpers"]["control"](client, interrupted, "resume")
    wait(client,interrupted,"completed")
    assert calls==["planner","worker"],calls
    recovered = client.request(interrupted+"/activity")
    assert any(t["kind"]=="proposal.recovered" for t in recovered["trace"])
    restored = [s for s in recovered["sessions"] if s["path"]=="planner/one" and not s.get("step")]
    assert len(restored)==2 and {s["worker_id"] for s in restored}=={restored[0]["id"]}
    assert client.request(interrupted+"/artifacts/one.txt",raw=True)==b"original"
    del model.coordinate
    def bypass(q):
        if q["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [intent("one", "restricted")]}
        return [{"key": "bad", "operation": "copy", "inputs": ["input:1"], "outputs": ["one.txt"]}]
    model.plan = bypass
    def rejected(q):
        current = q["worker_state"]["intents"][-1]
        assert current["state"] == "blocked" and current["failure"] == "invalid_worker_proposal"
        names = {t["function"]["name"] for t in model.calls[-1]["tools"]}
        assert not names.intersection({"request_input", "execute_plan"})
        return {"wait":"user"}
    model.coordinate = rejected
    blocked = start("test text fallback")
    stopped = wait(client, blocked, "waiting")
    assert not stopped.get("reply_resumes") and stopped["wait_reason"] == "invalid_tool"
    assert not client.request(blocked + "/artifacts")
    def retry(q):
        item = q["worker_state"]["intents"][-1]
        if item["state"] == "blocked":
            return "steer_work", {"summary":"correct the proposal", "steer":item["key"], "goal":"corrected"}
        assert item["state"] == "done"
        return "execute_plan", {"summary":"ready", "execute":True}
    model.coordinate = retry
    model.plan = lambda q: produce(q) if q["goal"] == "corrected" else bypass(q)
    fixed = start("recover rejected worker proposal")
    wait(client, fixed, "completed")
    assert client.request(fixed+"/artifacts/one.txt",raw=True) == b"corrected"
    assert not any(e["kind"] == "run.waiting" for e in client.items(fixed + "/timeline"))
    del model.coordinate
    client.request(p + "/tools", 200, "PUT", {"execute_plan": {"disabled": True}}, revision=2)
    blocked = start("test project disable")
    assert wait(client, blocked, "waiting")["wait_reason"] == "tool_denied: execute_plan"
    client.request(p + "/tools", 200, "PUT", {}, revision=3)
    role = dict(key="planner", label="Planner", kind="planner", tools=[])
    assert client.request(roles, 200, "PUT", role, revision=1)["tools"] == []
    blocked = start("test no tools")
    assert wait(client, blocked, "waiting")["wait_reason"] == "tool_denied: execute_plan"
    assert not client.items(blocked + "/model-calls")
    print("Planner kill, steer, add, inspect, execute, proof and per-worker denial passed.")


if __name__ == "__main__":
    audit["isolated"](check)
