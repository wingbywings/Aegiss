#!/usr/bin/env python3
"""Switch a local Aegiss Compose service between reviewed same-schema images."""
import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid


DIGEST = re.compile(r"sha256:[a-f0-9]{64}\Z")


def execute(command, env=None, *, check=True):
    return subprocess.run(command, env=env, check=check, text=True, capture_output=True, timeout=90)


def image_id(reference):
    return execute(["docker", "image", "inspect", "--format", "{{.Id}}", reference]).stdout.strip()


def container_image(container):
    return execute(["docker", "inspect", "--format", "{{.Image}}", container]).stdout.strip()


def ready(port, expected=None, schema=None, probe=False, timeout=20):
    limit = time.monotonic() + timeout
    while time.monotonic() < limit:
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}/api/health", timeout=1) as reply:
                payload = json.load(reply)
                if (payload.get("status") == "ready" and payload.get("product") == "aegiss"
                        and (expected is None or payload.get("version") == expected)
                        and (schema is None or payload.get("schema_version") == schema)
                        and (reply.headers.get("X-Aegiss-Upgrade") == "read-only") == probe):
                    return payload
        except (OSError, ValueError):
            pass
        time.sleep(.25)
    raise RuntimeError("Compose instance failed its Aegiss readiness check")


def switch(args):
    if not DIGEST.fullmatch(args.candidate) or not DIGEST.fullmatch(args.current):
        raise ValueError("use reviewed immutable local image IDs")
    if args.current == args.candidate or image_id(args.candidate) != args.candidate or image_id(args.current) != args.current:
        raise ValueError("the two reviewed local image IDs must be present and distinct")

    def compose(image, *arguments, check=True):
        prefix = ["docker", "compose", "--project-name", args.project, "--file", str(args.compose)]
        env = dict(os.environ, AEGISS_IMAGE=image, AEGISS_PORT=str(args.port))
        return execute(prefix + list(arguments), env, check=check)

    current_id = compose(args.current, "ps", "--quiet", "aegiss").stdout.strip()
    if not current_id or container_image(current_id) != args.current:
        raise RuntimeError("running Compose service does not match the reviewed current image")
    previous = ready(args.port, timeout=args.timeout)
    schema = previous["schema_version"]
    probe_name = args.project + "-upgrade-" + uuid.uuid4().hex[:10]
    try:
        compose(args.current, "stop", "aegiss")
        # A detached, read-only probe can conflict with the main service's port.
        # Validate replacement only after the selected service has stopped.
        compose(args.candidate, "run", "--no-deps", "--detach", "--service-ports", "--name", probe_name,
                "--pull", "never", "aegiss", "-upgrade-check")
        ready(args.port, args.version, schema, probe=True, timeout=args.timeout)
        execute(["docker", "rm", "-f", probe_name])
        compose(args.candidate, "up", "--detach", "--no-deps", "--pull", "never", "aegiss")
        ready(args.port, args.version, schema, timeout=args.timeout)
        active = compose(args.candidate, "ps", "--quiet", "aegiss").stdout.strip()
        if not active or container_image(active) != args.candidate:
            raise RuntimeError("Compose activated a different image")
    except (OSError, subprocess.SubprocessError, RuntimeError) as failure:
        execute(["docker", "rm", "-f", probe_name], check=False)
        compose(args.current, "up", "--detach", "--no-deps", "--pull", "never", "aegiss")
        ready(args.port, previous["version"], schema, timeout=args.timeout)
        raise RuntimeError("upgrade failed and the previous Compose image was restored") from failure
    return {"previous": args.current, "active": args.candidate, "schema_version": schema, "version": args.version}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--compose", type=Path, default=Path("docker-compose.yml"))
    parser.add_argument("--project", required=True)
    parser.add_argument("--port", type=int, default=8585)
    parser.add_argument("--current", required=True)
    parser.add_argument("--candidate", required=True)
    parser.add_argument("--version", required=True)
    parser.add_argument("--timeout", type=int, default=25)
    parser.add_argument("--lock", type=Path, required=True, help="local lock file for this Compose project")
    args = parser.parse_args()
    try:
        with args.lock.open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            print(json.dumps(switch(args)))
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        details = str(error) if isinstance(error, (ValueError, RuntimeError)) else type(error).__name__
        print(f"Aegiss Compose update: {details}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
