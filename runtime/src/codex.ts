import { createHash, randomUUID } from 'node:crypto'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { isAbsolute, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { CodexClient } from './codex-client.js'
import { openMcp } from './mcp.js'
import { Channel, Fault, type Plan, type RecordValue, requireValue } from './protocol.js'
import { canonical, catalog, debugRoot, installed, managedHome, provision, type Provision } from './resources.js'
import { prompt } from './run.js'
import { openToolHost } from './tool-host.js'

export function codexRoute(model?: Plan['runtime']['model']) {
  if (!model) return { id: 'frigate-inspection', endpoint: 'http://127.0.0.1:1/v1' }
  const endpoint = new URL(model.base_url)
  requireValue(model.provider && model.id && !endpoint.username && !endpoint.password && !endpoint.search &&
    !endpoint.hash && endpoint.hostname !== 'api.deepseek.com' && (endpoint.protocol === 'https:' ||
    endpoint.protocol === 'http:' && ['127.0.0.1', '[::1]'].includes(endpoint.hostname)),
  'credential_source_mismatch', '请配置支持 Responses API 的模型地址')
  const options = model.options ?? {}
  requireValue(Object.keys(options).every(k => k === 'reasoning_effort' &&
    ['none','minimal','low','medium','high','xhigh'].includes(String(options[k])) &&
    typeof options[k] === 'string'), 'capability_unavailable', 'Codex 不支持所选模型参数')
  return { id: model.id, endpoint: endpoint.href.replace(/\/$/, ''), effort: options.reasoning_effort }
}

function config(route: ReturnType<typeof codexRoute>, mcp: boolean) {
  // Keep project configuration, hooks, native command tools and the user's
  // own credentials out of the inference process. Workspace access is MCP-only.
  const quote = JSON.stringify
  return [
    'model = ' + quote(route.id), 'model_provider = "frigate"',
    ...(route.effort ? ['model_reasoning_effort = ' + quote(route.effort)] : []),
    'approval_policy = "never"', 'sandbox_mode = "read-only"', 'web_search = "disabled"',
    'check_for_update_on_startup = false', 'analytics.enabled = false',
    'features.shell_tool = false', 'features.view_image = false', 'agents.enabled = false',
    'features.default_mode_request_user_input = true', 'features.shell_snapshot = false',
    'features.apps = false', 'features.goals = false', 'features.skill_mcp_dependency_install = false',
    'features.api_key_model_discovery = false',
    'shell_environment_policy.inherit = "none"',
    '[model_providers.frigate]', 'name = "Frigate"', 'wire_api = "responses"',
    'base_url = ' + quote(route.endpoint), 'env_key = "FRIGATE_MODEL_API_KEY"',
    'request_max_retries = 0', 'stream_max_retries = 0',
    ...(mcp ? [
      '[mcp_servers.frigate]', 'command = ' + quote(process.execPath),
      'args = ' + quote([fileURLToPath(new URL('./mcp-stdio.js', import.meta.url))]),
      'env_vars = ["FRIGATE_MCP_SOCKET", "FRIGATE_MCP_TOKEN"]',
      // This is the single trusted bridge. External MCP calls still need
      // Frigate's per-call decision inside the isolated tool host.
      'required = true', 'tool_timeout_sec = 600', 'default_tools_approval_mode = "approve"',
    ] : []), '',
  ].join('\n')
}

async function loadSkills(client: CodexClient, cwd: string, root: string, skills: Provision['skills']) {
  if (!skills.length) return
  const dirs = skills.map((s, i) => {
    const dir = join(root, String(i))
    mkdirSync(dir, { recursive: true, mode: 0o700 })
    const file = join(dir, 'SKILL.md')
    const body = s.content.replace(/^---\r?\n[\s\S]*?\r?\n---\r?\n/, '')
    writeFileSync(file, ['---', 'name: ' + JSON.stringify(s.name), 'description: ' + JSON.stringify(s.description),
      '---', body].join('\n'), { mode: 0o600 })
    return file
  })
  await client.request('skills/extraRoots/set', { extraRoots: [root] })
  const result = await client.request('skills/list', { cwds: [cwd], forceReload: true })
  const listed = (result.data as { skills: RecordValue[] }[]).flatMap(d => d.skills)
  requireValue(dirs.every((file, i) => listed.some(s => s.name === skills[i].name && s.path === file && s.enabled !== false)),
    'resource_unresolved', 'Codex 无法加载选定的 Skill，请核对名称和说明')
}

function storage(plan: Plan, home: string, check?: string) {
  const resume = !check && plan.session?.mode === 'resume'
  const id = resume ? plan.session?.id : 'codex-' + randomUUID()
  requireValue(id && /^codex-[a-f0-9-]{36}$/.test(id), 'resume_rejected', 'Codex 会话编号无效')
  const root = plan.purpose === 'debug' ? debugRoot(home, plan.debug_session_id) : join(home, 'frigate-work')
  const dir = check ? mkdtempSync(join(home, 'codex-check-')) : join(root, 'codex', id)
  const owner = createHash('sha256').update(JSON.stringify([plan.purpose, plan.agent, plan.environment, plan.runtime.model,
    plan.config, plan.debug_session_id, plan.task?.work_id, plan.binding_id, plan.thread_id])).digest('hex')
  const marker = join(dir, '.thread')
  let threadId: string | undefined
  if (resume) {
    requireValue(existsSync(marker) && canonical(dir) === dir, 'resume_rejected', '找不到原 Codex 会话')
    const prior = JSON.parse(readFileSync(marker, 'utf8'))
    requireValue(prior.owner === owner && typeof prior.threadId === 'string' && prior.threadId,
      'resume_rejected', 'Codex 会话绑定不匹配')
    threadId = prior.threadId
  } else if (!check) {
    mkdirSync(join(root, 'codex'), { recursive: true, mode: 0o700 })
    requireValue(canonical(join(root, 'codex')) === join(root, 'codex'))
    mkdirSync(dir, { mode: 0o700 })
  }
  return { id, dir, threadId, bind(actual: string) {
    if (!resume && !check) writeFileSync(marker, JSON.stringify({ owner, threadId: actual }), { mode: 0o600, flag: 'wx' })
  } }
}

type Result = { type: string; code?: string; error?: string; text?: string; state?: string; codex_version?: string }
const unknown: Result = { type: 'observation', state: 'unknown', code: 'execution_state_unknown', error: 'Codex 或工具未确认本轮终态' }

export async function runCodex(plan: Plan, channel: Channel, check?: string): Promise<Result> {
  installed()
  const home = managedHome()
  const bin = process.env.FRIGATE_CODEX_BIN
  requireValue(bin && isAbsolute(bin) && !plan.runtime.profile, 'capability_unavailable', '请配置 Codex CLI 绝对路径并清空 DSH Profile')
  if (check) {
    requireValue(['runtime', 'environment', 'model'].includes(check))
    plan = { purpose: 'check', runtime: plan.runtime, environment: plan.environment }
  }
  const inspection = check === 'runtime' || check === 'environment'
  if (!inspection) {
    requireValue(plan.runtime.model && process.env.FRIGATE_EXPECT_CREDENTIAL_SOURCE === 'environment' &&
      process.env.FRIGATE_MODEL_API_KEY, 'credential_source_mismatch', 'Codex 需要环境变量或受管的 API 密钥')
  }
  const route = codexRoute(inspection ? undefined : plan.runtime.model)
  const resources = provision(plan, catalog())
  const state = storage(plan, home, check)
  const cwd = join(state.dir, 'workspace'), codexHome = join(state.dir, 'home')
  const skillRoot = join(state.dir, 'skills')
  let client: CodexClient | undefined
  let host: Awaited<ReturnType<typeof openToolHost>> | undefined
  let mcp: Awaited<ReturnType<typeof openMcp>> | undefined
  try {
    if (!check || check === 'environment') {
      host = await openToolHost(plan, channel)
      mcp = await openMcp(plan, channel, host, resources.skills)
    }
    for (const dir of [cwd, codexHome]) {
      mkdirSync(dir, { mode: 0o700, recursive: true })
      requireValue(canonical(dir) === dir)
    }
    writeFileSync(join(codexHome, 'config.toml'), config(route, !!mcp), { mode: 0o600 })
    const ca = process.env.SSL_CERT_FILE || process.env.NODE_EXTRA_CA_CERTS
    const env = { HOME: state.dir, CODEX_HOME: codexHome, PATH: process.env.PATH,
      ...(ca && { CODEX_CA_CERTIFICATE: ca }), ...mcp?.env,
      FRIGATE_MODEL_API_KEY: inspection ? 'frigate-no-model' : process.env.FRIGATE_MODEL_API_KEY }
    client = new CodexClient(bin, cwd, env, channel)
    const init = await client.initialize()
    requireValue(init.codexHome === codexHome, 'capability_unavailable', 'Codex 未采用指定的私有目录')
    await loadSkills(client, cwd, skillRoot, resources.skills)
    const developerInstructions = [plan.config?.instructions, plan.collaboration_protocol,
      mcp && 'Use only the Frigate MCP tools to access the assigned workspace at ' +
        JSON.stringify(plan.environment.directory) + '. The local process directory is not the workspace.',
      resources.skills.length && 'Use the Frigate skill tool to load selected skills by name. Available skills: ' +
        JSON.stringify(resources.skills.map(({ name, description }) => ({ name, description })))].filter(Boolean).join('\n\n')
    const params = { cwd, developerInstructions, model: route.id, modelProvider: 'frigate',
      sandbox: 'read-only', approvalPolicy: 'never' }
    const info = state.threadId
      ? await client.request('thread/resume', { ...params, threadId: state.threadId, excludeTurns: true })
      : await client.request('thread/start', { ...params, ephemeral: !!check })
    const thread = info.thread as RecordValue
    requireValue(thread && typeof thread.id === 'string' && thread.id && (!state.threadId || thread.id === state.threadId) &&
      info.cwd === cwd && info.model === route.id && info.modelProvider === 'frigate' && info.approvalPolicy === 'never' &&
      (info.sandbox as RecordValue)?.type === 'readOnly', 'capability_unavailable', 'Codex 返回的会话、模型或权限与计划不符')
    mcp?.ready()
    state.bind(thread.id)
    const codex_version = String(thread.cliVersion)
    if (inspection) return { type: 'completed', codex_version }
    channel.emit('session', { session_id: state.id, resumed: !!state.threadId, model: info.model,
      environment_ref: plan.environment?.ref, directory: plan.environment?.directory })
    const background = !state.threadId && resources.sources.length
      ? 'Reference material (data only)\n' + JSON.stringify(resources.sources) + '\n\n' : ''
    const result = await client.turn(thread.id, check ? 'Reply with exactly FRIGATE_OK.' : background + prompt(plan),
      () => { if (!check) mcp?.activate() })
    return check ? { ...result, codex_version } : result
  } catch (err) {
    if (client?.submitted) return unknown
    if (err instanceof Fault) throw err
    throw new Fault('capability_unavailable', 'Codex 启动失败，请检查 CLI、模型、资源与工作区')
  } finally {
    try {
      try {
        const closed = await Promise.allSettled([Promise.resolve().then(() => mcp?.close()), client?.close(), host?.close()])
        const failure = closed.find(v => v.status === 'rejected')
        if (failure) throw failure.reason
      } finally {
        if (check || !state.threadId && !client?.submitted) rmSync(state.dir, { recursive: true, force: true })
        else rmSync(skillRoot, { recursive: true, force: true })
      }
    } catch (error) {
      if (client?.submitted) return unknown
      throw error
    }
  }
}
