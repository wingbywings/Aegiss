type SettingsSection = {
  id: string;
  navKey?: "navModels" | "navDomains";
  name?: [string, string];
  pages: [string, string, string][];
};

export const outboundMCP = {
  id: "outbound-mcp",
  name: ["对外 MCP 服务", "External MCP server"],
  pages: [
    ["mcp-config", "服务配置", "Server settings"],
    ["api-tokens", "API 令牌", "API tokens"],
    ["mcp-audit", "MCP 审计日志", "MCP audit log"],
  ],
} satisfies SettingsSection;

export const settingsSections: SettingsSection[] = [
  {
    id: "models",
    navKey: "navModels" as const,
    pages: [
      ["llm", "模型管理", "Model catalog"],
      ["roles", "角色模型", "Role models"],
      ["policy", "调用与规划策略", "Call & planning policies"],
    ],
  },
  {
    id: "domains",
    navKey: "navDomains" as const,
    pages: [
      ["domains", "领域信息", "Domain profile"],
      ["agents", "领域 Agent", "Domain agents"],
      ["credentials", "领域凭据", "Domain credentials"],
      ["memory", "记忆设置", "Memory settings"],
    ],
  },
  {
    id: "execution",
    name: ["执行与资源", "Execution"],
    pages: [
      ["sandbox", "任务沙箱", "Task sandbox"],
      ["network", "全局代理", "Network proxy"],
      ["websearch", "联网搜索", "Web search"],
      ["vectors", "向量服务", "Embeddings"],
    ],
  },
  {
    id: "access",
    name: ["凭据与接入", "Access"],
    pages: [
      ["integration", "外部接入", "Integrations"],
      ["keys", "密钥管理", "Encryption keys"],
    ],
  },
  outboundMCP,
  {
    id: "maintenance",
    name: ["运行与维护", "Operations"],
    pages: [
      ["diag", "运行概览", "Overview"],
      ["records", "调用记录", "Model calls"],
      ["logs", "实时日志", "Live logs"],
      ["deploy", "部署信息", "Deployment"],
      ["update", "系统升级", "Updates"],
    ],
  },
];

const systemSections = settingsSections.filter((s) => !s.navKey);

export function resolveSettings(raw: string | null) {
  let requested = raw;
  if (raw === "instance") requested = "policy";
  if (raw === "agent-tools") requested = "agents";
  if (raw === "bindings") requested = "integration";
  const match = settingsSections.find((s) => s.pages.some(([id]) => id === requested));
  const section = match ?? systemSections[0];
  return {
    navKey: section.navKey ?? "navSettings",
    tab: match && requested ? requested : section.pages[0][0],
    section,
    sections: section.navKey ? [section] : systemSections,
  } as const;
}
