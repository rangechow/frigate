import {
  accessSync, constants, mkdirSync, mkdtempSync, readdirSync, realpathSync,
  renameSync, rmdirSync, rmSync, symlinkSync, unlinkSync, writeFileSync,
} from 'node:fs'
import { basename, dirname, isAbsolute, join, resolve } from 'node:path'
import { build, quote, snapshot, source, toolchain } from './build.mjs'
import { checkInstallation } from './check.mjs'
import { directory, exclusive, installed, launcherTarget, lockName, requireNode, stat, validateFiles } from './shared.mjs'

const usage = '用法为 ./scripts/install.sh --prefix /绝对路径 [--dry-run] [--upgrade]'
const defaults = `# 每行 KEY=value。进程环境优先。请保持本文件权限 0600。
FRIGATE_ADDR=127.0.0.1:8080
FRIGATE_DSH_V2_ALLOW=debug
# 启动前通过部署环境或本文件提供下列两项。
# FRIGATE_DATABASE_URL=
# FRIGATE_ADMIN_PASSWORD=
# 允许的工作区须与安装目录分开，多个绝对路径以逗号分隔。
# FRIGATE_DSH_ROOTS=
# 可选。为 Agent 启用 Codex CLI，程序须位于所有工作区之外。
# FRIGATE_CODEX_BIN=/opt/codex/bin/codex
# FRIGATE_CODEX_RELEASE=0.177.1
# 模型、工作区验证完成后，可将上方授权改为 debug,work。
`

function options(args) {
  const opts = { dryRun: false, upgrade: false }
  while (args.length) {
    const flag = args.shift()
    if (flag === '--dry-run') opts.dryRun = true
    else if (flag === '--upgrade') opts.upgrade = true
    else if (flag === '--prefix' && !opts.prefix) opts.prefix = args.shift()
    else throw Error(usage)
  }
  if (!opts.prefix || !isAbsolute(opts.prefix) || /[\r\n]/.test(opts.prefix)) throw Error(usage)
  return opts
}

// Resolve the deepest existing ancestor before testing containment, even when
// the user chose a new path under an existing symlink. Dry runs never mkdir.
function target(path) {
  if (path.split('/').includes('..')) throw Error('请提供不含 .. 路径段的绝对目录，避免符号链接产生歧义')
  const parts = []
  let ancestor = resolve(path)
  while (!stat(ancestor)) {
    parts.unshift(basename(ancestor))
    ancestor = dirname(ancestor)
  }
  const parent = realpathSync.native(ancestor)
  directory(parent)
  const prefix = join(parent, ...parts)
  if (prefix === '/' || prefix === source || prefix.startsWith(source + '/') || source.startsWith(prefix + '/')) {
    throw Error('安装目录不能是根目录、源码目录或其上级和下级目录')
  }
  try {
    accessSync(parent, constants.W_OK | constants.X_OK)
  } catch {
    throw Error('目标目录不可写，请选择有写权限的位置。' + parent)
  }
  return prefix
}

function inspect(prefix) {
  if (!stat(prefix) || !readdirSync(prefix).some(name => name !== lockName)) return
  return installed(prefix)
}

function releaseName(prefix, { version, buildId }) {
  // Reinstalling a previously used build must never overwrite a retained release.
  const base = `releases/${version}-${buildId}`
  let name = base
  for (let n = 1; stat(join(prefix, name)); n++) name = base + '-' + n
  return name
}

