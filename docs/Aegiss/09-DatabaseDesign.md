## 基线与边界

首次安装使用独立的 PostgreSQL 空库和新数据目录。[迁移器](../../db/runstore/aegiss.go)在专用连接上取得迁移锁，校验产品标识、迁移序号及 SHA-256 校验和，依序执行内嵌的 [SQL 脚本](../../db/runstore/migrations)。未知非空库、比程序更新的数据库和已应用脚本的校验和不一致都会阻止启动。

### 核心数据与加密存储

- **领域与隔离**：`projects`、`tasks`、`task_revisions`、`explorations`、`conversations`、`project_uploads`、`artifacts` 等核心表以 `project_id` 与组合外键强制域边界。
- **全局工具审批与调用统计**：`approval_rules` 与 `approval_requests` 统一维护全局拦截规则与裁决审计，`approval_judge_attempts` 记录模型复核逐次调用状态与用量。
- **全局技能与 MCP 授权**：`skill_candidates`、`skill_reviews`、`skill_agent_bindings`、`mcp_servers`、`mcp_agent_bindings` 与 `domain_mcp_calls` 管理全局技能、MCP 服务及其按角色/领域 Agent 的授权和调用审计。
- **长期记忆与知识图**：`knowledge_*` 表家族维护领域实体、关系、记忆版本、适用条件、质量巡检任务及可选 `pgvector` 语义索引。
- **角色思考开关**　[迁移 76](../../db/runstore/migrations/000076_role_thinking.sql) 为 `global_role_models` 增加 `thinking_disabled`，默认 true。仅记忆管理助手和研究规划助手使用该字段。关闭时请求发送 `thinking: disabled`，开启时发送 `thinking: enabled`。
- **任务记忆提炼**　[迁移 81](../../db/runstore/migrations/000081_knowledge_extraction.sql) 新增 `knowledge_extractions`，按任务维护提炼状态、版本、租约、重试时间和成功输入指纹。原始材料只用于模型请求。待审表单保存在 `knowledge_versions.extraction_draft`，多来源引用保存在 `extraction_sources`，经审核的后续版本继承引用。视图 `knowledge_live` 校验引用的事实、研究版本和报告状态。旧的单一来源记录继续使用 `source_node`。
- **按修订验收**　[迁移 80](../../db/runstore/migrations/000080_report_requirements.sql) 增加 `exploration_requirements`。每个修订保存任务范围和追加目标范围的规则版本、原文摘要、输出分组及来源信息。目标编号 0 表示任务范围。已有修订不回填。
- **中断处理**　[迁移 79](../../db/runstore/migrations/000079_interrupt_events.sql) 增加 `exploration_interrupts`。按任务、修订、事件类型和回执或审批编号去重，通知活动和标记在同一事务写入。恢复操作或同意图成功重查的记录独立保存，原始 unknown 回执不能用作成功证据。
- **证明失败**　[迁移 78](../../db/runstore/migrations/000078_proof_gaps.sql) 增加 `exploration_proof_gaps`。证明失败事务回滚后按调用编号登记缺口，忽略重复调用回放。上述三张表均随项目备份和恢复。
- **抓取请求地址**　[迁移 77](../../db/runstore/migrations/000077_receipt_request_target.sql) 为 `execution_receipts` 增加 `request_target`。WebFetch 同时记录请求地址和跳转后的最终地址，研究校验用两者匹配冻结来源。
- **等待对比基准**　[迁移 75](../../db/runstore/migrations/000075_waiting_research_plans.sql) 允许 `research_plans.next_slot` 为空。`enabled=true` 且无时隙代表已提前启用，等待首次确认。既有执行时间保持原样。确认基准的事务对同一系列的等待计划加锁，按各自最新周期写入首次执行时间并增加修订号。暂停计划不会被唤醒。修正研究成果时使用任务行锁，复核任务修订及最新草稿编号后写入新版本。
- **成果类型和取消引用**　[迁移 74](../../db/runstore/migrations/000074_artifact_kinds.sql) 为 `domain_artifacts.kind` 按原始文件名回填 `material` 或 `file`，保留来源标志 `is_material`。取消引用时写入 `domain_references.unpinned_at` 并保留记录。固定引用清单只读取有效行。主动重新引用可重新启用。
- **已有任务导入**　[迁移 73](../../db/runstore/migrations/000073_existing_task_imports.sql) 新增 `explorations.artifact_imports`，按成果版本 ID 记录工作区相对路径。升级时只回填已有导入路径，单纯引用不会生成文件。任务修订归档保留原依赖和路径。`research_versions.input_dependencies` 记录提交时的依赖。旧版本该列为 NULL，继续使用原期次的冻结输入。新版本的空数组表示没有依赖。
- **外部智能体原生执行**　沿用现有表，无需新增迁移。`exploration_nodes.origin=operator-native-v1` 标记控制台授权。`payload.native_job` 保存用户明确提交的指令、材料或价格行，这些数据随任务存储和备份。`request_digest` 保存幂等键摘要，`authorized_attempt` 绑定首次消耗授权的尝试。`task_activities.kind=native_run` 记录执行状态与 CLI 用量。草稿仅有本机文件回执，价格复算通过后才记录事实。
- **价格核对试点**　沿用现有表。`exploration_nodes.origin=operator-price-v1` 只由操作员接口写入。`payload` 保存核对数据、请求键摘要和一次性授权的尝试 ID。派发与修订共用任务行锁。`task_activities.kind=price_run` 记录本次用量、核验结果与交付引用，`execution_receipts` 和 `exploration_deliveries` 继续承载本机回执与验收快照。授权已经消耗而缺少结果时，恢复流程不会自动重发模型请求。
- **任务依赖**　[迁移 72](../../db/runstore/migrations/000072_task_dependencies.sql) 新增 `explorations.dependencies`，旧任务默认为空数组。保存用户选择的具体版本、SHA-256、导入路径和继承策略。`domain_references` 登记同领域引用，`research_periods.frozen_input.dependencies` 固化每期依赖。后续期次只继承选定的输入，不会自动继承 Agent 浏览过的成果。
- **研究规划助手**　[迁移 71](../../db/runstore/migrations/000071_research_planner.sql) 为 `global_role_models` 增加独立的 `research_planner` 绑定。默认使用全局模型，可单独锁定。升级保留已有角色模型和版本。草稿由浏览器暂存，确认后服务端生成稳定编号并沿用现有期次表。`frozen_input.weekly` 或 `frozen_input.interval` 记录第一期提交时的周期。传入 `draft_timezone` 时在同一事务创建计划，默认停用。后续改期只更新 `research_plans.config`、`next_slot` 和修订号，等待中的旧触发标为 `skipped/plan_edited`，保留在途任务和历史快照。任务标签直接取自 `research_periods` 关联的期号。
- **自动研究**　[schema 70](../../db/runstore/migrations/000070_research_automation.sql) 在 schema 69 上增加周期计划、时隙、模型用量和站内收件箱。没有默认启用的计划。恢复备份会停用计划、跳过排队时隙、暂停在途自动任务，并保留未结算的预留量。正常进程重启会恢复开放任务。
- **连续研究**：schema 69 增加 `research_series`、`research_periods`、`research_versions`、`research_baseline_events` 和 `knowledge_feedback`。期次冻结输入，成果版本保存不可变 JSON 与报告，基线变更写入历史。知识反馈区分召回、引用、过期、冲突和纠正。
- **静态加密与脱敏**：`project_credentials` 密文、`llm_profiles.api_key` 及 `mcp_servers.env` 均通过应用层 `Vault`（AES-256-GCM + AAD）静态加密存储，`credential_redaction_marks` 记录域内脱敏指纹；Jev 实例密钥独立加密保存于数据目录 `.approval-jev.enc`。

