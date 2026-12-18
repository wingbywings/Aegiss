#!/usr/bin/env python3
"""T31 same-schema Aegiss upgrade and rollback on native and Compose deployments."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import runpy
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.request
import uuid


recovery = runpy.run_path(str(Path(__file__).with_name("smoke-recovery.py")))
compose_update = runpy.run_path(str(Path(__file__).with_name("compose-update.py")))
Client, start, task, wait_state, write_step = (recovery[name] for name in ("Client", "start", "task", "wait_state", "write_step"))
test_db, serve, call = (recovery[name] for name in ("test_db", "serve", "call"))
image_id, ready = (compose_update[name] for name in ("image_id", "ready"))
PROJECTS = "/api/v1/projects"
PASSWORD = recovery["PASSWORD"]


def version(binary):
    return subprocess.check_output([binary, "-version"], text=True).removeprefix("Aegiss ").strip()


def seed(client):
    project = PROJECTS + "/" + client.post(PROJECTS, {"name":"Maintain the paired data"})["id"]
    run = start(client, project, task(client, project, "Persistent output", ["keep.txt"],
                steps=[write_step("keep", "keep.txt", "retained evidence")]))
    done = wait_state(client, run, "completed")
    return run, done["last_seq"]


def evidence(client, run, seq):
    assert client.request(run)["last_seq"] == seq
    assert client.request(run + "/artifacts/keep.txt", raw=True) == b"retained evidence"
    client.request("/api/update/check", 404, raw=True)


def native(tool, base, candidate, maintenance, root):
    installed = root / "aegiss"
    shutil.copy2(base, installed)
    workspace = root / "native-data"
    old, new = version(base), version(candidate)
    digest = hashlib.sha256(candidate.read_bytes()).hexdigest()
    enabled = {"AEGISS_SELFUPDATE":"1"}
    with test_db(maintenance) as dsn:
        with serve(installed, dsn, workspace, root, extra_env=enabled) as client:
            assert client.request("/api/health")["version"] == old
            run, seq = seed(client)
        recipient = call(tool, dsn, "keygen", "-output", root / "native.key")
        archive = root / "native-before-upgrade.age"
        call(tool, dsn, "backup", "-data", workspace, "-output", archive, "-recipient", recipient)

        def stage(sha=digest, failure=None):
            return call(tool, dsn, "stage-update", "-data", workspace, "-current", installed, "-candidate", candidate,
                        "-sha256", sha, failure=failure)

        def boot(exit_code, **override):
            env = {k:v for k,v in os.environ.items() if not k.startswith("AEGISS_")}
            env.update(AEGISS_PG_DSN=dsn, AEGISS_SELFUPDATE="1", **override)
            result = subprocess.run([installed,"-addr","127.0.0.1:0","-data",workspace],env=env,capture_output=True,text=True,timeout=10)
            assert result.returncode == exit_code, result

        stage("0" * 64, "candidate SHA-256 does not match")
        assert version(installed) == old and not (root / "aegiss.new").exists()
        stage()
        # A corrupt staged binary is rejected again immediately before the swap.
        staged = root / "aegiss.new"
        with staged.open("r+b") as f:
            f.seek(-1, os.SEEK_END)
            last = f.read(1)
            f.seek(-1, os.SEEK_END)
            f.write(bytes([last[0] ^ 1]))
        with serve(installed, dsn, workspace, root, extra_env=enabled) as client:
            assert client.request("/api/health")["version"] == old
            evidence(client, run, seq)
        stage()
        boot(75)
        assert version(installed) == new
        for _ in range(3):
            boot(1, AEGISS_CREDENTIAL_KEY="invalid-fixture")
        boot(75, AEGISS_CREDENTIAL_KEY="invalid-fixture")
        assert version(installed) == old
        with serve(installed, dsn, workspace, root, extra_env=enabled) as client:
            evidence(client, run, seq)
        stage()
        boot(75)
        with serve(installed, dsn, workspace, root, extra_env=enabled) as client:
            assert client.request("/api/health")["version"] == new
            client.post(PROJECTS, {"name":"Candidate fenced"}, 423)
            evidence(client, run, seq)
            limit = time.monotonic() + 38
            while (root / "aegiss.upgrade.json").exists() and time.monotonic() < limit:
                time.sleep(.3)
            assert not (root / "aegiss.upgrade.json").exists()
            assert client.post(PROJECTS, {"name":"New release active"})["name"] == "New release active"
        assert archive.exists() and version(root / "aegiss.old") == old
    print("T31 native passed: matching schema, rejected digest and staged corruption, startup rollback, same data, probation then activation", flush=True)


def compose(tool, root, configuration, images, new_version):
    old, new, broken = map(image_id, images)
    recipient = call(tool, "", "keygen", "-output", root / "compose.key")
    name = "aegiss-p12-" + uuid.uuid4().hex[:10]
    password = secrets.token_hex(18)
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    env = {k:v for k,v in os.environ.items() if not k.startswith("AEGISS_")}
    env.update(AEGISS_IMAGE=old, AEGISS_PORT=str(port), AEGISS_POSTGRES_PASSWORD=password,
               AEGISS_PG_DSN=f"postgresql://aegiss:{password}@postgres:5432/aegiss?sslmode=disable")
    prefix = ["docker", "compose", "-p", name, "-f", configuration]

    def docker(*args, check=True):
        result = subprocess.run([*prefix,*args],env=env,text=True,capture_output=True,timeout=110)
        if check and result.returncode:
            raise AssertionError(result.stderr)
        return result.stdout.strip()

    def switch(candidate, expected, failure=None):
        script = Path(__file__).with_name("compose-update.py")
        result = subprocess.run([sys.executable,script,"--compose",configuration,"--project",name,"--port",str(port),
               "--current",old,"--candidate",candidate,"--version",expected,"--timeout","10","--lock",root/"compose.lock"],
               env=env,text=True,capture_output=True,timeout=125)
        if failure is not None:
            assert result.returncode and failure in result.stderr, result
            return
        assert not result.returncode, result
        return json.loads(result.stdout)

    def login():
        client = Client(f"http://127.0.0.1:{port}")
        if client.request("/api/health")["setup_required"]:
            client.post("/api/v1/setup", {"password":PASSWORD})
        client.post("/api/v1/sessions", {"password":PASSWORD})
        return client

    try:
        docker("up", "-d", "--pull", "never")
        stable = ready(port, timeout=30)
        run, seq = seed(login())
        docker("stop", "aegiss")
        docker("run", "--rm", "--no-deps", "--user", "0:0", "--volume", f"{root}:/archive", "--pull", "never",
               "--entrypoint", "/usr/local/bin/aegiss-recovery", "aegiss", "backup", "-data", "/data", "-recipient", recipient,
               "-output", "/archive/compose-before-upgrade.age")
        docker("up", "-d", "--no-deps", "aegiss")
        ready(port, stable["version"], stable["schema_version"], timeout=25)
        switch("sha256:"+"0"*64, new_version, "Aegiss Compose update")
        evidence(login(), run, seq)
        switch(broken, new_version, "previous Compose image was restored")
        assert ready(port)["version"] == stable["version"]
        evidence(login(), run, seq)
        assert switch(new,new_version)["active"] == new
        evidence(login(),run,seq)
        assert (root / "compose-before-upgrade.age").stat().st_size > 0
    finally:
        docker("down", "--volumes", "--remove-orphans", check=False)
    print("T31 Compose passed: local image IDs, encrypted recovery point, rejected digest, failed-probe rollback and verified volume state", flush=True)


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("recovery",type=Path)
    parser.add_argument("--native",type=Path,nargs=2,metavar=("OLD","NEW"))
    parser.add_argument("--compose",type=Path)
    parser.add_argument("--images",nargs=3,metavar=("OLD","NEW","BROKEN"))
    parser.add_argument("--new-version")
    args=parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="aegiss-p12-updates-",dir=os.environ.get("AEGISS_TEST_ARTIFACT_ROOT")) as temp:
        tool, root = args.recovery.resolve(), Path(temp).resolve()
        if args.native:
            native(tool, *(path.resolve() for path in args.native), os.environ["AEGISS_INTEGRATION_DSN"], root)
        if args.compose:
            compose(tool,root,args.compose.resolve(),args.images,args.new_version)
