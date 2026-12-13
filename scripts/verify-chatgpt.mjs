// Run from the repository root after building bin/frigate and runtime/dist.
// Only the Codex executable is simulated. OAuth URLs are never opened.
import assert from 'node:assert/strict'
import { verifyCodexAutomation } from './verify-codex-automation.mjs'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync,
  rmSync, unlinkSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { checkAdministrator } from './installation/check.mjs'

// Opt in only with an empty, disposable test database. Never inherit the
// deployment's FRIGATE_DATABASE_URL or enable persistence from the URL alone.
const restart = process.argv.slice(2).includes('--postgres-restart')
const database = restart && process.env.FRIGATE_TEST_DATABASE_URL?.trim()
if (restart && !database) throw Error('--postgres-restart requires FRIGATE_TEST_DATABASE_URL for a disposable test database')
const root = realpathSync(mkdtempSync(join(tmpdir(), 'frigate-chatgpt-')))
const home = join(root, 'home'), workspace = join(root, 'workspace')
const bin = join(root, 'chatgpt-cli.mjs')
const loginControl = join(root, 'login.txt'), noLimits = join(root, 'no-limits')
const trace = () => readFileSync(join(root, 'trace.jsonl'), 'utf8').trim().split('\n').map(line => JSON.parse(line))
const fixtureSecret = 'fixture-secret-never-return'
const proof = randomUUID()
const credentials = { username: 'fixture', password: randomUUID() }
const accountPath = 'settings/codex/account'
let server

async function stopServer() {
  if (!server?.pid || server.exitCode !== null || server.signalCode) return
  server.kill('SIGTERM')
  const timer = setTimeout(() => server.kill('SIGKILL'), 10000)
  try { await once(server, 'exit') }
  finally { clearTimeout(timer) }
}

async function waitFor(label, read, done) {
  const until = Date.now() + 45000
  do {
    if (server.exitCode !== null || server.signalCode)
      throw Error('Frigate exited while waiting for ' + label + ' (' + (server.signalCode ?? server.exitCode) + ')')
    const value = await read()
    if (done(value)) return value
    await sleep(125)
  } while (Date.now() < until)
  throw Error('Timed out waiting for ' + label)
}

