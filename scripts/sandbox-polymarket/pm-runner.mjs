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

import { createPublicClient, createSecureClient, OrderSide, OrderType, production } from '@polymarket/client'
import { privateKey as polymarketPrivateKeySigner } from '@polymarket/client/viem'
import { createPublicClient as createViemPublicClient, createWalletClient, formatEther, formatUnits, http, parseAbi, parseUnits } from 'viem'
import { mnemonicToAccount, privateKeyToAccount } from 'viem/accounts'
import { polygon } from 'viem/chains'

export const ENVELOPE_MAGIC = Buffer.from([0x42, 0x47, 0x57, 0x4b, 0x45, 0x59, 0x00, 0x01]) // "BGWKEY\x00\x01"

export const PORTFOLIO_ACTIONS = new Set([
  'list_wallets',
  'wallet_status',
  'get_my_positions',
  'list_open_orders',
  'list_trades',
  'preview_order'
])

export const TRADE_ACTIONS = new Set([
  'setup_approvals',
  'wrap_pusd',
  'unwrap_pusd',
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
  'function approve(address spender, uint256 amount) returns (bool)'
])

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
    if (sec && sec.length >= 8) {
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

function workspaceDir () {
  const ws = (process.env.AEGISS_WORKSPACE || '/workspace').trim()
  return fs.existsSync(ws) ? ws : process.cwd()
}

function libraryLatestDir () {
  const lib = (process.env.AEGISS_LIBRARY || '/library').trim()
  return path.join(lib, 'latest')
}

export function discoverWallets (extraRoots = []) {
  const roots = [libraryLatestDir(), workspaceDir(), ...extraRoots]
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
      if (!ent.isFile() && !ent.isSymbolicLink()) continue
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
    throw new Error('no EVM .bgwkey wallet found in /library/latest or /workspace')
  }
  const wanted = String(alias || '').trim().toLowerCase()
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

async function createEOASecureClient (wallet) {
  const rpc = getRpcUrl()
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

  // Explicitly pass wallet = signer address to operate in EOA self-custody mode (signature_type = 0).
  return createSecureClient({
    signer,
    wallet: wallet.address
  })
}

async function fetchFirstPage (paginated, limit = 50) {
  const page = await paginated.firstPage()
  const items = Array.isArray(page?.items)
    ? page.items
    : (Array.isArray(page?.data) ? page.data : (Array.isArray(page) ? page : []))
  return {
    items: items.slice(0, limit),
    has_more: Boolean(page?.hasMore),
    next_cursor: page?.nextCursor ?? null,
    total_count: page?.totalCount ?? null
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
    const rpc = getRpcUrl()
    const viemPub = createViemPublicClient({ chain: polygon, transport: http(rpc) })

    // Portfolio (read-only) actions
    if (mode === 'portfolio') {
      if (action === 'wallet_status') {
        const [polBal, usdceBal, usdcBal, pusdBal] = await Promise.all([
          viemPub.getBalance({ address: wallet.address }),
          viemPub.readContract({ address: USDC_E_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.readContract({ address: NATIVE_USDC_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] }),
          viemPub.readContract({ address: PUSD_ADDRESS, abi: ERC20_ABI, functionName: 'balanceOf', args: [wallet.address] })
        ])
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: wallet.address,
          data: {
            chain: 'polygon',
            chain_id: 137,
            signature_type: 0,
            mode: 'EOA',
            rpc_url: rpc,
            balances: {
              POL: formatEther(polBal),
              USDC_e: formatUnits(usdceBal, 6),
              USDC: formatUnits(usdcBal, 6),
              pUSD: formatUnits(pusdBal, 6)
            },
            contracts: {
              pUSD: PUSD_ADDRESS,
              USDC_e: USDC_E_ADDRESS,
              USDC: NATIVE_USDC_ADDRESS
            }
          }
        }
      }

      if (action === 'preview_order') {
        const pubClient = createPublicClient()
        const assetId = String(params.token_id || params.asset_id || params.assetId || '').trim()
        if (!assetId) throw new Error('token_id (or asset_id) is required')
        const side = parseOrderSide(params.side)
        const orderBook = await pubClient.fetchOrderBook({ tokenId: assetId })
        let estimatedPrice = null
        let notional = null
        if (params.amount !== undefined && params.amount !== '') {
          estimatedPrice = await pubClient.estimateMarketPrice({
            assetId,
            side,
            amount: Number(params.amount)
          })
          notional = Number(params.amount)
        } else if (params.price !== undefined && params.size !== undefined) {
          notional = Number(params.price) * Number(params.size)
          estimatedPrice = Number(params.price)
        }
        const bestBid = orderBook?.bids?.[0]?.price ?? null
        const bestAsk = orderBook?.asks?.[0]?.price ?? null
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: wallet.address,
          data: jsonSafe({
            asset_id: assetId,
            side,
            estimated_price: estimatedPrice,
            estimated_notional_usd: notional,
            best_bid: bestBid,
            best_ask: bestAsk,
            tick_size: orderBook?.tickSize ?? null,
            min_order_size: orderBook?.minOrderSize ?? null,
            neg_risk: orderBook?.negRisk ?? null,
            orderbook_top: {
              bids: (orderBook?.bids || []).slice(0, 5),
              asks: (orderBook?.asks || []).slice(0, 5)
            }
          })
        }
      }

      const secureClient = await createEOASecureClient(wallet)
      const limit = Math.min(Math.max(Number(params.limit || 50), 1), 200)

      if (action === 'get_my_positions') {
        const posReq = {}
        if (params.status) posReq.status = params.status
        if (params.condition_id) posReq.conditionId = params.condition_id
        const page = await fetchFirstPage(secureClient.listPositions(posReq), limit)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, data: jsonSafe(page) }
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
        const page = await fetchFirstPage(secureClient.listOpenOrders(reqObj), limit)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, data: jsonSafe(page) }
      }

      if (action === 'list_trades') {
        const reqObj = {}
        if (params.market) reqObj.market = String(params.market)
        if (params.token_id || params.asset_id) reqObj.assetId = String(params.token_id || params.asset_id)
        const page = await fetchFirstPage(secureClient.listAccountTrades(reqObj), limit)
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, data: jsonSafe(page) }
      }
    }

    // Trade (write) actions
    if (mode === 'trade') {
      if (action === 'wrap_pusd' || action === 'unwrap_pusd') {
        const wc = createWalletClient({ account: wallet.account, chain: polygon, transport: http(rpc) })
        const amount = resolveBaseUnits(params, 'amount')
        if (amount <= 0n) throw new Error('amount must be positive')
        const recipient = String(params.to || wallet.address).trim()

        if (action === 'wrap_pusd') {
          const onramp = String(params.onramp_address || process.env.POLYMARKET_ONRAMP_ADDRESS || DEFAULT_ONRAMP_ADDRESS).trim()
          const asset = String(params.asset || USDC_E_ADDRESS).trim()
          const paused = await viemPub.readContract({ address: onramp, abi: ONRAMP_ABI, functionName: 'paused', args: [asset] }).catch(() => false)
          if (paused) throw new Error(`CollateralOnramp is paused for asset ${asset}`)
          const allowance = await viemPub.readContract({ address: asset, abi: ERC20_ABI, functionName: 'allowance', args: [wallet.address, onramp] })
          let approveTx = null
          if (allowance < amount) {
            approveTx = await wc.writeContract({ address: asset, abi: ERC20_ABI, functionName: 'approve', args: [onramp, amount] })
            await viemPub.waitForTransactionReceipt({ hash: approveTx })
          }
          const wrapTx = await wc.writeContract({ address: onramp, abi: ONRAMP_ABI, functionName: 'wrap', args: [asset, recipient, amount] })
          await viemPub.waitForTransactionReceipt({ hash: wrapTx })
          return {
            ok: true,
            action,
            wallet_alias: wallet.alias,
            wallet_address: wallet.address,
            tx_hash: wrapTx,
            data: { approve_tx: approveTx, wrap_tx: wrapTx, onramp, asset, amount: amount.toString(), recipient }
          }
        }

        const offramp = String(params.offramp_address || process.env.POLYMARKET_OFFRAMP_ADDRESS || '').trim()
        if (!offramp) {
          throw new Error('unwrap_pusd requires POLYMARKET_OFFRAMP_ADDRESS env var or params.offramp_address')
        }
        const asset = String(params.asset || USDC_E_ADDRESS).trim()
        const unwrapTx = await wc.writeContract({ address: offramp, abi: OFFRAMP_ABI, functionName: 'unwrap', args: [asset, recipient, amount] })
        await viemPub.waitForTransactionReceipt({ hash: unwrapTx })
        return {
          ok: true,
          action,
          wallet_alias: wallet.alias,
          wallet_address: wallet.address,
          tx_hash: unwrapTx,
          data: { unwrap_tx: unwrapTx, offramp, asset, amount: amount.toString(), recipient }
        }
      }

      const secureClient = await createEOASecureClient(wallet)

      if (action === 'setup_approvals') {
        await secureClient.setupTradingApprovals()
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, data: { approved: true } }
      }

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
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, order_id: orderId, data: jsonSafe(resp) }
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
              shares: params.shares ?? params.size,
              ...(params.min_price !== undefined ? { minPrice: params.min_price } : {}),
              orderType
            }
        const resp = await secureClient.placeMarketOrder(orderReq)
        const orderId = String(resp?.orderID || resp?.orderId || resp?.id || '')
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, order_id: orderId, data: jsonSafe(resp) }
      }

      if (action === 'cancel_order') {
        const orderId = String(params.order_id || params.orderId || '').trim()
        if (!orderId) throw new Error('order_id is required')
        const resp = await secureClient.cancelOrder({ orderId })
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, order_id: orderId, data: jsonSafe(resp) }
      }

      if (action === 'cancel_all_orders') {
        const resp = await secureClient.cancelAll()
        return { ok: true, action, wallet_alias: wallet.alias, wallet_address: wallet.address, data: jsonSafe(resp) }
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
          wallet_address: wallet.address,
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
          wallet_address: wallet.address,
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
          wallet_address: wallet.address,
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
