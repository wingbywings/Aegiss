import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'

import {
  decodeEnvelope,
  discoverWallets,
  encodeEnvelope,
  handleRequest,
  redactSecrets,
  validateRequest
} from './pm-runner.mjs'

const TEST_PK = '0xac0974bec39a17e36ba4a6b4d238ff944bacb478cbed5efcae784d7bf4f2ff80'
const TEST_MNEMONIC = 'test test test test test test test test test test test junk'

test('decodeEnvelope round-trips evm_private_key and mnemonic wallets', () => {
  const bufKey = encodeEnvelope({ alias: 'pm-key', evm_private_key: TEST_PK })
  const decodedKey = decodeEnvelope(bufKey)
  assert.equal(decodedKey.alias, 'pm-key')
  assert.equal(decodedKey.evm_private_key, TEST_PK)

  const bufMn = encodeEnvelope({ alias: 'pm-mn', mnemonic: TEST_MNEMONIC })
  const decodedMn = decodeEnvelope(bufMn)
  assert.equal(decodedMn.alias, 'pm-mn')
  assert.equal(decodedMn.mnemonic, TEST_MNEMONIC)
})

test('validateRequest enforces strict mode isolation', () => {
  assert.doesNotThrow(() => validateRequest({ mode: 'portfolio', action: 'list_wallets' }))
  assert.doesNotThrow(() => validateRequest({ mode: 'portfolio', action: 'preview_order' }))
  assert.doesNotThrow(() => validateRequest({ mode: 'trade', action: 'place_limit_order' }))

  for (const forbidden of ['setup_approvals', 'place_limit_order', 'place_market_order', 'cancel_order', 'split', 'merge', 'redeem']) {
    assert.throws(
      () => validateRequest({ mode: 'portfolio', action: forbidden }),
      /not allowed in portfolio/
    )
  }

  for (const wrongMode of ['list_wallets', 'wallet_status', 'get_my_positions']) {
    assert.throws(
      () => validateRequest({ mode: 'trade', action: wrongMode }),
      /not allowed in trade/
    )
  }
})

test('redactSecrets masks hex private keys and key-value secrets', () => {
  const msg = `failed signing with private_key=${TEST_PK} mnemonic="${TEST_MNEMONIC}"`
  const out = redactSecrets(msg, [TEST_PK, TEST_MNEMONIC])
  assert.ok(!out.includes(TEST_PK))
  assert.ok(!out.includes(TEST_MNEMONIC))
  assert.ok(out.includes('[REDACTED]'))
})

test('list_wallets discovers .bgwkey files without exposing secrets', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-test-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      note: 'test eoa',
      evm_private_key: TEST_PK
    }))
    const wallets = discoverWallets([tmp])
    assert.equal(wallets.length, 1)
    assert.equal(wallets[0].alias, 'trader')
    assert.match(wallets[0].evm_address, /^0x[0-9a-fA-F]{40}$/)

    const res = await handleRequest({ mode: 'portfolio', action: 'list_wallets' }, { extraWalletRoots: [tmp] })
    assert.equal(res.ok, true)
    const raw = JSON.stringify(res)
    assert.ok(!raw.includes(TEST_PK))
    assert.ok(!raw.includes(TEST_PK.slice(2)))
    assert.equal(Object.hasOwn(res.data.wallets[0], 'mnemonic'), false)
    assert.equal(Object.hasOwn(res.data.wallets[0], 'evm_private_key'), false)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})
