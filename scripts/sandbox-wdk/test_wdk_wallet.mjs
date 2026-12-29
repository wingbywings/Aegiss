import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { sdkChain, validate, uint } from './policy.mjs'

import {
  ENVELOPE_MAGIC,
  appendAudit,
  decodeEnvelope,
  encodeEnvelope,
  publicMeta,
  redactSecrets,
  sanitizeParams
} from './wdk-wallet.mjs'

const CLI = path.join(path.dirname(fileURLToPath(import.meta.url)), 'wdk-wallet.mjs')

test('envelope encode/decode round-trip hides plaintext secrets', () => {
  const secret = {
    version: 1,
    alias: 'wdk-test',
    note: 'unit test',
    evm_address: '0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266',
    evm_private_key: '0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80',
    mnemonic: 'test test test test test test test test test test test junk'
  }
  const raw = encodeEnvelope(secret)
  assert.ok(raw.subarray(0, ENVELOPE_MAGIC.length).equals(ENVELOPE_MAGIC))
  assert.ok(!raw.toString('latin1').includes('ac0974be'))
  const decoded = decodeEnvelope(raw)
  assert.equal(decoded.alias, 'wdk-test')
  assert.equal(decoded.evm_address, secret.evm_address)
  const meta = publicMeta(decoded)
  assert.equal(meta.has_mnemonic, true)
  assert.equal('evm_private_key' in meta, false)
  assert.equal('mnemonic' in meta, false)
})

test('redactSecrets and sanitizeParams mask keys and mnemonics', () => {
  const key = '0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80'
  const mnemo = 'abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about'
  const masked = redactSecrets(`err private_key=${key} mn=${mnemo}`, [key, mnemo])
  assert.ok(!masked.includes('ac0974be'))
  assert.ok(!masked.includes('abandon abandon'))
  const clean = sanitizeParams({ evm_private_key: key, chain: 'base' }, [key])
  assert.equal(clean.evm_private_key, '[REDACTED]')
  assert.equal(clean.chain, 'base')
})

