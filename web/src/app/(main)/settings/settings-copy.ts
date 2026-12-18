import type { Locale } from "@/lib/locale";

export function tokenValidationMessage(value: string, zh: boolean) {
  if (!value) return "";
  if (value.includes("\0")) return zh ? "请移除空字符（NUL）。" : "Remove null characters (NUL).";
  if (/[\r\n]/.test(value)) return zh ? "请移除换行符。" : "Remove line breaks.";
  if (/^\p{White_Space}|\p{White_Space}$/u.test(value))
    return zh ? "请移除开头或结尾的空白字符。" : "Remove leading or trailing whitespace.";
  const bytes = new TextEncoder().encode(value).length;
  if (bytes < 32)
    return zh
      ? `长度不足，当前 ${bytes} 字节，至少需要 32 字节（UTF-8）。`
      : `Too short. Entered ${bytes} bytes, minimum 32 bytes (UTF-8).`;
  if (bytes > 8192)
    return zh
      ? `长度超限，当前 ${bytes} 字节，最多允许 8192 字节（UTF-8）。`
      : `Too long. Entered ${bytes} bytes, maximum 8192 bytes (UTF-8).`;
  return "";
}

const testReasons: Record<string, string> = {
  timeout: "请求超时，请检查服务响应速度和网络连接。",
  canceled: "请求已取消。",
  dns: "域名解析失败，请检查服务或代理的主机名。",
  certificate: "TLS 证书验证失败，请检查证书和服务域名。",
  refused: "连接被拒绝，请检查服务或代理是否已启动、端口是否正确。",
  reset: "对端重置了连接。",
  network: "无法连接模型服务或代理。",
  invalid_response: "返回的数据格式与所选接口协议不匹配。",
  empty_response: "模型未返回文本。",
  token_limit: "测试已达到输出上限，模型尚未返回正文。",
  provider: "模型服务返回错误。",
};

export function modelTestMessage(zh: boolean, reason?: string, message?: string) {
  if (!reason || !message)
    return zh
      ? "连接测试失败，请检查服务地址、模型、密钥和代理。"
      : "Test failed. Check the endpoint, model, key and proxy.";
  const detail = zh ? (testReasons[reason] ?? message) : message;
  return (zh ? "连接测试失败 · " : "Connection test failed · ") + detail;
}

const embeddingErrors: Record<string, [string, string]> = {
  embedding_database: [
    "数据库未能创建向量索引表，请检查数据库权限和服务日志。",
    "Could not create vector tables. Check database privileges and the service log.",
  ],
  embedding_url: [
    "请填写有效的服务地址，地址中不能包含凭据、查询参数或片段。",
    "Enter a valid URL without credentials, query or fragment.",
  ],
  embedding_http: [
    "HTTP 仅支持私网或回环 IP。请启用局域网 HTTP 或改用 HTTPS。",
    "For HTTP, use a private or loopback IP and enable LAN HTTP. Otherwise use HTTPS.",
  ],
  embedding_config: [
    "请填写模型名称和 2 到 4096 之间的向量维度。",
    "Enter a model name and dimensions between 2 and 4096.",
  ],
  embedding_auth: [
    "鉴权失败，请检查向量服务的 API 密钥和访问权限。",
    "Authentication failed. Check the embedding API key and permissions.",
  ],
  embedding_ca: [
    "无法加载 CA 证书，请检查路径和证书格式。",
    "Cannot load the CA certificate. Check its path and format.",
  ],
  embedding_network: [
    "连接失败或超时，请检查网络、端口和 TLS 证书。",
    "Connection failed or timed out. Check the network, port and TLS certificate.",
  ],
  embedding_model: ["服务返回的模型名称与配置不符。", "The returned model name differs from the configured model."],
  embedding_dimensions: [
    "返回的向量长度与设置的维度不符。请核对模型输出维度。",
    "Vector length mismatch. Check the model output dimensions.",
  ],
  embedding_request: [
    "服务拒绝了请求，请检查模型名称和接口格式。",
    "Request rejected. Check the model name and API format.",
  ],
  embedding_not_found: [
    "找不到接口或模型，请核对服务地址和模型名称。",
    "Endpoint or model not found. Check the URL and model.",
  ],
  embedding_provider: [
    "服务返回错误，请检查服务运行状态和调用限额。",
    "Provider error. Check service health and usage limits.",
  ],
  embedding_legacy: [
    "旧版领域凭据不可共享，请配置实例密钥并移除旧部署绑定。",
    "Domain credentials cannot be shared. Set an instance key and remove legacy deployment bindings.",
  ],
  embedding_invalid_response: [
    "服务未返回有效的非零浮点向量。",
    "The service did not return a valid nonzero float vector.",
  ],
};
export function embeddingMessage(code?: string) {
  return (
    embeddingErrors[code ?? ""] ??
    (["请检查向量服务配置和数据库扩展。", "Check embedding settings and the database extension."] as [string, string])
  );
}

