import importlib.util
import json
import os
import tempfile
import unittest
from pathlib import Path

MODULE_PATH = Path(__file__).with_name("bgw-wallet.py")
SPEC = importlib.util.spec_from_file_location("bgw_wallet", MODULE_PATH)
assert SPEC and SPEC.loader
bgw = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(bgw)


class TestBGWWallet(unittest.TestCase):
    def test_envelope_round_trip(self):
        payload = {
            "version": 1,
            "alias": "research-evm",
            "note": "test",
            "created_at": "2026-12-23T12:00:00Z",
            "evm_address": "0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266",
            "evm_private_key": "0x" + "1" * 64,
        }
        raw = bgw.encode_envelope(payload)
        self.assertTrue(raw.startswith(bgw.ENVELOPE_MAGIC))
        self.assertNotIn(b"1111111111111111", raw)
        decoded = bgw.decode_envelope(raw)
        self.assertEqual(decoded["alias"], "research-evm")
        self.assertEqual(decoded["evm_address"], payload["evm_address"])
        meta = bgw.public_meta(decoded)
        self.assertNotIn("evm_private_key", meta)

    def test_redact_secrets(self):
        key = "0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80"
        masked = bgw.redact_secrets(f"failed with private_key={key}", [key])
        self.assertNotIn("ac0974be", masked)
        params = bgw.sanitize_params({"evm_private_key": key, "chain": "base"})
        self.assertEqual(params["evm_private_key"], "[REDACTED]")
        self.assertEqual(params["chain"], "base")

    def test_inspect_api_error_detects_json_403(self):
        is_err, msg = bgw.inspect_api_error('{"status": -1, "error_code": 403, "msg": "Forbidden"}', "", 0)
        self.assertTrue(is_err)
        self.assertIn("403", msg)
        self.assertIn("Forbidden", msg)
        ok_err, ok_msg = bgw.inspect_api_error('{"status": 0, "data": []}', "", 0)
        self.assertFalse(ok_err)
        self.assertEqual(ok_msg, "")

    def test_sharded_audit_rollover(self):
        with tempfile.TemporaryDirectory() as tmp:
            old_ws = bgw.DEFAULT_WORKSPACE
            old_max = bgw.DEFAULT_AUDIT_MAX_BYTES
            try:
                bgw.DEFAULT_WORKSPACE = Path(tmp)
                bgw.DEFAULT_AUDIT_MAX_BYTES = 260
                for i in range(4):
                    bgw.append_audit(
                        "swap",
                        "ok",
                        wallet_alias="w1",
                        wallet_address="0xabc",
                        chain="base",
                        params={"seq": i},
                    )
                shards = sorted((Path(tmp) / ".wallet-audit").glob("audit-*.jsonl"))
                self.assertGreaterEqual(len(shards), 2)
                for sh in shards:
                    for line in sh.read_text(encoding="utf-8").splitlines():
                        obj = json.loads(line)
                        self.assertEqual(obj["action"], "swap")
                        self.assertTrue(obj["event_id"])
            finally:
                bgw.DEFAULT_WORKSPACE = old_ws
                bgw.DEFAULT_AUDIT_MAX_BYTES = old_max


if __name__ == "__main__":
    unittest.main()
