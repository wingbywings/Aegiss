#!/usr/bin/env python3
"""T29/T30 recovery, retention and isolation against a disposable PostgreSQL cluster."""
import argparse
import base64
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import random
import runpy
import socket
import subprocess
import tempfile
import urllib.request
import uuid


helpers = runpy.run_path(str(Path(__file__).with_name("smoke-agent-runtime.py")))
Client, wait_for, wait_state, task, start, write_step = (
    helpers[n] for n in ("Client", "wait_for", "wait_state", "task", "start", "write_step"))
review = runpy.run_path(str(Path(__file__).with_name("smoke-review-research.py")))["review"]
PROJECTS = "/api/v1/projects"
PASSWORD = "private-recovery-smoke-password"
SOURCE_CREDENTIAL = "private-source-credential-recovery-fixture"


def sql(dsn, query):
    return subprocess.check_output(["psql", dsn, "-XqAt", "-v", "ON_ERROR_STOP=1", "-c", query], text=True).strip()


@contextmanager
def test_db(maintenance):
    name = "aegiss_p12_" + uuid.uuid4().hex
    sql(maintenance, "CREATE DATABASE " + name)
    separator = "&" if "?" in maintenance else "?"
    try:
        yield maintenance + separator + "dbname=" + name
    finally:
        sql(maintenance, "DROP DATABASE " + name + " WITH (FORCE)")


@contextmanager
def serve(binary, dsn, data, root, recovered=False, extra_env=None, with_process=False):
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        address = "127.0.0.1:" + str(listener.getsockname()[1])
    env = {key: value for key, value in os.environ.items() if not key.startswith("AEGISS_")}
    env["AEGISS_PG_DSN"] = dsn
    env["AEGISS_CREDENTIAL_KEY"] = base64.b64encode(b"r" * 32).decode()
    if recovered:
        env.update(AEGISS_PROJECT_ARCHIVE_KEY="invalid-must-not-start")
    env.update(extra_env or {})
    with (root / "service.log").open("w+") as log:
        process = subprocess.Popen([binary, "-addr", address, "-data", data], env=env, stdout=log, stderr=log)
        try:
            client = Client("http://" + address, timeout=3)

            def ready():
                if process.poll() is not None:
                    raise RuntimeError("test server stopped")
                try:
                    return client.request("/api/health")
                except OSError:
                    return None

            health = wait_for(ready, "test server never became ready")
            if recovered:
                with urllib.request.urlopen(client.base + "/api/health") as reply:
                    assert reply.headers["X-Aegiss-Recovery"] == "read-only"
            if health["setup_required"]:
                client.post("/api/v1/setup", {"password": PASSWORD})
            client.post("/api/v1/sessions", {"password": PASSWORD})
            yield (client, process) if with_process else client
        except Exception:
            log.seek(0)
            print(log.read(), flush=True)
            raise
        finally:
            process.terminate()
            process.wait(8)


def step_run(client, project, title, step, **fields):
    run = start(client, project, task(client, project, title, step["outputs"], steps=[step], **fields))
    return run


