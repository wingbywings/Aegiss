"""Offline fixtures for the P0 inventory. No live database or real workspaces."""
import hashlib
import json
import os
from pathlib import Path
import runpy
import tempfile
import unittest

scan = runpy.run_path(str(Path(__file__).with_name("scan-domain.py")))["scan"]


def sha(data):
    return hashlib.sha256(data).hexdigest()


def task(number=12):
    return dict(type="task", id=number, status="achieved", handoff=False)


def delivery(path, data, rev=1):
    return dict(type="delivery", task=12, path=path, digest=sha(data), size=len(data), rev=rev)


class TestDomainScan(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.base = Path(tmp.name)
        self.fd = os.open(self.base, os.O_RDONLY | os.O_DIRECTORY)
        self.addCleanup(os.close, self.fd)
        self.write(".aegiss-instance", b"instance\n")

    def write(self, path, data):
        dst = self.base / path
        dst.parent.mkdir(parents=True, exist_ok=True)
        dst.write_bytes(data)
        return dst

    def read(self, *rows, **kw):
        catalog = [dict(type="domain", id=42, instance="instance"), *rows, dict(type="end", id=42)]
        return scan(self.fd, catalog, **kw)

    def test_empty_and_unrelated(self):
        self.write("projects/420/workspace/note", b"wrong")
        self.write("tasks/120/data", b"wrong")
        self.write("sessions/conv-50/note", b"wrong")
        self.assertEqual(self.read(verify=True)["estimated_unique_file_bytes"], 0)
        self.assertNotIn("all_files", self.read(task())["workspace"])

    def test_reject_incomplete_or_wrong_instance(self):
        with self.assertRaises(ValueError):
            scan(self.fd, [dict(type="domain", id=42)])
        self.write(".aegiss-instance", b"elsewhere\n")
        with self.assertRaises(ValueError):
            self.read()

    def test_no_pagination_cap(self):
        r = self.read(*(task(i) for i in range(1, 102)))
        self.assertEqual(r["counts"]["task"], 101)

    def test_large_opaque_input_and_pinned_directory(self):
        path = self.write("explorations/12/raw.unknown", b"")
        with path.open("wb") as f:
            f.truncate(2**32 + 7)
        self.write("explorations/12/.cache/pinned/value", b"data")
        self.write("explorations/12/.cache/pinned2/value", b"extra")
        r = self.read(task(), dict(type="attachments", task=12, files=[dict(path="raw.unknown")]),
                      keep=["task:12:.cache/pinned"])
        self.assertEqual(r["workspace"]["required_bytes"], 2**32 + 11)
        self.assertEqual(r["workspace"]["cache_files"], 1)
        self.assertEqual(r["workspace"]["large_required"], 1)

    def test_revisions_and_changed_copies(self):
        self.write("tasks/12/a", b"edited")
        r = self.read(task(), delivery("a", b"old"), delivery("a", b"new", rev=2),
                      delivery("missing", b"new"), verify=True)
        self.assertEqual(r["workspace"]["recoverable_missing"], 1)
        self.assertEqual(r["workspace"]["edited_copies"], 1)
        self.assertEqual(r["estimated_unique_file_bytes"], 12)

    def test_protected_and_aliased_content(self):
        self.write("tasks/12/original", b"abc")
        self.write("tasks/12/renamed", b"abc")
        self.write("tasks/12/.env.dev", b"x")
        self.write("tasks/12/innocent", b"BGWKEYtest")
        blocked = dict(type="artifact", id=7, task=12, path="original", reason="withdrawn",
                       digest=sha(b"abc"), size=3)
        ref = dict(type="reference", task=12, id=7)
        r = self.read(task(), blocked, ref, ref, delivery("original", b"abc"),
                      keep=["task:12:renamed", "task:12:.env.dev", "task:12:innocent"], verify=True)
        self.assertEqual(r["estimated_unique_file_bytes"], 0)
        self.assertEqual(r["database"]["withdrawn_reference_pairs"], 1)
        self.assertEqual(r["workspace"]["excluded_files"], 4)

    def test_project_chat_and_task(self):
        self.write("projects/42/workspace/original", b"x")
        self.write("sessions/conv-3/copy", b"x")
        self.write("tasks/12/report.docx", b"doc")
        self.write("tasks/12/report.docx.txt", b"text")
        self.write("tasks/12/read.py", b"code")
        r = self.read(task(), dict(type="chat", id=3), dict(type="receipt", task=12, path="read.py"),
                      dict(type="attachments", task=12, files=[dict(path="report.docx", text_path="report.docx.txt")]),
                      verify=True, keep=["chat:3:copy"])
        self.assertEqual(r["estimated_unique_file_bytes"], 8)
        self.assertEqual(r["scenarios"]["receipt_extra"]["upper_bytes"], 12)
        self.assertNotIn("report.docx", json.dumps(r))
        self.assertNotIn(sha(b"x"), json.dumps(r))

    def test_symlinks_and_ambiguous_layout(self):
        outside = self.write("tasks/13/other", b"x")
        self.write("tasks/12/note", b"z")
        (self.base / "tasks/12/alias").symlink_to(outside)
        (self.base / "tasks/12/sub").symlink_to(outside.parent)
        w = self.read(task(), dict(type="acceptance", task=12, path="alias"))["workspace"]
        self.assertEqual((w["links_or_special"], w["missing_required"]), (2, 1))
        self.write("explorations/12/note", b"y")
        with self.assertRaises(ValueError):
            self.read(task())
        with self.assertRaises(ValueError):
            self.read(task(), layout="tasks", keep=["task:12:../13/other"])
        with self.assertRaises(ValueError):
            self.read(task(), layout="tasks", keep=["task:13:other"])

    def test_historical_input_and_missing_dependency(self):
        self.write("tasks/12/input", b"abc")
        revision = dict(type="revision", task=12, imports={"7":"input"}, refs=[8])
        artifact = dict(type="artifact", id=7, path="doc", digest=sha(b"abc"), size=3)
        r = self.read(task(), revision, artifact, dict(type="report", task=12, path="", rev=1), verify=True)
        self.assertEqual(r["workspace"]["required_files"], 1)
        self.assertEqual(r["estimated_unique_file_bytes"], 3)
        self.assertEqual(r["database"]["absent_reference_pairs"], 1)
        self.assertEqual(r["database"]["unnamed_without_delivery_in_revision"], 1)

    def test_hard_link_and_oversized_domain_material(self):
        src = self.write("tasks/13/data", b"not this domain")
        dst = self.write("projects/42/workspace/recording", b"")
        with dst.open("wb") as f:
            f.truncate(9 << 20)
        os.link(src, dst.parent / "linked")
        stats = self.read()["workspace"]
        self.assertEqual(stats["large_required"], 1)
        self.assertEqual(stats["excluded_files"], 1)


if __name__ == "__main__":
    unittest.main()
