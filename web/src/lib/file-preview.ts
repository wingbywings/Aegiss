export function isMarkdownFile(path: string) {
  return /\.(md|markdown)$/i.test(path);
}

export type DocumentSegment = { binary: true } | { binary?: false; text: string; next_offset: number; eof: boolean };

// Keep tables and fenced code intact across 32 KiB library chunks. Bound the
// number of reads per page even for very large published documents.
export async function readDocumentPage(
  offset: number,
  markdown: boolean,
  read: (start: number) => Promise<DocumentSegment>,
) {
  let page = await read(offset);
  if (!markdown || page.binary) return page;
  for (let i = 1; i < 4 && !page.eof; i++) {
    const next = await read(page.next_offset);
    if (next.binary) return next;
    page = { ...next, text: page.text + next.text };
  }
  return page;
}

// Only map recognised binary signatures to passive viewer types. In particular
// HTML and SVG are always displayed as source text, never as live documents.
export function viewerType(b: Uint8Array, name: string) {
  const sig = String.fromCharCode(...b.subarray(0, 12));
  if (sig.startsWith("\x89PNG\r\n\x1a\n")) return "image/png";
  if (sig.startsWith("\xff\xd8\xff")) return "image/jpeg";
  if (/^GIF8[79]a/.test(sig)) return "image/gif";
  if (sig.startsWith("RIFF") && sig.endsWith("WEBP")) return "image/webp";
  if (sig.startsWith("%PDF-")) return "application/pdf";
  if (sig.startsWith("RIFF") && sig.endsWith("WAVE")) return "audio/wav";
  if (sig.startsWith("ID3") && /\.mp3$/i.test(name)) return "audio/mpeg";
  if (sig.slice(4, 8) === "ftyp" && /\.mp4$/i.test(name)) return "video/mp4";
  return "";
}

// Bound DOM size even for a comma-only file. null means use source view.
export function tableRows(text: string, separator: string) {
  const rows: string[][] = [];
  let row: string[] = [],
    field = "",
    quoted = false,
    cells = 0;
  for (let i = 0; i <= text.length; i++) {
    const ch = text[i];
    if (quoted) {
      if (ch !== '"') field += ch;
      else if (text[i + 1] === '"') {
        field += '"';
        i++;
      } else quoted = false;
    } else if (ch === '"' && !field) quoted = true;
    else if (ch === separator || ch === "\n" || ch === "\r" || ch === undefined) {
      if (ch === undefined && !row.length && !field) break;
      if (++cells > 10000 || row.length >= 100) return null;
      row.push(field);
      field = "";
      if (ch !== separator) {
        rows.push(row);
        row = [];
        if (ch === "\r" && text[i + 1] === "\n") i++;
      }
    } else field += ch;
  }
  return quoted || !rows.length ? null : rows;
}
