# 02 · 系统架构与运行边界

第一部署单元为 Go 模块化单体，静态导出 Next.js 页面并嵌入服务。PostgreSQL 承担事务、队列和事件存储，文件系统保存版本化大对象。执行器通过同一契约接入。单机阶段由进程内服务调用，独立 Runner 只获得限定操作。沿用 Norma 的会话、工具调用和模型接口，在适配层处理角色、上下文和授权。

```mermaid
flowchart TB
  Web[工作台与对话] --> API[REST 与 SSE]
  MCP[外部 MCP 客户端] --> Use[应用服务]
  API --> Use
  Use --> Project[项目与资源]
  Use --> Run[运行服务]
  Obj[目标控制器] --> Run
  Run --> Plan[Planner]
  Plan --> Queue[持久待办与 Frontier]
  Queue --> Worker[Worker]
  Worker --> Policy[能力解析与操作授权]
  Policy --> Exec[内置执行 / 任务沙箱]
  Exec --> Result[结果与不可变成果]
  Result --> Check[断言 / Judge / 人工]
  Check --> Run
  Run --> Out[事务事件]
  Out --> Inbox[项目收件箱]
  Out --> API
  Out --> Obj
  Out --> Learn[项目记忆与候选评测]
```

## 数据所有权

| 所有者 | 独占写入责任 | 对外契约 |
|---|---|---|
| Project / Resource | 项目归属、根路径、资源批准范围 | ResolveScope、SnapshotResource |
| Objective / Automation | 长期目标、时隙、触发去重、下次唤醒 | DispatchTrigger、SuspendObjective |
| Execution | 任务修订、Run 状态与版本、队列、租约、终态 | StartRun、ApplyControl、Claim、CommitResult、Finalize |
| Planner / Graph | 规划提案、待办依赖和来源关系 | ReadOverview、SubmitPlan、AppendObservation |
| Capability / Policy | 可见版本、动作授权、审批和凭据租用 | Resolve、Authorize、IssueGrant |
| Runner / Artifact | 实际执行、回执、快照、内容摘要 | Execute、Inspect、Cancel、Publish |
| Evaluation / Experiment | 评测证据、基线和候选对照 | Evaluate、Compare、Recommend |
| Memory / Evolution | 记忆修订、候选提升、撤回 | Retrieve、Qualify、Promote、Revoke |

应用层只通过用例调用这些模块。HTTP、MCP、远程消息和 Agent 工具共用同一用例及授权检查。模块调用所需接口由消费方定义，`db` 提供 PostgreSQL 实现，`server` 负责装配。Go 包不依赖 HTTP DTO，数据库事务内禁止等待模型、文件传输或远端响应。

## 一条任务的实际路径

以“合并两份订单并列出冲突”为例。

1. 用户上传两份文件。系统将上传对象绑定到项目，生成摘要。任务修订保存编号列、冲突规则、两个预期成果和验收断言。
2. 新运行固定任务修订、输入和模型配置，写入第一条事件。Planner 产生两个并行读取步骤和一个依赖两者的合并步骤。
3. Worker 在独立目录处理输入，提交结构化统计和输出版本。合并步骤只读取两个已提交版本。重试失败的读步骤不影响另一个步骤。
4. 验证服务从原始输入重新计算记录去向和冲突键。缺行时回传差异。条件全部满足时，运行服务在事务内核对状态、版本、未决操作及必需验收项，写入终态和交付清单。
5. 浏览器通过事件刷新，历史运行保留当时采用的口径。用户改变冲突规则后创建新修订和新 Run，两份交付可比较。

## 状态与控制

`Objective` 可处于监控、暂停、关闭。`Task` 是可修订的需求，拥有草稿、有效、归档状态。列表按最近 Run 投影执行态，同时展示活跃分支数。任务草稿对应界面 `draft`。以下为 Run 的持久状态。

| 当前状态 | 进入条件 | 允许的后续动作 |
|---|---|---|
| queued | 创建、恢复或获得重试资格 | 公平准入后 planning，或暂停、取消 |
| planning | 计划生成、补充或修订 | 有就绪工作进入 running，有待核对成果进入 evaluating，缺条件进入等待 |
| running | 正在执行计划 | 继续规划、验收、等待或暂停 |
| waiting | 已登记外部事件或定时条件 | 唯一匹配信号使其重新排队 |
| awaiting_input / awaiting_approval | 缺用户资料、人工验收或操作授权 | 有效回复后排队，拒绝后重新规划或终止 |
| evaluating | 候选清单冻结 | 通过后 completed，失败回 planning，不确定则等待或受限返工 |
| blocked | 结果未知、缺资源或停滞 | 经核对或修复后恢复，允许显式结束 |
| paused | 手动暂停或硬预算耗尽 | 明确恢复且满足准入条件后 queued |
| completed / partial / failed / cancelled | 通过 / 明确交付部分结果 / 失败 / 取消 | 终态不可改写，继续工作新建 Run |

活跃态均可发起暂停或取消。设置 `desired_state` 和递增 `generation` 先禁止新派发，再通知执行器，收集已发生操作的回执，收尾阶段显示“正在暂停/取消”。迟到的写入只能补充回执，不能推进计划或覆盖终态。无法确认的操作有独立待核对记录，恢复或分叉时关联检查。终态提交以版本比较和行锁串行，取消先提交则验收失效。

## 一致性与可用性

- PostgreSQL 为状态事实源。调度写入域记录和 outbox 同事务提交。消费者按事件 ID 去重，SSE 只负责展示。服务启动先恢复待处理操作和队列，再允许派发。
- 文件采用临时写入、内容校验、原子归位、数据库登记。跨磁盘先在目标卷暂存。未登记对象由延迟回收处理，丢失的已登记对象触发完整性告警并阻止验收。
- 多个 Worker 允许并发计算。同一直接写资源由排他租约和版本前置条件保护。不同项目即使路径相同也需要显式授权，写锁使用物理资源标识。
- 数据库不可用时停止新操作，已在途的执行器暂存回执。模型不可用时按许可链切换或等待。执行节点不可用时按动作性质核对。向量服务不可用时退化到关系和全文检索。
- 单机采用中心调度，增加多控制实例前需要单独验证领导权、分布式租约与调度公平性。

[返回总览](00-Overview.md) · [文档索引](../README.md)
