import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { once } from 'node:events'
import {
  chmodSync, existsSync, mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import { startupEnvironment } from './start.mjs'

const credentials = { FRIGATE_DATABASE_URL: 'test-only', FRIGATE_ADMIN_PASSWORD: 'fixture' }

function fixture(t) {
  const root = realpathSync.native(mkdtempSync(join(tmpdir(), 'frigate-start-')))
  t.after(() => rmSync(root, { recursive: true, force: true }))
  const prefix = join(root, '中文 "安装"')
  const release = join(prefix, 'current')
  const home = join(prefix, 'var/dsh')
  const config = join(prefix, 'etc/frigate.env')
  for (const dir of [home, join(prefix, 'etc'), join(release, 'bin')]) {
    mkdirSync(dir, { recursive: true, mode: 0o700 })
  }
  writeFileSync(config, '', { mode: 0o600 })
  const options = { prefix, release, node: process.execPath, runtimeDigest: 'digest' }
  const environment = (extra = {}) => startupEnvironment(options, { ...credentials, ...extra })
  return { root, home, config, options, environment }
}

test('private settings are literal, environment overrides settings, installed paths always win', t => {
  const { root, home, config, options } = fixture(t)
  const marker = join(root, 'unexpected')
  writeFileSync(config, [
    '  # whole line comment',
    'FRIGATE_DATABASE_URL=postgres://fixture.local/db?a=b&z=c',
    'FRIGATE_ADMIN_PASSWORD="file-secret"',
    "DEEPSEEK_API_KEY='literal #$(touch " + marker + ")='",
    'FRIGATE_WEB_ROOT=/obsolete',
    'FRIGATE_DSH_V2_LAUNCHER=/obsolete',
    'FRIGATE_DSH_V2_ARGS=obsolete',
  ].join('\r\n'))
  const env = startupEnvironment(options, {
    FRIGATE_ADMIN_PASSWORD: 'override', FRIGATE_DSH_V2_ARGS: 'wrong',
    FRIGATE_MEMORY: '1', FRIGATE_DSH_LAUNCHER: 'wrong', FRIGATE_DSH_ARGS: 'bad-json',
  })
  assert.equal(env.FRIGATE_ADMIN_PASSWORD, 'override')
  assert.equal(env.FRIGATE_DATABASE_URL, 'postgres://fixture.local/db?a=b&z=c')
  assert.equal(env.DEEPSEEK_API_KEY, 'literal #$(touch ' + marker + ')=')
  assert.equal(existsSync(marker), false)
  assert.equal(env.FRIGATE_WEB_ROOT, join(options.release, 'web/out'))
  assert.equal(env.FRIGATE_DSH_V2_LAUNCHER, options.node)
  assert.deepEqual(JSON.parse(env.FRIGATE_DSH_V2_ARGS), [join(options.release, 'runtime/dist/index.js')])
  assert.equal(env.FRIGATE_DSH_V2_ALLOW, 'debug')
  assert.equal(env.FRIGATE_DSH_ROOTS, '')
  assert.equal(env.FRIGATE_DSH_HOME, home)
  assert.equal(env.FRIGATE_ADDR, '127.0.0.1:8080')
  for (const key of ['FRIGATE_MEMORY', 'FRIGATE_DSH_LAUNCHER', 'FRIGATE_DSH_ARGS']) assert(!(key in env))
})

test('startup fails closed on missing settings, malformed or exposed files, or an empty allowlist', t => {
  const { config, options, environment } = fixture(t)
  assert.throws(() => startupEnvironment(options, { FRIGATE_MEMORY: '1' }), /FRIGATE_DATABASE_URL.*FRIGATE_ADMIN_PASSWORD/)
  assert.throws(() => environment({ FRIGATE_DSH_V2_ALLOW: '  ' }), /FRIGATE_DSH_V2_ALLOW/)
  for (const value of ['NOT_VALID', 'FRIGATE_PASSWORD=a\nFRIGATE_PASSWORD=b', 'FRIGATE_PASSWORD="']) {
    writeFileSync(config, value + 'hidden-secret')
    assert.throws(() => environment(), e => /第 .* 行/.test(e.message) && !e.message.includes('hidden-secret'))
  }
  writeFileSync(config, '')
  chmodSync(config, 0o644)
  assert.throws(() => environment(), /0600/)
})

test('runtime binding follows the digest and the operator marker, independent of app release path', t => {
  const { options, environment } = fixture(t)
  const original = environment().FRIGATE_DSH_RELEASE
  const changed = extra => startupEnvironment({ ...options, ...extra }, credentials).FRIGATE_DSH_RELEASE
  assert.equal(changed({ release: '/other' }), original)
  assert.notEqual(changed({ runtimeDigest: 'different' }), original)
  assert.notEqual(environment({ FRIGATE_DSH_RELEASE: 'custom' }).FRIGATE_DSH_RELEASE, original)
})

test('workspace checks resolve aliases and reject program, home, mapping, and credential overlap', t => {
  const { root, home, options, environment } = fixture(t)
  const workspace = join(root, 'work')
  const alias = join(root, 'alias')
  const mapping = join(workspace, 'catalog.json')
  mkdirSync(workspace, { mode: 0o700 })
  writeFileSync(mapping, '{}')
  symlinkSync(options.prefix, alias)
  const useRoot = (path, extra) => environment({ FRIGATE_DSH_ROOTS: path, ...extra })
  assert.equal(useRoot(workspace).FRIGATE_DSH_ROOTS, workspace)
  for (const dir of ['/', root, alias, home, join(options.prefix, 'etc'), 'relative', join(root, 'missing')]) {
    assert.throws(() => useRoot(dir), /FRIGATE_DSH_ROOTS/)
  }
  for (const key of ['FRIGATE_CREDENTIAL_DIR', 'FRIGATE_DSH_HOME', 'FRIGATE_RESOURCES', 'FRIGATE_DSH_RESOURCES', 'FRIGATE_CODEX_BIN']) {
    assert.throws(() => useRoot(workspace, { [key]: key.endsWith('RESOURCES') || key==='FRIGATE_CODEX_BIN' ? mapping : workspace }), /重叠/)
  }
  assert.equal(useRoot(workspace, { FRIGATE_CODEX_BIN: process.execPath }).FRIGATE_CODEX_BIN, realpathSync.native(process.execPath))
  const mirror = join(home, 'remote-workspaces/fixture/project')
  mkdirSync(mirror, { recursive: true })
  const remote = { FRIGATE_DSH_RESOURCES: mapping }
  assert.throws(() => useRoot(mirror, remote), /重叠/)
  writeFileSync(mapping, JSON.stringify({ remote: { fixture: { mirror } } }))
  assert.equal(useRoot(mirror, remote).FRIGATE_DSH_ROOTS, mirror)
  chmodSync(home, 0o755)
  assert.throws(() => environment(), /0700/)
})

test('foreground service receives termination and passes its exit status through', { timeout: 10000 }, async t => {
  const { options } = fixture(t)
  const script = `#!/bin/sh
trap 'exit 23' TERM
echo ready
while true; do sleep 0.1; done
`
  writeFileSync(join(options.release, 'bin/frigate'), script, { mode: 0o700 })
  const module = new URL('./start.mjs', import.meta.url).href
  const source = `import { startInstallation } from ${JSON.stringify(module)}
await startInstallation(${JSON.stringify(options)})`
  const wrapper = spawn(process.execPath, ['--input-type=module', '-e', source], {
    cwd: options.prefix, env: { PATH: '/usr/bin:/bin', ...credentials }, stdio: ['ignore', 'pipe', 'inherit'],
  })
  t.after(() => { if (wrapper.exitCode === null) wrapper.kill() })
  const exited = once(wrapper, 'exit')
  const [message] = await Promise.race([once(wrapper.stdout, 'data'), exited])
  assert.equal(String(message).trim(), 'ready')
  wrapper.kill('SIGTERM')
  assert.deepEqual(await exited, [23, null])
})
