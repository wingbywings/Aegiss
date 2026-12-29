---
name: polymarket
description: Research Polymarket prediction markets, inspect Deposit Wallet (POLY_1271) or EOA portfolio/orders/P&L, and execute trades on Polygon via three layered native tools (polymarket_market, polymarket_portfolio, polymarket_trade).
when_to_use: Use whenever the task involves Polymarket prediction markets, odds/probability research, event/market lookup, order book depth, price history, checking Deposit Wallet or EOA positions/open orders/trades, order previews, approvals, funding/withdrawing Deposit Wallet, pUSD wrap/unwrap, placing/canceling orders, split/merge, or redeeming resolved positions (Polymarket、预测市场、赔率、概率、盘口、持仓、挂单、下单、撤单、pUSD、Deposit Wallet、split、merge、redeem、赎回).
---

# Polymarket (Aegiss 分层原生工具版)

本技能为 Agent 提供 **3 个分层授权的原生工具**。每个 Agent 只能调用其「工具配置」中已勾选的工具；若某个工具不在当前会话的工具列表中，应如实说明权限受限，切勿绕过或自行拼装交易脚本。

## 三层工具职责

1. **`polymarket_market`（公开行情与市场研究，只读，零私钥接触）**
   - 动作：`search_markets`、`get_event`、`get_market`、`get_orderbook`、`get_midpoint_spread`、`get_price_history`、`get_public_positions`。
   - 关联 `polymarket` 技能后默认启用，无需启动交易沙箱容器，不接触 `.bgwkey` 钱包。
2. **`polymarket_portfolio`（账户持仓与订单预览，只读，需显式勾选）**
   - 动作：`list_wallets`、`wallet_status`、`approvals_status`、`get_my_positions`、`list_open_orders`、`list_trades`、`preview_order`。
   - 默认关闭，需在 Agent 工具配置中显式勾选。只读查询账户余额（EOA `POL` 与 Deposit Wallet / EOA 的 `USDC.e` / `pUSD`）、17 项官方交易授权状态（`approvals_status`，对齐 `@polymarket/client` 官方 V2 + Legacy 授权矩阵，不再检查不存在的 `ConditionalTokens → ExchangeV3`，含 `maxUint256` 校验、`all_approved` / `v2_core_approved` 与 `missing_ids` 清单）、持仓、挂单、成交与下单预览。
3. **`polymarket_trade`（下单交易与链上操作，写操作，需显式勾选 + 默认人工审批）**
   - 动作：`setup_approvals`、`fund_deposit_wallet`、`withdraw_deposit_wallet`、`wrap_pusd`、`unwrap_pusd`、`place_limit_order`、`place_market_order`、`cancel_order`、`cancel_all_orders`、`split`、`merge`、`redeem`。
   - 默认关闭，需在 Agent 工具配置中显式勾选。所有写操作均默认触发用户审批确认，并全量写入分片审计日志。

## 关键约束（必须严格遵守）

1. **禁止直接接触私钥或助记词**
   - 严禁使用 `Read`、`cat`、`xxd`、`strings`、`node`、`python3` 等任何方式直接读取、解码或打印 `.bgwkey` 文件原文。
   - 所有账户签名与链上操作必须通过 `polymarket_portfolio` / `polymarket_trade` 原生工具执行（内存解密私钥，零落盘）。
2. **默认 Deposit Wallet Flow（`POLY_1271`，`signature_type = 3`）**
   - 新版 Polymarket CLOB V2 已要求账户通过智能合约 **Deposit Wallet**（`signature_type = 3`）下单，拒绝裸 EOA 地址作为 `maker`。
   - 本工具默认运行于 `wallet_mode="deposit_wallet"`（可显式传 `wallet_mode="eoa"` 或设 `POLYMARKET_WALLET_MODE=eoa` 回退旧版 EOA 模式）：
     - `wallet_status` / `approvals_status` / `preview_order` 会同时返回 `eoa_address`、`deposit_wallet_address`、`deposit_wallet_deployed`、`relayer_configured` 与两侧 `pUSD` 余额（`eoa_pusd_balance` / `pusd_balance`）。
     - **Relayer API Key 配置**：首次部署 Deposit Wallet、免 Gas 批量授权（`setup_approvals`）及提现回 EOA（`withdraw_deposit_wallet`）需要 Polymarket Relayer API Key，请在「系统设置 → 领域凭据」中添加用途为 `polymarket.relayer_api_key` 的凭据（或设置环境变量 `POLYMARKET_RELAYER_API_KEY` / 可选 `POLYMARKET_RELAYER_API_KEY_ADDRESS`）；凭据仅通过 stdin 注入隔离签名容器并严格脱敏。
     - **资金迁入与迁出**：
       - `fund_deposit_wallet`：将本人 EOA 上的 `pUSD`（默认）/ `USDC.e` / `USDC` 转入本人 Deposit Wallet（支持 `amount: "max"`，使用 EOA 的 `POL` 支付 Gas；禁止覆盖为第三方收款地址）。
       - `withdraw_deposit_wallet`：将本人 Deposit Wallet 上的抵押品免 Gas 提现回本人 EOA（支持 `amount: "max"`，需配置 Relayer API Key；禁止覆盖为第三方收款地址）。
     - **代理地区提醒**：请确认沙箱出站代理出口不在美国等 Polymarket 受限地区，避免触发地理限制（`close-only mode` / 拒单）。
