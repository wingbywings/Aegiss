"""Exercise browser recovery with a deterministic stdio fixture and an isolated database."""
import os
from pathlib import Path
import runpy
import secrets
import tempfile
import time

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))

# Emulate the Docker CLI only inside the ephemeral test service. No network I/O.
fixture = '''#!/usr/bin/env python3
import json,sys
from pathlib import Path
if sys.argv[1]=="image":
    print("2" if "playwright-cli" in str(sys.argv) else json.dumps({"id":"sha256:"+"1"*64}))
elif sys.argv[1]=="run":
    for line in sys.stdin:
        action=json.loads(line)["action"]
        path=Path("attempts")
        n=int(path.read_text())+1 if path.exists() else 1
        path.write_text(str(n))
        if n!=2:
            sys.exit(73)
        assert action["command"]=="open"
        print(json.dumps({"result":{"url":action["url"],"snapshot":"ready"}}),flush=True)
'''


def check(client, model, work, *_):
    password = secrets.token_hex(16)
    for action in ("setup", "sessions"):
        client.post("/api/v1/" + action, {"password": password})
    home = "/api/v1/projects/" + client.post("/api/v1/projects", {"name": "Recovery"})["id"]
    model.check_tools = lambda *_: None
    siblings = []

    def plan(q):
        if q["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [{"key": k, "goal": k, "outputs": [k + ".txt"]}
                                              for k in ("browse", "sibling")]}
        if q["goal"] == "sibling":
            siblings.append(q["goal"])
            time.sleep(1.5)
        elif q["goal"] == "browse" and not q.get("browser_result"):
            return "playwright_cli", {"browser": {"command": "open", "url": "https://example.org/page?token=HIDDEN"}}
        elif q["goal"] == "browse":
            assert q["browser_result"]["snapshot"] == "ready"
        return "write_text", {"key": "save", "outputs": q["outputs"], "text": "OK"}

    def coordinate(q):
        items = {i["key"]: i for i in q["worker_state"]["intents"]}
        if any(i["state"] in ("open", "running") for i in items.values()):
            return "wait_work", {"summary": "keep sibling", "wait_work": True}
        if items["browse"]["state"] == "blocked":
            assert items["browse"]["failure"] == "browser_session_failed"
            return "steer_work", {"summary": "use existing evidence", "steer": "browse", "goal": "fallback"}
        return "execute_plan", {"summary": "ready", "execute": True}

    model.plan, model.coordinate = plan, coordinate
    for n in (1, 2):
        task = client.post(home + "/tasks/auto", {"goal": f"pair {n}", "workers": 2,
                                                  "outputs": ["browse.txt", "sibling.txt"]})
        path = home + "/runs/" + task["id"]
        audit["helpers"]["wait_state"](client, path, "completed")
        activity = client.request(path + "/activity?turns=1")
        assert "HIDDEN" not in str(activity)
        assert activity["worker_limit"] == 2
        assert len(siblings) == n and int((work / "attempts").read_text()) == n * 2
        failures = [t["metrics"] for t in activity["trace"] if t["kind"] == "browser.failed"]
        assert len(failures) == n and failures[0]["retry"], failures
        assert all(m["exit"] == 73 and m["code"] == "container_exit" for m in failures), failures
        assert sum(bool(m.get("retry")) for m in failures) == 1
        assert client.request(path + "/artifacts/sibling.txt", raw=True) == b"OK"
    print("One recovery, exit status, redaction, worker isolation and sibling delivery passed.")

    if url := os.environ.get("AEGISS_AUDIT_PUBLIC_PAGE"):
        # Optional public fixture. The second worker should see the excerpt
        # without starting a container, even if it runs before the URL owner.
        def reuse(q):
            if q["planning_state"]["role"] == "planner":
                return "add_intent", {"workers": [
                    {"key": "browse", "goal": "summarize " + url, "outputs": ["browse.txt"]},
                    {"key": "sibling", "goal": "context", "outputs": ["sibling.txt"]}]}
            if q["goal"] == "context":
                if not q.get("browser_result"):
                    return "playwright_cli", {"browser": {"command": "open", "url": url}}
                assert q["browser_result"]["notice"] == "shared_public_page"
                assert q["research_context"]["public_pages"][0]["passages"]
            return "write_text", {"key": "save", "outputs": q["outputs"], "text": "OK"}

        model.plan = reuse
        task = client.post(home + "/tasks/auto", {"goal": "Read " + url, "workers": 2})
        path = home + "/runs/" + task["id"]
        audit["helpers"]["wait_state"](client, path, "completed")
        activity = client.request(path + "/activity?turns=1")
        collector, = [s for s in activity["sessions"] if s["path"].startswith("planner/@sources-")]
        assert collector["state"] == "completed"
        assert collector["end"] < min(s["at"] for s in activity["sessions"] if s.get("worker_goal"))
        assert any(t["kind"] == "browser.reused" for t in activity["trace"])
        assert int((work / "attempts").read_text()) == 4
        print("Public source collector closed before delegation and shared its excerpts.")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as directory:
        cli = Path(directory) / "docker"
        cli.write_text(fixture)
        cli.chmod(0o700)
        audit["isolated"](check, extra_env={"PATH": directory + os.pathsep + os.environ["PATH"]})
