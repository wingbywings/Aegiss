import { getAddress, MaxUint256, ZeroAddress } from 'ethers'

const modes = {
  wdk_market: ['chains', 'balance', 'tx-status', 'call'],
  wdk_portfolio: ['list', 'address', 'balance', 'quote-transfer', 'quote-swap', 'quote-bridge'],
  wdk_trade: ['transfer', 'swap', 'bridge'],
  wdk_wallet: ['send-tx', 'sign-message']
}

const fields = {
  chains: [], list: [], address: [],
  balance: ['address', 'token'],
  'tx-status': ['hash'],
  call: ['to', 'data'],
  transfer: ['to', 'token', 'amount'],
  swap: ['token-in', 'token-out', 'amount', 'min-out', 'to'],
  bridge: ['target-chain', 'token', 'amount', 'recipient'],
  'send-tx': ['to', 'data', 'value'],
  'sign-message': ['message']
}

export function uint (raw, allowZero = false) {
  if (typeof raw !== 'string' || !/^(0|[1-9][0-9]{0,77})$/.test(raw)) throw Error('Expected unsigned base-unit integer string')
  const n = BigInt(raw)
  if (n > MaxUint256 || (!allowZero && !n)) throw Error('Amount out of range')
  return n
}

function address (raw) {
  if (typeof raw !== 'string' || !/^0x[0-9a-fA-F]{40}$/.test(raw) || getAddress(raw) === ZeroAddress) throw Error('Invalid EVM address')
  return getAddress(raw)
}

// Routes and source USDT contracts for the pinned USDT0 protocol.
export const usdt = {
  eth: '0xdac17f958d2ee523a2206206994597c13d831ec7',
  arbitrum: '0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9',
  optimism: '0x94b008aa00579c1307b0ef2c499ad98a8ce58e58',
  polygon: '0xc2132d05d31c914a87c6611c10748aeb04b58e8f'
}

export function sdkChain (name) {
  return name === 'eth' ? 'ethereum' : name
}

export function validate (req) {
  const { mode, action, wallet_alias: alias, params = {} } = req
  if (!Object.hasOwn(modes, mode) || !modes[mode].includes(action)) throw Error('Forbidden WDK action')
  if (!params || typeof params !== 'object' || Array.isArray(params)) throw Error('Invalid params')
  const write = mode === 'wdk_trade' || mode === 'wdk_wallet'
  if ((write && !alias) || (mode === 'wdk_market' && alias !== undefined) ||
      (alias !== undefined && (typeof alias !== 'string' || !/^[\p{L}\p{N}_. -]{1,100}$/u.test(alias) || alias.trim() !== alias))) throw Error('Invalid wallet alias')
  const op = action.replace(/^quote-/, '')
  const allowed = new Set(fields[op])
  if (!['list', 'address', 'chains', 'sign-message'].includes(op)) allowed.add('chain')
  if (write && op !== 'sign-message') allowed.add('max-fee-wei')
  if (action === 'bridge') allowed.add('max-token-fee')
  const flags = Object.create(null)
  for (const [key, value] of Object.entries(params)) {
    const name = key.replaceAll('_', '-')
    if (!allowed.has(name) || Object.hasOwn(flags, name) || typeof value !== 'string' || !value.trim()) throw Error('Invalid parameter')
    flags[name] = value
  }
  if (alias) flags.alias = alias
  if (allowed.has('chain') && !['eth','base','arbitrum','optimism','polygon','bsc'].includes(flags.chain)) throw Error('Explicit supported chain required')
  if (allowed.has('max-fee-wei')) uint(flags['max-fee-wei'])
  if (op === 'balance' && mode === 'wdk_market') address(flags.address)
  if (mode === 'wdk_portfolio' && flags.address) throw Error('Use wdk_market for explicit addresses')
  if (op === 'tx-status' && !/^0x[\da-f]{64}$/i.test(flags.hash)) throw Error('Invalid hash')
  if (['transfer','send-tx','call'].includes(op)) address(flags.to)
  if (allowed.has('data') && !/^0x(?:[\da-f]{2})*$/i.test(flags.data)) throw Error('Invalid data')
  if (op === 'send-tx') uint(flags.value, true)
  if (op === 'sign-message' && (!flags.message || flags.message.length > 4096)) throw Error('Invalid message')
  if (flags.token && flags.token !== 'native') address(flags.token)
  if (allowed.has('amount')) {
    uint(flags.amount)
  }
  if (op === 'swap') {
    const normAsset = (v) => {
      const low = String(v).trim().toLowerCase()
      if (low === 'native' || low === ZeroAddress.toLowerCase() || low === '0xeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee') {
        return 'native'
      }
      return address(v).toLowerCase()
    }
    for (const key of ['token-in', 'token-out']) if (flags[key] !== 'native') address(flags[key])
    if (normAsset(flags['token-in']) === normAsset(flags['token-out'])) throw Error('Identical assets')
    if (flags.to) address(flags.to)
    if (write || flags['min-out']) uint(flags['min-out'])
  }
  if (op === 'bridge') {
    const target = flags['target-chain']
    if (!Object.hasOwn(usdt, target) || flags.chain === target || usdt[flags.chain] !== flags.token?.toLowerCase()) throw Error('Unsupported USDT0 route or token')
    if (flags.recipient) address(flags.recipient)
    if (write && uint(flags['max-token-fee'], true) !== 0n) throw Error('EOA bridge supports zero token fee only')
  }
  return flags
}
