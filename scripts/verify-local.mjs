// End-to-end validation in a new memory-only workspace. No personal DSH
// profile, external model, SSH host or pre-existing Frigate instance is used.
import assert from 'node:assert/strict'
import { verifyCodexAutomation } from './verify-codex-automation.mjs'
import { randomBytes, randomUUID } from 'node:crypto'
import { spawn, execFileSync } from 'node:child_process'
import { createServer } from 'node:https'
import { createServer as tcp } from 'node:net'
import { once } from 'node:events'
import { readFileSync, writeFileSync, mkdirSync, mkdtempSync, realpathSync, rmSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { tmpdir } from 'node:os'
import { setTimeout as sleep } from 'node:timers/promises'
import { checkAdministrator } from './installation/check.mjs'
import { mockProvider } from '../runtime/test/provider.mjs'
import { mockResponses } from '../runtime/test/responses.mjs'

const browser = process.argv.includes('--browser')
const mirrorTest = process.argv.includes('--remote-fixture')
const codex = process.argv.includes('--codex')
assert([browser,mirrorTest,codex].filter(Boolean).length<=1,'Choose one fixture per process')
if(codex)assert(process.env.FRIGATE_CODEX_BIN?.startsWith('/'),'Set FRIGATE_CODEX_BIN to the Codex CLI absolute path')
const root = realpathSync(mkdtempSync(join(tmpdir(),'frigate-check-')))
const home=join(root,'home'), workspace=join(root,'workspace')
if(!mirrorTest)mkdirSync(home,{mode:0o700})
mkdirSync(workspace,{mode:0o700})
const fakeKey='fixture-'+randomUUID()
const password=randomUUID()
const listen=async server=>{
  server.listen(0,'127.0.0.1')
  await once(server,'listening')
  return server.address().port
}
let server, provider, mirror
const cleanup=[]
try {
  if(mirrorTest){
    const {readOnlyMirror}=await import('../runtime/test/sftp.mjs')
    mirror=await readOnlyMirror({after:fn=>cleanup.push(fn)},{home,dir:root})
  }
  const probe=tcp(), port=await listen(probe)
  await new Promise(resolve=>probe.close(resolve))
  const base='http://127.0.0.1:'+port
  const cert=join(root,'tls.crt'),key=join(root,'tls.key'),conf=join(root,'tls.cnf')
  writeFileSync(conf,'[req]\ndistinguished_name=dn\nprompt=no\nx509_extensions=san\n[dn]\nCN=127.0.0.1\n[san]\nsubjectAltName=IP:127.0.0.1\nbasicConstraints=CA:TRUE\n')
  execFileSync('openssl',['req','-x509','-newkey','rsa:2048','-days','1','-nodes','-config',conf,'-keyout',key,'-out',cert],{stdio:'pipe'})
  // Codex's TLS stack distinguishes an issuing CA from its leaf certificate.
  let serverCert=cert, serverKey=key
  if(codex){
    serverCert=join(root,'server.crt')
    serverKey=join(root,'server.key')
    const csr=join(root,'server.csr'), extensions=join(root,'server.cnf')
    writeFileSync(extensions,'subjectAltName=IP:127.0.0.1\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\n')
    execFileSync('openssl',['req','-new','-newkey','rsa:2048','-nodes','-subj','/CN=frigate-local','-keyout',serverKey,'-out',csr],{stdio:'pipe'})
    execFileSync('openssl',['x509','-req','-days','1','-in',csr,'-CA',cert,'-CAkey',key,'-set_serial','2','-extfile',extensions,'-out',serverCert],{stdio:'pipe'})
  }
  const calls=[],teamResponses=[]
  const responses=mockResponses({key:fakeKey,answer:body=>{
    calls.push(body)
    if(teamResponses.length)return teamResponses.shift()
    const history=JSON.stringify(body.input)
    if(history.includes('HOLD_OPEN'))return null
    if(history.includes('TEST_COMMENT'))return history.includes('function_call_output')?'reported':
      {name:'frigate_comment',args:{content:'FRIGATE_MOCK_COMMENT'}}
    return history.match(/REMEMBER-([a-f0-9]+)/)?.[1]??'FRIGATE_OK'
  }})
  const model=mockProvider({key:fakeKey,onRequest:b=>calls.push(b)})
  const teamModel=mockProvider({key:fakeKey,answer:b=>{
    calls.push(b)
    return teamResponses.shift()??'Unexpected extra model request'
  }})
  const remoteModel=mockProvider({key:fakeKey,answer:body=>{
    const history=JSON.stringify(body.messages)
    const token=history.match(/Remember this test token ([a-f0-9-]+)/)?.[1]
    if(history.includes('Write a long explanation'))return null
    if(token)return token
    if(!history.includes('Read-only acceptance'))return 'FRIGATE_OK'
    const tools=body.messages.filter(x=>x.role==='tool')
    if(tools.length===0)return {name:'rw_read_file',args:{path:mirror.file}}
    const marker=history.match(/FROM_SFTP_[a-f0-9-]+/)?.[0]
    assert(marker && !history.includes('LOCAL_MIRROR_DO_NOT_READ'),'wrong workspace')
    return tools.length===1?{name:'frigate_comment',args:{content:marker}}:'Reported'
  }})
  provider=createServer({cert:readFileSync(serverCert),key:readFileSync(serverKey)},(req,res)=>
    (codex&&req.url==='/v1/responses'?responses:mirrorTest?remoteModel:teamResponses.length?teamModel:model)(req,res))
  const endpoint='https://127.0.0.1:'+await listen(provider)+'/v1'
  const env={
    PATH:process.env.PATH, HOME:root, FRIGATE_ADMIN_PASSWORD:password, FRIGATE_MEMORY:'1',
    FRIGATE_DSH_ROOTS:workspace, FRIGATE_DSH_HOME:home, FRIGATE_ADDR:'127.0.0.1:'+port,
    FRIGATE_MODEL_ENDPOINTS:endpoint, FRIGATE_CREDENTIAL_ENVS:'LOCAL_TEST_ONLY', LOCAL_TEST_ONLY:fakeKey,
    NODE_EXTRA_CA_CERTS:cert, FRIGATE_DSH_V2_LAUNCHER:process.execPath,
    FRIGATE_DSH_V2_ARGS:JSON.stringify([resolve(browser?'scripts/test-v2.mjs':'runtime/dist/index.js')]),
    FRIGATE_CREDENTIAL_DIR:join(root,'vault'),FRIGATE_CREDENTIAL_KEY:randomBytes(32).toString('base64')
  }
  if(mirrorTest){
    Object.assign(env,mirror.env)
    env.FRIGATE_DSH_ROOTS=mirror.environment.cwd
  }
  if(codex)env.FRIGATE_CODEX_BIN=process.env.FRIGATE_CODEX_BIN
  if(browser){
    env.FRIGATE_CODEX_BIN=process.execPath // only advertised by the browser fixture
    env.FRIGATE_RESOURCES=join(root,'catalog.json')
    writeFileSync(env.FRIGATE_RESOURCES,JSON.stringify([
      {kind:'mcp',ref:'test-mcp',name:'Test MCP',options_schema:{tools:{type:'array',enum:['query','inspect']}}},
      {kind:'memory',ref:'test-memory',name:'Test memory'}
    ]))
  }
  server=spawn(resolve(process.env.FRIGATE_BIN||'bin/frigate'),[],{env,stdio:'inherit'})
  let up=false
  for(let i=0;i<80&&server.exitCode===null&&!server.signalCode;i++){
    try{if((await fetch(base+'/healthz')).ok){up=true;break}}catch{}
    await sleep(100)
  }
  assert(up,'local server did not start')
  if(browser){
    const chrome=spawn(process.execPath,['scripts/web-smoke.cjs'],{env:{...process.env,FRIGATE_ADMIN_PASSWORD:password,FRIGATE_PASSWORD:'',BASE_URL:base,TEST_ROOT:workspace,CHECK_MODEL:'1',SKIP_SETUP:'0'},stdio:'inherit'})
    assert.equal((await once(chrome,'exit'))[0],0)
  }else{
    let cookie=''
    const api=async(path,data,method=data?'POST':'GET')=>{
      const res=await fetch(base+'/api/'+path,{method,headers:{cookie,'Content-Type':'application/json','Idempotency-Key':randomUUID()},body:data?JSON.stringify(data):undefined})
      if(res.headers.has('set-cookie'))cookie=res.headers.get('set-cookie').split(';')[0]
      const raw=await res.text()
      assert(!raw.includes(fakeKey),'secret in response')
      const obj=JSON.parse(raw)
      if(!res.ok)throw Error(path+': '+obj.code+' '+obj.message)
      return obj
    }
    const poll=async(path,test)=>{
      let value
      for(let i=0;i<400;i++){
        value=await api(path)
        if(test(value))return value
        if(['failed','cancelled','stale'].includes(value.status)||value.execution_observation==='unknown')throw Error(path+' '+value.status+' '+(value.code||value.error||value.message))
        await sleep(150)
      }
      throw Error('Timed out '+path)
    }
    const credentials={username:'fixture',password:randomUUID()}
    await checkAdministrator(api,password,credentials)
    await api('settings/credentials',{name:'fixture',ref:'cred',purpose:'model',source:'environment',source_ref:'LOCAL_TEST_ONLY',endpoint})
    await api('settings/providers',{name:'Local',ref:'local',credential_ref:'cred',endpoint})
    await api('settings/models',{name:'Model',ref:'chat',provider_ref:'local',model_id:'frigate-test'})
    if(codex){
      await api('settings/codex',{expected_revision:0,auth_mode:'api_key',provider_ref:'local'},'PUT')
      await api('settings/models',{name:'Codex',ref:'codex-model',engine:'codex',model_id:'frigate-test'})
    }
    const selected=mirrorTest?{kind:'remote',workspace_ref:'qa',cwd:mirror.environment.cwd,root:mirror.environment.root,default_directory:mirror.environment.directory}:{kind:'local',root:workspace}
    await api('settings/environments',{name:'Test',ref:'test',...selected,access:'read',scope:'all',capacity:1})
    await api('settings/runtime',{expected_revision:1,profile_ref:'frigate',default_model_ref:'chat',default_environment_ref:'test',concurrency:2,timeout_seconds:60},'PUT')
    if(mirrorTest){
      const verify=spawn(process.execPath,['scripts/verify-deployment.mjs'],{stdio:'inherit',env:{
        PATH:process.env.PATH,HOME:root,FRIGATE_ACCEPTANCE:'remote-read-only',FRIGATE_TEST_URL:base,
        FRIGATE_TEST_ENVIRONMENT:'test',FRIGATE_TEST_MODEL:'chat',FRIGATE_TEST_USERNAME:credentials.username,FRIGATE_TEST_PASSWORD:credentials.password,
        FRIGATE_TEST_MARKER_FILE:'sample.txt',FRIGATE_TEST_MARKER:'FROM_SFTP_'+mirror.marker,
      }})
      assert.equal((await once(verify,'exit'))[0],0)
      assert(mirror.ops.some(([op,path])=>op==='read'&&path===mirror.file))
      console.log('PASS deployment script against isolated loopback SFTP fixture')
    }else{
      for(const path of ['runtime','environments/test',codex?'models/codex-model':'models/chat']){
        const {check_id}=await api('settings/'+path+'/check',codex?{engine:'codex'}:{})
        await poll('settings/checks/'+check_id,c=>c.status==='passed')
        console.log('PASS check',path)
      }
      const agent=await api('agents',{spec:{identity:{name:'Integration test'},instructions:'Frigate local role',
        ...(codex&&{execution:{engine:'codex'},model:{ref:'codex-model'}})}})
      const a='agents/'+agent.id
      const session=await api(a+'/debug-sessions',{expected_draft_revision:1})
      const debug='debug-sessions/'+session.id
      const message=content=>api(debug+'/messages',{content})
      const ended=run=>poll('runs/'+run.id,r=>r.status==='completed')
      const marker=randomBytes(8).toString('hex')
      const one=await ended(await message('REMEMBER-'+marker))
      const two=await ended(await message('Repeat the marker.'))
      assert.equal(one.result,marker);assert.equal(two.result,marker)
      assert(two.actual.resumed&&one.session_id===two.session_id)
      assert(!JSON.stringify(two.input_snapshot).includes(marker))
      assert(!JSON.stringify((codex?calls.at(-1).input:calls.at(-1).messages).at(-1)).includes(marker))
      assert(JSON.stringify(calls.at(-1)).includes('Frigate local role'),'missing Agent instructions')
      console.log('PASS two independent',codex?'Codex':'DSH','processes resumed one persistent session')
      await api(a+'/publish',{expected_draft_revision:1})
      const work=await api('works',{title:'TEST_COMMENT',assignee_type:'agent',assignee_id:agent.id})
      const run=await ended({id:work.trigger_result[0].run_id})
      const comments=await api('works/'+work.entity.id+'/comments')
      assert.equal(comments.items[0]?.content,'FRIGATE_MOCK_COMMENT')
      assert.equal(comments.items[0].run_id,run.id)
      const log=await api('runs/'+run.id+'/events')
      assert(log.items.some(e=>e.type==='action'))
      assert.equal(log.items.filter(e=>e.type==='terminal').length,1)
      console.log('PASS registered platform tool, receipt, transcript and user-visible comment')
      if(codex)await verifyCodexAutomation(api,base,agent,'api_key',1)
      // Serialize the three real SDK processes at this single test environment.
      // The fake endpoint emits tool calls; all authorization, scheduling and
      // durable history are performed by the production runtime and Go server.
      const member=await api('agents',{spec:{identity:{name:'QA'},instructions:'Verify local release'}})
      await api('agents/'+member.id+'/publish',{expected_draft_revision:1})
      const team=await api('teams',{name:'SDK team',leader_agent_id:agent.id,members:[{agent_id:member.id,role_description:'QA'}]})
      teamResponses.push(
        {name:'frigate_update_work',args:{status:'in_progress'}},
        {name:'frigate_comment',args:{content:'Please verify release',mention_agent_ids:[member.id]}},
        {name:'frigate_team_activity',args:{outcome:'action',reason:'Requested QA'}},
        'delegated',
        {name:'frigate_add_artifact',args:{kind:'report',name:'QA evidence',content_or_ref:'PASS'}},
        {name:'frigate_comment',args:{content:'QA passed'}},
        'verified',
        {name:'frigate_comment',args:{content:'Review requested'}},
        {name:'frigate_update_work',args:{status:'in_review'}},
        {name:'frigate_team_activity',args:{outcome:'action',reason:'Submitted for review'}},
        'review'
      )
      const teamWork=await api('works',{title:'Release readiness',assignee_type:'team',assignee_id:team.id})
      const teamPath='works/'+teamWork.entity.id
      const runs=await poll(teamPath+'/runs',v=>{
        const lost=v.items.find(r=>r.execution_observation==='unknown'||['failed','cancelled'].includes(r.status))
        if(lost)throw Error('Team turn: '+(lost.failure_reason||lost.status))
        return v.items.length===3&&v.items.every(r=>r.status==='completed')
      })
      const [summary,memberRun,lead]=runs.items
      assert.deepEqual([lead.result,memberRun.result,summary.result],['delegated','verified','review'])
      assert(summary.actual.resumed&&summary.session_id===lead.session_id&&memberRun.session_id!==lead.session_id)
      assert.equal(summary.plan_snapshot.task.triggers[0].source,'member_reply')
      assert.equal((await api(teamPath+'/artifacts')).items.length,1)
      const ready=await api(teamPath)
      assert.equal(ready.status,'in_review')
      await api(teamPath,{status:'done',expected_revision:ready.revision},'PUT')
      assert.equal((await api(teamPath)).status,'done')
      if(codex){
        assert.equal(lead.plan_snapshot.runtime.engine,'codex')
        assert.equal(memberRun.plan_snapshot.runtime.engine??'dsh','dsh')
      }
      console.log('PASS',codex?'mixed Codex + DSH':'DSH','Team delegation, QA artifact, leader resume and human acceptance')
      const waiting=await message('HOLD_OPEN')
      await poll('runs/'+waiting.id,r=>r.status==='running')
      const personal = {expected_revision:1,auth_mode:'chatgpt'}
      if(codex) await assert.rejects(api('settings/codex',personal,'PUT'),/codex_busy/)
      await api('runs/'+waiting.id+'/cancel',{})
      await poll('runs/'+waiting.id,r=>r.status==='cancelled')
      if(codex){
        const before=calls.length
        const next=await api('settings/codex',personal,'PUT')
        assert(next.owned_by_me && next.revision===2)
        await assert.rejects(message('This session has stale credentials'),/resource_changed/)
        const {check_id}=await api('settings/models/codex-model/check',{engine:'codex'})
        const failed=await poll('settings/checks/'+check_id,c=>c.status==='failed')
        assert.equal(failed.code,'chatgpt_login_required')
        assert.equal(calls.length,before,'a missing subscription fell back to the API key')
        await api('settings/codex',{expected_revision:2,auth_mode:'api_key',provider_ref:'local'},'PUT')
        await assert.rejects(message('Returning to the same provider still requires a new session'),/resource_changed/)
        const after=await api('works',{title:'TEST_COMMENT after switch',assignee_type:'agent',assignee_id:agent.id})
        const newRun=await ended({id:after.trigger_result[0].run_id})
        assert.equal(newRun.plan_snapshot.runtime.model.auth_revision,3)
        assert(run.agent_version_id && newRun.agent_version_id===run.agent_version_id)
        console.log('PASS system credential switch rejects stale sessions, no key fallback, same Agent release')
      }
      await api(debug,undefined,'DELETE')
      const {existsSync}=await import('node:fs')
      for(let i=0;i<100&&existsSync(join(home,'frigate-debug',session.id));i++)await sleep(150)
      assert(!existsSync(join(home,'frigate-debug',session.id)),'debug session data was not cleaned')
      console.log('PASS cooperative cancellation and isolated debug storage cleanup')
    }
  }
}finally{
 if(server&&server.pid&&server.exitCode===null&&!server.signalCode){server.kill('SIGTERM');await once(server,'exit')}
 if(provider){provider.closeAllConnections();provider.close()}
 for(const fn of cleanup)fn()
 rmSync(root,{recursive:true,force:true})
}
