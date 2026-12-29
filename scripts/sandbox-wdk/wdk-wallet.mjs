#!/usr/bin/env node
/**
 * wdk-wallet: Self-custodial EVM wallet CLI powered by Tether WDK SDK for Aegiss sandboxes.
 *
 * - Compatible with Go internal/wallet/envelope.go binary format (BGWKEY\x00\x01 + zlib JSON).
 * - Supports both BIP-39 mnemonic wallets and legacy EVM-private-key-only .bgwkey wallets.
 * - Decrypts secrets strictly in memory via WDK MemorySafeSigningKey and disposes on exit.
 * - Never prints raw private keys or mnemonics to stdout/stderr or audit logs.
 * - Logs every operation to sharded JSONL under /workspace/.wallet-audit/audit-YYYY-MM-DD-NNN.jsonl.
 */

import crypto from 'node:crypto'
import fs from 'node:fs'
import path from 'node:path'
import zlib from 'node:zlib'
import { fileURLToPath } from 'node:url'

import { sdkChain, validate } from './policy.mjs'
import { Contract, Interface, JsonRpcProvider, formatUnits, verifyMessage } from 'ethers'
import { WalletAccountEvm, WalletAccountReadOnlyEvm } from '@tetherto/wdk-wallet-evm'
import { PrivateKeySignerEvm } from '@tetherto/wdk-wallet-evm/signers'
import VeloraProtocolEvm from '@tetherto/wdk-protocol-swap-velora-evm'
import Usdt0ProtocolEvm from '@tetherto/wdk-protocol-bridge-usdt0-evm'

export const ENVELOPE_MAGIC = Buffer.from([0x42, 0x47, 0x57, 0x4b, 0x45, 0x59, 0x00, 0x01]) // "BGWKEY\x00\x01"
const DEFAULT_AUDIT_MAX_BYTES = Number(process.env.WDK_AUDIT_MAX_BYTES || 2 * 1024 * 1024)
const NATIVE_PLACEHOLDER = '0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee'

const ERC20_META_ABI = [
  'function decimals() view returns (uint8)',
  'function symbol() view returns (string)',
  'function balanceOf(address owner) view returns (uint256)'
]

const CHAINS = {
  eth: {
    name: 'eth',
    chainId: 1,
    nativeSymbol: 'ETH',
    rpcEnv: 'WDK_RPC_ETH',
    defaultRpc: 'https://ethereum-rpc.publicnode.com'
  },
  base: {
    name: 'base',
    chainId: 8453,
    nativeSymbol: 'ETH',
    rpcEnv: 'WDK_RPC_BASE',
    defaultRpc: 'https://base-rpc.publicnode.com'
  },
  arbitrum: {
    name: 'arbitrum',
    chainId: 42161,
    nativeSymbol: 'ETH',
    rpcEnv: 'WDK_RPC_ARBITRUM',
    defaultRpc: 'https://arbitrum-one-rpc.publicnode.com'
  },
  optimism: {
    name: 'optimism',
    chainId: 10,
    nativeSymbol: 'ETH',
    rpcEnv: 'WDK_RPC_OPTIMISM',
    defaultRpc: 'https://optimism-rpc.publicnode.com'
  },
  polygon: {
    name: 'polygon',
    chainId: 137,
    nativeSymbol: 'POL',
    rpcEnv: 'WDK_RPC_POLYGON',
    defaultRpc: 'https://polygon-bor-rpc.publicnode.com'
  },
  bsc: {
    name: 'bsc',
    chainId: 56,
    nativeSymbol: 'BNB',
    rpcEnv: 'WDK_RPC_BSC',
    defaultRpc: 'https://bsc-rpc.publicnode.com'
  }
}

const CHAIN_ALIASES = {
  ethereum: 'eth',
  mainnet: 'eth',
  arb: 'arbitrum',
  op: 'optimism',
  matic: 'polygon',
  bnb: 'bsc'
}

const RE_HEX64 = /\b(?:0x)?[0-9a-fA-F]{64}\b/g
const RE_KV_SECRET = /(private[_-]?key|mnemonic|seed[_-]?phrase|secret[_-]?key)\s*[:=]\s*["']?[^\s"',}]+["']?/gi
const RE_SHARD = /^audit-(\d{4}-\d{2}-\d{2})-(\d{3,})\.jsonl$/

