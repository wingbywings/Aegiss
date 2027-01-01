"""Read-only P0 inventory. Input: psql -XqAt -v project=ID -f domain-scan.sql.

Only aggregate statistics leave this process. This estimates file payloads;
it cannot authorize an export or establish that a task can be replayed.
"""
import argparse
from collections import Counter, defaultdict
from contextlib import contextmanager
from dataclasses import dataclass, field
import hashlib
import json
import os
import re
import stat
import sys

MIB = 1 << 20
CACHE = {".venv", "venv", "node_modules", "__pycache__", ".pytest_cache", ".cache",
         ".mypy_cache", ".ruff_cache", ".tmp", ".tool-out"}
PRIVATE = re.compile(
    r"(^|/)(\.git|\.ssh|\.gnupg|\.aws|\.env(\.[^/]*)?|\.netrc|id_(rsa|dsa|ecdsa|ed25519))(/|$)"
    r"|\.(bgwkey|bgwcred|pem|p12|pfx|key|p8|jks|kdbx|age|gpg)($|\.)"
    r"|wallet|mnemonic|credential|private[._ -]?key|api[._ -]?key|seed[._ -]?phrase|secret|keystore|passw(or)?d",
    re.I)
# For evaluating an alternative ONLY. Never infer necessity from a suffix.
SOURCE = re.compile(
    r"(^|/)(makefile|dockerfile|package\.json|requirements\.txt|go\.mod|go\.sum)$"
    r"|\.(py|r|jl|go|rs|sh|bash|zsh|js|jsx|mjs|ts|tsx|java|kt|cpp|c|h|hpp|rb|sql|lua|scala|"
    r"ipynb|toml|ini|cfg|ya?ml|lock|md|rst)$", re.I)
DIR = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW


def valid(path):
    return (isinstance(path, str) and not re.search(r'[\x00-\x1f\\:]', path)
            and not any(p in ("", ".", "..") for p in path.split("/")))


@contextmanager
def directory(parent, path):
    """Walk by directory descriptors. Never follow intermediate symlinks."""
    fd = os.dup(parent)
    try:
        for part in path.split("/"):
            nxt = os.open(part, DIR, dir_fd=fd)
            os.close(fd)
            fd = nxt
        yield fd
    finally:
        os.close(fd)


def files(fd, stats, prefix=""):
    with os.scandir(fd) as entries:
        for entry in entries:
            path = prefix + entry.name
            try:
                info = entry.stat(follow_symlinks=False)
                if stat.S_ISDIR(info.st_mode):
                    with directory(fd, entry.name) as sub:
                        yield from files(sub, stats, path + "/")
                elif stat.S_ISREG(info.st_mode):
                    yield fd, entry.name, path, info
                else:
                    stats["links_or_special"] += 1
            except OSError:
                stats["scan_errors"] += 1


def fingerprint(fd, name, expected):
    def identity(s):
        return s.st_dev, s.st_ino, s.st_size, s.st_mtime_ns, s.st_ctime_ns
    handle = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=fd)
    with os.fdopen(handle, "rb") as stream:
        before = os.fstat(handle)
        if not stat.S_ISREG(before.st_mode) or identity(before) != identity(expected):
            raise OSError("changed file")
        h = hashlib.sha256()
        remaining = before.st_size
        while remaining:
            block = stream.read(min(MIB, remaining))
            if not block:
                raise OSError("truncated file")
            if remaining == before.st_size and block.startswith(b"BGWKEY"):
                return None
            h.update(block)
            remaining -= len(block)
        if identity(os.fstat(handle)) != identity(before):
            raise OSError("unstable file")
        return h.hexdigest()


def add(counter, key, size):
    counter[key + "_files"] += 1
    counter[key + "_bytes"] += size


def catalog(rows):
    rows = iter(rows)
    domain = next(rows, {}).copy()
    if domain.get("type") != "domain" or type(domain["id"]) is not int or domain["id"] <= 0:
        raise ValueError("missing domain")
    groups = defaultdict(list)
    for row in rows:
        if row["type"] == "end":
            if row["id"] != domain["id"] or next(rows, None) is not None:
                raise ValueError("inconsistent catalog")
            return domain, groups
        if row["type"] in ("task", "chat"):
            if type(row["id"]) is not int or row["id"] <= 0:
                raise ValueError("invalid workspace owner")
        groups[row["type"]].append(row)
    raise ValueError("incomplete catalog")


@dataclass
class Plan:
    refs: dict = field(default_factory=lambda: defaultdict(lambda: defaultdict(set)))
    hints: dict = field(default_factory=lambda: defaultdict(set))
    protected: dict = field(default_factory=lambda: defaultdict(set))
    blocked: dict = field(default_factory=dict)
    blobs: dict = field(default_factory=dict)
    stats: Counter = field(default_factory=Counter)
    issues: dict = field(default_factory=lambda: defaultdict(Counter))


