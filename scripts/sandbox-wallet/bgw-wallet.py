#!/usr/bin/env python3
"""bgw-wallet: Safe, audited CLI wrapper around bitget-wallet-skill for Aegiss sandboxes.

Design goals:
- Stores wallets as binary envelopes (.bgwkey = b"BGWKEY\\x00\\x01" + zlib(JSON)).
- Never prints raw private keys or mnemonics to stdout/stderr or audit logs.
- Materializes ephemeral 0600 key files under /tmp only during signing, then shreds & deletes.
- Logs every wallet operation to sharded JSONL under /workspace/.wallet-audit/audit-YYYY-MM-DD-NNN.jsonl.
"""

from __future__ import annotations

import argparse
import base64
import datetime as dt
import glob
import json
import os
import re
import secrets
import subprocess
import sys
import tempfile
import time
import uuid
import zlib
from pathlib import Path
from typing import Any

ENVELOPE_MAGIC = b"BGWKEY\x00\x01"
DEFAULT_SKILL_DIR = Path(os.environ.get("BGW_SKILL_DIR", "/opt/bitget-wallet-skill"))
DEFAULT_AUDIT_MAX_BYTES = int(os.environ.get("BGW_AUDIT_MAX_BYTES", str(2 * 1024 * 1024)))
DEFAULT_WORKSPACE = Path(os.environ.get("AEGISS_WORKSPACE", "/workspace"))
DEFAULT_LIBRARY = Path(os.environ.get("AEGISS_LIBRARY", "/library"))

RE_HEX64 = re.compile(r"\b(?:0x)?[0-9a-fA-F]{64}\b")
RE_KV_SECRET = re.compile(
    r"(?i)(private[_-]?key|mnemonic|seed[_-]?phrase|secret[_-]?key)\s*[:=]\s*[\"']?[^\s\"',}]+[\"']?"
)
RE_SOL_KEY = re.compile(r"\b[1-9A-HJ-NP-Za-km-z]{85,92}\b")
RE_SHARD = re.compile(r"^audit-(\d{4}-\d{2}-\d{2})-(\d{3,})\.jsonl$")


def redact_secrets(text: str, extra_secrets: list[str] | None = None) -> str:
    if not text:
        return ""
    out = str(text)
    if extra_secrets:
        for sec in extra_secrets:
            if sec and len(sec) >= 8:
                out = out.replace(sec, "[REDACTED]")
                if sec.startswith("0x") and len(sec) > 10:
                    out = out.replace(sec[2:], "[REDACTED]")
    out = RE_KV_SECRET.sub(r"\1=[REDACTED]", out)
    out = RE_HEX64.sub("[REDACTED_HEX64]", out)
    out = RE_SOL_KEY.sub("[REDACTED_KEY]", out)
    return out


def sanitize_params(params: dict[str, Any], extra_secrets: list[str] | None = None) -> dict[str, Any]:
    cleaned: dict[str, Any] = {}
    for k, v in params.items():
        lk = k.lower()
        if any(tok in lk for tok in ("private", "mnemonic", "secret", "seed")):
            cleaned[k] = "[REDACTED]"
        elif isinstance(v, str):
            cleaned[k] = redact_secrets(v, extra_secrets)
        else:
            cleaned[k] = v
    return cleaned


def safe_filename(alias: str) -> str:
    s = alias.strip().lower()
    out = []
    last_dash = False
    for ch in s:
        if ("a" <= ch <= "z") or ("0" <= ch <= "9"):
            out.append(ch)
            last_dash = False
        elif ch in "-_ \t\r\n":
            if out and not last_dash:
                out.append("-")
                last_dash = True
    name = "".join(out).strip("-_") or "wallet"
    return name[:64] + ".bgwkey"