function normalizeChain (raw) {
  const k = String(raw || 'eth').trim().toLowerCase()
  const name = CHAIN_ALIASES[k] || k
  const cfg = CHAINS[name]
  if (!cfg) {
    throw new Error(`Unsupported chain "${raw}". Supported: ${Object.keys(CHAINS).join(', ')}`)
  }
  return cfg
}

function getRpcUrl (chainCfg) {
  return (process.env[chainCfg.rpcEnv] || '').trim() || chainCfg.defaultRpc
}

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

export function sanitizeParams (params = {}, extraSecrets = []) {
  const cleaned = {}
  for (const [k, v] of Object.entries(params)) {
    const lk = k.toLowerCase()
    if (lk.includes('private') || lk.includes('mnemonic') || lk.includes('secret') || lk.includes('seed')) {
      cleaned[k] = '[REDACTED]'
    } else if (typeof v === 'string') {
      cleaned[k] = redactSecrets(v, extraSecrets)
    } else if (v !== undefined) {
      cleaned[k] = v
    }
  }
  return cleaned
}

export function safeFilename (alias) {
  const s = String(alias || '').trim().toLowerCase()
  let out = ''
  let lastDash = false
  for (const ch of s) {
    if ((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
      out += ch
      lastDash = false
    } else if (ch === '-' || ch === '_' || /\s/.test(ch)) {
      if (out.length > 0 && !lastDash) {
        out += '-'
        lastDash = true
      }
    }
  }
  const clean = out.replace(/^[-_]+|[-_]+$/g, '') || 'wallet'
  return clean.slice(0, 64) + '.bgwkey'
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

export function publicMeta (data, filePath) {
  const meta = {
    alias: String(data.alias || ''),
    note: String(data.note || ''),
    evm_address: String(data.evm_address || ''),
    sol_address: String(data.sol_address || ''),
    has_mnemonic: Boolean(data.mnemonic),
    has_evm_key: Boolean(data.evm_private_key),
    created_at: String(data.created_at || '')
  }
  if (filePath) meta.path = String(filePath)
  return meta
}

function jsonSafe (val) {
  return JSON.parse(JSON.stringify(val, (_k, v) => (typeof v === 'bigint' ? v.toString() : v)))
}

function workspaceDir () {
  const ws = process.env.AEGISS_WORKSPACE || '/workspace'
  return fs.existsSync(ws) ? ws : process.cwd()
}

function libraryLatestDir () {
  const lib = process.env.AEGISS_LIBRARY || '/library'
  return path.join(lib, 'latest')
}

export function auditDir (baseWs = workspaceDir()) {
  return path.join(baseWs, '.wallet-audit')
}

function activeShardPath (day, extraBytes, maxBytes = DEFAULT_AUDIT_MAX_BYTES, baseWs = workspaceDir()) {
  const dir = auditDir(baseWs)
  fs.mkdirSync(dir, { recursive: true })
  let maxIdx = 0
  for (const name of fs.readdirSync(dir)) {
    const m = RE_SHARD.exec(name)
    if (m && m[1] === day) {
      maxIdx = Math.max(maxIdx, Number(m[2]))
    }
  }
  if (maxIdx === 0) return path.join(dir, `audit-${day}-001.jsonl`)
  const current = path.join(dir, `audit-${day}-${String(maxIdx).padStart(3, '0')}.jsonl`)
  if (fs.existsSync(current) && fs.statSync(current).size + extraBytes > maxBytes) {
    return path.join(dir, `audit-${day}-${String(maxIdx + 1).padStart(3, '0')}.jsonl`)
  }
  return current
}

export function appendAudit (action, status, opts = {}, baseWs = workspaceDir(), maxBytes = DEFAULT_AUDIT_MAX_BYTES) {
  const now = new Date()
  const day = now.toISOString().slice(0, 10)
  const event = {
    event_id: crypto.randomUUID(),
    timestamp: now.toISOString().replace(/\.\d{3}Z$/, 'Z'),
    action,
    wallet_alias: opts.walletAlias || '',
    wallet_address: opts.walletAddress || '',
    chain: opts.chain || '',
    params: sanitizeParams(opts.params || {}, opts.extraSecrets || []),
    status,
    tx_hash: opts.txHash || '',
    order_id: opts.orderId || '',
    duration_ms: opts.durationMs || 0,
    error: redactSecrets(opts.error || '', opts.extraSecrets || []),
    source: process.env.AEGISS_SANDBOX_OWNER || 'wdk-sandbox'
  }
  const line = Buffer.from(JSON.stringify(event) + '\n', 'utf8')
  const shard = activeShardPath(day, line.length, maxBytes, baseWs)
  fs.appendFileSync(shard, line, { mode: 0o600 })
  try {
    fs.chmodSync(shard, 0o600)
  } catch {}
  return shard
}

export function discoverWallets (extraRoots = []) {
  const roots = [libraryLatestDir(), ...extraRoots]
  const seen = new Set()
  const found = []
  for (const root of roots) {
    if (!root || !fs.existsSync(root)) continue
    let files = []
    try {
      files = fs.readdirSync(root).filter((f) => f.toLowerCase().endsWith('.bgwkey')).sort()
    } catch {
      continue
    }
    for (const f of files) {
      const full = path.join(root, f)
      let real = full
      try {
        real = fs.realpathSync(full)
      } catch {
        continue
      }
      if (seen.has(real)) continue
      try {
        const st = fs.lstatSync(full)
        if (!st.isFile()) continue
        const data = decodeEnvelope(fs.readFileSync(full))
        seen.add(real)
        found.push({ path: full, data })
      } catch {
        continue
      }
    }
  }
  return found
}

function resolveWallet (alias) {
  const wallets = discoverWallets()
  if (alias) {
    const low = alias.trim().toLowerCase()
    const matches = wallets.filter((w) => String(w.data.alias || '').trim().toLowerCase() === low)
    if (matches.length > 1) throw Error('Ambiguous wallet alias')
    const match = matches[0]
    if (!match) throw new Error(`wallet alias not found: ${alias}`)
    return match
  }
  if (wallets.length > 1) throw Error('Specify wallet_alias')
  if (wallets.length === 1) return wallets[0]
  throw new Error('no wallet found in the dedicated wallet library')
}

function extractSecrets (data) {
  return [data.evm_private_key, data.sol_private_key, data.mnemonic].filter((s) => typeof s === 'string' && s.length > 0)
}

function openEvmAccount (data, cfg) {
  if (data.mnemonic && String(data.mnemonic).trim()) {
    return new WalletAccountEvm(String(data.mnemonic).trim(), cfg)
  }
  if (data.evm_private_key && String(data.evm_private_key).trim()) {
    const signer = new PrivateKeySignerEvm(String(data.evm_private_key).trim())
    return new WalletAccountEvm(signer, { ...cfg, shouldWipeSignerOnDisposal: true })
  }
  throw new Error(`wallet "${data.alias}" has neither mnemonic nor evm_private_key`)
}

function isNativeToken (token) {
  if (!token) return true
  const low = String(token).trim().toLowerCase()
  return low === '' || low === 'native' || low === NATIVE_PLACEHOLDER || low === '0x0000000000000000000000000000000000000000'
}

function parseFlags (argv) {
  const positional = []
  const flags = Object.create(null)
  for (let i = 0; i < argv.length; i++) {
    const tok = argv[i]
    if (tok.startsWith('--')) {
      const field = tok.slice(2).split('=')[0]
      if (!/^[a-z][a-z0-9-]*$/.test(field) || Object.hasOwn(flags, field)) throw Error('Invalid or duplicate CLI option')
      const eq = tok.indexOf('=')
      if (eq > 0) {
        flags[tok.slice(2, eq)] = tok.slice(eq + 1)
      } else {
        const key = tok.slice(2)
        const next = argv[i + 1]
        if (next !== undefined && !next.startsWith('--')) {
          flags[key] = next
          i++
        } else {
          flags[key] = true
        }
      }
    } else {
      positional.push(tok)
    }
  }
  return { positional, flags }
}

function printUsage () {
  console.log(`Usage: wdk-wallet <command> [options]

Tether WDK EVM wallet CLI for Aegiss (no API key required).
Supported chains: ${Object.keys(CHAINS).join(', ')}

Commands:
  chains, list, address, balance, tx-status, call
  quote-transfer, quote-swap, quote-bridge

Read-only CLI. Signing requires a native WDK tool. Amounts are base units.
Use --chain explicitly. Quotes use --alias and --amount.`)
}

function outputJson (obj) {
  console.log(JSON.stringify(jsonSafe(obj), null, 2))
}

// Only the stdin runner is copied to the signing image. Keep private material
// unopened until the route and its exact, bounded quote have been verified.
async function isolatedBridge (req) {
  const { bridgePolicy, lookupBridge, prepareBridge } = await import('./fast-bridge.mjs')
  const route=bridgePolicy(req)
  const src=normalizeChain(route.from)
  const dst=normalizeChain(route.to)
  const source=new JsonRpcProvider(getRpcUrl(src))
  const target=new JsonRpcProvider(getRpcUrl(dst))
  let signer
  try {
    const [a,b]=await Promise.all([source.getNetwork(),target.getNetwork()])
    if (a.chainId!==BigInt(src.chainId) || b.chainId!==BigInt(dst.chainId)) throw Error('Bridge network mismatch')
    const { data }=resolveWallet(req.wallet_alias)
    const owner=data.evm_address
    const meta={walletAlias:req.wallet_alias,walletAddress:owner,chain:src.name}
    if (req.action==='bridge-proof') {
      outputJson(await lookupBridge(route,owner,source,target))
      return 0
    }
    const ro=new WalletAccountReadOnlyEvm(owner,{provider:source})
    const quote=await prepareBridge(route,owner,source,target,ro)
    if (req.action==='bridge-preview') {
      outputJson({total_fee_wei:quote.total,received:quote.received})
      return 0
    }
    signer=openEvmAccount(data,{provider:source,chainId:src.chainId,transactionMaxFee:quote.gasCap})
    if ((await signer.getAddress()).toLowerCase()!==owner.toLowerCase()) throw Error('Bridge signer mismatch')
    if (Date.now()>=Number(req.params.expires_ms)) throw Error('Expired bridge authorization')
    const result=await signer.sendTransaction(quote.tx)
    try { appendAudit('bridge_submit','ok',{...meta,txHash:result.hash,params:{amount:req.params.amount,target_chain:dst.name}}) } catch {}
    outputJson({state:'in_transit',tx_hash:result.hash,total_fee_wei:result.fee+quote.tx.value})
    return 0
  } finally {
    signer?.dispose()
    source.destroy()
    target.destroy()
  }
}

export async function runRequest (request) {
  if (request.mode==='wdk_fast_bridge') return isolatedBridge(request)
  const flags = validate(request)
  const cmd = request.action
  const start = Date.now()
  if (cmd === 'chains') {
    outputJson({ chains: Object.values(CHAINS).map(({ name, chainId, nativeSymbol }) => ({ name, chainId, nativeSymbol })) })
    return 0
  }

  if (cmd === 'list') {
    outputJson({ wallets: discoverWallets().map((w) => publicMeta(w.data, w.path)) })
    return 0
  }

  if (cmd === 'address') {
    const w = resolveWallet(flags.alias)
    const meta = publicMeta(w.data, w.path)
    appendAudit('address', 'ok', { walletAlias: meta.alias, walletAddress: meta.evm_address, params: { path: w.path } })
    outputJson(meta)
    return 0
  }

  if (cmd === 'balance') {
    const chain = normalizeChain(flags.chain)
    const rpcUrl = getRpcUrl(chain)
    let addr = String(flags.address || '').trim()
    let walletAlias = ''
    if (!addr) {
      const w = resolveWallet(flags.alias)
      addr = w.data.evm_address
      walletAlias = w.data.alias
    }
    const provider = new JsonRpcProvider(rpcUrl)
    if ((await provider.getNetwork()).chainId !== BigInt(chain.chainId)) throw Error('RPC chain mismatch')
    const ro = new WalletAccountReadOnlyEvm(addr, { provider })
    const token = flags.token ? String(flags.token).trim() : ''
    let result
    if (isNativeToken(token)) {
      const bal = await ro.getBalance()
      result = {
        chain: chain.name,
        chain_id: chain.chainId,
        address: addr,
        wallet_alias: walletAlias,
        symbol: chain.nativeSymbol,
        balance_wei: bal.toString(),
        balance: formatUnits(bal, 18),
        source: 'wdk_rpc'
      }
    } else {
      const erc = new Contract(token, ERC20_META_ABI, provider)
      const [bal, dec, sym] = await Promise.all([
        ro.getTokenBalance(token),
        erc.decimals().then((d) => Number(d)),
        erc.symbol().catch(() => 'TOKEN')
      ])
      result = {
        chain: chain.name,
        chain_id: chain.chainId,
        address: addr,
        wallet_alias: walletAlias,
        token,
        symbol: sym,
        decimals: dec,
        balance_raw: bal.toString(),
        balance: formatUnits(bal, dec),
        source: 'wdk_rpc'
      }
    }
    appendAudit('balance', 'ok', {
      walletAlias,
      walletAddress: addr,
      chain: chain.name,
      params: { token: token || 'native', rpc: chain.name },
      durationMs: Date.now() - start
    })
    outputJson(result)
    return 0
  }

  if (cmd === 'tx-status') {
    const chain = normalizeChain(flags.chain)
    const hash = String(flags.hash || '').trim()
    if (!hash) throw new Error('--hash is required')
    const provider = new JsonRpcProvider(getRpcUrl(chain))
    if ((await provider.getNetwork()).chainId !== BigInt(chain.chainId)) throw Error('RPC chain mismatch')
    const [receipt, latestBlock] = await Promise.all([
      provider.getTransactionReceipt(hash),
      provider.getBlockNumber()
    ])
    const res = receipt
      ? {
          chain: chain.name,
          tx_hash: hash,
          status: receipt.status === 1 ? 'confirmed' : 'reverted',
          block_number: receipt.blockNumber,
          confirmations: Math.max(0, latestBlock - receipt.blockNumber + 1),
          gas_used: receipt.gasUsed.toString()
        }
      : { chain: chain.name, tx_hash: hash, status: 'pending' }
    appendAudit('tx_status', 'ok', { chain: chain.name, txHash: hash, params: { status: res.status }, durationMs: Date.now() - start })
    outputJson(res)
    return 0
  }

  if (cmd === 'call') {
    const chain = normalizeChain(flags.chain)
    const to = String(flags.to || '').trim()
    if (!to) throw new Error('--to is required')
    let data = flags.data ? String(flags.data).trim() : ''
    let iface = null
    if (!data && flags['abi-sig']) {
      const sig = String(flags['abi-sig']).trim()
      iface = new Interface([`function ${sig}`])
      const args = flags.args ? JSON.parse(String(flags.args)) : []
      const fnName = sig.split('(')[0].replace(/^view\s+/, '').trim()
      data = iface.encodeFunctionData(fnName, args)
    }
    const provider = new JsonRpcProvider(getRpcUrl(chain))
    if ((await provider.getNetwork()).chainId !== BigInt(chain.chainId)) throw Error('RPC chain mismatch')
    const raw = await provider.call({ to, data: data || '0x' })
    const res = { chain: chain.name, to, result_hex: raw }
    if (iface) {
      try {
        const fnName = String(flags['abi-sig']).split('(')[0].trim()
        res.decoded = iface.decodeFunctionResult(fnName, raw)
      } catch {}
    }
    appendAudit('contract_call', 'ok', { chain: chain.name, params: { to, data: (data || '0x').slice(0, 66) }, durationMs: Date.now() - start })
    outputJson(res)
    return 0
  }

  // Quotes use an address-only account. Signing is confined to approved writes.
  const w = resolveWallet(flags.alias)
  if (!/^0x[0-9a-f]{40}$/i.test(w.data.evm_address)) throw Error('Missing wallet address')
  const secrets = cmd.startsWith('quote-') ? [] : extractSecrets(w.data)
  let account = null
  const auditMeta = { walletAlias: w.data.alias, walletAddress: w.data.evm_address, extraSecrets: secrets }

  try {
    if (cmd === 'sign-message') {
      const msg = String(flags.message ?? '')
      if (!msg) throw new Error('--message is required')
      account = openEvmAccount(w.data, {})
      if ((await account.getAddress()).toLowerCase() !== w.data.evm_address.toLowerCase()) throw Error('Signer mismatch')
      const signature = await account.sign(msg)
      const addr = await account.getAddress()
      appendAudit('sign_message', 'ok', { ...auditMeta, walletAddress: addr, params: { message_len: msg.length }, durationMs: Date.now() - start })
      outputJson({ alias: w.data.alias, address: addr, message: msg, signature })
      return 0
    }

    const chain = normalizeChain(flags.chain)
    const rpcUrl = getRpcUrl(chain)
    const provider = new JsonRpcProvider(rpcUrl)
    if ((await provider.getNetwork()).chainId !== BigInt(chain.chainId)) throw Error('RPC chain mismatch')
    const limit = flags['max-fee-wei'] ? BigInt(flags['max-fee-wei']) : undefined
    account = cmd.startsWith('quote-')
      ? new WalletAccountReadOnlyEvm(w.data.evm_address, { provider })
      : openEvmAccount(w.data, { provider, chainId: chain.chainId, transactionMaxFee: limit, transferMaxFee: limit })
    const addr = await account.getAddress()
    if (addr.toLowerCase() !== w.data.evm_address.toLowerCase()) throw Error('Signer mismatch')
    auditMeta.walletAddress = addr
    auditMeta.chain = chain.name

    if (cmd === 'quote-transfer' || cmd === 'transfer') {
      const to = String(flags.to || '').trim()
      if (!to || flags.amount === undefined) throw new Error('--to and --amount are required')
      const token = flags.token ? String(flags.token).trim() : ''
      const amount = BigInt(flags.amount)
      const txOpts = isNativeToken(token)
        ? { to, value: amount }
        : { token, recipient: to, amount }
      if (cmd === 'quote-transfer') {
        const quote = isNativeToken(token)
          ? await account.quoteSendTransaction({ to, value: amount })
          : await account.quoteTransfer(txOpts)
        const out = { chain: chain.name, from: addr, to, token: token || 'native', amount_base: amount.toString(), fee_wei: quote.fee.toString(), fee_native: formatUnits(quote.fee, 18) }
        appendAudit('quote_transfer', 'ok', { ...auditMeta, params: out, durationMs: Date.now() - start })
        outputJson(out)
        return 0
      }
      const preview = isNativeToken(token) ? await account.quoteSendTransaction(txOpts) : await account.quoteTransfer(txOpts)
      if (preview.fee > limit) throw Error('Transfer fee exceeds limit')
      const res = isNativeToken(token)
        ? await account.sendTransaction({ to, value: amount })
        : await account.transfer(txOpts)
      const out = { chain: chain.name, from: addr, to, token: token || 'native', amount_base: amount.toString(), tx_hash: res.hash, fee_wei: res.fee.toString() }
      try { appendAudit('transfer', 'ok', { ...auditMeta, txHash: res.hash, params: out, durationMs: Date.now() - start }) } catch {}
      outputJson(out)
      return 0
    }

    if (cmd === 'quote-swap' || cmd === 'swap') {
      const tokenIn = String(flags['token-in'] || '').trim()
      const tokenOut = String(flags['token-out'] || '').trim()
      const amountStr = flags.amount
      if (!tokenIn || !tokenOut || amountStr === undefined) {
        throw new Error('--token-in, --token-out, and --amount (base units) are required')
      }
      const velora = new VeloraProtocolEvm(account, { swapMaxFee: limit })
      const opts = {
        tokenIn: isNativeToken(tokenIn) ? NATIVE_PLACEHOLDER : tokenIn,
        tokenOut: isNativeToken(tokenOut) ? NATIVE_PLACEHOLDER : tokenOut,
        tokenInAmount: BigInt(amountStr)
      }
      if (flags['min-out']) opts.minAmountOut = BigInt(flags['min-out'])
      if (flags.to) opts.to = String(flags.to)
      if (cmd === 'quote-swap') {
        const q = await velora.quoteSwap(opts)
        const out = { chain: chain.name, from: addr, token_in: opts.tokenIn, token_out: opts.tokenOut, token_in_amount: q.tokenInAmount.toString(), token_out_amount: q.tokenOutAmount.toString(), fee_wei: q.fee.toString() }
        appendAudit('quote_swap', 'ok', { ...auditMeta, params: out, durationMs: Date.now() - start })
        outputJson(out)
        return 0
      }
      const preview = await velora.quoteSwap(opts)
      if (preview.tokenInAmount !== opts.tokenInAmount || preview.tokenOutAmount < opts.minAmountOut || preview.fee >= limit) throw Error('Swap quote outside limits')
      const r = await velora.swap(opts)
      const out = { chain: chain.name, from: addr, token_in: opts.tokenIn, token_out: opts.tokenOut, token_in_amount: r.tokenInAmount.toString(), token_out_amount: r.tokenOutAmount.toString(), fee_wei: r.fee.toString(), tx_hash: r.hash }
      try { appendAudit('swap', 'ok', { ...auditMeta, txHash: r.hash, params: out, durationMs: Date.now() - start }) } catch {}
      outputJson(out)
      return 0
    }

    if (cmd === 'quote-bridge' || cmd === 'bridge') {
      const targetChain = normalizeChain(flags['target-chain'])
      const token = String(flags.token || '').trim()
      const amountStr = flags.amount
      const recipient = String(flags.recipient || addr).trim()
      if (!token || amountStr === undefined) {
        throw new Error('--chain, --target-chain, --token, and --amount (base units) are required')
      }
      const usdt0 = new Usdt0ProtocolEvm(account, { bridgeMaxFee: limit })
      const opts = { targetChain: sdkChain(targetChain.name), recipient, token, amount: BigInt(amountStr) }
      if (cmd === 'quote-bridge') {
        const q = await usdt0.quoteBridge(opts)
        const out = { chain: chain.name, target_chain: targetChain.name, token, recipient, amount: amountStr.toString(), fee_wei: q.fee.toString(), bridge_fee_wei: q.bridgeFee.toString(), token_fee: q.tokenFee.toString() }
        appendAudit('quote_bridge', 'ok', { ...auditMeta, params: out, durationMs: Date.now() - start })
        outputJson(out)
        return 0
      }
      const preview = await usdt0.quoteBridge(opts)
      if (preview.fee + preview.bridgeFee >= limit || preview.tokenFee > BigInt(flags['max-token-fee'])) throw Error('Bridge quote outside limits')
      const r = await usdt0.bridge(opts)
      const out = { chain: chain.name, target_chain: targetChain.name, token, recipient, amount: amountStr.toString(), tx_hash: r.hash, fee_wei: r.fee.toString(), bridge_fee_wei: r.bridgeFee.toString(), token_fee: r.tokenFee.toString() }
      try { appendAudit('bridge', 'ok', { ...auditMeta, txHash: r.hash, params: out, durationMs: Date.now() - start }) } catch {}
      outputJson(out)
      return 0
    }

    if (cmd === 'send-tx') {
      const to = String(flags.to || '').trim()
      if (!to) throw new Error('--to is required')
      const tx = {
        to,
        data: flags.data ? String(flags.data).trim() : '0x',
        value: flags.value !== undefined ? BigInt(flags.value) : 0n
      }
      const preview = await account.quoteSendTransaction(tx)
      if (preview.fee > limit) throw Error('Fee exceeds limit')
      const res = await account.sendTransaction(tx)
      const out = { chain: chain.name, from: addr, to, tx_hash: res.hash, fee_wei: res.fee.toString() }
      try { appendAudit('send_tx', 'ok', { ...auditMeta, txHash: res.hash, params: out, durationMs: Date.now() - start }) } catch {}
      outputJson(out)
      return 0
    }

    throw new Error(`Unknown command: ${cmd}`)
  } catch (err) {
    const detail = redactSecrets(err?.message || String(err), secrets).trim()
    const msg = detail ? detail.slice(0, 400) : 'WDK operation failed. Check parameters, limits, allowances and RPC availability.'
    appendAudit(cmd.replaceAll('-', '_'), 'error', { ...auditMeta, error: msg, durationMs: Date.now() - start })
    console.error(JSON.stringify({ error: msg }))
    return 1
  } finally {
    if (account && typeof account.dispose === 'function') {
      try { account.dispose() } catch {}
    }
  }
}

export { verifyMessage }

function isMainModule () {
  if (!process.argv[1]) return false
  try {
    return fs.realpathSync(process.argv[1]) === fs.realpathSync(fileURLToPath(import.meta.url))
  } catch {
    return path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)
  }
}

async function main () {
  const [, , action, ...args] = process.argv
  if (!action || ['-h','--help','help'].includes(action)) {
    printUsage()
    return 0
  }
  const { positional, flags } = parseFlags(args)
  if (positional.length) throw Error('Invalid arguments')
  const { alias, ...params } = flags
  const mode = alias || ['list', 'address'].includes(action) || action.startsWith('quote-') ? 'wdk_portfolio' : 'wdk_market'
  return runRequest({ mode, action, wallet_alias: alias, params })
}

if (isMainModule()) {
  main()
    .then((code) => process.exit(code))
    .catch((err) => {
      console.error(JSON.stringify({ error: redactSecrets(err?.message || String(err)) }))
      process.exit(1)
    })
}
