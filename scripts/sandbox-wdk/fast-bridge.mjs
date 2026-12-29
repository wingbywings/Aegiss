// A host-only USDT0 adapter. The protocol release is locked in package-lock;
// pin its endpoint IDs and ordinary OFTs, excluding legacy mesh, gold, custom
// destinations, approvals, smart accounts, compose messages and arbitrary data.
import { Contract, Interface, ZeroHash, getAddress, zeroPadValue } from 'ethers'
import { uint, usdt } from './policy.mjs'

const chains = {
  eth: { eid: 30101, oft: '0x6C96dE32CEa08842dcc4058c14d3aaAD7Fa41dee' },
  arbitrum: { eid: 30110, oft: '0x14E4A1B13bf7F943c8ff7C51fb60FA964A298D92' },
  optimism: { eid: 30111, oft: '0xF03b4d9AC1D5d1E7c4cEf54C2A313b9fe051A0aD' },
  polygon: { eid: 30109, oft: '0x6BA10300f0DC58B7a1e4c0e41f5daBb7D7829e13' }
}

const send = '(uint32 dstEid,bytes32 to,uint256 amountLD,uint256 minAmountLD,bytes extraOptions,bytes composeMsg,bytes oftCmd)'
const fees = '(uint256 nativeFee,uint256 lzTokenFee)'
const receipt = '(uint256 amountSentLD,uint256 amountReceivedLD)'
export const oft = new Interface([
  'function token() view returns(address)',
  'function peers(uint32) view returns(bytes32)',
  'function quoteOFT(' + send + ') view returns ((uint256 minAmountLD,uint256 maxAmountLD),(int256 feeAmountLD,string description)[],' + receipt + ')',
  'function quoteSend(' + send + ',bool) view returns ' + fees,
  'function send(' + send + ',' + fees + ',address) payable',
  'event OFTSent(bytes32 indexed guid, uint32 dstEid, address indexed fromAddress, uint256 amountSentLD, uint256 amountReceivedLD)',
  'event OFTReceived(bytes32 indexed guid, uint32 srcEid, address indexed toAddress, uint256 amountReceivedLD)'
])
export const erc = new Interface(['event Transfer(address indexed from, address indexed to, uint256 value)'])
const isHash = hash => /^0x[a-f0-9]{64}$/i.test(hash) && hash.toLowerCase() !== ZeroHash
const same = (a,b) => typeof a === 'string' && typeof b === 'string' && a.toLowerCase() === b.toLowerCase()

export function bridgePolicy ({ action, wallet_alias: alias, params: p }) {
  if (!['bridge-preview','bridge-submit','bridge-proof'].includes(action) ||
      typeof alias !== 'string' || !/^[\p{L}\p{N}_. -]{1,100}$/u.test(alias) || alias.trim()!==alias) throw Error('Invalid authorization')
  const fields = ['chain','target_chain','recipient','amount','max_fee_wei','min_received']
  if (action==='bridge-submit') {
    fields.push('expires_ms')
    if (!Number.isSafeInteger(Number(p.expires_ms)) || Number(p.expires_ms)<=Date.now()) throw Error('Expired bridge authorization')
  }
  if (action==='bridge-proof') {
    fields.push('source_hash','destination_hash')
    if (!isHash(p.source_hash) || (p.destination_hash!==undefined && (!isHash(p.destination_hash) || same(p.source_hash,p.destination_hash)))) throw Error('Invalid reference')
  }
  if (!Object.keys(p).every(k=>fields.includes(k) && typeof p[k]==='string') ||
      !Object.hasOwn(chains,p.chain) || !Object.hasOwn(chains,p.target_chain) || p.chain===p.target_chain) throw Error('Invalid route')
  const amount=uint(p.amount)
  const min=uint(p.min_received)
  if (min>amount || !/^0x[0-9a-f]{40}$/i.test(p.recipient) || BigInt(p.recipient)===0n) throw Error('Invalid recipient or minimum')
  return { src:chains[p.chain],dst:chains[p.target_chain],from:p.chain,to:p.target_chain,recipient:getAddress(p.recipient),
    amount,min,limit:uint(p.max_fee_wei),sourceHash:p.source_hash,destinationHash:p.destination_hash }
}

function sendOptions (route) {
  return {
    dstEid:route.dst.eid,to:zeroPadValue(route.recipient,32),
    amountLD:route.amount,minAmountLD:route.min,extraOptions:'0x',composeMsg:'0x',oftCmd:'0x'
  }
}

async function verifyPeer (provider,from,to) {
  const account = new Contract(chains[from].oft,oft,provider)
  const [token,peer] = await Promise.all([account.token(),account.peers(chains[to].eid)])
  if (!same(token,usdt[from]) || !same(peer,zeroPadValue(chains[to].oft,32))) throw Error('Unverified USDT0 token or endpoint')
  return account
}

