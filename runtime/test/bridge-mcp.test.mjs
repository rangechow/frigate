import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createConnection } from 'node:net'
import { once } from 'node:events'
import { openMcp } from '../dist/mcp.js'
import { frames, Channel } from '../dist/protocol.js'

async function setup(t,purpose,leader=false) {
  const events=[]
  const channel=new Channel('run','instance',event=>events.push(event))
  const host={tools:[],call(){assert.fail('unexpected downstream tool')}}
  const mcp=await openMcp({purpose,leader,execution_instance:'instance'},channel,host,[])
  const {FRIGATE_MCP_SOCKET:path,FRIGATE_MCP_TOKEN:token}=mcp.env
  const untrusted=createConnection(path)
  untrusted.on('error',()=>{})
  untrusted.write('{"token":"invalid"}\n')
  await once(untrusted,'close')
  const client=createConnection(path)
  let closed=false
  function close(){closed=true;mcp.close()}
  t.after(()=>{client.destroy();if(!closed)close()})
  const send=frame=>client.write(JSON.stringify(frame)+'\n')
  const stream=frames(client)
  const read=async()=> (await stream.next()).value
  send({token})
  send({method:'initialize',id:1,params:{protocolVersion:'2025-06-18'}})
  assert.equal((await read()).result.serverInfo.name,'frigate')
  send({method:'tools/list',id:2})
  const tools=(await read()).result.tools.map(t=>t.name)
  mcp.ready()
  return {channel,events,send,read,tools,activate:mcp.activate,close}
}
const comment={id:3,method:'tools/call',params:{name:'frigate_comment',arguments:{content:'hello'}}}

test('Frigate MCP omits actions for debug and rejects calls before a confirmed turn',async t=>{
  const debug=await setup(t,'debug',true)
  assert.deepEqual(debug.tools,[])
  debug.activate()
  debug.send(comment)
  assert.equal((await debug.read()).result.isError,true)
  assert.deepEqual(debug.events,[])
  const work=await setup(t,'work')
  assert(work.tools.includes('frigate_comment'))
  assert(!work.tools.includes('frigate_create_child_work'))
  work.send(comment)
  assert.equal((await work.read()).result.isError,true)
  assert.deepEqual(work.events,[])
})

test('Frigate MCP cancels an in-flight call without a receipt and refuses further actions', {timeout:5000}, async t=>{
  const m=await setup(t,'work',true)
  assert(m.tools.includes('frigate_create_child_work'))
  m.activate()
  m.send(comment)
  const stopped=once(m.channel.stop.signal,'abort')
  m.send({method:'notifications/cancelled',params:{requestId:3}})
  await stopped
  assert((await m.read()).result.isError)
  m.send({...comment,id:4})
  assert((await m.read()).result.isError)
  assert.equal(m.events.filter(e=>e.type==='action').length,1)
  assert.throws(m.close,{code:'execution_state_unknown'})
})
