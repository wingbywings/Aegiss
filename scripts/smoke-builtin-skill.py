"""Check default Playwright guidance with an isolated database and local model."""
import json
from pathlib import Path
import runpy
import secrets

audit = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))


def check(client, model, *_):
    password = secrets.token_hex(16)
    for action in ("setup", "sessions"):
        client.post("/api/v1/" + action, {"password": password})
    audit["helpers"]["use_nonstreaming_fixtures"](client)
    projects = "/api/v1/projects"
    project = projects + "/" + client.post(projects, {"name": "Built-in skill"})["id"]
    skill, = client.items("/api/v1/skills")
    assert skill["builtin"] and skill["state"] == "enabled"
    assert client.items(project + "/uploads") == []
    model.plan = [{"key": "test", "operation": "write_text", "outputs": ["test.txt"], "text": "example"}]

    def preview(goal, expected):
        draft = {"goal": goal, "outputs": ["test.txt"]}
        step, = client.post(project + "/planner/preview", draft, 200)
        assert "skill" not in step
        payload = json.loads(model.calls[-1]["messages"][-1]["content"])
        if expected:
            assert "playwright-cli snapshot" in payload["skill_guidance"]
            assert "allowed-tools:" not in payload["skill_guidance"]
        else:
            assert "skill_guidance" not in payload

    endpoint = "/api/v1/skills/" + skill["id"]
    assert "visible_agents" not in skill and skill["usage"]["calls"] == 0
    assert client.items(endpoint + "/usage") == []
    grants = "/api/v1/role-models/worker/skills"
    grant = {"skills": [skill["id"]]}
    for data in [{}, {"skills": ["missing"]}, {"skills": [skill["id"], skill["id"]]}]:
        client.request(grants, 422, "PUT", data, revision=1)
    preview("生成网页测试脚本", True)
    client.request(grants, 200, "PUT", grant, revision=1)
    client.request(grants, 412, "PUT", {"skills":[]}, revision=1)
    preview("生成网页测试脚本", True)
    preview("Generate Playwright tests", True)
    preview("Write a project summary", False)
    client.request(grants, 200, "PUT", {"skills":[]}, revision=2)
    preview("Generate Playwright tests", False)
    client.post(project + "/roles", {"key": "worker.1", "kind": "worker", "label": "Extra"})
    client.request(grants, 200, "PUT", grant, revision=3)
    preview("Generate Playwright tests", True)
    tools = project + "/tools"
    rev = client.request(tools)["revision"]
    disabled = client.request(tools, 200, "PUT", {"use_skill": {"disabled": True}}, revision=rev)
    preview("Generate Playwright tests", False)
    client.request(tools, 200, "PUT", {}, revision=disabled["revision"])
    preview("Generate Playwright tests", True)
    preview_plan = model.plan

    def auto(scope):
        if scope["planning_state"]["role"] == "planner":
            assert "skill_guidance" not in scope
            return "add_intent", {"workers": [{"key": "test", "goal": "Write Playwright instructions",
                                                "outputs": ["test.txt"]}]}
        assert "playwright-cli snapshot" in scope["skill_guidance"]
        return "write_text", {"key": "write", "outputs": ["test.txt"], "text": "playwright-cli snapshot"}

    model.plan = auto
    run = client.post(project + "/tasks/auto", {"goal": "Write Playwright instructions"})
    path = project + "/runs/" + run["id"]
    audit["helpers"]["wait_state"](client, path, "completed")
    assert client.request(path + "/artifacts/test.txt", raw=True) == b"playwright-cli snapshot"
    usage, = client.items(endpoint + "/usage")
    assert usage["run_id"] == run["id"] and usage["agent_key"] == "worker.1" and usage["kind"] == "skill.guidance", usage
    assert client.request(endpoint)["usage"] == {"calls": 1, "tasks": 1, "browser_calls": 0,
        "agents": [{"agent_key": "worker.1", "calls": 1, "tasks": 1, "browser_calls": 0}]}
    model.plan = preview_plan
    client.post("/api/v1/skills/" + skill["id"] + "/review",
                {"decision": "revoke", "sha256": skill["sha256"]}, 200, revision=skill["review_revision"])
    preview("Generate Playwright tests", False)
    print("Playwright guidance selection, tool permissions and global revocation passed.")


if __name__ == "__main__":
    audit["isolated"](check)