## 核心逻辑模型

下表展示设计阶段的关键字段。实际表名和字段以迁移脚本为准。内部主键沿用 bigint identity，JSON 与路径对外使用十进制字符串，避免前端精度损失。时间戳用 timestamptz，计划另存时区。金额用 numeric 加币种，文件摘要用 SHA-256。高频筛选、外键和状态字段显式建列，扩展属性与不可变快照使用带版本的 JSONB。

```mermaid
erDiagram
  PROJECT ||--o{ OBJECTIVE : tracks
  PROJECT ||--o{ TASK : owns
  TASK ||--|{ TASK_REVISION : defines
  TASK_REVISION ||--o{ RUN : starts
  RUN ||--o{ PLAN_STEP : plans
  RUN ||--o{ NODE : records
  PLAN_STEP ||--o{ INTENT : dispatches
  NODE ||--o| INTENT : specializes
  INTENT ||--o{ ATTEMPT : leases
  ATTEMPT ||--o{ OPERATION : requests
  NODE ||--o{ ANCHOR : references
  ENTITY ||--o{ ANCHOR : identifies
  RUN ||--o{ ARTIFACT_VERSION : produces
  RUN ||--o{ EVALUATION : verifies
```

## 表族和约束

项目下表默认含 `project_id`。归属表提供 `UNIQUE(project_id,id)`，多级子表用组合外键确保同项目、同 Run。图边的两个端点各自引用 `(project_id,run_id,node_id)`。从令牌或运行上下文取得作用域，持久查询禁止以空项目代表全部。领域表的 `mcp_visible` 字段控制对外 MCP 访问，新领域默认为关闭。