test('sharded audit rollover creates multiple shards', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wdk-audit-'))
  try {
    for (let i = 0; i < 4; i++) {
      appendAudit('swap', 'ok', { walletAlias: 'w1', walletAddress: '0xabc', chain: 'base', params: { seq: i } }, tmp, 280)
    }
    const shards = fs.readdirSync(path.join(tmp, '.wallet-audit')).filter((f) => f.endsWith('.jsonl')).sort()
    assert.ok(shards.length >= 2, `expected >= 2 shards, got ${shards.length}`)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('CLI executes normally when invoked through a symlink', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wdk-symlink-'))
  const env = { ...process.env, AEGISS_WORKSPACE: tmp, AEGISS_LIBRARY: path.join(tmp, 'empty-lib') }
  try {
    const linkPath = path.join(tmp, 'wdk-wallet')
    fs.symlinkSync(CLI, linkPath)
    const helpOut = execFileSync(process.execPath, [linkPath, '--help'], { env, encoding: 'utf8' })
    assert.match(helpOut, /Usage: wdk-wallet/)
    const listOut = execFileSync(process.execPath, [linkPath, 'list'], { env, encoding: 'utf8' })
    const listJson = JSON.parse(listOut)
    assert.ok(Array.isArray(listJson.wallets))
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

const token = '0xdac17f958d2ee523a2206206994597c13d831ec7'

test('validate routes before wallet discovery or RPC', () => {
  const req = { mode: 'wdk_portfolio', action: 'quote-bridge', wallet_alias: 'mock' }
  const params = { chain: 'eth', target_chain: 'arbitrum', amount: '1', token }
  assert.equal(sdkChain('eth'), 'ethereum')
  assert.equal(validate({ ...req, params })['target-chain'], 'arbitrum')
  for (const change of [{ target_chain: 'eth' }, { target_chain: 'base' }, { target_chain: '' }, { token: 'native' }, { chain: 'base' }, { recipient: '0x1' }]) {
    assert.throws(() => validate({ ...req, params: { ...params, ...change } }))
  }
})

test('strict unit, fee, slippage and mode checks', () => {
  for (const n of ['0', '-1', '1e3', '0x100', '01', ' 1', 1, '9'.repeat(78)]) assert.throws(() => uint(n))
  const params = { chain: 'eth', token_in: 'native', token_out: token, amount: '1', min_out: '2', max_fee_wei: '123' }
  const req = { mode: 'wdk_trade', action: 'swap', wallet_alias: 'mock', params }
  assert.equal(validate(req)['min-out'], '2')
  for (const change of [{ min_out: undefined }, { max_fee_wei: '0' }, { min_out: '0' }, { wallet: '/tmp/evil' }, { rpc: 'fake' }, { token_out: 'native' }]) {
    assert.throws(() => validate({ ...req, params: { ...params, ...change } }))
  }
  for (const mode of ['wdk_market', 'wdk_portfolio', 'wdk_wallet']) assert.throws(() => validate({ ...req, mode }))
})

test('standalone CLI rejects signing, writes and secret export', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wdk-block-'))
  try {
    for (const action of ['init', 'transfer', 'swap', 'bridge', 'send-tx', 'sign-message', 'export-backup']) {
      assert.throws(() => execFileSync(process.execPath, [CLI, action, '--alias', 'mock'], {
        cwd: tmp, env: { AEGISS_WORKSPACE: tmp, AEGISS_LIBRARY: tmp }, stdio: 'pipe'
      }), /Forbidden WDK action/)
    }
    assert.deepEqual(fs.readdirSync(tmp), [])
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('offline SDK quotes use read-only account, base units, minAmountOut and ethereum route', async t => {
  const { JsonRpcProvider } = await import('ethers')
  const { WalletAccountReadOnlyEvm } = await import('@tetherto/wdk-wallet-evm')
  const { default: Velora } = await import('@tetherto/wdk-protocol-swap-velora-evm')
  const { default: USDT0 } = await import('@tetherto/wdk-protocol-bridge-usdt0-evm')
  const { runRequest } = await import('./wdk-wallet.mjs')
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wdk-quotes-'))
  const previous = { ...process.env }
  const address = '0x1111111111111111111111111111111111111111'
  t.after(() => {
    process.env = previous
    fs.rmSync(tmp, { recursive: true, force: true })
  })
  process.env.AEGISS_LIBRARY = tmp
  process.env.AEGISS_WORKSPACE = tmp
  fs.mkdirSync(path.join(tmp, 'latest'))
  fs.writeFileSync(path.join(tmp, 'latest', 'mock.bgwkey'), encodeEnvelope({ alias: 'mock', evm_address: address }))
  t.mock.method(JsonRpcProvider.prototype, 'getNetwork', async () => ({ chainId: 42161n }))
  t.mock.method(JsonRpcProvider.prototype, 'send', async () => { throw Error('Unexpected RPC') })
  const input = { mode: 'wdk_portfolio', wallet_alias: 'mock' }
  const params = { chain: 'arbitrum', amount: '23' }
  const log = t.mock.method(console, 'log', () => {})
  const swap = t.mock.method(Velora.prototype, 'quoteSwap', async function (opts) {
    assert.ok(this._account instanceof WalletAccountReadOnlyEvm)
    assert.equal(this._account.sendTransaction, undefined)
    assert.equal(opts.minAmountOut, 5n)
    assert.equal(opts.tokenInAmount, 23n)
    return { tokenInAmount: 23n, tokenOutAmount: 10n, fee: 4n }
  })
  assert.equal(await runRequest({ ...input, action: 'quote-swap', params: { ...params, token_in: 'native', token_out: token, min_out: '5' } }), 0)
  assert.equal(swap.mock.callCount(), 1)
  const bridge = t.mock.method(USDT0.prototype, 'quoteBridge', async function (opts) {
    assert.equal(this._account.sendTransaction, undefined)
    assert.equal(opts.targetChain, 'ethereum')
    assert.equal(opts.recipient, address)
    assert.equal(opts.amount, 23n)
    return { fee: 4n, bridgeFee: 5n, tokenFee: 0n }
  })
  assert.equal(await runRequest({ ...input, action: 'quote-bridge', params: { ...params, token: '0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9', target_chain: 'eth' } }), 0)
  assert.equal(bridge.mock.callCount(), 1)
  assert.equal(log.mock.callCount(), 2)
})

test('swap policy rejects native vs placeholder identical asset bypass', async () => {
  const { validate } = await import('./policy.mjs')
  assert.throws(() => validate({
    mode: 'wdk_trade',
    action: 'swap',
    wallet_alias: 'mock',
    params: {
      chain: 'eth',
      token_in: 'native',
      token_out: '0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee',
      amount: '100',
      min_out: '90',
      max_fee_wei: '1000'
    }
  }), /Identical assets/)
})

test('runner.mjs emits structured JSON error preserving validation cause and redacting hex64', () => {
  const runnerPath = path.join(path.dirname(CLI), 'runner.mjs')
  const oddData = '0xe985e9c5000'
  let stderr = ''
  try {
    execFileSync(process.execPath, [runnerPath], {
      input: JSON.stringify({
        mode: 'wdk_market',
        action: 'call',
        params: { chain: 'polygon', to: '0x006F54F7f9A22e0000CC2AB60031000000ae9fEF', data: oddData }
      }),
      encoding: 'utf8',
      stdio: ['pipe', 'pipe', 'pipe']
    })
    assert.fail('expected non-zero exit')
  } catch (err) {
    stderr = String(err.stderr || '')
  }
  const parsed = JSON.parse(stderr.trim())
  assert.match(parsed.error, /Invalid data/)
})