const webSearchErrors: Record<string, [string, string]> = {
  websearch_disabled: ["联网搜索已停用。", "Web search is disabled."],
  websearch_config: [
    "搜索配置不完整：请在下方对应引擎卡片填写所需配置（Tavily/Brave/Serper 需 API 密钥，SearXNG 需服务地址）。",
    "Incomplete web search config: configure the selected engine card below (Tavily/Brave/Serper require an API key; SearXNG requires a base URL).",
  ],
  websearch_url: [
    "搜索服务地址无效，或指向了未获允许的私网/回环地址。",
    "Invalid search endpoint URL, or it targets a blocked private/loopback address.",
  ],
  websearch_synthetic_dns: [
    "检测到代理 Fake-IP（198.18.0.0/15）拦截了直连请求。请在「执行与资源 → 全局代理」配置实际监听的代理地址（本机填 http://127.0.0.1:<端口>，Docker 填 http://host.docker.internal:<端口>），或在纯 TUN 模式下清空全局代理并设置环境变量 AEGISS_PUBLIC_DNS_FALLBACK=google。",
    "Blocked by proxy Fake-IP DNS (198.18.0.0/15). Configure your active proxy URL under Execution → Network proxy (http://127.0.0.1:<port> on host, or http://host.docker.internal:<port> in Docker), or clear Global proxy URL and set AEGISS_PUBLIC_DNS_FALLBACK=google for TUN mode.",
  ],
  websearch_proxy_refused: [
    "代理服务器拒绝连接（Connection Refused）。请确认代理已启动且监听端口正确；若 Aegiss 运行在 Docker 容器内，请将 127.0.0.1 改为宿主机地址（如 http://host.docker.internal:<端口>），并在代理客户端开启「允许局域网连接」。",
    "Proxy connection refused. Verify the proxy is running on that port. If Aegiss runs in Docker, use http://host.docker.internal:<port> instead of 127.0.0.1 and enable Allow LAN in your proxy client.",
  ],
  websearch_proxy_network: [
    "无法连接到所配置的代理服务器，请检查代理地址、协议（http/https/socks5）以及容器/宿主机网络连通性。",
    "Could not connect to the configured proxy. Check the proxy URL, scheme (http/https/socks5), and container/host network reachability.",
  ],
  websearch_timeout: [
    "搜索请求超时，请检查外网连通性或代理节点状态。",
    "Search request timed out. Check internet connectivity or proxy node health.",
  ],
  websearch_http: [
    "HTTP 明文地址需开启「允许局域网 HTTP」。",
    "Plain HTTP endpoints require Allow LAN HTTP to be enabled.",
  ],
  websearch_auth: ["搜索服务鉴权失败，请检查 API 密钥。", "Search authentication failed. Check the API key."],
  websearch_rate_limit: [
    "当前搜索引擎触发了限流或人机验证（如 DuckDuckGo）。建议在设置中配置 Tavily、Brave、Serper 或自建 SearXNG。",
    "The search provider rate-limited or challenged the request (e.g. DuckDuckGo). Configure Tavily, Brave, Serper, or SearXNG in Settings.",
  ],
  websearch_network: [
    "无法连接到搜索服务，请检查网络、DNS 和代理配置。",
    "Could not reach the search service. Check network, DNS, and proxy settings.",
  ],
  websearch_provider: ["上游搜索服务返回错误。", "The upstream search provider returned an error."],
};
export function webSearchMessage(code?: string) {
  return (
    webSearchErrors[code ?? ""] ??
    (["请检查联网搜索配置与网络连通性。", "Check web search settings and connectivity."] as [string, string])
  );
}

