import { test } from 'node:test'
import assert from 'node:assert/strict'
import { Readable } from 'node:stream'
import { existsSync, mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { Channel, frames, limit, sanitize } from '../dist/protocol.js'
import { workspace, debugRoot, provision } from '../dist/resources.js'
import { modelRoute, prompt } from '../dist/run.js'
import { platformTools } from '../dist/tools.js'

function setup(t) {
  const dir = realpathSync(mkdtempSync('/tmp/frigate-unit-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const home = dir + '/home'
  const cwd = dir + '/workspace'
  mkdirSync(home, {mode:0o700})
  mkdirSync(cwd)
  return {dir,home,cwd}
}

test('malformed JSONL frames and unconfirmed requests fail closed',async () => {
  for (const text of ['{}','null\n','[]\n', ' '.repeat(limit)+'\n']) {
    const input = frames(Readable.from([Buffer.from(text)]))
    await assert.rejects(input.next())
  }
  const out=[]
  const c = new Channel('run', 'instance', row=>out.push(row))
  const first=c.request('action',{type:'comment'})
  const second=c.request('interaction',{kind:'approval'})
  assert.throws(()=>c.process({v:2,run_id:'run',execution_instance:'other',type:'cancel'}))
  c.process({v:2,run_id:'run',execution_instance:'instance',type:'action_result',request_id:out[0].request_id,ok:true})
  c.process({v:2,run_id:'run',execution_instance:'instance',type:'cancel'})
  assert.equal((await first).ok,true)
  assert.equal((await second).result.outcome,'cancelled')
  assert.deepEqual(out.map(x=>x.seq), [1,2])
})

test('unknown endpoints, version drift and formal memory in debug are rejected',() => {
  for (const base_url of ['http://example.com/v1','https://key@example.com','https://api.deepseek.com:8443']) {
    assert.throws(()=>modelRoute({base_url,provider:'p',id:'test'}))
  }
  assert.equal(modelRoute({base_url:'https://api.deepseek.com',provider:'p',id:'flash'}).key,'DEEPSEEK_API_KEY')
  assert.throws(()=>provision({config:{skills:[{ref:'qa',version:'2'}]}},{skills:{qa:{version:'1'}}}))
  assert.throws(()=>provision({purpose:'debug',config:{memory:{ref:'real'}}},{}))
  assert.throws(()=>provision({purpose:'debug',config:{mcp:[{ref:'memory'}]}},{memory:{m:{server:'memory'}}}))
  assert.throws(()=>provision({config:{mcp:[{ref:'s',options:{tools:['other']}}]}},{mcp:{s:{tools:['read']}}}))
})

test('local symlink escape, managed home overlap and unowned cleanup are refused',async t => {
  const {home,dir,cwd}=setup(t)
  const env={kind:'local',ref:'unit',root:cwd,directory:cwd,access:'read'}
  assert.equal((await workspace(home,env,{})).cwd,cwd)
  symlinkSync(home, cwd+'/escape')
  await assert.rejects(workspace(home,{...env,directory:cwd+'/escape'},{}))
  await assert.rejects(workspace(home,{...env,directory:dir,root:dir},{}))
  const id=randomUUID()
  const folder=debugRoot(home,id)
  writeFileSync(folder+'/.frigate-owner','other')
  assert.throws(()=>debugRoot(home,id,true))
  assert(existsSync(folder))
  assert.throws(()=>debugRoot(home,'../../',true))
})

test('pinned dsh-remote resolves local fixture mirrors without contacting any host',async t => {
  const {home}=setup(t)
  const mirror=home+'/remote-workspaces/fixture-qa-22/app'
  mkdirSync(mirror,{recursive:true})
  const remote={host:'fixture.invalid',username:'qa',port:22,directory:'/srv/app',mirror}
  const env={ref:'test',kind:'remote',workspace_ref:'qa',cwd:mirror,root:'/srv',directory:'/srv/app',access:'read'}
  writeFileSync(mirror+'/.dsh-remote-meta.json', JSON.stringify({...remote,remotePath:remote.directory}))
  const config={remote:{qa:remote}}
  assert.equal((await workspace(home,env,config)).cwd,mirror)
  await assert.rejects(workspace(home,{...env,directory:'/srv/other'},config))
  await assert.rejects(workspace(home,env,{remote:{qa:{...remote,host:'other.invalid'}}}))
})

test('task projection distinguishes current triggers, notes, and resumed history',() => {
  const p={purpose:'work',task:{triggers:[{content:'request'}]},comments:[{content:'history'},{content:'note-one',comment_type:'note'}]}
  assert.match(prompt(p),/history/)
  assert.doesNotMatch(prompt(p),/note-one/)
  p.session={mode:'resume'}
  assert.match(prompt(p),/request/)
  assert.doesNotMatch(prompt(p),/history/)
  assert.equal(sanitize('sk-0123456789 secret Bearer abcdefg'),'[redacted] secret [redacted]')
})

test('a scheduled follow-up carries its own instruction on both new and resumed work sessions', () => {
  const trigger = { type: 'scheduled_follow_up', occurrence_id: 'o', content: '补齐今天的报价' }
  for (const mode of ['new', 'resume']) {
    const request = prompt({ purpose: 'work', work: { id: 'w' }, session: { mode },
      task: { triggers: [trigger] }, comments: [{ content: '仅供备注', comment_type: 'note' }] })
    const context = JSON.parse(request.slice(request.indexOf('\n') + 1))
    assert.deepEqual(context.current_requests, [trigger])
    assert.deepEqual(context.background_comments, [])
    assert.equal(context.work.id, 'w')
  }
})

test('platform tools map calls and preserve retry identity without accepting impersonation',async () => {
  const calls=[]
  const all=platformTools(true,async(call,action)=>{calls.push(action);return 'ok'})
  assert.equal(all.length,8)
  assert(!platformTools(false,async()=>{}).some(tool=>tool.name==='frigate_create_child_work'))
  const comment=all.find(tool=>tool.name==='frigate_comment')
  for (let i=0;i<2;i++) await comment.execute({content:'go',mention_agent_ids:['a'],replay_of_operation_id:'op-1',agent_id:'other'},{callId:'id'})
  assert.deepEqual(calls[0],calls[1])
  assert.equal(calls[0].agent_id,undefined)
  assert.equal(calls[0].replay_of_operation_id,'op-1')
  assert.deepEqual(calls[0].comment.mentions,[{id:'a',type:'agent'}])
})
