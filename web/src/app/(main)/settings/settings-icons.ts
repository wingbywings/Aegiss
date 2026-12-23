import {
  Activity,
  Binary,
  BookOpen,
  Bot,
  Boxes,
  Cable,
  CloudDownload,
  Container,
  Fingerprint,
  FolderCog,
  FolderOpen,
  Gauge,
  Globe,
  History,
  KeyRound,
  type LucideIcon,
  Package,
  ScrollText,
  SearchCheck,
  Server,
  Settings2,
  Terminal,
  Users,
  Webhook,
  Wrench,
} from "lucide-react";

const NAV_ICONS: Record<string, LucideIcon> = {
  navModels: Boxes,
  navDomains: FolderCog,
  navSettings: Settings2,
};
const SECTION_ICONS: Record<string, LucideIcon> = {
  execution: Boxes,
  access: Fingerprint,
  "outbound-mcp": Cable,
  maintenance: Wrench,
};
const PAGE_ICONS: Record<string, LucideIcon> = {
  llm: Boxes,
  roles: Users,
  policy: Gauge,
  domains: FolderOpen,
  agents: Bot,
  credentials: KeyRound,
  memory: BookOpen,
  sandbox: Container,
  network: Globe,
  websearch: SearchCheck,
  vectors: Binary,
  integration: Webhook,
  keys: KeyRound,
  "mcp-config": Server,
  "api-tokens": KeyRound,
  "mcp-audit": ScrollText,
  diag: Activity,
  records: History,
  logs: Terminal,
  deploy: Package,
  update: CloudDownload,
};

export function navIcon(navKey: string): LucideIcon {
  return NAV_ICONS[navKey] ?? Settings2;
}
export function settingsSectionIcon(id: string): LucideIcon {
  return SECTION_ICONS[id] ?? Settings2;
}
export function settingsPageIcon(id: string): LucideIcon {
  return PAGE_ICONS[id] ?? Settings2;
}
