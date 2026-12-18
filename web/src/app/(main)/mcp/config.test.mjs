import { connectionValues, parseMCPConfig } from "./config.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("MCP import extracts only connection details and separates bearer tokens", () => {
  const cfg = parseMCPConfig(
    JSON.stringify({
      mcpServers: {
        docs: {
          type: "streamable-http",
          url: "https://example.org/mcp",
          project_id: 8,
          visible_agents: ["worker"],
          headers: { authorization: "Bearer dummy", "X-Team": "docs" },
        },
      },
    }),
  );
  assert.deepEqual(cfg, {
    name: "docs",
    transport: "http",
    endpoint: "https://example.org/mcp",
    entries: { "X-Team": "docs" },
    args: [],
    bearer: "dummy",
    insecure: false,
  });
  assert.deepEqual(connectionValues(false, [{ key: "X-Team", value: "docs" }], "Bearer dummy"), {
    Authorization: "Bearer dummy",
    "X-Team": "docs",
  });
  assert.throws(() => connectionValues(false, [{ key: "AUTHORIZATION", value: "second" }], "dummy"));
});
test("stdio import preserves argument boundaries and environment case", () => {
  const cfg = parseMCPConfig(
    '{"name":"docs","command":"node","args":["a b","--flag"],"env":{"TOKEN":"1","Token":"2"}}',
  );
  assert.equal(cfg.transport, "stdio");
  assert.deepEqual(cfg.args, ["a b", "--flag"]);
  assert.deepEqual(cfg.entries, { TOKEN: "1", Token: "2" });
});
test("reject ambiguous or malformed connections", () => {
  for (const input of [
    { mcpServers: { one: {}, two: {} } },
    { command: "node", url: "https://example.org" },
    { command: "node", args: [1] },
    { type: "unknown", url: "x" },
    { url: "x", headers: { a: 1 } },
  ])
    assert.throws(() => parseMCPConfig(JSON.stringify(input)));
});