def seed(client, dsn, data):
    one = client.post(PROJECTS, {"name": "Scoped archive"})["id"]
    two = client.post(PROJECTS, {"name": "Outside project"})["id"]
    project = PROJECTS + "/" + one
    other = PROJECTS + "/" + two
    client.post(project + "/credentials", {"name":"Source credential", "purpose":"http.bearer", "value":SOURCE_CREDENTIAL})
    client.post(project + "/uploads", random.Random(36).randbytes(260_000), name="large.bin")
    client.post(other + "/uploads", b"outside this project", name="outside.txt")
    published = step_run(client, project, "Keep output", write_step("copy", "ready.txt", "ready"))
    completed = wait_state(client, published, "completed")
    cp = client.post(published + "/checkpoints", {}, revision=completed["revision"])
    branch = client.post(published + "/forks", {"checkpoint_id": cp["id"]})
    fork = project + "/runs/" + branch["id"]
    wait_state(client, fork, "completed")

    reworked = step_run(client, project, "Old approved evidence", write_step("review", "rework.txt", "initial"),
                        criteria=[{"key":"delivery","kind":"assertion","validator":"text.equals","output":"rework.txt","expected":"revised","required":True}])
    waiting = wait_state(client, reworked, "awaiting_input")
    client.post(reworked + "/checkpoints", {}, revision=waiting["revision"])
    original = client.items(reworked + "/reviews")[0]
    review(client, reworked, original, "rework", body={"step": "review", "text": "revised"})
    wait_state(client, reworked, "completed")

    protected = step_run(client, other, "Locked run", write_step("copy", "locked.txt", "locked"))
    wait_state(client, protected, "completed")
    shared_source = protected.rsplit("/",1)[1]
    sql(dsn, f"""WITH candidate AS (
      INSERT INTO public.evolution_candidates(project_id,source_run,source_generation,source_state,source_evidence,kind,stable_key,definition,digest,state)
      VALUES({two},{shared_source},1,'completed',repeat('c',64),'tool','foreign-contract','{{}}',repeat('d',64),'qualified') RETURNING id
    ), publication AS (
      INSERT INTO public.evolution_publications(source_project,source_candidate,candidate_digest,qualification_digest,kind,workflow)
      SELECT {two},id,repeat('d',64),repeat('e',64),'tool','{{}}' FROM candidate RETURNING id
    ) INSERT INTO public.evolution_bindings(project_id,stable_key,kind,publication_id,workflow)
      SELECT {one},'foreign-contract','tool',id,'{{}}' FROM publication""")
    external = step_run(client, project, "Unknown external receipt", write_step("copy", "fenced.txt", "known bytes"))
    wait_state(client, external, "completed")

    def extra(run, number, state="expired", effect="file"):
        project, run_id = run.split("/")[4], run.rsplit("/", 1)[1]
        target = sql(dsn, f"""INSERT INTO public.run_attempts(project_id,run_id,step_key,generation,number,state,effect,lease_until)
          SELECT project_id,id,'copy',generation,{number},'{state}','{effect}',now()-interval '8 days' FROM public.runs WHERE id={run_id} RETURNING id""")
        directory = data / f"projects/{project}/runs/{run_id}/attempts/{target}"
        directory.mkdir(parents=True)
        (directory / "temporary.txt").write_text("unreferenced scratch")
        return directory

    orphan, locked = extra(published, 9), extra(protected, 9)
    external_directory = extra(external, 9, "unknown", "external")
    fenced_orphan = extra(external, 10)
    pending = step_run(client, project, "Approval fence", write_step("copy", "guard.txt", "guard"))
    wait_state(client, pending, "completed")
    pending_dir = extra(pending, 9)
    pending_run = pending.rsplit("/", 1)[1]
    sql(dsn, f"""INSERT INTO public.run_control_operations(project_id,run_id,request_key,actor,run_revision,policy_revision,action,reason,state,binding_digest,expires_at)
      SELECT project_id,id,'recovery-fixture','owner',revision,1,'resume','pending fixture','pending',repeat('a',64),now()+interval '1 day'
      FROM public.runs WHERE id={pending_run}; UPDATE public.run_attempts SET lease_until=now()-interval '8 days';""")
    return {"one": one, "two": two, "fork": fork, "historical": reworked + f"/reviews/{original['id']}/artifacts/rework.txt",
            "orphan": orphan, "locked": locked, "unknown": external_directory, "fenced": fenced_orphan, "pending": pending_dir,
            "cursor": client.request(fork)["last_seq"]}


def call(tool, dsn, *args, failure=None):
    result = subprocess.run([tool, *args], env=dict(os.environ, AEGISS_PG_DSN=dsn),
                            text=True, capture_output=True, timeout=75)
    if failure is not None:
        assert result.returncode != 0 and failure in result.stderr and not result.stdout, result
        return
    if result.returncode != 0:
        raise AssertionError(result)
    return result.stdout.strip()


