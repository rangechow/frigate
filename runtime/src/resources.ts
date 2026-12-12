import { existsSync, lstatSync, mkdirSync, readFileSync, realpathSync, renameSync, rmSync, writeFileSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { dirname, isAbsolute, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { type Plan, type RecordValue, type Resource, Fault, requireValue, versions } from './protocol.js'

export interface Catalog {
  remote?: Record<string, { host: string; port: number; username: string; directory: string; mirror: string; exec?: boolean }>
  skills?: Record<string, { version?: string; file: string; description: string }>
  knowledge?: Record<string, { version?: string; file: string }>
  mcp?: Record<string, { version?: string; tools: string[]; config: RecordValue }>
  memory?: Record<string, { version?: string; server: string; read: string[]; write?: string[] }>
}

export interface Provision {
  tools: string[]
  skills: { name: string; description: string; content: string }[]
  sources: string[]
  mcp: RecordValue[]
}

export const sdkDirectory = dirname(fileURLToPath(import.meta.resolve('@deepseek-ai/dsh/package.json')))
export const pluginDirectory = dirname(fileURLToPath(import.meta.resolve('dsh-remote/package.json')))

function ensure(value: unknown, message = '工作区与执行计划不匹配'): asserts value {
  requireValue(value, 'workspace_mismatch', message)
}

export function canonical(path: string) {
  ensure(path && isAbsolute(path))
  try { return realpathSync.native(path) } catch { throw new Fault('workspace_mismatch', '目录不可访问') }
}

export function contains(root: string, path: string) {
  const rel = relative(root, path)
  return !isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + sep)
}

export function managedHome() {
  const home = process.env.FRIGATE_DSH_HOME
  requireValue(home && isAbsolute(home) && resolve(home) !== '/', 'capability_unavailable', '请配置专用 FRIGATE_DSH_HOME')
  mkdirSync(home, { recursive: true, mode: 0o700 })
  const stat = lstatSync(home)
  requireValue(stat.isDirectory() && (stat.mode & 0o077) === 0, 'capability_unavailable', '运行目录须为独立私有目录')
  return canonical(home)
}

export function catalog(): Catalog {
  const path = process.env.FRIGATE_DSH_RESOURCES
  if (!path) return {}
  requireValue(isAbsolute(path), 'resource_unresolved', '运行资源目录需要绝对路径')
  return JSON.parse(readFileSync(path, 'utf8'))
}

export function installed() {
  for (const [dir, expected] of [[sdkDirectory, versions.dsh_version], [pluginDirectory, versions.remote_version],
    [dirname(fileURLToPath(import.meta.resolve('@deepseek-ai/dsh-sdk-client/package.json'))), versions.sdk_version]]) {
    requireValue(JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8')).version === expected, 'protocol_mismatch', 'DSH 运行组件版本不兼容')
  }
}

export function profile(home: string, name?: string) {
  const selected = name || 'frigate'
  requireValue(/^[a-z][a-z0-9_-]{0,47}$/.test(selected) && !['desktop', 'web'].includes(selected),
    'capability_unavailable', 'Profile 名称无效')
  const dir = join(home, 'profiles', selected)
  if (selected === 'frigate' && !existsSync(dir)) {
    const temp = dir + '-' + randomUUID()
    mkdirSync(temp, { recursive: true, mode: 0o700 })
    try {
      const bundles = ['@deepseek-ai/dsh-base', '@deepseek-ai/dsh-sdk-app']
      writeFileSync(join(temp, 'package.json'), JSON.stringify({ name: 'dsh-profile-frigate', private: true, dependencies: {}, dsh: { profile: { bundles } } }))
      writeFileSync(join(temp, 'cordis.yml'), '[]\n')
      writeFileSync(join(temp, 'cordis.patch.yml'), '[]\n')
      try { renameSync(temp, dir) } catch (e) { if (!existsSync(dir)) throw e }
    } finally { rmSync(temp, { recursive: true, force: true }) }
  }
  requireValue(existsSync(join(dir, 'package.json')) && contains(home, canonical(dir)), 'capability_unavailable', '目标 Profile 未安装')
  return selected
}

export async function workspace(home: string, env: Plan['environment'], resources: Catalog) {
  ensure(env && env.ref && env.root && env.directory && ['read', 'write'].includes(env.access))
  if (env.kind === 'local') {
    const root = canonical(env.root)
    const cwd = canonical(env.directory)
    ensure(contains(root, cwd) && (!env.cwd || canonical(env.cwd) === cwd))
    ensure(!contains(home, cwd) && !contains(cwd, home), '工作区不得包含运行时管理目录')
    if (process.env.FRIGATE_DSH_RESOURCES) ensure(!contains(cwd, canonical(process.env.FRIGATE_DSH_RESOURCES)))
    return { cwd, exec: false }
  }
  ensure(env.kind === 'remote' && env.workspace_ref && env.cwd)
  const bound = resources.remote?.[env.workspace_ref]
  ensure(bound && isAbsolute(env.root) && isAbsolute(env.directory) && contains(env.root, env.directory))
  const cwd = canonical(env.cwd)
  const registry = join(home, 'remote-workspaces')
  ensure(contains(registry, cwd) && cwd === canonical(bound.mirror) && env.directory === bound.directory)
  // The published dsh-remote 1.6.8 package owns mirror resolution. Check the
  // exact same machine and workspace the plugin will use for this Session.
  const { resolveMirror } = await import(new URL('./binding.js', import.meta.resolve('dsh-remote')).href)
  const { mirrorDir, remotePath, machine } = resolveMirror(cwd, registry)
  ensure(machine && mirrorDir === cwd && remotePath === bound.directory && machine.host === bound.host &&
    machine.username === bound.username && machine.port === bound.port)
  return { cwd, exec: !!bound.exec && env.access === 'write' }
}

export function debugRoot(home: string, id: string | undefined, cleanup = false) {
  requireValue(id && /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/i.test(id))
  const dir = join(home, 'frigate-debug', id)
  const marker = join(dir, '.frigate-owner')
  if (!cleanup && !existsSync(dir)) {
    mkdirSync(dir, { recursive: true, mode: 0o700 })
    ensure(canonical(dir) === dir)
    writeFileSync(marker, id, { flag: 'wx', mode: 0o600 })
  }
  if (!existsSync(dir) && cleanup) return dir
  ensure(canonical(dir) === dir && lstatSync(marker).isFile() && readFileSync(marker, 'utf8') === id)
  if (cleanup) rmSync(dir, { recursive: true })
  return dir
}

function resource<T extends { version?: string }>(items: Record<string,T> | undefined, choice: Resource): T {
  const selected = items && Object.hasOwn(items, choice.ref) ? items[choice.ref] : undefined
  requireValue(selected && (!choice.version || selected.version === choice.version), 'resource_unresolved', '指定资源或版本不可用')
  return selected
}

function contents(file: string) {
  const body = readFileSync(canonical(file), 'utf8')
  requireValue(Buffer.byteLength(body) <= 65_536, 'resource_unresolved', '资源文件过大')
  return body
}

export function provision(plan: Plan, resources: Catalog): Provision {
  const skills = (plan.config?.skills ?? []).map(choice => {
    const skill = resource(resources.skills, choice)
    return { name: choice.ref, description: skill.description, content: contents(skill.file) }
  })
  const sources = (plan.config?.knowledge ?? []).map(choice => contents(resource(resources.knowledge, choice).file))
  const tools: string[] = []
  const mcp: RecordValue[] = []
  const addServer = (choice: Resource, selected?: string[]) => {
    const entry = resource(resources.mcp, choice)
    const names = selected ?? choice.options?.tools ?? entry.tools
    requireValue(Array.isArray(names) && names.length && names.every(name => entry.tools.includes(name)),
      'capability_unavailable', 'MCP 请求了未授权工具')
    const serverName = choice.ref
    requireValue(/^[A-Za-z0-9_-]{1,32}$/.test(serverName) && !mcp.some(x => x.id === 'mcp-' + serverName),
      'capability_unavailable', 'MCP 名称重复或无效')
    tools.push(...names.map(name => 'mcp__' + serverName + '__' + name))
    mcp.push({ id: 'mcp-' + serverName, name: '@deepseek-ai/dsh-mcp-client', inject: ['credentials'],
      config: { ...entry.config, serverName, expandTemplates: true, failOnStartupError: true, startupTimeoutMs: 10_000 } })
  }
  const memory = plan.config?.memory
  if (memory?.ref) {
    requireValue(plan.purpose === 'work', 'capability_unavailable', '调试会话禁用正式记忆')
    const entry = resource(resources.memory, memory)
    const write = memory.options?.write === true
    requireValue(!write || entry.write?.length, 'capability_unavailable', '未授权写入记忆')
    addServer({ ref: entry.server }, [...entry.read, ...(write ? entry.write! : [])])
  }
  for (const choice of plan.config?.mcp ?? []) {
    requireValue(!Object.values(resources.memory ?? {}).some(entry => choice.ref === entry.server),
      'capability_unavailable', '记忆服务只能通过记忆资源绑定')
    addServer(choice)
  }
  return { tools, skills, sources, mcp }
}
