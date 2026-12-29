---
name: tether-wdk
description: 通过 WDK 原生工具查询 EVM 链、钱包、余额和报价，按授权转账、兑换、跨链、签名或发送交易。
when_to_use: 涉及 Ethereum、Base、Arbitrum、Optimism、Polygon、BSC 上的 EVM 地址、代币、Velora、USDT0、EIP-191 消息或交易状态时使用。
---

# Tether WDK

使用已启用的原生工具。按操作选择工具，缺少权限时向用户说明所需能力。钱包由用户在钱包管理界面创建或导入。仅使用钱包别名和公开地址。禁止读取、解码、复制、导出或向用户索取密钥、助记词和钱包文件。禁止使用 Bash、临时脚本、其他工具绕过授权。独立 WDK 沙箱缺失时停止。

每个请求传入 `action` 和 `params` 对象。钱包别名放在顶层 `wallet_alias`。所有参数值均为字符串。链名为 `eth`、`base`、`arbitrum`、`optimism`、`polygon`、`bsc`。涉及网络时显式传入 `chain`。金额一律使用最小单位的十进制整数字符串。先核实代币合约及精度。原生币用 `native`。

## wdk_market

- `chains` 返回支持的链。
- `balance` 传 `chain, address` 和可选 `token`。
- `tx-status` 传 `chain, hash`。返回 pending 时继续查同一哈希。
- `call` 传 `chain, to, data`，其中 data 是 0x 开头的十六进制 calldata。

## wdk_portfolio

- 用 `list` 列出公开元数据，然后用 `address` 和 `balance` 核对别名、地址和余额。多个钱包时明确传入别名。
- `quote-transfer` 传 `chain, to, amount`，可选 `token`。
- `quote-swap` 传 `chain, token_in, token_out, amount`，可选 `to, min_out`。报价中的输出以目标代币最小单位计。
- `quote-bridge` 传 `chain, target_chain, token, amount`，可选 `recipient`。仅支持 eth、arbitrum、optimism、polygon 之间不同链的 USDT0 路由。token 为源链 USDT 合约。目标收款人默认本钱包。
- ERC-20 兑换和跨链可能要求已有授权。若未启用 `wdk_wallet` 或未获授权，报价失败时报告原因；若任务明确授权且已启用 `wdk_wallet`，可通过 `wdk_wallet` 的 `send-tx` 提交最小必要授权后重试。

## wdk_trade

先用相同钱包和参数获取报价，核对收款人、链、币种、金额及费用预算。仅在用户授权范围内执行。每笔都显式传钱包别名与 `max_fee_wei`（原生币最小单位）。普通模式需要审批，极速模式仍需有效授权。

- `transfer` 使用 quote-transfer 的参数。
- `swap` 使用 quote-swap 的参数，另需正整数 `min_out`。按用户指定的最低到账量或获准滑点计算，向上取整。缺少约束时向用户确认。
- `bridge` 使用 quote-bridge 的参数，另需 `max_token_fee: "0"`。费用上限须涵盖 gas 和跨链费。兑换与跨链的费用必须严格低于上限。

## wdk_wallet

普通模式下每次操作需要人工审批；Turbo 模式下可在当前任务明确授权范围内自主执行（如 ERC-20 `approve`、合约交互或消息签名），撤权后停止执行并重新确认。明确提供钱包别名。用 `sign-message` 传 `message` 进行 EIP-191 签名，展示完整原文及其用途。用 `send-tx` 传 `chain, to, data, value, max_fee_wei`。提交前解释调用目标、参数、原生币支出与授权影响。

交易广播后记录返回的 tx_hash，用 wdk_market 查询状态。超时或返回不确定时先核实链上状态，禁止盲目重试。跨链源交易确认后还需单独核实目标链到账。