def install(binary, tool, maintenance, root):
    source = root / "source"
    with test_db(maintenance) as dsn:
        key, wrong = root / "recovery.key", root / "wrong.key"
        recipient = call(tool, dsn, "keygen", "-output", key)
        call(tool, dsn, "keygen", "-output", wrong)
        assert key.stat().st_mode & 0o777 == 0o600
        with serve(binary, dsn, source, root) as client:
            fixtures = seed(client, dsn, source)
            old_cookie = client.cookie
            call(tool, dsn, "backup", "-data", source, "-output", root / "busy.age", "-recipient", recipient, failure="database is in use")

        def command(executable, *args, **kwargs):
            return call(tool, dsn, executable, "-data", source, *args, **kwargs)

        def plan(*args):
            return json.loads(command("prune", *args))

        whole, single = root / "whole.age", root / "single.age"
        call(tool, dsn, "retention-lock", "-project", fixtures["two"], "-reason", "Preservation hold")
        preview = plan()
        assert len(preview["attempts"]) == 1, preview
        call(tool, dsn, "retention-lock", "-project", fixtures["one"], "-reason", "Preview changed")
        command("prune", "-apply", preview["sha256"], failure="plan changed")
        call(tool, dsn, "retention-lock", "-project", fixtures["one"], "-remove")
        before = json.loads(command("backup", "-output", whole, "-recipient", recipient))
        ciphertext = hashlib.sha256(whole.read_bytes()).digest()
        command("backup", "-output", whole, "-recipient", recipient, failure="unused path")
        assert hashlib.sha256(whole.read_bytes()).digest() == ciphertext
        assert plan("-apply", preview["sha256"])["reclaimed"] == 1
        assert not fixtures["orphan"].exists()
        assert all(fixtures[field].is_dir() for field in ("locked", "unknown", "fenced", "pending"))
        repeat = plan()
        assert plan("-apply", repeat["sha256"])["reclaimed"] == 0
        assert sql(dsn, "SELECT count(*) FROM public.retention_events WHERE reclaimed_at IS NOT NULL") == "1"
        after = json.loads(command("backup", "-project", fixtures["one"], "-output", single, "-recipient", recipient))
        assert all(item["project_id"] == fixtures["one"] for item in after["files"])
        assert [item for item in before["files"] if item["project_id"] == fixtures["one"]] == after["files"]
        assert b"outside this project" not in whole.read_bytes() and SOURCE_CREDENTIAL.encode() not in whole.read_bytes()
        print("T29 passed: retention lock, stale preview, checkpoint and review references, pending operation fences, idempotent reclaim and encrypted backups", flush=True)

        def restored(target_dsn, archive, folder, identity=key, failure=None):
            output = call(tool, target_dsn, "restore", "-data", folder, "-input", archive, "-identity", identity, failure=failure)
            if failure is not None:
                assert not folder.exists()
                return
            return json.loads(output)

        restored(dsn, single, root / "conflict", failure="empty database")
        corrupt = root / "corrupt.age"
        broken = bytearray(whole.read_bytes())
        broken[-10] ^= 1
        corrupt.write_bytes(broken)
        with test_db(maintenance) as target:
            restored(target, whole, root / "wrong-key", wrong, "decrypt recovery archive")
            restored(target, corrupt, root / "corrupt", failure="")
            assert sql(target, "SELECT to_regclass('public.system_meta') IS NULL") == "t"
            for archive, expected, label in ((whole, before, "whole"), (single, after, "single")):
                with test_db(maintenance) as target:
                    folder = root / (label + "-restore")
                    assert restored(target, archive, folder)["backup_id"] == expected["backup_id"]
                    check = json.loads(call(tool, target, "inventory", "-data", folder))
                    assert check["files"] == expected["files"]
                    assert (check["instance_id"] == expected["instance_id"]) == (label == "whole")
                    if label == "single":
                        assert sql(target, "SELECT count(*) FROM public.accounts") == "0"
                        assert sql(target, "SELECT count(*) FROM public.project_credentials") == "0"
                        assert sql(target, "SELECT revoked AND publication_id IS NULL FROM public.evolution_bindings") == "t"
                    else:
                        assert sql(target, "SELECT count(*) FROM public.project_credentials") == "1"
                        assert sql(target, "SELECT NOT revoked AND publication_id IS NOT NULL FROM public.evolution_bindings") == "t"
                    with serve(binary, target, folder, root, recovered=True) as client:
                        assert len(client.items(PROJECTS)) == (2 if label == "whole" else 1)
                        assert client.request(fixtures["fork"])["last_seq"] == fixtures["cursor"]
                        assert client.request(fixtures["fork"] + "/artifacts/ready.txt", raw=True) == b"ready"
                        assert client.request(fixtures["historical"], raw=True) == b"initial"
                        client.post(PROJECTS, {"name": "Blocked dispatch"}, 423)
                        stolen = Client(client.base)
                        stolen.cookie = old_cookie
                        stolen.request(PROJECTS, 401)
                    assert sql(target, "SELECT count(*) FROM public.run_attempts WHERE effect='external' AND state='unknown'") == "1"
                    assert sql(target, "SELECT count(*) FROM public.run_control_operations WHERE state IN ('pending','approved')") == "0"
                    call(tool, target, "activate", "-data", folder, "-backup-id", "wrong", failure="does not match")
                    call(tool, target, "activate", "-data", folder, "-backup-id", expected["backup_id"])
                    before_activation = int(sql(target, "SELECT max(id) FROM public.inbox_items"))
                    with serve(binary, target, folder, root) as client:
                        assert client.request(fixtures["fork"] + "/artifacts/ready.txt", raw=True) == b"ready"
                        run = step_run(client, PROJECTS+"/"+fixtures["one"], "Post-activation run", write_step("new","new.txt"))
                        wait_state(client,run,"completed")
                        assert int(sql(target, "SELECT max(id) FROM public.inbox_items")) > before_activation
        print("T30 passed: full and isolated project restore, unchanged source on conflict, corrupt payload and wrong identity, download, cursor, session and dispatch fences", flush=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("recovery", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="aegiss-p12-accept-") as temp:
        install(args.binary.resolve(), args.recovery.resolve(), os.environ["AEGISS_INTEGRATION_DSN"], Path(temp))
