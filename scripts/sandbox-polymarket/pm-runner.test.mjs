import assert from 'node:assert/strict'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import test from 'node:test'

import { production } from '@polymarket/client'
import { privateKeyToAccount } from 'viem/accounts'
import {
  approvalItemsDef,
  decodeEnvelope,
  deriveBeaconDepositWalletAddress,
  deriveUupsDepositWalletAddress,
  discoverWallets,
  encodeEnvelope,
  handleRequest,
  redactSecrets,
  previewBook,
  fetchPage,
  getPolymarketEnvironment,
  resolveDepositWalletInfo,
  resolveWalletMode,
  sellShares,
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
  assert.doesNotThrow(() => validateRequest({ mode: 'portfolio', action: 'approvals_status' }))
  assert.doesNotThrow(() => validateRequest({ mode: 'portfolio', action: 'preview_order' }))
  assert.doesNotThrow(() => validateRequest({ mode: 'trade', action: 'place_limit_order' }))

  for (const forbidden of ['setup_approvals', 'place_limit_order', 'place_market_order', 'cancel_order', 'split', 'merge', 'redeem']) {
    assert.throws(
      () => validateRequest({ mode: 'portfolio', action: forbidden }),
      /not allowed in portfolio/
    )
  }

  for (const wrongMode of ['list_wallets', 'wallet_status', 'approvals_status', 'get_my_positions']) {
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

test('preview sorts levels, prices SELL shares and reports unavailable fees', () => {
  const book = { bids: [{ price: 0.2, size: 5 }, { price: 0.4, size: 2 }], asks: [{ price: 0.9, size: 2 }, { price: 0.5, size: 1 }] }
  const sell = previewBook(book, 'SELL', { shares: 4 }, { rate: 0.05, exponent: 1 })
  assert.equal(sell.best_bid, 0.4)
  assert.equal(sell.best_ask, 0.5)
  assert.ok(Math.abs(sell.vwap - 0.3) < 1e-10)
  assert.equal(sell.estimated_taker_fee_usd, 0.04)
  assert.equal(sell.sufficient_depth, true)
  assert.throws(() => sellShares({ amount: 3 }), /shares/)
  const buy = previewBook(book, 'BUY', { amount: 2, max_price: 0.6 })
  assert.equal(buy.sufficient_depth, false)
  assert.equal(buy.estimated_taker_fee_usd, null)
  assert.equal(buy.fillable_shares, 1)
})

test('partial SDK pages retain unconsumed items before following a cursor', async () => {
  const sdk = {
    firstPage: async () => ({ items: [1, 2, 3], hasMore: true, nextCursor: 'B' }),
    from: cursor => {
      assert.equal(cursor, 'B')
      return { firstPage: async () => ({ items: [4], hasMore: false }) }
    }
  }
  const first = await fetchPage(sdk, 2, {})
  const next = await fetchPage(sdk, 2, { cursor: first.next_cursor, page_offset: first.next_page_offset })
  const last = await fetchPage(sdk, 2, { cursor: next.next_cursor })
  assert.deepEqual([...first.items, ...next.items, ...last.items], [1, 2, 3, 4])
  assert.equal(last.has_more, false)
})

test('FOK rejects a changed signed order and posts the exact contract size', async () => {
  const { postExactFOK } = await import('./pm-runner.mjs')
  const signed = { tokenId: '123', side: 'BUY', maker: 'demo', expiration: 0, makerAmount: '4200000', takerAmount: '10000000' }
  let writes = 0
  const client = {
    createLimitOrder: async input => {
      assert.equal(input.price, '0.42')
      assert.equal(input.size, '10')
      return signed
    },
    postOrder: async order => {
      assert.equal(order.orderType, 'FOK')
      assert.equal(order.postOnly, false)
      writes++
    }
  }
  const params = { asset_id: '123', quantity: '10', limit_micros: '420000' }
  await postExactFOK(client, params, 'demo')
  signed.makerAmount = '4200001'
  await assert.rejects(postExactFOK(client, params, 'demo'))
  assert.equal(writes, 1)
  assert.throws(() => validateRequest({ mode: 'portfolio', action: 'fast_limit_fok' }))
})

test('FOK transport attempts at most once even on timeout, concurrency or SDK retries', async () => {
  const { oneShotFOKFetch } = await import('./pm-runner.mjs')
  let writes = 0
  const transport = async req => {
    writes++
    assert.equal(req.redirect, 'error')
    throw new Error('timeout')
  }
  const post = (send, type = 'FOK') => send('https://fixture.invalid/order', { method: 'POST', body: JSON.stringify({ orderType: type }) })
  await assert.rejects(post(oneShotFOKFetch(transport)))
  await assert.rejects(post(oneShotFOKFetch(transport, Date.now() - 1)))
  const send = oneShotFOKFetch(transport, Date.now() + 10000)
  await assert.rejects(post(send, 'GTC'))
  await Promise.all([assert.rejects(post(send)), assert.rejects(post(send))])
  await assert.rejects(post(send))
  assert.equal(writes, 1)
})

test('postExactFOK rejects signed feeRateBps exceeding authorized fee_micros', async () => {
  const { postExactFOK } = await import('./pm-runner.mjs')
  const signed = { tokenId: '123', side: 'BUY', maker: 'demo', expiration: 0, makerAmount: '4200000', takerAmount: '10000000', feeRateBps: 200 }
  const client = {
    createLimitOrder: async () => signed,
    postOrder: async () => { assert.fail('must not post over-fee order') }
  }
  await assert.rejects(postExactFOK(client, { asset_id: '123', quantity: '10', limit_micros: '420000', fee_micros: '50000' }, 'demo'), /feeRateBps/)
})

test('wrap_pusd and unwrap_pusd reject custom contracts, non-USDC assets and foreign recipients', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-wrap-test-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const attacker = '0x' + '9'.repeat(40)
    const cases = [
      { action: 'wrap_pusd', params: { onramp_address: attacker, amount: '1' }, err: /onramp_address/ },
      { action: 'wrap_pusd', params: { to: attacker, amount: '1' }, err: /recipient/ },
      { action: 'wrap_pusd', params: { asset: attacker, amount: '1' }, err: /asset/ },
      { action: 'unwrap_pusd', params: { offramp_address: attacker, amount: '1' }, err: /offramp_address/ },
      { action: 'unwrap_pusd', params: { to: attacker, amount: '1' }, err: /recipient/ },
      { action: 'unwrap_pusd', params: { asset: attacker, amount: '1' }, err: /asset/ }
    ]
    const mockViem = { getCode: async () => '0x' }
    for (const tc of cases) {
      const res = await handleRequest({ mode: 'trade', action: tc.action, wallet_alias: 'trader', params: tc.params }, { extraWalletRoots: [tmp], viemPub: mockViem })
      assert.equal(res.ok, false)
      assert.match(res.error, tc.err)
    }
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('previewBook accepts BUY with shares alias', () => {
  const book = { bids: [{ price: 0.4, size: 10 }], asks: [{ price: 0.6, size: 10 }] }
  const res = previewBook(book, 'BUY', { shares: 5, price: 0.6 }, { rate: 0.01, exponent: 1 })
  assert.equal(res.fillable_shares, 5)
  assert.equal(res.sufficient_depth, true)
  assert.ok(Math.abs(res.vwap - 0.6) < 1e-10)
  assert.ok(Math.abs(res.estimated_taker_fee_usd - 5 * 0.01 * 0.6 * 0.4) < 1e-9)
})

test('preview_order uses fetchMarketInfo action, enriches balances, and falls back on fee lookup error', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-preview-test-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const condId = '0x' + '1'.repeat(64)
    const tokenId = '819497849825865054092022790322161835711997344335620461193064572528566992896'
    const bookBody = JSON.stringify({
      market: condId,
      asset_id: tokenId,
      timestamp: '1798375675558',
      hash: '848e99604590bdf46f2265cd3d2f0c9abddaedab',
      bids: [{ price: '0.31', size: '20' }],
      asks: [{ price: '0.33', size: '20' }],
      min_order_size: '5',
      tick_size: '0.001',
      neg_risk: false,
      last_trade_price: '0.32'
    })
    const makeMockViem = (polWei, pusdUnits, approved) => ({
      getCode: async () => '0x',
      getBalance: async () => polWei,
      readContract: async ({ functionName }) => {
        if (functionName === 'balanceOf') return pusdUnits
        if (functionName === 'allowance') return approved ? (1n << 256n) - 1n : 0n
        if (functionName === 'isApprovedForAll') return approved
        throw new Error(`unexpected ${functionName}`)
      }
    })

    // 1. Happy path with /clob-markets fee info and balance enrichment.
    const okFetch = async (input) => {
      const url = typeof input === 'string' ? input : input.url
      if (url.includes('/book')) return new Response(bookBody, { status: 200, headers: { 'content-type': 'application/json' } })
      if (url.includes('/clob-markets/')) {
        return new Response(JSON.stringify({ fd: { r: 0.01, e: 1 }, mts: 0.001, nr: false, t: [{ t: tokenId, o: 'Yes' }] }), { status: 200, headers: { 'content-type': 'application/json' } })
      }
      return new Response('not found', { status: 404 })
    }
    const res = await handleRequest(
      { mode: 'portfolio', action: 'preview_order', wallet_alias: 'trader', params: { token_id: tokenId, side: 'BUY', size: 5, price: 0.35 } },
      { extraWalletRoots: [tmp], fetch: okFetch, viemPub: makeMockViem(0n, 7_092_110n, false) }
    )
    assert.equal(res.ok, true)
    assert.equal(res.data.best_ask, '0.33')
    assert.ok(Math.abs(res.data.vwap - 0.33) < 1e-10)
    assert.equal(res.data.sufficient_depth, true)
    assert.ok(res.data.estimated_taker_fee_usd > 0)
    assert.equal(res.data.pusd_balance, '7.09211')
    assert.equal(res.data.sufficient_balance, true)
    assert.equal(res.data.v2_core_approved, false)

    // 2. Fallback when /clob-markets returns HTTP 500.
    const failFeeFetch = async (input) => {
      const url = typeof input === 'string' ? input : input.url
      if (url.includes('/book')) return new Response(bookBody, { status: 200, headers: { 'content-type': 'application/json' } })
      return new Response('server error', { status: 500 })
    }
    const fallbackRes = await handleRequest(
      { mode: 'portfolio', action: 'preview_order', wallet_alias: 'trader', params: { token_id: tokenId, side: 'BUY', shares: 5, price: 0.35 } },
      { extraWalletRoots: [tmp], fetch: failFeeFetch, viemPub: makeMockViem(0n, 7_092_110n, false) }
    )
    assert.equal(fallbackRes.ok, true)
    assert.equal(fallbackRes.data.estimated_taker_fee_usd, null)
    assert.equal(fallbackRes.data.sufficient_depth, true)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('approvalItemsDef() matches official @polymarket/client 17 trading approvals and excludes bogus ConditionalTokens->ExchangeV3', () => {
  const c = production.contracts
  const defs = approvalItemsDef(c)
  assert.equal(defs.length, 17)
  assert.equal(defs.filter(d => d.kind === 'erc20').length, 7)
  assert.equal(defs.filter(d => d.kind === 'erc1155').length, 10)

  const key = (kind, token, spender) => `${kind}:${String(token).toLowerCase()}:${String(spender).toLowerCase()}`
  const actualKeys = defs.map(d => key(d.kind, d.token, d.spender))
  assert.equal(new Set(actualKeys).size, 17, 'approval pairs must be unique')

  const bogusKey = key('erc1155', c.conditionalTokens, c.exchangeV3)
  assert.equal(actualKeys.includes(bogusKey), false, 'ConditionalTokens -> ExchangeV3 must not be present')

  const expectedOfficialKeys = [
    // Official hp(e) erc20 (7)
    key('erc20', c.collateralToken, c.standardExchange),
    key('erc20', c.collateralToken, c.negRiskExchange),
    key('erc20', c.collateralToken, c.collateralAdapter),
    key('erc20', c.collateralToken, c.negRiskCollateralAdapter),
    key('erc20', c.collateralToken, c.protocolV2Router),
    key('erc20', c.collateralToken, c.exchangeV3),
    key('erc20', c.collateralToken, c.perpsDepositContract),
    // Official hp(e) erc1155 (10)
    key('erc1155', c.conditionalTokens, c.standardExchange),
    key('erc1155', c.conditionalTokens, c.negRiskExchange),
    key('erc1155', c.conditionalTokens, c.collateralAdapter),
    key('erc1155', c.conditionalTokens, c.negRiskCollateralAdapter),
    key('erc1155', c.conditionalTokens, c.autoRedeemOperator),
    key('erc1155', c.conditionalTokens, c.binaryModule),
    key('erc1155', c.conditionalTokens, c.negRiskModule),
    key('erc1155', c.positionManager, c.protocolV2Router),
    key('erc1155', c.positionManager, c.exchangeV3),
    key('erc1155', c.positionManager, c.autoRedeemOperator)
  ]
  assert.deepEqual(new Set(actualKeys), new Set(expectedOfficialKeys))
})

test('approvals_status reports 17 official checks and setup_approvals fails clearly when POL is zero', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-approvals-test-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const mockViem = {
      getCode: async () => '0x',
      getBalance: async () => 0n,
      getGasPrice: async () => 30_000_000_000n,
      readContract: async ({ functionName }) => {
        if (functionName === 'balanceOf') return 7_092_110n
        if (functionName === 'allowance') return 0n
        if (functionName === 'isApprovedForAll') return false
        throw new Error(`unexpected ${functionName}`)
      }
    }
    const statusRes = await handleRequest(
      { mode: 'portfolio', action: 'approvals_status', wallet_alias: 'trader' },
      { extraWalletRoots: [tmp], viemPub: mockViem }
    )
    assert.equal(statusRes.ok, true)
    assert.equal(statusRes.data.items.length, 17)
    assert.equal(statusRes.data.total_items, 17)
    assert.equal(statusRes.data.v2_core_approved, false)
    assert.equal(statusRes.data.neg_risk_adapter_approved, false)
    assert.equal(statusRes.data.all_approved, false)
    assert.equal(statusRes.data.missing_ids.length, 17)
    assert.equal(statusRes.data.pol_balance, '0')

    const setupRes = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader', params: { wallet_mode: 'eoa', scope: 'v2_minimal' } },
      { extraWalletRoots: [tmp], viemPub: mockViem }
    )
    assert.equal(setupRes.ok, false)
    assert.match(setupRes.error, /insufficient Polygon POL gas balance/)
    assert.match(setupRes.error, /A1, A2/)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('getPolymarketEnvironment overrides default drpc rpc and preserves chainId 137', () => {
  const customRpc = 'https://polygon-bor-rpc.publicnode.com'
  const env = getPolymarketEnvironment(customRpc)
  assert.equal(env.rpc, customRpc)
  assert.notEqual(env.rpc, 'https://polygon.drpc.org')
  assert.equal(env.chainId, 137)
})

test('setup_approvals scope=all submits all 17 missing approvals via viem walletClient without calling secureClient.setupTradingApprovals', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-approvals-all-test-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    let approved = false
    const submitted = []
    const mockViem = {
      getCode: async () => '0x',
      getBalance: async () => 10_000_000_000_000_000_000n,
      getGasPrice: async () => 30_000_000_000n,
      readContract: async ({ functionName }) => {
        if (functionName === 'balanceOf') return 7_092_110n
        if (functionName === 'allowance') return approved ? (1n << 256n) - 1n : 0n
        if (functionName === 'isApprovedForAll') return approved
        throw new Error(`unexpected ${functionName}`)
      },
      waitForTransactionReceipt: async ({ hash }) => ({ status: 'success', transactionHash: hash })
    }
    const mockWalletClient = {
      writeContract: async ({ address, functionName, args }) => {
        const idx = submitted.length + 1
        submitted.push({ address, functionName, args })
        if (idx === 17) approved = true
        return `0x${String(idx).padStart(64, '0')}`
      }
    }
    let sdkSetupCalled = false
    const mockSecureClient = {
      setupTradingApprovals: async () => {
        sdkSetupCalled = true
        throw new Error('must not call SDK setupTradingApprovals')
      }
    }
    const res = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader', params: { wallet_mode: 'eoa', scope: 'all', include_neg_risk_adapter: true } },
      { extraWalletRoots: [tmp], viemPub: mockViem, walletClient: mockWalletClient, secureClient: mockSecureClient }
    )
    assert.equal(res.ok, true)
    assert.equal(sdkSetupCalled, false)
    assert.equal(submitted.length, 17)
    assert.equal(res.data.tx_hashes.length, 17)
    assert.equal(res.data.approvals_after.all_approved, true)
    assert.equal(res.data.all_approved, true)
    assert.equal(res.data.approved, true)
    assert.equal(res.data.approval_warning, null)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('derive Deposit Wallet addresses match SDK and resolveWalletMode defaults to deposit_wallet', () => {
  const eth001 = '0x4b2B18ca720490839d1BCa2E5CfF3Eee745382B8'
  const beacon = deriveBeaconDepositWalletAddress(eth001)
  const uups = deriveUupsDepositWalletAddress(eth001)
  assert.equal(beacon.toLowerCase(), '0xb8d532f9a1ab48824c32060e1a67d17f3e8a1cad')
  assert.match(uups, /^0x[0-9a-fA-F]{40}$/)
  assert.notEqual(uups.toLowerCase(), eth001.toLowerCase())
  assert.notEqual(uups.toLowerCase(), beacon.toLowerCase())
  assert.equal(resolveWalletMode({}), 'deposit_wallet')
  assert.equal(resolveWalletMode({ wallet_mode: 'eoa' }), 'eoa')
  assert.throws(() => resolveWalletMode({ wallet_mode: 'invalid' }), /invalid wallet_mode/)
})

test('wallet_status defaults to DEPOSIT_WALLET (signature_type=3) and returns both EOA and Deposit Wallet balances', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-dw-status-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const eoaAddr = privateKeyToAccount(TEST_PK).address
    const dwAddr = deriveBeaconDepositWalletAddress(eoaAddr)
    const mockViem = {
      getCode: async ({ address }) => (address.toLowerCase() === dwAddr.toLowerCase() ? '0x6001' : '0x'),
      getBalance: async () => 5_000_000_000_000_000_000n,
      readContract: async ({ address, functionName, args }) => {
        assert.equal(functionName, 'balanceOf')
        const owner = String(args[0]).toLowerCase()
        if (owner === eoaAddr.toLowerCase() && address.toLowerCase() === '0xc011a7e12a19f7b1f670d46f03b03f3342e82dfb') return 7_092_110n
        if (owner === dwAddr.toLowerCase() && address.toLowerCase() === '0xc011a7e12a19f7b1f670d46f03b03f3342e82dfb') return 2_500_000n
        return 0n
      }
    }
    const res = await handleRequest(
      { mode: 'portfolio', action: 'wallet_status', wallet_alias: 'trader' },
      { extraWalletRoots: [tmp], viemPub: mockViem }
    )
    assert.equal(res.ok, true)
    assert.equal(res.wallet_address.toLowerCase(), dwAddr.toLowerCase())
    assert.equal(res.data.mode, 'DEPOSIT_WALLET')
    assert.equal(res.data.signature_type, 3)
    assert.equal(res.data.deposit_wallet_deployed, true)
    assert.equal(res.data.relayer_configured, false)
    assert.equal(res.data.eoa_balances.pUSD, '7.09211')
    assert.equal(res.data.deposit_wallet_balances.pUSD, '2.5')
    assert.equal(res.data.balances.pUSD, '2.5')
    assert.equal(res.data.balances.POL, '5')
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('setup_approvals in default deposit_wallet mode guides user when relayer missing and verifies exact 17 official pairs', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-dw-approve-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const c = production.contracts
    const pairKey = (token, spender) => `${String(token).toLowerCase()}:${String(spender).toLowerCase()}`
    const erc20State = new Map()
    const erc1155State = new Map()
    const official17 = approvalItemsDef(c)
    let deployed = false
    const mockViem = {
      getCode: async () => (deployed ? '0x6001' : '0x'),
      getBalance: async () => 10_000_000_000_000_000_000n,
      readContract: async ({ address, functionName, args }) => {
        if (functionName === 'balanceOf') return 0n
        if (functionName === 'allowance') return erc20State.get(pairKey(address, args[1])) ?? 0n
        if (functionName === 'isApprovedForAll') return erc1155State.get(pairKey(address, args[1])) ?? false
        throw new Error(`unexpected ${functionName}`)
      }
    }
    const missingRelayer = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader' },
      { extraWalletRoots: [tmp], viemPub: mockViem }
    )
    assert.equal(missingRelayer.ok, false)
    assert.match(missingRelayer.error, /polymarket\.relayer_api_key/)
    assert.match(missingRelayer.error, /POLYMARKET_RELAYER_API_KEY/)

    let sdkSetupCalled = false
    const mockSecureClient = {
      setupTradingApprovals: async () => {
        sdkSetupCalled = true
        deployed = true
        for (const item of official17) {
          if (item.kind === 'erc20') erc20State.set(pairKey(item.token, item.spender), (1n << 256n) - 1n)
          else erc1155State.set(pairKey(item.token, item.spender), true)
        }
      }
    }
    const okRes = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader' },
      { extraWalletRoots: [tmp], viemPub: mockViem, secureClient: mockSecureClient }
    )
    assert.equal(okRes.ok, true)
    assert.equal(sdkSetupCalled, true)
    assert.equal(okRes.data.mode, 'DEPOSIT_WALLET')
    assert.equal(okRes.data.signature_type, 3)
    assert.equal(okRes.data.deposit_wallet_deployed, true)
    assert.equal(okRes.data.approved, true)
    assert.equal(okRes.data.all_approved, true)
    assert.equal(okRes.data.approval_warning, null)
    assert.equal(okRes.data.approvals_after.missing_ids.length, 0)

    // Simulate one official approval (A2: PositionManager -> ExchangeV3) missing after Relayer call.
    erc1155State.set(pairKey(c.positionManager, c.exchangeV3), false)
    const partialClient = { setupTradingApprovals: async () => {} }
    const partialRes = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader' },
      { extraWalletRoots: [tmp], viemPub: mockViem, secureClient: partialClient }
    )
    assert.equal(partialRes.ok, true)
    assert.equal(partialRes.data.approved, false)
    assert.equal(partialRes.data.all_approved, false)
    assert.match(partialRes.data.approval_warning || '', /A2/)
    assert.deepEqual(partialRes.data.approvals_after.missing_ids, ['A2'])
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('fund_deposit_wallet and withdraw_deposit_wallet enforce own-wallet bounds and support max', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-dw-transfer-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const eoaAddr = privateKeyToAccount(TEST_PK).address
    const dwAddr = deriveBeaconDepositWalletAddress(eoaAddr)
    const attacker = '0x' + '9'.repeat(40)
    const mockViem = {
      getCode: async ({ address }) => (address.toLowerCase() === dwAddr.toLowerCase() ? '0x6001' : '0x'),
      getBalance: async () => 10_000_000_000_000_000_000n,
      readContract: async ({ args }) => {
        const owner = String(args[0]).toLowerCase()
        if (owner === eoaAddr.toLowerCase()) return 7_092_110n
        if (owner === dwAddr.toLowerCase()) return 3_000_000n
        return 0n
      },
      waitForTransactionReceipt: async ({ hash }) => ({ status: 'success', transactionHash: hash })
    }
    const transfers = []
    const mockWalletClient = {
      writeContract: async ({ address, functionName, args }) => {
        transfers.push({ address, functionName, args })
        return '0x' + 'a'.repeat(64)
      }
    }

    const badFundTo = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { to: attacker, amount: '1' } },
      { extraWalletRoots: [tmp], viemPub: mockViem, walletClient: mockWalletClient }
    )
    assert.equal(badFundTo.ok, false)
    assert.match(badFundTo.error, /own Deposit Wallet/)

    const badAsset = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { asset: attacker, amount: '1' } },
      { extraWalletRoots: [tmp], viemPub: mockViem, walletClient: mockWalletClient }
    )
    assert.equal(badAsset.ok, false)
    assert.match(badAsset.error, /unsupported collateral asset/)

    const fundMax = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { amount: 'max' } },
      { extraWalletRoots: [tmp], viemPub: mockViem, walletClient: mockWalletClient }
    )
    assert.equal(fundMax.ok, true)
    assert.equal(fundMax.wallet_address.toLowerCase(), dwAddr.toLowerCase())
    assert.equal(fundMax.data.amount, '7092110')
    assert.equal(fundMax.data.amount_formatted, '7.09211')
    assert.equal(transfers.length, 1)
    assert.equal(transfers[0].functionName, 'transfer')
    assert.equal(transfers[0].args[0].toLowerCase(), dwAddr.toLowerCase())
    assert.equal(transfers[0].args[1], 7_092_110n)

    const badWithdrawTo = await handleRequest(
      { mode: 'trade', action: 'withdraw_deposit_wallet', wallet_alias: 'trader', params: { to: attacker, amount: '1' } },
      { extraWalletRoots: [tmp], viemPub: mockViem }
    )
    assert.equal(badWithdrawTo.ok, false)
    assert.match(badWithdrawTo.error, /own EOA/)

    let withdrawReq = null
    const mockSecureClient = {
      transferErc20: async (req) => {
        withdrawReq = req
        return { transactionHash: '0x' + 'b'.repeat(64), wait: async () => ({ status: 'confirmed' }) }
      }
    }
    const withdrawMax = await handleRequest(
      { mode: 'trade', action: 'withdraw_deposit_wallet', wallet_alias: 'trader', params: { amount: 'max' } },
      { extraWalletRoots: [tmp], viemPub: mockViem, secureClient: mockSecureClient }
    )
    assert.equal(withdrawMax.ok, true)
    assert.equal(withdrawMax.data.amount, '3000000')
    assert.equal(withdrawReq.recipientAddress.toLowerCase(), eoaAddr.toLowerCase())
    assert.equal(withdrawReq.amount, 3_000_000n)
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('resolveDepositWalletInfo fails closed on getCode errors and selects deployed UUPS wallet', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-dw-resolve-'))
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const eoaAddr = privateKeyToAccount(TEST_PK).address
    const uupsAddr = deriveUupsDepositWalletAddress(eoaAddr)
    const beaconAddr = deriveBeaconDepositWalletAddress(eoaAddr)

    await assert.rejects(
      resolveDepositWalletInfo({}, eoaAddr),
      /does not support getCode/
    )
    await assert.rejects(
      resolveDepositWalletInfo({
        getCode: async ({ address }) => {
          if (address.toLowerCase() === uupsAddr.toLowerCase()) throw new Error('429 rate limited')
          return '0x'
        }
      }, eoaAddr),
      /UUPS Deposit Wallet.*429 rate limited/
    )
    await assert.rejects(
      resolveDepositWalletInfo({
        getCode: async ({ address }) => {
          if (address.toLowerCase() === uupsAddr.toLowerCase()) return '0x'
          throw new Error('beacon rpc timeout')
        }
      }, eoaAddr),
      /beacon Deposit Wallet.*beacon rpc timeout/
    )

    let writes = 0
    const mockWalletClient = {
      writeContract: async () => {
        writes++
        return '0x' + 'c'.repeat(64)
      }
    }
    const rpcErrRes = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async ({ address }) => {
            if (address.toLowerCase() === uupsAddr.toLowerCase()) throw new Error('rpc timeout')
            return '0x'
          },
          getBalance: async () => 10_000_000_000_000_000_000n,
          readContract: async () => 5_000_000n
        },
        walletClient: mockWalletClient
      }
    )
    assert.equal(rpcErrRes.ok, false)
    assert.match(rpcErrRes.error, /UUPS Deposit Wallet.*rpc timeout/)
    assert.equal(writes, 0)

    const transfers = []
    const uupsRes = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async ({ address }) => {
            if (address.toLowerCase() === uupsAddr.toLowerCase()) return '0x6001'
            if (address.toLowerCase() === beaconAddr.toLowerCase()) throw new Error('must not query beacon')
            return '0x'
          },
          getBalance: async () => 10_000_000_000_000_000_000n,
          readContract: async () => 5_000_000n,
          waitForTransactionReceipt: async ({ hash }) => ({ status: 'success', transactionHash: hash })
        },
        walletClient: {
          writeContract: async ({ args }) => {
            transfers.push(args[0])
            return '0x' + 'd'.repeat(64)
          }
        }
      }
    )
    assert.equal(uupsRes.ok, true)
    assert.equal(uupsRes.wallet_address.toLowerCase(), uupsAddr.toLowerCase())
    assert.equal(uupsRes.data.deposit_wallet_variant, 'uups')
    assert.equal(transfers.length, 1)
    assert.equal(transfers[0].toLowerCase(), uupsAddr.toLowerCase())
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})

