import { test } from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, mkdirSync, readFileSync, readdirSync, unlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { context } from './context.mjs'

// A private CLI stub creates a native thread but never connects to MCP. This
// fails startup between thread/start and turn/start without any real account.
function fixture(t) {
  const { dir, home, plan, run } = context(t)
  const key = 'a'.repeat(64)
  const account = join(home, 'frigate-codex-accounts', key)
  const sessions = join(home, 'frigate-debug', plan.debug_session_id, 'codex')
  const bin = join(dir, 'fixture.mjs')
  mkdirSync(account, { recursive: true, mode: 0o700 })
  writeFileSync(bin, `#!/usr/bin/env node
import { createInterface } from 'node:readline'
import { appendFileSync, existsSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { randomUUID } from 'node:crypto'
const home = process.env.CODEX_HOME
for await (const line of createInterface({ input: process.stdin })) {
  const { id, method, params } = JSON.parse(line)
  if (id === undefined) continue
  const reply = result => console.log(JSON.stringify({ id, result }))
  if (method === 'initialize') reply({ codexHome: home })
  else if (method === 'account/read') reply({ userId: 'fixture', account: { type: 'chatgpt', email: 'test@example.invalid' } })
  else if (method === 'thread/start' || method === 'thread/resume') {
    const threadId = params.threadId ?? randomUUID()
    if (method === 'thread/start') writeFileSync(join(home, threadId), 'new')
    reply({ ...params, thread: { id: threadId }, sandbox: { type: 'readOnly' } })
  } else if (method === 'thread/delete') {
    appendFileSync(join(home, 'attempts'), params.threadId + '\\n')
    if (existsSync(join(home, 'busy'))) console.log(JSON.stringify({ id, error: { code: -32603, message: 'busy' } }))
    else { rmSync(join(home, params.threadId), { force: true }); reply({}) }
  } else process.exit(1)
}
`, { mode: 0o700 })
  plan.runtime = { engine: 'codex', profile: '', model: { id: 'test', provider: 'openai', auth_mode: 'chatgpt' } }
  const env = { FRIGATE_CODEX_BIN: bin, FRIGATE_EXPECT_CREDENTIAL_SOURCE: 'chatgpt',
    FRIGATE_CODEX_ACCOUNT: key, FRIGATE_MODEL_API_KEY: undefined }
  const attempts = () => readFileSync(join(account, 'attempts'), 'utf8').trim().split('\n')
  return { account, sessions, plan, attempts, launch: async check => (await run({ env, check })).at(-1) }
}

test('startup failure deletes only the new unsubmitted subscription thread', async t => {
  const c = fixture(t)
  assert.equal((await c.launch()).code, 'capability_unavailable')
  const ids = c.attempts()
  assert.equal(ids.length, 1)
  assert(!existsSync(join(c.account, ids[0])))
  assert.deepEqual(readdirSync(c.sessions), [])
})

test('unconfirmed deletion keeps the marker, resume never rolls back, and normal debug cleanup retries', async t => {
  const c = fixture(t)
  const busy = join(c.account, 'busy')
  writeFileSync(busy, '')
  assert.equal((await c.launch()).code, 'capability_unavailable')
  const [id] = readdirSync(c.sessions)
  const marker = join(c.sessions, id, '.thread')
  const { threadId } = JSON.parse(readFileSync(marker, 'utf8'))
  assert.deepEqual(c.attempts(), [threadId])
  assert(existsSync(join(c.account, threadId)))
  c.plan.session = { mode: 'resume', id }
  assert.equal((await c.launch()).code, 'capability_unavailable')
  assert.deepEqual(c.attempts(), [threadId])
  assert.equal((await c.launch('cleanup')).ok, false)
  assert(existsSync(marker))
  unlinkSync(busy)
  assert.equal((await c.launch('cleanup')).ok, true)
  assert.deepEqual(c.attempts(), [threadId, threadId, threadId])
  assert(!existsSync(join(c.account, threadId)))
  assert(!existsSync(c.sessions))
})
