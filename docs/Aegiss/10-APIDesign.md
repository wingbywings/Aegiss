# 10 · API、事件与 MCP 契约

接口以 `/api/v1` 为前缀。以下 `P` 代表 `/projects/{project_id}`，`R` 代表 `P/runs/{run_id}`。工作台使用 `/explorations` 管理 ReAct 任务，使用 `/conversations` 管理独立对话，同时提供内置文件工作流、凭据、MCP、Webhook 与系统运维接口。

## 接口设计约定

- 首次初始化建立个人账户。浏览器使用安全会话和写请求来源校验，MCP 与外部 API 使用可撤销的范围令牌。权限按项目、资源、动作和有效期检查。日志只保存令牌指纹。
- ID 为字符串，时间采用带时区的 RFC 3339，查询按稳定排序及不透明 cursor 翻页。返回 `items,next_cursor`。列表和检索都在服务端先过滤范围。
- 创建、运行、操作请求使用 `Idempotency-Key`。同主体、同作用域、同动作和键的同内容重试返回原资源。不同内容返回 409。并发提交共享唯一记录。可变对象 GET 返回 ETag，修改与控制携带 `If-Match`。
- 成功创建返回 201，异步控制返回 202 和操作 ID，查询返回 200。400 格式错误，401 未登录，403 动作受限，404 不存在或越域，409 状态或幂等冲突，412 版本过期，422 约束不满足，429 限流，503 依赖不可用。错误体含 `code,message,request_id,retryable,details`，不泄露其他项目或密钥。

## 工具审批接口

以下接口由[审批路由](../../server/runtime/approvals_api.go)注册，使用登录会话，路径相对 `/api/v1/approvals`。