| 域分组 | 核心表族 | 关键字段与不变量 |
|---|---|---|
| 系统与认证 | `system_meta`、`schema_migrations`、`settings`、`accounts`、`auth_sessions` | 产品 ID、唯一迁移序号、校验和、应用时间、管理员账户与会话摘要 |
| 领域与任务 | `projects`、`project_settings`、`tasks`、`task_revisions` | 领域状态、类型、任务当前修订；任务内 revision 唯一，修订内容不可变 |
| 运行与队列 | `uploads`、`runs`、`run_inputs`、`run_events`、`outbox`、`request_keys` | 任务修订、父运行、generation、state、desired_state、revision、last_seq、快照；幂等键绑定主体及请求摘要 |
| 模型与会话 | `llm_profiles`、`chat_agents`、`conversations`、`api_tokens`、`session_scopes` | 模型配置与静态加密密钥、用户和会话可见范围、令牌哈希及作用域 |
| 计划与待办 | `plans`、`todos`、`todo_dependencies`、`todo_requirements` | plan_rev、step_key、input_hash、required_ref；计划内步骤键唯一，拒绝环和跨运行依赖 |
| 探索图与意图 | `explorations`、`exploration_nodes`、`exploration_edges`、`intents`、`attempts`、`activity` | 节点类型、来源、载荷；意图与节点一对一，租约序号、owner、lease_epoch、lease_until |
| 操作与成果 | `operations`、`operation_receipts`、`artifacts`、`artifact_versions`、`evaluations` | 逻辑动作键、不可变版本、内容摘要、验收口径、判定与证据 |
| 审批与凭据 | `project_credentials`、`credential_redaction_marks`、`approval_rules`、`approval_requests`、`approval_judge_attempts` | 加密凭据引用与版本、全局规则、裁决审计、逐次模型审查统计 |
| 能力与 MCP | `skill_candidates`、`skill_reviews`、`skill_agent_bindings`、`mcp_servers`、`mcp_agent_bindings`、`domain_mcp_calls` | 全局技能包、审核版本、MCP 服务、加密环境变量、Agent 授权与调用日志 |
| 知识与记忆 | `knowledge_entities`、`knowledge_relations`、`knowledge_memories`、`knowledge_embeddings`、`knowledge_audit_*`、`knowledge_feedback` | 实体、关系、记忆版本、适用条件、质量巡检、可重建向量索引，以及召回与结论反馈 |
| 自动调度 | `research_plans`、`research_fires` | 按计划与 UTC 时隙、计划与事件键分别唯一。触发事务冻结修订、输入版本、启动时基线与截止时间，并写入期次和任务 ID。领域事务锁限制自动任务并发 |
| 模型用量 | `research_call_charges` | 对每次模型尝试保存定价快照。`reserved` 计入可用额度检查，`settled` 按实结算，`unknown` 保留预留值。费用未知返回 null |
| 站内收件箱 | `research_inbox` | 按触发和事件键去重，审批解决时标记对应提醒已读，无变化汇总不计入未读数 |
| 连续研究 | `research_series`、`research_periods`、`research_versions`、`research_baseline_events` | 研究基线、冻结期次输入、不可变成果版本、确认/拒绝/返工历史；确认使用行锁和预期旧基线 |
| 目标与调度 | `objectives`、`triggers`、`trigger_fires`、`subscriptions`、`consumer_offsets` | 时区、next_due、pause_origin、source_key、event_id、消费游标；触发键唯一 |
| 备份与保护 | `backup_manifests`、`archive_jobs`、`retention_holds` | 数据水位、文件清单、加密版本、引用保护与恢复校验 |