def plan(domain, g):
    result = Plan()
    db, blobs, blocked = result.stats, result.blobs, result.blocked
    artifacts = {}
    versions = set()
    problems = defaultdict(set)
    for kind in ("artifact", "delivery"):
        for r in g[kind]:
            if r.get("reason") or PRIVATE.search(r["path"]) or PRIVATE.search(r.get("name", "")):
                blocked[r["digest"]] = r.get("reason") or "sensitive"
            if not re.fullmatch("[a-f0-9]{64}", r["digest"]):
                blocked[r["digest"]] = "invalid_digest"
            if kind == "artifact":
                artifacts[r["id"]] = r["digest"]
    for kind in ("artifact", "delivery"):
        for r in g[kind]:
            digest = r["digest"]
            if digest in blocked:
                db["excluded_" + kind] += 1
                reason = r.get("reason") or ("protected_copy" if kind == "artifact" else blocked[digest])
                db[kind + "_" + reason] += 1
                owner = ("task", r["task"]) if r.get("task") else ("project", domain)
                result.protected[owner].add(r["path"])
                continue
            if blobs.setdefault(digest, r["size"]) != r["size"]:
                raise ValueError("conflicting sizes for digest")
            add(db, kind, r["size"])
            if kind == "delivery":
                versions.add((r["task"], r["rev"]))
                result.refs["task", r["task"]][r["path"]].add(digest)
            elif r.get("task") and valid(r["path"]):
                result.refs["task", r["task"]][r["path"]].add(digest)

    def reference(task, path=None, artifact=None, digest=None):
        if artifact:
            stored = artifacts.get(int(artifact))
            reason = blocked.get(stored)
            if not stored:
                reason = "absent"
            elif not reason and digest and digest != stored:
                reason = "mismatch"
            if reason:
                problems[reason].add((task, int(artifact)))
                if path:
                    result.protected["task", task].add(path)
                return
            digest = digest or stored
        if path:
            result.refs["task", task][path].add(digest or "")

    for r in g["task"] + g["revision"]:
        task = r.get("task", r.get("id"))
        for dep in r.get("dependencies") or []:
            reference(task, dep.get("workspace_path"), dep["artifact_id"], dep.get("sha256"))
        for aid, path in (r.get("imports") or {}).items():
            reference(task, path, aid)
        for aid in r.get("refs") or []:
            reference(task, artifact=aid)
    for r in g["reference"] + g["acceptance"]:
        reference(r["task"], r.get("path"), r.get("id"))
    for r in g["attachments"]:
        for f in r["files"]:
            reference(r["task"], f["path"], f.get("artifact_id"), f.get("sha256"))
            reference(r["task"], f.get("text_path"))
    for r in g["report"]:
        if r["path"]:
            reference(r["task"], r["path"], digest=r["digest"])
            db["named_report_indexes"] += 1
        else:
            db["unnamed_report_indexes"] += 1
            if (r["task"], r["rev"]) not in versions:
                db["unnamed_without_delivery_in_revision"] += 1
    for r in g["receipt"]:
        result.hints["task", r["task"]].add(r["path"])
    for reason, pairs in problems.items():
        db[reason + "_reference_pairs"] = len(pairs)
        for task, _ in pairs:
            result.issues["task", task][reason + "_refs"] += 1
    db.update(unique_blobs=len(blobs), unique_bytes=sum(blobs.values()))
    return result


def roots(base, domain, groups, layout):
    yield ("project", domain), f"projects/{domain}/workspace"
    for r in groups["chat"]:
        yield ("chat", r["id"]), f"sessions/conv-{r['id']}"
    for r in groups["task"]:
        task = r["id"]
        choices = [layout] if layout != "auto" else ["tasks", "explorations"]
        available = []
        for folder in choices:
            try:
                with directory(base, f"{folder}/{task}"):
                    available.append(folder)
            except FileNotFoundError:
                pass
        if len(available) > 1:
            raise ValueError("ambiguous layout, specify --layout")
        yield ("task", task), f"{(available or choices)[0]}/{task}"


