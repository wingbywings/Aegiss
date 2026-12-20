# Aegiss 更新记录

## [Unreleased]

### 新增功能

- **任务工作区导入**　文件页工具栏新增「从成果库导入」，支持搜索和批量选择同领域的文件及程序。已结束的任务也可复制文件，保留原有结果和修订号。
- **成果分类与取消引用**　新增 schema 74，已有成果自动分类。资料可引用或取消引用，文件和程序可批量导入。创建研究任务的入口移到独立成果库。
- **已有任务批量导入**　在任务文件页按版本勾选成果，资料可设为依赖，文件可只复制或同时添加依赖。界面区分引用、工作区副本、任务依赖和继承策略。研究版本保存提交时的依赖，后续期次可沿用。成果库区分继续已有研究和从普通报告创建第一期。新增 schema 73。
- **任务依赖和成果复用**　普通任务和连续研究可从当前领域选择已有成果，按类型导入原文件或引用版本。续期可固定版本、跟随同来源最新版或不继承。新增 schema 72。修复 `source_task=2` 引用识别，区分成果库参数、授权、缺失和工作区越界错误。
- **连续研究创建与对比**　新增固定角色「研究规划助手」和 schema 71。可用自然语言生成草稿、选用五类模板或手动配置。预览后选择立即执行或仅创建。系统自动编号，支持按期次和名称查看成果、对比差异及继续研究。任务列表标出「连续研究」。创建时可选择每周、每隔若干天或每隔若干小时运行，确认对比基准后单独启用。草稿和已启用的计划都可修改周期，在途任务不受影响。
- **周期研究计划与站内收件箱**　新增 schema 70。在连续研究页按指定时区预览三次执行时间，确认启用或立即试跑。每期独立建任务，按调用、Token、金额、并发和时限控制用量。审批、证据缺口、预算和变化进入收件箱，无变化单独汇总。验收与正式基线仍由用户确认。
- **历史执行者结果**　修订目标或描述后，会话页可查询旧修订 Worker 的状态、输出和错误，并打开对应执行轨迹。`GET /api/v1/explorations/{id}/worker-history` 支持按关键词和游标分页。
- **连续研究与正式基线**　新增 schema 69。可从已确认成果发起下一期独立 ReAct 任务，冻结上期对象、指标和来源。服务端校验 `competitor_tracking_v1` 结构化数据，生成 Markdown 报告并计算确定性差异。正式基线默认由用户确认，必需来源缺口、未验收、失败或撤回版本不能晋升。知识反馈区分召回与结论引用，纠正和冲突进入待审候选。
- **任务修订与执行证据**　新增 schema 68。替换任务要求或追加附件时保留旧图，按新修订验收。每次领取工作项都分配独立的尝试编号。启动恢复按游标扫描全部开放任务，遇到结果未知的写入会暂停。`PATCH /api/v1/explorations/{id}` 需要携带当前 `revision`。
- **可选验收要求**　创建任务和追加目标时可以指定交付文件、命令、来源网址、成果版本、独立复核和本人确认。概览支持查看系统回执、要求返工及下载已验收文件快照。旧记录保留原始证据。

- **主会话任务管理**：任务主会话改为管理当前任务。默认可查看进度、修订目标与描述、追加目标和提示、暂停/恢复/重启任务并纠偏 Worker；执行类工具默认关闭。已完成任务可先重启再写入新目标，由 Planner 重新规划并调动 Worker。新增 `PATCH /api/v1/explorations/{id}` 用于更新任务目标或描述。`revise_and_restart` 会先写入目标、描述、提示和约束，再恢复 Planner 与 Worker。
- **独立对话会话文件**：每个独立会话拥有独立工作区 `sessions/conv-<id>`，可通过 `GET/PUT/DELETE /api/v1/conversations/{id}/files*` 浏览、预览、编辑和下载；Web 控制台在会话顶部提供「会话文件」入口。
- **目录打包下载**：任务、领域资料与会话工作区支持按目录下载 ZIP，便于一次取走交付文件夹。
- **技术专家任务文件桥接**：`@auto` 新增 `list_task_files` 与 `copy_task_files`，可只读查看同领域任务工作区，并把选定文件复制到当前会话工作区供用户下载。任务原件仍保留在任务「文件」页。

