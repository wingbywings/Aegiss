#!/usr/bin/env python3
"""T32 mixed Aegiss workload with a 30-minute warm-up and a 2-hour observation window."""
import argparse
from concurrent.futures import ThreadPoolExecutor
from contextlib import ExitStack
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import runpy
import secrets
import shlex
import shutil
import signal
import statistics
import subprocess
import time


SCRIPTS = Path(__file__).resolve().parent
ROOT = SCRIPTS.parent
recovery = runpy.run_path(str(SCRIPTS / "smoke-recovery.py"))
agent = runpy.run_path(str(SCRIPTS / "smoke-agent-runtime.py"))
Client, task, start, wait_state, write_step = (agent[name] for name in ("Client", "task", "start", "wait_state", "write_step"))
serve, test_db, sql = (recovery[name] for name in ("serve", "test_db", "sql"))
PROJECTS = "/api/v1/projects"


def project(client, name):
    return PROJECTS + "/" + client.post(PROJECTS, {"name": name})["id"]


def record(fd, fields):
    packet = dict(fields, recorded_at=datetime.now(timezone.utc).isoformat())
    print(json.dumps(packet, ensure_ascii=False, sort_keys=True), file=fd, flush=True)
    os.fsync(fd.fileno())


def check_file(client, scope, other, index):
    data = f"file-{index}"
    run = start(client,scope,task(client,scope,data,["result.txt"],steps=[write_step("output","result.txt",data)]))
    wait_state(client,run,"completed")
    assert client.request(run+"/artifacts/result.txt",raw=True)==data.encode()
    client.request(run.replace(scope,other)+"/artifacts/result.txt",404,raw=True)
    return run


def check_market(client, scope, other, index):
    began = time.monotonic()
    fixtures = ROOT / "tests/p07"
    snapshot = client.post(scope + "/uploads", (fixtures / "market-snapshot.json").read_bytes(), name="market.json")
    request = {"snapshot_id":snapshot["id"]}
    client.post(other + "/research/market",request,404)
    key = "soak-market-" + str(index)
    queued = client.post(scope + "/research/market",request,key=key)
    assert client.post(scope + "/research/market",request,key=key)["id"] == queued["id"]
    run = scope + "/runs/" + queued["id"]
    wait_state(client,run,"completed")
    data = client.request(run + "/artifacts/forecast.json",raw=True)
    report = json.loads(data)
    assert report["snapshot_sha256"] == snapshot["sha256"] and report["candidates"][0]["expected_net_micros"] == 40000
    settlement = client.post(scope + "/uploads",(fixtures/"market-settlement.json").read_bytes(),name="settlement.json")
    settled = client.post(scope + "/research/market",dict(request, settlement_id=settlement["id"],forecast_run_id=queued["id"]))
    entry = scope + "/runs/" + settled["id"]
    wait_state(client,entry,"completed")
    result = client.request(entry + "/artifacts/settlement.json")
    assert result["forecast_sha256"] == hashlib.sha256(data).hexdigest() and result["sample_count"] == 1
    return {"id":queued["id"], "settlement_id":settled["id"], "elapsed_seconds": time.monotonic()-began}


def check_model_usage(client, scope, index):
    run = start(client,scope,task(client,scope,f"tracked-{index:05d}",["plan.txt"]))
    wait_state(client,run,"completed")
    rows = client.items(run + "/model-calls")
    assert rows and all(row["state"] == "settled" and row["used_micros"] > 0 for row in rows), rows
    return sum(row["used_micros"] for row in rows)


def check_fault(client, scope, work_dir):
    fixture = work_dir / "worker-unavailable"
    fixture.touch()
    try:
        run = start(client,scope,task(client,scope,"Built-in execution without Docker",["failed.txt"],
                                     steps=[write_step("fault","failed.txt")]))
        wait_state(client,run,"completed")
    finally:
        fixture.unlink(missing_ok=True)
    run = start(client,scope,task(client,scope,"Built-in execution after recovery",["fixed.txt"],
                                 steps=[write_step("fixed","fixed.txt","recovered")]))
    wait_state(client,run,"completed")
    assert client.request(run+"/artifacts/fixed.txt",raw=True)==b"recovered"


def metrics(client, dsn, pid, data_dir):
    system = client.request("/api/v1/system/metrics")
    numbers = {"goroutines": system["goroutines"], "live_heap_bytes": system["memory"]["live_heap_bytes"],
               "heap_objects_bytes": system["memory"]["alloc_bytes"]}
    numbers["rss_bytes"]=int(subprocess.check_output(["ps","-o","rss=","-p",str(pid)],text=True).strip())*1024
    numbers["disk_bytes"]=sum(f.stat().st_size for f in data_dir.rglob("*") if f.is_file())
    state = sql(dsn, """SELECT json_build_object('database_sessions',(SELECT count(*) FROM pg_stat_activity WHERE datname=current_database()),
      'database_bytes',pg_database_size(current_database()),
      'pending_runs',(SELECT count(*) FROM public.runs WHERE state IN ('queued','planning','running','evaluating')),
      'pending_trials',(SELECT count(*) FROM public.experiment_trials WHERE state IN ('queued','evaluating')),
      'used_micros',(SELECT coalesce(sum(used_micros),0) FROM public.model_calls),
      'inbox_items',(SELECT count(*) FROM public.inbox_items),
      'oldest_queued_ms',(SELECT coalesce(max(extract(epoch FROM clock_timestamp()-created_at)*1000),0) FROM public.runs WHERE state='queued'))""")
    numbers.update(json.loads(state))
    numbers["container_count"]=len(subprocess.check_output(["docker","ps","--format","{{.Names}}"],text=True).splitlines())
    assert numbers["pending_runs"] == numbers["pending_trials"] == 0, numbers
    return numbers


