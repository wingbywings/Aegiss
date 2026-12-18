import { outboundMCP, resolveSettings } from "../../../lib/settings-sections.ts";
import {
  embeddingMessage,
  fieldName,
  groupTitle,
  mcpServicesPath,
  modelTestMessage,
  networkProxyMessage,
  settingsGroups,
  tokenValidationMessage,
  webSearchDefaultEndpoints,
  webSearchDefaultURL,
  webSearchMessage,
} from "./settings-copy.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("token errors report UTF-8 byte counts without exposing the token", () => {
  const short = "密".repeat(10) + "a";
  const message = tokenValidationMessage(short, true);
  assert.match(message, /当前 31 字节，至少需要 32 字节/);
  assert.ok(!message.includes(short));
  assert.match(tokenValidationMessage(short, false), /31 bytes.*minimum 32 bytes/);
  assert.equal(tokenValidationMessage(short + "b", true), "");
  assert.equal(tokenValidationMessage("x".repeat(8192), true), "");
  assert.match(tokenValidationMessage("x".repeat(8193), true), /8193 字节.*8192 字节/);
  assert.equal(tokenValidationMessage("", true), "");
});

test("token errors identify invalid whitespace and control characters", () => {
  const token = "x".repeat(32);
  assert.match(tokenValidationMessage(" " + token, true), /空白字符/);
  assert.match(tokenValidationMessage(token + "\u3000", false), /whitespace/);
  assert.match(tokenValidationMessage(token + "\r\n", true), /换行符/);
  assert.match(tokenValidationMessage(token + "\0", false), /NUL/);
});

test("model test errors show upstream status and localized network failures", () => {
  for (const zh of [true, false]) {
    assert.match(modelTestMessage(zh, "http", "HTTP 404 Not Found"), /HTTP 404 Not Found/);
    assert.doesNotMatch(modelTestMessage(zh, undefined, "Bad Gateway"), /Bad Gateway/);
  }
  assert.match(modelTestMessage(true, "timeout", "Request timed out"), /请求超时/);
  assert.match(modelTestMessage(false, "timeout", "Request timed out"), /Request timed out/);
});

test("old agent tool links open domain agents without a separate tools menu", () => {
  const page = resolveSettings("agent-tools");
  assert.equal(page.navKey, "navDomains");
  assert.equal(page.tab, "agents");
  assert.ok(!page.section.pages.some(([id]) => id === "agent-tools"));
});

test("system integrations own the Aegiss endpoint while agent services have their own page", () => {
  assert.equal(mcpServicesPath, "/skills/?tab=mcp");
  assert.deepEqual(
    outboundMCP.pages.map(([id]) => id),
    ["mcp-config", "api-tokens", "mcp-audit"],
  );
  for (const [tab] of outboundMCP.pages) {
    const page = resolveSettings(tab);
    assert.equal(page.tab, tab);
    assert.equal(page.navKey, "navSettings");
    assert.equal(page.section.id, "outbound-mcp");
  }
  assert.equal(resolveSettings("integration").section.id, "access");
  assert.equal(resolveSettings("bindings").tab, "integration");
  assert.ok(!resolveSettings("domains").section.pages.some(([id]) => id === "bindings"));
  assert.deepEqual(settingsGroups.integration, ["WEBHOOK"]);
  assert.deepEqual(settingsGroups["mcp-config"], ["MCP"]);
  const groups = Object.values(settingsGroups).flat();
  assert.equal(new Set(groups).size, groups.length);
  assert.equal(groupTitle("MCP", "zh"), "Aegiss 对外 MCP 服务");
  assert.ok(!groups.some((group) => ["CHANNEL", "MCP_STDIO", "MCP_RESOURCE"].includes(group)));
});

test("embedding setup and connection failures have distinct localized diagnostics", () => {
  assert.match(embeddingMessage("embedding_auth")[0], /密钥/);
  assert.match(embeddingMessage("embedding_dimensions")[1], /dimension/);
  assert.match(embeddingMessage("embedding_http")[0], /私网/);
  assert.match(embeddingMessage("embedding_database")[0], /权限/);
});

