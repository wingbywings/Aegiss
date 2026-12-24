---
name: polymarket
description: Research Polymarket prediction markets, inspect EOA portfolio/orders/P&L, and execute EOA self-custodied trades on Polygon via three layered native tools (polymarket_market, polymarket_portfolio, polymarket_trade).
when_to_use: Use whenever the task involves Polymarket prediction markets, odds/probability research, event/market lookup, order book depth, price history, checking EOA wallet positions/open orders/trades, order previews, approvals, pUSD wrap/unwrap, placing/canceling orders, split/merge, or redeeming resolved positions (Polymarket、预测市场、赔率、概率、盘口、持仓、挂单、下单、撤单、pUSD、split、merge、redeem、赎回).
---

# Polymarket (Aegiss 分层原生工具版)

本技能为 Agent 提供 **3 个分层授权的原生工具**。每个 Agent 只能调用其「工具配置」中已勾选的工具；若某个工具不在当前会话的工具列表中，应如实说明权限受限，切勿绕过或自行拼装交易脚本。

## 三层工具职责

1. **`polymarket_market`（公开行情与市场研究，只读，零私钥接触）**
   - 动作：`search_markets`、`get_event`、`get_market`、`get_orderbook`、`get_midpoint_spread`、`get_price_history`、`get_public_positions`。
   - 关联 `polymarket` 技能后默认启用，无需启动交易沙箱容器，不接触 `.bgwkey` 钱包。
2. **`polymarket_portfolio`（账户持仓与订单预览，只读，需显式勾选）**
   - 动作：`list_wallets`、`wallet_status`、`get_my_positions`、`list_open_orders`、`list_trades`、`preview_order`。
   - 默认关闭，需在 Agent 工具配置中显式勾选。只读查询账户余额（POL / USDC.e / pUSD）、持仓、挂单、成交与下单预览。
3. **`polymarket_trade`（下单交易与链上操作，写操作，需显式勾选 + 人工审批）**
   - 动作：`setup_approvals`、`wrap_pusd`、`unwrap_pusd`、`place_limit_order`、`place_market_order`、`cancel_order`、`cancel_all_orders`、`split`、`merge`、`redeem`。
   - 默认关闭，需在 Agent 工具配置中显式勾选。所有写操作均默认触发用户审批确认，并全量写入分片审计日志。

## 关键约束（必须严格遵守）

1. **禁止直接接触私钥或助记词**
   - 严禁使用 `Read`、`cat`、`xxd`、`strings`、`node`、`python3` 等任何方式直接读取、解码或打印 `.bgwkey` 文件原文。
   - 所有账户签名与链上操作必须通过 `polymarket_portfolio` / `polymarket_trade` 原生工具执行（内存解密 EOA 私钥，零落盘）。
2. **标准研究 → 预览 → 交易工作流**
   - **第一步（研究）**：使用 `polymarket_market` 核实事件规则、结算条件、Token ID、买一/卖一盘口深度与点差。
   - **第二步（预览）**：若已启用 `polymarket_portfolio`，先调用 `wallet_status` 检查 Polygon 钱包 `POL`（Gas）与 `USDC.e` / `pUSD` 余额，再调用 `preview_order` 确认预期成交价、数量、滑点与费用。
   - **第三步（执行）**：仅在明确获得任务要求且完成研究与预览后，才调用 `polymarket_trade` 提交操作，并向用户清晰报告订单号或交易哈希。
3. **EOA 自托管模式（Polygon Mainnet）**
   - 本技能首版采用 EOA 自托管签名模式（`signature_type = 0`），直接复用领域成果库 `/library/latest/*.bgwkey`（或工作区 `.bgwkey`）中的 EVM 钱包。
   - 发起链上写操作前需确保钱包内持有少量 **`POL`** 作为 Polygon Gas，以及用于结算的 **`USDC.e` / `pUSD`**。
4. **全量审计**
   - `polymarket_portfolio` 与 `polymarket_trade` 的每次调用都会自动以脱敏形式记录至领域分片审计日志（Web 端「成果库 → 钱包操作审计日志」，动作前缀 `pm_`）。
5. **自定义 RPC 覆写**
   - 默认使用 `POLYMARKET_RPC_URL`，其次 `WDK_RPC_POLYGON`，默认回退公共 Polygon RPC（`https://polygon-bor-rpc.publicnode.com`）。