// Everything that can fail during the build and self-test happens before
// publication. The single rename of current changes all three components.
function publish(prefix, stage, release, name, previous) {
  const undo = []
  const createDir = path => {
    if (stat(path)) return directory(path)
    mkdirSync(path, { mode: 0o700 })
    undo.push(() => rmdirSync(path))
  }
  try {
    for (const dir of ['releases', 'bin', 'etc', 'var', 'var/dsh']) createDir(join(prefix, dir))
    const config = join(prefix, 'etc/frigate.env')
    if (!stat(config)) {
      writeFileSync(config, defaults, { mode: 0o600, flag: 'wx' })
      undo.push(() => unlinkSync(config))
    } else if (!stat(config).isFile()) throw Error('etc/frigate.env 必须是普通文件')
    writeFileSync(join(stage, 'example'), defaults, { mode: 0o600 })
    const entry = join(prefix, 'bin/frigate')
    if (!previous) {
      symlinkSync(launcherTarget, entry)
      undo.push(() => unlinkSync(entry))
    }
    const destination = join(prefix, name)
    if (stat(destination)) throw Error('版本目录已存在，拒绝覆盖。' + destination)
    renameSync(release, destination)
    undo.push(() => renameSync(destination, release))
    symlinkSync(name, join(stage, 'current'))
    renameSync(join(stage, 'example'), config + '.example')
    renameSync(join(stage, 'current'), join(prefix, 'current'))
  } catch (err) {
    for (const revert of undo.reverse()) {
      try { revert() } catch { /* Leave unexpected files untouched. */ }
    }
    throw err
  }
}

function instructions(prefix) {
  const command = quote(join(prefix, 'bin/frigate'))
  console.log(`配置文件  ${join(prefix, 'etc/frigate.env')}
独立自检  ${command} check
提供 FRIGATE_DATABASE_URL 和 FRIGATE_ADMIN_PASSWORD 后启动
${command} start`)
}

async function main() {
  if (process.argv.length === 3 && ['--help', '-h'].includes(process.argv[2])) return console.log(usage)
  const opts = options(process.argv.slice(2))
  requireNode()
  process.umask(0o077)
  const prefix = target(opts.prefix)
  const tools = toolchain()
  const input = snapshot(tools.info)
  console.log(`Frigate ${input.version}  构建 ${input.buildId.slice(0, 12)}\n安装目录  ${prefix}`)
  const previous = inspect(prefix)
  if (previous?.buildId === input.buildId) {
    let damaged = false
    try {
      validateFiles(previous.release)
      if (!stat(join(prefix, 'etc/frigate.env'))?.isFile()) throw Error('缺少 etc/frigate.env')
      directory(join(prefix, 'var/dsh'))
    } catch (err) {
      if (!opts.upgrade && !opts.dryRun) throw Error(err.message + '。请先恢复备份或使用 --upgrade 重新构建。')
      damaged = true
      console.log('发现缺失或不可用的安装文件。' + err.message)
    }
    if (!damaged) {
      console.log('当前构建已安装，无需更新')
      return instructions(prefix)
    }
  }
  const name = releaseName(prefix, input)
  if (previous) {
    if (!opts.upgrade && !opts.dryRun) throw Error('存在其他构建，请先停服、备份并使用 --upgrade')
    console.log(`已有 Frigate ${previous.version}，升级需停止服务并备份数据库和私有数据。
请核对在途任务。Runtime 或资源映射变更后，已绑定旧入口的执行可能等待恢复。`)
  }
  if (opts.dryRun) {
    console.log(`预览  ${previous ? '使用 --upgrade 更新' : '首次安装'}，构建 Go、Web 和 Runtime，隔离自检通过后切换 current 至 ${name}`)
    return
  }
  mkdirSync(prefix, { recursive: true, mode: 0o700 })
  await exclusive(prefix, 'install', async () => {
    if (inspect(prefix)?.buildId !== previous?.buildId) throw Error('安装目录刚刚发生变化，请重试')
    const stage = mkdtempSync(join(prefix, '.install-'))
    const controller = new AbortController()
    const stop = () => controller.abort(Error('安装已中断'))
    const signals = ['SIGINT', 'SIGTERM', 'SIGHUP']
    for (const signal of signals) process.on(signal, stop)
    try {
      const release = await build(stage, input, tools, controller.signal)
      validateFiles(release)
      await checkInstallation({ release, node: tools.info.node })
      controller.signal.throwIfAborted()
      publish(prefix, stage, release, name, previous)
    } finally {
      for (const signal of signals) process.off(signal, stop)
      rmSync(stage, { recursive: true, force: true })
    }
  })
  console.log(`Frigate ${input.version} ${previous ? '更新' : '安装'}完成，服务尚未启动`)
  instructions(prefix)
}

main().catch(err => {
  console.error('安装失败。' + err.message)
  process.exitCode = 1
})
