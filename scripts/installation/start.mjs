import { spawn } from 'node:child_process'
import { once } from 'node:events'
import {
  closeSync, constants, fstatSync, lstatSync, openSync, readFileSync, realpathSync, statSync,
} from 'node:fs'
import { constants as osConstants } from 'node:os'
import { dirname, isAbsolute, join } from 'node:path'

// A private data file, never a shell script. Only report the offending line
// number since the line may contain a connection string or a credential.
function configuration(prefix) {
  const file = join(prefix, 'etc/frigate.env')
  const fd = openSync(file, constants.O_RDONLY | constants.O_NOFOLLOW | constants.O_NONBLOCK)
  try {
    const stat = fstatSync(fd)
    if (!stat.isFile() || stat.uid !== process.getuid() || (stat.mode & 0o777) !== 0o600) {
      throw new Error('etc/frigate.env 应为当前用户所有的普通文件，权限须为 0600')
    }
    const entries = {}
    for (const [index, raw] of readFileSync(fd, 'utf8').split(/\r?\n/).entries()) {
      const line = raw.trim()
      if (!line || line.startsWith('#')) continue
      const match = /^(FRIGATE_[A-Z0-9_]+|DEEPSEEK_API_KEY)\s*=\s*(.*)$/.exec(line)
      const error = () => new Error(`etc/frigate.env 第 ${index + 1} 行格式错误或键名重复，请使用 KEY=value`)
      if (!match || line.includes('\0') || Object.hasOwn(entries, match[1])) throw error()
      let [, key, value] = match
      if (value.startsWith("'") || value.startsWith('"')) {
        if (value.length < 2 || !value.endsWith(value[0])) throw error()
        value = value.slice(1, -1)
      }
      entries[key] = value
    }
    return entries
  } finally {
    closeSync(fd)
  }
}

function realPath(name, path, kind) {
  try {
    if (isAbsolute(path) && !/[\r\n]/.test(path)) {
      const real = realpathSync.native(path)
      const stat = statSync(real)
      if (kind === 'file' && stat.isFile()) return real
      if (kind === 'root' && stat.isDirectory() && real !== '/' && !real.includes(',')) return real
      if (kind === 'private' && stat.isDirectory() && !lstatSync(path).isSymbolicLink() &&
          stat.uid === process.getuid() && (stat.mode & 0o777) === 0o700 && real !== '/') return real
    }
  } catch {
    // Keep configuration values out of diagnostics.
  }
  const expected = kind === 'private' ? '当前用户所有、权限为 0700 的私有目录' :
    kind === 'root' ? '已存在的非根目录' : '已存在的文件'
  throw new Error(`${name} 须指向${expected}，请使用绝对路径`)
}

function contains(root, path) {
  return root === path || path.startsWith(root + '/')
}

function overlaps(a, b) {
  return contains(a, b) || contains(b, a)
}

// dsh-remote requires the exact registered mirror under its private home.
// The Runtime separately verifies the remote binding before dispatch.
function remoteMirror(root, home, file) {
  if (!file || !root.startsWith(join(home, 'remote-workspaces') + '/')) return false
  try {
    const { remote } = JSON.parse(readFileSync(file, 'utf8'))
    return Object.values(remote ?? {}).some(binding => binding?.mirror === root)
  } catch {
    throw new Error('无法读取 FRIGATE_DSH_RESOURCES，请检查资源映射文件')
  }
}

function validatePaths(prefix, env) {
  const home = realPath('FRIGATE_DSH_HOME', env.FRIGATE_DSH_HOME, 'private')
  env.FRIGATE_DSH_HOME = home
  const protectedPaths = [env.FRIGATE_DSH_V2_LAUNCHER]
  for (const key of ['FRIGATE_RESOURCES', 'FRIGATE_DSH_RESOURCES', 'FRIGATE_CREDENTIAL_DIR', 'FRIGATE_CODEX_BIN']) {
    if (!env[key]) continue
    env[key] = realPath(key, env[key], key === 'FRIGATE_CREDENTIAL_DIR' ? 'private' : 'file')
    protectedPaths.push(env[key])
  }
  const roots = env.FRIGATE_DSH_ROOTS.split(',').map(v => v.trim()).filter(Boolean)
  env.FRIGATE_DSH_ROOTS = roots.map(path => {
    const root = realPath('FRIGATE_DSH_ROOTS', path, 'root')
    if (protectedPaths.some(path => overlaps(root, path)) ||
        ((overlaps(root, prefix) || overlaps(root, home)) && !remoteMirror(root, home, env.FRIGATE_DSH_RESOURCES))) {
      throw new Error('FRIGATE_DSH_ROOTS 与程序、配置或私有数据目录重叠')
    }
    return root
  }).join(',')
}

export function startupEnvironment({ prefix, release, node, runtimeDigest }, inherited = process.env) {
  const env = {
    FRIGATE_ADDR: '127.0.0.1:8080',
    FRIGATE_DSH_HOME: join(prefix, 'var/dsh'),
    FRIGATE_DSH_ROOTS: '',
    FRIGATE_DSH_V2_ALLOW: 'debug',
    ...configuration(prefix),
    ...inherited,
    FRIGATE_WEB_ROOT: join(release, 'web/out'),
    FRIGATE_DSH_V2_LAUNCHER: node,
    FRIGATE_DSH_V2_ARGS: JSON.stringify([join(release, 'runtime/dist/index.js')]),
  }
  delete env.FRIGATE_MEMORY
  delete env.FRIGATE_DSH_LAUNCHER
  delete env.FRIGATE_DSH_ARGS
  const missing = ['FRIGATE_DATABASE_URL', 'FRIGATE_ADMIN_PASSWORD'].filter(key => !env[key]?.trim())
  if (missing.length) throw new Error(`请在进程环境或 etc/frigate.env 设置 ${missing.join('、')}`)
  if (!env.FRIGATE_DSH_V2_ALLOW.split(',').some(rule => rule.trim())) {
    throw new Error('FRIGATE_DSH_V2_ALLOW 不能为空，首次启动建议使用 debug')
  }
  validatePaths(prefix, env)
  env.FRIGATE_DSH_RELEASE = runtimeDigest + ':' + (env.FRIGATE_DSH_RELEASE ?? '')
  env.PATH = [dirname(node), env.PATH].filter(Boolean).join(':')
  return env
}

export async function startInstallation(options, args = []) {
  const env = startupEnvironment(options)
  const child = spawn(join(options.release, 'bin/frigate'), args, {
    cwd: options.prefix, env, stdio: 'inherit',
  })
  const forward = signal => child.kill(signal === 'SIGHUP' ? 'SIGTERM' : signal)
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP']
  for (const signal of signals) process.on(signal, forward)
  try {
    const [code, signal] = await once(child, 'exit')
    process.exitCode = code ?? 128 + osConstants.signals[signal]
    return process.exitCode
  } finally {
    for (const signal of signals) process.off(signal, forward)
  }
}
