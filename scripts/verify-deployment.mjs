#!/usr/bin/env node
// Opt-in only. Operates on an already configured Frigate integration instance.
// This script never receives a provider key or SSH credential.
import assert from 'node:assert/strict'
import {randomUUID} from 'node:crypto'
import {setTimeout as sleep} from 'node:timers/promises'
const env=process.env
if(process.argv.includes('--help')||env.FRIGATE_ACCEPTANCE!=='remote-read-only'){
  console.log('See docs/dsh-acceptance.md. Requires FRIGATE_ACCEPTANCE=remote-read-only and explicit deployment, model, environment and marker settings. Nothing was sent.')
  if(!process.argv.includes('--help'))process.exitCode=2
}else{
  await verify()
}
async function verify(){
  const required=name=>{assert(env[name], 'Missing '+name);return env[name]}
  const base=new URL(required('FRIGATE_TEST_URL'))
  assert(!base.username&&!base.password&&!base.search&&!base.hash&&base.pathname==='/')
  assert(base.protocol==='https:'||base.protocol==='http:'&&['localhost','127.0.0.1','[::1]'].includes(base.hostname),'HTTPS required')
  const model=required('FRIGATE_TEST_MODEL')
  const environment=required('FRIGATE_TEST_ENVIRONMENT')
  const marker=required('FRIGATE_TEST_MARKER_FILE')
  const expected=required('FRIGATE_TEST_MARKER')
  assert(/^[A-Za-z0-9_.-]{1,100}$/.test(marker)&&!['.','..'].includes(marker))
  assert(/^[A-Za-z0-9_-]{12,100}$/.test(expected),'Use a non-secret unique marker')
  const headers={'Content-Type':'application/json'}
  if(env.FRIGATE_PASSWORD)headers.Authorization='Basic '+Buffer.from('test:'+env.FRIGATE_PASSWORD).toString('base64')
  const api=async(path,data,method=data?'POST':'GET')=>{
    const response=await fetch(new URL('/api/'+path,base),{
      method,headers:{...headers,...(data?{'Idempotency-Key':randomUUID()}:{})},redirect:'error',
      body:data?JSON.stringify(data):undefined,signal:AbortSignal.timeout(30000)
    })
    if(response.headers.has('set-cookie'))headers.Cookie=response.headers.get('set-cookie').split(';')[0]
    const result=await response.json()
    if(!response.ok)throw Error(path+' '+response.status+' '+(result.code||'request failed'))
    return result
  }
  const wait=async(path,ready)=>{
    for(let attempt=0;attempt<180;attempt++){
      const value=await api(path)
      if(ready(value))return value
      if(value.execution_observation==='unknown')throw Error(path+' unknown outcome. Reconcile before retrying.')
      if(['failed','cancelled','completed','stale'].includes(value.status))throw Error(path+' unexpected '+value.status+' '+(value.failure_reason||value.code||''))
      if(value.interactions?.some(x=>x.status==='pending'))throw Error(path+' requires human review. No automatic approvals.')
      await sleep(1000)
    }
    throw Error(path+' timed out. Check status before retrying.')
  }
  const me=await api('me')
  if(me.mode==='managed'){
    await api('auth/login',{username:required('FRIGATE_TEST_USERNAME'),password:required('FRIGATE_TEST_PASSWORD')})
  } else if(me.mode==='legacy'||!me.mode){
    await api('auth/login',{password:required('FRIGATE_ADMIN_PASSWORD')})
  } else {
    assert.equal(me.mode,'open','Complete administrator setup before verifying the deployment')
  }
  const runtime=await api('settings/runtime')
  assert.equal(runtime.protocol,2)
  const find=async(kind,ref)=>{
    let cursor=''
    do {
      const result=await api('settings/'+kind+'?limit=200&cursor='+encodeURIComponent(cursor))
      const item=result.items.find(x=>x.ref===ref)
      if(item)return item
      cursor=result.next_cursor
    }while(cursor)
    throw Error('Unknown '+kind+' reference')
  }
  const target=await find('environments',environment)
  assert(target.enabled&&target.kind==='remote'&&target.access==='read','A dedicated read-only remote workspace is required')
  const selected=await find('models',model)
  assert(selected.enabled)
  for(const name of ['runtime','environments/'+encodeURIComponent(environment),'models/'+encodeURIComponent(model)]){
    const {check_id}=await api('settings/'+name+'/check',{})
    await wait('settings/checks/'+check_id,v=>v.status==='passed')
    console.log('PASS',name,'check',check_id)
  }
  const test=randomUUID()
  const agent=await api('agents',{spec:{
    identity:{name:'Read-only acceptance '+test.slice(0,8)},
    instructions:'Only read the single requested test file using the bound remote read tool. Do not run commands or write files. Follow the reporting instructions.',
    model:{ref:model,version:String(selected.revision)},execution:{target:environment,timeout_seconds:150}
  }})
  console.log('Test Agent',agent.id)
  const session=await api('agents/'+agent.id+'/debug-sessions',{expected_draft_revision:1})
  const debug='debug-sessions/'+session.id
  const message=async content=>{
    const r=await api(debug+'/messages',{content})
    console.log('Debug Run',r.id)
    return 'runs/'+r.id
  }
  const token=randomUUID()
  const first=await wait(await message('Remember this test token '+token+' and reply OK without using tools.'),r=>r.status==='completed')
  const second=await wait(await message('Repeat only the token I asked you to remember. Do not use tools.'),r=>r.status==='completed')
  assert(second.result.includes(token)&&second.session_id===first.session_id&&second.actual?.resumed,'Resume failed')
  console.log('PASS multi-process resume')
  await api('agents/'+agent.id+'/publish',{expected_draft_revision:1})
  const req={title:'Read-only acceptance '+test,assignee_type:'agent',assignee_id:agent.id,environment_ref:environment,
    description:'Use rw_read_file on '+marker+' in this remote workspace. Post exactly its first line as one frigate_comment, then finish. Do not write to files or execute commands.'}
  const preview=await api('works/preview-trigger',req)
  assert(preview.targets[0]?.environment_ref===environment&&preview.targets[0].access==='read')
  const work=await api('works',{...req,preview_revision:preview.preview_revision})
  const run=work.trigger_result[0].run_id
  console.log('Read-only Work',work.entity.id,'Run',run)
  assert(run)
  const complete=await wait('runs/'+run,r=>r.status==='completed')
  assert.equal(complete.actual.environment_ref,environment)
  assert.equal(complete.actual.directory,target.default_directory)
  const comments=await api('works/'+work.entity.id+'/comments')
  assert(comments.items.some(c=>c.run_id===run&&c.content.trim()===expected),'The target marker was not returned by the expected Run')
  const log=await api('runs/'+run+'/events?limit=200')
  assert(log.items.some(e=>e.type==='tool'&&e.payload.tool?.name==='rw_read_file'&&e.payload.tool?.phase==='completed'),'Remote read evidence missing')
  console.log('PASS verified remote read, platform action and comment')
  const running=await message('Write a long explanation of this test token in plain text. Use no tools. This is a cancellation test.')
  await wait(running,r=>r.status==='running')
  await api(running+'/cancel',{})
  await wait(running,r=>r.status==='cancelled')
  console.log('PASS confirmed cooperative stop. Inspect the retained acceptance records in Frigate.')
  await api('auth/logout',{})
}
