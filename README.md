# Aegiss

[English](README_EN.md) · [版本说明 (v1.0.4)](CHANGELOG.md) · [文档索引](docs/README.md) · [部署手册](docs/Aegiss/15-Deployment.md) · [参与贡献](CONTRIBUTING.md) · [安全策略](SECURITY.md)

Aegiss 是个人自托管的 ReAct 任务工作台。按领域管理任务，在会话中跟踪 Planner 和 Worker 的工作，核对目标、证据和交付文件。前端静态导出并内嵌于单个可执行文件，默认以最小权限与加密存储设计运行。

## 核心能力

- **ReAct 任务与多轮协作**：在任务会话中跟踪 Planner 与并发 Worker 的工作进度（以不同颜色徽章区分执行中、已完成、已暂停、受阻、已耗尽、已停止等状态）、DAG 拓扑、旁路问答（`/btw`，采用宽幅自适应弹窗、固定提问栏与独立问答滚动区，支持宽表格与代码块完整浏览）以及证据核验（独立复核产出多条通过事实时，目标证明支持同时引用同一次最新复核的多条支持事实与最终裁决事实，校验失败时会给出具体的复核缺口原因）；普通任务与连续研究均支持可选的 **Turbo 模式**（`turbo_mode`，数据库迁移 `000089_turbo_mode.sql`）：支持在创建时勾选，也允许任务在「进行中 / 已暂停」时通过详情页或连续研究配置页动态开关（`PATCH /api/v1/explorations/{id}/turbo`，对后续工具调用即时生效）；开启后，**严格在已勾选对应工具权限与已启用技能的前提下**，不限制模型调用原生交易与钱包工具 `wdk_trade`、`wdk_wallet`、`polymarket_trade`（含 `setup_approvals`/`wrap_pusd`/`unwrap_pusd`）、`kalshi_trade` 等能力，Worker 可按任务要求自主执行交易、链上授权、封装、对冲与套利（跳过 `ask` 规则挂起与模型/Jev 审查并写入 `decision_source="turbo"` 审计记录）；普通 `Bash` 命令仍不走 Turbo 免审，硬安全红线（`deny` 规则）始终最高优先级，未开启 Turbo 模式时完全保持原有治理与审批逻辑。工作台所有二级与详情页面（ReAct 任务详情、连续研究详情/历史/成果对比、新建连续研究分支、长期记忆召回指南及系统设置领域详情）统一在左上角提供高辨识度的实体「返回」按钮（`BackButton`，带边框底色、主色悬停高亮与左移箭头反馈）。在「独立对话」使用内置 `@auto`（技术专家，创建新任务时支持导入或引用同领域成果库中的文件与资料）、`@research_planner`（研究规划助手）或在「系统 → 领域管理 → [领域 Agent](docs/Aegiss/11-WebUI.md#独立对话与技术专家)」创建的自定义 Agent 协作。左侧导航栏会在存在运行中的 ReAct 任务或执行中的独立对话时，于对应菜单项右侧显示实时旋转指示图标（折叠态显示在图标右上角）。任务会话和独立对话均在固定高度区域内滚动，默认加载最近记录，向上滚动时分页加载历史，并在会话顶部提供实时待办清单图标按钮（点击弹出各 Agent 当前 `TodoWrite` 任务列表与完成进度）。独立对话另提供「会话文件」，可浏览和下载该会话工作区中的交付文件。切换界面语言为中文时，Agent 输出（含任务图中间节点、独立对话、自动标题与旁路问答）默认使用简体中文呈现且不影响内部推理，英文界面则跟随用户输入语言。
- **领域资料、成果库与知识图谱**：原「领域资料」与「成果库」已合并为统一的「成果库」（`/artifacts/`），人工上传与任务发布的内容默认为已发布状态，支持在线编辑（宽幅自适应弹窗，修改正文自动生成新版本）、预览、下载与删除；成果库新增「钱包」成果类型（二进制 `.bgwkey` 信封，支持人工在成果库手动生成/导入，或由 Worker 在任务工作区生成后经人工确认发布至成果库），仅对外展示别名与 EVM/Solana 收款地址，界面与模型上下文均不暴露私钥/助记词，并内置按 2 MiB 自动滚动的分片操作审计日志（`GET /api/v1/projects/{project}/wallet-audit`，支持在成果库「钱包操作审计日志」弹窗分页筛选查看）。成果库中的未撤回文件对本领域所有任务默认只读可见（自动注入目录索引并在任务与领域对话沙箱内只读挂载于 `/library`，可直接 `Read`/`Grep` 或在 `Bash` 中读取/运行，无需手动引用或导入；同名新版本自动原子更新 `latest/`，`by-id/<id>/` 保留不可变版本）。每个任务的「任务工作区」（`/workspace`）仍严格隔离、仅当前任务可见，任务「文件」页仅展示该私有工作区（工具栏保留「从成果库导入」按钮，已移除原任务成果库中的引用/取消引用/设为任务依赖/批量导入前端逻辑），需手动「发布到成果库」后才对其他任务共享。跨任务引用前序多交付报告时，若前序任务已在成果库显式发布唯一的非 README 文本报告（`.md`/`.txt`）或由结项摘要唯一指明，`domain_library({"source_task":ID})` 与同源已发布成果的读取回执（`domain_library({"id":...})` / `/library` 读取，查询时 `artifact_id` 显式按文本参数绑定以兼容 `pgx/v5`）均可满足目标证明校验（成果撤回后同步失效），单主报告本地缺失时也可从同 `sha256` 发布件恢复；仍缺失时会在 `ReportGuidance` 中提前预警。从「功能 → 长期记忆与知识图」记录约定与事实，经人工核实后按领域与适用条件召回。任务「记忆」页签与「长期记忆与知识图」共用优化后的分页记忆列表（支持每页条数切换 10/20/40、跨批次连续页码、页码直达与翻页回顶，任务记忆使用明细表同样分页）；列表卡片突出展示实体关系标题与核心结论描述，默认折叠依据、适用条件、别名与提取来源等次要栏位以便快速扫描；查看历史或指定记忆版本时，列表顶部会显示醒目的「返回列表」提示栏并自动滚动到顶部。任务「记忆」页签支持「助手批量审阅」，由记忆管理助手批量为待审候选填写表单（进度仅统计成功填写条数并单独展示失败条数），核对后勾选批量保存。记忆管理助手和研究规划助手可在角色模型中关闭或开启思考模式，默认关闭。
- **连续研究（通用模式 `general_v1`）**：已移除旧版 `competitor_tracking_v1` 竞品对象×指标模板与模板选择器，升级为**无模板限制的通用连续研究引擎**。创建时只需定义研究主题（`title`）、研究目标（`objective`），并可选填写交付要求（`deliverable_spec`）、方法与约束（`methodology`）、结构化去重键（`record_key`）、跨期延续模式（`continuity_mode`: `carryover` 默认延续上期上下文 / `independent` 每期独立执行）、推进策略（`advancement_mode`: `auto` 默认校验通过即自动生效并激活定时计划 / `manual` 人工确认基线）与分级信息来源（`source_items`: `tool` 领域工具 / `webpage` 网页核验 / `reference` 仅参考）。每期通过 `research_submit` 提交 `general_v1` 成果：包含一句话结论（`headline`）、关键要点（`highlights`）、**原文保留的完整 Markdown 主报告**（推荐 `report_file` 引用 Worker 撰写的工作区文件，或内联 `report_markdown`；所有任务总结与连续研究主总结报告、`headline`、`highlights` 均要求省略所有过程数据，过程与技术明细如需留存可单独生成附件报告或写入 `next_period_notes`，只保留最终判定有用的数据与结论，并用通俗易懂的自然语言表达）、可选结构化 JSON 记录数组（`records` / `records_file`，如对冲盘口组合列表）、下期关注备注（`next_period_notes`）及当期已完成 Worker 的证据回执（JSON 与报告上限提升至 1 MiB）。前端详情页提供「研究概况」「成果报告与记录」「研究配置与来源」「周期研究计划」「研究历史」二级菜单（`LineNav`）：「研究概况」直接展示最新一期核心结论卡片；「成果报告与记录」**默认展开渲染完整 Markdown 报告**，若提交了 `records` 则自动呈现**通用结构化记录查看器**（卡片/表格切换、全文检索、`http(s)://` 自动渲染为可点击外链、嵌套对象数组并排子卡片展示），跨期对比支持按 `record_key` 自动计算新增/变化/移除/无变化与字段级差异。`kalshi_market`/`polymarket_market` 等宿主原生只读 API 工具自动记录 HTTP `target`/`http_status` 回执，支持轻量网页可达性探活（`POST .../research/probe-sources`），并对 403/429 反爬拦截给出预警；「周期研究计划」支持 `latest` / `none`（每期独立）/ `fixed` 三种衔接模式；连续研究同样支持系列级 **Turbo 模式**（`research_series.turbo_mode`，迁移 `000090_research_series_turbo.sql`，接口 `PATCH /api/v1/projects/{project}/research/{series}/turbo`）：无论历史期次是否已确认（`confirmed`），均可在「研究配置与来源」卡片中独立实时开关，同步至进行中/已暂停的当期任务并自动继承到后续所有期次与定时计划，同时保持已确认期次的历史冻结范围只读。点击「新建连续研究」可选择：1. 通过「独立对话 → 研究规划助手（`@research_planner`）」对话规划并调用 `validate_research_series` 试算校验后创建；2. 直接填写通用配置创建。数据库迁移 `000088_general_continuous_research.sql` 会清理历史旧模式连续研究及其关联的周期任务（不影响独立 ReAct 任务）。
- **全局技能与 MCP 服务**：在「技能与 MCP → [技能管理](docs/Aegiss/15-Deployment.md#mcp-服务)」编辑 `SKILL.md` 并查看调用记录；预置内置 `tether-wdk`（**默认停用**，独立镜像 `docker build -f Dockerfile.sandbox.wdk -t aegiss-sandbox-wdk:local .`，基于 Tether WDK SDK 与 `wdk-wallet` CLI，免 API Key 直连 Ethereum/Base/Arbitrum/Optimism/Polygon/BSC 标准 RPC，支持 BIP-39 钱包生成、余额、转账、Velora Swap、USD₮0 跨链桥、合约调用与 EIP-191 签名，内存级密钥零落盘并共用 `.bgwkey` 与 2 MiB 分片审计日志，通过 `AEGISS_WDK_SANDBOX_IMAGE` 配置）、`bitget-wallet`（**默认停用**，独立镜像 `docker build -f Dockerfile.sandbox.wallet -t aegiss-sandbox-wallet:local .`）与 `polymarket`（**默认停用**，基于官方 `Polymarket/ts-sdk` `@polymarket/client`，支持**两层按 Agent 分层授权**：先为目标 Agent 关联 `polymarket` 技能，再在工具配置中按需独立勾选 `polymarket_market` 公开行情只读工具（Go 直连、零私钥接触、关联后默认开启）、`polymarket_portfolio` 账户持仓与预览只读工具（默认关闭，需显式勾选）与 `polymarket_trade` 下单交易与链上操作工具（默认关闭，需显式勾选且写操作默认触发人工审批）；采用 Polygon EOA `.bgwkey` 自托管模式并全量写入 `pm_*` 2 MiB 分片审计日志，持仓/交易专用镜像 `docker build -f Dockerfile.sandbox.polymarket -t aegiss-sandbox-polymarket:local .`，通过 `AEGISS_POLYMARKET_SANDBOX_IMAGE` 配置）与 `kalshi`（**默认停用**，**纯 Go 原生实现、零额外 Docker 沙箱镜像**，严格执行 Kalshi 读写域名分离与最新 V2 事件市场写接口 `/portfolio/events/orders*`，原生支持 **Production** 与 **Demo 沙箱**；完全对齐 `polymarket` 的三层按 Agent 分层授权：`kalshi_market` 公开行情只读工具（零凭据接触、关联后默认开启，自动推导隐含 YES/NO 卖盘与点差）、`kalshi_portfolio` 账户持仓与下单预览只读工具（默认关闭，需显式勾选，支持费用与 VWAP 估算）与 `kalshi_trade` 下单/批量下单/改单/减量/撤单写操作工具（默认关闭，需显式勾选且强制人工审批并显著标注 `[KALSHI DEMO]`/`[KALSHI PROD]`）；复用项目级加密凭证库 `kalshi.api_key` 存储 `{env, api_key_id, private_key_pem}`，支持 Ed25519/RSA-PSS 内存签名零落盘并全量写入 `kalshi_*` 2 MiB 分片审计日志）。授权 `tether-wdk` / `bitget-wallet` 技能的 Agent 会话/任务（含 `worker`、`planner`、`mainagent`、`chat`）将自动联动切换至对应沙箱镜像，并在系统提示中注入严格优先调用指引（必须先调用 `tether-wdk` / `wdk-wallet`，仅在技能无效或失败时才允许回退其他方式；`wdk-wallet` 已修复符号链接入口判定）；统一维护 `stdio` / `http` / `sse` MCP 服务并在「模型与角色 → [角色模型](docs/Aegiss/11-WebUI.md#agent-工具)」或领域 Agent 中分别授权。
- **安全隔离与审批审计**：工具审批规则全局统一，支持可选 Jev 模型复核；Docker 沙箱通过最小权限 `docker-proxy` 运行并默认关闭 `CAP_NET_RAW`；领域凭据、模型密钥、MCP 环境变量及实例配置均支持 Vault AES-256-GCM 静态加密与脱敏。
- **执行链路与诊断加固（任务 #29 复盘修复）**：
  - **`polymarket_portfolio.preview_order` 修复与错误透传**：修复 `scripts/sandbox-polymarket/pm-runner.mjs` 在 `@polymarket/client@0.24.0` 中误调未挂载实例方法 `pubClient.fetchMarketInfo` 的问题，统一改为导入 `@polymarket/client/actions` 的 `fetchMarketInfo(pubClient, { conditionId })`（费率查询失败优雅降级为 `null`）；`BUY` 预览兼容 `shares` 与 `size` 并补充 `pusd_balance` / `pol_balance` / `sufficient_balance` / `v2_core_approved` 只读字段；同时修复 `internal/polymarket/runner.go` 在 Docker 沙箱非零退出时吞没 stdout 结构化 JSON 错误的缺陷，以及 `scripts/sandbox-wdk/runner.mjs`、`wdk-wallet.mjs` 与 `internal/wdk/tools.go` 透传脱敏后的参数/RPC 错误并写入审计日志 `error` 字段。
  - **Polymarket EOA 授权工具链增强**：`polymarket_portfolio` 新增只读动作 `approvals_status`（一次读取 9 项官方授权、`maxUint256` 校验、`POL`/`pUSD` 余额与缺失清单）；`polymarket_trade.setup_approvals` 支持 `scope`（`all` / `v2_minimal` / `neg_risk`）与 `include_neg_risk_adapter`，前置校验 `POL` Gas 并给出明确提示，按 2026-12-29 官方规则使用 `maxUint256` 授权，完成后自动调用 `updateBalanceAllowance` 同步 CLOB 缓存并保留返回中的 `tx_hashes`；链上写操作（`setup_approvals`/`wrap_pusd`/`unwrap_pusd`/`split`/`merge`/`redeem`）沙箱超时提升至 `180s`。
  - **Turbo 写工具防呆提示与技能规范**：后端新增 `GET /api/v1/projects/{project}/worker-trade-tools` 并在任务详情/Turbo 切换接口附带 `enabled_trade_tools` 与 `trade_writes_block_reason`；修复 `db/runstore/skill_policy.go` 中 `SensitiveWritesAllowed` 的中英文正则误杀（改为上下文感知的 `TextForbidsSensitiveWrites`，避免“解除『到期前 30 分钟禁止交易』限制”及条件式风控短语误封全任务写工具），Worker 装配阶段在被策略拦截时明确输出阻断原因（`read_only_directive` 等）；Web 端新建任务与任务详情页在开启 Turbo 但 `worker` 未启用任何交易写工具或命中只读/禁止交易策略时展示醒目警告及引导，并补齐 `wdk_*` 工具中文标签与 `pm_approvals_status`、`kalshi_transfer_shard` 审计筛选选项；同步更新 `skills/polymarket/SKILL.md`（CLOB 订单簿显式排序提示，内置 `polymarket` 技能版本同步升至 `v3` 并支持从 `v1`/`v2` 原地升级，修复 `v2` 升级后的 `version_mismatch` 依赖不可用提示）、`skills/kalshi/SKILL.md`（升至 `v3`，支持从 `v1`/`v2` 原地升级，补齐分片余额与 `transfer_shard` 规范）与 `skills/prediction-arbitrage/SKILL.md`（升至 `v4`，支持从 `v1`/`v2`/`v3` 原地升级；保留 Kalshi 官方 Trade API 核验，**移除到期前 30 分钟禁下单/禁建仓窗口限制**以兼容 `KXBTC15M` 等 15 分钟短周期与临近结算盘口，并补齐任务 #30/#31 复盘规范：动态全覆盖配对与 `≥`/`≤`/`.99` 行权价对齐、全量遍历 PM `negRisk=True` 完备桶集并核算 ALL-YES/ALL-NO/阶梯单调性与年化净收益率、赔付矩阵零死代码与发现 bug 必须重跑、Polymarket `feeSchedule` 与 Kalshi 订单级分位向上取整真实费率、VWAP 按份数吃单、同平台多腿联合资金容量上限、累积楼梯与互斥完备桶区分、L2 `basis_buffer` 每份美元量纲约束 `[0, 1)`、阶段化增量拉簿与午间加密开盘时段提示、独立非走过场自检及含 Kalshi 分片划转的 Turbo 授权下单执行链）。
- **执行链路与分片打通（任务 #31 复盘修复）**：
  - **Polymarket RPC 覆写与 `setup_approvals` 修复**：`scripts/sandbox-polymarket/pm-runner.mjs` 导入 `forkEnvironmentConfig`，为 `createSecureClient` 与 `createPublicClient` 统一传入自定义 Polygon RPC 环境（`POLYMARKET_RPC_URL` → `WDK_RPC_POLYGON` → `https://polygon-bor-rpc.publicnode.com`），修复 `@polymarket/client` 默认硬编码请求 `https://polygon.drpc.org` 返回 HTTP 400 的问题；`setup_approvals(scope="all")` 改为统一走 `viem` 逐项提交缺失授权并完整记录 `tx_hashes`。
  - **Kalshi 跨分片划转与分片余额感知预览**：`kalshi_trade` 新增 `transfer_shard` 动作（对接 `POST /portfolio/intra_exchange_instance_transfer`，支持 `amount_usd` 自动精确换算为 `centicents` 或直接传 `amount_centicents`、自动生成幂等 `client_transfer_id`、审批摘要展示分片与金额并写入 `kalshi_transfer_shard` 审计日志，前端审计筛选新增对应选项）；`kalshi_portfolio.preview_order` 自动拉取目标市场 `exchange_index`/`status` 并解析 `balance_breakdown`，输出 `total_balance_usd`/`shard_balance_usd`/`sufficient_shard_balance`/`needs_shard_transfer` 与划转提示（无分片信息时向后兼容总余额口径）；`amend_order`/`decrease_order`/`cancel_order` 支持可选透传 `exchange_index` 与 `market_ticker`。
- **Polymarket Deposit Wallet Flow 升级（任务 #33 复盘修复）**：
  - **默认切换至 Deposit Wallet（`POLY_1271` / `signature_type=3`）**：修复 `scripts/sandbox-polymarket/pm-runner.mjs` 硬编码裸 EOA 模式导致 Polymarket CLOB V2 拒单 `"maker address not allowed, please use the deposit wallet flow"` 的问题；默认由 `@polymarket/client` 派生/部署专属 Deposit Wallet（同时兼容 UUPS 与 Beacon CREATE2 地址），保留显式 `wallet_mode="eoa"`（或 `POLYMARKET_WALLET_MODE=eoa`）回退。
  - **EOA ↔ Deposit Wallet 资金划转与 Relayer 凭据支持**：`polymarket_trade` 新增 `fund_deposit_wallet`（EOA→本人 Deposit Wallet，支持 `amount: "max"`）与 `withdraw_deposit_wallet`（Deposit Wallet→本人 EOA，免 Gas 提现），均锁定本人地址并写入 `pm_fund_deposit_wallet` / `pm_withdraw_deposit_wallet` 审计日志（Web 审计筛选已补齐）；新增领域凭据用途 `polymarket.relayer_api_key`（`internal/polymarket/relayer_credential.go`、`internal/execution/polymarket_resolver.go`、`server/runtime/credentials.go` 与 Web「领域凭据」表单，亦支持 `POLYMARKET_RELAYER_API_KEY` / `POLYMARKET_RELAYER_API_KEY_ADDRESS` / `POLYMARKET_WALLET_MODE` / `POLYMARKET_RPC_URL` 环境变量），凭据仅通过 stdin 注入隔离签名容器并严格脱敏；`wallet_status` / `approvals_status` / `preview_order` 同步返回两侧地址、部署状态、`relayer_configured` 与余额。
  - **内置技能升级**：`skills/polymarket` 升级至 `v5`（支持从 `v1`–`v4` 原地升级），补齐 Deposit Wallet 流程、资金划转、Relayer 配置及非受限地区代理提醒。
  - **授权清单对齐官方 17 项并修复 `A3` 误报**：修复 `scripts/sandbox-polymarket/pm-runner.mjs` 中手写 9 项授权清单与 `@polymarket/client@0.24.0` 官方 17 项不一致的问题——移除协议中不存在的 `A3 (ConditionalTokens → ExchangeV3)` 误报项，补全官方 17 项（含 `ProtocolV2Router`、`CollateralAdapter`、`NegRiskCollateralAdapter`、`AutoRedeemOperator`、`BinaryModule`、`NegRiskModule`、`PerpsDepositContract`）链上检测与 `eoa` 模式授权覆盖；`approvals_status` 与 `setup_approvals` 改用 `all_approved` / `total_items` 并修正 `v2_core_approved` 为 `A1 && A2`，若 `setup_approvals` 复查仍有缺失则返回显式 `approval_warning`（不再静默 `ok: true` + `approved: false`）。
  - **资金路由安全与链上回执校验加固（PR #33 Review 修复）**：`resolveDepositWalletInfo` 在 Polygon RPC `getCode` 查询失败或不可用时强制中止并抛出异常，不再静默回退至 `beacon` 地址导致误转资金；`fund_deposit_wallet`、`withdraw_deposit_wallet`、`wrap_pusd`、`unwrap_pusd` 及 EOA 模式 `setup_approvals` 均显式校验交易回执/结果状态，链上 `reverted`/`failed` 时返回 `ok: false` 并保留 `tx_hash` 写入失败审计日志；同时 `internal/polymarket/tools.go` 失败输出改用 `redactResult` 保留公开 `tx_hash` 并持续脱敏敏感密钥。
- **V3 工作台与安全加固（分支 `codex/v3-workbench`，迁移 `000091`–`000100`）**：引入领域技能白名单（全链路校验，含内置 `playwright-cli` 与工具目录中的 `tether-wdk`）、本地私有 Artifact Git（`domain-git` 事务锁、标签与导出并发保护、撤回文件禁打标签、恢复时自动重建缺失仓库，敏感规则兼顾真实密钥拦截并避免误杀公开 SHA-256/交易哈希）、统一任务与重复执行/事件扩展（`workbench_triggers`、`domain_extensions` 支持撤销/恢复后轮换重新启用以及安全删除 `DELETE /api/v1/projects/{project}/extensions/{extension}`，删除须携带 `If-Match` 版本号、自动暂停关联事件触发器并保留派生任务执行历史；迁移 `000099` 移除原固定模板的扩展执行 `extension_policies`/`extension_runs` 与 `pair`/`bridge` 快速直发逻辑，所有事件扩展统一路由至普通任务的 Agent 触发器执行，继承根任务写入策略并支持在触发器上按需开启 `turbo_mode`；迁移 `000100` 为 `domain_extensions.token_hash` 建立唯一部分索引，同一 `ext_...` 令牌同时支持 **MCP**（`POST /api/v1/mcp`，仅暴露 `emit_event` 单工具，与领域 `mcp_visible`、`mcp_audit_log` 及控制类 MCP 令牌双向隔离）和 **HTTP**（`POST /api/v1/extensions/{id}/events`）双协议投递，并新增 `GET /api/v1/projects/{project}/extensions/{extension}/events` 与界面「查看事件」弹窗用于排查最近投递记录）。通用任务/研究/对话主沙箱不再切换为精简版 `Dockerfile.sandbox.wdk`，`wdk_*` 签名操作仅在独立临时签名容器执行（且透传合法 `WDK_RPC_*`、分离 `wdk_market` 工作区、收紧 `signer-library` `0700` 权限）；`polymarket_trade` 的 `setup_approvals` / `wrap_pusd` / `unwrap_pusd` 与 `wdk_wallet` 在普通模式下仍需人工审批，在 Turbo 模式下且已勾选对应工具权限与任务授权范围内可免逐笔审批自动执行（同时继续锁定官方合约与本钱包收款人）；内置 `prediction-arbitrage`（v3）与 `tether-wdk`（v4）技能说明已同步适配 Turbo 自主执行；`restricted_writes` 与 `turbo_mode` 互斥。详见 [V3 分阶段升级](docs/Aegiss/V3.md)。

## 快速安装与运行

以下命令适用于 macOS 和 Linux。运行 ReAct 任务需要配置可用模型。请选择一种启动方式，启动后打开 [本机工作台](http://127.0.0.1:8585/)。

| 已有环境 | 选择 |
| --- | --- |
| 本机已有 PostgreSQL | [原生运行](#原生运行)，可用预编译 ZIP 或源码 |
| 希望一起启动数据库和工作台 | [Docker Compose](#docker-compose)，使用仓库中的编排文件 |

从源码构建时，请准备 Bash、Go 1.26.12 或更高版本、Node.js（推荐 24）、npm 和 rsync，在含有 `cmd/aegiss` 的源码根目录执行命令。`./build.sh` 会构建并静态导出 ReAct 工作台，并将其嵌入单二进制主程序，同时编译恢复工具；部署、升级与回滚可使用 `./install.sh` 和 `./update.sh`。

### 原生运行

先准备正在运行的 PostgreSQL（已验证 16）。示例假设当前用户能直接连接本机 PostgreSQL 并创建数据库。

1. 已有匹配平台的 **ZIP** 时，核对随附的 SHA-256，解压后进入包含 `aegiss` 和 `aegiss-recovery` 的目录，直接执行第 2 步。使用**源码**时运行以下命令。

   ```bash
   ./build.sh
   cd "dist/aegiss-$(go env GOOS)-$(go env GOARCH)"
   ```

2. **仅首次安装时执行 `createdb`**，使用独立空库和新的数据目录。Aegiss 会自动建表和迁移，并将数据库与数据目录绑定。

   ```bash
   createdb aegiss
   export AEGISS_PG_DSN='dbname=aegiss'
   export AEGISS_DATA_DIR="$HOME/.aegiss/data"
   ./aegiss
   ```

   如果已分配专用空库，跳过建库，把 `AEGISS_PG_DSN` 改为实际连接串，例如 `postgresql://aegiss:YOUR_PASSWORD@127.0.0.1:5432/aegiss?sslmode=disable`。也可参照 `config.example.json` 填写程序旁的 `config.json`，环境变量优先。

按 `Ctrl+C` 停止服务。再次启动时沿用同一数据库和数据目录，在新终端中重新设置上述两个环境变量，再运行 `./aegiss`。如需更换端口，可运行 `./aegiss -addr 127.0.0.1:8686`。

需要同时通过本机、隧道入口和局域网访问时，可运行 `./aegiss -addr "127.0.0.1:8585,192.0.2.10:8585"`，把第二个 IP 换成本机局域网地址。也可将相同列表写入 `AEGISS_LISTEN`。域名由 DNS 或转发入口映射到任一监听地址。仅在可信网络中使用明文 HTTP；若在受信任的 HTTPS 反向代理后运行，请设置 `AEGISS_TRUST_PROXY=1`。

### Docker Compose

准备 Docker、Compose 和 OpenSSL。编排文件会默认启动 PostgreSQL 16、最小权限 `docker-proxy` 与 Aegiss 主服务，并为独立对话及任务 Worker 默认启用 Docker 沙箱（`AEGISS_SANDBOX_MODE=docker`、`AEGISS_SANDBOX_TRANSPARENT=false`）以提供开箱可用的 Bash 与联网能力。推荐直接运行 `./install.sh --docker`，或按以下步骤手工生成配置（会填入随机数据库密码、`AEGISS_DOCKER_PROXY_TOKEN` 以及宿主机绝对路径 `AEGISS_HOST_DATA_DIR`），同时防止覆盖已有的 `.env`。

```bash
(
  umask 077
  set -C
  mkdir -p ./data
  password=$(openssl rand -hex 24) &&
    proxy_token=$(openssl rand -hex 32) &&
    host_data=$(pwd)/data &&
    sed \
      -e "s/replace_with_a_unique_password/$password/g" \
      -e "s/^AEGISS_DOCKER_PROXY_TOKEN=$/AEGISS_DOCKER_PROXY_TOKEN=$proxy_token/" \
      -e "s|^AEGISS_HOST_DATA_DIR=.*|AEGISS_HOST_DATA_DIR=$host_data|" \
      .env.example > .env
)
```

已有匹配架构的镜像归档时，用 `docker load -i 文件名.tar.gz` 载入，将 `.env` 中的 `AEGISS_IMAGE` 设为载入的镜像名和版本标签，跳过下面的构建步骤。

从源码构建时，先编译与 Docker 引擎架构对应的 Linux 程序，再构建本地主镜像与标准化沙箱镜像（`aegiss-sandbox:local`）：

```bash
./build.sh --target "linux/$(docker version --format '{{.Server.Arch}}')"
docker build -t aegiss:local .
docker build -f Dockerfile.sandbox -t aegiss-sandbox:local .
```

首次使用若尚未创建沙箱网桥，可执行一次（`./install.sh` / `./update.sh` 会自动创建）：

```bash
docker network create --driver bridge --opt com.docker.network.bridge.enable_icc=false --label aegiss.managed=true aegiss-sandbox
```

启动并查看状态，首次启动需等待数据库健康检查通过。

```bash
docker compose up -d
docker compose ps
```

用 `docker compose logs -f aegiss` 查看日志，`docker compose stop` 停止服务，`docker compose up -d` 再次启动。保留 `.env`、`postgres_data` 卷以及 `AEGISS_HOST_DATA_DIR` 宿主机数据目录（`docker compose down -v` 会删除数据库卷）。若从早期命名卷 `aegiss_data` 升级迁移，可先停机并将旧卷内容复制到 `AEGISS_HOST_DATA_DIR`：

```bash
docker run --rm -v aegiss_aegiss_data:/from -v "$(pwd)/data:/to" alpine sh -c 'cp -a /from/. /to/'
```

若 8585 已占用，在 `.env` 中修改 `AEGISS_PORT` 后重新启动。如仅用于极简无 Docker 沙箱演示（不执行命令），可传 `./install.sh --no-sandbox` 或在 `.env` 中设 `AEGISS_SANDBOX_MODE=local`；但请注意：**主容器镜像不包含 `bubblewrap`，开启 `local` 模式将导致 Agent 的 `Bash` 与本地 `stdio` MCP 不可用**。要在 Docker 部署中正常使用 `Bash`，请保持 `AEGISS_SANDBOX_MODE=docker`、`docker-proxy`（Linux 下默认通过 `AEGISS_DOCKER_PROXY_USER=0:0` 访问 `/var/run/docker.sock`）以及宿主机绝对路径 `AEGISS_HOST_DATA_DIR`。

## 运行第一个任务

打开 [工作台](http://127.0.0.1:8585/)。也可在另一终端运行 `curl -fsS http://127.0.0.1:8585/api/health`。正常时返回 `"status":"ready"`，首次初始化前 `setup_required` 为 `true`。若换过端口，请同步修改访问地址。

1. 设置管理员密码（至少 10 个字符，最多 72 个 UTF-8 字节），点击「设置并进入」。在侧栏新建领域。
2. 打开「系统 → 模型与角色 → 模型管理」，添加并测试模型。通过环境变量配置的模型自动显示为「环境配置导入」，与「Web 配置」的模型一起管理。在「回退排序」中拖动调整顺序，或用行内开关禁用模型。首个可用模型为主模型，环境密钥保留在部署端。
3. 回到「ReAct 任务」，点击「新建任务」。可以用“在任务工作区创建 hello.txt，写入 hello world，并读回验证”作为目标，按需填写描述、并发数和时限，再点击「创建并启动」。
4. 在「会话」查看规划和执行过程，在「概览」查看任务摘要（任务完成时按任务真实目的综合各已达成目标与结论自动生成，省略所有过程数据、只保留最终判定有用的数据与结论，并用通俗易懂的自然语言表达）、按修订分组的交付快照列表（按文件名与 SHA-256 去重合并关联目标，同名不同内容版本仅主显最新版并折叠早期版本，含交付时间与文件大小）及底部「修订与执行记录」（仅供排查问题），并在「文件」查看交付。详见[工作台指南](docs/Aegiss/11-WebUI.md)。

## 进一步配置

登录后打开 [系统配置](http://127.0.0.1:8585/settings/)，按功能或环境变量名搜索。点「保存并应用」后，新请求和新领取的工作使用新配置。非空环境变量优先，对应字段在页面中锁定。详见 [配置与备份](docs/Aegiss/15-Deployment.md#web-系统设置)。

| 需要的能力 | 配置入口 |
| --- | --- |
| 自由对话和模型规划 | 在 `/api/v1/llm/profiles` 或「模型管理」新增模型，选择协议（默认开启流式 SSE 与 SDK 重试），支持通过 `/api/v1/llm/models/fetch` 动态拉取上游模型列表与 `/api/v1/llm/test-draft` 未保存草稿连通性测试，支持 PostgreSQL 持久化模型池、熔断健康检查（`/api/v1/llm/health`，模型出现熔断或失败回退时在「模型管理」以醒目红/琥珀色告警条与徽章提示连续失败、熔断次数与当前接管回退模型；遇到 `1301`/`content_filter` 等上游内容风控拦截时自动对单次请求执行故障转移且不误熔断健康主模型）、只读的调用与规划策略（`GET /api/v1/llm/retry-policy`）和可选调用录制（可能含敏感正文）（`/api/v1/llm/records`）。可将任一模型设为主模型，调整回退顺序或排除自动回退。输入和输出单价可选，仅用于估算费用。 |
| 浏览器自动化 | 在原生服务主机运行 `./scripts/ensure-browser-worker.sh` 后重启服务，默认授权 Worker 使用内置 `playwright-cli`。v3 镜像支持截图、PDF、多标签页、视口切换、控制台、录像和追踪。Agent 可按任务打开公开 HTTPS 网页，无须预先绑定站点。若本机代理开启 Fake-IP（`198.18.0.0/15`），可在「系统配置 → 执行与资源 → 全局代理」配置全局代理，或在原生启动设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`（`./update-restart.sh` 已默认设置）；公开浏览器中继默认发送浏览器 `User-Agent`，并在遇到 Fake-IP 拦截或连续操作失败时透传原因并中止重复重试。参见 [Playwright CLI](docs/Aegiss/15-Deployment.md#playwright-cli)。 |
| 文件与任务沙箱 | 受控文件步骤统一在主程序内执行，无需选择执行器。ReAct 与独立对话命令使用「系统配置 → 执行与资源 → 任务沙箱」。Docker Compose 默认启用 `docker-proxy` 与 `Dockerfile.sandbox` 隔离沙箱（`AEGISS_SANDBOX_MODE=docker`、`AEGISS_SANDBOX_TRANSPARENT=false`），并通过 `AEGISS_HOST_DATA_DIR` 共享工作区文件（Agent 提示词、Planner、`Bash` 与 MCP 溢写路径统一映射为容器内 `/workspace` 并拦截跨会话/跨任务越界路径）；沙箱默认保留标准 DNS 与外网出站能力，未单独设置 `AEGISS_SANDBOX_PROXY_URL` 时自动继承全局代理（并将回环地址映射为 `host.docker.internal`，`docker-proxy` 默认允许 `host.docker.internal:host-gateway`），也可按需单独配置 `AEGISS_SANDBOX_PROXY_URL` / `AEGISS_SANDBOX_DNS`。需要 Git 的 Worker 在自己的工作目录独立克隆仓库。 |
| 全局出站代理 | 在「系统配置 → 执行与资源 → 全局代理」或通过 `AEGISS_GLOBAL_PROXY`（支持 `http://`、`https://`、`socks5://`、`socks5h://`）与 `AEGISS_NO_PROXY` 统一配置 Agent 所有网络出口的默认出站代理，覆盖 `WebFetch`、`web_search`、公开浏览器中继（`playwright_cli`）、公开网页读取、远程与本地/沙箱 MCP 服务、本地与沙箱 `Bash` 工具及向量服务（LLM 模型、Jev 审批与系统自升级仍各自独立配置），保存后立即热生效并支持免弹窗一键「测试已保存连接」。本机回环（`localhost`、`127.0.0.1`、`::1`）默认跳过代理；代理地址默认明文显示（仅在包含 `user:pass@` 凭据时自动掩码）；`AEGISS_WEBFETCH_PROXY` 与 `AEGISS_SANDBOX_PROXY_URL` 留空时自动继承全局代理，填写后仅覆盖对应模块；Docker 部署访问宿主机代理请填写 `http://host.docker.internal:<端口>` 并在宿主机代理开启「允许局域网连接」，纯 TUN Fake-IP（`198.18.0.0/15`）模式可清空代理并设置 `AEGISS_PUBLIC_DNS_FALLBACK=google`。 |
| 联网搜索与网页读取 | 内置 `web_search` 与 `WebFetch` 工具：可在「系统配置 → 执行与资源 → 联网搜索」或通过 `AEGISS_WEBSEARCH_TAVILY_*`、`AEGISS_WEBSEARCH_BRAVE_*`、`AEGISS_WEBSEARCH_SERPER_*`、`AEGISS_WEBSEARCH_SEARXNG_*` 为每个引擎独立配置（SearXNG 仅需服务地址、无需 API 密钥，Compose 提供可选 `docker compose --profile searxng up -d` 本地实例：`http://searxng:8080` + 开启局域网 HTTP；DuckDuckGo 免密钥无需配置），默认 `auto` 按 `Tavily → Brave → Serper → SearXNG → DuckDuckGo` 自动选择并在超时、限流、认证或网络失败时顺序回退（显式指定单一引擎与单引擎卡片「测试已保存连接」不回退；各引擎均支持免弹窗直接检测并支持审批拦截；接口地址留空时卡片与输入框会反显各官方默认端点便于排查），联网搜索统一使用「全局代理」配置；`WebFetch` 默认拦截私网与回环地址（可信实验网络可设 `AEGISS_WEBFETCH_ALLOW_PRIVATE=1`），按 `AEGISS_WEBFETCH_PROXY → 全局代理 → HTTPS_PROXY` 解析代理并在使用代理时绕过 Fake-IP 直连拦截。 |
| MCP 服务 | 在 `/api/v1/mcp-servers` 或「技能与MCP → MCP 服务」配置真实可调用的 `stdio`（本地/沙盒容器）、`http` 或 `sse` 服务。已启用且工具清单为空的服务会自动探测，仍可通过 `POST /api/v1/mcp-servers/{id}/discover` 手动刷新。支持搭配 `Skill` 元工具（含 ReAct 调用频次统计与 `/skills/*/content` 在线 `SKILL.md` 编辑）与 `DeferredTools` 按需解锁工具。 |
| 沙盒执行 | Bash 命令通过 `toolguard` 限制资源和执行时间（Planner 角色保留 `Bash`/`Write` 等工具权限，但通过 `AEGISS_PLANNER_TOOL_TIMEOUT_S` 默认收紧单次 `Bash` 超时至 30s 并拦截复合命令中的 `sleep > 5s` 与循环轮询等待，提示耗时采集与回执生成交给 Worker）。可在 `/api/v1/sandbox/*` 配置本地或 Docker 沙箱（默认 `AEGISS_SANDBOX_ALLOW_NET_RAW=false` 并强制 `no-new-privileges:true`），通过 `/api/v1/{projects,explorations,conversations}/{id}/files*` 浏览、编辑和下载工作区文件，目录可打包为 ZIP。连续周期研究任务自动授权通过 `domain_library(source_task=...)` 访问同系列上一期报告并复用已验证采集口径。 |
| 自由对话与多轮 ReAct 运行时 | 支持 `/api/v1/explorations` 事件驱动探索（800ms 防抖 `Planner`、默认 10 分钟心跳与仅思考空转纠偏、启动 `RecoverOpen` 与两阶段超时收尾、已终止/失败/已完成任务 `POST /api/v1/explorations/{id}/restart` 原地重启、动态 `Worker` 池、预算化 `graph_overview`/`node_detail`/`prove_goal` 与隔离 Trace 查询、Intent `pause`/`resume`/`rerun`、`coldgraph` 压缩、异步 `MainAgent` 负责任务修订、重启与唤醒规划，`/chat/stop`、零轮询 SSE）与 `/api/v1/conversations` 异步多轮持久化对话（`/stop` 取消、模型覆盖、`norma/transcript` 断点续接与角色隔离 `/btw` `/side-questions`）；后台实时日志流见 `/api/v1/logs/stream`。 |
| 审批管理 | 在「系统 → 审批管理」统一配置所有领域的拦截规则，查看裁决与执行结果。可在任务、独立对话和审批队列处理待审批请求；任务详情页「审批」标签页会直接展示当前任务的待处理审批队列与历史审批记录，并在从全局审批队列跳转时高亮展示单条审批的执行现场。详见[工具审批](docs/Aegiss/08-PermissionsAndIsolation.md#工具审批)。 |
| Jev 模型复核（可选） | 在「审批管理 → 全局审查设置」新增 Jev 实例，测试连接并保存。在「审批模型」选择实例，可先[模拟策略](docs/Aegiss/08-PermissionsAndIsolation.md#jev-策略模拟)。勾选「未命中规则时启用模型审查」并保存全局设置。实例独立加密存储，下一次审查生效，无需重启。 |
| 部署、升级与回滚 | 支持 `./install.sh` 与 `./update.sh`（默认监听 `8585` 端口，Docker 模式默认启用 `docker-proxy` 沙箱，支持 `--no-sandbox` 回退本地模式、按时区切换中英文提示、升级前自动打快照及健康检查失败自动回滚；回归脚本见 `scripts/deploy_test.sh`）；HTTPS 反向代理可设置 `AEGISS_TRUST_PROXY=1` 透传 `X-Forwarded-Proto`；登录、Webhook 与 MCP 入口内置按 IP 限流防爆破，HTTP 响应默认附带 `X-Frame-Options`、`Referrer-Policy` 与 `Content-Security-Policy`；原生运行时支持通过 `/api/v1/system/metrics` 与 `/api/v1/system/update/*` 在 Web 页面查看运行指标、检查更新与执行 `ExitRestart` 安全自升级。 |
| Web 控制台 | `/tasks/`（任务列表与详情页右上方提供重启/停止/删除及暂停/恢复控制按钮，ReAct 探索轨迹、内联审批卡片、DAG 拓扑、`Steer/Kill`、Intent 控制、`/btw` 弹窗、任务概览「交付与摘要」交付快照文件宽屏弹窗预览（支持 Markdown 预览/源码切换、CSV/TSV 表格/源码切换、图片/PDF/音视频与文本安全预览）与下载、工作区文件编辑器与任务沙箱 `reset/remove`）、`/chat/`（异步对话 + 停止 + 模型选择 + 重命名/旁路问答弹窗 + 会话文件浏览与下载）、`/materials/`（领域资料，支持 PDF/Office 文本提取及 PDFium WASM 首次编译缓存与单文档 30s 超时隔离）、`/artifacts/`（成果库）、`/knowledge/`（长期记忆与知识图）、`/skills/`（技能与MCP，含全局技能、MCP 服务与 Agent 调用记录）、`/approvals/`（审批记录、拦截规则与模型复核）、`/settings/`（全局角色模型、领域管理、实例配置、模型池/拉取/草稿测试、录制详情查看、沙箱覆写持久化、实时日志 SSE 与系统指标/自升级）。所有表单输入、创建/编辑、选择与旁路问答均统一使用模态弹窗交互，且默认禁用点击遮罩自动关闭以防止未提交内容丢失。 |
| 领域凭据与对外 MCP | 新领域默认关闭对外 MCP 访问。在「领域管理 → 领域信息」开启「允许外部 MCP 客户端访问」，再在「系统配置 → 对外 MCP 服务 → 服务配置」设置全局令牌。全局令牌调用领域工具时须传入 `project_id`。首次启动默认自动生成凭据主密钥，用于 AES-256-GCM 静态加密领域凭据、模型 API Key（`llm_profiles.api_key`）及 MCP 环境变量（`mcp_servers.env`）。请单独备份数据目录中的 `.credential-key`，在「系统配置 → 凭据与接入 → 密钥管理」查看密钥来源，在「领域管理 → 领域凭据」创建、轮换或撤销凭据。在「系统配置 → 对外 MCP 服务」的「API 令牌」中签发令牌，在「MCP 审计日志」中查看调用记录。也可通过 `/api/v1/tokens` 签发带领域作用域与 `read`/`write`/`run_create`/`run_control` 权限的 Bearer 令牌，并通过 `/api/v1/mcp/audit` 查看外部 `POST /api/v1/mcp` 的审计日志。`list_tasks` 与 `spawn_task` 对应工作台 ReAct 任务，`list_project_tasks` 对应内置文件工作流。[工具与权限](docs/Aegiss/10-APIDesign.md#mcp)。 |
| 备份与恢复 | 用随包的 `aegiss-recovery` [备份整机或单领域](docs/Aegiss/15-Deployment.md#一致性恢复演练)，恢复到独立新库和新目录。部署更新与回退流程见 [构建与更新](docs/Aegiss/15-Deployment.md#构建与更新)。 |

Compose 的 Web 设置保存在 `AEGISS_HOST_DATA_DIR` 挂载的宿主机数据目录中。若需用环境变量固定配置，在 [编排文件](docker-compose.yml) 的 `services.aegiss.environment` 中显式传入，再执行 `docker compose up -d`。

如果 macOS 构建时 `npm ci` 长时间停在 sharp 的 Homebrew 检查，可用 `SHARP_IGNORE_GLOBAL_LIBVIPS=1 ./build.sh` 重试。构建容器镜像时保留原来的 `--target` 参数。

## 手动发布到 GitHub Release

维护者可通过以下任意一种方式将指定语义化版本（如 `v1.0.4`、`v1.0.0-rc.1`，当前最新稳定版本为 `v1.0.4`）手动发布到 GitHub Release；发布说明会自动提取 [CHANGELOG.md](CHANGELOG.md) 中对应的 `## [版本号]` 章节。

1. **本地命令行发布（`./release.sh`）**：需提前安装并登录 GitHub CLI（`gh auth login`），确保待发布提交已推送（或追加 `--push`）。

   ```bash
   # 本地运行测试、交叉编译 5 个平台程序包并原子发布到 GitHub Release（默认 --local 模式）
   ./release.sh v0.1.0

   # 仅创建草稿 Release（不更新 latest 标记），或强制覆盖更新已存在版本
   ./release.sh v0.1.0 --draft
   ./release.sh v0.1.0 --overwrite

   # 调度 GitHub Actions Release 工作流构建程序包与多架构 GHCR 镜像并跟踪进度
   ./release.sh v0.1.0 --ci --watch
   ```

   支持 `--dry-run` 预检、`--target <REF>`、`--prerelease`/`--no-prerelease`、`--skip-build`、`--skip-tests`、`--no-docker` 等参数，完整说明见 `./release.sh --help` 与 [构建与更新](docs/Aegiss/15-Deployment.md#构建与更新)。

2. **GitHub Actions 网页手动触发**：进入仓库 **Actions → Release → Run workflow**，填写 `tag`（如 `v0.1.0`），并按需选择 `target_ref`（默认使用已有 Tag 或所选分支最新提交）、`draft`、`prerelease`（默认 `auto` 自动识别 `-` 后缀）、`publish_docker` 与 `overwrite_release`。工作流会在通过前后端检查与交叉编译后先创建草稿并上传全量 `.zip` 与 `SHA256SUMS`，全部就绪后再原子转为正式 Release。

## 文档与许可

[文档索引](docs/README.md) · [脚本说明](scripts/README.md) · [架构总览](docs/Aegiss/00-Overview.md) · [参与贡献](CONTRIBUTING.md) · [行为准则](CODE_OF_CONDUCT.md) · [安全策略](SECURITY.md)

Aegiss 延续了 ARTEX 项目的部分通用基础设施和相应授权。原项目及作者贡献见 Git 历史。许可证见 [LICENSE](LICENSE)（GNU AGPL-3.0）。
