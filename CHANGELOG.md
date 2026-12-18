# Aegiss 更新记录

## [Unreleased]

- **会话固定高度内部滚动与历史分页加载**：
  - 将「独立对话」消息区域调整为参照任务会话的固定高度内部滚动布局，避免长会话拉长整页，并把审批现场提示固定在滚动区上方。
  - 为独立对话（`GET /api/v1/conversations/{id}/activities?before=&limit=`）与任务会话（`GET /api/v1/explorations/{id}/activities?before=&limit=&session=&q=`）新增后端游标分页，默认加载最近 50 条记录，向上滚动自动加载更早历史并保持阅读位置。
  - 新增 `GET /api/v1/explorations/{id}/activity-summary` 聚合任务 Token、各会话最新模型及审批映射，前端仅通过 `?after=` 订阅最新事件流。
  - 修复独立对话 SSE（`/api/v1/conversations/{id}/events`）重放历史时仅单次读取最早 500 条记录的问题，改为循环分页读取直到游标末尾。

## [v1.0.0] - 2026-12-18 · 首次公开发布（Initial Public Release）

Aegiss 首个公开发行版本，提供完整的自托管 ReAct 任务工作台、领域隔离与审批治理、长期记忆与知识图谱，以及单二进制内嵌 Web 控制台。

### 核心能力

- **ReAct 多轮探索与并发执行**：支持事件驱动 `Planner`（800ms 防抖、心跳与空转纠偏）、并发 `Worker` 池、DAG 意图拓扑可视化、`Steer/Kill` 介入、Intent `pause`/`resume`/`rerun`、旁路问答（`/btw`）、任务附件上传、同领域任务报告引用，以及独立复核与证据验收。
- **独立对话与领域 Agent**：内置技术专家 `@auto`（管理当前领域任务与 Worker）与通用助手，支持自定义领域 Agent、模型覆盖、`/stop` 中断及多轮持久化对话。
- **领域资料、成果库与知识图谱**：支持批量上传与文本提取（UTF-8 文本、文字版 PDF、DOCX、XLSX）、全文检索与分段读取；支持发布版本化成果跨任务引用；支持长期记忆核实、语义/关键词/图谱混合召回与可配置的记忆质量巡检。
- **全局技能与 MCP 服务**：支持 `SKILL.md` 在线编辑与调用统计，内置 `playwright-cli` v3 浏览器沙箱（截图、PDF、多标签页、视口切换、控制台、录像与追踪）；支持全局或限定领域的 `stdio`/`http`/`sse` MCP 服务自动探测与工具授权；提供统一的对外 MCP 接口（`POST /api/v1/mcp`）与作用域 API 令牌、审计日志。

### 安全与隔离

- **加密存储与凭据脱敏**：首次启动自动生成 `.credential-key`（或通过 `AEGISS_CREDENTIAL_KEY` 注入），使用 AES-256-GCM 静态加密领域凭据、`llm_profiles.api_key` 与 `mcp_servers.env`；实例设置 `.settings.enc` 与 Jev 配置 `.approval-jev.enc` 独立加密保存；支持全链路凭据脱敏指纹。
- **最小权限沙箱与网络防护**：Docker 沙箱通过受限 `docker-proxy` 运行，默认关闭 `CAP_NET_RAW`（`AEGISS_SANDBOX_ALLOW_NET_RAW=false`）并启用 `no-new-privileges:true`；`WebFetch` 默认拦截回环、内网、链路本地与云元数据网段及非公网重定向；支持 `AEGISS_TRUST_PROXY=1` 识别受信任 HTTPS 反向代理的 `X-Forwarded-Proto`。
- **审批治理与入口限流**：统一全局工具拦截规则与可选 Jev 模型复核（支持策略模拟）；管理员登录/初始化、Webhook 与对外 MCP 接口内置按客户端 IP 的防爆破限流；HTTP 响应默认附带 `X-Frame-Options: SAMEORIGIN`、`Referrer-Policy`、`Permissions-Policy` 与 `Content-Security-Policy` 安全响应头。

### 部署、恢复与运维

- **单二进制与容器编排**：`./build.sh` 将静态导出的 Next.js Web 控制台内嵌于单一 Go 二进制（同时构建 `aegiss-recovery`）；提供 `./install.sh`、`./update.sh`（支持 `--with-sandbox`、升级前 `pg_dump` 快照与健康检查失败自动回滚）、`docker-compose.yml` 与内置系统自升级。
- **加密备份与一致恢复**：随附 `aegiss-recovery` 支持生成 `age` X25519 密钥、校验清单（`inventory`）以及整机/单领域加密备份与隔离恢复。
- **开源工程规范**：采用 GNU AGPL-3.0 许可证并在 Web 控制台提供对应法律声明；随附 GitHub Actions CI/Release 工作流、`SECURITY.md`、`CONTRIBUTING.md`、`CODE_OF_CONDUCT.md` 与 Dependabot 配置。

### 致谢

Aegiss 延续了 ARTEX 项目的部分通用基础设施和相应授权，原项目及作者贡献随 Git 历史保留。
