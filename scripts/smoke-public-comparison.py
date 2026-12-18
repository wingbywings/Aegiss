"""Opt-in comparison test. Fetches the supplied public catalog in a disposable
instance. The only model is a local fixture. Never use a live database here.
"""
import argparse
import json
from pathlib import Path
import runpy
import secrets

runtime = runpy.run_path(str(Path(__file__).with_name("audit-auto-runtime.py")))


def verify(client, model, work, base):
    password = secrets.token_hex(16)
    for key in ["setup", "sessions"]:
        client.post("/api/v1/" + key, {"password": password})
    path = "/api/v1/projects"
    project = client.post(path, {"name": "Comparison QA"})["id"]
    path += "/" + project
    sources = json.loads(args.catalog.read_text())[args.project]
    assert 2 <= len(sources) <= 6
    (work / "data" / "public-sources.json").write_text(json.dumps({project: sources}))
    assert sources == client.request(path + "/public-sources")
    labels = [s["label"] for s in sources]
    stages = []

    def answer(req):
        stage = req["stage"]
        stages.append(stage)
        if stage == "plan":
            return {"title": "Comparing selected services", "questions": ["Check access requirements"] * len(labels)}
        if stage == "extract":
            assert len(req["data"]["passages"]) >= 2
            return {"capability": "Example capabilities", "control": "Example constraints",
                    "scenario": "Example use", "evidence": [1, 2]}
        if stage == "audit":
            if "correction" not in req:
                return "invalid first response"
            return {"changes": "Checked the scoped citations", "rows": [x["finding"] for x in req["data"]["products"]],
                    "summary": req["data"]["draft"]}
        assert stage == "synthesize"
        return {"conclusion": "Comparison of service choices for " + ", ".join(labels),
                "tradeoffs": "Check requirements before making a selection.", "limits": "No benchmark measurements."}

    model.plan = answer
    draft = {"goal": "Compare products", "public_sources": sources, "allow_model_read": True, "outputs": ["comparison.md"],
             "criteria": [{"key": "sources", "kind": "assertion", "validator": "report.sources", "required": True}]}
    for change in [dict(allow_model_read=False), dict(public_sources=[sources[0]] * 2),
                   dict(steps=[{"key": "x", "operation": "write_text", "outputs": ["comparison.md"]}])]:
        client.post(path + "/tasks/auto", dict(draft, **change), 422)
    queued = client.post(path + "/tasks/auto", draft)
    runtime["helpers"]["wait_state"](client, path + "/runs/" + queued["id"], "completed")
    runs = client.items(path + "/runs")
    assert len(runs) == 1 and runs[0]["state"] == "completed" and runs[0]["plan_round"] == 4
    run = path + "/runs/" + runs[0]["id"]
    assert len(client.request(run + "/artifacts")) == 4 + 2 * len(sources)
    assert client.items(run + "/reviews")[0]["program_passed"]
    activity = client.request(run + "/activity")
    assert len(activity["calls"]) == len(stages)
    assert all(x["session"] in {s["id"] for s in activity["sessions"]} for x in activity["calls"])
    assert sum(t["kind"] == "source.extracted" for t in activity["trace"]) == len(sources)
    assert sum(t["kind"] == "report.retry" for t in activity["trace"]) == 1
    assert "invalid first response" not in json.dumps(activity)
    assert "Example capabilities" not in json.dumps(activity)
    other = client.post("/api/v1/projects", {"name": "Isolation"})["id"]
    client.request("/api/v1/projects/" + other + "/runs/" + runs[0]["id"] + "/activity", expected=404)
    assert stages == ["plan"] + ["extract"] * len(sources) + ["synthesize", "audit", "audit"]
    print("Four rounds, scoped public pages, single automatic correction and verified previews passed.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--catalog", type=Path, required=True)
    parser.add_argument("--project", default="1")
    args = parser.parse_args()
    runtime["isolated"](verify, args.binary.resolve())
