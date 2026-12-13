#!/usr/bin/env node
// Copy into a disposable test root before use. No OAuth request, real account
// file, hosted service or external model is involved.
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { appendFileSync, existsSync, readFileSync, realpathSync, unlinkSync, writeFileSync } from 'node:fs'
import { basename, dirname, join, sep } from 'node:path'
import { createInterface } from 'node:readline'
import { fileURLToPath } from 'node:url'

const root = dirname(fileURLToPath(import.meta.url))
const home = realpathSync(process.env.CODEX_HOME)
assert(home.startsWith(root + sep))
assert.match(basename(home), /^[a-f0-9]{64}$/)
assert.equal(process.argv[2], 'app-server')
assert(process.argv.includes('--stdio'))
assert(process.argv.includes('cli_auth_credentials_store="file"'))
assert(process.argv.includes('forced_login_method="chatgpt"'))
for (const name of ['OPENAI_API_KEY', 'CODEX_API_KEY', 'FRIGATE_MODEL_API_KEY', 'FRIGATE_ADMIN_PASSWORD']) {
  assert(!process.env[name], 'unexpected credential in CLI environment')
}
const account = join(home, 'fixture-account')
const secret = 'fixture-secret-never-return'
const loginControl = join(root, 'login.txt')
const write = frame => process.stdout.write(JSON.stringify(frame) + '\n')
const notify = (method, params) => write({ method, params })
const trace = (method, threadId) => appendFileSync(join(root, 'trace.jsonl'),
  JSON.stringify({ method, threadId, pid: process.pid, home }) + '\n')
const threadFile = id => {
  assert.match(id, /^[a-f0-9-]{36}$/)
  return join(home, 'fixture-thread-' + id)
}
let loginId, timer, mcp, current, turn

function checkLogin() {
  if (!existsSync(loginControl)) return
  const choice = readFileSync(loginControl, 'utf8').trim()
  if (!['allow', 'deny'].includes(choice)) return
  clearInterval(timer)
  const success = choice === 'allow'
  if (success) writeFileSync(account, secret, { mode: 0o600 })
  notify('account/login/completed', { loginId, success, error: success ? null : secret })
  if (success) notify('account/updated', { authMode: 'chatgpt', planType: 'plus' })
}

// Consult the real per-run stdio bridge, not a synthetic list of tools.
async function connectMcp(params) {
  const { FRIGATE_MCP_SOCKET, FRIGATE_MCP_TOKEN } = process.env
  assert(FRIGATE_MCP_SOCKET && FRIGATE_MCP_TOKEN)
  const config = params.config?.mcp_servers?.frigate
  const override = key => JSON.parse(process.argv.find(value => value.startsWith(key + '='))?.slice(key.length + 1))
  const [program] = config?.args ?? override('mcp_servers.frigate.args')
  assert.equal(program, readFileSync(join(root, 'bridge.txt'), 'utf8'))
  assert.deepEqual(config?.env_vars ?? override('mcp_servers.frigate.env_vars'), ['FRIGATE_MCP_SOCKET', 'FRIGATE_MCP_TOKEN'])
  const child = spawn(process.execPath, [program], { env: { FRIGATE_MCP_SOCKET, FRIGATE_MCP_TOKEN } })
  const lines = createInterface({ input: child.stdout })[Symbol.asyncIterator]()
  let id = 0
  const send = frame => child.stdin.write(JSON.stringify({ jsonrpc: '2.0', ...frame }) + '\n')
  async function request(method, params) {
    send({ id: ++id, method, params })
    const frame = JSON.parse((await lines.next()).value)
    assert.equal(frame.id, id)
    assert(!frame.error && !frame.result.isError, method)
    return frame.result
  }
  await request('initialize', { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'fixture', version: '1' } })
  send({ method: 'notifications/initialized' })
  const { tools } = await request('tools/list', {})
  assert(tools.some(tool => tool.name === 'read'))
  assert(!tools.some(tool => tool.name === 'write'))
  return { child, request, canComment: tools.some(tool => tool.name === 'frigate_comment') }
}

