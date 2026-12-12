// This module also runs from the installation, without a checkout or npm.
import { spawn } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, readFileSync, realpathSync, rmSync } from 'node:fs'
import { request } from 'node:http'
import { createServer } from 'node:net'
import { tmpdir } from 'node:os'
import { dirname, join } from 'node:path'
import { buffer } from 'node:stream/consumers'
import { setTimeout as sleep } from 'node:timers/promises'

const host = '127.0.0.1'

async function freePort() {
  const probe = createServer()
  probe.listen(0, host)
  try {
    await once(probe, 'listening')
  } catch (err) {
    throw Error(`自检无法监听本机回环地址（${err.code}），请检查监听权限`)
  }
  const { port } = probe.address()
  await new Promise(resolve => probe.close(resolve))
  return port
}

// Never follow redirects or forward the temporary passwords to an HTTP proxy.
function localClient(port, password, signal) {
  const headers = { 'Content-Type': 'application/json' }
  return async (path, data) => {
    const method = data ? 'POST' : 'GET'
    if (data) headers['Idempotency-Key'] = randomUUID()
    else delete headers['Idempotency-Key']
    const response = await new Promise((resolve, reject) => {
      const req = request({ host, port, path, method, headers, agent: false, signal, auth: 'check:' + password }, resolve)
      req.on('error', reject)
      req.end(data && JSON.stringify(data))
    })
    const body = await buffer(response)
    if (response.statusCode < 200 || response.statusCode >= 300) {
      throw Error(`${method} ${path} 返回 HTTP ${response.statusCode}`)
    }
    const cookie = response.headers['set-cookie']?.[0]
    if (cookie) headers.Cookie = cookie.split(';')[0]
    if (path === '/api/me') headers['X-Frigate-Authorization-Version'] = JSON.parse(body).auth_version
    return body
  }
}

// Only used with an isolated in-memory server or the disposable installation
// test database. A restart must use the account created on the first run.
export async function checkAdministrator(api, proof, credentials, initialize = true) {
  const me = await api('me')
  if (me.protocol !== 2) throw Error('未启用 v2 Runtime')
  if (initialize) {
    if (me.mode !== 'setup' || me.initialized) throw Error('自检需要未初始化的工作台')
    const { revision, impact } = await api('access/preview', { proof })
    await api('access/mode', {
      enabled: true, expected_revision: revision, impact, proof, name: '安装自检', ...credentials,
    })
    const first = await api('me')
    if (!first.admin || first.username !== credentials.username) throw Error('首位管理员初始化失败')
    await api('auth/logout', {})
    const guest = await api('me')
    if (guest.logged_in || guest.can_write || guest.role !== 'viewer') throw Error('退出后未恢复访客只读权限')
  } else if (me.mode !== 'managed' || !me.initialized) {
    throw Error('重启后未恢复人员权限')
  }
  await api('auth/login', credentials)
  const loggedIn = await api('me')
  if (!loggedIn.logged_in || !loggedIn.admin || loggedIn.username !== credentials.username) {
    throw Error('个人管理员登录失败')
  }
}

async function checkWeb(get, web) {
  const page = await get('/')
  if (!page.equals(readFileSync(join(web, 'index.html')))) throw Error('工作台首页与安装文件不符')
  const assets = new Set()
  for (const [, path] of page.toString().matchAll(/(?:src|href)=["'](\/_next\/static\/[\w./~-]+\.(?:js|css))(?:\?[^"']*)?["']/g)) {
    if (path.split('/').includes('..')) throw Error('首页包含无效资源路径')
    assets.add(path)
  }
  for (const ext of ['.css', '.js']) {
    if (![...assets].some(path => path.endsWith(ext))) throw Error('首页缺少 ' + ext + ' 资源')
  }
  for (const path of assets) {
    const body = await get(path)
    if (!body.length || !body.equals(readFileSync(join(web, path)))) throw Error('静态资源损坏 ' + path)
  }
}

