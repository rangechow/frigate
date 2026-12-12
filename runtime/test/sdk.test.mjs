import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, existsSync, writeFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { createInterface } from 'node:readline'
import { mockProvider } from './provider.mjs'

function context(t) {
  const dir = mkdtempSync('/tmp/frigate-e2e-')
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const home = dir + '/home'
  const cwd = dir + '/cwd'
  mkdirSync(cwd)
  const key = 'key-' + randomUUID()
  const plan = { run_id: 'r1', execution_instance: 'i1', purpose: 'debug', debug_session_id: randomUUID(),
    runtime: { profile: 'frigate', model: { id: 'frigate-test', provider: 'local' } },
    environment: { ref: 'local', kind: 'local', root: cwd, directory: cwd, access: 'read' },
    config: { instructions: 'Role: QA' }, message: 'REMEMBER-' + randomUUID().replaceAll('-','') }
  async function run({ check, answer, request = plan, env } = {}) {
    const proc = spawn(process.execPath, ['dist/index.js'], { env: { PATH: process.env.PATH, HOME: dir, FRIGATE_DSH_HOME: home,
      FRIGATE_EXPECT_CREDENTIAL_SOURCE: 'environment', FRIGATE_MODEL_API_KEY: key, ...env }, timeout: 30_000 })
    const exit = once(proc, 'exit')
    const messages = []
    let stderr = ''
    proc.stderr.on('data', chunk => { stderr += chunk })
    const send = frame => proc.stdin.write(JSON.stringify({ v: 2, run_id: request.run_id,
      execution_instance: request.execution_instance, ...frame }) + '\n')
    for await (const line of createInterface({ input: proc.stdout })) {
      assert(!line.includes(key))
      const event = JSON.parse(line)
      if (event.type === 'ready') {
        send(check ? { type: 'check', kind: check, request_id: 'check-1', plan: request } : { type: 'execute', plan: request })
      } else {
        if (!check) assert.equal(event.seq, messages.length + 1)
        messages.push(event)
        answer?.(event, send)
      }
    }
    const [status] = await exit
    assert.equal(status, 0, stderr)
    assert(!stderr.includes(key))
    assert(messages.length > 0)
    return messages
  }
  return { dir, home, key, plan, run }
}

async function provider(t, c, handler = {}) {
  const server = createServer(mockProvider({ key: c.key, ...handler }))
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  t.after(() => server.close())
  c.plan.runtime.model.base_url = 'http://127.0.0.1:' + server.address().port + '/v1'
}

test('isolated profile check with actual installed SDK and no model request', async t => {
  const c = context(t)
  for (const check of ['runtime','environment']) {
    const [result] = await c.run({check})
    assert.equal(result.ok, true, JSON.stringify(result))
    assert.equal(result.result.sdk_version, '0.2.2-rc.5')
  }
})

test('SDK loopback model, two-process resume, owned cleanup', async t => {
  const c = context(t)
  const requests = []
  await provider(t, c, { onRequest: body => requests.push(body) })
  const [result] = await c.run({check:'model'})
  assert.equal(result.ok, true, JSON.stringify(result))
  const first = await c.run()
  assert.equal(first.at(-1).type, 'completed', JSON.stringify(first))
  assert.equal(first.at(-1).text, c.plan.message.slice(9))
  assert.deepEqual(first.slice(0,3).map(x => x.type), ['session', 'accepted', 'started'])
  assert(JSON.stringify(requests.at(-1)).includes('Role: QA'))
  assert(!JSON.stringify(requests.at(-1).tools).includes('frigate_comment'))
  c.plan.message = 'recall token'
  c.plan.session = { mode: 'resume', id: first[0].session_id }
  const second = await c.run()
  assert.equal(second.at(-1).type, 'completed', JSON.stringify(second))
  assert.equal(second.at(-1).text, first.at(-1).text)
  assert.equal(second[0].resumed, true)
  assert.equal(second[0].session_id, first[0].session_id)
  const [cleanup] = await c.run({check:'cleanup'})
  assert(cleanup.ok)
  assert(!existsSync(c.home + '/frigate-debug/' + c.plan.debug_session_id))
})

test('SDK tool registration and structured action reply', async t => {
  const c = context(t)
  await provider(t,c)
  c.plan.purpose='work'
  c.plan.work={ title: 'TEST_COMMENT' }
  const events = await c.run({ answer: (event, send) => {
    if(event.type==='action') send({ type:'action_result', request_id:event.request_id, ok:true, operation_id:'op-1', result:{comment_id:'c-1'} })
  } })
  assert.equal(events.at(-1).text, 'FRIGATE_TOOL_OK', JSON.stringify(events))
  assert.equal(events.find(f => f.type==='action').action.comment.content, 'FRIGATE_MOCK_COMMENT')
})

test('user answers go through the SDK interaction request and resume the turn', async t => {
  const c = context(t)
  const requests = []
  await provider(t,c, {answer(body) {
    requests.push(body)
    if (requests.length === 1) return { name:'ask_user_question', args:{ questions:[{id:'one',question:'Which environment?'}] } }
    return 'answered'
  }})
  const events = await c.run({ answer: (event, send) => {
    if (event.type==='interaction') send({ type:'interaction_result', request_id:event.request_id, ok:true,
      result: { answers:[{id:'one',selected:[],custom:'workspace42'}] } })
  } })
  assert.equal(events.at(-1).type,'completed',JSON.stringify(events))
  assert.equal(events.find(x=>x.type==='interaction')?.interaction.kind,'question',JSON.stringify(events))
  assert(JSON.stringify(requests.at(-1).messages).includes('workspace42'))
})

