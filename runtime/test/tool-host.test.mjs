import { randomUUID } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { openToolHost } from '../dist/tool-host.js'
import { Channel } from '../dist/protocol.js'
import { readOnlyMirror } from './sftp.mjs'

function fixture(t) {
  const dir = mkdtempSync('/tmp/frigate-tools-')
  const home = join(dir, 'home')
  const cwd = join(dir, 'workspace')
  mkdirSync(cwd)
  const previous = { ...process.env }
  t.after(() => {
    for (const key of ['FRIGATE_DSH_HOME', 'FRIGATE_DSH_RESOURCES', 'FRIGATE_MODEL_API_KEY']) {
      if (previous[key] === undefined) delete process.env[key]
      else process.env[key] = previous[key]
    }
    rmSync(dir, { recursive: true, force: true })
  })
  process.env.FRIGATE_DSH_HOME = home
  delete process.env.FRIGATE_DSH_RESOURCES
  const plan = {
    runtime: { profile: 'frigate' }, purpose: 'work',
    environment: { ref: 'local', kind: 'local', root: cwd, directory: cwd, access: 'read' },
    config: { skills: [{ ref: 'not-sent' }], knowledge: [{ ref: 'not-sent' }] },
    session: { mode: 'resume', id: 'other-runtime-session' }
  }
  const events = []
  const answers = []
  const channel = new Channel('r', 'i', event => {
    events.push(event)
    if (event.type === 'interaction') channel.process({
      ...event, type: 'interaction_result', ok: true, result: { outcome: answers.shift() ?? 'rejected' }
    })
  })
  return { dir, home, cwd, plan, channel, events, answers }
}

test('standalone tools use a disposable local workspace session without inference or platform tools', async t => {
  const { dir, home, cwd, plan, channel, events } = fixture(t)
  writeFileSync(join(cwd, 'sample.txt'), 'inside')
  writeFileSync(join(dir, 'outside.txt'), 'outside-marker')
  symlinkSync(join(dir, 'outside.txt'), join(cwd, 'link'))
  const read = await openToolHost(plan, channel)
  try {
    assert.deepEqual(read.tools.map(t => t.name), ['read'])
    assert.equal(read.tools[0].inputSchema.properties.file_path.type, 'string')
    const result = await read.call('read', { file_path: 'sample.txt' }, randomUUID())
    assert(!result.isError && JSON.stringify(result).includes('inside'), JSON.stringify(result))
    for (const file_path of ['../outside.txt', join(dir, 'outside.txt'), 'link', '~/profiles/frigate/package.json']) {
      const blocked = await read.call('read', { file_path }, randomUUID())
      assert(blocked.isError && !JSON.stringify(blocked).includes('outside-marker'))
    }
    assert((await read.call('write', { file_path: 'sample.txt', content: 'denied' }, randomUUID())).isError)
    assert.equal(readFileSync(join(cwd, 'sample.txt'), 'utf8'), 'inside')
  } finally { await read.close() }
  plan.environment.access = 'write'
  const write = await openToolHost(plan, channel)
  try {
    assert.deepEqual(write.tools.map(t => t.name).sort(), ['edit', 'read', 'write'])
    let result = await write.call('write', { file_path: 'new.txt', content: 'one' }, randomUUID())
    assert(!result.isError, JSON.stringify(result))
    result = await write.call('edit', { file_path: 'new.txt', old_string: 'one', new_string: 'two' }, randomUUID())
    assert(!result.isError, JSON.stringify(result))
    assert.equal(readFileSync(join(cwd, 'new.txt'), 'utf8'), 'two')
  } finally { await write.close() }
  assert(!readdirSync(home).some(name => name.startsWith('frigate-')))
  assert.deepEqual(events, [])
})

test('standalone MCP tools use one approval per call and expose only the selected tools', async t => {
  const { dir, plan, channel, events, answers } = fixture(t)
  process.env.FRIGATE_MODEL_API_KEY = 'private-model-key'
  process.env.FRIGATE_DSH_RESOURCES = join(dir, 'catalog.json')
  writeFileSync(process.env.FRIGATE_DSH_RESOURCES, JSON.stringify({ mcp: {
    demo: { version: '1', tools: ['inspect', 'write'], config: {
      transport: 'stdio', command: process.execPath, args: [join(process.cwd(), 'test/mcp.mjs')]
    } }
  } }))
  plan.config.mcp = [{ ref: 'demo', version: '1', options: { tools: ['inspect'] } }]
  const host = await openToolHost(plan, channel)
  try {
    assert.deepEqual(host.tools.map(tool => tool.name).sort(), ['mcp__demo__inspect', 'read'])
    assert((await host.call('mcp__demo__write', {}, randomUUID())).isError)
    answers.push('rejected', 'allowed-once')
    const denied = await host.call('mcp__demo__inspect', {}, randomUUID())
    assert(denied.isError && !JSON.stringify(denied).includes('MCP_ACCEPTED'))
    const allowed = await host.call('mcp__demo__inspect', {}, randomUUID())
    assert(!allowed.isError && JSON.stringify(allowed).includes('MCP_ACCEPTED'), JSON.stringify(allowed))
    assert.deepEqual(events.map(e => e.interaction.kind), ['approval', 'approval'])
    assert(events.every(e => e.interaction.payload.tool_name === 'mcp__demo__inspect'))
  } finally { await host.close() }
})