| 用途 | 方法与路径 | 行为 |
| --- | --- | --- |
| 审批队列 | `GET /pending-summary`、`GET /requests` | 列表按 `page` 和 `size` 分页，可按领域、任务、会话、状态、来源、关键词和 UTC 日期筛选。 |
| 查看与处理 | `GET /requests/{id}`、`GET /requests/{id}/execution`、`POST /requests/{id}/approve`、`POST /requests/{id}/deny` | 查询裁决和关联执行结果，批准或拒绝待处理请求。 |
| 拦截规则 | `GET/POST /rules`、`PUT/DELETE /rules/{id}` | 所有领域共用全局规则，按优先级降序、ID 升序匹配。新增或修改规则时传入 `project_id` 返回 400。 |
| 全局审查 | `GET/PUT /config`、`GET /usage` | 读取或保存工具范围和模型复核设置，查询审批模型用量。 |
| Jev 实例 | `GET/POST /jev`、`PUT/DELETE /jev/{id}` | 与通用模型池分开管理。删除时通过 `If-Match` 提交修订号。 |
| Jev 测试 | `POST /jev/models`、`POST /jev/test`、`POST /jev/simulate` | 拉取模型、测试连接或[模拟策略](08-PermissionsAndIsolation.md#jev-策略模拟)。模拟使用 `preview` 或 `run` 模式，不执行样例工具。 |

## 任务与运行接口

- `GET /activity` 提供本人最近的任务和每个任务最近的 Run。`GET P/runs` 列出项目运行，`GET P/tasks/{task}/runs` 支持按任务筛选。
- `POST P/tasks/auto` 接收任务定义，在一个事务内创建任务、修订和 Auto Run。附件先登记，传 `input_versions`。相同请求重试复用 `Idempotency-Key`。不传步骤时使用可用规划模型，ReAct 任务需要配置可用模型。
- `POST P/tasks/{task}/runs` 固定修订。Execute 只接受已解析的步骤，空计划返回 422。PATCH 更改目标或要求时复用动作会返回 `plan_reconfirmation_required`。核对预览后在 PATCH 附 `?reviewed_revision={revision}` 及匹配的 `If-Match`。过期修订返回 412。
- `GET/POST/DELETE P/chat` 读取、讨论和清空项目会话。POST 可传 `remember`，接口默认关闭。模型读取所选附件片段须指定 `allow_model_read`。Chat 的选择与任务执行授权分开。

自由 Auto 的订单验收示例（使用已登记的文件版本 ID，需配置规划模型）

```json
{
  "goal": "按 order_id 合并订单，分列冲突并保留来源",
  "input_versions": ["1", "2"],
  "outputs": ["merged.csv", "conflicts.csv"],
  "criteria": [{"key":"coverage","kind":"assertion","validator":"orders.reconcile","required":true}],
  "workers": 2,
  "allow_model_read": true
}
```

`workers` 限 1–2 个并发文件步骤。`text.equals` 需指定 `output` 和 `expected`。默认由 Planner 核验自由目标。显式 `files.readable` 仅核对文件可读性。

Run 含 `mode`、`plan_round`、`workers`（本次运行的并发上限，取 1 或 2），有值时返回 `feedback` 和 `more_work`。模型可请求 `read`、`wait` 或提出 `steps` 与 `workers` 子目标。中间批次用 `more=true`，模型协议中的 `workers` 是子目标数组。系统验证动作后才派发。`run.replanning` 通知下一轮和原因，已验证中间成果可按 `artifact:文件名` 复用。最多六轮，每份独立提案最多 32 步。固定计划、显式委派、技能、研究、外部副作用及设备操作不自动改写。

### 旁路问答与只读查证

任务接口以 `/api/v1/explorations/{id}/side-questions` 为根路径，需要登录。独立对话使用 `/api/v1/conversations/{id}/side-questions`，只支持问答与历史。详见[角色范围与限制](Side-Question-Review.md)。

| 方法 | 用途 |
| --- | --- |
| GET 根路径 | 默认查询 Planner。主会话传 `role=mainagent`，Worker 传 `intent_id`，可附 `attempt_id` 指定执行。返回 `scope`、最近 50 条 `items`、`default_model`、`attempts`、`archives` 和 `archived`。请求头 `Accept: text/event-stream` 可订阅 `snapshot` 和 `exchange` |
| GET 根路径并带 `archive` | 仅允许选择 `archives` 中的编号。0 表示旧版未分组记录，其他值表示较早的主会话或 Planner 修订。只供查阅 |
| POST 根路径 | 传 `question`、可复用的幂等编号 `client_request_id` 和目标字段。建议回传 GET 解析的 `revision` 和 `attempt_id`。可另传 `lookups` 或 `inspect: true`，两者互斥。默认不调用选取模型 |
| POST 根路径下的 `/evidence` | Planner 或 Worker 只读预览。传目标字段和可选的 `lookups`。返回 `as_of`、`status` 和可选的 `todos`、`lookups`，每项包含 `source` 和 `records`。不调用模型，不创建问答 |

例如对同一次 Worker 执行核对步骤和回执，POST 问答时可使用以下请求体。预览时去掉问题与幂等编号。

```json
{
  "intent_id": 23,
  "revision": 2,
  "attempt_id": 12,
  "question": "这次写入有哪些记录可以确认？",
  "client_request_id": "review-12-01",
  "lookups": [{"kind": "trace", "query": "Write"}, {"kind": "receipts", "id": 85}]
}
```

每次最多 3 项。Worker 的 `trace`、`receipts`、`facts`、`artifacts` 支持单条 `id` 或按 `before` 向前翻页。`trace` 支持不超过 80 字符的关键词，最多 8 条，其余列表最多 6 条。`artifacts` 与 `excerpt` 使用交付对应的事实编号，后者必传 `id`，可按字符 `offset` 续读。Planner 只支持 `{"kind":"node","id":42}` 形式的节点查阅。

回答的 `context` 标记查询时间、来源、历史状态、缺失快照、压缩或读取失败。无匹配记录时列表为空或明细为 `null`。非法查询返回 400，目标不存在返回 404，范围变化或同一旁问会话繁忙返回 409。遇到范围变化应重新 GET 并核对执行编号。

### 删除任务与领域

- 管理员登录后可调用 `DELETE /explorations/{id}` 删除已暂停、已完成、已终止或失败的 ReAct 任务，保留已发布成果与领域记忆。进行中的任务需先手动调用 `POST /explorations/{id}/cancel` 终止。
- `GET /projects/{project_id}/deletion-blockers` 列出阻止删除的全部任务，不受任务列表的分页限制。每项包含 `task_id`，关联工作流运行另含 `run_id`。
- `DELETE /projects/{project_id}` 永久删除整个领域，包括任务、独立对话和关联数据。可用 `If-Match` 指定领域版本，版本已变更时返回 412。
- 删除任务或领域前会再次检查。存在进行中的任务时返回 409，`code` 为 `task_running`，`blockers` 列出相关任务。删除请求不会自动终止任务。
- 成功返回 200，`deleted` 为删除的编号。若 `cleanup_failed` 为真，数据库已提交，但部分暂存文件未能清除，请查看服务日志。目标不存在时返回 404。
- `PATCH P/tasks/{task}/manage` 的 `delete` 动作要求所有 Run 已结束。存在未结束的 Run 时，所属领域也无法删除。

### 任务附件

- `POST /explorations` 保留 JSON 创建方式。带附件时使用 `multipart/form-data`，`task` 字段为原创建参数的 JSON 字符串，每个原件使用一个 `files` 字段。保存成功返回 201 和任务对象。`auto_start=false` 时任务保持暂停。
- `PATCH /explorations/{id}` 可在任务为 `open` 或 `paused` 时更新 `goal` 和/或 `description`。已结束的任务需先 `POST /explorations/{id}/restart`。请求体须带上读取任务时的 `revision`。缺少修订号返回 422，版本冲突返回 409 和 `current`。替换总目标、描述或追加附件都会建立新修订。运行中的任务会按新要求重新规划。
- `POST /explorations/{id}/files/upload?path=inputs` 使用相同的 `files` 字段，省略 `task`。路径为已存在的任务相对目录，默认根目录。201 响应含 `status` 和 `files`，每项包含 `path`、`size`、`type` 及可选的 `text_path`、`warning`。成功写入的批次会生成 `attachments` 活动，运行中的任务会唤醒规划者。
- 任务、领域资料和独立对话分别使用 `/explorations/{id}/files*`、`P/files*` 与 `/conversations/{id}/files*` 浏览工作区。`GET .../files/download?path=` 下载单个文件；路径指向目录或省略时打包为 ZIP。会话工作区与任务工作区相互隔离。
- 每批 1–16 份，单份最多 32 MiB，总计最多 64 MiB。超限返回 413，非法路径返回 422，重名或任务已结束返回 409。附件不会自动发布到领域。模型请求附带最近 16 批、最多 32 份附件的元数据，文件内容由 Agent 按现有权限读取。

### ReAct 验收、历史与回执

`POST /explorations` 和 `POST /explorations/{id}/goals` 可携带 `acceptance`。以下是追加目标的请求体示例。

```json
{
  "summary": "交付可解析的源数据并复核",
  "acceptance": {
    "file": "prices.json",
    "url": "https://example.org/prices",
    "review": true,
    "confirm": true
  }
}
```

所有指定条件都必须满足。`file` 是相对任务根目录的非空文件，最大 32 MiB，扩展名为 `.json` 时检查语法。`command` 精确匹配前台 Bash 命令并要求退出码 0。`url` 匹配重定向后的最终 HTTP(S) 地址和 2xx 响应，配置时不能带凭据、查询或片段。`artifact_id` 指定同领域仍有效的成果版本。命令、路径和网址会出现在目标要求中，请勿填入密钥。系统回执只保留命令摘要及来源主机和地址摘要，抓取成功仅证明访问结果。

Worker 在 `record_fact.receipt_ids` 中引用同一尝试内已成功的回执。要求独立复核时，被复核的原始事实须包含所有指定回执。用户确认按照目标的 `content_version` 生效。驳回后需要新的观测。未设置条件的普通探索仍可使用已完成工作的观测说明。

| 方法与路径 | 用途 |
| --- | --- |
| `GET /explorations/{id}/graph` | `goal_checks` 按目标 ID 给出当前证明状态，`deliveries` 列出已结算快照。MCP 的 `get_task_graph` 也提供这两项。最终结算会再次校验文件和来源。 |
| `GET /explorations/{id}/revisions` | 只读历史修订，含旧节点与证明边。每页最多 10 版，用 `before` 传上页末尾的修订号。 |
| `GET /explorations/{id}/worker-history` | 列出执行者及结果。默认 `scope=historical` 只返回旧修订；`current` 为当前修订，`all` 为全部。支持 `q` 搜索意图摘要、输出、错误、状态和编号，`before` 取上一页最后一项 `intent_id`，每页最多 200 条。修订后当前图不再包含旧执行者，仍可用本接口和 `activities?session=<intent>` 查看其轨迹。 |
| `GET /explorations/{id}/attempts` 和 `GET /explorations/{id}/receipts` | 按 ID 倒序，每页最多 100 条，`before` 取上页最后一项 ID。状态为 `pending`、`failed` 或 `unknown` 的回执不可用于验收。 |
| `POST /explorations/{id}/goals/{goal}/decision` | 提交 `{"version":3,"approve":true}` 或将 `approve` 设为 `false` 退回。证明已过期或确认时文件已变更返回 409。 |
| `GET /explorations/{id}/deliveries/{goal}/{fact}` | 下载通过摘要校验的结算快照。工作区的后续编辑不影响该文件。 |

### 竞品价格核对

`POST /api/v1/explorations/{id}/price-comparisons` 使用控制台会话，必须提供 `Content-Type: application/json` 和 1 至 128 字节的 `Idempotency-Key`。仅支持开放的手动任务。示例中的 `revision` 必须取自任务当前修订。

```json
{
  "revision": 1,
  "backend": "native",
  "currency": "USD",
  "rows": [
    {"id": "basic", "before": 990, "after": 1290},
    {"id": "pro", "before": 2490, "after": 1990}
  ]
}
```

- `backend` 可取 `native` 或 `claude-code`。后者需要服务端预先配置。币种使用三个大写字母。每次 1 至 24 行，ID 由英文字母或数字开头，后续可含下划线、短横线，总长不超过 32，不能重复。价格统一用最小货币单位的整数，范围 0 至 10¹²。
- 成功返回 HTTP 202，包含 `intent_id`、`revision` 和 `backend`。同一任务、修订、键和内容重放时返回原工作项。输入错误返回 422 或 400，不可用的执行器、重复键冲突和不满足派发条件返回 409，未匹配到任务或修订返回 404。任务排队后策略仍可能阻止执行，请查询状态。
- `GET /api/v1/explorations/{id}/price-comparisons?before={intent_id}` 返回 `claude_enabled` 和按工作项 ID 倒序的 `items`，每页最多 100 条。首次查询省略 `before`。`state` 和 `reason` 说明执行状态，`result` 包含模型、尝试、调用数、Token、耗时、费用、核验结果及交付文件、事实与回执编号。费用未知时 `cost_micros` 为 null。请求结果不明时先查原工作项，避免换键重复消费。
- 现有 MCP 客户端仍可使用 `spawn_task`、`get_task`、`get_task_graph`、`add_task_hint`、`pause_task` 等工具。价格核对的授权入口限控制台会话，MCP 参数、Planner 和 Worker 提示均无法指定外部程序。

### 外部智能体原生执行

`POST /api/v1/explorations/{id}/native-jobs` 仅接受已登录控制台会话。请求使用 `application/json`，附带 1 至 128 字节的 `Idempotency-Key`。仅支持开放的手动任务。客户端不能指定程序路径、参数、模型、凭据或输出路径。

```json
{
  "revision": 1,
  "backend": "codex-native",
  "mode": "draft",
  "instruction": "按产品分组，列出需要人工跟进的定价变化。",
  "material": "Basic 由 990 调至 1290，Pro 由 2490 调至 1990。",
  "confirm_external": true
}
```

- `backend` 可取 `claude-native`、`codex-native` 或 `grok-native`。`confirm_external` 必须为 true。`draft` 模式要求非空指令，指令和选填材料按 UTF-8 分别限 4 KiB、32 KiB。输出限 60 KiB。`price` 模式使用上节的 `currency` 与 `rows`，省略 `instruction` 和 `material`。两种模式不能混用。
- 排队成功返回 202 和 `intent_id`、`revision`、`backend`。相同修订、幂等键和输入复用已有工作项。键冲突、任务不满足条件、需要登录或程序不可用时返回 409。非法 JSON 或未知字段返回 400，无明确授权或参数越界返回 422。执行时会重新检查权限和登录状态。请求中断后先查询记录，避免更换幂等键重复派发。
- `GET /api/v1/explorations/{id}/native-jobs` 按编号倒序返回 `items`，每页最多 100 项，使用 `before` 翻页。`status=1` 追加 `agents`，只返回后端标识、可选配置模型和状态。`disabled` 表示未启用，`unavailable` 表示配置或预检失败，`login_required` 表示需要登录，`ready` 表示登录检查通过，`unchecked` 表示无法预检。普通轮询不启动 CLI。
- `result` 包含 `attempt_id`、`launched`、`elapsed_ms`、`usage`、`verified`，以及已生成的 `receipt_id`、`delivery`、`fact_id`。`usage.estimated_usd` 记录 CLI 报告的估算值。费用或 Token 缺失时为 null。草稿执行结束后仍需复核，`verified` 仅在价格逐行复算和本机交付成功后为 true。

### 任务依赖

发布成果的 `POST /api/v1/projects/{project}/artifacts` 支持 `kind`。省略或空字符串时按文件名识别。`material` 用于引用资料，`file` 用于复制文件或程序。列表返回实际类型，可用 `?kind=material` 或 `?kind=file` 筛选，筛选在分页前执行。`is_material` 仍表示发布来源。

- `POST /api/v1/projects/{project}/artifacts/{id}/reference` 提交 `{"task":3}` 引用资料。
- 同路径 `DELETE` 提交 `{"task":3,"revision":2}` 取消引用。普通取消不修改任务修订号。移除运行中或暂停任务的正式依赖须明确传入 `"remove_dependency":true`，成功后产生一次修订并保留本地副本。修订冲突返回 `409 stale_revision`。
- 资料须传 `import=false`，文件和程序须传 `import=true`。错误组合返回 `422 artifact_kind_mismatch`。升级前已提交的研究版本继续按其冻结策略继承。跟随最新版时也要求成果类型一致。

`POST /api/v1/explorations` 的 JSON 或 multipart 的 `task` 字段，以及 `POST /api/v1/projects/{project}/research` 的顶层请求均接受可选的 `dependencies`。从同领域 `GET /api/v1/projects/{project}/artifacts` 获取候选。下例假设选中了成果版本 ID 3 和 5。

```json
{
  "dependencies": [
    {"artifact_id": 3, "import": true, "inherit": true, "latest": false},
    {"artifact_id": 5, "import": false, "inherit": true, "latest": true}
  ]
}
```

- `artifact_id` 指向已发布的具体版本。服务端解析文件名、来源、摘要和版本。`import` 为真时将完整原始字节复制为 `dep-<ID>-<文件名>`，否则只登记引用。具体路径见任务返回的 `dependencies[].workspace_path`。
- `inherit` 表示后续研究沿用，`latest` 需与 `inherit` 同时启用，限同领域、同名、同来源任务、相同资料类型的有效版本，不回退到比上期旧的版本。布尔值省略时为假。`continue-preview` 返回预估依赖，正式创建和调度时重新解析并冻结。重复提交相同幂等键不会重新导入。
- 同一次请求最多 16 个不同版本，导入合计最多 64 MiB。`422 invalid_dependencies` 表示配置或数量不合法。`409 dependency_unavailable` 表示跨领域、已撤回、缺失或校验失败。`409 dependency_import_failed` 表示文件冲突或写入失败。定时触发时对应记录为 `skipped` 并产生收件箱提示。
- `domain_library` 的三种模式互斥。`{"source_task":2}` 读取任务请求中明确引用的同领域历史报告，`{"query":"README"}` 搜索已发布的文件，`{"id":5,"offset":0}` 按版本读取。错误前缀分别为 `library_invalid_arguments`、`library_unauthorized`、`library_report_unavailable` 和 `library_artifact_unavailable`。这些错误独立于沙箱工作区越权计数。

#### 已有任务批量导入

工作区选择器使用 `GET /api/v1/projects/{project}/artifacts?task={id}&kind=file&active_only=true`，在分页前排除资料和已撤回版本。已结束任务只接受整批 `import=true` 且 `dependency`、`inherit`、`latest` 均为假或省略的文件复制。复制会记录导入路径和附件活动，保留历史依赖、状态及修订号。此时 `changed=true` 表示有新文件写入。

`POST /api/v1/explorations/{id}/artifacts/import` 接受当前修订号和最多 16 项操作。以下示例对版本 3 导入并设为固定继承的依赖，对版本 5 只复制文件，对版本 8 只添加引用型依赖。

```json
{
  "revision": 2,
  "items": [
    {"artifact_id": 3, "import": true, "dependency": true, "inherit": true},
    {"artifact_id": 5, "import": true},
    {"artifact_id": 8, "dependency": true}
  ]
}
```

- 每项至少启用 `import` 或 `dependency` 之一。`dependency` 为真时添加或更新依赖，资料自动引用，导入的文件不会额外创建引用。未选中的依赖保留。只有研究任务的依赖可开启 `inherit`。单批和任务依赖清单各自受 16 项和 64 MiB 导入上限约束。
- 成功返回 200，含 `revision`、`changed`、`status`、`files` 和 `dependencies`。`files` 只列出本次实际写入的文件。请求使用最新修订且内容已就绪时 `changed=false`。请求可携带确认时的 `status`。修订号或指定状态发生变化，或在已结束任务上变更依赖时，返回 `409 stale_revision`。文件冲突、无效选择或不可用版本导致整批回滚。
- `GET /api/v1/projects/{project}/artifacts?task={id}` 的 `referenced_at` 表示已引用。`imported_path` 表示曾导入，路径当前缺失或不是普通文件时 `import_missing=true`。任务依赖以任务详情的 `dependencies` 为准。
- 独立成果库依据 `research_version_id` 或 `research_report` 显示新任务入口。任务内的成果列表不返回这两个字段。`continue-preview` 和 `continue` 按 `artifact_id` 重新校验。传入的 `version_id` 必须与成果匹配，不能按来源任务直接套用最新版本。

### 研究规划与第一期创建

登录后调用 `POST /api/v1/projects/{project}/research/draft`，提交 `{"message":"每周三跟踪两个编辑器的月付价格和额度"}`。输入长度为 1 至 4000 字符。`X-Aegiss-Locale` 指定界面语言。固定角色 `research_planner` 使用全局模型配置、领域脱敏及调用超时。该角色默认 `thinking_disabled=true`，请求按此发送思考开关。返回 `reply` 和 `draft`，信息不足时 `draft` 为 null，补充原请求后重新提交。该接口不启动任务，不创建系列或计划。模型不可用返回 503，模型调用失败或格式无效返回 502，并在 `reason` 中给出脱敏后的具体原因。规划调用可能计费。

用户核对后，将编辑好的草稿作为 `brief` 提交到 `POST /api/v1/projects/{project}/research`。以下示例创建暂停任务。默认 `auto_start` 为 true。沿用原有 `Idempotency-Key` 机制，重复确认同一请求时复用原键。旧版 `title` 和 `scope` 请求仍受支持，避免与 `brief` 混用。

```json
{
  "brief": {
    "title": "编程助手个人版价格跟踪",
    "subjects": ["Cursor Pro", "GitHub Copilot Pro"],
    "metrics": ["月付价格（美元/月）", "月度使用额度"],
    "sources": [],
    "instructions": "优先查阅官方定价页并注明采集时间",
    "weekly": {"weekday": 3, "at": "09:00"}
  },
  "draft_timezone": "Asia/Shanghai",
  "auto_start": false
}
```

标题最多 160 字，补充要求最多 2000 字。对象与关注内容各至少一项，分别最多 64 和 32 项，每项最多 96 字。来源选填，最多 128 条，每条最多 512 字。只接受不含登录信息、查询参数和片段的 HTTP(S) 地址。指定的来源标记为必查。`weekly` 可省略，采用周一为 1 的星期编号及当地时间。也可改用 `brief.interval`，两者互斥。两者均省略时仅创建本期。

`draft_timezone` 是与 `brief` 同级的 IANA 时区，仅在指定周期时使用。提供时在创建第一期的同一事务中保存计划，默认停用，默认使用最新确认版、人工验收及下方计划示例的用量上限。省略时保留原有行为，只在第一期冻结输入中记录建议周期。任务列表和详情的 `research_period` 字段为关联期号，普通任务省略。

同时传 `"enable_when_ready":true` 可在创建时提前启用。必须同时指定周期和 `draft_timezone`。`auto_start` 只影响第一期任务。研究详情的 `periods` 额外返回关联任务的 `task_status` 和 `task_revision`。

### 周期研究计划

以下路径以 `/api/v1/projects/{project}` 为前缀，使用控制台登录会话。最新确认版模式允许提前启用。固定版本仍须有效且已确认。试跑和定时派发均要求同领域有效的确认版本。试跑会实际启动新任务并消耗预算。

| 方法 | 相对路径 | 行为 |
| --- | --- | --- |
| GET | `/research-plans?before={notice_id}` | 返回 `plans`、最近 100 条 `fires`、最多 100 条 `inbox` 和领域 `unread`。可省略游标，翻页时使用当前页最小消息 ID |
| POST | `/research-plans` | 创建停用草稿。编辑时同时提供 `id`、`revision`、当前 `enabled`、`series_id` 和完整配置。修订或启用状态不符返回冲突。返回配置、修订和未来三次执行时间 |
| POST | `/research-plans/{plan}/enable` 或 `/pause` | 请求体为 `{"revision":1}`，成功返回新修订。暂停会跳过尚未启动的等待时隙 |
| POST | `/research-plans/{plan}/trial` | 提供当前 `revision` 和必填的 `Idempotency-Key`。同计划重放相同键返回原记录，繁忙时记为跳过。试跑不改变下次执行时间 |
| POST | `/research-inbox/{notice}/read` | 将本领域消息标记为已读，可重复调用。该操作不授予工具权限 |

创建每周一上海时间上午九点执行的草稿时，将示例中的 `series_id` 换为实际研究编号。

```json
{
  "series_id": 1,
  "config": {
    "template": "competitor_tracking_v1",
    "instructions": "重新核查产品价格与功能",
    "baseline": "latest",
    "approval": "manual",
    "schedule": {
      "timezone": "Asia/Shanghai", "at": "09:00",
      "weekdays": [1], "window_minutes": 60, "misfire": "latest"
    },
    "limits": {
      "calls": 80, "tokens": 500000, "micros": 0,
      "workers": 2, "concurrent": 1, "minutes": 60
    }
  }
}
```

每周计划的 `schedule.weekdays` 仅接受一个 1 至 7 的整数，周一为 1。按间隔执行时去掉 `schedule.weekdays` 和 `schedule.at`，保留时区、窗口和错过规则，在 `config` 下与 `schedule` 并列提供以下任一种 `interval`，格式与 `brief.interval` 相同。

- `{"unit":"days","every":3,"at":"09:00"}` 表示每隔 3 个当地日历日在 09:00 执行。间隔为 1 至 3650 的整数。夏令时缺失的时刻跳过，重复时刻执行一次。
- `{"unit":"hours","every":6}` 表示每隔 6 小时执行，间隔为 1 至 87600 的整数，不填 `at`。

提前启用时仍调用 `/enable`。系列尚无对比基准时返回 `enabled=true`、`waiting_for_baseline=true`、`preview=[]`，省略 `next_slot`。等待时可改期或暂停，试跑返回冲突，不创建触发记录。首次确认基准后，等待计划自动获得下一次时间，修订号递增。等待期间无补跑，重复确认不重置时间。

存在基准时，启用、恢复或保存已启用计划时重新计算 `next_slot`，此后按上一计划时刻递推。停用时的间隔预览按现在启用估算。在线修改保留启用状态，跳过旧计划等待中的触发，已启动任务沿用原配置。

`misfire` 使用 `latest` 补最近一期或 `skip` 跳过过期窗口。`baseline` 选 `fixed` 时须同时指定 `version`。`approval` 选 `review` 时增加独立复核。两种策略都需要人工验收和确认基线。`micros` 为模型价格使用的微单位，0 表示不设金额上限。每次调用按序列化请求字节数加 512 估算输入，按请求输出上限预留输出，未指定时取 4096。实际用量以供应商回报为准。未返回完整用量时保留预留量，费用显示未知。

### 连续研究与知识反馈

连续研究沿用领域鉴权。创建和继续请求可带 `Idempotency-Key`。同一键重复提交返回原期次和任务。正式基线确认需要已验收版本、已达成任务和完整必需证据。冲突返回 409 及当前基线。模型工具只能提交和读取，不能确认基线。

| 方法与路径 | 用途 |
| --- | --- |
| `GET/POST P/research` | 列出研究，或创建第一期并启动独立 ReAct 任务。列表可带 `page`（从 0 起）和 `page_size`（默认 10，最大 50），返回 `items` 与 `total`。不带分页参数时返回该领域全部研究。创建需提交标题、产品和指标稳定 ID。 |
| `GET/DELETE P/research/{series}` | 返回研究、期次时间线和成果版本，或删除该连续研究。删除会去掉期次、成果版本、对比记录和周期计划，已创建的任务保留。仍有执行中任务时返回 409。 |
| `POST P/research/continue-preview` 与 `POST P/research/continue` | 预览或创建下一期。可指定成果版本、任务或成果库版本，并补充本期要求、新增或移除对象。来源撤回返回 409。 |
| `GET /explorations/{id}/research` | 读取该任务所属期次、冻结来源和最新成果。 |
| `POST /explorations/{id}/research/submit` | 提交 `competitor_tracking_v1` JSON。服务端核验结构、回执归属、修订和尝试。 |
| `POST P/research/versions/{version}/accept` | 在任务达成且校验通过后验收不可变快照。 |
| `POST P/research/{series}/baseline` 与 `POST P/research/{series}/reject` | 确认正式基线，或拒绝/要求返工并保留原基线。确认需携带预期旧基线。 |
| `GET P/research/diff?from=&to=` | 按稳定 ID 返回确定性差异、检查记录和回执编号。 |
| `GET P/research/versions/{version}/data` 与 `…/report` | 下载机器可读 JSON 或 Markdown 报告。 |
| `GET/POST P/knowledge/{version}/feedback` | 读取反馈，或提交过期、冲突和纠正。纠正会生成待审候选，不覆盖原版本。 |
| `POST P/knowledge/{version}/merge` | 将待审的重复候选归档并关联同一领域的有效版本，传 `target`；保留候选原始证据。纠错候选仍需通过审阅保存。 |
| `GET /explorations/{id}/knowledge-citations` | 查看该任务记录的知识引用。 |
| `GET /explorations/{id}/knowledge-quality` | 默认按当前修订统计召回版本、有证据的引用、关联已校验结果的版本及纠错候选，含事实、执行者和召回记录。传 `revision` 可查看同一任务的历史修订，不混合各修订证据。 |

Agent 在连续研究任务中使用 `research_context`、`research_submit`、`research_status` 和 `knowledge_cite`。召回记录由知识使用写入。Agent 的 `knowledge_cite` 必须提供当前观察事实的编号、实际用途、同角色与尝试中的已召回版本。冲突或纠错需另给修订建议。

#### Agent 提交与修正

1. 读取 `research_context` 的 `frozen_input.scope`，按每个对象及其所有指标组织数据。`current_receipts` 列出当前修订、已完成尝试中成功的回执摘要，优先列出 WebFetch，最多 64 条。引用回执时以该次实际采集内容为准。
2. 调用 `research_submit`。`data.products[]` 传对象 `id` 和 `metrics[]`。每项提供 `id` 和 `status`。`verified`、`zero` 需要真实值与本期成功的 `evidence.receipt_ids`，数值另需单位或币种。指标可引用本期采集回执；若引用 WebFetch，回执须对上该指标声明的来源地址。无法核实的指标不填数值，保留状态、原因、来源和实际检查时间。必查网址必须有匹配的成功 WebFetch 回执，请求地址或跳转后的最终地址均可，并兼容 www 与末尾斜杠。服务端可补全模板、结构版本、冻结名称、可确定的值类型和匹配回执的来源及时间。不会推测状态、事实值或回执编号。
3. 失败时工具返回错误标志，含字段路径、问题代码和修正建议。生成草稿时返回 `repair_version_id`，可在下次调用与 `data` 同级提交。仅可修正同一任务当前修订的最新草稿，以对象编号替换整行或追加对象，未提及的对象继续保留。提供 `checks` 时替换检查列表。每次写入新版本，完整校验后才可达成。格式错误未落库时直接修正请求。完整错误可从 `research_status` 查看。
4. 成功返回 `ok=true`、`status="validated"` 和 `version_id`，验收及确认基准仍由用户进行。

### 领域资料与正文检索

- 登录后用 `POST P/files/upload?path=notes%2Fguide.docx&reference=true` 上传单份原件，请求体为 `application/octet-stream`，目标目录须已存在。每份最多 32 MiB。重名返回 409。未传 `reference=true` 时只保存原稿。201 响应的 `version` 表示已发布，`reference_error` 表示已保存但未发布。
- `GET P/files/reference?path=…` 返回该原稿最近的有效版本或 null。用 `POST P/artifacts` 提交 `source_path`、`name`、可选 `summary` 和 `require_text: true` 可发布已有原稿。用 `DELETE P/files/reference?path=…` 撤回该路径的所有资料版本。
- `GET P/artifacts?q=…` 搜索名称、摘要和正文。正文命中时返回 `excerpt` 和 `match_offset`。管理员使用 `GET P/artifacts/{id}?preview=0` 分段读取，省略查询参数下载原件。Agent 使用 `domain_library` 的 `id` 和 `offset` 读取，每次最多 16 KiB。偏移按解析正文 UTF-8 字节计算，从 `match_offset` 或 0 开始，按 `next_offset` 继续直到 `eof`。

### 公开资料对比

`GET P/public-sources` 返回本项目管理员预先登记的 `[{ "label": "...", "url": "https://..." }]`。`POST P/tasks/auto` 可传其中 2 至 6 个不同项目内来源作为 `public_sources`，同时设置 `allow_model_read=true`、`outputs=["comparison.md"]` 和唯一的必需断言 `{"key":"sources","kind":"assertion","validator":"report.sources","required":true}`。仅允许自由 Auto 或目标调度，不得同时提交输入文件、手写步骤、委派、技能或其他专项。来源选择固定在任务修订中。模型不能增加 URL。`evaluation.human` 和 `evaluation.judge` 分别增加本人及独立评审门槛。

`GET R` 为对比任务返回 `comparison=true`，等待时提供 `wait_reason`。显式恢复规划停滞的运行将使用新的请求键，续额或租约重领保留原有去重逻辑。格式修正最多尝试三次。

### 活动分页

- `GET /conversations/{id}/activities?before=0&limit=50`：当请求携带 `before` 参数时返回 `{ "items": [...], "has_more": bool }`，`items` 按 `id` 升序返回游标之前的最近一页记录（`before=0` 表示从最新一条开始），`limit` 默认 50、上限 200，自动排除 `model` 与 `usage` 活动。未携带 `before` 时保留原有的 `?after=` 增量返回行为。
- `GET /explorations/{id}/activities?before=0&limit=50&session=all|mainagent|planner|<intent>&q=`：携带 `before` 时按 `session` 过滤（`mainagent`、`planner` 与指定 `<intent>` 额外排除 `usage`；所有视图均排除 `model`），支持可选 `q` 对 `summary`、`detail` 和 `tool` 做大小写不敏感匹配，按 `id` 升序返回 `{ "items": [...], "has_more": bool }`。未携带 `before` 时保留原有的 `?after=` 全量增量接口行为。
- `GET /explorations/{id}/activity-summary`：返回任务活动聚合快照 `{ "last_id": int64, "tokens": int64, "models": { "<session>": { "id": int64, "model": string } }, "approvals": { "<request_id>": "<session>" } }`，用于初始化页签的 Token 统计、会话模型标识与待审批关联，而无需回放完整历史活动流。
- SSE 订阅 `GET /conversations/{id}/events?after=<id>` 与 `GET /explorations/{id}/events?after=<id>` 支持通过 `?after=` 游标只推送分页快照之后的新增实时事件。

## 主要接口目录

| 分类 | 方法与路径 | 关键输入及输出 |
|---|---|---|
| 认证与会话 | POST `/setup`、`/sessions`，DELETE `/sessions/current` | 仅未初始化时可首次设立账户，登录建立会话，退出撤销会话（含按 IP 限流） |
| 领域管理 | GET/POST `/projects`，GET/PATCH/DELETE `P` | 创建时提交 `name`。PATCH 携带 If-Match，可独立更新名称和布尔字段 `mcp_visible`。返回领域与修订号 |
| 任务与修订 | POST/GET `P/tasks`，GET/PATCH `P/tasks/{id}` | 目标、约束、输入和标准。PATCH 新建任务修订 |
| 模型与对话 | GET/POST `/models`、`P/conversations`，POST `P/conversations/{id}/messages` | 配置模型引用、建立基础会话、发送文本或附件 |
| 上传与运行 | POST `P/uploads`，POST/GET `P/tasks/{id}/runs` | 上传原始 `application/octet-stream` 请求体（上限 64 MiB），启动运行固定修订与输入 |
| 运行查询与控制 | GET `R`、`R/plan`、`R/activities`、`R/events`，POST `R/controls`、`R/hints` | 状态、代次、修订、SSE 事件；pause/resume/cancel 或追加用户输入 |
| 成果与验收 | GET `R/artifacts`、`P/artifacts/{id}/versions/{version}/content`、`R/evaluations` | 成果清单、受控下载、摘要和验收明细 |
| 凭据与归档 | POST/GET `P/credentials`，PUT/DELETE `P/credentials/{credential}`、`…/permanent`，GET `P/export[/archive]` | 凭据轮换、撤销与彻底删除（保留脱敏指纹）；导出脱敏或加密摘要 |
| 控制策略与检查点 | GET/PUT `P/control-policy`，GET/POST `R/checkpoints`，POST `…/replay` | 暂停/继续/取消策略；按运行修订捕获与重跑检查点 |
| 资料索引与记忆 | GET `P/index`，POST `P/index/documents`、`P/index/search`，GET/PATCH `P/memories/{id}` | 脱敏向量检索、记忆修订、作用域检索与知识图谱查询 |
| 技能管理 | POST/GET `/skills`，POST `/skills/inline`，GET/PUT `/skills/{skill}/content`，POST `/skills/{skill}/review`，DELETE `/skills/{skill}`，GET/PUT `/role-models/{role}/skills`、`P/chat-agents/{agent}/skills` | 全局技能导入、在线编辑、审核、调用统计、包下载与角色/Agent 授权 |
| 角色工具 | GET/PUT `/api/v1/role-models/{role}/tools`、`P/session-tools?agent=…` | 配置内置角色全局工具或领域自定义 Agent 工具授权 |
| 角色模型 | GET/PATCH `/api/v1/role-models` | 读取或保存角色模型。记忆管理助手和研究规划助手另含 `thinking_disabled`，默认 true。记忆草稿失败返回 502 `knowledge_draft_failed`，并附脱敏 `reason`。 |
| 定时与 Webhook | GET/POST `P/objectives`，GET/PATCH `P/objectives/{objective}`，POST `P/events`、`POST /webhooks/projects/{project}` | 定时或事件触发目标，按领域 Bearer 令牌接入外部 Webhook |
| 证据、分叉与收件箱 | GET/POST `R/reviews`、`R/forks`、`R/takeover`，GET `R/graph`、`R/timeline`，GET `/inbox` | 独立证据评审、分叉重跑、人工接管与站内收件箱 |

## 最短可执行交互示例

前置为已认证用户在项目 `41` 上传两个文件并取得版本 `81` 和 `82`。以下 JSON 用作契约测试样例。

```http
POST /api/v1/projects/41/tasks
Content-Type: application/json
Idempotency-Key: merge-001

{
  "goal": "按订单号合并两份记录并单列金额冲突",
  "input_versions": ["81", "82"],
  "constraints": ["只读输入", "相同记录去重", "冲突订单从合并结果排除"],
  "outputs": ["merged.csv", "conflicts.csv"],
  "criteria": [
    {"key":"files","kind":"assertion","validator":"files.readable","required":true},
    {"key":"coverage","kind":"assertion","validator":"orders.reconcile","required":true}
  ]
}
```

`orders.reconcile` 属于验收样例的独立验证器。新建返回 `{"id":"61","revision":1,"state":"draft"}`。随后 `POST /api/v1/projects/41/tasks/61/runs` 使用另一个键 `run-001` 和 `{"task_revision":1,"mode":"execute"}`，返回 `{"id":"91","state":"queued","revision":1,"last_seq":1}`。重复发送得到同一 Run。查看 `GET /api/v1/projects/41/runs/91` 得到最新 ETag。

```http
POST /api/v1/projects/41/runs/91/controls
If-Match: "7"
Idempotency-Key: pause-001
Content-Type: application/json

{"action":"pause","reason":"用户检查输入"}
```

返回 202 后页面显示正在暂停，直至收到状态事件。旧修订发起新控制返回 412，客户端重新读取状态并提示用户。相同幂等请求先验身份与匹配摘要，再返回已处理结果。


## 文件运行实现

任务可携带显式 `steps`，也可由配置好的模型提出计划。每步使用稳定的 `key`、`operation`、`outputs`，可选 `inputs`、`after`，以及相应操作必需的 `text` 或 `column`。引用使用 `input:<版本 ID>` 和 `artifact:<文件名>`。服务检查作用域、输出冲突与依赖环。

- `GET /api/v1/models` 返回当前规划模型及可用状态。
- 登录后 `GET /api/v1/settings` 返回实例配置修订号 `revision`、分组字段 `fields` 和按实际回退顺序排列的 `models`。每个模型状态包含动态 `id`、`primary` 和 `excluded`。密钥、代理、连接串只返回设置状态和来源。非空环境覆盖字段锁定。
- `GET /api/v1/llm/retry-policy` 只读，返回重试次数与等待序列、熔断阈值与冷却序列、连接测试和非流式规划时限、Planner 巡检间隔。时间单位为毫秒。模型配置不接受 `retry` 覆盖。
- `PATCH /api/v1/settings` 提交 `{"revision":0,"changes":{"AEGISS_EMBEDDING_DIMENSIONS":"512"}}`。模型列表、主模型、回退顺序和排除名单分别通过 `AEGISS_LLM_MODEL_LIST`、`AEGISS_LLM_PRIMARY`、`AEGISS_LLM_FALLBACK_ORDER`、`AEGISS_LLM_EXCLUDED` 修改。只传要修改的字段，空字符串清除 Web 值。成功返回新快照，过期修订返回 409，校验失败返回 422。
- `GET /api/v1/settings` 的 `webhooks` 按领域 ID 返回 `set` 和 `locked`，未列出的领域默认未启用。
- 单独 `PATCH /api/v1/settings`，请求体为 `{"revision":1,"webhook":{"project_id":"7","token":"<新随机令牌>"}}`。撤销时以 `"revoke":true` 代替 `token`。令牌长度为 32–8192 字节，不能与在用令牌重复。重复令牌、部署锁定和目标领域不可用分别返回 422 及 `webhook_token_reused`、`webhook_locked`、`webhook_project_unavailable`。接收地址 `POST /api/v1/webhooks/projects/{project}` 仅接受对应领域的 Bearer 令牌。
- `POST /api/v1/settings/test` 使用相同的草稿格式，附加 `model` 字段选择快照中的模型 ID。新增模型草稿需同时提交 `AEGISS_LLM_MODEL_LIST`。使用指定模型发送一次测试请求，成功返回 204，不保存草稿。
- 模型调用失败或未返回正文时，测试接口返回 502，例 `{"code":"model_test_failed","reason":"http","message":"HTTP 404 Not Found"}`。其中 404 是模型服务的状态码。网络、协议及空回复等错误按 `reason` 分类。响应不包含上游原始报文、密钥或代理地址。
- `POST P/planner/preview` 返回固定了能力版本及摘要的步骤，保持现有运行状态。可以把返回的计划保存到任务修订，再提交运行。传入未知版本或错误摘要时返回 422。
- `GET R/plan` 和 `GET R/artifacts` 返回步骤与已登记产物。下载路径为 `GET R/artifacts/{name}`，响应 ETag 为文件 SHA-256。

所有领域共用 `POST /api/v1/mcp`。通过读取令牌可调用 `get_run`、`list_plan`、`list_artifacts`。另行配置写入令牌后可调用 `control_run`。控制参数含 `run_id`、`revision`、`key` 和 `action`，沿用 REST 的事务与状态冲突检查。

### 分层任务与长期目标

任务定义可提供 `planner_role`、`context_entities` 和 `delegations`。子目标包含 `key`、`goal`、`outputs`，可指定 `role`、`input_versions`、`steps` 或 `children`。预览为只读。运行时，子会话只能提交提案。根 Planner 统一核对任务范围、输出归属、依赖及能力契约后提交计划。项目证据使用固定实体版本 ID。模型用量和定向消息分别保存在各自的 Run 中。

创建目标时提供 `task_id`、`task_revision`、`name` 及 `kind`。定时目标提供 `schedule.timezone`、`schedule.at`，可选 `weekdays`、`window_minutes` 和 `misfire`。事件目标提供 `event_kind` 与 `event_source`，可选同样的时间窗口。事件提交使用 `kind`、`source`、`event_id` 和 `version`。Webhook 的 `kind` 可省略。运行完成自动生成 `upstream` 事件，来源为 `task:<任务 ID>`。

### 验收、分叉与收件箱

任务可用 `evaluation.judge` 启用 Planner 证据评审。检查通过后自动完成。检查失败且无法自动返工时进入 awaiting_input，可提交 reject 或 rework，携带当前 If-Match、evidence_sha256、note 和幂等键。禁止手工将未通过的交付标为成功。

直接分叉保留原 Run 和检查点。子 Run 引用通过核对的旧成果，继续剩余文件步骤。检查点后的外部尝试或未确认外部回执会阻止可能重放的分叉。手工接管以前置授权暂停为准，租约绑定登录会话。自动恢复和其他会话输入在租约内拒绝。交还后通过现有运行控制恢复。

收件箱按运行事件生成记录。查询时可用 `unread=1` 筛选未读项。重复标记已读会保留首次阅读时间。

## 事件协议

```text
id: 91:8
event: run.state_changed
data: {"v":1,"event_id":"501","project_id":"41","run_id":"91","seq":8,"revision":8,"at":"2026-12-13T09:10:00+08:00","payload":{"state":"paused","reason":"manual"}}

```

事件类别覆盖计划、领取、进度、工具回执、记忆、成果、评测、终态及能力撤回。事件正文只携带摘要和受控详情引用。`event_id` 用于消费去重，`seq` 在单 Run 内有序，`revision` 用于状态并发控制。

先读取快照及水位，再以 `Last-Event-ID` 或 `after` 订阅。服务端建立订阅并补读数据库中水位后的记录，合并去重后进入实时模式。断流或跳号时重新补读。已超过保留期返回 410 和新的快照入口。订阅、补读和下载均重验作用域，撤权后关闭连接。前端按序号合并，心跳不写业务事件。

## MCP

控制台使用 `/api/v1/mcp-servers` 管理全局服务。GET 列表，POST 新建。对 `/{id}` 使用 PUT 更新、PATCH 提交 `{"enabled":false}` 停用、DELETE 删除。POST `/test` 或 `/{id}/test` 测试配置，POST `/{id}/discover` 更新工具缓存。实例启动、保存或启用连接时，已启用且缓存为空的服务会自动探测。列表的 `discovery` 字段可显示 `pending`、`failed` 或 `empty`。成功后读取 `tools`。服务配置不接受 `project_id` 或 `visible_agents`。GET `/api/v1/mcp-calls` 返回最近 100 条调用记录。

创建和更新 MCP 服务可指定 `project_ids` 数字数组。传入 `[]` 允许所有领域及全局对话，更新时省略则保留原范围。限定领域后可设置 `save_snapshots: true`。仅绑定一个领域的 HTTPS 连接可指定 `bearer_id` 和 `bearer_version` 引用 `http.bearer` 凭据。保留地址且替换凭据时需同时提交完整 `headers`。凭据引用和手填 Authorization 互斥。

为内置角色使用 `/api/v1/role-models/{role}/mcp`，自定义 Agent 使用 `P/chat-agents/{agent}/mcp`。GET 返回 `revision` 和 `items`，每项包含服务标识、名称、传输方式、启用状态、工具清单、`bound` 和 `allowed`，不含凭据。PUT 携带 `If-Match` 和完整授权列表，如 `{"services":[{"id":1},{"id":2,"tools":["mcp__docs__read"]}]}`。省略 `tools` 或传入 `null` 授权整个服务，指定工具时须传入非空名单。`{"services":[]}` 撤销该 Agent 的全部 MCP 授权。

新领域默认关闭对外 MCP 访问。关闭时，所有令牌都无法列出该领域或通过 ID 调用其工具，文件工作流和 ReAct 任务均受此限制。该设置不影响领域内 Agent 调用已授权的 MCP 服务。

对外服务只提供一个实例级入口 `POST /api/v1/mcp`。全局服务令牌和未限定领域的 API 令牌可先调用 `list_projects` 查询领域。调用其他工具时须传入字符串形式的 `project_id`，例如 `{"name":"list_tasks","arguments":{"project_id":"2"}}`。限定领域的 API 令牌只能列出和访问授权领域，可省略该参数。服务端按令牌权限返回工具清单，每次请求重新验证令牌。

`list_tasks` 返回工作台的 ReAct 任务，`list_project_tasks` 返回内置文件工作流任务；两类任务编号相互独立。

| 令牌权限 | ReAct 工作台 | 文件工作流 |
| --- | --- | --- |
| `read` | `list_tasks`、`get_task`、`get_task_graph` | `list_project_tasks`、`get_run`、`list_plan`、`list_artifacts`、`read_artifact` |
| `run_create` | `spawn_task` | `create_task`、`start_run` |
| `run_control` | `pause_task`、`resume_task`、`cancel_task`、`add_task_hint` | `control_run` |

各权限均可使用 `list_projects` 和只读工具。`write` 包含全部权限。暂停、恢复和取消还需符合领域控制策略。

例如向 `tools/call` 传入 `{"name":"spawn_task","arguments":{"project_id":"2","goal":"汇总本周资料","auto_start":false}}` 可创建暂停的任务。省略 `auto_start` 则立即启动。还可指定 `description`、`max_workers` 和未来的秒级时间戳 `deadline_unix`。查询和控制时使用返回的整数 `task_id`。运行中的任务可通过 `add_task_hint` 的 `summary` 向规划者补充提示。文件工作流 `start_run` 继续使用字符串形式的 `task_id`。

操作结果未知时查询原操作状态，禁止客户端用新键自动再次提交。

[返回总览](00-Overview.md) · [文档索引](../README.md)