async function handle({ id, method, params }) {
  const reply = result => write({ id, result })
  const error = () => write({ id, error: { code: -32603, message: secret } })
  trace(method, params?.threadId)
  switch (method) {
    case 'initialize':
      return reply({ userAgent: 'codex-cli/0.177.1', codexHome: home, platformFamily: 'unix', platformOs: process.platform })
    case 'initialized':
      return
    case 'account/read': {
      const loggedIn = existsSync(account)
      const userId = existsSync(join(root, 'switch-account')) ? 'other-user' : 'fixture-user'
      return reply({ requiresOpenaiAuth: true, userId: loggedIn ? userId : null, account: loggedIn
        ? { type: 'chatgpt', email: 'fixture@example.invalid', planType: 'plus' } : null })
    }
    case 'account/login/start':
      assert.equal(params.type, 'chatgpt')
      loginId = randomUUID()
      timer = setInterval(checkLogin, 50)
      return reply({ type: 'chatgpt', loginId,
        authUrl: 'https://auth.openai.com/oauth/authorize?state=' + loginId +
          '&redirect_uri=http%3A%2F%2Flocalhost%3A1455%2Fauth%2Fcallback' })
    case 'account/login/cancel':
      assert.equal(params.loginId, loginId)
      clearInterval(timer)
      return reply({ status: 'canceled' })
    case 'account/logout':
      if (existsSync(account)) unlinkSync(account)
      return reply({})
    case 'account/rateLimits/read': {
      if (!existsSync(account) || existsSync(join(root, 'no-limits'))) return error()
      const now = Math.floor(Date.now() / 1000)
      const quota = { limitId: 'codex', planType: 'plus',
        primary: { usedPercent: 23, windowDurationMins: 300, resetsAt: now + 600 },
        secondary: { usedPercent: 12, windowDurationMins: 10080, resetsAt: now + 86400 } }
      return reply({ rateLimits: quota, rateLimitsByLimitId: { codex: quota } })
    }
    case 'thread/start':
    case 'thread/resume': {
      assert.equal(readFileSync(account, 'utf8'), secret)
      assert(!process.argv.some(arg => arg.startsWith('model_providers.')))
      assert(!existsSync(join(home, 'config.toml')))
      assert.equal(params.modelProvider, 'openai')
      assert.equal(params.model, 'gpt-test')
      assert.equal(params.sandbox, 'read-only')
      assert.equal(params.approvalPolicy, 'never')
      current = params.threadId ?? randomUUID()
      if (method === 'thread/resume') assert(existsSync(threadFile(current)))
      if (!params.ephemeral) {
        assert(params.developerInstructions.includes('Fixture role'))
        mcp = await connectMcp(params)
      }
      return reply({ thread: { id: current, cliVersion: '0.177.1' }, cwd: params.cwd, model: params.model,
        modelProvider: params.modelProvider, approvalPolicy: params.approvalPolicy, sandbox: { type: 'readOnly' } })
    }
    case 'turn/start': {
      assert.equal(params.threadId, current)
      turn = { id: randomUUID(), status: 'inProgress', items: [] }
      reply({ turn })
      notify('turn/started', { threadId: current, turn })
      if (existsSync(join(root, 'fail-turn'))) {
        const status = readFileSync(join(root, 'fail-turn'), 'utf8')
        return notify('turn/completed', { threadId: current, turn: { ...turn, status: 'failed', error: {message: status + secret} } })
      }
      const input = params.input[0].text
      if (input === 'HOLD_OPEN') return
      let text = 'FRIGATE_OK'
      if (mcp) {
        const file = threadFile(current)
        if (input.includes('TEST_COMMENT')) {
          assert(mcp.canComment)
          await mcp.request('tools/call', { name: 'frigate_comment', arguments: { content: 'Fixture comment' } })
          text = 'reported'
        } else {
          assert(!mcp.canComment)
          text = existsSync(file) ? readFileSync(file, 'utf8') : input.match(/^REMEMBER-([a-f0-9]+)$/)[1]
        }
        writeFileSync(file, text, { mode: 0o600 })
      } else assert(input.includes('FRIGATE_OK'))
      notify('item/completed', { threadId: current, turnId: turn.id, item: { id: randomUUID(), type: 'agentMessage', text } })
      return notify('turn/completed', { threadId: current, turn: { ...turn, status: 'completed' } })
    }
    case 'turn/interrupt':
      assert.equal(params.threadId, current)
      assert.equal(params.turnId, turn.id)
      reply({})
      return notify('turn/completed', { threadId: current, turn: { ...turn, status: 'interrupted' } })
    case 'thread/delete':
      unlinkSync(threadFile(params.threadId))
      reply({})
      return notify('thread/deleted', { threadId: params.threadId })
    default:
      return error()
  }
}

try {
  for await (const line of createInterface({ input: process.stdin })) await handle(JSON.parse(line))
} finally {
  clearInterval(timer)
  mcp?.child.stdin.end()
}
