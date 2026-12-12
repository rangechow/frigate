// Two real builds in an expendable copy of the working tree. Only the optional
// FRIGATE_TEST_DATABASE_URL branch writes to PostgreSQL. Use an empty test DB.
import assert from 'node:assert/strict'
import { spawn, spawnSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import {
  appendFileSync, chmodSync, cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync,
  readdirSync, realpathSync, renameSync, rmSync, statSync, symlinkSync, writeFileSync,
} from 'node:fs'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { checkAdministrator } from './installation/check.mjs'

const repo = resolve(import.meta.dirname, '..')
const root = realpathSync(mkdtempSync(join(tmpdir(), 'frigate-install-test-')))
const source = join(root, 'source')
const prefix = join(root, '独立 安装')
const installer = join(source, 'scripts/install.sh')
const launcher = join(prefix, 'bin/frigate')
const current = join(prefix, 'current')
const config = join(prefix, 'etc/frigate.env')
const home = join(prefix, 'var/dsh')
const read = path => readFileSync(path, 'utf8')
const releases = () => readdirSync(join(prefix, 'releases')).sort()
const manifest = () => JSON.parse(read(join(current, 'manifest.json')))
const database = process.env.FRIGATE_TEST_DATABASE_URL?.trim()
const credentials = { username: 'install-test', password: randomUUID() }
const fake = randomUUID()
const stale = {
  FRIGATE_WEB_ROOT: join(source, 'web/out'),
  FRIGATE_DSH_V2_LAUNCHER: join(source, 'stale-node'),
  FRIGATE_DSH_V2_ARGS: JSON.stringify([join(source, 'runtime/dist/index.js')]),
}
const traps = {
  ...stale, FRIGATE_DATABASE_URL: 'invalid-' + fake, FRIGATE_ADMIN_PASSWORD: fake,
  FRIGATE_PASSWORD: fake, DEEPSEEK_API_KEY: fake, FRIGATE_DSH_HOME: join(root, 'must-not-create'),
}
// Keep package caches and offline settings. Never pass the test DB to a build.
const buildEnv = { PATH: dirname(process.execPath) + ':' + process.env.PATH }
for (const key of ['HOME', 'TMPDIR', 'LANG', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOPROXY',
  'npm_config_offline', 'npm_config_cache', 'npm_config_registry']) {
  if (process.env[key]) buildEnv[key] = process.env[key]
}
const runEnv = { PATH: join(root, 'tools') + ':/usr/bin:/bin', HOME: root, ...stale }
function run(file, args, env, fail = false) {
  const result = spawnSync(file, args, { cwd: root, env, encoding: 'utf8', timeout: 600_000 })
  if (result.error) throw result.error
  const output = result.stdout + result.stderr
  assert(!output.includes(fake), '测试密钥出现在命令输出中')
  assert.equal(result.signal, null, output)
  assert.equal(result.status !== 0, fail, file + ' ' + args.join(' ') + '\n' + output)
  return output
}
function install(options = [], fail = false, target = prefix) {
  return run(installer, ['--prefix', target, ...options], { ...buildEnv, ...traps }, fail)
}

async function withServer(initialize, test, recoveryPassword) {
  const probe = createServer()
  probe.listen(0, '127.0.0.1')
  await once(probe, 'listening')
  const addr = '127.0.0.1:' + probe.address().port
  await new Promise(resolve => probe.close(resolve))
  const password = randomUUID()
  const env = { ...runEnv, FRIGATE_ADDR: addr, FRIGATE_ADMIN_PASSWORD: password, FRIGATE_DATABASE_URL: database }
  const server = spawn(launcher, ['start'], { cwd: root, env, stdio: 'ignore' })
  const closed = once(server, 'close')
  const headers = { 'Content-Type': 'application/json' }
  const get = (path, body) => fetch('http://' + addr + path, {
    headers, redirect: 'error', signal: AbortSignal.timeout(5000),
    method: body ? 'POST' : 'GET', body: JSON.stringify(body),
  })
  async function api(path, body) {
    if (body) headers['Idempotency-Key'] = randomUUID()
    else delete headers['Idempotency-Key']
    const res = await get('/api/' + path, body)
    assert(res.ok, path + ' HTTP ' + res.status)
    if (res.headers.has('set-cookie')) headers.Cookie = res.headers.get('set-cookie').split(';')[0]
    const result = await res.json()
    if (path === 'me') headers['X-Frigate-Authorization-Version'] = result.auth_version
    return result
  }
  try {
    for (let i = 0; ; i++) {
      assert(i < 200 && server.exitCode === null && !server.signalCode, '安装版启动失败，请检查专用 PostgreSQL 测试库')
      if ((await get('/healthz').catch(() => null))?.ok) break
      await sleep(100)
    }
    if (recoveryPassword) {
      const me = await api('me')
      assert.equal(me.role, 'viewer')
      const restored = { username: credentials.username, password: recoveryPassword }
      assert.equal((await get('/api/auth/login', credentials)).status, 401)
      assert.equal((await api('auth/login', restored)).must_change, true)
      credentials.password = randomUUID()
      await api('auth/login', { ...restored, new_password: credentials.password })
      assert.equal((await api('me')).role, 'admin')
      assert((await api('people/audit')).items.some(row => row.action === '恢复管理员'))
    } else {
      await checkAdministrator(api, password, credentials, initialize)
    }
    assert.equal(await (await get('/')).text(), read(join(current, 'web/out/index.html')))
    await test(api)
  } finally {
    if (server.exitCode === null && !server.signalCode) server.kill('SIGTERM')
    const timer = setTimeout(() => server.kill('SIGKILL'), 25_000)
    const [code, signal] = await closed
    clearTimeout(timer)
    assert.equal(signal, null)
    assert.equal(code, 0)
  }
}

try {
  for (const path of ['VERSION', 'LICENSE', 'go.mod', 'go.sum', 'cmd', 'internal', 'scripts/install.sh',
    'scripts/installation', 'web/app', 'web/next.config.ts', 'runtime/src',
    ...['web', 'runtime'].flatMap(dir => ['tsconfig.json', 'package.json', 'package-lock.json'].map(file => join(dir, file)))]) {
    cpSync(join(repo, path), join(source, path), { recursive: true, dereference: true })
  }
  writeFileSync(join(source, '.env'), 'DEEPSEEK_API_KEY=' + fake)
  appendFileSync(join(source, 'web/next.config.ts'), [
    '',
    'if (process.env.FRIGATE_DATABASE_URL || process.env.FRIGATE_ADMIN_PASSWORD || process.env.DEEPSEEK_API_KEY) {',
    '  throw new Error("构建继承了部署凭据")',
    '}',
    '',
  ].join('\n'))
  mkdirSync(join(root, 'tools'))
  symlinkSync(process.execPath, join(root, 'tools/node'))
  const unrelated = join(root, 'unrelated')
  mkdirSync(unrelated)
  writeFileSync(join(unrelated, 'keep'), 'original')
  symlinkSync(source, join(root, 'alias'))
  install(['--dry-run'])
  assert(!existsSync(prefix))
  install(['--dry-run'], true, '/')
  install(['--dry-run'], true, root)
  install(['--dry-run'], true, join(root, 'alias') + '/../unintended')
  if (process.getuid() !== 0) {
    const readonly = join(root, 'readonly')
    mkdirSync(readonly, { mode: 0o500 })
    try { install(['--dry-run'], true, join(readonly, 'nested')) }
    finally { chmodSync(readonly, 0o700) }
  }
  install([], true, join(root, 'alias/nested'))
  assert(!existsSync(join(source, 'nested')))
  install(['--upgrade'], true, unrelated)
  assert.deepEqual(readdirSync(unrelated), ['keep'])
  assert.equal(read(join(unrelated, 'keep')), 'original')
  console.log('PASS 预览不写入，拒绝源码别名及无关目录')

  console.log('正在构建并安装第一版')
  install()
  const first = realpathSync(current)
  const firstVersion = manifest()
  assert(firstVersion.runtimeDigest && firstVersion.buildId)
  assert.equal(read(join(current, 'VERSION')), read(join(source, 'VERSION')))
  assert.equal(statSync(config).mode & 0o777, 0o600)
  assert.equal(statSync(home).mode & 0o777, 0o700)
  for (const path of ['.env', '.git', 'cmd', 'web/node_modules', 'runtime/src', 'runtime/node_modules/typescript']) {
    assert(!existsSync(join(current, path)), path)
  }
  for (const path of ['web/node_modules', 'web/out', 'runtime/node_modules', 'runtime/dist', 'bin']) {
    assert(!existsSync(join(source, path)), path)
  }
  assert(!read(config).includes(fake) && !JSON.stringify(firstVersion).includes(fake))
  const missing = run(launcher, ['start'], { ...runEnv, FRIGATE_MEMORY: '1' }, true)
  assert.match(missing, /FRIGATE_DATABASE_URL/)
  assert.match(missing, /FRIGATE_ADMIN_PASSWORD/)
  const malformed = run(launcher, ['start'], {
    ...runEnv, FRIGATE_DATABASE_URL: 'postgres://postgres:' + fake + '%zz@127.0.0.1:1/test',
    FRIGATE_ADMIN_PASSWORD: randomUUID(),
  }, true)
  assert.match(malformed, /FRIGATE_DATABASE_URL/)
  for (const file of [config, join(current, 'launch'), join(current, 'lib/start.mjs'),
    join(current, 'web/out/index.html'), join(current, 'runtime/dist/index.js')]) {
    renameSync(file, file + '.saved')
    try { assert.match(install([], true), /--upgrade/) }
    finally { renameSync(file + '.saved', file) }
  }
  appendFileSync(config, '\n# ' + randomUUID() + '\n')
  const saved = read(config)
  const marker = join(home, 'keep')
  writeFileSync(marker, 'session')
  const before = releases()
  install()
  assert.deepEqual(releases(), before)
  assert.equal(realpathSync(current), first)
  console.log('PASS 首装、权限、配置检查、重复安装')

  const broken = join(source, 'cmd/frigate/broken.go')
  writeFileSync(broken, 'package main\nfunc broken( {\n')
  install(['--upgrade'], true)
  rmSync(broken)
  assert.deepEqual(releases(), before)
  assert.equal(realpathSync(current), first)
  run(launcher, ['check'], { ...runEnv, ...traps })
  console.log('PASS 候选版构建失败后原程序仍可独立自检')

  const layout = join(source, 'web/app/layout.tsx')
  const title = 'Frigate-' + randomUUID()
  const original = read(layout)
  writeFileSync(layout, original.replace(/title:\s*"Frigate"/, 'title: "' + title + '"'))
  assert.match(install([], true), /--upgrade/)
  assert.equal(realpathSync(current), first)
  let agent
  if (database) await withServer(true, async api => {
    agent = await api('agents', { spec: { identity: { name: title } } })
    assert(agent.id)
    install(['--upgrade'], true)
    assert.equal(realpathSync(current), first)
  })
  console.log('正在构建同版本的前端更新')
  install(['--upgrade'])
  assert.notEqual(realpathSync(current), first)
  assert(existsSync(join(first, 'bin/frigate')))
  assert(read(join(current, 'web/out/index.html')).includes(title))
  assert.notEqual(manifest().buildId, firstVersion.buildId)
  assert.equal(manifest().runtimeDigest, firstVersion.runtimeDigest)
  assert.equal(read(config), saved)
  assert.equal(read(marker), 'session')
  writeFileSync(layout, original)
  assert(install(['--dry-run', '--upgrade']).includes(firstVersion.buildId + '-1'))
  console.log('PASS 同版本更新，配置、会话、Runtime 标记及旧版保留')

  renameSync(source, join(root, 'moved'))
  run(launcher, ['check'], { ...runEnv, ...traps })
  assert(!existsSync(traps.FRIGATE_DSH_HOME))
  console.log('PASS 移走源码后独立自检，忽略旧路径及业务环境')
  if (database) {
    await withServer(false, async api => assert.equal((await api('agents/' + agent.id)).identity.name, title))
    console.log('PASS 运行中拒绝升级，停服升级后重启并读回 PostgreSQL 中的 Agent')
    const recovered = spawnSync(launcher, ['recover-admin', credentials.username], {
      cwd: root, env: { ...runEnv, FRIGATE_DATABASE_URL: database, FRIGATE_ADMIN_PASSWORD: randomUUID() },
      timeout: 15000, encoding: 'utf8',
    })
    assert.equal(recovered.status, 0, '停服恢复管理员失败')
    const temporary = recovered.stdout.match(/[a-f0-9]{32}\s*$/)?.[0].trim()
    assert(temporary, '未生成恢复临时密码')
    await withServer(false, async api => assert.equal((await api('agents/' + agent.id)).identity.name, title), temporary)
    console.log('PASS 安装入口恢复管理员、临时密码激活、操作记录与原数据保留')
  } else {
    console.log('SKIP PostgreSQL 重启验证，未指定 FRIGATE_TEST_DATABASE_URL')
  }
} finally {
  rmSync(root, { recursive: true, force: true })
}
