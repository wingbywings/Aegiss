---
name: bitget-wallet
description: Operate Bitget Wallet via the sandbox bgw-wallet CLI for multi-chain balance/price/K-line queries, token security checks, DEX swap quotes, autonomous swaps and transfers, wallet creation (.bgwkey), and sharded audit log inspection. Requires the wallet sandbox image (aegiss-sandbox-wallet:local).
when_to_use: Use whenever the task involves cryptocurrency wallets, checking ETH/SOL/BNB/Base/Arbitrum/ERC-20/SPL balances, token prices, token security/honeypot checks, DEX swaps, transfers, creating or inspecting .bgwkey domain library wallets, or any on-chain wallet operation (加密货币钱包、查余额、代币价格、安全检测、兑换、转账、创建钱包、链上操作).
---

# Bitget Wallet (Aegiss 钱包沙箱版)

本技能通过沙箱内置的封装命令 `bgw-wallet` 调用 `bitget-wallet-skill`，实现**自主钱包操作、私钥零接触、领域共享持久化与全量分片审计**。

## 关键约束（必须严格遵守）

1. **禁止直接接触私钥或助记词**
   - 严禁使用 `Read`、`cat`、`xxd`、`strings`、`python3` 等任何方式直接读取、解码或打印 `.bgwkey` 文件原文。
   - 严禁调用 `bgw-wallet export-backup`（该子命令仅供宿主机人工离线备份）。
   - 所有签名、转账和查询操作必须通过 `bgw-wallet` CLI 执行。
2. **领域共享钱包路径**
   - 优先使用领域成果库只读挂载的钱包：`/library/latest/*.bgwkey`（`bgw-wallet` 默认自动发现）。
   - 新创建的钱包保存在当前任务工作区：`/workspace/<alias>.bgwkey`。创建后只向用户报告公开的 EVM/Solana 收款地址和文件路径，**提示用户人工确认后在工作区「文件」页发布到领域成果库**以便全领域共享。
3. **交易前必须执行安全检测**
   - 在执行任何 `swap`（买入/卖出）之前，必须先运行 `bgw-wallet security --chain <chain> --contract <token>` 检查蜜罐、买卖税、增发/冻结权限。
   - 若检测到高风险或蜜罐，停止交易并向用户报告原因。
4. **全量操作审计**
   - `bgw-wallet` 每次执行都会自动将脱敏记录写入分片审计日志 `/workspace/.wallet-audit/audit-YYYY-MM-DD-NNN.jsonl`（单分片上限 2 MiB，超限自动切分）。
   - 可在 Web 端「成果库 → 钱包操作审计日志」查看完整记录，或用 `bgw-wallet audit-tail --limit 20` 查看最近记录。
5. **参考文档位置**
   - 上游完整文档与链/参数细则位于沙箱只读目录 `/opt/bitget-wallet-skill/docs/`，按需用 `Read` 或 `Bash` 查阅。

## 常用命令速查

```bash
# 查看可用钱包（自动扫描 /library/latest 与 /workspace）
bgw-wallet list

# 创建全新研究钱包（仅输出公开地址，不输出私钥/助记词）
bgw-wallet init --alias research-wallet --note "on-chain research fund" --out /workspace/research-wallet.bgwkey

# 查看钱包公开收款地址
bgw-wallet address --alias research-wallet

# 只读查询：余额、价格、代币安全审计、报价、订单状态
bgw-wallet balance -- --chain base --address <addr>
bgw-wallet token-price -- --chain sol --contract ""
bgw-wallet security -- --chain base --contract <token_contract>
bgw-wallet quote -- --from-chain base --to-chain base --from-token "" --to-token <token> --amount 0.01 --address <addr>
bgw-wallet order-status -- --order-id <order_id>

# 执行 Swap（自动读取 .bgwkey 并使用一次性 0600 临时私钥文件，用完即焚）
bgw-wallet swap --alias research-wallet -- --from-chain base --to-chain base --from-token "" --to-token <token> --amount 0.01

# 执行转账
bgw-wallet transfer --alias research-wallet -- --chain base --to <recipient> --amount 0.01 --token ""

# 查看最近审计日志
bgw-wallet audit-tail --limit 20
```

## 支持链标识

常见链标识：`eth`、`sol`、`bnb`、`base`、`arbitrum`、`matic`、`morph`、`trx`（原生代币合约地址传空字符串 `""`）。
