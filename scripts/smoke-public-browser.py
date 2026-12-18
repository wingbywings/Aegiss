"""Exercise default image discovery and a real public page with an isolated agent."""
import argparse
import os
from pathlib import Path
import runpy
import secrets
import subprocess
import time
from urllib.parse import urlsplit

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))


def check(client, model, *_):
    password = secrets.token_hex(16)
    for action in ("setup", "sessions"):
        client.post("/api/v1/" + action, {"password": password})
    audit["helpers"]["use_nonstreaming_fixtures"](client)
    for name in ("First", "Second"):
        home = "/api/v1/projects/" + client.post("/api/v1/projects", {"name": name})["id"]
        skill, = client.items("/api/v1/skills?project_id="+home.split("/")[-1])
        assert skill.get("browser_cli_ready") and skill["browser_cli_mode"] == "public", skill
    client.request("/api/v1/role-models/worker/skills", 200, "PUT", {"skills":[skill["id"]]}, revision=1)
    observations = []

    def plan(scope):
        if scope["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [{"key": "browser", "goal": "Open " + args.url, "outputs": ["status.txt"]}]}
        if "browser_result" not in scope:
            return "playwright_cli", {"browser": {"command": "open", "url": args.url}}
        result = scope["browser_result"]
        observations.append(result)
        return "write_text", {"key": "status", "outputs": ["status.txt"],
                              "text": result.get("notice") or "page loaded"}

    model.plan = plan
    run = client.post(home + "/tasks/auto", {"goal": "Check the requested page in the browser"})
    path = home + "/runs/" + run["id"]
    for _ in range(350):
        state = client.request(path)["state"]
        if state in ("completed", "failed", "waiting", "blocked"):
            break
        time.sleep(.2)
    assert state == "completed", (state, client.request(path + "/activity")["trace"][-5:])
    result, = observations
    target = urlsplit(result["url"])
    print("Worker opened", target.hostname, "status", result.get("notice", "loaded"),
          "snapshot length", len(result["snapshot"]))
    assert not result["failed"] and target.scheme == "https"
    assert result.get("notice", "") == args.notice
    usage, = client.items("/api/v1/skills/" + skill["id"] + "/usage")
    assert usage["agent_key"] == "worker" and usage["browser_calls"] == 1
    print("Default image discovery, project scope, Worker navigation and audit passed.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("url")
    parser.add_argument("--notice", default="")
    args = parser.parse_args()
    docker = subprocess.check_output(["docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"],
                                     text=True).strip()
    audit["isolated"](check, extra_env=dict(DOCKER_HOST=docker,
        AEGISS_PUBLIC_DNS_FALLBACK=os.getenv("AEGISS_PUBLIC_DNS_FALLBACK", "")))
