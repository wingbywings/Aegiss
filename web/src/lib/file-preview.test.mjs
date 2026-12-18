import { isMarkdownFile, readDocumentPage, tableRows, viewerType } from "./file-preview.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

test("recognize Markdown reports by the final extension of the source path", () => {
  for (const path of ["report.md", "reports/本周报告.MD", "notes.Markdown"]) {
    assert.equal(isMarkdownFile(path), true);
  }
  for (const path of ["file.mdx", "report.md.txt", "report.md/page.html", "reportmd", ""]) {
    assert.equal(isMarkdownFile(path), false);
  }
});

test("published Markdown joins chunks verbatim using server byte offsets", async () => {
  const parts = new Map([
    [12, { text: "|项目|", next_offset: 20, eof: false }],
    [20, { text: "数量|\n|---|---|", next_offset: 37, eof: true }],
  ]);
  const read = async (offset) => parts.get(offset);
  assert.deepEqual(await readDocumentPage(12, true, read), {
    text: "|项目|数量|\n|---|---|",
    next_offset: 37,
    eof: true,
  });
  assert.equal(await readDocumentPage(12, false, read), parts.get(12));
  assert.deepEqual(await readDocumentPage(0, true, async () => ({ binary: true })), { binary: true });
});

test("large published Markdown keeps a bounded page and a continuation offset", async () => {
  const read = async (offset) => ({ text: String(offset), next_offset: offset + 1, eof: false });
  assert.deepEqual(await readDocumentPage(0, true, read), { text: "0123", next_offset: 4, eof: false });
});

test("quoted spreadsheet fields, newlines and bounded rows", () => {
  assert.deepEqual(tableRows('a,b\r\n"1,2","two""\nlines"\r\n', ","), [
    ["a", "b"],
    ["1,2", 'two"\nlines'],
  ]);
  assert.deepEqual(tableRows("a\tb\n1\t2", "\t"), [
    ["a", "b"],
    ["1", "2"],
  ]);
  assert.equal(tableRows("a,".repeat(120), ","), null);
  assert.equal(tableRows('"unfinished', ","), null);
});
test("never activate HTML or SVG by file extension", () => {
  for (const name of ["attack.svg", "page.html", "fake.pdf", "fake.png"]) {
    assert.equal(viewerType(Buffer.from("<svg onload='alert(1)'></svg>"), name), "");
  }
  assert.equal(viewerType(Buffer.from("%PDF-1.7"), "download"), "application/pdf");
  assert.equal(viewerType(Buffer.from("GIF89a"), "example.gif"), "image/gif");
});
