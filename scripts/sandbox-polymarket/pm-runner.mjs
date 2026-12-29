#!/usr/bin/env node
/**
 * pm-runner.mjs: Polymarket EOA portfolio & trading runner for Aegiss sandboxes.
 *
 * - Uses official @polymarket/client (Polymarket/ts-sdk) + viem.
 * - Reads one JSON request from stdin: { mode: "portfolio"|"trade", action, wallet_alias?, params? }.
 * - Enforces strict mode-to-action allowlists (portfolio is strictly read-only).
 * - Compatible with Go internal/wallet/envelope.go binary format (BGWKEY\x00\x01 + zlib JSON).
 * - Supports both evm_private_key and BIP-39 mnemonic .bgwkey wallets strictly in memory.
 * - Never prints raw private keys or mnemonics to stdout/stderr.
 * - Emits one structured JSON object to stdout.
 */

import fs from 'node:fs'
import path from 'node:path'
import zlib from 'node:zlib'
import { fileURLToPath } from 'node:url'

import { AssetType, createPublicClient, createSecureClient, forkEnvironmentConfig, OrderSide, OrderType, production, relayerApiKey } from '@polymarket/client'
import { fetchMarketInfo, updateBalanceAllowance } from '@polymarket/client/actions'
import { privateKey as polymarketPrivateKeySigner } from '@polymarket/client/viem'
import { concatHex, createPublicClient as createViemPublicClient, createWalletClient, encodeAbiParameters, formatEther, formatUnits, getCreate2Address, http, keccak256, maxUint256, numberToHex, parseAbi, parseUnits } from 'viem'
import { mnemonicToAccount, privateKeyToAccount } from 'viem/accounts'
import { polygon } from 'viem/chains'

export const ENVELOPE_MAGIC = Buffer.from([0x42, 0x47, 0x57, 0x4b, 0x45, 0x59, 0x00, 0x01]) // "BGWKEY\x00\x01"

export const PORTFOLIO_ACTIONS = new Set([
  'fast_order_lookup',
  'fast_hedge_check',
  'list_wallets',
  'wallet_status',
  'approvals_status',
  'get_my_positions',
  'list_open_orders',
  'list_trades',
  'preview_order'
])

export const TRADE_ACTIONS = new Set([
  'setup_approvals',
  'fund_deposit_wallet',
  'withdraw_deposit_wallet',
  'wrap_pusd',
  'unwrap_pusd',
  'fast_limit_fok',
  'place_limit_order',
  'place_market_order',
  'cancel_order',
  'cancel_all_orders',
  'split',
  'merge',
  'redeem'
])

const USDC_E_ADDRESS = '0x2791Bca1f2de4661ED88A30C99A7a9449Aa84174'
const NATIVE_USDC_ADDRESS = '0x3c499c542cEF5E3811e1192ce70d8cC03d5c3359'
const PUSD_ADDRESS = production.contracts.collateralToken // 0xC011a7E12a19f7B1f670d46F03B03f3342E82DFB
const DEFAULT_ONRAMP_ADDRESS = '0x93070a847efef7f70739046a929d47a521f5b8ee'
const DEFAULT_POLYGON_RPC = 'https://polygon-bor-rpc.publicnode.com'

const ERC20_ABI = parseAbi([
  'function balanceOf(address owner) view returns (uint256)',
  'function allowance(address owner, address spender) view returns (uint256)',
  'function approve(address spender, uint256 amount) returns (bool)',
  'function transfer(address to, uint256 amount) returns (bool)'
])

const ERC1155_ABI = parseAbi([
  'function isApprovedForAll(address account, address operator) view returns (bool)',
  'function setApprovalForAll(address operator, bool approved)'
])

const MAX_ALLOWANCE_THRESHOLD = maxUint256 / 2n

// CREATE2 derivation constants matching @polymarket/client src/wallet.ts.
const ERC1967_CONST1 = '0xcc3735a920a3ca505d382bbc545af43d6000803e6038573d6000fd5b3d6000f3'
const ERC1967_CONST2 = '0x5155f3363d3d373d3d363d7f360894a13ba1a3210667c828492db98dca3e2076'
const ERC1967_PREFIX = 0x61003d3d8160233d3973n
const ERC1967_BEACON_CONST1 = '0xb3582b35133d50545afa5036515af43d6000803e604d573d6000fd5b3d6000f3'
const ERC1967_BEACON_CONST2 = '0x1b60e01b36527fa3f0ad74e5423aebfd80d3ef4346578335a9a72aeaee59ff6c'
const ERC1967_BEACON_CONST3 = '0x60195155f3363d3d373d3d363d602036600436635c60da'
const ERC1967_BEACON_PREFIX = 0x6100523d8160233d3973n

export function deriveUupsDepositWalletAddress (signerAddress, config = production.walletDerivation) {
  const walletId = `0x${String(signerAddress).slice(2).toLowerCase().padStart(64, '0')}`
  const args = encodeAbiParameters(
    [{ type: 'address' }, { type: 'bytes32' }],
    [config.depositWalletFactory, walletId]
  )
  const argsLen = BigInt((args.length - 2) / 2)
  const prefixHex = numberToHex(ERC1967_PREFIX + (argsLen << 56n), { size: 10 })
  const bytecodeHash = keccak256(concatHex([prefixHex, config.depositWalletImplementation, '0x6009', ERC1967_CONST2, ERC1967_CONST1, args]))
  return getCreate2Address({ from: config.depositWalletFactory, salt: keccak256(args), bytecodeHash })
}

export function deriveBeaconDepositWalletAddress (signerAddress, config = production.walletDerivation) {
  const walletId = `0x${String(signerAddress).slice(2).toLowerCase().padStart(64, '0')}`
  const args = encodeAbiParameters(
    [{ type: 'address' }, { type: 'bytes32' }],
    [config.depositWalletFactory, walletId]
  )
  const argsLen = BigInt((args.length - 2) / 2)
  const prefixHex = numberToHex(ERC1967_BEACON_PREFIX + (argsLen << 56n), { size: 10 })
  const bytecodeHash = keccak256(concatHex([prefixHex, config.depositWalletBeacon, ERC1967_BEACON_CONST3, ERC1967_BEACON_CONST2, ERC1967_BEACON_CONST1, args]))
  return getCreate2Address({ from: config.depositWalletFactory, salt: keccak256(args), bytecodeHash })
}

export function resolveWalletMode (params = {}) {
  const raw = String(params.wallet_mode || process.env.POLYMARKET_WALLET_MODE || 'deposit_wallet').trim().toLowerCase()
  if (raw === 'deposit_wallet' || raw === 'eoa') return raw
  throw new Error(`invalid wallet_mode "${raw}" (expected "deposit_wallet" or "eoa")`)
}

function resolveRelayerConfig (rawReq, wallet) {
  const key = String(rawReq?.relayer_api_key || process.env.POLYMARKET_RELAYER_API_KEY || '').trim()
  if (!key) return null
  const address = String(rawReq?.relayer_api_key_address || process.env.POLYMARKET_RELAYER_API_KEY_ADDRESS || wallet.address).trim()
  if (wallet?.rawSecrets && !wallet.rawSecrets.includes(key)) {
    wallet.rawSecrets.push(key)
  }
  return { key, address }
}

export async function resolveDepositWalletInfo (viemPub, signerAddress) {
  const uupsAddress = deriveUupsDepositWalletAddress(signerAddress)
  const beaconAddress = deriveBeaconDepositWalletAddress(signerAddress)
  const hasDeployedCode = (code) => Boolean(code && !/^0x0*$/i.test(String(code)))
  const fetchCode = async (addr, variant) => {
    if (!viemPub || typeof viemPub.getCode !== 'function') {
      throw new Error(`Polygon RPC client does not support getCode; cannot verify ${variant} Deposit Wallet deployment`)
    }
    try {
      return await viemPub.getCode({ address: addr }) || '0x'
    } catch (err) {
      const reason = err?.message || String(err)
      throw new Error(`failed to check ${variant} Deposit Wallet (${addr}) deployment on Polygon RPC: ${reason}`)
    }
  }
  const uupsCode = await fetchCode(uupsAddress, 'UUPS')
  if (hasDeployedCode(uupsCode)) {
    return {
      address: uupsAddress,
      variant: 'uups',
      deployed: true,
      beacon_address: beaconAddress,
      uups_address: uupsAddress
    }
  }
  const beaconCode = await fetchCode(beaconAddress, 'beacon')
  return {
    address: beaconAddress,
    variant: 'beacon',
    deployed: hasDeployedCode(beaconCode),
    beacon_address: beaconAddress,
    uups_address: uupsAddress
  }
}