def encode_envelope(data: dict[str, Any]) -> bytes:
    payload = dict(data)
    payload.setdefault("version", 1)
    payload.setdefault("created_at", dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"))
    raw = json.dumps(payload, separators=(",", ":"), ensure_ascii=False).encode("utf-8")
    return ENVELOPE_MAGIC + zlib.compress(raw)


def decode_envelope(raw: bytes) -> dict[str, Any]:
    if len(raw) < len(ENVELOPE_MAGIC) or raw[: len(ENVELOPE_MAGIC)] != ENVELOPE_MAGIC:
        raise ValueError("invalid wallet envelope header")
    inflated = zlib.decompress(raw[len(ENVELOPE_MAGIC) :])
    data = json.loads(inflated.decode("utf-8"))
    if data.get("version") != 1 or not str(data.get("alias", "")).strip():
        raise ValueError("invalid wallet envelope payload")
    return data


def public_meta(data: dict[str, Any], path: Path | None = None) -> dict[str, Any]:
    meta: dict[str, Any] = {
        "alias": data.get("alias", ""),
        "note": data.get("note", ""),
        "evm_address": data.get("evm_address", ""),
        "sol_address": data.get("sol_address", ""),
        "created_at": data.get("created_at", ""),
    }
    if path is not None:
        meta["path"] = str(path)
    return meta


def audit_dir() -> Path:
    ws = DEFAULT_WORKSPACE
    if not ws.exists():
        ws = Path.cwd()
    return ws / ".wallet-audit"


def active_shard_path(day: str, extra_bytes: int) -> Path:
    adir = audit_dir()
    adir.mkdir(parents=True, exist_ok=True)
    max_idx = 0
    for entry in adir.iterdir():
        if not entry.is_file():
            continue
        m = RE_SHARD.match(entry.name)
        if m and m.group(1) == day:
            max_idx = max(max_idx, int(m.group(2)))
    if max_idx == 0:
        return adir / f"audit-{day}-001.jsonl"
    current = adir / f"audit-{day}-{max_idx:03d}.jsonl"
    if current.exists() and current.stat().st_size + extra_bytes > DEFAULT_AUDIT_MAX_BYTES:
        return adir / f"audit-{day}-{max_idx + 1:03d}.jsonl"
    return current


def append_audit(
    action: str,
    status: str,
    *,
    wallet_alias: str = "",
    wallet_address: str = "",
    chain: str = "",
    params: dict[str, Any] | None = None,
    tx_hash: str = "",
    order_id: str = "",
    duration_ms: int = 0,
    error: str = "",
    extra_secrets: list[str] | None = None,
) -> None:
    now = dt.datetime.now(dt.timezone.utc)
    event = {
        "event_id": str(uuid.uuid4()),
        "timestamp": now.strftime("%Y-%m-%dT%H:%M:%SZ"),
        "action": action,
        "wallet_alias": wallet_alias,
        "wallet_address": wallet_address,
        "chain": chain,
        "params": sanitize_params(params or {}, extra_secrets),
        "status": status,
        "tx_hash": tx_hash,
        "order_id": order_id,
        "duration_ms": duration_ms,
        "error": redact_secrets(error, extra_secrets),
        "source": os.environ.get("AEGISS_SANDBOX_OWNER", "worker-sandbox"),
    }
    line = (json.dumps(event, ensure_ascii=False) + "\n").encode("utf-8")
    shard = active_shard_path(now.strftime("%Y-%m-%d"), len(line))
    with open(shard, "ab") as f:
        f.write(line)
    try:
        os.chmod(shard, 0o600)
    except OSError:
        pass


def discover_wallets() -> list[tuple[Path, dict[str, Any]]]:
    found: list[tuple[Path, dict[str, Any]]] = []
    seen: set[str] = set()
    search_roots = [DEFAULT_LIBRARY / "latest", DEFAULT_WORKSPACE, Path.cwd()]
    for root in search_roots:
        if not root.exists():
            continue
        for p_str in sorted(glob.glob(str(root / "*.bgwkey"))):
            p = Path(p_str)
            real = str(p.resolve())
            if real in seen or not p.is_file():
                continue
            try:
                data = decode_envelope(p.read_bytes())
                seen.add(real)
                found.append((p, data))
            except Exception:
                continue
    return found


def resolve_wallet(wallet_path: str = "", alias: str = "") -> tuple[Path, dict[str, Any]]:
    if wallet_path:
        p = Path(wallet_path)
        if not p.is_file():
            raise FileNotFoundError(f"wallet file not found: {wallet_path}")
        return p, decode_envelope(p.read_bytes())
    wallets = discover_wallets()
    if alias:
        low = alias.strip().lower()
        for p, data in wallets:
            if str(data.get("alias", "")).strip().lower() == low:
                return p, data
        raise FileNotFoundError(f"wallet alias not found: {alias}")
    if wallets:
        return wallets[0]
    raise FileNotFoundError(
        "no .bgwkey wallet found in /library/latest or /workspace; run 'bgw-wallet init --alias <name>' first"
    )


def generate_keypair_material(alias: str, note: str) -> dict[str, Any]:
    evm_priv_hex = ""
    evm_addr = ""
    sol_priv_b58 = ""
    sol_addr = ""
    mnemonic_phrase = ""

    # Generate EVM keypair using eth_account if available.
    try:
        from eth_account import Account  # type: ignore

        try:
            from mnemonic import Mnemonic  # type: ignore

            mnemo = Mnemonic("english")
            mnemonic_phrase = mnemo.generate(strength=128)
            Account.enable_unaudited_hdwallet_features()
            acct = Account.from_mnemonic(mnemonic_phrase)
            evm_priv_hex = "0x" + acct.key.hex().removeprefix("0x")
            evm_addr = acct.address
        except ImportError:
            acct = Account.create(secrets.token_hex(32))
            evm_priv_hex = "0x" + acct.key.hex().removeprefix("0x")
            evm_addr = acct.address
    except ImportError as exc:
        raise RuntimeError(f"eth-account is required to generate EVM wallets: {exc}") from exc

    # Generate Solana Ed25519 keypair using pynacl + base58 if available.
    try:
        import base58  # type: ignore
        from nacl.signing import SigningKey  # type: ignore

        sk = SigningKey.generate()
        pk = sk.verify_key
        sol_priv_b58 = base58.b58encode(bytes(sk) + bytes(pk)).decode("ascii")
        sol_addr = base58.b58encode(bytes(pk)).decode("ascii")
    except ImportError:
        pass

    return {
        "version": 1,
        "alias": alias.strip(),
        "note": note.strip(),
        "created_at": dt.datetime.now(dt.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "evm_address": evm_addr,
        "sol_address": sol_addr,
        "evm_private_key": evm_priv_hex,
        "sol_private_key": sol_priv_b58,
        "mnemonic": mnemonic_phrase,
    }


def shred_and_remove(path: Path) -> None:
    try:
        if path.exists():
            size = max(path.stat().st_size, 64)
            with open(path, "r+b") as f:
                f.write(b"\x00" * size)
                f.flush()
                os.fsync(f.fileno())
            path.unlink()
    except OSError:
        try:
            path.unlink(missing_ok=True)
        except OSError:
            pass


def run_skill_script(
    script_name: str,
    script_args: list[str],
    extra_secrets: list[str] | None = None,
) -> tuple[int, str, str]:
    script_path = DEFAULT_SKILL_DIR / "scripts" / script_name
    if not script_path.is_file():
        return 127, "", f"bitget-wallet-skill script not found: {script_path}"
    cmd = [sys.executable, str(script_path), *script_args]
    proc = subprocess.run(cmd, capture_output=True, text=True, check=False)
    out = redact_secrets(proc.stdout, extra_secrets)
    err = redact_secrets(proc.stderr, extra_secrets)
    return proc.returncode, out, err


def extract_tx_refs(text: str) -> tuple[str, str]:
    tx_hash = ""
    order_id = ""
    try:
        obj = json.loads(text)
        if isinstance(obj, dict):
            data = obj.get("data", obj) if isinstance(obj.get("data"), dict) else obj
            for k in ("txHash", "tx_hash", "txid", "signature", "hash"):
                if data.get(k):
                    tx_hash = str(data[k])
                    break
            for k in ("orderId", "order_id"):
                if data.get(k):
                    order_id = str(data[k])
                    break
    except Exception:
        pass
    return tx_hash, order_id


def cmd_init(args: argparse.Namespace) -> int:
    start = time.monotonic()
    alias = args.alias.strip()
    if not alias:
        print(json.dumps({"error": "alias is required"}), file=sys.stderr)
        return 2
    out_path = Path(args.out) if args.out else (DEFAULT_WORKSPACE / safe_filename(alias))
    if out_path.exists() and not args.force:
        print(json.dumps({"error": f"file already exists: {out_path}"}), file=sys.stderr)
        return 1
    try:
        secret = generate_keypair_material(alias, args.note or "")
        out_path.parent.mkdir(parents=True, exist_ok=True)
        raw = encode_envelope(secret)
        out_path.write_bytes(raw)
        try:
            os.chmod(out_path, 0o600)
        except OSError:
            pass
        meta = public_meta(secret, out_path)
        meta["note_for_user"] = (
            "Wallet created as binary .bgwkey envelope. Publish this file to the domain library "
            "after human confirmation so all tasks in this domain can share it."
        )
        append_audit(
            "init",
            "ok",
            wallet_alias=meta["alias"],
            wallet_address=meta.get("evm_address", ""),
            params={"out": str(out_path), "evm_address": meta.get("evm_address", ""), "sol_address": meta.get("sol_address", "")},
            duration_ms=int((time.monotonic() - start) * 1000),
        )
        print(json.dumps(meta, ensure_ascii=False, indent=2))
        return 0
    except Exception as exc:
        append_audit("init", "error", wallet_alias=alias, error=str(exc), duration_ms=int((time.monotonic() - start) * 1000))
        print(json.dumps({"error": redact_secrets(str(exc))}), file=sys.stderr)
        return 1


def cmd_list(_args: argparse.Namespace) -> int:
    items = [public_meta(data, p) for p, data in discover_wallets()]
    print(json.dumps({"wallets": items}, ensure_ascii=False, indent=2))
    return 0


def cmd_address(args: argparse.Namespace) -> int:
    try:
        p, data = resolve_wallet(args.wallet or "", args.alias or "")
        meta = public_meta(data, p)
        append_audit(
            "address",
            "ok",
            wallet_alias=meta["alias"],
            wallet_address=meta.get("evm_address", ""),
            params={"path": str(p)},
        )
        print(json.dumps(meta, ensure_ascii=False, indent=2))
        return 0
    except Exception as exc:
        append_audit("address", "error", error=str(exc))
        print(json.dumps({"error": redact_secrets(str(exc))}), file=sys.stderr)
        return 1


def inspect_api_error(stdout: str, stderr: str, rc: int) -> tuple[bool, str]:
    """Detect upstream failures even when a CLI exits 0 with an error JSON payload."""
    if rc != 0:
        return True, (stderr.strip() or stdout.strip() or f"exit code {rc}")
    text = stdout.strip()
    if text:
        try:
            obj = json.loads(text)
            if isinstance(obj, dict):
                status_val = obj.get("status")
                err_code = obj.get("error_code")
                if status_val == -1 or err_code not in (None, 0, "0", ""):
                    msg = str(obj.get("msg") or obj.get("message") or obj.get("error") or "API error")
                    prefix = str(err_code) if err_code not in (None, 0, "0", "") else ""
                    return True, f"{prefix}: {msg}".strip(": ")
        except Exception:
            pass
    return False, ""


def match_wallet_alias(address: str) -> str:
    if not address:
        return ""
    low = address.lower()
    for _p, data in discover_wallets():
        evm = str(data.get("evm_address", ""))
        sol = str(data.get("sol_address", ""))
        if (evm and evm.lower() == low) or (sol and sol == address):
            return str(data.get("alias", ""))
    return ""


def cmd_readonly(action: str, args: argparse.Namespace) -> int:
    start = time.monotonic()
    forwarded = list(args.extra)
    if forwarded and forwarded[0] == "--":
        forwarded = forwarded[1:]
    subcmd_map = {
        "balance": "batch-v2",
        "security": "check-swap-token",
        "quote": "quote",
        "order-status": "get-order-details",
        "token-price": "token-price",
    }
    api_subcmd = subcmd_map[action]
    chain = ""
    wallet_addr = ""
    for i, tok in enumerate(forwarded):
        if tok == "--chain" and i + 1 < len(forwarded):
            chain = forwarded[i + 1]
        elif tok in ("--address", "--from-address") and i + 1 < len(forwarded):
            wallet_addr = forwarded[i + 1]
    wallet_alias = match_wallet_alias(wallet_addr)
    rc, out, err = run_skill_script("bitget-wallet-agent-api.py", [api_subcmd, *forwarded])
    is_err, err_msg = inspect_api_error(out, err, rc)
    append_audit(
        action,
        "error" if is_err else "ok",
        wallet_alias=wallet_alias,
        wallet_address=wallet_addr,
        chain=chain,
        params={"args": forwarded},
        duration_ms=int((time.monotonic() - start) * 1000),
        error=err_msg,
    )
    if out:
        sys.stdout.write(out)
    if err:
        sys.stderr.write(err)
    return rc


def cmd_sign_and_send(action: str, args: argparse.Namespace) -> int:
    start = time.monotonic()
    script_name = "order_make_sign_send.py" if action == "swap" else "transfer_make_sign_send.py"
    forwarded = list(args.extra)
    if forwarded and forwarded[0] == "--":
        forwarded = forwarded[1:]
    chain = ""
    for i, tok in enumerate(forwarded):
        if tok in ("--chain", "--from-chain") and i + 1 < len(forwarded):
            chain = forwarded[i + 1]

    wallet_alias = ""
    wallet_addr = ""
    secrets_list: list[str] = []
    temp_files: list[Path] = []
    try:
        p, data = resolve_wallet(args.wallet or "", args.alias or "")
        wallet_alias = str(data.get("alias", ""))
        evm_key = str(data.get("evm_private_key", ""))
        sol_key = str(data.get("sol_private_key", ""))
        mnemonic_str = str(data.get("mnemonic", ""))
        for s in (evm_key, sol_key, mnemonic_str):
            if s:
                secrets_list.append(s)

        is_sol = chain.lower() in ("sol", "solana")
        wallet_addr = str(data.get("sol_address" if is_sol else "evm_address", ""))

        key_flag = "--private-key-file-sol" if is_sol else "--private-key-file"
        key_val = sol_key if is_sol else evm_key
        if not key_val:
            raise ValueError(f"wallet '{wallet_alias}' has no {'Solana' if is_sol else 'EVM'} private key")

        fd, tmp_name = tempfile.mkstemp(prefix=".bgw-ephemeral-", dir="/tmp")
        tmp_path = Path(tmp_name)
        temp_files.append(tmp_path)
        os.close(fd)
        tmp_path.write_text(key_val.strip() + "\n", encoding="utf-8")
        os.chmod(tmp_path, 0o600)

        rc, out, err = run_skill_script(script_name, [*forwarded, key_flag, str(tmp_path)], extra_secrets=secrets_list)
        tx_hash, order_id = extract_tx_refs(out)
        is_err, err_msg = inspect_api_error(out, err, rc)
        append_audit(
            action,
            "error" if is_err else "ok",
            wallet_alias=wallet_alias,
            wallet_address=wallet_addr,
            chain=chain,
            params={"wallet_path": str(p), "args": forwarded},
            tx_hash=tx_hash,
            order_id=order_id,
            duration_ms=int((time.monotonic() - start) * 1000),
            error=err_msg,
            extra_secrets=secrets_list,
        )
        if out:
            sys.stdout.write(out)
        if err:
            sys.stderr.write(err)
        return rc
    except Exception as exc:
        msg = redact_secrets(str(exc), secrets_list)
        append_audit(
            action,
            "error",
            wallet_alias=wallet_alias,
            wallet_address=wallet_addr,
            chain=chain,
            params={"args": forwarded},
            duration_ms=int((time.monotonic() - start) * 1000),
            error=msg,
            extra_secrets=secrets_list,
        )
        print(json.dumps({"error": msg}), file=sys.stderr)
        return 1
    finally:
        for tp in temp_files:
            shred_and_remove(tp)


def cmd_audit_tail(args: argparse.Namespace) -> int:
    adir = audit_dir()
    if not adir.exists():
        print(json.dumps({"items": [], "shards": []}))
        return 0
    shards = sorted([p for p in adir.iterdir() if p.is_file() and RE_SHARD.match(p.name)], key=lambda x: x.name, reverse=True)
    items: list[dict[str, Any]] = []
    for sh in shards:
        lines = [ln.strip() for ln in sh.read_text(encoding="utf-8", errors="replace").splitlines() if ln.strip()]
        for ln in reversed(lines):
            try:
                obj = json.loads(ln)
                obj["shard"] = sh.name
                items.append(obj)
            except Exception:
                continue
            if len(items) >= args.limit:
                break
        if len(items) >= args.limit:
            break
    print(json.dumps({"items": items, "shards": [s.name for s in shards]}, ensure_ascii=False, indent=2))
    return 0


def cmd_export_backup(args: argparse.Namespace) -> int:
    if not args.i_understand_expose_secret:
        print(
            "Refusing to expose secrets without --i-understand-expose-secret (human offline backup only).",
            file=sys.stderr,
        )
        return 2
    p, data = resolve_wallet(args.wallet or "", args.alias or "")
    append_audit("export_backup", "ok", wallet_alias=str(data.get("alias", "")), wallet_address=str(data.get("evm_address", "")), params={"path": str(p)})
    print(json.dumps(data, ensure_ascii=False, indent=2))
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog="bgw-wallet", description="Audited Bitget Wallet CLI wrapper for Aegiss")
    sub = parser.add_subparsers(dest="command", required=True)

    p_init = sub.add_parser("init", help="Generate a fresh .bgwkey wallet envelope (prints public addresses only)")
    p_init.add_argument("--alias", required=True)
    p_init.add_argument("--note", default="")
    p_init.add_argument("--out", default="")
    p_init.add_argument("--force", action="store_true")

    sub.add_parser("list", help="List available wallets in /library/latest and /workspace")

    p_addr = sub.add_parser("address", help="Print public addresses of a wallet")
    p_addr.add_argument("--wallet", default="")
    p_addr.add_argument("--alias", default="")

    for name in ("balance", "security", "quote", "order-status", "token-price"):
        p_ro = sub.add_parser(name, help=f"Read-only query: {name}")
        p_ro.add_argument("extra", nargs=argparse.REMAINDER)

    for name in ("swap", "transfer"):
        p_tx = sub.add_parser(name, help=f"Sign and broadcast: {name}")
        p_tx.add_argument("--wallet", default="")
        p_tx.add_argument("--alias", default="")
        p_tx.add_argument("extra", nargs=argparse.REMAINDER)

    p_tail = sub.add_parser("audit-tail", help="Inspect recent sharded audit events")
    p_tail.add_argument("--limit", type=int, default=20)

    p_exp = sub.add_parser("export-backup", help="Human-only offline backup export")
    p_exp.add_argument("--wallet", default="")
    p_exp.add_argument("--alias", default="")
    p_exp.add_argument("--i-understand-expose-secret", action="store_true")

    return parser


def main() -> int:
    parser = build_parser()
    args = parser.parse_args()
    cmd = args.command
    if cmd == "init":
        return cmd_init(args)
    if cmd == "list":
        return cmd_list(args)
    if cmd == "address":
        return cmd_address(args)
    if cmd in ("balance", "security", "quote", "order-status", "token-price"):
        return cmd_readonly(cmd, args)
    if cmd in ("swap", "transfer"):
        return cmd_sign_and_send(cmd, args)
    if cmd == "audit-tail":
        return cmd_audit_tail(args)
    if cmd == "export-backup":
        return cmd_export_backup(args)
    return 2


if __name__ == "__main__":
    sys.exit(main())