## [v1.0.4] - 2026-12-19

新增全局出站代理、任务原地重启、会话实时待办清单、界面语言感知输出与固定高度历史游标分页，并强化模型熔断告警与 Docker 沙箱诊断能力（含数据库迁移 `000067_exploration_output_locale.sql` / schema 67，升级时自动应用）。

### 新增功能

- **全局出站代理（Global Egress Proxy）**：在「系统配置 → 执行与资源 → 全局代理」或通过 `AEGISS_GLOBAL_PROXY`（支持 `http://`、`https://`、`socks5://`、`socks5h://`）与 `AEGISS_NO_PROXY` 统一配置 Agent 网络出口，覆盖 `WebFetch`、`web_search`、公开浏览器中继（`playwright_cli`）、公开网页读取、远程与本地/沙箱 MCP 服务、本地与 Docker 沙箱 `Bash` 及向量服务；支持保存后立即热生效、免弹窗连通性测试、本机回环自动绕过，以及 Docker 沙箱自动将回环地址映射为 `host.docker.internal`（`docker-proxy` 默认放行 `host.docker.internal:host-gateway`）。
- **任务原地重启**：新增 `POST /api/v1/explorations/{id}/restart` 接口及任务列表/详情页重启控制按钮，支持对已终止、失败或已完成的 ReAct 探索任务原地重启。
- **会话实时待办清单**：在任务会话与独立对话顶部新增 `TodoWrite` 实时待办清单弹窗，集中展示各 Agent 当前待办事项与完成进度，并新增后端持久化查询支持。
- **界面语言感知输出**：新增数据库迁移 `000067_exploration_output_locale.sql`（schema 67），将 Web 控制台界面语言透传至 ReAct 探索、独立对话与旁路问答（`/btw`）运行时；中文界面下默认以简体中文呈现输出（含任务图中间节点与自动标题）且不影响内部推理，英文界面跟随用户输入语言。
- **会话固定高度内部滚动与历史游标分页**：
  - 将「独立对话」消息区域调整为参照任务会话的固定高度内部滚动布局，避免长会话拉长整页，并把审批现场提示固定在滚动区上方。
  - 为独立对话（`GET /api/v1/conversations/{id}/activities?before=&limit=`）与任务会话（`GET /api/v1/explorations/{id}/activities?before=&limit=&session=&q=`）新增后端游标分页，默认加载最近 50 条记录，向上滚动自动加载更早历史并保持阅读位置。
  - 新增 `GET /api/v1/explorations/{id}/activity-summary` 聚合任务 Token、各会话最新模型及审批映射，前端仅通过 `?after=` 订阅最新事件流。

### 体验优化与可观测性

- **模型熔断与回退告警**：在「模型管理」页面通过红/琥珀色告警条、卡片边框与活跃回退徽章醒目呈现 LLM 连续失败、熔断次数与当前接管回退模型。
- **任务与执行器状态徽章**：为任务与执行器引入彩色状态徽章，直观区分执行中、已完成、已暂停、受阻、已耗尽、已停止等状态。
- **联网搜索自动回退与默认端点提示**：增强 `web_search` 在 `auto` 模式下的超时、限流、认证及网络异常顺序回退策略；在配置卡片留空接口地址时反显各引擎官方默认端点便于排查。

### 缺陷修复与部署改进

- **Docker 沙箱诊断与部署修复**：在沙箱状态 API 与 Web UI 中明确透出 Docker 初始化失败及本地 `bubblewrap` 不可用诊断信息；Docker 初始化失败时不再静默回退至 `bubblewrap`；Compose 中 `docker-proxy` 默认以 `AEGISS_DOCKER_PROXY_USER=0:0` 运行以适配 Linux 宿主机 `/var/run/docker.sock` 权限；默认沙箱镜像更新为 `ghcr.io/wingbywings/aegiss-sandbox:latest` 并对齐 Planner 容器工作目录。
- **PDFium WASM 预热超时隔离**：将 PDFium WASM 首次编译预热与单文档 30 秒文本提取超时隔离，避免首次解析资料时误触发超时。
- **独立对话 SSE 历史重放修复**：修复 `GET /api/v1/conversations/{id}/events` 重放历史时仅单次读取最早 500 条记录的问题，改为循环分页读取直到游标末尾。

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