def wait_until(deadline):
    while time.monotonic()<deadline:
        time.sleep(min(30,max(0,deadline-time.monotonic())))


def run(args, directory, log):
    docker = shutil.which("docker")
    if not docker:
        raise RuntimeError("T32 requires Docker for cleanup checks")
    docker_wrapper = directory / "docker"
    docker_wrapper.write_text("#!/bin/sh\nif [ \"$1\" = run ] && [ -f " + shlex.quote(str(directory/"worker-unavailable")) +
        " ]; then exit 123; fi\nexec " + shlex.quote(docker) + " \"$@\"\n")
    docker_wrapper.chmod(0o700)
    with ExitStack() as stack:
        dsn = stack.enter_context(test_db(os.environ["AEGISS_INTEGRATION_DSN"]))
        model = stack.enter_context(agent["Models"]().serve("soak"))
        data = directory / "instance"
        env = {"PATH":str(directory)+os.pathsep+os.environ["PATH"],
            "AEGISS_LLM_PROVIDER":"openai","AEGISS_LLM_BASE_URL":model,"AEGISS_LLM_MODEL":"soak","OPENAI_API_KEY":"local-fixture",
            "AEGISS_LLM_INPUT_MICROS":"2","AEGISS_LLM_OUTPUT_MICROS":"3",
            "AEGISS_MCP_READ_TOKEN":secrets.token_hex(32)}
        client, process = stack.enter_context(serve(args.binary,dsn,data,directory,extra_env=env,with_process=True))
        agent["use_nonstreaming_fixtures"](client)
        file_scope, model_scope, market_scope = (project(client,label) for label in ("File delivery","Model usage","Market research"))
        timing = {"warmup_seconds":1800,"soak_seconds":7200,"sample_every_seconds":900}
        if args.test_seconds:
            timing.update(warmup_seconds=0,soak_seconds=args.test_seconds,sample_every_seconds=max(5,args.test_seconds//3))
        record(log,{"state":"warmup", "timing":timing,"instance_pid":process.pid,"build_sha256":hashlib.sha256(args.binary.read_bytes()).hexdigest()})
        baseline_containers=set(subprocess.check_output([docker,"ps","--format","{{.Names}}"],text=True).splitlines())

        def cycle(index,phase):
            client.post("/api/v1/sessions", {"password":recovery["PASSWORD"]})
            with ThreadPoolExecutor(max_workers=3) as executor:
                results={"file":executor.submit(check_file,client,file_scope,market_scope,index),
                         "model_used_micros":executor.submit(check_model_usage,client,model_scope,index),
                         "market":executor.submit(check_market,client,market_scope,file_scope,index)}
                outcomes={name:result.result() for name,result in results.items()}
            numbers=metrics(client,dsn,process.pid,data)
            record(log,{"state":phase,"index":index,"outcomes":outcomes,"metrics":numbers})
            return numbers

        check_fault(client,file_scope,directory)
        fault_start=time.monotonic()
        cycle(0,"warmup_sample")
        wait_until(fault_start+timing["warmup_seconds"])
        began=time.monotonic()
        record(log,{"state":"measurement_started"})
        samples=[]
        for index in range(1,1+(timing["soak_seconds"]+timing["sample_every_seconds"]-1)//timing["sample_every_seconds"]):
            wait_until(began+(index-1)*timing["sample_every_seconds"])
            samples.append(cycle(index,"sample"))
        wait_until(began+timing["soak_seconds"])
        samples.append(metrics(client,dsn,process.pid,data))
        after_containers=set(subprocess.check_output([docker,"ps","--format","{{.Names}}"],text=True).splitlines())
        leftovers=sorted(name for name in after_containers-baseline_containers if name.startswith("aegiss-worker-"))
        assert not leftovers,leftovers
        assert samples[-1]["inbox_items"] >= len(samples)*2, samples[-1]
        trends={key:statistics.median(row[key] for row in samples[-3:])/max(1,statistics.median(row[key] for row in samples[:3]))
                for key in ("live_heap_bytes","goroutines")}
        stable=all(growth<=1.10 for growth in trends.values())
        qualified=not args.test_seconds and stable and len(samples)>=6
        record(log,{"state":"completed", "elapsed_seconds":time.monotonic()-began,"samples":len(samples),"trends":trends,
                    "acceptance_passed":qualified,"remaining_worker_containers":leftovers,"last_metrics":samples[-1]})
        if not args.test_seconds and not qualified:
            raise AssertionError("the 2-hour resource trend did not meet T32 thresholds")


def interrupted(_signal, _frame):
    raise KeyboardInterrupt


if __name__ == "__main__":
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary",type=lambda v:Path(v).resolve())
    parser.add_argument("--evidence",type=lambda v:Path(v).resolve(),required=True)
    parser.add_argument("--test-seconds",type=int,default=0,help="short harness check only")
    args=parser.parse_args()
    signal.signal(signal.SIGTERM,interrupted)
    args.evidence.mkdir(mode=0o700)
    with (args.evidence/"samples.jsonl").open("x") as log:
        try:
            run(args,args.evidence,log)
            record(log,{"state":"cleanup_completed"})
        except BaseException as error:
            record(log,{"state":"failed","type":type(error).__name__})
            raise
