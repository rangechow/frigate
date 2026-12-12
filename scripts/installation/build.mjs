import { spawn, execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import {
  accessSync, constants, copyFileSync, mkdirSync, readdirSync, readFileSync,
  renameSync, writeFileSync,
} from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { stat } from './shared.mjs'

// Older Node versions must reach requireNode() before using newer APIs.
export const source = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const node = process.execPath
const modules = ['shared.mjs', 'launcher.mjs', 'check.mjs', 'start.mjs']

function buildEnvironment() {
  const env = { PATH: dirname(node) + ':' + process.env.PATH, NEXT_TELEMETRY_DISABLED: '1', GOWORK: 'off' }
  for (const key of ['HOME', 'TMPDIR', 'LANG', 'GOCACHE', 'GOMODCACHE', 'GOPATH', 'GOPROXY', 'GOSUMDB',
    'HTTP_PROXY', 'HTTPS_PROXY', 'NO_PROXY', 'SSL_CERT_FILE', 'NODE_EXTRA_CA_CERTS',
    'npm_config_cache', 'npm_config_offline', 'npm_config_registry']) {
    if (process.env[key]) env[key] = process.env[key]
  }
  return env
}

function executable(name, env) {
  for (const dir of env.PATH.split(':')) {
    const path = resolve(dir, name)
    try {
      accessSync(path, constants.X_OK)
      return path
    } catch { /* Continue searching PATH. */ }
  }
  throw Error('缺少 ' + name + '，请安装并调整 PATH')
}

export function toolchain() {
  if (!['darwin', 'linux'].includes(process.platform)) throw Error('目前只支持 macOS 和 Linux')
  const env = buildEnvironment()
  const go = executable('go', env)
  const npm = executable('npm', env)
  const version = (file, arg) => execFileSync(file, [arg], { env, cwd: source, encoding: 'utf8' }).trim()
  const goVersion = version(go, 'version')
  const npmVersion = version(npm, '--version')
  console.log(`Node.js ${process.version}  ${node}\n${goVersion}  ${go}\nnpm ${npmVersion}  ${npm}`)
  const match = goVersion.match(/\bgo(\d+)\.(\d+)/)
  if (!match || +match[1] < 1 || (+match[1] === 1 && +match[2] < 22)) {
    throw Error('需要 Go 1.22+，请调整 PATH')
  }
  return { env, go, npm, info: { node, nodeVersion: process.version, goVersion, npmVersion,
    platform: process.platform, arch: process.arch } }
}

function filesIn(root, dir, include) {
  const result = []
  if (!stat(join(root, dir))?.isDirectory()) throw Error('找不到构建目录或目录为链接。' + dir)
  for (const name of readdirSync(join(root, dir)).sort()) {
    if (name.startsWith('.') || name === 'node_modules') continue
    const file = join(dir, name)
    const info = stat(join(root, file))
    if (info.isDirectory()) result.push(...filesIn(root, file, include))
    else if (include(file)) result.push(file)
  }
  return result
}

function digest(files, meta = {}) {
  const hash = createHash('sha256').update(JSON.stringify(meta))
  for (const [file, data] of files) hash.update(JSON.stringify([file, data.length])).update(data)
  return hash.digest('hex')
}

// Hash the same bytes that will be compiled, including uncommitted edits.
// Only build inputs are copied. Git metadata, dotenv files and old outputs stay behind.
export function snapshot(info) {
  const goSource = name => name.endsWith('.go') && !name.endsWith('_test.go')
  const paths = ['VERSION', 'LICENSE', 'go.mod', 'go.sum', 'scripts/install.sh',
    ...['install.mjs', 'build.mjs', ...modules].map(file => 'scripts/installation/' + file),
    ...['web', 'runtime'].flatMap(dir => ['package.json', 'package-lock.json', 'tsconfig.json'].map(f => join(dir, f))),
    'web/next.config.ts', ...filesIn(source, 'cmd', goSource), ...filesIn(source, 'internal', goSource),
    ...filesIn(source, 'web/app', name => /\.(tsx?|jsx?|css|json|svg|png|ico|woff2?)$/.test(name)),
    ...filesIn(source, 'runtime/src', name => name.endsWith('.ts'))]
  const files = new Map()
  for (const path of paths) {
    const file = join(source, path)
    if (!stat(file)?.isFile()) throw Error('缺少源文件或文件为链接，请检查 ' + path)
    files.set(path, readFileSync(file))
  }
  const version = files.get('VERSION').toString().trim()
  if (!/^\d+\.\d+\.\d+$/.test(version)) throw Error('VERSION 格式错误，应为 MAJOR.MINOR.PATCH')
  return { files, version, buildId: digest(files, info) }
}

async function command(label, cwd, file, args, env, signal) {
  console.log(label)
  signal.throwIfAborted()
  const child = spawn(file, args, { env, cwd, stdio: 'inherit', detached: true })
  const stop = () => {
    try { process.kill(-child.pid, 'SIGTERM') } catch { /* Already stopped. */ }
  }
  signal.addEventListener('abort', stop, { once: true })
  try {
    const [code] = await once(child, 'exit')
    signal.throwIfAborted()
    if (code !== 0) throw Error(label + '失败，请检查上方构建输出后重试')
  } finally {
    signal.removeEventListener('abort', stop)
  }
}

export function quote(value) {
  return "'" + value.replaceAll("'", "'\\''") + "'"
}

export async function build(stage, input, tools, signal) {
  const work = join(stage, 'src')
  const out = join(stage, 'release')
  for (const [name, data] of input.files) {
    const path = join(work, name)
    mkdirSync(dirname(path), { recursive: true })
    writeFileSync(path, data)
  }
  for (const dir of ['bin', 'web', 'runtime', 'lib']) mkdirSync(join(out, dir), { recursive: true })
  const run = (label, cwd, file, ...args) => command(label, cwd, file, args, tools.env, signal)
  const goFlags = process.platform === 'darwin' ? ['-ldflags=-linkmode=external'] : []
  const binary = join(out, 'bin/frigate')
  await run('构建 Go 服务', work, tools.go, 'build', '-trimpath', '-buildvcs=false', '-mod=readonly',
    ...goFlags, '-o', binary, './cmd/frigate')
  if (process.platform === 'darwin') {
    await run('签署本机可执行文件', work, '/usr/bin/codesign', '--force', '--sign', '-', binary)
  }

  const ci = ['ci', '--no-audit', '--no-fund', '--prefer-offline']
  const web = join(work, 'web')
  await run('安装 Web 构建依赖', web, tools.npm, ...ci)
  await run('构建工作台', web, tools.npm, 'run', 'build')
  renameSync(join(web, 'out'), join(out, 'web/out'))

  const runtime = join(work, 'runtime')
  const prod = join(out, 'runtime')
  await run('安装 Runtime 构建依赖', runtime, tools.npm, ...ci, '--ignore-scripts')
  await run('构建 DSH Runtime', runtime, tools.npm, 'run', 'build')
  renameSync(join(runtime, 'dist'), join(prod, 'dist'))
  for (const name of ['package.json', 'package-lock.json']) copyFileSync(join(runtime, name), join(prod, name))
  await run('安装 Runtime 生产依赖', prod, tools.npm, ...ci, '--omit=dev', '--ignore-scripts')
  // npm records the installed production tree with package versions and integrity hashes.
  const runtimeFiles = [...filesIn(prod, 'dist', () => true), 'package.json', 'node_modules/.package-lock.json']
  const runtimeDigest = digest(runtimeFiles.map(file => [file, readFileSync(join(prod, file))]))

  for (const name of ['LICENSE', 'VERSION']) copyFileSync(join(work, name), join(out, name))
  for (const file of modules) copyFileSync(join(work, 'scripts/installation', file), join(out, 'lib', file))
  const manifest = { format: 1, version: input.version, buildId: input.buildId, runtimeDigest, ...tools.info }
  writeFileSync(join(out, 'manifest.json'), JSON.stringify(manifest, null, 2) + '\n')
  writeFileSync(join(out, 'launch'), `#!/bin/sh
set -eu
unset NODE_OPTIONS NODE_PATH
node=${quote(node)}
if [ ! -x "$node" ]; then
  echo "找不到安装时的 Node.js，请恢复 $node 或用新版本 Node.js 重新升级。" >&2
  exit 1
fi
exec "$node" "\${0%/*}/../current/lib/launcher.mjs" "$@"
`, { mode: 0o755 })
  return out
}
