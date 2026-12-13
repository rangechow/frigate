// Exercise the same public API and persisted plan in both credential modes.
import assert from 'node:assert/strict'
import { setTimeout as pause } from 'node:timers/promises'

async function until(label, read) {
  const end = Date.now() + 90000
  do {
    const result = await read()
    if (result) return result
    await pause(200)
  } while (Date.now() < end)
  throw Error('Timeout waiting for ' + label)
}

export async function verifyCodexAutomation(api, base, agent, authMode, revision) {
  const subscription = authMode === 'chatgpt'
  const wait = process.argv.includes('--wait-for-slot')
  const settings = (await api('settings/runtime')).codex
  assert.equal(settings.auth_mode, authMode)
  assert.equal(settings.revision, revision)
  const checkRun = async work => {
    const run = await until('automation run', async () => {
      const [r] = (await api('works/' + work + '/runs')).items
      if (r && (r.status === 'failed' || r.status === 'cancelled' || r.execution_observation === 'unknown'))
        throw Error('Automated execution failed: ' + (r.failure_reason || r.status))
      return r?.status === 'completed' && r
    })
    assert.equal(run.principal_id, 'shared')
    assert.equal(run.permission_scope, 'user')
    assert.equal(run.plan_snapshot.runtime.engine, 'codex')
    const model = run.plan_snapshot.runtime.model
    assert.equal(model.auth_mode, authMode)
    assert.equal(model.auth_revision, revision)
    assert.equal(model.provider, subscription ? 'openai' : 'local')
    assert(!model.base_url)
    assert((await api('works/' + work + '/comments')).items.some(c => c.run_id === run.id))
    return run
  }
  const rule = wait
    ? { kind:'once', timezone:'UTC', at:new Date(Math.ceil((Date.now()+5000)/60000)*60000).toISOString() }
    : { kind:'cron', timezone:'UTC', expression:'0 0 * * *' }
  const draft = { name:'Automation', action:'create_work', state:'active', rule,
    template:{ title:'TEST_COMMENT schedule', description:'Report a scheduled result', assignee_type:'agent', assignee_id:agent.id } }
  const preview = await api('work-schedules/preview-trigger',draft)
  assert.equal(!!preview.codex_subscription_required,subscription)
  const {schedule} = await api('work-schedules',{...draft,preview_revision:preview.preview_revision})
  const path = 'work-schedules/' + schedule.id
  if (!wait) {
    const request = {expected_revision:schedule.revision}
    const proof = await api('work-schedules/preview-trigger',{...request,operation:'run-now',schedule_id:schedule.id})
    await api(path + '/run-now',{...request,preview_revision:proof.preview_revision})
  }
  const slot = await until('schedule slot', async () => (await api(path)).schedule.last_occurrence)
  assert.equal(slot.outcome,'created',slot.reason)
  assert.equal(slot.mode,wait?'auto':'manual')
  await checkRun(slot.work_id)
  const team = await api('teams',{name:'Automation team',leader_agent_id:agent.id})
  const hook = 'teams/' + team.id + '/webhook'
  const config = {...(await api(hook)).config, enabled:true, title:'TEST_COMMENT webhook', description:'Report the event'}
  if (subscription) await assert.rejects(api(hook,config,'PUT'),/webhook_secret_required/)
  const endpoint = await api(hook,{...config,require_secret:true},'PUT')
  assert(endpoint.secret && endpoint.path)
  const post = token => fetch(base + endpoint.path,{method:'POST',headers:{Authorization:'Bearer '+token},body:'private event'})
  assert.equal((await post('invalid')).status,401)
  const res = await post(endpoint.secret)
  assert.equal(res.status,202)
  const {receipt_id} = await res.json()
  const record = await until('webhook dispatch',async () => {
    const row = (await api(hook+'?receipt_id='+receipt_id)).records.items.find(v=>v.receipt_id===receipt_id)
    return row && row.status!=='pending' && row
  })
  assert.equal(record.status,'created',record.reason)
  await checkRun(record.work_id)
  console.log('PASS',authMode,wait?'scheduled slot':'schedule run-now','and authenticated Webhook, scoped MCP and shared permissions')
}