test("execution settings expose sandbox, network proxy, websearch, and embeddings", () => {
  assert.deepEqual(
    resolveSettings("sandbox").section.pages.map(([id]) => id),
    ["sandbox", "network", "websearch", "vectors"],
  );
  assert.deepEqual(settingsGroups.network, ["NETWORK"]);
  assert.equal(groupTitle("NETWORK", "zh"), "全局出站代理");
  assert.equal(
    fieldName(
      {
        key: "AEGISS_GLOBAL_PROXY",
        group: "NETWORK",
        kind: "proxy",
        locked: false,
        source: "default",
        set: false,
      },
      "zh",
    ),
    "全局代理地址",
  );
  assert.equal(
    fieldName(
      {
        key: "AEGISS_NO_PROXY",
        group: "NETWORK",
        kind: "text",
        locked: false,
        source: "default",
        set: false,
      },
      "zh",
    ),
    "免代理主机列表（NO_PROXY）",
  );
  assert.match(networkProxyMessage("proxy_refused")[0], /host\.docker\.internal/);
  assert.match(networkProxyMessage("proxy_auth")[1], /407/);
  assert.deepEqual(settingsGroups.websearch, [
    "WEBSEARCH",
    "WEBSEARCH_TAVILY",
    "WEBSEARCH_BRAVE",
    "WEBSEARCH_SERPER",
    "WEBSEARCH_SEARXNG",
  ]);
  assert.equal(groupTitle("WEBSEARCH", "zh"), "联网搜索 · 默认路由");
  assert.equal(groupTitle("WEBSEARCH_SEARXNG", "zh"), "SearXNG（自托管，免 API 密钥）");
  assert.equal(
    fieldName(
      {
        key: "AEGISS_WEBSEARCH_PROVIDER",
        group: "WEBSEARCH",
        kind: "websearch-provider",
        locked: false,
        source: "default",
        set: false,
      },
      "zh",
    ),
    "默认搜索引擎",
  );
  assert.match(webSearchMessage("websearch_rate_limit")[0], /限流/);
  assert.match(webSearchMessage("websearch_synthetic_dns")[0], /Fake-IP/);
  assert.match(webSearchMessage("websearch_synthetic_dns")[1], /AEGISS_PUBLIC_DNS_FALLBACK=google/);
  assert.match(webSearchMessage("websearch_proxy_refused")[0], /拒绝连接/);
  assert.match(webSearchMessage("websearch_proxy_refused")[1], /host\.docker\.internal/);
  assert.match(webSearchMessage("websearch_proxy_network")[0], /代理服务器/);
  assert.match(webSearchMessage("websearch_timeout")[1], /timed out/);
  assert.match(webSearchMessage("websearch_auth")[1], /API key/);
  assert.equal(webSearchDefaultURL("WEBSEARCH_TAVILY"), "https://api.tavily.com/search");
  assert.equal(webSearchDefaultURL("AEGISS_WEBSEARCH_TAVILY_BASE_URL"), "https://api.tavily.com/search");
  assert.equal(webSearchDefaultURL("WEBSEARCH_BRAVE"), "https://api.search.brave.com/res/v1/web/search");
  assert.equal(
    webSearchDefaultURL("AEGISS_WEBSEARCH_BRAVE_BASE_URL"),
    "https://api.search.brave.com/res/v1/web/search",
  );
  assert.equal(webSearchDefaultURL("WEBSEARCH_SERPER"), "https://google.serper.dev/search");
  assert.equal(webSearchDefaultURL("AEGISS_WEBSEARCH_SERPER_BASE_URL"), "https://google.serper.dev/search");
  assert.equal(webSearchDefaultEndpoints.WEBSEARCH_DUCKDUCKGO, "https://html.duckduckgo.com/html/");
  assert.equal("resources" in settingsGroups, false);
  assert.equal(resolveSettings("runner").tab, "sandbox");
  assert.equal("runner" in settingsGroups, false);
  assert.ok(
    Object.values(settingsGroups)
      .flat()
      .every((group) => !group.endsWith("_RESOURCE")),
  );
});
