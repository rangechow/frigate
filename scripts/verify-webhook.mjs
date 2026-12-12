// WH-09. Starts a private Frigate and uses the local fixture, never a real
// provider. With FRIGATE_TEST_DATABASE_URL use only a disposable empty DB.
import { strict as assert } from 'node:assert'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { Agent, request } from 'node:http'
import { createServer } from 'node:net'
import { resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'

const socket = createServer()
socket.listen(0, '127.0.0.1')
await once(socket, 'listening')
const addr = '127.0.0.1:' + socket.address().port
const base = 'http://' + addr
// Keep one socket per concurrent sender. A shared fetch dispatcher can
// serialize the burst in the client before it reaches the receiver.
const senders = new Agent({keepAlive:true, maxSockets:100})
socket.close()
await once(socket, 'close')
const server = spawn(resolve('bin/frigate'), [], {
  stdio: 'inherit',
  env: {
    PATH: process.env.PATH, FRIGATE_ADDR: addr, FRIGATE_MEMORY: '1',
    FRIGATE_DATABASE_URL: process.env.FRIGATE_TEST_DATABASE_URL || '',
    FRIGATE_DSH_LAUNCHER: process.execPath,
    FRIGATE_DSH_ARGS: JSON.stringify([resolve('scripts/test-executor.mjs')]),
  },
})
async function api(path, body, method = body ? 'POST' : 'GET') {
  const response = await fetch(base + '/api/' + path, {
    method, headers:{'Content-Type':'application/json'}, body:JSON.stringify(body),
  })
  assert(response.ok, path + ' HTTP ' + response.status)
  return response.json()
}
try {
  for (let i=0; i<100; i++) {
    if ((await fetch(base+'/healthz').catch(()=>null))?.ok) break
    assert(server.exitCode === null && i<99, 'test server did not start')
    await sleep(100)
  }
  const agent = await api('agents', {spec:{identity:{name:'WH-09 leader'}}})
  await api('agents/'+agent.id+'/publish', {expected_draft_revision:1})
  const team = await api('teams', {name:'WH-09',leader_agent_id:agent.id})
  const endpoint = 'teams/'+team.id+'/webhook'
  const {config} = await api(endpoint)
  const {path} = await api(endpoint, {...config, enabled:true, keywords:['ERROR'], description:'分析异常日志'}, 'PUT')
  const receipts = new Set()
  const filtered = [], accepted = []
  async function send(n) {
    const hit = n % 20 === 0
    const start = performance.now()
    const {status,body} = await new Promise((resolve,reject)=>{
      const req = request(base+path, {
        method:'POST', agent:senders, headers:{'Content-Type':'text/plain'},
        signal:AbortSignal.timeout(15000)
      }, res=>{
        let body = ''
        res.setEncoding('utf8')
        res.on('data', chunk=>{ body+=chunk })
        res.on('end', ()=>resolve({status:res.statusCode,body}))
        res.on('error',reject)
      })
      req.on('error',reject)
      req.end((hit?'ERROR':'INFO')+' sequence='+n)
    })
    const result = JSON.parse(body)
    assert.equal(status, hit ? 202 : 200)
    assert.equal(result.status, hit ? 'accepted' : 'filtered')
    if (hit) receipts.add(result.receipt_id)
    const times = hit ? accepted : filtered
    times.push(performance.now()-start)
  }
  const start = performance.now()
  const batches = []
  for(let i=0; i<60; i++){
    await sleep(Math.max(0,start+i*1000-performance.now()))
    batches.push(Promise.allSettled(Array.from({length:100},(_,j)=>send(i*100+j))))
  }
  const responses = (await Promise.all(batches)).flat()
  const errors = responses.filter(r=>r.status==='rejected')
  assert.equal(errors.length,0,errors[0]?.reason?.message)
  assert.equal(receipts.size,300)
  const p95 = times => times.sort((a,b)=>a-b)[Math.ceil(times.length*.95)-1].toFixed(1)
  console.log('WH-09: 6000 HTTP responses in '+((performance.now()-start)/1000).toFixed(1)+' s')
  console.log('p95 (ms) — filtered '+p95(filtered)+', accepted '+p95(accepted)+', all '+p95(filtered.concat(accepted)))
  let stats
  for(let i=0;i<120;i++){
    stats = (await api(endpoint)).stats
    if(!stats.pending) break
    await sleep(500)
  }
  assert.deepEqual(stats,{filtered:5700,created:300})
  const ids = new Set()
  let cursor = ''
  do {
    const page = await api('works?limit=100&assignee_id='+team.id+'&cursor='+cursor)
    for(const w of page.items){
      assert(receipts.delete(w.webhook.receipt_id))
      ids.add(w.id)
    }
    cursor = page.next_cursor
  } while(cursor)
  assert.equal(receipts.size,0)
  assert.equal(ids.size,300)
  console.log('WH-09 passed: 5700 filtered, 300 receipts linked to 300 distinct Works')
} finally {
  senders.destroy()
  if(server.exitCode===null && server.signalCode===null) {
    server.kill('SIGTERM')
    await once(server,'exit')
  }
}