try {
  for (const path of [home, workspace]) mkdirSync(path, { mode: 0o700 })
  copyFileSync(resolve('runtime/test/chatgpt-cli.mjs'), bin)
  chmodSync(bin, 0o700)
  writeFileSync(join(root, 'bridge.txt'), resolve('runtime/dist/mcp-stdio.js'))
  const probe = createServer()
  probe.listen(0, '127.0.0.1')
  await once(probe, 'listening')
  const address = '127.0.0.1:' + probe.address().port
  await new Promise(resolve => probe.close(resolve))
  const base = 'http://' + address
  const env = {
    PATH: dirname(process.execPath) + ':/usr/bin:/bin', HOME: root,
    ...(restart ? { FRIGATE_DATABASE_URL: database } : { FRIGATE_MEMORY: '1' }),
    FRIGATE_ADMIN_PASSWORD: proof, FRIGATE_ADDR: address, FRIGATE_CODEX_BIN: bin,
    FRIGATE_DSH_ROOTS: workspace, FRIGATE_DSH_HOME: home, FRIGATE_DSH_V2_LAUNCHER: process.execPath,
    FRIGATE_DSH_V2_ARGS: JSON.stringify([resolve('runtime/dist/index.js')]),
  }
  async function startServer() {
    server = spawn(resolve(process.env.FRIGATE_BIN || 'bin/frigate'), [], { stdio: 'inherit', env })
    await waitFor('health', () => fetch(base + '/healthz').then(r => r.ok, () => false), Boolean)
  }
  await startServer()
  let cookie = ''
  async function api(path, data, method = data ? 'POST' : 'GET') {
    const response = await fetch(base + '/api/' + path, {
      method, redirect: 'error', signal: AbortSignal.timeout(20000),
      headers: { cookie, 'Content-Type': 'application/json', 'Idempotency-Key': randomUUID() },
      body: data && JSON.stringify(data),
    })
    if (response.headers.has('set-cookie')) cookie = response.headers.get('set-cookie').split(';')[0]
    const raw = await response.text()
    assert(!raw.includes(fixtureSecret), 'CLI credential or private error in ' + path)
    if (path !== accountPath) assert(!raw.includes('fixture@example.invalid'), 'private email in ' + path)
    const result = JSON.parse(raw)
    if (!response.ok) throw Error(path + ' ' + response.status + ' ' + result.code + ' ' + result.message)
    return result
  }
  const poll = (path, status) => waitFor(path + ' ' + status, () => api(path), result => {
    if (result.status === status) return true
    if (['failed', 'cancelled', 'stale'].includes(result.status) || result.execution_observation === 'unknown')
      throw Error(path + ' ' + result.status + ' ' + (result.failure_reason || result.code || result.message))
    return false
  })
  const account = () => api(accountPath)
  const manage = action => api('settings/codex/' + action, {})
  const startLogin = async () => {
    const pending = await manage('login')
    assert.equal(pending.status, 'pending')
    const url = new URL(pending.auth_url)
    assert.equal(url.origin, 'https://auth.openai.com')
    assert.equal(url.searchParams.get('redirect_uri'), 'http://localhost:1455/auth/callback')
    assert(url.searchParams.has('state'))
  }

  await checkAdministrator(api, proof, credentials)
  assert.equal((await account()).status, 'signed_out')
  await startLogin()
  const pending = await account()
  assert.equal(pending.status, 'pending')
  assert(!pending.auth_url, 'the one-time authorization link must not be replayed')
  await manage('cancel')
  assert.equal((await account()).status, 'signed_out')
  assert(trace().some(entry => entry.method === 'account/login/cancel'))
  await startLogin()
  writeFileSync(loginControl, 'deny')
  await poll(accountPath, 'failed')
  unlinkSync(loginControl)
  await startLogin()
  writeFileSync(loginControl, 'allow')
  const signedIn = await poll(accountPath, 'signed_in')
  unlinkSync(loginControl)
  assert.equal(signedIn.email, 'fixture@example.invalid')
  assert.equal(signedIn.plan_type, 'plus')
  const limit = signedIn.limits.find(entry => entry.id === 'codex')
  assert.equal(limit.primary.remaining_percent, 77)
  assert.equal(limit.primary.window_minutes, 300)
  assert(limit.primary.resets_at)
  assert.equal(limit.secondary.remaining_percent, 88)
  assert.equal(limit.secondary.window_minutes, 10080)
  writeFileSync(noLimits, '')
  const offline = await account()
  assert.equal(offline.status, 'signed_in')
  assert.equal(offline.limits_unavailable, true)
  assert(!offline.limits?.length)
  unlinkSync(noLimits)
  const system = await api('settings/codex', {expected_revision:0,auth_mode:'chatgpt'},'PUT')
  assert(system.owned_by_me && system.owner_active)
  assert(!system.owner_id && !system.owner_version)
  await api('settings/models', { name: 'Codex', ref: 'chat', model_id: 'gpt-test', engine:'codex' })
  const other = await api('people', { name: 'Other', username: 'other', source: 'local', role: 'admin',
    expected_revision: (await api('me')).access_revision, proof: credentials.password })
  await api('auth/logout', {})
  await assert.rejects(account(), / (401|403) /)
  await api('auth/login', { username: 'other', password: other.temporary_password, new_password: randomUUID() })
  assert.equal((await account()).status, 'signed_out')
  assert.equal((await api('settings/runtime')).codex.can_edit,false)
  await assert.rejects(api('settings/codex',{expected_revision:system.revision,auth_mode:'chatgpt'},'PUT'), / 403 /)
  await assert.rejects(api('settings/models/chat/check', { engine: 'codex' }), / 403 /)
  await api('auth/logout', {})
  await api('auth/login', credentials)
  assert.equal((await account()).status, 'signed_in')
  console.log('PASS isolated administrator login, cancellation, redacted failure, quota windows and unavailable quota')

  await api('settings/environments', { name: 'Local', ref: 'local', kind: 'local', root: workspace,
    access: 'read', scope: 'all', capacity: 2 })
  await api('settings/runtime', { expected_revision: 1, profile_ref: 'frigate',
    default_environment_ref: 'local', concurrency: 2, timeout_seconds: 60 }, 'PUT')
  const checkModel = async status => {
    const { check_id } = await api('settings/models/chat/check', { engine: 'codex' })
    return poll('settings/checks/' + check_id, status)
  }
  const failTurn = join(root, 'fail-turn')
  for (const [status, code] of [['401','chatgpt_login_required'], ['429','chatgpt_turn_failed']]) {
    writeFileSync(failTurn,status)
    assert.equal((await checkModel('failed')).code,code)
  }
  unlinkSync(failTurn)
  const passed = await checkModel('passed')
  const agent = await api('agents', { spec: { identity: { name: 'ChatGPT fixture' }, instructions: 'Fixture role',
    model: { ref: 'chat' }, execution: { engine: 'codex', concurrency: 2 } } })
  const path = 'agents/' + agent.id
  const newSession = async () => {
    const { id } = await api(path + '/debug-sessions', { expected_draft_revision: 1 })
    return 'debug-sessions/' + id
  }
  const debug = await newSession()
  const message = (content, target = debug) => api(target + '/messages', { content })
  const marker = randomUUID().replaceAll('-', '')
  const first = await poll('runs/' + (await message('REMEMBER-' + marker)).id, 'completed')
  if (restart) {
    const logins = () => trace().filter(e => e.method === 'account/login/start').length
    const previous = logins()
    await stopServer()
    assert.equal(server.exitCode, 0, 'Frigate did not stop cleanly')
    cookie = ''
    await startServer()
    await checkAdministrator(api, proof, credentials, false)
    const recovered = await account()
    assert.equal(recovered.status, 'signed_in')
    assert.equal(recovered.email, signedIn.email)
    assert.equal(logins(), previous)
    console.log('PASS PostgreSQL restart, new Frigate login and retained native ChatGPT account')
  }
  const second = await poll('runs/' + (await message('Recall.')).id, 'completed')
  assert.equal(first.result, marker)
  assert.equal(second.result, marker)
  assert(second.actual.resumed && first.session_id === second.session_id)
  assert(!JSON.stringify(second.input_snapshot).includes(marker))
  const [initial, resumed] = trace().filter(entry => entry.method === 'turn/start').slice(-2)
  assert.notEqual(initial.pid, resumed.pid)
  assert.equal(initial.threadId, resumed.threadId)
  console.log('PASS model check without a provider or API key and thread resume across CLI processes')

  await api(path + '/publish', { expected_draft_revision: 1 })
  const work = await api('works', { title: 'TEST_COMMENT', assignee_type: 'agent', assignee_id: agent.id })
  const run = await poll('runs/' + work.trigger_result[0].run_id, 'completed')
  assert.equal(run.plan_snapshot.runtime.model.auth_mode, 'chatgpt')
  assert.equal(run.result, 'reported')
  const comments = await api('works/' + work.entity.id + '/comments')
  assert(comments.items.some(item => item.run_id === run.id && item.content === 'Fixture comment'))
  const workThread = trace().filter(entry => entry.method === 'turn/start').at(-1)
  assert.notEqual(workThread.threadId, resumed.threadId)

  await verifyCodexAutomation(api, base, agent, 'chatgpt', system.revision)
  // Keep one thread running until a second thread has completed a separate
  // turn. This checks actual overlap without relying on a scheduling delay.
  const parallel = await newSession()
  const otherMarker = randomUUID().replaceAll('-', '')
  const held = 'runs/' + (await message('HOLD_OPEN')).id
  await poll(held, 'running')
  await assert.rejects(manage('logout'), / 409 account_busy /)
  assert.equal((await account()).status, 'signed_in')
  const concurrent = await poll('runs/' + (await message('REMEMBER-' + otherMarker, parallel)).id, 'completed')
  assert.equal(concurrent.result, otherMarker)
  assert.notEqual(concurrent.session_id, first.session_id)
  assert.equal((await api(held)).status, 'running')
  const otherThread = trace().filter(entry => entry.method === 'turn/start').at(-1)
  assert.notEqual(otherThread.threadId, resumed.threadId)
  await api(held + '/cancel', {})
  await poll(held, 'cancelled')
  assert(trace().some(entry => entry.method === 'turn/interrupt' && entry.threadId === resumed.threadId))

  // A change to the native user ID, even with an unchanged display email,
  // must be caught before sending the old thread ID or the next prompt.
  const calls = () => trace().filter(e => ['thread/resume', 'turn/start'].includes(e.method)).length
  const count = calls()
  const switchAccount = join(root, 'switch-account')
  writeFileSync(switchAccount, '')
  const rejected = await poll('runs/' + (await message('Recall.', parallel)).id, 'failed')
  assert.equal(rejected.failure_reason, 'chatgpt_account_changed')
  assert.equal(calls(), count)
  unlinkSync(switchAccount)

  async function clean(target, thread) {
    await api(target, undefined, 'DELETE')
    const dir = join(home, 'frigate-debug', target.split('/')[1])
    await waitFor('debug cleanup', trace, entries => !existsSync(dir) &&
      entries.some(e => e.method === 'thread/delete' && e.threadId === thread.threadId))
    assert(!existsSync(join(thread.home, 'fixture-thread-' + thread.threadId)))
  }
  await clean(debug, resumed)
  const remaining = await poll('runs/' + (await message('Recall.', parallel)).id, 'completed')
  assert(remaining.actual.resumed && remaining.result === otherMarker)
  await clean(parallel, otherThread)
  console.log('PASS parallel debug threads, independent interrupt, account change rejection and scoped deletion')
  assert(existsSync(join(workThread.home, 'fixture-thread-' + workThread.threadId)))
  assert.equal((await account()).status, 'signed_in')
  assert.equal(new Set(trace().map(e => e.home)).size, 1)
  assert.equal((await manage('logout')).status, 'signed_out')
  assert.equal((await account()).status, 'signed_out')
  assert.equal((await api('settings/checks/' + passed.id)).status, 'stale')
  assert(!existsSync(join(workThread.home, 'fixture-account')))
  const before = calls()
  assert.equal((await checkModel('failed')).code, 'chatgpt_login_required')
  assert.equal(calls(), before)
  console.log('PASS Work MCP action, shared account lifetime and stopped model access after logout')
} finally {
  await stopServer()
  rmSync(root, { recursive: true, force: true })
}
