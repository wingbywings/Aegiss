import assert from 'node:assert/strict'
import test from 'node:test'
import { zeroPadValue } from 'ethers'
import { bridgePolicy, erc, oft, settlementProof, lookupBridge, prepareBridge } from './fast-bridge.mjs'
import { usdt, validate } from './policy.mjs'

const owner='0x'+'1'.repeat(40)
const recipient='0x'+'2'.repeat(40)
const guid='0x'+'3'.repeat(64)
const source='0x'+'4'.repeat(64)
const destination='0x'+'5'.repeat(64)
const request={mode:'wdk_fast_bridge',wallet_alias:'mock',action:'bridge-proof',params:{
  chain:'eth',target_chain:'arbitrum',recipient,amount:'1000000',min_received:'990000',max_fee_wei:'100',source_hash:source,destination_hash:destination
}}
const route=bridgePolicy(request)
const send=[route.dst.eid,zeroPadValue(recipient,32),route.amount,route.min,'0x','0x','0x']
const data=oft.encodeFunctionData('send',[send,[70n,0n],owner])
const tx={hash:source,from:owner,to:route.src.oft,data,value:70n}

function log (address,abi,name,args) {
  return {address,...abi.encodeEventLog(name,args)}
}
function receipts () {
  const sent=log(route.src.oft,oft,'OFTSent',[guid,route.dst.eid,owner,route.amount,995000n])
  const received=log(route.dst.oft,oft,'OFTReceived',[guid,route.src.eid,recipient,995000n])
  const actual=log(usdt.arbitrum,erc,'Transfer',[route.dst.oft,recipient,995000n])
  return [
    {hash:source,from:owner,to:route.src.oft,status:1,fee:10n,logs:[sent]},
    {hash:destination,status:1,logs:[received,actual]}
  ]
}

test('immutable policy excludes arbitrary execution and rejects invalid limits',()=>{
  assert.throws(()=>validate(request))
  for (const bad of [{target_chain:'eth'},{amount:'0'},{max_fee_wei:'0'},{min_received:'1000001'},{recipient:'0x'+'0'.repeat(40)},{destination_hash:source},{data:'0x'},{token:usdt.eth},{target_chain:'bsc'}]) {
    assert.throws(()=>bridgePolicy({...request,params:{...request.params,...bad}}))
  }
})

test('only matching final USDT0 messages with a matching transfer prove settlement',()=>{
  const [s,d]=receipts()
  const prove=(src,dst)=>settlementProof(route,owner,tx,src,dst)
  const ok=prove(s,d)
  assert.equal(ok.state,'settled')
  assert.equal(ok.guid,guid)
  assert.equal(ok.received,'995000')
  assert.equal(prove({...s,status:0},d).state,'rejected')
  // Actual mined gas exceeding limit must not deadlock finalized settlement or revert.
  assert.equal(prove({...s,fee:999n},d).state,'settled')
  assert.equal(prove({...s,status:0,fee:999n},d).state,'rejected')
  // Value sent to OFT exceeding limit is still rejected as unknown.
  assert.equal(settlementProof({...route,limit:69n},owner,tx,s,d).state,'unknown')
  assert.equal(settlementProof({...route,destinationHash:undefined},owner,tx,s,null).state,'in_transit')
  assert.equal(settlementProof({...route,min:980000n},owner,tx,s,d).state,'unknown')
  assert.equal(settlementProof(route,recipient,tx,s,d).state,'unknown')
  for (const bad of [null,{...d,status:0},{...d,hash:source},{...d,logs:d.logs.slice(1)},{...d,logs:d.logs.slice(0,1)},
    {...d,logs:[d.logs[0],{...d.logs[1],address:usdt.eth}]},
    {...d,logs:[{...d.logs[0],address:route.src.oft},d.logs[1]]}]) {
    assert.equal(prove(s,bad).state,'unknown')
  }
  for (const args of [[source,route.src.eid,recipient,995000n],[guid,30111,recipient,995000n],[guid,route.src.eid,owner,995000n],[guid,route.src.eid,recipient,994999n]]){
    const forged=log(route.dst.oft,oft,'OFTReceived',args)
    assert.equal(prove(s,{...d,logs:[forged,d.logs[1]]}).state,'unknown')
  }
})

function provider (chain,peer) {
  return {call:async ({data})=>{
    const call=oft.parseTransaction({data}).name
    if (call==='token') return oft.encodeFunctionResult(call,[usdt[chain]])
    if (call==='peers') return oft.encodeFunctionResult(call,[zeroPadValue(peer.oft,32)])
    if (call==='quoteOFT') return oft.encodeFunctionResult(call,[[1,2000000],[],[route.amount,995000n]])
    if (call==='quoteSend') return oft.encodeFunctionResult(call,[70n,0n])
    assert.fail(call)
  }}
}

test('offline read-only quote binds minimum amount and limits maximum spend',async()=>{
  const src=provider('eth',route.dst)
  const dst=provider('arbitrum',route.src)
  const ro={quoteSendTransaction:async()=>({fee:10n})}
  const q=await prepareBridge(route,owner,src,dst,ro)
  assert.equal(q.total,80n)
  assert.equal(q.gasCap,30n)
  assert.equal(q.tx.data,data)
  assert.equal(q.tx.to,route.src.oft)
  await assert.rejects(prepareBridge({...route,limit:79n},owner,src,dst,ro))
  await assert.rejects(prepareBridge({...route,min:997000n},owner,src,dst,ro))
  await assert.rejects(prepareBridge(route,owner,src,provider('eth',route.src),ro))
})

test('finality and canonicality are checked independently on both chains',async()=>{
  const [s,d]=receipts()
  const mock=(chain,peer,r,block,hash)=>({
    ...provider(chain,peer),getTransactionReceipt:async()=>({...r,blockNumber:101,blockHash:guid}),
    getTransaction:async()=>tx,getBlock:async(id)=>id==='finalized'?{number:block}:{hash}
  })
  const src=mock('eth',route.dst,s,102,guid)
  const dst=mock('arbitrum',route.src,d,102,guid)
  assert.equal((await lookupBridge(route,owner,src,dst)).state,'settled')
  assert.equal((await lookupBridge(route,owner,src,mock('arbitrum',route.src,d,100,guid))).state,'unknown')
  assert.equal((await lookupBridge(route,owner,src,mock('arbitrum',route.src,d,103,source))).state,'unknown')
  assert.equal((await lookupBridge(route,owner,mock('eth',route.dst,s,99,guid),dst)).state,'in_transit')
})

test('bridge submit requires an unexpired deadline in the isolated runner',()=>{
  const {source_hash,destination_hash,...params}=request.params
  const submit={...request,action:'bridge-submit',params}
  assert.throws(()=>bridgePolicy(submit))
  params.expires_ms=String(Date.now()-1)
  assert.throws(()=>bridgePolicy(submit))
  params.expires_ms=String(Date.now()+5000)
  assert.doesNotThrow(()=>bridgePolicy(submit))
})
