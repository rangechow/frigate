import { accessSync, constants, lstatSync, readFileSync, readlinkSync, realpathSync, symlinkSync, unlinkSync } from 'node:fs'
import { join } from 'node:path'

export const launcherTarget = '../current/launch'
export const lockName = '.frigate.lock'

export function requireNode() {
  const [major, minor] = process.versions.node.split('.').map(Number)
  if (major < 24 || (major === 24 && minor < 9)) {
    throw Error(`当前 Node.js ${process.version}（${process.execPath}），需要 24.9+。请调整 PATH 后重试。`)
  }
}

export function stat(path) {
  return lstatSync(path, { throwIfNoEntry: false })
}

export function directory(path) {
  if (!stat(path)?.isDirectory()) throw Error(`目录不存在或为链接，请检查 ${path}`)
}

// A symlink provides exclusive creation and an owner description in one operation.
// An unclean exit leaves a visible lock. Never guess that another process has died.
export async function exclusive(prefix, action, fn) {
  const path = join(prefix, lockName)
  const owner = action + '-' + process.pid
  try {
    symlinkSync(owner, path)
  } catch (err) {
    if (err.code !== 'EEXIST') throw err
    throw Error(`安装目录正在使用，请先停止服务或等待安装完成。锁文件为 ${path}`)
  }
  try {
    return await fn()
  } finally {
    if (stat(path)?.isSymbolicLink() && readlinkSync(path) === owner) unlinkSync(path)
  }
}

export function installed(prefix) {
  const current = join(prefix, 'current')
  const entry = join(prefix, 'bin/frigate')
  const target = stat(current)?.isSymbolicLink() && readlinkSync(current)
  const match = target && /^releases\/(\d+\.\d+\.\d+)-([0-9a-f]{64})(?:-\d+)?$/.exec(target)
  if (!match ||
      !stat(entry)?.isSymbolicLink() || readlinkSync(entry) !== launcherTarget) {
    throw Error('目标目录非空，无法识别为 Frigate 安装目录。请选择独立空目录。')
  }
  for (const path of ['bin', 'releases', target, 'etc', 'var']) directory(join(prefix, path))
  const release = join(prefix, target)
  const manifest = join(release, 'manifest.json')
  if (!stat(manifest)?.isFile()) throw Error('找不到 Frigate 安装清单')
  const info = JSON.parse(readFileSync(manifest, 'utf8'))
  if (info.format !== 1 || info.version !== match[1] || info.buildId !== match[2] ||
      !/^[0-9a-f]{64}$/.test(info.runtimeDigest) || readFileSync(join(release, 'VERSION'), 'utf8').trim() !== info.version) {
    throw Error('安装清单与版本目录不匹配，请检查 current')
  }
  return { ...info, release }
}

export function validateFiles(release) {
  const root = realpathSync(release)
  for (const file of ['launch', 'lib/launcher.mjs', 'lib/shared.mjs', 'lib/check.mjs', 'lib/start.mjs',
    'bin/frigate', 'web/out/index.html', 'runtime/dist/index.js',
    'runtime/dist/plugin.js', 'runtime/package.json', 'runtime/package-lock.json',
    'runtime/node_modules/@deepseek-ai/dsh/package.json', 'runtime/node_modules/dsh-remote/package.json']) {
    const path = join(release, file)
    if (!stat(path)?.isFile() || !realpathSync(path).startsWith(root + '/')) {
      throw Error('安装文件缺失或指向外部目录，请检查 ' + file)
    }
    accessSync(path, file === 'bin/frigate' || file === 'launch' ? constants.X_OK | constants.R_OK : constants.R_OK)
  }
}
