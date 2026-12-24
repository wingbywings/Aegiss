import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'
import { fileURLToPath } from 'node:url'
import { verifyMessage } from 'ethers'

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

test('CLI init and sign-message work with both mnemonic and legacy key-only wallets', () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'wdk-cli-'))
  const env = { ...process.env, AEGISS_WORKSPACE: tmp, AEGISS_LIBRARY: path.join(tmp, 'empty-lib') }
  try {
    const outPath = path.join(tmp, 'fresh.bgwkey')
    const initOut = execFileSync(process.execPath, [CLI, 'init', '--alias', 'fresh', '--out', outPath], { env, encoding: 'utf8' })
    const initJson = JSON.parse(initOut)
    assert.match(initJson.evm_address, /^0x[0-9a-fA-F]{40}$/)
    assert.equal(initJson.has_mnemonic, true)
    assert.equal('mnemonic' in initJson, false)
    assert.equal('evm_private_key' in initJson, false)

    const signOut = execFileSync(process.execPath, [CLI, 'sign-message', '--wallet', outPath, '--message', 'hello aegiss'], { env, encoding: 'utf8' })
    const signJson = JSON.parse(signOut)
    assert.equal(verifyMessage('hello aegiss', signJson.signature).toLowerCase(), initJson.evm_address.toLowerCase())

    // Legacy key-only envelope (Hardhat/Anvil #0 test vector)
    const legacyPath = path.join(tmp, 'legacy.bgwkey')
    fs.writeFileSync(legacyPath, encodeEnvelope({
      version: 1,
      alias: 'legacy',
      evm_address: '0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266',
      evm_private_key: '0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80'
    }))
    const legacySignOut = execFileSync(process.execPath, [CLI, 'sign-message', '--wallet', legacyPath, '--message', 'legacy check'], { env, encoding: 'utf8' })
    const legacySignJson = JSON.parse(legacySignOut)
    assert.equal(verifyMessage('legacy check', legacySignJson.signature), '0xf39Fd6e51aad88F6F4ce6aB8827279cffFb92266')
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
