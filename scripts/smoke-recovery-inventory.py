#!/usr/bin/env python3
"""Check the P12 recovery inventory against real workbench artifacts."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import runpy
import socket
import subprocess
import tempfile


helpers = runpy.run_path(str(Path(__file__).with_name("smoke-agent-runtime.py")))
Client, wait_for, wait_state, task, start = (helpers[n] for n in ("Client", "wait_for", "wait_state", "task", "start"))
review = runpy.run_path(str(Path(__file__).with_name("smoke-review-research.py")))["review"]
PROJECTS = "/api/v1/projects"


def verify(client, recovery, env, data_dir):
    first_id = client.post(PROJECTS, {"name": "Restore inventory"})["id"]
    other_id = client.post(PROJECTS, {"name": "Independent project"})["id"]
    project = PROJECTS + "/" + first_id
    payload = b"input and output\n"
    source = client.post(project + "/uploads", payload, name="input.txt")
    client.post(PROJECTS + "/" + other_id + "/uploads", b"other-project", name="private.txt")
    input_key = "input:" + source["id"]
    run = start(client, project, task(client, project, "Preserve verified output", ["result.txt"],
        input_versions=[source["id"]], steps=[{"key": "copy", "operation": "copy",
            "inputs": [input_key], "outputs": ["result.txt"]}]))
    done = wait_state(client, run, "completed")
    checkpoint = client.post(run + "/checkpoints", {}, revision=done["revision"])
    fork = client.post(run + "/forks", {"checkpoint_id": checkpoint["id"]})
    wait_state(client, project + "/runs/" + fork["id"], "completed")

    reworked = start(client, project, task(client, project, "Keep earlier evidence", ["rework.txt"],
        steps=[{"key": "write", "operation": "write_text", "outputs": ["rework.txt"], "text": "earlier"}],
        criteria=[{"key":"delivery","kind":"assertion","validator":"text.equals","output":"rework.txt","expected":"revised","required":True}]))
    first_review = wait_state(client, reworked, "awaiting_input")
    client.post(reworked + "/checkpoints", {}, revision=first_review["revision"])
    first_evidence = client.items(reworked + "/reviews")[0]
    review(client, reworked, first_evidence, "rework", body={"step": "write", "text": "revised"})
    wait_state(client, reworked, "completed")

    def inspect(scope=None, expect_error=None, directory=data_dir):
        command = [recovery, "inventory", "-data", directory]
        if scope is not None:
            command.extend(["-project", scope])
        result = subprocess.run(command, env=env, capture_output=True, text=True, timeout=15)
        if expect_error:
            assert result.returncode and expect_error in result.stderr and not result.stdout, result
            return
        result.check_returncode()
        return json.loads(result.stdout)

    project_files = inspect(first_id)
    whole = inspect()
    assert whole["product"] == "aegiss" and whole["instance_id"] == project_files["instance_id"]
    assert whole["schema_version"] >= 25 and whole["watermark"]
    assert project_files["project_id"] == first_id
    assert len(whole["files"]) == 5 and len(project_files["files"]) == 4, whole
    assert all(receipt["project_id"] == first_id for receipt in project_files["files"])
    assert sorted(item["sha256"] for item in project_files["files"]) == sorted(
        hashlib.sha256(item).hexdigest() for item in (payload, payload, b"earlier", b"revised"))
    artifact = next(row for row in project_files["files"] if row["path"].endswith("result.txt"))
    assert f"/runs/{done['id']}/" in artifact["path"]
    target = data_dir / artifact["path"]
    original = target.read_bytes()
    target.chmod(0o600)
    target.write_bytes(bytes([original[0] ^ 1]) + original[1:])
    inspect(first_id, "bytes differ from receipt")
    target.unlink()
    inspect(first_id, "no such file")
    external = data_dir.parent / "outside.txt"
    external.write_bytes(original)
    target.symlink_to(external)
    inspect(first_id, "type or size differs from receipt")
    assert len(inspect(other_id)["files"]) == 1
    inspect("9999", "inventory project")
    inspect(expect_error="no such file", directory=data_dir.parent / "missing")
    print("P12 inventory passed: scoped receipts, inherited and superseded artifacts, tamper and symlink rejection")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("recovery", type=Path)
    args = parser.parse_args()
    env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
    env["AEGISS_PG_DSN"] = os.environ["AEGISS_HTTP_TEST_DSN"]
    with tempfile.TemporaryDirectory(prefix="aegiss-recovery-inventory-") as root, socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{listener.getsockname()[1]}"
        listener.close()
        data = Path(root) / "data"
        with (Path(root) / "service.log").open("w+") as log:
            process = subprocess.Popen([args.binary.resolve(), "-addr", address, "-data", data], env=env, stdout=log, stderr=log)
            try:
                client = Client("http://" + address)

                def ready():
                    if process.poll() is not None:
                        raise RuntimeError("test instance terminated")
                    try:
                        return client.request("/api/health")
                    except OSError:
                        return None

                wait_for(ready, "test instance did not start")
                client.post("/api/v1/setup", {"password": "temporary-inventory-fixture"})
                client.post("/api/v1/sessions", {"password": "temporary-inventory-fixture"})
                verify(client, args.recovery.resolve(), env, data)
            except Exception:
                log.seek(0)
                print(log.read(), flush=True)
                raise
            finally:
                process.terminate()
                process.wait(8)


if __name__ == "__main__":
    main()