3. **标准研究 → 预览 → 交易工作流**
   - **第一步（研究）**：使用 `polymarket_market` 核实事件规则、结算条件、Token ID、买一/卖一盘口深度与点差。
   - **第二步（预览）**：若已启用 `polymarket_portfolio`，先调用 `wallet_status` 与 `approvals_status` 检查 `deposit_wallet_deployed`、`relayer_configured`、EOA `POL` Gas、Deposit Wallet / EOA 的 `pUSD` 余额与 17 项官方授权状态（`all_approved` / `v2_core_approved` / `missing_ids`），再调用 `preview_order` 确认预期成交价、数量、滑点、费用、`pusd_balance` / `sufficient_balance` 与 `v2_core_approved`。
   - **第三步（执行）**：按需先 `fund_deposit_wallet` 将资金迁入 Deposit Wallet，再调用 `setup_approvals` 部署并完成授权（`deposit_wallet` 模式走 SDK `setupTradingApprovals` 免 Gas 批量授权；`eoa` 模式支持 `scope`=`all`/`v2_minimal`/`neg_risk` 与 `include_neg_risk_adapter` 并消耗 EOA `POL`；若复查仍有官方授权项缺失会返回显式 `approval_warning`），完成后再下单并报告订单号或交易哈希（链上写操作超时为 180s）。
4. **全量审计**
   - `polymarket_portfolio` 与 `polymarket_trade` 的每次调用都会自动以脱敏形式记录至领域分片审计日志（Web 端「成果库 → 钱包操作审计日志」，动作前缀 `pm_`）。
5. **自定义 RPC 覆写**
   - 默认使用 `POLYMARKET_RPC_URL`，其次 `WDK_RPC_POLYGON`，默认回退公共 Polygon RPC（`https://polygon-bor-rpc.publicnode.com`）。

## 下单预览与深度

- **CLOB 订单簿排序提示**：`polymarket_market.get_orderbook` 返回的原始 CLOB `/book` 数据中 `asks` 默认为降序、`bids` 默认为升序；取最优买一/卖一或计算 VWAP 前必须显式按价格排序（卖单升序、买单降序）。
- 市价 BUY 使用 `amount`（美元），SELL 使用 `shares` 或 `size`（份数）。限价单使用 `price` 和 `size`（BUY 也兼容 `shares`）。市价买卖可分别指定 `max_price`、`min_price`。
- 核对 `vwap`、`worst_price`、`fillable_shares`、`sufficient_depth`、`pusd_balance`、`eoa_pusd_balance`、`sufficient_balance`、`deposit_wallet_deployed` 与 `v2_core_approved`。深度不足时估算仅覆盖可成交部分。逐档估算的 `estimated_taker_fee_usd` 为 null 表示费率未知，不能当作零。
- `preview_order` 通过 `@polymarket/client/actions` 的 `fetchMarketInfo` 获取费率（失败时优雅降级为 `null`），且 Docker 沙箱非零退出时会透传脱敏后的结构化 JSON 错误详情。
- 结果过大时按实际返回条数推进 `offset`。交易超时后先核对挂单与成交记录，再决定是否重试。

Turbo 仅在当前任务明确授权范围内免逐笔审批，撤权后停止执行并重新确认。

多个钱包时必须显式指定 `wallet_alias`。持仓、挂单和成交分页须同时将 `next_cursor` 和 `next_page_offset` 传入下一次的 `cursor` 和 `page_offset`，直到 `has_more=false`。若 `limit_reached=true`，说明查询达到平台深度上限。
