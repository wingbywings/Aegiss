import type { MCPServer } from "@/lib/runtime-api";

type Connection = {
  name: string;
  transport: MCPServer["transport"];
  endpoint: string;
  args: string[];
  bearer: string;
  entries: Record<string, string>;
  insecure: boolean;
};

function object(input: unknown): Record<string, unknown> {
  if (!input || typeof input !== "object" || Array.isArray(input)) throw Error("object");
  return input as Record<string, unknown>;
}

// Parse locally. Imported data cannot select a domain, enable a service or grant roles.
export function parseMCPConfig(text: string): Connection {
  let raw = object(JSON.parse(text));
  let name = raw.name;
  if ("mcpServers" in raw || "servers" in raw) {
    const entries = Object.entries(object(raw.mcpServers ?? raw.servers));
    if (entries.length !== 1) throw Error("single");
    name = entries[0][0];
    raw = object(entries[0][1]);
  }
  const kind = raw.transport ?? raw.type ?? (raw.command ? "stdio" : "http");
  const transport = kind === "streamable-http" || kind === "streamableHttp" ? "http" : kind;
  if (transport !== "stdio" && transport !== "http" && transport !== "sse") throw Error("transport");
  const local = transport === "stdio";
  const endpoint = local ? raw.command : raw.url;
  if (
    typeof endpoint !== "string" ||
    !endpoint.trim() ||
    (raw.insecure === true && !/^https:/i.test(endpoint)) ||
    (local ? raw.url || raw.headers || raw.insecure : raw.command || raw.args || (raw.headers && raw.env))
  )
    throw Error("endpoint");
  const args = raw.args ?? [];
  if (!Array.isArray(args) || args.some((a) => typeof a !== "string")) throw Error("args");
  const entries = object(raw.headers ?? raw.env ?? {});
  let bearer = "";
  for (const [key, value] of Object.entries(entries)) {
    if (typeof value !== "string") throw Error("value");
    if (!local && key.toLowerCase() === "authorization" && /^Bearer +\S+$/i.test(value)) {
      if (bearer) throw Error("duplicate");
      bearer = value.replace(/^Bearer +/i, "");
      delete entries[key];
    }
  }
  return {
    name: typeof name === "string" ? name : "",
    transport,
    endpoint,
    args,
    bearer,
    entries: entries as Record<string, string>,
    insecure: raw.insecure === true,
  };
}

export function connectionValues(local: boolean, rows: { key: string; value: string }[], bearer: string) {
  const values: Array<[string, string]> = [];
  const keys = new Set<string>();
  if (!local && bearer.trim()) {
    keys.add("authorization");
    values.push(["Authorization", `Bearer ${bearer.trim().replace(/^Bearer +/i, "")}`]);
  }
  for (const row of rows) {
    const name = row.key.trim();
    if (!name && !row.value) continue;
    const key = local ? name : name.toLowerCase();
    if (!key || keys.has(key)) throw Error("duplicate");
    keys.add(key);
    values.push([name, row.value]);
  }
  return Object.fromEntries(values);
}
