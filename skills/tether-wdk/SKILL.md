---
name: tether-wdk
description: Operate self-custodial EVM wallets via the sandbox wdk-wallet CLI powered by Tether WDK SDK (Ethereum, Base, Arbitrum, Optimism, Polygon, BSC). Supports wallet creation (.bgwkey), native & ERC-20 balance queries, quote-first transfers, Velora DEX swaps, USDt0 cross-chain bridges, contract calls, EIP-191 message signing, tx receipt lookup, and sharded audit logs. No API key required. Requires the WDK sandbox image (aegiss-sandbox-wdk:local).
when_to_use: Use whenever the task involves EVM cryptocurrency wallets, checking ETH/BNB/POL/ERC-20 balances, sending transfers, Velora DEX swaps, USDt0 cross-chain bridges, smart contract calls, message signing, creating or inspecting .bgwkey domain library wallets, or on-chain EVM operations (EVM 钱包、Tether WDK、查余额、转账、兑换、Swap、跨链桥、调用合约、消息签名、创建钱包、链上操作).
---

# Tether WDK (Aegiss EVM 钱包沙箱版)

本技能通过沙箱内置的封装命令 `wdk-wallet` 调用 **Tether WDK SDK**（直连标准 JSON-RPC，**免 API Key**、无中心化网关 403 限制），支持 **Ethereum (`eth`) / Base (`base`) / Arbitrum (`arbitrum`) / Optimism (`optimism`) / Polygon (`polygon`) / BNB Smart Chain (`bsc`)**。

## 关键约束（必须严格遵守）

0. **严格优先调用与失败回退策略**
   - 所有涉及 EVM 钱包、查余额、转账、合约调用、Velora Swap、USD₮0 跨链桥、消息签名、`.bgwkey` 或链上操作时，**必须优先使用 `tether-wdk` 技能与 `wdk-wallet` CLI 执行**。
   - **禁止**在未尝试 `wdk-wallet` 前绕过本技能直接写临时脚本、直连 RPC 或改用其他钱包技能。
   - 仅当 `wdk-wallet` 无效、不支持该特定操作或执行返回明确失败时，才允许回退到其他方案/技能，并在回复中说明 `wdk-wallet` 的失败原因。
1. **禁止直接接触助记词或私钥**
   - 严禁使用 `Read`、`cat`、`xxd`、`strings`、`node`、`python3` 等任何方式直接读取、解码或打印 `.bgwkey` 文件原文。
   - 严禁调用 `wdk-wallet export-backup`（该子命令仅供宿主机人工离线备份）。
   - 所有签名、转账、合约调用与查询必须通过 `wdk-wallet` CLI 执行（内存解密签名，不落盘临时私钥文件）。
2. **领域共享钱包路径**
   - 优先使用领域成果库只读挂载的钱包：`/library/latest/*.bgwkey`（`wdk-wallet` 默认自动发现）。
   - 新创建的钱包保存在当前任务工作区：`/workspace/<alias>.bgwkey`。创建后只向用户报告公开的 EVM 收款地址和文件路径，**提示用户人工确认后在工作区「文件」页发布到领域成果库**以便全领域共享。
   - 兼容历史仅含 `evm_private_key` 的 `.bgwkey` 钱包；新创建的钱包均包含标准 12 词 BIP-39 助记词。
3. **先报价/模拟，再执行（Quote First）**
   - 转账前先运行 `wdk-wallet quote-transfer` 查看预估 Gas 与费用；
   - Swap 前先运行 `wdk-wallet quote-swap` 检查预期输出与价格影响；
   - USD₮0 跨链前先运行 `wdk-wallet quote-bridge` 查看跨链手续费与目标链金额。
4. **全量操作审计**
   - `wdk-wallet` 每次执行都会自动将脱敏记录写入分片审计日志 `/workspace/.wallet-audit/audit-YYYY-MM-DD-NNN.jsonl`（单分片上限 2 MiB，超限自动切分）。
   - 可在 Web 端「成果库 → 钱包操作审计日志」查看完整记录，或用 `wdk-wallet audit-tail --limit 20` 查看最近记录。
5. **自定义 RPC 覆写**
   - 默认使用 PublicNode 公共 RPC；如需切换节点，可通过环境变量 `WDK_RPC_ETH`、`WDK_RPC_BASE`、`WDK_RPC_ARBITRUM`、`WDK_RPC_OPTIMISM`、`WDK_RPC_POLYGON`、`WDK_RPC_BSC` 覆盖。

## 常用命令速查

```bash
# 查看可用钱包（自动扫描 /library/latest 与 /workspace）
wdk-wallet list

# 创建全新 BIP-39 EVM 研究钱包（仅输出公开地址，不输出助记词/私钥）
wdk-wallet init --alias wdk-evm-1 --note "EVM research wallet" --out /workspace/wdk-evm-1.bgwkey

# 查看钱包公开地址
wdk-wallet address --alias wdk-evm-1

# 查询原生币或 ERC-20 余额（免 API Key，直连 RPC）
wdk-wallet balance --chain eth --alias wdk-evm-1
wdk-wallet balance --chain base --address 0x... --token 0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913

# 转账（先报价再执行；--raw-amount 表示直接传最小单位 wei / token base units）
wdk-wallet quote-transfer --chain base --alias wdk-evm-1 --to 0x... --amount 0.001
wdk-wallet transfer --chain base --alias wdk-evm-1 --to 0x... --amount 0.001
wdk-wallet transfer --chain base --alias wdk-evm-1 --to 0x... --token 0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913 --amount 1.5

# Velora DEX Swap（amount 为最小单位整数）
wdk-wallet quote-swap --chain base --alias wdk-evm-1 --token-in 0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE --token-out 0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913 --amount 1000000000000000
wdk-wallet swap --chain base --alias wdk-evm-1 --token-in 0xEeeeeEeeeEeEeeEeEeEeeEEEeeeeEeeeeeeeEEeE --token-out 0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913 --amount 1000000000000000

# USD₮0 跨链桥（LayerZero）
wdk-wallet quote-bridge --chain arbitrum --target-chain optimism --alias wdk-evm-1 --token 0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9 --amount 1000000 --recipient 0x...
wdk-wallet bridge --chain arbitrum --target-chain optimism --alias wdk-evm-1 --token 0xFd086bC7CD5C481DCC9C85ebE478A1C0b69FCbb9 --amount 1000000 --recipient 0x...

# 智能合约只读调用 / 发送交易 / EIP-191 消息签名 / 查询回执
wdk-wallet call --chain eth --to 0x... --data 0x...
wdk-wallet send-tx --chain base --alias wdk-evm-1 --to 0x... --data 0x... --value 0
wdk-wallet sign-message --alias wdk-evm-1 --message "hello aegiss"
wdk-wallet tx-status --chain base --hash 0x...

# 查看最近审计日志
wdk-wallet audit-tail --limit 20
```

## 支持链标识

`eth` (1) · `base` (8453) · `arbitrum` (42161) · `optimism` (10) · `polygon` (137) · `bsc` (56)