// Bind the authorized minimum directly in OFT calldata. The SDK's generic
// bridge preset computes a different minimum and cannot carry this constraint.
export async function prepareBridge (route,owner,source,target,readonly) {
  const [contract]=await Promise.all([verifyPeer(source,route.from,route.to), verifyPeer(target,route.to,route.from)])
  const opts=sendOptions(route)
  const [, , expected] = await contract.quoteOFT(opts)
  if (expected.amountSentLD!==route.amount || expected.amountReceivedLD<route.min || expected.amountReceivedLD>route.amount) throw Error('Invalid OFT quote')
  const fee=await contract.quoteSend(opts,false)
  if (fee.lzTokenFee!==0n || fee.nativeFee>=route.limit) throw Error('Unsupported token fee or excessive fee')
  const tx={to:route.src.oft,value:fee.nativeFee,data:oft.encodeFunctionData('send',[opts,[fee.nativeFee,0n],owner])}
  const {fee:gas}=await readonly.quoteSendTransaction(tx)
  if (gas<=0n || gas+fee.nativeFee>route.limit) throw Error('Fee exceeds limit')
  return {tx,gasCap:route.limit-fee.nativeFee,total:gas+fee.nativeFee,received:expected.amountReceivedLD}
}

function events (r,contract,abi,name) {
  const topic=abi.getEvent(name).topicHash
  return r.logs.filter(l=>same(l.address,contract) && same(l.topics[0],topic) && !l.removed)
    .map(l=>abi.decodeEventLog(name,l.data,l.topics))
}

// Match both chain receipts to a single protocol message. A transfer of the
// same amount, or even a receipt for another message, cannot settle this run.
export function settlementProof (route,owner,tx,source,destination) {
  const unknown={state:'unknown',tx_hash:route.sourceHash}
  if (!source || !tx || !same(source.hash,route.sourceHash) || !same(tx.hash,route.sourceHash) ||
      !same(tx.to,route.src.oft) || !same(tx.from,owner) || !same(source.to,tx.to) || !same(source.from,owner)) return unknown
  const [opts,fee,refund]=oft.decodeFunctionData('send',tx.data)
  if (!same(refund,owner) || opts.dstEid!==BigInt(route.dst.eid) || !same(opts.to,zeroPadValue(route.recipient,32)) ||
      opts.amountLD!==route.amount || opts.minAmountLD!==route.min || opts.composeMsg!=='0x' || opts.oftCmd!=='0x' ||
      opts.extraOptions!=='0x' || fee.nativeFee!==tx.value || fee.lzTokenFee!==0n || tx.value>route.limit) return unknown
  if (source.status===0) return {...unknown,state:'rejected'}
  if (source.status!==1) return unknown
  const sent=events(source,route.src.oft,oft,'OFTSent')
  if (sent.length!==1) return unknown
  const message=sent[0]
  if (!isHash(message.guid) || message.dstEid!==BigInt(route.dst.eid) || !same(message.fromAddress,owner) ||
      message.amountSentLD!==route.amount || message.amountReceivedLD<route.min || message.amountReceivedLD>route.amount) return unknown
  if (!route.destinationHash) return {...unknown,state:'in_transit'}
  if (!destination || destination.status!==1 || !same(destination.hash,route.destinationHash)) return unknown
  const received=events(destination,route.dst.oft,oft,'OFTReceived').filter(e=>same(e.guid,message.guid))
  const payouts=events(destination,usdt[route.to],erc,'Transfer').filter(e=>same(e.to,route.recipient) && e.value===message.amountReceivedLD)
  if (received.length!==1 || !same(received[0].toAddress,route.recipient) || received[0].srcEid!==BigInt(route.src.eid) ||
      received[0].amountReceivedLD!==message.amountReceivedLD || payouts.length!==1) return unknown
  return {state:'settled',tx_hash:route.sourceHash,guid:message.guid,received:message.amountReceivedLD.toString(),destination_hash:route.destinationHash}
}

async function finalized (provider,hash) {
  const r=await provider.getTransactionReceipt(hash)
  if (!r) return null
  const [final,canonical]=await Promise.all([provider.getBlock('finalized'),provider.getBlock(r.blockNumber)])
  if (!final || final.number<r.blockNumber || !same(canonical?.hash,r.blockHash)) return null
  return r
}

export async function lookupBridge (route,owner,source,target) {
  const r=await finalized(source,route.sourceHash)
  if (!r) return {state:'in_transit',tx_hash:route.sourceHash}
  const tx=await source.getTransaction(route.sourceHash)
  if (r.status===1) await Promise.all([verifyPeer(source,route.from,route.to),verifyPeer(target,route.to,route.from)])
  const dest=route.destinationHash ? await finalized(target,route.destinationHash) : null
  return settlementProof(route,owner,tx,r,dest)
}