export function approvalItemsDef (contracts = production.contracts) {
  const c = contracts
  return [
    // V2 ExchangeV3 core (BUY pUSD + SELL PositionManager)
    { id: 'A1', group: 'v2_core', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'ExchangeV3', spender: c.exchangeV3 },
    { id: 'A2', group: 'v2_core', kind: 'erc1155', token_name: 'PositionManager', token: c.positionManager, spender_name: 'ExchangeV3', spender: c.exchangeV3 },
    // V2 Protocol Router, Modules & Auto-Redeem
    { id: 'V1', group: 'v2_protocol', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'ProtocolV2Router', spender: c.protocolV2Router },
    { id: 'V2', group: 'v2_protocol', kind: 'erc1155', token_name: 'PositionManager', token: c.positionManager, spender_name: 'ProtocolV2Router', spender: c.protocolV2Router },
    { id: 'V3', group: 'v2_protocol', kind: 'erc1155', token_name: 'PositionManager', token: c.positionManager, spender_name: 'AutoRedeemOperator', spender: c.autoRedeemOperator },
    { id: 'V4', group: 'v2_protocol', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'BinaryModule', spender: c.binaryModule },
    { id: 'V5', group: 'v2_protocol', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'NegRiskModule', spender: c.negRiskModule },
    { id: 'V6', group: 'v2_protocol', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'AutoRedeemOperator', spender: c.autoRedeemOperator },
    // CTF Collateral & NegRisk Collateral Adapters
    { id: 'B1', group: 'collateral_adapter', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'CollateralAdapter', spender: c.collateralAdapter },
    { id: 'B2', group: 'collateral_adapter', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'CollateralAdapter', spender: c.collateralAdapter },
    { id: 'B3', group: 'neg_risk_adapter', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'NegRiskCollateralAdapter', spender: c.negRiskCollateralAdapter },
    { id: 'B4', group: 'neg_risk_adapter', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'NegRiskCollateralAdapter', spender: c.negRiskCollateralAdapter },
    // Legacy V1 Exchanges
    { id: 'C1', group: 'legacy_exchange', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'StandardExchange', spender: c.standardExchange },
    { id: 'C2', group: 'legacy_exchange', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'NegRiskExchange', spender: c.negRiskExchange },
    { id: 'C3', group: 'legacy_exchange', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'StandardExchange', spender: c.standardExchange },
    { id: 'C4', group: 'legacy_exchange', kind: 'erc1155', token_name: 'ConditionalTokens', token: c.conditionalTokens, spender_name: 'NegRiskExchange', spender: c.negRiskExchange },
    // Perps Deposit Contract (included in official SDK setupTradingApprovals)
    { id: 'D1', group: 'perps', kind: 'erc20', token_name: 'pUSD', token: c.collateralToken, spender_name: 'PerpsDepositContract', spender: c.perpsDepositContract }
  ]
}

export async function readApprovalsSnapshot (viemPub, tradingAddress, polOwnerAddress = tradingAddress) {
  const defs = approvalItemsDef()
  const [polBal, pusdBal, ...checks] = await Promise.all([
    viemPub.getBalance({ address: polOwnerAddress }),
    viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [tradingAddress] }),
    ...defs.map(d =>
      d.kind === 'erc20'
        ? viemPub.readContract({ address: d.token, abi: ERC20_ABI, functionName: 'allowance', args: [tradingAddress, d.spender] })
        : viemPub.readContract({ address: d.token, abi: ERC1155_ABI, functionName: 'isApprovedForAll', args: [tradingAddress, d.spender] })
    )
  ])
  const items = defs.map((d, i) => {
    const val = checks[i]
    if (d.kind === 'erc20') {
      const allowance = BigInt(val)
      const isMax = allowance >= MAX_ALLOWANCE_THRESHOLD
      return {
        id: d.id,
        group: d.group,
        kind: d.kind,
        token_name: d.token_name,
        token: d.token,
        spender_name: d.spender_name,
        spender: d.spender,
        allowance: allowance.toString(),
        is_max: isMax,
        approved: isMax
      }
    }
    const approved = Boolean(val)
    return {
      id: d.id,
      group: d.group,
      kind: d.kind,
      token_name: d.token_name,
      token: d.token,
      spender_name: d.spender_name,
      spender: d.spender,
      is_approved_for_all: approved,
      approved
    }
  })
  const byId = Object.fromEntries(items.map(it => [it.id, it]))
  const v2CoreApproved = Boolean(byId.A1?.approved && byId.A2?.approved)
  const negRiskAdapterApproved = Boolean(byId.B3?.approved && byId.B4?.approved)
  const missingIds = items.filter(it => !it.approved).map(it => it.id)
  const allApproved = missingIds.length === 0
  return {
    chain: 'polygon',
    chain_id: 137,
    pol_wei: BigInt(polBal).toString(),
    pol_balance: formatEther(BigInt(polBal)),
    pusd_balance: formatUnits(BigInt(pusdBal), 6),
    v2_core_approved: v2CoreApproved,
    neg_risk_adapter_approved: negRiskAdapterApproved,
    all_approved: allApproved,
    total_items: items.length,
    missing_ids: missingIds,
    items
  }
}

const ONRAMP_ABI = parseAbi([
  'function paused(address asset) view returns (bool)',
  'function wrap(address asset, address to, uint256 amount)'
])

const OFFRAMP_ABI = parseAbi([
  'function unwrap(address asset, address to, uint256 amount)'
])

const RE_HEX64 = /\b(?:0x)?[0-9a-fA-F]{64}\b/g
const RE_KV_SECRET = /(private[_-]?key|mnemonic|seed[_-]?phrase|secret[_-]?key|passphrase|api[_-]?secret)\s*[:=]\s*["']?[^\s"',}]+["']?/gi

export function redactSecrets (text, extraSecrets = []) {
  if (!text) return ''
  let out = String(text)
  for (const sec of extraSecrets) {
    if (sec && sec.length >= 6) {
      out = out.split(sec).join('[REDACTED]')
      if (sec.startsWith('0x') && sec.length > 10) {
        out = out.split(sec.slice(2)).join('[REDACTED]')
      }
    }
  }
  out = out.replace(RE_KV_SECRET, '$1=[REDACTED]')
  out = out.replace(RE_HEX64, '[REDACTED_HEX64]')
  return out
}

export function jsonSafe (val) {
  return JSON.parse(JSON.stringify(val, (_k, v) => (typeof v === 'bigint' ? v.toString() : v)))
}

export function decodeEnvelope (buf) {
  if (!Buffer.isBuffer(buf) || buf.length < ENVELOPE_MAGIC.length || !buf.subarray(0, ENVELOPE_MAGIC.length).equals(ENVELOPE_MAGIC)) {
    throw new Error('invalid wallet envelope header')
  }
  const inflated = zlib.inflateSync(buf.subarray(ENVELOPE_MAGIC.length))
  const data = JSON.parse(inflated.toString('utf8'))
  if (data.version !== 1 || !String(data.alias || '').trim()) {
    throw new Error('invalid wallet envelope payload')
  }
  return data
}

export function encodeEnvelope (data) {
  const payload = {
    version: 1,
    created_at: new Date().toISOString().replace(/\.\d{3}Z$/, 'Z'),
    ...data
  }
  const raw = Buffer.from(JSON.stringify(payload), 'utf8')
  return Buffer.concat([ENVELOPE_MAGIC, zlib.deflateSync(raw)])
}

export function publicMeta (data, filePath) {
  const meta = {
    alias: String(data.alias || ''),
    note: String(data.note || ''),
    evm_address: String(data.evm_address || ''),
    has_mnemonic: Boolean(data.mnemonic),
    has_evm_key: Boolean(data.evm_private_key),
    created_at: String(data.created_at || '')
  }
  if (filePath) meta.path = String(filePath)
  return meta
}

