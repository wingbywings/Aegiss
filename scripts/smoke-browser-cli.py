"""Exercise the real CLI in Docker using a private HTTPS fixture and a local agent."""
import argparse
from http.server import BaseHTTPRequestHandler
from pathlib import Path
import re
import runpy
import secrets
import subprocess
import tempfile

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))
local_service = runpy.run_path(str(Path(__file__).with_name("smoke-review-research.py")))["local_service"]


class Site(BaseHTTPRequestHandler):
    hits = []

    def do_GET(self):
        self.hits.append(self.path)
        assert not self.headers.get("Cookie") and not self.headers.get("Authorization")
        pages = {
            "/": b'''<title>Browser fixture</title><input aria-label="Name">
                     <button>Go</button><script src="/test.js"></script>
                     <a href="/next">Next</a><img src="/outside">''',
            "/next": b"<h1>Result page</h1>",
            "/test.js": b"""document.querySelector('button').onclick=function(){
                            this.textContent='Hello '+document.querySelector('input').value;}""",
        }
        self.send_response(200)
        self.send_header("Content-Type", "text/javascript" if self.path == "/test.js" else "text/html")
        self.end_headers()
        self.wfile.write(pages[self.path])

    def log_message(self, *_):
        pass


def check(client, model, *_):
    password = secrets.token_hex(16)
    for action in ("setup", "sessions"):
        client.post("/api/v1/" + action, {"password": password})
    audit["helpers"]["use_nonstreaming_fixtures"](client)

    def project(name):
        return "/api/v1/projects/" + client.post("/api/v1/projects", {"name": name})["id"]

    home, other = project("Browser sandbox"), project("Outside")
    expected = True
    builtin, = client.items("/api/v1/skills?project_id="+home.split("/")[-1])
    endpoint = "/api/v1/skills/" + builtin["id"]
    grants = "/api/v1/role-models/worker/skills"
    client.request(grants, 200, "PUT", {"skills":[builtin["id"]]}, revision=1)

    def check_tools(request, scope):
        names = {tool["function"]["name"] for tool in request["tools"]}
        if "planning_state" in scope and not scope.get("worker_state") and not scope.get("goal_review"):
            visible = expected and scope["planning_state"]["role"] == "worker"
            assert ("playwright_cli" in names) == visible, names

    def plan(scope):
        if scope.get("skill"):
            if "browser_result" not in scope:
                return {"browser": {"command": "open"}}
            assert "textbox" in scope["browser_result"]["snapshot"]
            return "write_text", {"key": "summary", "outputs": ["report.txt"], "text": "Name input found"}
        if scope["planning_state"]["role"] == "planner":
            return "add_intent", {"workers": [{"key": "ui", "goal": "Test the browser", "outputs": ["evidence.txt"]}]}
        if not expected:
            return "write_text", {"key": "no", "outputs": ["evidence.txt"], "text": "No browser"}
        result = scope.get("browser_result")
        if not result:
            return "playwright_cli", {"browser": {"command": "open"}}
        assert not result["failed"], result
        snapshot = result["snapshot"]

        def ref(role):
            return re.search(role + r".*?\[ref=([a-z0-9]+)\]", snapshot).group(1)

        if result["number"] == 1:
            return "playwright_cli", {"browser": {"command": "fill", "ref": ref("textbox"), "value": "Aegiss"}}
        if result["number"] == 2:
            assert "Aegiss" in snapshot
            return "playwright_cli", {"browser": {"command": "click", "ref": ref("button")}}
        if result["number"] == 3:
            assert "Hello Aegiss" in snapshot
            return "playwright_cli", {"browser": {"command": "click", "ref": ref("link")}}
        assert result["number"] == 4 and result["url"].endswith("/next") and "Result page" in snapshot
        return "write_text", {"key": "report", "outputs": ["evidence.txt"], "text": snapshot}

    model.check_tools, model.plan = check_tools, plan

    def run(p):
        task = client.post(p + "/tasks/auto", {"goal": "Check the browser UI"})
        path = p + "/runs/" + task["id"]
        audit["helpers"]["wait_state"](client, path, "completed")
        body = client.request(path + "/artifacts/evidence.txt", raw=True)
        assert (b"Result page" if expected else b"No browser") in body

        if expected:
            activity = client.request(path + "/activity?turns=1")
            assert [t["ref"] for t in activity["trace"] if t["kind"] == "browser.completed"] == ["open", "fill", "click", "click"]
            browser_turns = [t for t in activity["turns"].values() if t["kind"] == "playwright_cli"]
            assert len(browser_turns) == 4 and "Aegiss" not in str(browser_turns)
            assert all(t.get("target") for t in browser_turns if t["items"][0] in ("click", "fill"))
            metrics = [t["metrics"] for t in activity["trace"] if t["kind"] == "browser.completed"]
            assert len(metrics) == 4 and all(m["ms"] >= 0 and m["requests"] > 0 and m["bytes"] > 0 for m in metrics)

    run(home)
    builtin, = client.items("/api/v1/skills?project_id="+home.split("/")[-1])
    assert builtin["browser_cli_ready"] and not client.items("/api/v1/skills?project_id="+other.split("/")[-1])[0].get("browser_cli_ready")
    worker, = client.items(endpoint + "/usage")
    assert worker["agent_key"] == "worker" and worker["browser_calls"] == 4, worker
    assert builtin["usage"]["agents"] == [{"agent_key": "worker", "calls": 1, "tasks": 1, "browser_calls": 4}]
    pin = {k: builtin[k] for k in ("id", "sha256", "review_revision")}
    task = client.post(home + "/tasks", {"goal": "Use Playwright to check the name input",
                                        "skill": pin, "outputs": ["report.txt"]})
    run_id = client.post(home + "/tasks/" + task["id"] + "/runs", {"task_revision": task["revision"], "mode": "auto"})["id"]
    path = home + "/runs/" + run_id
    audit["helpers"]["wait_state"](client, path, "completed")
    assert client.request(path + "/artifacts/report.txt", raw=True) == b"Name input found"
    pinned, previous = client.items(endpoint + "/usage")
    assert previous == worker and pinned["task_id"] == task["id"] and pinned["run_id"] == run_id
    assert pinned["agent_key"] == "worker" and pinned["browser_calls"] == 1 and pinned["kind"] == "skill.pinned", pinned
    assert client.request(endpoint + "/usage?agent=worker")["items"] == [pinned, worker]
    assert client.request(endpoint + "/usage?agent=planner")["items"] == []
    totals = {"calls": 2, "tasks": 2, "browser_calls": 5, "agents": [
        {"agent_key": "worker", "calls": 2, "tasks": 2, "browser_calls": 5}]}
    assert client.request(endpoint)["usage"] == totals
    expected = False
    run(other)
    client.request(grants, 200, "PUT", {"skills":[]},revision=2)
    run(home)
    client.request(grants, 200, "PUT", {"skills":[builtin["id"]]},revision=3)
    tools = home + "/tools"
    disabled = client.request(tools, 200, "PUT", {"playwright_cli": {"disabled": True}}, revision=client.request(tools)["revision"])
    run(home)
    client.request(tools, 200, "PUT", {}, revision=disabled["revision"])
    skill, = client.items("/api/v1/skills?project_id="+home.split("/")[-1])
    client.post("/api/v1/skills/" + skill["id"] + "/review",
                {"decision": "revoke", "sha256": skill["sha256"]}, 200, revision=skill["review_revision"])
    run(home)
    assert client.request(endpoint)["usage"] == totals
    assert Site.hits == ["/", "/test.js", "/next", "/", "/test.js"], Site.hits
    print("CLI open, fill, click, navigation, blocked subresource, project scope, disable and revoke passed.")


if __name__ == "__main__":
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument("image")
    options = args.parse_args()
    image = subprocess.check_output(["docker", "image", "inspect", "--format", "{{.Id}}", options.image], text=True).strip()
    docker = subprocess.check_output(["docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"], text=True).strip()
    with tempfile.TemporaryDirectory() as directory:
        cert, key = Path(directory) / "cert.pem", Path(directory) / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost",
                        "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", key, "-out", cert], check=True, capture_output=True)
        with local_service(Site, (cert, key)) as base:
            audit["isolated"](check, extra_env=dict(DOCKER_HOST=docker, AEGISS_PLAYWRIGHT_PROJECT="1",
                AEGISS_PLAYWRIGHT_IMAGE_ID=image, AEGISS_PLAYWRIGHT_URL=base + "/",
                AEGISS_PLAYWRIGHT_PATHS="/next,/test.js", AEGISS_PLAYWRIGHT_CA_FILE=str(cert)))