test('memory respects work-only scope and a cancelled approval cannot release a tool', async t => {
  const { dir, plan } = fixture(t)
  process.env.FRIGATE_DSH_RESOURCES = join(dir, 'catalog.json')
  writeFileSync(process.env.FRIGATE_DSH_RESOURCES, JSON.stringify({
    mcp: { notes: { tools: ['inspect', 'write'], config: {
      transport: 'stdio', command: process.execPath, args: [join(process.cwd(), 'test/mcp.mjs')]
    } } },
    memory: { qa: { version: '1', server: 'notes', read: ['inspect'], write: ['write'] } }
  }))
  plan.config.memory = { ref: 'qa', version: '1' }
  const channel = new Channel('r', 'i', event => {
    if (event.type === 'interaction') channel.stop.abort()
  })
  await assert.rejects(openToolHost({ ...plan, purpose: 'debug' }, channel), { code: 'capability_unavailable' })
  const host = await openToolHost(plan, channel)
  try {
    assert.deepEqual(host.tools.map(t => t.name).sort(), ['mcp__notes__inspect', 'read'])
    const result = await host.call('mcp__notes__inspect', {}, randomUUID())
    assert(channel.stop.signal.aborted && result.isError)
    assert(!JSON.stringify(result).includes('MCP_ACCEPTED'))
    assert((await host.call('read', { file_path: 'sample.txt' }, randomUUID())).isError)
  } finally { await host.close() }
})

test('standalone remote tools verify the mirror and read only the remote file', async t => {
  const c = fixture(t)
  const remote = await readOnlyMirror(t, c)
  Object.assign(process.env, remote.env)
  c.plan.environment = remote.environment
  const host = await openToolHost(c.plan, c.channel)
  try {
    assert.deepEqual(host.tools.map(t => t.name).sort(), ['rw_list_dir', 'rw_read_file', 'rw_search', 'rw_stat'])
    const reply = await host.call('rw_read_file', { path: remote.file }, randomUUID())
    assert(!reply.isError && JSON.stringify(reply).includes(remote.marker), JSON.stringify(reply))
    assert(!JSON.stringify(reply).includes('LOCAL_MIRROR_DO_NOT_READ'))
    for (const path of ['/outside', ' /outside', '..\\outside']) {
      assert((await host.call('rw_read_file', { path }, randomUUID())).isError)
    }
    assert(!remote.ops.some(([, path]) => path === '/outside'))
  } finally { await host.close() }
  writeFileSync(join(c.home, 'remote-workspaces/known_hosts.json'), '{}')
  await assert.rejects(openToolHost(c.plan, c.channel), { code: 'workspace_mismatch' })
})

test('remote commands require one approval and a dispatched call without terminal evidence stays unknown', async t => {
  const c = fixture(t)
  const remote = await readOnlyMirror(t, c)
  const path = remote.env.FRIGATE_DSH_RESOURCES
  const catalog = JSON.parse(readFileSync(path, 'utf8'))
  catalog.remote.qa.exec = true
  writeFileSync(path, JSON.stringify(catalog))
  Object.assign(process.env, remote.env)
  c.plan.environment = { ...remote.environment, access: 'write' }
  const host = await openToolHost(c.plan, c.channel)
  const args = { command: 'echo test', promoteOnTimeout: false }
  try {
    assert(host.tools.some(t => t.name === 'rw_exec'))
    c.answers.push('rejected', 'allowed-once')
    const denied = await host.call('rw_exec', args, randomUUID())
    assert(denied.isError && JSON.stringify(denied).includes('Approval denied'))
    // The SFTP-only fixture refuses every SSH command without executing one.
    await assert.rejects(host.call('rw_exec', args, randomUUID()), { code: 'execution_state_unknown' })
    await assert.rejects(host.call('rw_stat', { path: remote.file }, randomUUID()), { code: 'execution_state_unknown' })
    assert.deepEqual(c.events.map(e => e.interaction.payload.tool_name), ['rw_exec', 'rw_exec'])
  } finally { await assert.rejects(host.close(), { code: 'execution_state_unknown' }) }
})