def scan(base, rows, verify=False, layout="auto", keep=()):
    domain, g = catalog(rows)
    marker = os.open(".aegiss-instance", os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK, dir_fd=base)
    with os.fdopen(marker, "rb") as f:
        if not stat.S_ISREG(os.fstat(marker).st_mode) or f.read(129) != (domain.pop("instance")+"\n").encode():
            raise ValueError("instance mismatch")
    policy = plan(domain["id"], g)
    scopes = dict(roots(base, domain["id"], g, layout))
    if not (policy.refs.keys() | policy.hints.keys() | policy.protected.keys()
            | policy.issues.keys()) <= scopes.keys():
        raise ValueError("unknown owner")
    pins = defaultdict(set)
    for entry in keep:
        kind, owner, path = entry.split(":", 2)
        key = kind, int(owner)
        if key not in scopes or not valid(path):
            raise ValueError("invalid selection")
        pins[key].add(path)

    totals = Counter()
    summary = defaultdict(Counter)
    detail = {}
    unique = dict(policy.blobs)
    for key, root in scopes.items():
        kind, owner = key
        statrow = policy.issues[key]
        required = policy.refs[key]
        missing = set(required)
        unseen = pins[key].copy()
        try:
            with directory(base, root) as fd:
                for parent, name, path, info in files(fd, statrow):
                    size = info.st_size
                    add(statrow, "all", size)
                    missing.discard(path)
                    matched = {p for p in pins[key] if path == p or path.startswith(p + "/")}
                    unseen -= matched
                    explicit = bool(matched or path in required)
                    if (info.st_nlink > 1 or not valid(path) or PRIVATE.search(path)
                            or path in policy.protected[key]):
                        add(statrow, "excluded", size)
                        statrow["blocked_required"] += int(explicit)
                        continue
                    if not explicit and CACHE.intersection(path.split("/")[:-1]):
                        add(statrow, "cache", size)
                        continue
                    # Domain materials are user-managed inputs, even without a task link.
                    if explicit or kind == "project":
                        if verify:
                            try:
                                digest = fingerprint(parent, name, info)
                            except OSError:
                                statrow["unreadable_or_changed"] += 1
                                continue
                            if not digest or digest in policy.blocked:
                                add(statrow, "excluded", size)
                                statrow["blocked_required"] += 1
                                continue
                            expected = required.get(path, set()) - {""}
                            if expected and digest not in expected:
                                statrow["edited_copies"] += 1
                            if expected - policy.blobs.keys() - {digest}:
                                statrow["unmatched_original"] += 1
                            if digest not in unique:
                                unique[digest] = size
                                add(statrow, "extra_payload", size)
                        add(statrow, "required", size)
                    else:
                        add(statrow, "optional", size)
                        if path in policy.hints[key]:
                            add(statrow, "receipt_extra", size)
                            if SOURCE.search(path):
                                add(statrow, "receipt_source_extra", size)
                        if SOURCE.search(path):
                            add(statrow, "source_doc_extra", size)
                        if size <= 8*MIB:
                            add(statrow, "small_extra", size)
                    if size > 8*MIB:
                        add(statrow, "large", size)
                        if explicit or kind == "project":
                            statrow["large_required"] += 1
        except FileNotFoundError:
            statrow["absent_root"] += 1
        for path in missing:
            expected = required[path]
            if not valid(path) or PRIVATE.search(path) or path in policy.protected[key]:
                statrow["blocked_required"] += 1
            elif expected and "" not in expected and expected <= policy.blobs.keys():
                statrow["recoverable_missing"] += 1
            else:
                statrow["missing_required"] += 1
        statrow["unmatched_pins"] += len(unseen)
        totals.update(statrow)
        summary[kind].update(statrow)
        detail[f"{kind}:{owner}"] = +statrow

    base_bytes = sum(unique.values()) if verify else policy.stats["unique_bytes"] + totals["required_bytes"]
    scenarios = {name: dict(extra_files=totals[name + "_files"],
                            upper_bytes=base_bytes + totals[name + "_bytes"])
                 for name in ("receipt_extra", "receipt_source_extra", "source_doc_extra",
                              "small_extra", "optional")}
    return dict(domain=domain, database=policy.stats, counts={k:len(v) for k,v in g.items()},
                task_states=Counter(r["status"] for r in g["task"]),
                tasks_with_handoff=sum(r["handoff"] for r in g["task"]),
                workspace=+totals, by_scope={k:+v for k,v in summary.items()}, by_owner=detail,
                scenarios=scenarios, estimated_unique_file_bytes=base_bytes if verify else None)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--data", required=True)
    ap.add_argument("--layout", choices=("auto","tasks","explorations"), default="auto")
    ap.add_argument("--keep", action="append", default=[], metavar="SCOPE:ID:PATH")
    ap.add_argument("--hash-required", action="store_true")
    args = ap.parse_args()
    fd = os.open(args.data, DIR)
    try:
        report = scan(fd, map(json.loads, sys.stdin), args.hash_required, args.layout, args.keep)
    finally:
        os.close(fd)
    print(json.dumps(report, indent=2, sort_keys=True))


if __name__ == "__main__":
    try:
        main()
    except (ValueError, OSError, TypeError, KeyError, RecursionError) as exc:
        sys.exit(f"Scan stopped ({type(exc).__name__}). Check input, instance, layout and permissions.")