function libraryLatestDir () {
  const lib = (process.env.AEGISS_LIBRARY || '/library').trim()
  return path.join(lib, 'latest')
}

export function discoverWallets (extraRoots = []) {
  const roots = extraRoots.length ? extraRoots : [libraryLatestDir()]
  const seen = new Set()
  const found = []
  for (const root of roots) {
    if (!root || !fs.existsSync(root)) continue
    let entries
    try {
      entries = fs.readdirSync(root, { withFileTypes: true })
    } catch {
      continue
    }
    for (const ent of entries) {
      if (!ent.isFile()) continue
      if (!ent.name.endsWith('.bgwkey')) continue
      const fullPath = path.join(root, ent.name)
      const resolved = (() => {
        try { return fs.realpathSync(fullPath) } catch { return fullPath }
      })()
      if (seen.has(resolved)) continue
      seen.add(resolved)
      try {
        const env = decodeEnvelope(fs.readFileSync(fullPath))
        if (!env.evm_private_key && !env.mnemonic) continue
        let evmAddress = env.evm_address || ''
        if (!evmAddress) {
          const acct = deriveAccount(env)
          evmAddress = acct.address
        }
        found.push({
          ...publicMeta({ ...env, evm_address: evmAddress }, fullPath),
          source: fullPath.startsWith(libraryLatestDir()) ? 'library' : 'workspace'
        })
      } catch {
        // Skip unreadable or malformed envelopes cleanly.
      }
    }
  }
  return found
}

function deriveAccount (env) {
  if (env.evm_private_key) {
    let pk = String(env.evm_private_key).trim()
    if (!pk.startsWith('0x')) pk = '0x' + pk
    return privateKeyToAccount(pk)
  }
  if (env.mnemonic) {
    return mnemonicToAccount(String(env.mnemonic).trim())
  }
  throw new Error('wallet envelope contains neither evm_private_key nor mnemonic')
}

function loadWalletSecret (alias, extraRoots = []) {
  const wallets = discoverWallets(extraRoots)
  if (wallets.length === 0) {
    throw new Error('no EVM .bgwkey wallet found in project signing library')
  }
  const wanted = String(alias || '').trim().toLowerCase()
  if (!wanted && wallets.length > 1) throw new Error("wallet_alias required for multiple wallets")
  const match = wanted
    ? wallets.find(w => w.alias.toLowerCase() === wanted || path.basename(w.path, '.bgwkey').toLowerCase() === wanted)
    : wallets[0]
  if (!match) {
    throw new Error(`wallet alias "${alias}" not found (available: ${wallets.map(w => w.alias).join(', ')})`)
  }
  const env = decodeEnvelope(fs.readFileSync(match.path))
  const account = deriveAccount(env)
  const rawSecrets = []
  if (env.evm_private_key) rawSecrets.push(String(env.evm_private_key).trim())
  if (env.mnemonic) rawSecrets.push(String(env.mnemonic).trim())
  return {
    alias: match.alias,
    address: account.address,
    account,
    privateKeyHex: env.evm_private_key
      ? (String(env.evm_private_key).trim().startsWith('0x') ? String(env.evm_private_key).trim() : '0x' + String(env.evm_private_key).trim())
      : null,
    rawSecrets
  }
}

function getRpcUrl () {
  return (process.env.POLYMARKET_RPC_URL || '').trim() ||
    (process.env.WDK_RPC_POLYGON || '').trim() ||
    DEFAULT_POLYGON_RPC
}

export function getPolymarketEnvironment (rpc = getRpcUrl()) {
  return forkEnvironmentConfig({ name: 'production', rpc }, production)
}

export function sellShares (params) {
  const shares = params.shares ?? params.size
  if (!Number.isFinite(Number(shares)) || Number(shares) <= 0) throw new Error('SELL requires positive shares or size')
  return shares
}

export function previewBook (book, side, params, feeInfo) {
  const valid = level => level.price > 0 && level.price < 1 && level.size > 0 && Number.isFinite(Number(level.size))
  const bids = (book.bids || []).filter(valid).sort((a, b) => b.price - a.price)
  const asks = (book.asks || []).filter(valid).sort((a, b) => a.price - b.price)
  const buy = side === OrderSide.BUY
  const budget = buy && params.amount != null && params.amount !== ''
  const target = Number(budget ? params.amount : buy ? (params.size ?? params.shares) : sellShares(params))
  if (!Number.isFinite(target) || target <= 0) throw new Error('positive amount or size required')
  const limit = Number(params.price ?? (buy ? params.max_price ?? 1 : params.min_price ?? 0))
  if (!(limit >= 0 && limit <= 1)) throw new Error('invalid price bound')
  const knownFee = Number.isFinite(feeInfo?.rate) && Number.isFinite(feeInfo?.exponent)
  let remaining = target
  let shares = 0
  let notional = 0
  let fee = 0
  let worst = null
  for (const level of buy ? asks : bids) {
    const price = Number(level.price)
    if (buy ? price > limit : price < limit) break
    const fill = Math.min(Number(level.size), budget ? remaining / price : remaining)
    shares += fill
    notional += fill * price
    if (knownFee) fee += fill * feeInfo.rate * (price * (1 - price)) ** feeInfo.exponent
    worst = price
    remaining -= budget ? fill * price : fill
    if (remaining <= 1e-10) break
  }
  const vwap = shares ? notional / shares : null
  return {
    best_bid: bids[0]?.price ?? null,
    best_ask: asks[0]?.price ?? null,
    orderbook_top: { bids: bids.slice(0, 5), asks: asks.slice(0, 5) },
    estimated_price: vwap,
    vwap,
    worst_price: worst,
    fillable_shares: shares,
    sufficient_depth: remaining <= 1e-10 && shares > 0,
    estimated_notional_usd: notional,
    estimated_taker_fee_usd: knownFee ? Number(fee.toFixed(6)) : null
  }
}

function parseOrderSide (raw) {
  const s = String(raw || '').trim().toUpperCase()
  if (s === 'BUY') return OrderSide.BUY
  if (s === 'SELL') return OrderSide.SELL
  throw new Error(`invalid side "${raw}" (expected BUY or SELL)`)
}

function parseMarketOrderType (raw) {
  const s = String(raw || 'FAK').trim().toUpperCase()
  if (s === 'FAK') return OrderType.FAK
  if (s === 'FOK') return OrderType.FOK
  throw new Error(`invalid market order_type "${raw}" (expected FAK or FOK)`)
}

function parseBaseUnits6 (val, fieldName = 'amount') {
  if (val === undefined || val === null || val === '') {
    throw new Error(`${fieldName} is required`)
  }
  const s = String(val).trim()
  if (/^\d+$/.test(s) && s.includes('.') === false && Number(s) >= 1_000_000) {
    // Allow explicit human units when decimal; if raw_units flag is handled by caller.
  }
  return parseUnits(s, 6)
}

function resolveBaseUnits (params, fieldName = 'amount') {
  const val = params[fieldName]
  if (val === undefined || val === null || val === '') {
    throw new Error(`${fieldName} is required`)
  }
  if (params.raw_units) {
    return BigInt(String(val).trim())
  }
  return parseBaseUnits6(val, fieldName)
}

function collectExtraSecrets (wallet) {
  return wallet?.rawSecrets || []
}

export function validateRequest (req) {
  if (!req || typeof req !== 'object') {
    throw new Error('request must be a JSON object')
  }
  const mode = String(req.mode || '').trim()
  const action = String(req.action || '').trim()
  if (mode !== 'portfolio' && mode !== 'trade') {
    throw new Error(`invalid mode "${mode}" (expected "portfolio" or "trade")`)
  }
  if (mode === 'portfolio' && !PORTFOLIO_ACTIONS.has(action)) {
    throw new Error(`action "${action}" is not allowed in portfolio (read-only) mode`)
  }
  if (mode === 'trade' && !TRADE_ACTIONS.has(action)) {
    throw new Error(`action "${action}" is not allowed in trade mode`)
  }
  return {
    mode,
    action,
    wallet_alias: String(req.wallet_alias || '').trim(),
    params: req.params && typeof req.params === 'object' ? req.params : {}
  }
}

