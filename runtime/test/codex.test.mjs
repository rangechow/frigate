import { test } from 'node:test'
import assert from 'node:assert/strict'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { existsSync, mkdirSync, writeFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { context } from './context.mjs'
import { mockResponses } from './responses.mjs'
import { codexRoute } from '../dist/codex.js'

const bin = process.env.FRIGATE_CODEX_BIN
const integration = bin ? test : test.skip
async function fixture(t, answer = () => 'OK') {
  const c = context(t)
  const requests = []
  const provider = createServer(mockResponses({key:c.key,answer:body=>{
    requests.push(body)
    return answer(body, requests.length)
  }}))
  provider.listen(0,'127.0.0.1')
  await once(provider,'listening')
  t.after(()=>{provider.closeAllConnections();provider.close()})
  c.plan.runtime.engine='codex'
  c.plan.runtime.profile=''
  c.plan.runtime.model.base_url='http://127.0.0.1:'+provider.address().port+'/v1'
  const run = ({env,...opts}={}) => c.run({...opts,env:{FRIGATE_CODEX_BIN:bin,...env}})
  return {...c,requests,run}
}

test('Codex restricts model endpoints, settings and deployment entry', async t => {
  for (const base_url of ['http://example.com','https://user@api.example','https://api.deepseek.com','https://x.test/?key=test']) {
    assert.throws(()=>codexRoute({id:'test',provider:'test',base_url}))
  }
  assert.throws(()=>codexRoute({id:'test',provider:'test',base_url:'https://example.com',options:{max_tokens:10}}))
  const c=context(t)
  c.plan.runtime.engine='codex'
  c.plan.runtime.profile=''
  assert.equal((await c.run()).at(-1).code,'capability_unavailable')
  assert.equal((await c.run({env:{FRIGATE_CODEX_BIN:'/missing',FRIGATE_EXPECT_CREDENTIAL_SOURCE:'dsh'}})).at(-1).code,'credential_source_mismatch')
})

test('personal models use only the managed native provider and no API fallback', () => {
  const model={id:'model',provider:'openai',auth_mode:'chatgpt'}
  assert.equal(codexRoute(model).endpoint,null)
  for (const override of [{base_url:'https://example.com/v1'},{provider:'gateway'},{auth_mode:'unknown'}]) {
    assert.throws(()=>codexRoute({...model,...override}),{code:'credential_source_mismatch'})
  }
})

integration('native managed mode with an empty account fails before any turn', async t => {
  const c=context(t)
  const key='7'.repeat(64)
  const home=resolve(c.home,'frigate-codex-accounts',key)
  mkdirSync(home,{recursive:true,mode:0o700})
  c.plan.runtime={engine:'codex',profile:'',model:{id:'fixture',provider:'openai',auth_mode:'chatgpt'}}
  const env={FRIGATE_CODEX_BIN:bin,FRIGATE_CODEX_ACCOUNT:key,FRIGATE_EXPECT_CREDENTIAL_SOURCE:'chatgpt'}
  const mixed=await c.run({check:'model',env})
  assert.equal(mixed[0].code,'credential_source_mismatch')
  const out=await c.run({check:'model',env:{...env,FRIGATE_MODEL_API_KEY:undefined}})
  assert.equal(out[0].code,'chatgpt_login_required',JSON.stringify(out))
  assert(!existsSync(resolve(home,'config.toml')))
})

integration('Codex checks, isolated two-process resume, usage, cleanup and mismatched session', async t => {
  const c=await fixture(t)
  for (const check of ['runtime','environment','model']) {
    const [response]=await c.run({check})
    assert(response.ok,JSON.stringify(response))
    assert(response.result.codex_version)
  }
  assert.equal(c.requests.length,1)
  const first=await c.run()
  assert.equal(first.at(-1).type,'completed',JSON.stringify(first))
  assert.deepEqual(first.slice(0,3).map(e=>e.type),['session','accepted','started'])
  assert.equal(first.find(e=>e.type==='usage').usage.output_tokens,3)
  const id=first[0].session_id
  const original=c.plan.message
  c.plan.session={mode:'resume',id}
  c.plan.message='recall'
  const second=await c.run()
  assert.equal(second.at(-1).type,'completed',JSON.stringify(second))
  assert.equal(second[0].session_id,id)
  assert(second[0].resumed)
  const body=JSON.stringify(c.requests.at(-1))
  assert(body.includes(original) && body.includes('Role: QA') && !body.includes(c.key))
  assert(!body.includes('frigate_comment'))
  c.plan.config.instructions='changed'
  assert.equal((await c.run()).at(-1).code,'resume_rejected')
  assert.equal(c.requests.length,3)
  const [result]=await c.run({check:'cleanup',env:{FRIGATE_CODEX_BIN:undefined}})
  assert(result.ok && !existsSync(c.home+'/frigate-debug/'+c.plan.debug_session_id))
})

integration('Codex selected skill, approved MCP, role-limited platform action and its receipt',async t=>{
  const c=await fixture(t,(_,i)=>[
    {name:'skill',args:{name:'qa'}},
    {name:'mcp__demo__inspect',args:{}},
    {name:'frigate_comment',args:{content:'report'}},'ok'
  ][i-1]??'unexpected')
  c.plan.purpose='work'
  c.plan.config.skills=[{ref:'qa',version:'1'}]
  c.plan.config.mcp=[{ref:'demo'}]
  c.plan.config.knowledge=[{ref:'guide'}]
  writeFileSync(c.dir+'/qa.md','QA_SKILL_BODY')
  writeFileSync(c.dir+'/guide.md','GUIDE_BODY')
  const file=c.dir+'/mapping.json'
  writeFileSync(file,JSON.stringify({
    skills:{qa:{version:'1',description:'QA workflow.',file:c.dir+'/qa.md'}},
    knowledge:{guide:{file:c.dir+'/guide.md'}},
    mcp:{demo:{tools:['inspect'],config:{transport:'stdio',command:process.execPath,args:[resolve('test/mcp.mjs')]}}}
  }))
  const events=await c.run({env:{FRIGATE_DSH_RESOURCES:file},answer:(e,send)=>{
    if(e.type==='interaction')send({type:'interaction_result',request_id:e.request_id,ok:true,result:{outcome:'allowed-once'}})
    if(e.type==='action')send({type:'action_result',request_id:e.request_id,ok:true,result:{id:'receipt-one'}})
  }})
  assert.equal(events.at(-1).type,'completed',JSON.stringify(events))
  assert.equal(events.filter(e=>e.interaction?.kind==='approval').length,1,JSON.stringify(events))
  assert.equal(events.find(e=>e.type==='action')?.action.comment.content,'report')
  const tools=JSON.stringify(c.requests[0].tools)
  for(const name of ['mcp__demo__write','frigate_create_child_work','exec_command','shell_command','apply_patch','view_image'])
    assert(!tools.includes('"name":"'+name+'"'),name)
  for(const marker of ['QA workflow.','GUIDE_BODY','QA_SKILL_BODY','MCP_ACCEPTED','receipt-one'])
    assert(JSON.stringify(c.requests).includes(marker),marker)
})

integration('Codex interruption uses the matching turn terminal',async t=>{
  const c=await fixture(t,()=>null)
  const events=await c.run({answer:(e,send)=>{if(e.type==='started')send({type:'cancel'})}})
  assert.equal(events.at(-1).type,'cancelled',JSON.stringify(events))
})

integration('Codex user questions return through the Frigate interaction channel',async t=>{
  const c=await fixture(t,(_,i)=>i===1
    ? {namespace:'message_user',name:'request_user_input',args:{questions:[{header:'Workspace',id:'where',
        question:'Which workspace?',options:[{label:'One',description:'First'},{label:'Two',description:'Second'}]}]}}
    : 'done')
  const events=await c.run({answer:(e,send)=>{
    if(e.type==='interaction')send({type:'interaction_result',request_id:e.request_id,ok:true,
      result:{answers:[{id:'where',selected:[],custom:'workspace42'}]}})
  }})
  assert.equal(events.at(-1).type,'completed',JSON.stringify(events))
  assert.equal(events.find(e=>e.type==='interaction')?.interaction.kind,'question',JSON.stringify([c.requests[0].tools.find(t=>t.name==='message_user'),c.requests.at(-1).input.at(-1)]))
  assert(JSON.stringify(c.requests.at(-1).input).includes('workspace42'))
})

integration('Codex remote read uses the trusted SFTP mirror and rejects stale trust',async t=>{
  const c=await fixture(t,(_,i)=>i===1?{name:'rw_read_file',args:{path:mirror.file}}:'done')
  const mirror=await (await import('./sftp.mjs')).readOnlyMirror(t,c)
  c.plan.environment=mirror.environment
  const events=await c.run({env:mirror.env})
  assert.equal(events.at(-1).type,'completed',JSON.stringify(events))
  assert(mirror.ops.some(([op,path])=>op==='read'&&path===mirror.file))
  assert(JSON.stringify(c.requests).includes(mirror.marker))
  assert(!JSON.stringify(c.requests).includes('LOCAL_MIRROR_DO_NOT_READ'))
  writeFileSync(c.home+'/remote-workspaces/known_hosts.json','{}')
  const denied=await c.run({env:mirror.env})
  assert.equal(denied.at(-1).code,'workspace_mismatch')
  assert.equal(c.requests.length,2)
})
