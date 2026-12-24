---
name: kalshi
description: Research Kalshi prediction markets, inspect account balances/positions/orders/fills/settlements and preview orders, and execute approval-gated V2 event-market trades (Demo/Prod) via three layered native Go tools (kalshi_market, kalshi_portfolio, kalshi_trade).
when_to_use: Use whenever the task involves Kalshi prediction markets, event/series/market lookup, orderbook depth and implied spreads, trades, candlesticks, checking Kalshi balances/positions/open orders/fills/settlements, order previews, placing/batching/amending/decreasing/canceling V2 event-market orders, or Demo sandbox trading (Kalshi、预测市场、赔率、盘口、K线、持仓、挂单、下单、改单、减量、撤单、Demo沙箱).
---

# Kalshi (Aegiss 纯 Go 分层原生工具版)

本技能为 Agent 提供 **3 个分层授权的纯 Go 原生工具**（零额外 Docker 沙箱镜像），完全对齐 `polymarket` 技能的三层权限模型。每个 Agent 只能调用其「工具配置」中已勾选的工具；若某个工具不在当前会话的工具列表中，应如实说明权限受限，切勿绕过或自行拼装签名脚本。

## 三层工具职责

1. **`kalshi_market`（公开行情与市场研究，只读，零凭据接触）**
   - 动作：`get_exchange_status`、`list_series`、`get_series`、`list_events`、`get_event`、`search_markets`、`get_market`、`get_orderbook`、`get_trades`、`get_candlesticks`。
   - 支持可选参数 `env`：`"prod"`（默认）或 `"demo"`（沙箱行情）。
   - 关联 `kalshi` 技能后默认启用，无需配置任何 API Key。
   - `get_orderbook` 会自动根据原生 YES/NO Bids 推导隐含 `yes_asks_dollars` / `no_asks_dollars`、最优买/卖一价、中间价与点差（`derived` 字段）。
2. **`kalshi_portfolio`（账户持仓与订单预览，只读，需显式勾选）**
   - 动作：`list_accounts`、`get_balance`、`get_positions`、`list_orders`、`get_order`、`list_fills`、`list_settlements`、`preview_order`。
   - 默认关闭，需在 Agent 工具配置中显式勾选；免人工审批。
   - 使用项目级加密凭证库中的 `kalshi.api_key` 凭据（支持 **Demo** 与 **Prod** 严格隔离）。若项目内配置了多个凭据，调用时**必须显式指定 `account`**。
3. **`kalshi_trade`（预测市场 V2 下单与订单管理，写操作，需显式勾选 + 人工审批）**
   - 动作：`place_order`、`batch_place_orders`、`amend_order`、`decrease_order`、`cancel_order`、`batch_cancel_orders`、`cancel_all_orders`。
   - 默认关闭，需在 Agent 工具配置中显式勾选。**所有写操作均强制触发人工审批确认**（审批弹窗会显著标注 `[KALSHI DEMO]` 或 `[KALSHI PROD]` 环境、Ticker、方向、价格、数量与预估最大成本），并全量写入分片审计日志。
   - 对接 Kalshi 最新 V2 事件市场写接口（`/portfolio/events/orders*`），自动走 Trading Host，不使用已废弃的 v1 `/portfolio/orders` 写接口。

## 关键约束（必须严格遵守）

1. **禁止直接接触或泄露私钥**
   - API Key 与 Ed25519/RSA 私钥仅保存在 Aegiss 项目加密凭证库（Web 端「设置 → 领域凭据」，用途 `kalshi.api_key`）中，仅在 Go 进程内存瞬时解密签名后立即清零，零落盘、不暴露给 Agent 或沙箱。
   - 切勿索要用户将私钥直接粘贴进对话正文。
2. **标准研究 → 预览 → 交易工作流**
   - **第一步（研究）**：使用 `kalshi_market` 核实事件规则、市场 Ticker、订单簿深度与隐含点差。
   - **第二步（查账户与预览）**：调用 `kalshi_portfolio` 的 `list_accounts` 确认目标账户属于 `demo` 还是 `prod`，再调用 `get_balance` 与 `preview_order` 核实预期成交均价、手续费估算、最坏成本与余额是否充足。
   - **第三步（执行）**：仅在明确获得任务要求且完成研究与预览后，才调用 `kalshi_trade` 提交操作，并向用户清晰报告环境（Demo/Prod）、订单号与成交状态。
3. **单账本价格换算**
   - Kalshi V2 下单使用 YES 侧单账本（`side: "bid"` 买 YES，`side: "ask"` 卖 YES/等效买 NO），价格为 `(0, 1)` 定点美元字符串。工具同时支持直观的 `outcome: "yes"|"no"` + `action: "buy"|"sell"` 参数并会自动完成换算（例如 `buy NO @ 0.40` 自动换算为 `side: "ask" @ 0.6000`）。
4. **Demo / Prod 严格隔离**
   - Demo 沙箱凭据与生产实盘凭据互不通用。推荐先在 Demo 账户完成策略与流程验证。
5. **全量审计**
   - `kalshi_portfolio` 与 `kalshi_trade` 的每次调用都会自动以脱敏形式记录至领域分片审计日志（Web 端「成果库 → 钱包操作审计日志」，动作前缀 `kalshi_`）。
6. **可选补充只读源**
   - 如仅需对话式探索官方预测市场/Perps 摘要，用户也可另行在「技能与 MCP → MCP 服务」中添加官方 Hosted MCP（`https://api.elections.kalshi.com/mcp`，Streamable HTTP）；但请注意官方 MCP 不支持下单/撤单。