async function createPolymarketSecureClient (wallet, { walletMode = 'deposit_wallet', relayer = null, guardedFetch = null } = {}) {
  const rpc = getRpcUrl()
  const environment = getPolymarketEnvironment(rpc)
  const signer = wallet.privateKeyHex
    ? polymarketPrivateKeySigner(wallet.privateKeyHex, { chain: polygon, transport: http(rpc) })
    : (() => {
        const wc = createWalletClient({
          account: wallet.account,
          chain: polygon,
          transport: http(rpc)
        })
        return {
          getAddress: async () => wallet.account.address,
          signTypedData: async (payload) => wallet.account.signTypedData(payload),
          signMessage: async (message) => wallet.account.signMessage({ message: { raw: message } }),
          sendTransaction: async (txReq) => {
            const hash = await wc.sendTransaction({
              to: txReq.to,
              data: txReq.data,
              value: txReq.value ? BigInt(txReq.value) : 0n
            })
            return {
              transactionHash: hash,
              transactionId: null,
              wait: async () => {
                const pub = createViemPublicClient({ chain: polygon, transport: http(rpc) })
                const receipt = await pub.waitForTransactionReceipt({ hash })
                return {
                  transactionHash: hash,
                  transactionId: null,
                  status: receipt.status === 'success' ? 'confirmed' : 'failed'
                }
              }
            }
          }
        }
      })()

  const apiKey = relayer ? relayerApiKey({ key: relayer.key, address: relayer.address }) : undefined
  try {
    // In default deposit_wallet mode, omit `wallet` so @polymarket/client derives/deploys the
    // Deposit Wallet and signs with SignatureType.POLY_1271 (signature_type = 3).
    // In explicit eoa mode, pass `wallet = signer address` (signature_type = 0).
    return await createSecureClient({
      signer,
      environment,
      ...(walletMode === 'eoa' ? { wallet: wallet.address } : {}),
      ...(apiKey ? { apiKey } : {}),
      ...(guardedFetch ? { fetch: guardedFetch } : {})
    })
  } catch (err) {
    const msg = err?.message || String(err)
    if (msg.includes('Relayer API Key or Builder API Key')) {
      const dwAddr = deriveBeaconDepositWalletAddress(wallet.address)
      throw new Error(`${msg}. Deposit Wallet (${dwAddr}) is not yet deployed; configure Domain credential "polymarket.relayer_api_key" (or POLYMARKET_RELAYER_API_KEY env var), or activate the wallet once on polymarket.com.`)
    }
    throw err
  }
}

// The isolated fast path uses an exact signed limit, never the SDK's
// amount-denominated market BUY. The order type is a posting instruction.
export function oneShotFOKFetch (transport = globalThis.fetch, expiresMs) {
  let attempted = false
  return async (input, init) => {
    const request = new Request(input, { ...init, redirect: 'error' })
    const url = new URL(request.url)
    if (url.pathname === '/order' && request.method === 'POST') {
      if (!Number.isSafeInteger(expiresMs) || Date.now() >= expiresMs) throw new Error('expired or unapproved order')
      if (attempted) throw new Error('uncertain FOK submission; reconcile before retry')
      const body = await request.clone().json()
      if (body.orderType !== 'FOK' || body.postOnly === true) throw new Error('non-FOK submission blocked')
      if (attempted || Date.now() >= expiresMs) throw new Error('blocked duplicate or expired order')
      attempted = true
    } else if (request.method !== 'GET' && !(request.method === 'POST' && url.pathname === '/auth/api-key')) {
      throw new Error('unexpected signer write')
    }
    return transport(request)
  }
}

export async function postExactFOK (client, params, address) {
  const { asset_id: assetId, quantity, limit_micros: limit, fee_micros: feeMicros } = params
  if (!/^[0-9]{1,80}$/.test(assetId) || !/^[1-9][0-9]{0,15}$/.test(quantity) || !/^[1-9][0-9]{0,5}$/.test(limit)) throw new Error('invalid FOK limit or shares')
  if (feeMicros !== undefined && !/^(0|[1-9][0-9]{0,18})$/.test(String(feeMicros))) throw new Error('invalid FOK fee limit')
  const price = formatUnits(BigInt(limit), 6)
  const signed = await client.createLimitOrder({ assetId, side: OrderSide.BUY, price, size: quantity, postOnly: false })
  if (!OrderType.FOK || signed.side !== OrderSide.BUY || signed.tokenId !== assetId ||
      signed.maker?.toLowerCase() !== address.toLowerCase() || signed.expiration !== 0 || signed.postOnly === true ||
      signed.takerAmount !== String(BigInt(quantity) * 1000000n) ||
      signed.makerAmount !== String(BigInt(quantity) * BigInt(limit))) {
    throw new Error('signed FOK order differs from approved limit or quantity')
  }
  if (feeMicros !== undefined && signed.feeRateBps !== undefined && signed.feeRateBps !== null) {
    const bps = BigInt(String(signed.feeRateBps))
    if (bps < 0n) throw new Error('invalid signed feeRateBps')
    // Worst-case fee in micro-USD rounded up against the authorized fee ceiling.
    const maxFee = (BigInt(quantity) * BigInt(limit) * bps + 9999n) / 10000n
    if (maxFee > BigInt(feeMicros)) throw new Error('signed FOK feeRateBps exceeds authorized fee limit')
  }
  return client.postOrder({ ...signed, orderType: OrderType.FOK, postOnly: false })
}

// Keep a local offset when a requested limit splits an SDK page.
export async function fetchPage (paginated, limit, params) {
  const cursor = params.cursor ?? undefined
  const offset = Number(params.page_offset ?? 0)
  const page = await (cursor ? paginated.from(cursor) : paginated).firstPage()
  const items = page.items
  if (!Array.isArray(items) || !Number.isInteger(offset) || offset < 0 || offset > items.length) {
    throw new Error('invalid page or page_offset')
  }
  const moreHere = offset + limit < items.length
  return {
    items: items.slice(offset, offset + limit),
    has_more: moreHere || Boolean(page.hasMore),
    next_cursor: moreHere ? cursor ?? null : page.nextCursor ?? null,
    next_page_offset: moreHere ? offset + limit : 0,
    limit_reached: !moreHere && Boolean(page.limitReached),
    total_count: page.totalCount ?? null
  }
}