test('cooperative cancellation confirms an aborted DSH turn', async t => {
  const c = context(t)
  await provider(t,c)
  c.plan.message='HOLD_OPEN'
  const events = await c.run({answer: (event,send) => {
    if(event.type==='started') send({type:'cancel',reason:'cancelled'})
  }})
  assert.equal(events.at(-1).type,'cancelled',JSON.stringify(events))
})

test('source mismatch blocks dispatch, debug cannot use formal memory', async t => {
  const c = context(t)
  let sent = false
  await provider(t,c,{onRequest: () => sent = true})
  const one = await c.run({ env: { FRIGATE_EXPECT_CREDENTIAL_SOURCE: 'dsh' } })
  assert.equal(one.at(-1).code,'credential_source_mismatch')
  c.plan.config.memory={ref:'production'}
  const two=await c.run()
  assert.equal(two.at(-1).code,'capability_unavailable')
  assert.equal(sent,false)
})

test('selected MCP tools and Skills are mounted, MCP calls require approval', async t => {
  const c = context(t)
  const requests = []
  await provider(t,c, {answer(body) {
    requests.push(body)
    if (requests.length === 1) return { name:'mcp__demo__inspect', args:{} }
    return 'done'
  }})
  const file = c.dir+'/catalog.json'
  writeFileSync(c.dir+'/qa.md','Apply quality checks.')
  writeFileSync(file, JSON.stringify({
    skills:{ qa: { version:'1', description:'QA workflow for testing.', file:c.dir+'/qa.md' } },
    mcp:{ demo:{ tools:['inspect'], config:{ transport:'stdio',command:process.execPath, args:[process.cwd()+'/test/mcp.mjs'] } } }
  }))
  c.plan.config.skills=[{ref:'qa',version:'1'}]
  c.plan.config.mcp=[{ref:'demo'}]
  const events = await c.run({
    env:{ FRIGATE_DSH_RESOURCES:file, FRIGATE_PASSWORD:'forbidden', FRIGATE_DATABASE_URL:'forbidden' },
    answer: (event,send) => {
      if(event.type==='interaction') send({type:'interaction_result',request_id:event.request_id,ok:true,result:{ outcome:'allowed-once' }})
    }
  })
  assert.equal(events.at(-1).type,'completed',JSON.stringify(events))
  assert.equal(events.find(x=>x.type==='interaction')?.interaction.kind,'approval',JSON.stringify(events))
  assert(JSON.stringify(requests[0].messages).includes('QA workflow for testing.'))
  const names = requests[0].tools.map(tool=>tool.function.name)
  assert(names.includes('mcp__demo__inspect'))
  assert(!names.includes('mcp__demo__write'))
  assert(JSON.stringify(requests.at(-1).messages).includes('MCP_ACCEPTED'))
})

test('the actual DSH credential store wins over environment and must match the expected source',async t => {
  const c=context(t)
  let count=0
  await provider(t,c,{onRequest:()=>count++})
  mkdirSync(c.home,{mode:0o700})
  writeFileSync(c.home+'/.credentials.yaml','version: 1\nrefs:\n  FRIGATE_MODEL_API_KEY: '+c.key+'\n',{ mode:0o600 })
  const rejected=await c.run()
  assert.equal(rejected.at(-1).code,'credential_source_mismatch')
  assert.equal(count,0)
  const accepted=await c.run({env:{FRIGATE_EXPECT_CREDENTIAL_SOURCE:'dsh', FRIGATE_MODEL_API_KEY:undefined}})
  assert.equal(accepted.at(-1).type,'completed',JSON.stringify(accepted))
  assert.equal(count,1)
})

test('registered workspace scope rejects reading files from another directory',async t => {
  const c=context(t)
  const outside=c.dir+'/private.txt'
  const sensitive=randomUUID()
  writeFileSync(outside,sensitive)
  const requests=[]
  await provider(t,c,{answer(body){
    requests.push(body)
    return requests.length===1?{name:'read',args:{file_path:outside}}:'done'
  }})
  const events=await c.run()
  assert.equal(events.at(-1).type,'completed')
  assert.equal(requests.length,2)
  assert(!JSON.stringify(requests).includes(sensitive))
  assert(events.some(e=>e.tool?.name==='read' && e.tool?.phase==='failed'))
})

test('loopback dsh-remote validates SSH mirror and reads the SFTP file instead of the local decoy',async t => {
  const c=context(t)
  const remote=await (await import('./sftp.mjs')).readOnlyMirror(t,c)
  c.plan.environment=remote.environment
  const [check]=await c.run({check:'environment',env:remote.env})
  assert.equal(check.ok,true,JSON.stringify({check,ops:remote.ops}))
  assert(remote.ops.some(([op,path])=>op==='stat'&&path===remote.environment.directory))
  const requests=[]
  await provider(t,c,{answer(body){
    requests.push(body)
    return requests.length===1?{name:'rw_read_file',args:{path:remote.file}}:'done'
  }})
  const events=await c.run({env:remote.env})
  assert.equal(events.at(-1).type,'completed', JSON.stringify(events))
  assert(remote.ops.some(([op,path])=>op==='read'&&path===remote.file))
  const names=requests[0].tools.map(tool=>tool.function.name)
  assert(names.includes('rw_read_file'))
  for(const name of ['rw_write_file','rw_exec','read','write','bash','rw_connect']) assert(!names.includes(name),name)
  assert(JSON.stringify(requests.at(-1).messages).includes(remote.marker))
  assert(!JSON.stringify(requests).includes('LOCAL_MIRROR_DO_NOT_READ'))
  const before = requests.length
  writeFileSync(c.home+'/remote-workspaces/known_hosts.json','{}')
  const denied = await c.run({env:remote.env})
  assert.equal(denied.at(-1).code, 'workspace_mismatch', JSON.stringify(denied))
  assert.equal(requests.length,before,'untrusted host must fail before submitting the prompt')
})
