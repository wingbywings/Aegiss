# Aegiss 文档索引

本目录包含面向初次公开发布的**用户与运维指南**及**系统架构与设计说明**。

## 一、用户与运维指南

- [V3 · 分阶段升级与验收](Aegiss/V3.md) · Git 成果库、统一任务、事件监控、模拟与一次性执行授权
- [11 · ReAct 工作台指南](Aegiss/11-WebUI.md)：任务探索、独立对话、领域资料、成果库、知识图谱、技能/MCP 与系统配置操作说明
- [15 · 部署、配置、备份与恢复](Aegiss/15-Deployment.md)：原生部署、Docker Compose、沙箱隔离、Playwright CLI、密钥加密与 `aegiss-recovery` 灾备恢复演练
- [单领域导出与导入](Aegiss/Domain-Transfer-Plan.md) · 必要文件、保留标记、加密迁移与跨实例复用
- [08 · 权限、凭据与项目隔离](Aegiss/08-PermissionsAndIsolation.md)：全局工具审批规则、Jev 模型复核与策略模拟、凭据存储与域隔离机制
- [10 · API、事件与 MCP 契约](Aegiss/10-APIDesign.md)：REST/SSE 接口、Webhook、API 令牌作用域与对外 MCP 工具契约

## 二、系统架构与设计说明

- [00 · 系统架构总览](Aegiss/00-Overview.md)
- [02 · 系统架构与运行边界](Aegiss/02-SystemArchitecture.md)
- [03 · Agent 运行、协作与长期调度](Aegiss/03-AgentRuntime.md)
- [04 · 双图、项目记忆与上下文](Aegiss/04-GraphAndMemory.md)
- [05 · 执行器、资源与工作区](Aegiss/05-ExecutionAndRunner.md)
- [06 · 统一能力注册中心](Aegiss/06-CapabilitySystem.md)
- [07 · 验收与能力隔离](Aegiss/07-EvaluationAndEvolution.md)
- [09 · 数据库设计与迁移协议](Aegiss/09-DatabaseDesign.md)

## 三、开发规划

- [12 · 开发路线图建议](Aegiss/12-Roadmap.md) · 任务验收、跨期成果复用、自动运行的开发顺序与验收用例