const networkProxyErrors: Record<string, [string, string]> = {
  proxy_not_configured: [
    "未配置全局代理地址，当前按系统直连或环境代理处理。",
    "Global proxy URL is not configured; using direct connections or environment proxies.",
  ],
  proxy_invalid: [
    "全局代理地址格式无效，请使用 http://、https://、socks5:// 或 socks5h:// 协议并包含主机名。",
    "Invalid global proxy URL. Use http://, https://, socks5://, or socks5h:// with a hostname.",
  ],
  proxy_refused: [
    "代理服务器拒绝连接（Connection Refused）。请确认代理已启动且端口正确；若 Aegiss 运行在 Docker 容器内，请使用 http://host.docker.internal:<端口>，并在代理客户端开启「允许局域网连接」。",
    "Proxy connection refused. Verify the proxy is running on that port. If Aegiss runs in Docker, use http://host.docker.internal:<port> and enable Allow LAN in your proxy client.",
  ],
  proxy_auth: [
    "代理服务器鉴权失败（HTTP 407），请核对代理用户名与密码。",
    "Proxy authentication failed (HTTP 407). Check proxy credentials.",
  ],
  proxy_network: [
    "无法连接到所配置的代理服务器，请检查代理地址、协议以及容器/宿主机网络连通性。",
    "Could not connect to the configured proxy. Check the proxy URL, scheme, and container/host reachability.",
  ],
  proxy_timeout: [
    "通过全局代理探测外部网络超时，请检查代理节点或上游链路状态。",
    "Probe request through the global proxy timed out. Check proxy node health.",
  ],
  proxy_unreachable: [
    "代理已连接但外部探测不可达，请检查代理出站节点或防火墙规则。",
    "Proxy connected, but the external probe failed. Check upstream proxy routing and firewall rules.",
  ],
};
export function networkProxyMessage(code?: string) {
  return (
    networkProxyErrors[code ?? ""] ??
    (["请检查全局代理地址与网络连通性。", "Check global proxy settings and connectivity."] as [string, string])
  );
}

export const webSearchDefaultEndpoints = {
  WEBSEARCH_TAVILY: "https://api.tavily.com/search",
  WEBSEARCH_BRAVE: "https://api.search.brave.com/res/v1/web/search",
  WEBSEARCH_SERPER: "https://google.serper.dev/search",
  WEBSEARCH_DUCKDUCKGO: "https://html.duckduckgo.com/html/",
} as const;

export function webSearchDefaultURL(groupOrKey: string): string {
  switch (groupOrKey) {
    case "WEBSEARCH_TAVILY":
    case "AEGISS_WEBSEARCH_TAVILY_BASE_URL":
      return webSearchDefaultEndpoints.WEBSEARCH_TAVILY;
    case "WEBSEARCH_BRAVE":
    case "AEGISS_WEBSEARCH_BRAVE_BASE_URL":
      return webSearchDefaultEndpoints.WEBSEARCH_BRAVE;
    case "WEBSEARCH_SERPER":
    case "AEGISS_WEBSEARCH_SERPER_BASE_URL":
      return webSearchDefaultEndpoints.WEBSEARCH_SERPER;
    default:
      return "";
  }
}

export type Setting = {
  key: string;
  group: string;
  kind: string;
  locked: boolean;
  source: "env" | "web" | "default" | "host";
  set: boolean;
  value?: string;
};

export const settingsGroups: Record<string, string[]> = {
  network: ["NETWORK"],
  websearch: ["WEBSEARCH", "WEBSEARCH_TAVILY", "WEBSEARCH_BRAVE", "WEBSEARCH_SERPER", "WEBSEARCH_SEARXNG"],
  vectors: ["EMBEDDING", "EMBEDDING_STANDBY"],
  integration: ["WEBHOOK"],
  "mcp-config": ["MCP"],
  keys: ["VAULT"],
  deploy: ["DEPLOYMENT"],
};
export const mcpServicesPath = "/skills/?tab=mcp";