async function checkRuntime(api) {
  // Let the Go server reap its separate Runtime process group before stopping
  // it, even on Ctrl+C. The server enforces its own 35 s check timeout.
  const { check_id } = await api('/api/settings/runtime/check', {})
  for (;;) {
    const result = await api('/api/settings/checks/' + encodeURIComponent(check_id))
    if (result.status === 'passed') return
    if (!['pending', 'running'].includes(result.status)) {
      throw Error('Runtime 自检失败，请核对 Node.js 和运行依赖。' + result.message)
    }
    await sleep(150)
  }
}

export async function checkInstallation({ release, node }) {
  const port = await freePort()
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'frigate-check-')))
  const web = join(release, 'web/out')
  // Use an allowlist. Even in memory mode FRIGATE_DATABASE_URL would take precedence.
  const env = {
    PATH: dirname(node) + ':/usr/bin:/bin', HOME: root, TMPDIR: root,
    FRIGATE_ADDR: host + ':' + port, FRIGATE_MEMORY: '1', FRIGATE_WEB_ROOT: web,
    FRIGATE_PASSWORD: randomUUID(), FRIGATE_ADMIN_PASSWORD: randomUUID(),
    FRIGATE_DSH_HOME: join(root, 'dsh'), FRIGATE_DSH_V2_ALLOW: 'debug',
    FRIGATE_DSH_V2_LAUNCHER: node,
    FRIGATE_DSH_V2_ARGS: JSON.stringify([join(release, 'runtime/dist/index.js')]),
  }
  const deadline = AbortSignal.timeout(60_000)
  const get = localClient(port, env.FRIGATE_PASSWORD, deadline)
  const api = async (path, data) => JSON.parse((await get(path, data)).toString())
  let interrupted = false
  const interrupt = () => { interrupted = true }
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP']
  for (const signal of signals) process.on(signal, interrupt)
  let server, closed, launchError
  try {
    server = spawn(join(release, 'bin/frigate'), [], { env, cwd: root, detached: true, stdio: 'ignore' })
    server.once('error', err => { launchError = err.code })
    closed = new Promise(resolve => server.once('close', resolve))
    for (let i = 0; ; i++) {
      if (launchError || server.exitCode !== null || server.signalCode) {
        throw Error(`临时服务未能启动（${launchError || server.signalCode || server.exitCode}），请检查程序权限和本机监听权限`)
      }
      if (interrupted) throw Error('自检已中断')
      if (i >= 150) throw Error('临时服务启动超时')
      try {
        if ((await api('/healthz')).status !== 'ok') throw Error('临时服务存储检查失败')
        break
      } catch (err) {
        if (err.code !== 'ECONNREFUSED') throw err
        await sleep(100)
      }
    }
    console.log('自检通过  服务与内存存储')
    await checkWeb(get, web)
    console.log('自检通过  工作台首页、JS 和 CSS')
    await checkAdministrator((path, data) => api('/api/' + path, data), env.FRIGATE_ADMIN_PASSWORD, {
      username: 'install-check', password: randomUUID(),
    })
    console.log('自检通过  管理员初始化、退出、匿名只读和再次登录')
    if (interrupted) throw Error('自检已中断')
    await checkRuntime(api)
    if (!interrupted) console.log('自检通过  管理员登录与 DSH Runtime')
  } catch (err) {
    if (deadline.aborted) throw Error('安装自检超时，请检查本机服务及 Runtime 依赖')
    throw err
  } finally {
    if (server?.pid && server.exitCode === null && !server.signalCode) {
      server.kill('SIGTERM')
      const timer = setTimeout(() => server.kill('SIGKILL'), 5000)
      await closed
      clearTimeout(timer)
    }
    for (const signal of signals) process.off(signal, interrupt)
    rmSync(root, { recursive: true, force: true })
  }
  if (interrupted) throw Error('自检已中断')
}