全局能力另设受限命名空间。`scope=global` 要求所有者项目为空且通过发布审核，`scope=project` 必须有项目。跨域引用只允许项目通过绑定指向已发布的特定全局版本。私有来源单独授权。备份和恢复保留这一约束。

## 热路径与事务

| 操作 | 事务边界和索引 |
|---|---|
| 创建 Run | 锁任务修订与幂等记录，写输入、运行、初始事件和 outbox。唯一键为项目、主体、用例、幂等键，摘要不同返回冲突 |
| 规划提交 | 比较 plan_rev 与图水位，按稳定步骤键写依赖、意图与唤醒事件。同一步骤修订只存在一个有效派发 |
| 领取 | 以项目、Run、状态、优先级、就绪时间、ID 建就绪部分索引。短事务用 `FOR UPDATE SKIP LOCKED` 或条件更新，校验运行代次，递增租约代次，写 attempt |
| 续租与提交 | 以 owner、epoch、Run 代次和未过期为条件更新。结果引用、图、待办、事件一次提交。超时租约按到期时间索引，先查操作账本再决定重排 |
| 外部写入 | 先提交授权消费和逻辑操作记录，再向执行端发请求；回执事务与远端调用分离。结果未知不重发 |
| 终态 | 锁 Run，校验修订、候选清单、有效必需项和未决操作，条件更新一次。`completed` 与 `run.completed` 同时提交 |
| 消息和事件 | 锁定 Run 行后分配连续 seq，回放按 `(project_id,run_id,seq)`。outbox 按可见时间索引，消费按订阅者和事件 ID 去重 |
| 记忆与清理 | 先按项目和可见状态筛选，再检索。清理锁定对象、复查引用并标待删，删除后写墓碑。恢复时只吸收清单引用的内容 |

## 迁移过程

1. `db/runstore/migrations/000001_initial_schema.sql` 建立产品标识和核心表。后续迁移按序追加，已应用的脚本保持只读。
2. 每个迁移脚本与对应的版本登记在同一事务中提交。发生死锁时有限重试，最终失败则回滚该步并停止启动。
3. 启动时[初始化内置审批规则](../../internal/intercept/builtin.go)，按批次记录完成状态。已完成的批次不会覆盖用户修改或重新添加已删除的规则。
4. 可选的 pgvector 扩展由部署端准备。基础关系表迁移不依赖该扩展。
5. 迁移前备份数据库、输入、成果和版本包。允许向前兼容时先扩展、验证回填、切读再移除。发生破坏性不兼容时使用同一水位的版本与备份恢复。见 [部署与恢复](15-Deployment.md)。

[返回总览](00-Overview.md) · [文档索引](../README.md)
