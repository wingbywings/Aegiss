"""D01: use the original server and matching recovery binary, never a live DB."""
import os
import shutil
from pathlib import Path
import runpy
import subprocess
import sys
import tempfile

helpers = runpy.run_path(str(Path(__file__).with_name("smoke-recovery.py")))
test_db, serve, sql, call = [helpers[k] for k in ("test_db", "serve", "sql", "call")]


def seed(dsn, source):
    sql(dsn, """
    BEGIN;
    INSERT INTO projects(name,kind) VALUES ('A','standard'), ('B','standard'), ('scratch','temporary');
    INSERT INTO tasks(project_id) VALUES (1);
    INSERT INTO task_revisions(project_id,task_id,revision,definition) VALUES (1,1,1,'{}');
    INSERT INTO runs(project_id,task_id,task_revision,state) VALUES (1,1,1,'completed');
    INSERT INTO explorations(project_id,goal,status) VALUES (1,'Alpha','paused'),(1,'Beta','paused'),(2,'Gamma','paused');
    INSERT INTO approval_rules(project_id,name) VALUES (1,'preserved rule');
    INSERT INTO notify_channels(project_id,name,kind) VALUES (1,'retired','webhook');
    INSERT INTO task_triggers(project_id,name,kind,goal) VALUES (1,'retired','interval','No new tasks');
    INSERT INTO conversations(project_id,title) VALUES (1,'private');
    INSERT INTO mcp_servers(project_id,name,transport,visible_agents,env) VALUES
    (1,'echo','http','[]','{}'), (2,'echo','http','["worker"]','{}'),
    (NULL,'old','http','[]','{"KEY":"not-in-report"}'),(NULL,'echo','http','["worker"]','{}');
    COMMIT;""")
    for n in (1, 2, 3):
        path = source / "explorations" / str(n)
        path.mkdir(parents=True, exist_ok=True)
        (path / "report.txt").write_text(f"private {n}")
    report = subprocess.check_output(["psql", dsn, "-X", "-v", "ON_ERROR_STOP=1", "-f",
        Path(__file__).with_name("domain-preflight.sql")], text=True)
    assert "not-in-report" not in report and "pending" in report and "retained" in report
    print(report)


def run(old, recovery, new=None):
    maintenance = os.environ["AEGISS_INTEGRATION_DSN"]
    with tempfile.TemporaryDirectory() as tmp, test_db(maintenance) as dsn:
        root = Path(tmp)
        source = root / "source"
        with serve(old, dsn, source, root):
            assert sql(dsn, "SELECT max(version) FROM schema_migrations") == "37"
        seed(dsn, source)
        key, archive = root / "key", root / "v37.age"
        recipient = call(recovery, dsn, "keygen", "-output", key)
        call(recovery, dsn, "backup", "-data", source, "-output", archive, "-recipient", recipient)
        with test_db(maintenance) as restored:
            call(recovery, restored, "restore", "-data", root/"restore", "-input", archive, "-identity", key)
            assert sql(restored, "SELECT count(*) FROM mcp_servers") == "4"
            print("P0 v37 backup and restore passed")
            if new:
                # The encrypted archive covers managed objects. Restore the
                # original workspace snapshot separately, as on a real upgrade.
                shutil.copytree(source/"explorations", root/"restore"/"explorations", dirs_exist_ok=True)
                verify_upgrade(new, restored, root/"restore", root, recovered=True)
                verify_upgrade(new, dsn, source, root, recovered=False)
                print("D01 upgraded and reopened both original and restored databases")


def verify_upgrade(new, dsn, source, root, recovered):
    for _ in range(2):
        with serve(new, dsn, source, root, recovered=recovered) as client:
            assert sql(dsn, "SELECT max(version) FROM schema_migrations") == "66"
            assert sql(dsn, "SELECT count(*) FROM approval_rules WHERE name='preserved rule'") == "1"
            assert sql(dsn, "SELECT to_regclass('notify_channels') IS NULL AND to_regclass('task_triggers') IS NULL") == "t"
            assert sql(dsn, "SELECT string_agg(name, ',' ORDER BY id) FROM projects") == "A,B"
            assert sql(dsn, "SELECT bool_and(mcp_visible) FROM projects") == "t"
            assert sql(dsn, "SELECT title FROM conversations WHERE id=1") == "private"
            assert sql(dsn, "SELECT count(*) FROM runs") == "1"
            assert sql(dsn, "SELECT count(*) FROM explorations") == "3"
            assert sql(dsn, "SELECT count(*) FROM mcp_agent_bindings") == "0"
            assert client.request("/api/v1/explorations/1")["goal"] == "Alpha"
            assert (source/"explorations/2/report.txt").read_text() == "private 2"
            items = client.request("/api/v1/mcp-servers")["items"]
            assert len(items)==4 and len({m["name"] for m in items})==4 and all("visible_agents" not in m and "project_id" not in m for m in items)


if __name__ == "__main__":
    run(*(Path(arg).resolve() for arg in sys.argv[1:]))