const groups: Record<string, [string, string]> = {
  LLM: ["模型配置", "Model configuration"],
  LLM_FALLBACK: ["模型配置", "Model configuration"],
  LLM_ALTERNATE: ["模型配置", "Model configuration"],
  VAULT: ["凭据与归档", "Credentials and archives"],
  EMBEDDING: ["主向量服务", "Primary embeddings"],
  EMBEDDING_STANDBY: ["备用向量服务", "Standby embeddings"],
  NETWORK: ["全局出站代理", "Global outbound proxy"],
  WEBSEARCH: ["联网搜索 · 默认路由", "Web search · default routing"],
  WEBSEARCH_TAVILY: ["Tavily", "Tavily"],
  WEBSEARCH_BRAVE: ["Brave Search", "Brave Search"],
  WEBSEARCH_SERPER: ["Serper (Google)", "Serper (Google)"],
  WEBSEARCH_SEARXNG: ["SearXNG（自托管，免 API 密钥）", "SearXNG (self-hosted, no API key)"],
  MCP: ["Aegiss 对外 MCP 服务", "Aegiss MCP server"],
  WEBHOOK: ["Webhook 事件", "Webhook events"],
  DEPLOYMENT: ["启动与部署", "Deployment"],
};

const names: Record<string, [string, string]> = {
  PROVIDER: ["接口协议", "Provider"],
  MODEL: ["模型名称", "Model name"],
  BASE_URL: ["接口地址", "Base URL"],
  API_KEY: ["API 密钥", "API key"],
  PROXY: ["代理地址", "Proxy URL"],
  GLOBAL_PROXY: ["全局代理地址", "Global proxy URL"],
  NO_PROXY: ["免代理主机列表（NO_PROXY）", "Bypass proxy hosts (NO_PROXY)"],
  INPUT_MICROS: ["输入单价", "Input price"],
  OUTPUT_MICROS: ["输出单价", "Output price"],
  THINKING_TYPE: ["思考模式", "Thinking mode"],
  REASONING_EFFORT: ["推理强度", "Reasoning effort"],
  MAX_TOKENS_FIELD: ["输出上限字段", "Token limit field"],
  CREDENTIAL_KEY: ["凭据主密钥", "Vault key"],
  PROJECT_ARCHIVE_KEY: ["领域归档密钥", "Domain archive key"],
  PROJECT: ["所属领域", "Domain"],
  URL: ["服务地址", "Service URL"],
  ALLOW_HTTP: ["允许局域网 HTTP（明文传输）", "Allow LAN HTTP (unencrypted)"],
  CA_FILE: ["CA 证书文件", "CA certificate file"],
  DIMENSIONS: ["向量维度（2–4096）", "Dimensions (2–4096)"],
  READ_TOKEN: ["只读令牌", "Read token"],
  WRITE_TOKEN: ["控制令牌", "Write token"],
  TOKEN: ["访问令牌", "Access token"],
  WEB_ORIGIN: ["工作台来源地址", "Workbench origin"],
  SECRET: ["签名密钥", "Signing secret"],
  RUN_CONTROL: ["允许远程控制运行", "Allow run controls"],
  LISTEN: ["监听地址", "Listen address"],
  DATA_DIR: ["数据目录", "Data directory"],
  PG_DSN: ["主数据库连接", "Main database"],
  CONFIG: ["配置文件路径", "Configuration file"],
  SELFUPDATE: ["自动换装", "Self-update"],
  SETTINGS_ROOT: ["Web 可选资源根目录", "Web resource root"],
};

export function groupTitle(group: string, locale: Locale) {
  return groups[group]?.[locale === "zh" ? 0 : 1] ?? group;
}
export function fieldName(field: Setting, locale: Locale) {
  if (field.key === "AEGISS_WEBSEARCH_PROVIDER") {
    return locale === "zh" ? "默认搜索引擎" : "Default search engine";
  }
  const key = field.key.slice(7);
  const id = key.startsWith(field.group + "_") ? key.slice(field.group.length + 1) : key;
  return names[id]?.[locale === "zh" ? 0 : 1] ?? id;
}