test('on-chain write actions fail with tx_hash when receipt reverts or outcome fails', async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'aegiss-pm-revert-test-'))
  const prevOfframp = process.env.POLYMARKET_OFFRAMP_ADDRESS
  try {
    fs.writeFileSync(path.join(tmp, 'trader.bgwkey'), encodeEnvelope({
      alias: 'trader',
      evm_private_key: TEST_PK
    }))
    const eoaAddr = privateKeyToAccount(TEST_PK).address
    const dwAddr = deriveBeaconDepositWalletAddress(eoaAddr)
    const txFund = '0x' + '1'.repeat(64)
    const txWithdraw = '0x' + '2'.repeat(64)
    const txApprove = '0x' + '3'.repeat(64)
    const txWrap = '0x' + '4'.repeat(64)
    const txUnwrap = '0x' + '5'.repeat(64)
    const txSetup = '0x' + '6'.repeat(64)

    // 1. fund_deposit_wallet reverted
    const fundRevert = await handleRequest(
      { mode: 'trade', action: 'fund_deposit_wallet', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async ({ address }) => (address.toLowerCase() === dwAddr.toLowerCase() ? '0x6001' : '0x'),
          getBalance: async () => 10_000_000_000_000_000_000n,
          readContract: async () => 5_000_000n,
          waitForTransactionReceipt: async () => ({ status: 'reverted', transactionHash: txFund })
        },
        walletClient: { writeContract: async () => txFund }
      }
    )
    assert.equal(fundRevert.ok, false)
    assert.equal(fundRevert.tx_hash, txFund)
    assert.match(fundRevert.error, /reverted/)

    // 2. withdraw_deposit_wallet failed outcome
    const withdrawFail = await handleRequest(
      { mode: 'trade', action: 'withdraw_deposit_wallet', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async ({ address }) => (address.toLowerCase() === dwAddr.toLowerCase() ? '0x6001' : '0x'),
          readContract: async () => 5_000_000n
        },
        secureClient: {
          transferErc20: async () => ({
            transactionHash: txWithdraw,
            wait: async () => ({ status: 'failed', transactionHash: txWithdraw })
          })
        }
      }
    )
    assert.equal(withdrawFail.ok, false)
    assert.equal(withdrawFail.tx_hash, txWithdraw)
    assert.match(withdrawFail.error, /failed/)

    // 3. wrap_pusd approve revert
    const wrapApproveRevert = await handleRequest(
      { mode: 'trade', action: 'wrap_pusd', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async () => '0x',
          readContract: async ({ functionName }) => {
            if (functionName === 'paused') return false
            if (functionName === 'allowance') return 0n
            return 0n
          },
          waitForTransactionReceipt: async () => ({ status: 'reverted', transactionHash: txApprove })
        },
        walletClient: { writeContract: async () => txApprove }
      }
    )
    assert.equal(wrapApproveRevert.ok, false)
    assert.equal(wrapApproveRevert.tx_hash, txApprove)
    assert.match(wrapApproveRevert.error, /reverted/)

    // 4. wrap_pusd wrap revert
    const wrapRevert = await handleRequest(
      { mode: 'trade', action: 'wrap_pusd', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async () => '0x',
          readContract: async ({ functionName }) => {
            if (functionName === 'paused') return false
            if (functionName === 'allowance') return 10_000_000n
            return 0n
          },
          waitForTransactionReceipt: async () => ({ status: 'reverted', transactionHash: txWrap })
        },
        walletClient: { writeContract: async () => txWrap }
      }
    )
    assert.equal(wrapRevert.ok, false)
    assert.equal(wrapRevert.tx_hash, txWrap)
    assert.match(wrapRevert.error, /reverted/)

    // 5. unwrap_pusd revert
    process.env.POLYMARKET_OFFRAMP_ADDRESS = '0x' + '8'.repeat(40)
    const unwrapRevert = await handleRequest(
      { mode: 'trade', action: 'unwrap_pusd', wallet_alias: 'trader', params: { amount: '1' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async () => '0x',
          waitForTransactionReceipt: async () => ({ status: 'reverted', transactionHash: txUnwrap })
        },
        walletClient: { writeContract: async () => txUnwrap }
      }
    )
    assert.equal(unwrapRevert.ok, false)
    assert.equal(unwrapRevert.tx_hash, txUnwrap)
    assert.match(unwrapRevert.error, /reverted/)

    // 6. EOA setup_approvals aborts on first reverted tx and returns tx_hash/tx_hashes
    let setupCalls = 0
    const setupRevert = await handleRequest(
      { mode: 'trade', action: 'setup_approvals', wallet_alias: 'trader', params: { wallet_mode: 'eoa', scope: 'v2_minimal' } },
      {
        extraWalletRoots: [tmp],
        viemPub: {
          getCode: async () => '0x',
          getBalance: async () => 10_000_000_000_000_000_000n,
          getGasPrice: async () => 30_000_000_000n,
          readContract: async ({ functionName }) => {
            if (functionName === 'balanceOf') return 5_000_000n
            if (functionName === 'allowance') return 0n
            if (functionName === 'isApprovedForAll') return false
            throw new Error(`unexpected ${functionName}`)
          },
          waitForTransactionReceipt: async () => ({ status: 'reverted', transactionHash: txSetup })
        },
        walletClient: {
          writeContract: async () => {
            setupCalls++
            return txSetup
          }
        },
        secureClient: {}
      }
    )
    assert.equal(setupRevert.ok, false)
    assert.equal(setupCalls, 1)
    assert.equal(setupRevert.tx_hash, txSetup)
    assert.deepEqual(setupRevert.data.tx_hashes, [txSetup])
    assert.equal(setupRevert.data.failed_item_id, 'A1')
    assert.match(setupRevert.error, /reverted/)
  } finally {
    if (prevOfframp === undefined) delete process.env.POLYMARKET_OFFRAMP_ADDRESS
    else process.env.POLYMARKET_OFFRAMP_ADDRESS = prevOfframp
    fs.rmSync(tmp, { recursive: true, force: true })
  }
})