export async function handleRequest (rawReq, opts = {}) {
  const req = validateRequest(rawReq)
  const { mode, action, wallet_alias: walletAlias, params } = req
  const extraRoots = opts.extraWalletRoots || []

  if (action === 'list_wallets') {
    const wallets = discoverWallets(extraRoots)
    return { ok: true, action, data: { wallets } }
  }

  let wallet = null
  try {
    wallet = loadWalletSecret(walletAlias, extraRoots)
    const walletMode = resolveWalletMode(params)
    const relayer = resolveRelayerConfig(rawReq, wallet)
    if (action === 'fast_limit_fok' || action === 'fast_order_lookup' || action === 'fast_hedge_check') {
      if (!walletAlias || wallet.alias !== walletAlias) throw new Error('exact wallet alias required')
      const client = await createPolymarketSecureClient(wallet, {
        walletMode,
        relayer,
        guardedFetch: oneShotFOKFetch(globalThis.fetch, action === 'fast_limit_fok' ? params.expires_ms : undefined)
      })
      const activeAcct = client.account?.wallet || wallet.address
      if (action === 'fast_hedge_check') {
        if (!/^(0|[1-9][0-9]{0,18})$/.test(String(params.fee_micros ?? ''))) throw Error('invalid fee limit')
        const rpc = createViemPublicClient({ chain: polygon, transport: http(getRpcUrl()) })
        const pubClient = opts.pubClient || createPublicClient({ environment: getPolymarketEnvironment(getRpcUrl()), ...(opts.fetch ? { fetch: opts.fetch } : {}) })
        const [chainId, balance, approvals, book] = await Promise.all([
          rpc.getChainId(),
          rpc.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [activeAcct] }),
          client.fetchTradingApprovalsState(),
          pubClient.fetchOrderBook({ tokenId: params.asset_id })
        ])
        const qty = BigInt(params.quantity)
        const limitMicros = BigInt(params.limit_micros)
        const feeLimit = BigInt(params.fee_micros)
        const need = qty * limitMicros + feeLimit
        const tick = parseUnits(String(book.tickSize), 6)
        // Verify live ask depth at or below the authorized limit price.
        const limitPrice = Number(formatUnits(limitMicros, 6))
        let fillable = 0
        for (const level of (book.asks || [])) {
          const p = Number(level.price)
          const sz = Number(level.size)
          if (Number.isFinite(p) && Number.isFinite(sz) && p > 0 && p <= limitPrice && sz > 0) {
            fillable += sz
          }
        }
        // Verify market taker fee does not exceed the authorized fee ceiling.
        if (book.conditionId) {
          const info = await fetchMarketInfo(pubClient, { conditionId: book.conditionId })
          if (info?.feeInfo && Number.isFinite(info.feeInfo.rate) && Number.isFinite(info.feeInfo.exponent)) {
            const unitFee = info.feeInfo.rate * (limitPrice * (1 - limitPrice)) ** info.feeInfo.exponent
            const worstFeeMicros = BigInt(Math.ceil(Number(qty) * unitFee * 1e6 - 1e-9))
            if (worstFeeMicros > feeLimit) throw Error('market fee exceeds limit')
          }
        }
        if (chainId !== 137 || balance < need || approvals.isFullyApproved !== true ||
            !tick || limitMicros % tick !== 0n ||
            parseUnits(String(book.minOrderSize), 6) > qty * 1000000n ||
            fillable + 1e-9 < Number(qty) ||
            !(params.expires_ms > Date.now())) throw Error('hedge unavailable')
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: activeAcct, data: true }
      }
      const response = action === 'fast_limit_fok'
        ? await postExactFOK(client, params, activeAcct)
        : await client.fetchOrder({ orderId: params.order_id })
      const ref = action === 'fast_limit_fok' ? (response?.orderId || response?.orderID || response?.id) : response?.id
      return { ok: true, action, wallet_alias: wallet.alias, wallet_address: activeAcct, order_id: String(ref || ''), data: jsonSafe(response) }
    }
    const rpc = getRpcUrl()
    const viemPub = opts.viemPub || createViemPublicClient({ chain: polygon, transport: http(rpc) })
    const dwInfo = await resolveDepositWalletInfo(viemPub, wallet.address)
    const activeAddress = walletMode === 'eoa' ? wallet.address : dwInfo.address
    const modeLabel = walletMode === 'eoa' ? 'EOA' : 'DEPOSIT_WALLET'
    const sigType = walletMode === 'eoa' ? 0 : 3
    const walletMeta = {
      mode: modeLabel,
      signature_type: sigType,
      eoa_address: wallet.address,
      deposit_wallet_address: dwInfo.address,
      deposit_wallet_variant: dwInfo.variant,
      deposit_wallet_deployed: dwInfo.deployed,
      relayer_configured: Boolean(relayer)
    }

    // Portfolio (read-only) actions
    if (mode === 'portfolio') {
      if (action === 'approvals_status') {
        const [snapshot, eoaPusdRaw] = await Promise.all([
          readApprovalsSnapshot(viemPub, activeAddress, wallet.address),
          viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] })
        ])
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: activeAddress,
          data: jsonSafe({
            ...snapshot,
            ...walletMeta,
            eoa_pusd_balance: formatUnits(BigInt(eoaPusdRaw), 6)
          })
        }
      }

      if (action === 'wallet_status') {
        const [polBal, eoaUsdce, eoaUsdc, eoaPusd, dwUsdce, dwUsdc, dwPusd] = await Promise.all([
          viemPub.getBalance({ address: wallet.address }),
          viemPub.readContract({ address: USDC_E_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.readContract({ address: NATIVE_USDC_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.readContract({ address: USDC_E_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [dwInfo.address] }),
          viemPub.readContract({ address: NATIVE_USDC_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [dwInfo.address] }),
          viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [dwInfo.address] })
        ])
        const eoaBalances = {
          POL: formatEther(polBal),
          USDC_e: formatUnits(eoaUsdce, 6),
          USDC: formatUnits(eoaUsdc, 6),
          pUSD: formatUnits(eoaPusd, 6)
        }
        const dwBalances = {
          USDC_e: formatUnits(dwUsdce, 6),
          USDC: formatUnits(dwUsdc, 6),
          pUSD: formatUnits(dwPusd, 6)
        }
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: activeAddress,
          data: {
            chain: 'polygon',
            chain_id: 137,
            ...walletMeta,
            rpc_origin: (() => { try { return new URL(rpc).origin } catch { return '' } })(),
            balances: walletMode === 'eoa' ? eoaBalances : { POL: eoaBalances.POL, ...dwBalances },
            eoa_balances: eoaBalances,
            deposit_wallet_balances: dwBalances,
            contracts: {
              pUSD: PUSD_ADDRESS,
              USDC_e: USDC_E_ADDRESS,
              USDC: NATIVE_USDC_ADDRESS,
              deposit_wallet_factory: production.walletDerivation.depositWalletFactory
            }
          }
        }
      }

      if (action === 'preview_order') {
        const pubClient = opts.pubClient || createPublicClient({ environment: getPolymarketEnvironment(getRpcUrl()), ...(opts.fetch ? { fetch: opts.fetch } : {}) })
        const assetId = String(params.token_id || params.asset_id || params.assetId || '').trim()
        if (!assetId) throw new Error('token_id (or asset_id) is required')
        const side = parseOrderSide(params.side)
        const orderBook = await pubClient.fetchOrderBook({ tokenId: assetId })
        let info = null
        if (orderBook.conditionId) {
          try {
            info = await fetchMarketInfo(pubClient, { conditionId: orderBook.conditionId })
          } catch {
            info = null
          }
        }
        const preview = previewBook(orderBook, side, params, info?.feeInfo)
        let pusdBalance = null
        let eoaPusdBalance = null
        let sufficientBalance = null
        let v2CoreApproved = null
        let polBalance = null
        try {
          const [snap, eoaPusdRaw] = await Promise.all([
            readApprovalsSnapshot(viemPub, activeAddress, wallet.address),
            viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] })
          ])
          pusdBalance = snap.pusd_balance
          eoaPusdBalance = formatUnits(BigInt(eoaPusdRaw), 6)
          polBalance = snap.pol_balance
          v2CoreApproved = snap.v2_core_approved
          if (side === OrderSide.BUY && Number.isFinite(preview.estimated_notional_usd)) {
            const need = preview.estimated_notional_usd + (preview.estimated_taker_fee_usd ?? 0)
            sufficientBalance = Number(snap.pusd_balance) + 1e-9 >= need
          }
        } catch {
          // Best-effort RPC enrichment; never fail orderbook preview on RPC hiccups.
        }
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: activeAddress,
          data: jsonSafe({
            asset_id: assetId,
            side,
            ...walletMeta,
            ...preview,
            pusd_balance: pusdBalance,
            eoa_pusd_balance: eoaPusdBalance,
            pol_balance: polBalance,
            sufficient_balance: sufficientBalance,
            v2_core_approved: v2CoreApproved,
            tick_size: orderBook.tickSize ?? null,
            min_order_size: orderBook.minOrderSize ?? null,
            neg_risk: orderBook.negRisk ?? null
          })
        }
      }

      const secureClient = opts.secureClient || await createPolymarketSecureClient(wallet, { walletMode, relayer })
      const resolvedAddress = secureClient.account?.wallet || activeAddress
      const limit = Math.min(Math.max(Math.floor(Number(params.limit) || 50), 1), 200)

      if (action === 'get_my_positions') {
        const posReq = {}
        if (params.status) posReq.status = params.status
        if (params.condition_id) posReq.conditionId = params.condition_id
        const page = await fetchPage(secureClient.listPositions(posReq), limit, params)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, data: jsonSafe(page) }
      }

      if (action === 'list_open_orders') {
        const reqObj = {}
        if (params.market) reqObj.market = String(params.market)
        if (params.order_id || params.id) reqObj.id = String(params.order_id || params.id)
        const assetId = String(params.token_id || params.asset_id || params.assetId || '').trim()
        if (assetId) {
          if (!reqObj.market) throw new Error('filtering open orders by token_id/asset_id requires market (condition_id)')
          reqObj.assetId = assetId
        }
        const page = await fetchPage(secureClient.listOpenOrders(reqObj), limit, params)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, data: jsonSafe(page) }
      }

      if (action === 'list_trades') {
        const reqObj = {}
        if (params.market) reqObj.market = String(params.market)
        if (params.token_id || params.asset_id) reqObj.assetId = String(params.token_id || params.asset_id)
        const page = await fetchPage(secureClient.listAccountTrades(reqObj), limit, params)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, data: jsonSafe(page) }
      }
    }

    // Trade (write) actions
    if (mode === 'trade') {
      if (action === 'fund_deposit_wallet') {
        const asset = String(params.asset || PUSD_ADDRESS).trim()
        const assetLow = asset.toLowerCase()
        if (assetLow !== PUSD_ADDRESS.toLowerCase() && assetLow !== USDC_E_ADDRESS.toLowerCase() && assetLow !== NATIVE_USDC_ADDRESS.toLowerCase()) {
          throw new Error('unsupported collateral asset; only pUSD, USDC.e, and native USDC are allowed')
        }
        if (params.to !== undefined && String(params.to).trim() !== '' && String(params.to).trim().toLowerCase() !== dwInfo.address.toLowerCase()) {
          throw new Error('recipient override is not permitted; fund_deposit_wallet only transfers to own Deposit Wallet')
        }
        const [eoaBalRaw, polBalRaw] = await Promise.all([
          viemPub.readContract({ address: asset, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.getBalance({ address: wallet.address })
        ])
        const eoaBal = BigInt(eoaBalRaw)
        const amount = String(params.amount || '').trim().toLowerCase() === 'max'
          ? eoaBal
          : resolveBaseUnits(params, 'amount')
        if (amount <= 0n) throw new Error('amount must be positive (EOA balance may be 0)')
        if (eoaBal < amount) {
          throw new Error(`insufficient EOA token balance (have ${formatUnits(eoaBal, 6)}, need ${formatUnits(amount, 6)})`)
        }
        if (BigInt(polBalRaw) === 0n) {
          throw new Error('insufficient Polygon POL gas balance on EOA for ERC-20 transfer')
        }
        const wc = opts.walletClient || createWalletClient({ account: wallet.account, chain: polygon, transport: http(rpc) })
        const txHash = await wc.writeContract({ address: asset, abi: ERC20_ABI, functionName: 'transfer', args: [dwInfo.address, amount] })
        const receipt = await viemPub.waitForTransactionReceipt({ hash: txHash })
        if (!receipt || receipt.status !== 'success') {
          return {
            ok: false,
            action,
            wallet_alias: wallet.alias,
            wallet_address: dwInfo.address,
            tx_hash: txHash,
            error: `fund_deposit_wallet transaction ${txHash} reverted on-chain (status=${receipt?.status || 'unknown'})`,
            data: jsonSafe({
              ...walletMeta,
              from: wallet.address,
              to: dwInfo.address,
              asset,
              amount: amount.toString(),
              amount_formatted: formatUnits(amount, 6),
              tx_hash: txHash,
              receipt_status: receipt?.status || 'unknown'
            })
          }
        }
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: dwInfo.address,
          tx_hash: txHash,
          data: jsonSafe({
            ...walletMeta,
            from: wallet.address,
            to: dwInfo.address,
            asset,
            amount: amount.toString(),
            amount_formatted: formatUnits(amount, 6),
            tx_hash: txHash
          })
        }
      }

      if (action === 'withdraw_deposit_wallet') {
        const asset = String(params.asset || PUSD_ADDRESS).trim()
        const assetLow = asset.toLowerCase()
        if (assetLow !== PUSD_ADDRESS.toLowerCase() && assetLow !== USDC_E_ADDRESS.toLowerCase() && assetLow !== NATIVE_USDC_ADDRESS.toLowerCase()) {
          throw new Error('unsupported collateral asset; only pUSD, USDC.e, and native USDC are allowed')
        }
        if (params.to !== undefined && String(params.to).trim() !== '' && String(params.to).trim().toLowerCase() !== wallet.address.toLowerCase()) {
          throw new Error('recipient override is not permitted; withdraw_deposit_wallet only transfers to own EOA address')
        }
        const dwBalRaw = await viemPub.readContract({ address: asset, abi: ERC20_ABI, functionName: 'balanceOf', args: [dwInfo.address] })
        const dwBal = BigInt(dwBalRaw)
        const amount = String(params.amount || '').trim().toLowerCase() === 'max'
          ? dwBal
          : resolveBaseUnits(params, 'amount')
        if (amount <= 0n) throw new Error('amount must be positive (Deposit Wallet balance may be 0)')
        if (dwBal < amount) {
          throw new Error(`insufficient Deposit Wallet token balance (have ${formatUnits(dwBal, 6)}, need ${formatUnits(amount, 6)})`)
        }
        if (!relayer && !opts.secureClient) {
          throw new Error(`withdraw_deposit_wallet requires a Polymarket Relayer API Key; configure Domain credential "polymarket.relayer_api_key" or POLYMARKET_RELAYER_API_KEY env var (deposit_wallet=${dwInfo.address}).`)
        }
        const secureClient = opts.secureClient || await createPolymarketSecureClient(wallet, { walletMode: 'deposit_wallet', relayer })
        const handle = await secureClient.transferErc20({
          tokenAddress: asset,
          recipientAddress: wallet.address,
          amount
        })
        const outcome = await handle.wait()
        const txHash = handle.transactionHash || outcome?.transactionHash || ''
        const outcomeStatus = String(outcome?.status || '').trim().toLowerCase()
        if (outcomeStatus === 'failed' || outcomeStatus === 'reverted' || outcomeStatus === 'state_failed') {
          return {
            ok: false,
            action,
            wallet_alias: wallet.alias,
            wallet_address: dwInfo.address,
            tx_hash: txHash,
            error: `withdraw_deposit_wallet transaction ${txHash || '(unknown)'} failed on-chain (status=${outcomeStatus})`,
            data: jsonSafe({
              ...walletMeta,
              from: dwInfo.address,
              to: wallet.address,
              asset,
              amount: amount.toString(),
              amount_formatted: formatUnits(amount, 6),
              tx_hash: txHash,
              outcome
            })
          }
        }
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: dwInfo.address,
          tx_hash: txHash,
          data: jsonSafe({
            ...walletMeta,
            from: dwInfo.address,
            to: wallet.address,
            asset,
            amount: amount.toString(),
            amount_formatted: formatUnits(amount, 6),
            tx_hash: txHash,
            outcome
          })
        }
      }

      if (action === 'wrap_pusd' || action === 'unwrap_pusd') {
        const wc = opts.walletClient || createWalletClient({ account: wallet.account, chain: polygon, transport: http(rpc) })
        const amount = resolveBaseUnits(params, 'amount')
        if (amount <= 0n) throw new Error('amount must be positive')
        const allowedRecipients = new Set([wallet.address.toLowerCase(), dwInfo.address.toLowerCase()])
        const requestedTo = params.to !== undefined ? String(params.to).trim() : ''
        if (requestedTo !== '' && !allowedRecipients.has(requestedTo.toLowerCase())) {
          throw new Error('recipient override is not permitted; must be own EOA or Deposit Wallet address')
        }
        const recipient = requestedTo || activeAddress
        const asset = String(params.asset || USDC_E_ADDRESS).trim()
        const assetLow = asset.toLowerCase()
        if (assetLow !== USDC_E_ADDRESS.toLowerCase() && assetLow !== NATIVE_USDC_ADDRESS.toLowerCase()) {
          throw new Error('unsupported collateral asset; only USDC.e and native USDC are allowed')
        }

        if (action === 'wrap_pusd') {
          if (params.onramp_address !== undefined) {
            throw new Error('custom onramp_address parameter is forbidden; configure POLYMARKET_ONRAMP_ADDRESS on host')
          }
          const onramp = String(process.env.POLYMARKET_ONRAMP_ADDRESS || DEFAULT_ONRAMP_ADDRESS).trim()
          const paused = await viemPub.readContract({ address: onramp, abi: ONRAMP_ABI, functionName: 'paused', args: [asset] })
          if (paused) throw new Error(`CollateralOnramp is paused for asset ${asset}`)
          const allowance = await viemPub.readContract({ address: asset, abi: ERC20_ABI, functionName: 'allowance', args: [wallet.address, onramp] })
          let approveTx = null
          if (allowance < amount) {
            approveTx = await wc.writeContract({ address: asset, abi: ERC20_ABI, functionName: 'approve', args: [onramp, amount] })
            const approveReceipt = await viemPub.waitForTransactionReceipt({ hash: approveTx })
            if (!approveReceipt || approveReceipt.status !== 'success') {
              return {
                ok: false,
                action,
                wallet_alias: wallet.alias,
                wallet_address: recipient,
                tx_hash: approveTx,
                error: `wrap_pusd approve transaction ${approveTx} reverted on-chain (status=${approveReceipt?.status || 'unknown'})`,
                data: { approve_tx: approveTx, onramp, asset, amount: amount.toString(), recipient, receipt_status: approveReceipt?.status || 'unknown' }
              }
            }
          }
          const wrapTx = await wc.writeContract({ address: onramp, abi: ONRAMP_ABI, functionName: 'wrap', args: [asset, recipient, amount] })
          const wrapReceipt = await viemPub.waitForTransactionReceipt({ hash: wrapTx })
          if (!wrapReceipt || wrapReceipt.status !== 'success') {
            return {
              ok: false,
              action,
              wallet_alias: wallet.alias,
              wallet_address: recipient,
              tx_hash: wrapTx,
              error: `wrap_pusd transaction ${wrapTx} reverted on-chain (status=${wrapReceipt?.status || 'unknown'})`,
              data: { approve_tx: approveTx, wrap_tx: wrapTx, onramp, asset, amount: amount.toString(), recipient, receipt_status: wrapReceipt?.status || 'unknown' }
            }
          }
          return {
            ok: true,
            action,
            wallet_alias: wallet.alias,
            wallet_address: recipient,
            tx_hash: wrapTx,
            data: { approve_tx: approveTx, wrap_tx: wrapTx, onramp, asset, amount: amount.toString(), recipient }
          }
        }

        if (params.offramp_address !== undefined) {
          throw new Error('custom offramp_address parameter is forbidden; configure POLYMARKET_OFFRAMP_ADDRESS on host')
        }
        const offramp = String(process.env.POLYMARKET_OFFRAMP_ADDRESS || '').trim()
        if (!offramp) {
          throw new Error('unwrap_pusd requires POLYMARKET_OFFRAMP_ADDRESS env var')
        }
        const unwrapTx = await wc.writeContract({ address: offramp, abi: OFFRAMP_ABI, functionName: 'unwrap', args: [asset, recipient, amount] })
        const unwrapReceipt = await viemPub.waitForTransactionReceipt({ hash: unwrapTx })
        if (!unwrapReceipt || unwrapReceipt.status !== 'success') {
          return {
            ok: false,
            action,
            wallet_alias: wallet.alias,
            wallet_address: recipient,
            tx_hash: unwrapTx,
            error: `unwrap_pusd transaction ${unwrapTx} reverted on-chain (status=${unwrapReceipt?.status || 'unknown'})`,
            data: { unwrap_tx: unwrapTx, offramp, asset, amount: amount.toString(), recipient, receipt_status: unwrapReceipt?.status || 'unknown' }
          }
        }
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: recipient,
          tx_hash: unwrapTx,
          data: { unwrap_tx: unwrapTx, offramp, asset, amount: amount.toString(), recipient }
        }
      }

      if (action === 'setup_approvals') {
        if (walletMode === 'deposit_wallet') {
          const before = await readApprovalsSnapshot(viemPub, dwInfo.address, wallet.address)
          if (!relayer && !opts.secureClient) {
            if (dwInfo.deployed && before.all_approved) {
              let clobSynced = false
              let clobSyncWarning = null
              try {
                const sc = await createPolymarketSecureClient(wallet, { walletMode: 'deposit_wallet' })
                await updateBalanceAllowance(sc, { assetType: AssetType.COLLATERAL })
                clobSynced = true
              } catch (err) {
                clobSyncWarning = redactSecrets(err?.message || String(err), collectExtraSecrets(wallet))
              }
              return {
                ok: true,
                action,
                wallet_alias: wallet.alias,
                wallet_address: dwInfo.address,
                data: jsonSafe({
                  ...walletMeta,
                  already_approved: true,
                  approved: before.v2_core_approved,
                  all_approved: before.all_approved,
                  approval_warning: null,
                  clob_allowance_synced: clobSynced,
                  clob_sync_warning: clobSyncWarning,
                  approvals_after: before
                })
              }
            }
            throw new Error(`Deposit Wallet deployment and gasless approvals require a Polymarket Relayer API Key; configure Domain credential "polymarket.relayer_api_key" (or POLYMARKET_RELAYER_API_KEY env var), or activate the wallet once on polymarket.com (deposit_wallet=${dwInfo.address}, deployed=${dwInfo.deployed}, missing=${before.missing_ids.join(',')}).`)
          }
          const secureClient = opts.secureClient || await createPolymarketSecureClient(wallet, { walletMode: 'deposit_wallet', relayer })
          await secureClient.setupTradingApprovals()
          let clobSynced = false
          let clobSyncWarning = null
          try {
            await updateBalanceAllowance(secureClient, { assetType: AssetType.COLLATERAL })
            clobSynced = true
          } catch (err) {
            clobSyncWarning = redactSecrets(err?.message || String(err), collectExtraSecrets(wallet))
          }
          const [after, dwInfoAfter] = await Promise.all([
            readApprovalsSnapshot(viemPub, dwInfo.address, wallet.address),
            resolveDepositWalletInfo(viemPub, wallet.address)
          ])
          const approvalWarning = after.all_approved
            ? null
            : `Relayer setupTradingApprovals completed, but ${after.missing_ids.length} official approval(s) still missing on-chain: ${after.missing_ids.join(', ')}`
          return {
            ok: true,
            action,
            wallet_alias: wallet.alias,
            wallet_address: dwInfo.address,
            data: jsonSafe({
              ...walletMeta,
              deposit_wallet_deployed: dwInfoAfter.deployed || after.all_approved,
              approved: after.v2_core_approved,
              all_approved: after.all_approved,
              approval_warning: approvalWarning,
              clob_allowance_synced: clobSynced,
              clob_sync_warning: clobSyncWarning,
              approvals_after: after
            })
          }
        }

        const scope = String(params.scope || 'all').trim().toLowerCase()
        if (!['all', 'v2_minimal', 'neg_risk'].includes(scope)) {
          throw new Error(`invalid setup_approvals scope "${scope}" (expected all, v2_minimal, or neg_risk)`)
        }
        const includeNegRiskAdapter = params.include_neg_risk_adapter !== false
        const before = await readApprovalsSnapshot(viemPub, wallet.address)
        const byId = Object.fromEntries(before.items.map(it => [it.id, it]))
        const allIds = before.items.map(it => it.id)
        const targetIds = scope === 'v2_minimal'
          ? ['A1', 'A2']
          : scope === 'neg_risk'
            ? ['B3', 'B4']
            : includeNegRiskAdapter
              ? allIds
              : allIds.filter(id => id !== 'B3' && id !== 'B4')
        const neededItems = targetIds.map(id => byId[id]).filter(it => it && !it.approved)
        const polBal = BigInt(before.pol_wei)

        if (neededItems.length > 0) {
          let estWei = BigInt(neededItems.length) * 1_000_000_000_000_000n // 0.001 POL fallback per tx
          try {
            if (typeof viemPub.getGasPrice === 'function') {
              const gasPrice = BigInt(await viemPub.getGasPrice())
              const gasUnits = BigInt(neededItems.length) * 55_000n
              const dynamicEst = gasPrice * gasUnits
              if (dynamicEst > 0n) estWei = dynamicEst
            }
          } catch {
            // Keep conservative fallback estimate.
          }
          if (polBal === 0n || polBal < estWei) {
            const neededIds = neededItems.map(it => it.id).join(', ')
            throw new Error(`insufficient Polygon POL gas balance (current: ${before.pol_balance} POL, missing approvals: ${neededItems.length} [${neededIds}], estimated need: ~${formatEther(estWei)} POL); EOA wallets cannot use gasless Relayer and require POL on Polygon`)
          }
        }

        const secureClient = opts.secureClient || await createPolymarketSecureClient(wallet, { walletMode: 'eoa', relayer })
        const wc = opts.walletClient || createWalletClient({ account: wallet.account, chain: polygon, transport: http(rpc) })
        const txHashes = []

        const submitMissingItem = async (item) => {
          const hash = item.kind === 'erc20'
            ? await wc.writeContract({ address: item.token, abi: ERC20_ABI, functionName: 'approve', args: [item.spender, maxUint256] })
            : await wc.writeContract({ address: item.token, abi: ERC1155_ABI, functionName: 'setApprovalForAll', args: [item.spender, true] })
          txHashes.push(hash)
          const receipt = await viemPub.waitForTransactionReceipt({ hash })
          if (!receipt || receipt.status !== 'success') {
            return {
              ok: false,
              action,
              wallet_alias: wallet.alias,
              wallet_address: wallet.address,
              tx_hash: hash,
              error: `setup_approvals transaction ${hash} for ${item.id} reverted on-chain (status=${receipt?.status || 'unknown'})`,
              data: jsonSafe({
                ...walletMeta,
                scope,
                include_neg_risk_adapter: includeNegRiskAdapter,
                failed_item_id: item.id,
                tx_hashes: txHashes,
                receipt_status: receipt?.status || 'unknown'
              })
            }
          }
          return null
        }

        for (const item of neededItems) {
          const failure = await submitMissingItem(item)
          if (failure) return failure
        }

        let clobSynced = false
        let clobSyncWarning = null
        try {
          await updateBalanceAllowance(secureClient, { assetType: AssetType.COLLATERAL })
          clobSynced = true
        } catch (err) {
          clobSyncWarning = redactSecrets(err?.message || String(err), collectExtraSecrets(wallet))
        }

        const after = await readApprovalsSnapshot(viemPub, wallet.address)
        const afterMissingTargets = targetIds.filter(id => after.missing_ids.includes(id))
        const approvalWarning = afterMissingTargets.length === 0
          ? null
          : `EOA setup_approvals completed, but ${afterMissingTargets.length} target approval(s) still missing on-chain: ${afterMissingTargets.join(', ')}`
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: wallet.address,
          tx_hash: txHashes[txHashes.length - 1] || '',
          data: jsonSafe({
            ...walletMeta,
            approved: scope === 'neg_risk' ? after.neg_risk_adapter_approved : after.v2_core_approved,
            all_approved: after.all_approved,
            approval_warning: approvalWarning,
            scope,
            include_neg_risk_adapter: includeNegRiskAdapter,
            tx_hashes: txHashes,
            clob_allowance_synced: clobSynced,
            clob_sync_warning: clobSyncWarning,
            approvals_after: after
          })
        }
      }

      const secureClient = opts.secureClient || await createPolymarketSecureClient(wallet, { walletMode, relayer })
      const resolvedAddress = secureClient.account?.wallet || activeAddress

      if (action === 'place_limit_order') {
        const assetId = String(params.token_id || params.asset_id || params.assetId || '').trim()
        if (!assetId) throw new Error('token_id (or asset_id) is required')
        if (params.price === undefined || params.size === undefined) throw new Error('price and size are required')
        const orderReq = {
          assetId,
          side: parseOrderSide(params.side),
          price: params.price,
          size: params.size
        }
        if (params.post_only !== undefined) orderReq.postOnly = Boolean(params.post_only)
        if (params.expiration !== undefined) orderReq.expiration = Number(params.expiration)
        const resp = await secureClient.placeLimitOrder(orderReq)
        const orderId = String(resp?.orderID || resp?.orderId || resp?.id || '')
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, order_id: orderId, data: jsonSafe(resp) }
      }

      if (action === 'place_market_order') {
        const assetId = String(params.token_id || params.asset_id || params.assetId || '').trim()
        if (!assetId) throw new Error('token_id (or asset_id) is required')
        const side = parseOrderSide(params.side)
        const orderType = parseMarketOrderType(params.order_type)
        const orderReq = side === OrderSide.BUY
          ? {
              assetId,
              side,
              amount: params.amount,
              ...(params.max_spend !== undefined ? { maxSpend: params.max_spend } : {}),
              ...(params.max_price !== undefined ? { maxPrice: params.max_price } : {}),
              orderType
            }
          : {
              assetId,
              side,
              shares: sellShares(params),
              ...(params.min_price !== undefined ? { minPrice: params.min_price } : {}),
              orderType
            }
        const resp = await secureClient.placeMarketOrder(orderReq)
        const orderId = String(resp?.orderID || resp?.orderId || resp?.id || '')
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, order_id: orderId, data: jsonSafe(resp) }
      }

      if (action === 'cancel_order') {
        const orderId = String(params.order_id || params.orderId || '').trim()
        if (!orderId) throw new Error('order_id is required')
        const resp = await secureClient.cancelOrder({ orderId })
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, order_id: orderId, data: jsonSafe(resp) }
      }

      if (action === 'cancel_all_orders') {
        const resp = await secureClient.cancelAll()
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: resolvedAddress, data: jsonSafe(resp) }
      }

      if (action === 'split') {
        const conditionId = String(params.condition_id || params.conditionId || '').trim()
        if (!conditionId) throw new Error('condition_id is required')
        const amount = resolveBaseUnits(params, 'amount')
        const handle = await secureClient.splitPosition({ conditionId, amount })
        const outcome = await handle.wait()
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: resolvedAddress,
          tx_hash: handle.transactionHash || outcome?.transactionHash || '',
          data: jsonSafe(outcome)
        }
      }

      if (action === 'merge') {
        const conditionId = String(params.condition_id || params.conditionId || '').trim()
        if (!conditionId) throw new Error('condition_id is required')
        const amount = String(params.amount || 'max').trim() === 'max' ? 'max' : resolveBaseUnits(params, 'amount')
        const handle = await secureClient.mergePositions({ conditionId, amount })
        const outcome = await handle.wait()
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: resolvedAddress,
          tx_hash: handle.transactionHash || outcome?.transactionHash || '',
          data: jsonSafe(outcome)
        }
      }

      if (action === 'redeem') {
        const redeemReq = {}
        if (params.condition_id || params.conditionId) redeemReq.conditionId = String(params.condition_id || params.conditionId).trim()
        else if (params.market_id || params.marketId) redeemReq.marketId = String(params.market_id || params.marketId).trim()
        else if (params.position_id || params.positionId) redeemReq.positionId = String(params.position_id || params.positionId).trim()
        else throw new Error('condition_id, market_id, or position_id is required')
        const handle = await secureClient.redeemPositions(redeemReq)
        const outcome = await handle.wait()
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: resolvedAddress,
          tx_hash: handle.transactionHash || outcome?.transactionHash || '',
          data: jsonSafe(outcome)
        }
      }
    }

    throw new Error(`unhandled action "${action}" in mode "${mode}"`)
  } catch (err) {
    return {
      ok: false,
      action,
      wallet_alias: wallet?.alias || walletAlias,
      wallet_address: wallet?.address || '',
      error: redactSecrets(err?.message || String(err), collectExtraSecrets(wallet))
    }
  }
}

async function readStdin () {
  const chunks = []
  for await (const chunk of process.stdin) {
    chunks.push(chunk)
  }
  return Buffer.concat(chunks).toString('utf8')
}

async function main () {
  try {
    const raw = await readStdin()
    if (!raw.trim()) {
      process.stdout.write(JSON.stringify({ ok: false, action: '', error: 'empty stdin request' }) + '\n')
      process.exit(1)
    }
    const req = JSON.parse(raw)
    const result = await handleRequest(req)
    process.stdout.write(JSON.stringify(result) + '\n')
    process.exit(result.ok ? 0 : 1)
  } catch (err) {
    process.stdout.write(JSON.stringify({ ok: false, action: '', error: redactSecrets(err?.message || String(err)) }) + '\n')
    process.exit(1)
  }
}

function isMainModule () {
  try {
    const argvPath = process.argv[1]
    if (!argvPath) return false
    return fs.realpathSync(argvPath) === fs.realpathSync(fileURLToPath(import.meta.url))
  } catch {
    return false
  }
}

if (isMainModule()) {
  main()
}
