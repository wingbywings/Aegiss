"""Recover incomplete model responses without replaying successful sibling work."""
from collections import Counter
from pathlib import Path
import runpy
import secrets
import threading

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))


def check(client, model, *_):
    password = secrets.token_hex(16)
    for action in ("setup", "sessions"):
        client.post("/api/v1/" + action, {"password": password})
    home = "/api/v1/projects/" + client.post("/api/v1/projects", {"name": "Recovery"})["id"]
    audit["helpers"]["use_nonstreaming_fixtures"](client)
    counts = Counter()
    release = threading.Event()

    def plan(q):
        goal = q["goal"]
        counts[goal] += 1
        if q["planning_state"]["role"] == "planner":
            if counts[goal] == 1:
                if goal == "empty":
                    return []
                return "truncated", {}
            return "add_intent", {"workers": [{"key": key, "goal": key, "outputs": [key + ".txt"]}
                                              for key in ("fast", "slow")]}
        if goal == "slow":
            if scenario == "sibling":
                assert release.wait(25)
        elif goal == "fast":
            if scenario == "sibling" or counts[goal] == 1:
                return "truncated", {}
            if scenario == "empty" and counts[goal] == 2:
                return {"read": ["input:slow.txt"]}
            if scenario == "empty":
                assert "invalid_upload_reference" in q["planning_state"]["previous_issues"]
                assert "read_results" not in q
        return "write_text", {"key": "save", "outputs": q["outputs"], "text": goal}

    def coordinate(q):
        items = {i["key"]: i for i in q["worker_state"]["intents"]}
        if items["fast"]["state"] == "blocked":
            assert items["fast"]["failure"] == "model_transient"
            if items["slow"]["state"] == "running":
                counts["missed_round"] += 1
                if counts["missed_round"] == 3:
                    release.set()
                return "truncated", {}
            assert items["slow"]["state"] == "done"
            return "steer_work", {"summary": "use sibling evidence", "steer": "fast", "goal": "recovered"}
        if items["fast"]["state"] == "running" or items["slow"]["state"] == "running":
            return "wait_work", {"summary": "wait for results", "wait_work": True}
        return "execute_plan", {"execute": True, "summary": "approve"}

    model.plan, model.coordinate = plan, coordinate
    for scenario in ("sibling", "empty"):
        counts.clear()
        task = client.post(home + "/tasks/auto", {"goal": scenario, "workers": 2, "outputs": ["fast.txt", "slow.txt"]})
        path = home + "/runs/" + task["id"]
        audit["helpers"]["wait_state"](client, path, "completed", timeout=45)
        events = [e["kind"] for e in client.items(path + "/timeline")]
        assert "run.waiting" not in events and events.count("step.claimed") == 2, events
        assert counts["slow"] == 1 and counts["fast"] == 3 and counts[scenario] == 2, counts
        failures = [c for c in client.items(path + "/model-calls") if c.get("reason") == "model_transient"]
        assert len(failures) == (7 if scenario == "sibling" else 1), failures
        assert client.request(path + "/artifacts/slow.txt", raw=True) == b"slow"
        assert client.request(path + "/artifacts/fast.txt", raw=True) == (b"recovered" if scenario == "sibling" else b"fast")
    print("Planner and worker dropouts, sibling isolation, empty plan and invalid upload correction passed.")


if __name__ == "__main__":
    audit["isolated"](check)
