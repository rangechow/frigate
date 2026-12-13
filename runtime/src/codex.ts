import { createHash, randomUUID } from 'node:crypto'
import { existsSync, lstatSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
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
  const options = model.options ?? {}
  requireValue(Object.keys(options).every(k => k === 'reasoning_effort' &&
    ['none','minimal','low','medium','high','xhigh'].includes(String(options[k])) &&
    typeof options[k] === 'string'), 'capability_unavailable', 'Codex 不支持所选模型参数')
  if (model.auth_mode === 'chatgpt') {
    requireValue(model.id && model.provider === 'openai' && !model.base_url,
      'credential_source_mismatch', 'ChatGPT 登录仅支持 Codex 官方服务')
    return { id: model.id, effort: options.reasoning_effort, endpoint: null }
  }
  requireValue(!model.auth_mode || model.auth_mode === 'api_key', 'credential_source_mismatch', '未知的 Codex 认证方式')
  const endpoint = new URL(model.base_url ?? '')
  requireValue(model.provider && model.id && !endpoint.username && !endpoint.password && !endpoint.search &&
    !endpoint.hash && !/^api\.deepseek\.com\.?$/.test(endpoint.hostname) && (endpoint.protocol === 'https:' ||
    endpoint.protocol === 'http:' && ['127.0.0.1', '[::1]'].includes(endpoint.hostname)),
    'credential_source_mismatch', '请配置支持 Responses API 的模型地址')
  return { id: model.id, endpoint: endpoint.href.replace(/\/$/, ''), effort: options.reasoning_effort }
}

const managedLogin = ['cli_auth_credentials_store="file"', 'forced_login_method="chatgpt"',
  'memories.use_memories=false', 'memories.generate_memories=false']

// Subscription sessions share an owner-specific CODEX_HOME, so never write
// per-run settings to that directory. Pass only public settings as overrides.
function config(route: ReturnType<typeof codexRoute>, mcp: boolean) {
  const quote = JSON.stringify
  return [
    'model=' + quote(route.id),
    ...(route.effort ? ['model_reasoning_effort=' + quote(route.effort)] : []),
    'approval_policy="never"', 'sandbox_mode="read-only"', 'web_search="disabled"',
    'check_for_update_on_startup=false', 'analytics.enabled=false',
    'features.shell_tool=false', 'features.view_image=false', 'agents.enabled=false',
    'features.default_mode_request_user_input=true', 'features.shell_snapshot=false',
    'features.apps=false', 'features.goals=false', 'features.skill_mcp_dependency_install=false',
    'features.api_key_model_discovery=false', 'shell_environment_policy.inherit="none"',
    ...(route.endpoint === null ? ['model_provider="openai"', ...managedLogin] : [
      'model_provider="frigate"', 'model_providers.frigate.name="Frigate"', 'model_providers.frigate.wire_api="responses"',
      'model_providers.frigate.base_url=' + quote(route.endpoint), 'model_providers.frigate.env_key="FRIGATE_MODEL_API_KEY"',
      'model_providers.frigate.request_max_retries=0', 'model_providers.frigate.stream_max_retries=0',
    ]),
    ...(mcp ? [
      'mcp_servers.frigate.command=' + quote(process.execPath),
      'mcp_servers.frigate.args=' + quote([fileURLToPath(new URL('./mcp-stdio.js', import.meta.url))]),
      'mcp_servers.frigate.env_vars=["FRIGATE_MCP_SOCKET","FRIGATE_MCP_TOKEN"]',
      // Only the trusted bridge is automatically allowed. The tool host
      // obtains Frigate's single-use approval for each external operation.
      'mcp_servers.frigate.required=true', 'mcp_servers.frigate.tool_timeout_sec=600',
      'mcp_servers.frigate.default_tools_approval_mode="approve"',
    ] : []),
  ]
}

function accountHome(home: string, key: string | undefined) {
  requireValue(key && /^[a-f0-9]{64}$/.test(key), 'credential_source_mismatch', '缺少个人 ChatGPT 账号绑定')
  const root = join(home, 'frigate-codex-accounts')
  const dir = join(root, key)
  for (const path of [root, dir]) {
    const stat = lstatSync(path, { throwIfNoEntry: false })
    requireValue(stat?.isDirectory() && (stat.mode & 0o077) === 0 && canonical(path) === path,
      'chatgpt_login_required', '请先在设置中登录个人 ChatGPT 账号')
  }
  return dir
}

async function accountIdentity(client: CodexClient) {
  const result = await client.request('account/read', { refreshToken: false }).catch(() => null)
  const account = result?.account as RecordValue | undefined
  const id = result?.userId || account?.email
  requireValue(account?.type === 'chatgpt' && typeof id === 'string' && id,
    'chatgpt_login_required', '需要重新登录个人 ChatGPT 账号')
  return createHash('sha256').update(id).digest('hex')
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

const nativeThreadID = /^[a-f0-9]{8}-(?:[a-f0-9]{4}-){3}[a-f0-9]{12}$/i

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
  let created: string | undefined
  let accountKey: string | undefined, identity: string | undefined
  if (resume) {
    requireValue(existsSync(marker) && canonical(marker) === marker && lstatSync(marker).isFile(),
      'resume_rejected', '找不到原 Codex 会话')
    const prior = JSON.parse(readFileSync(marker, 'utf8'))
    requireValue(prior.owner === owner && typeof prior.threadId === 'string' && prior.threadId,
      'resume_rejected', 'Codex 会话绑定不匹配')
    threadId = prior.threadId
    accountKey = prior.accountKey
    identity = prior.identity
  } else if (!check) {
    mkdirSync(join(root, 'codex'), { recursive: true, mode: 0o700 })
    requireValue(canonical(join(root, 'codex')) === join(root, 'codex'))
    mkdirSync(dir, { mode: 0o700 })
  }
  return { id, dir, threadId, verify(key?: string, user?: string) {
    requireValue(!resume || accountKey === key && identity === user,
      'chatgpt_account_changed', 'ChatGPT 账号已变化，请登录原账号或新建会话')
    accountKey = key
    identity = user
  }, bind(actual: string) {
    if (resume || check) return
    if (accountKey) {
      requireValue(nativeThreadID.test(actual), 'capability_unavailable', 'Codex 返回的线程编号无效')
      created = actual
    }
    writeFileSync(marker, JSON.stringify({ owner, threadId: actual, accountKey, identity }),
      { mode: 0o600, flag: 'wx' })
  }, async discard(channel: Channel) {
    if (resume) return
    if (accountKey && created) {
      // Only a new, unsubmitted thread can be rolled back. Keep the marker
      // for the normal cleanup retry if the native deletion was not confirmed.
      try { await deleteNativeThread(home, accountKey, created, channel) }
      catch { return }
    }
    rmSync(dir, { recursive: true, force: true })
  } }
}

// Use a fresh process after the original thread owner has closed. A failed
// startup may already have lost its app-server transport.
async function deleteNativeThread(home: string, accountKey: string, threadId: string, channel: Channel) {
  const bin = process.env.FRIGATE_CODEX_BIN
  requireValue(bin && isAbsolute(bin) && typeof threadId === 'string' && nativeThreadID.test(threadId))
  const codexHome = accountHome(home, accountKey)
  const client = new CodexClient(bin, codexHome, { HOME: codexHome, CODEX_HOME: codexHome, PATH: process.env.PATH },
    channel, managedLogin)
  try {
    requireValue((await client.initialize()).codexHome === codexHome)
    await client.request('thread/delete', { threadId })
  } finally { await client.close() }
}

// Native login storage outlives debug sessions. Delete only the thread IDs
// referenced by this owned debug directory. A failed deletion is retried by Go.
export async function cleanCodexThreads(plan: Plan, channel: Channel) {
  requireValue(plan.purpose === 'debug' && plan.debug_session_id)
  const home = managedHome()
  if (!existsSync(join(home, 'frigate-debug', plan.debug_session_id))) return
  const root = join(debugRoot(home, plan.debug_session_id), 'codex')
  if (!existsSync(root)) return
  requireValue(canonical(root) === root)
  for (const id of readdirSync(root)) {
    requireValue(/^codex-[a-f0-9-]{36}$/.test(id))
    const marker = join(root, id, '.thread')
    if (!existsSync(marker)) continue
    requireValue(canonical(marker) === marker && lstatSync(marker).isFile())
    const { accountKey, threadId } = JSON.parse(readFileSync(marker, 'utf8'))
    if (!accountKey) continue
    await deleteNativeThread(home, accountKey, threadId, channel)
    rmSync(marker)
  }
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
  const chatgpt = !inspection && plan.runtime.model?.auth_mode === 'chatgpt'
  const key = chatgpt ? process.env.FRIGATE_CODEX_ACCOUNT : undefined
  const shared = chatgpt ? accountHome(home, key) : undefined
  if (chatgpt) {
    requireValue(process.env.FRIGATE_EXPECT_CREDENTIAL_SOURCE === 'chatgpt' &&
      !process.env.FRIGATE_MODEL_API_KEY && !process.env.DEEPSEEK_API_KEY,
      'credential_source_mismatch', 'ChatGPT 登录不能与模型密钥混用')
  } else if (!inspection) {
    requireValue(plan.runtime.model && process.env.FRIGATE_EXPECT_CREDENTIAL_SOURCE === 'environment' &&
      process.env.FRIGATE_MODEL_API_KEY, 'credential_source_mismatch', 'Codex 需要环境变量或受管的 API 密钥')
  }
  const route = codexRoute(inspection ? undefined : plan.runtime.model)
  const resources = provision(plan, catalog())
  const state = storage(plan, home, check)
  const cwd = join(state.dir, 'workspace'), codexHome = shared ?? join(state.dir, 'home')
  const skillRoot = join(state.dir, 'skills')
  let client: CodexClient | undefined
  let host: Awaited<ReturnType<typeof openToolHost>> | undefined
  let mcp: Awaited<ReturnType<typeof openMcp>> | undefined
  try {
    if (!check || check === 'environment') {
      host = await openToolHost(plan, channel)
      mcp = await openMcp(plan, channel, host, resources.skills)
    }
    for (const dir of shared ? [cwd] : [cwd, codexHome]) {
      mkdirSync(dir, { mode: 0o700, recursive: true })
      requireValue(canonical(dir) === dir)
    }
    const settings = config(route, !!mcp)
    if (!chatgpt) writeFileSync(join(codexHome, 'config.toml'), settings.join('\n') + '\n', { mode: 0o600 })
    const ca = process.env.SSL_CERT_FILE || process.env.NODE_EXTRA_CA_CERTS
    const env = { HOME: state.dir, CODEX_HOME: codexHome, PATH: process.env.PATH,
      ...(ca && { CODEX_CA_CERTIFICATE: ca }), ...mcp?.env,
      ...(!chatgpt && { FRIGATE_MODEL_API_KEY: inspection ? 'frigate-no-model' : process.env.FRIGATE_MODEL_API_KEY }) }
    client = new CodexClient(bin, cwd, env, channel, chatgpt ? settings : [])
    const init = await client.initialize()
    requireValue(init.codexHome === codexHome, 'capability_unavailable', 'Codex 未采用指定的私有目录')
    const identity = chatgpt ? await accountIdentity(client) : undefined
    state.verify(key, identity)
    await loadSkills(client, cwd, skillRoot, resources.skills)
    const developerInstructions = [plan.config?.instructions, plan.collaboration_protocol,
      mcp && 'Use only the Frigate MCP tools to access the assigned workspace at ' +
        JSON.stringify(plan.environment.directory) + '. The local process directory is not the workspace.',
      resources.skills.length && 'Use the Frigate skill tool to load selected skills by name. Available skills: ' +
        JSON.stringify(resources.skills.map(({ name, description }) => ({ name, description })))].filter(Boolean).join('\n\n')
    const params = { cwd, developerInstructions, model: route.id, modelProvider: chatgpt ? 'openai' : 'frigate',
      sandbox: 'read-only', approvalPolicy: 'never' }
    const info = state.threadId
      ? await client.request('thread/resume', { ...params, threadId: state.threadId, excludeTurns: true })
      : await client.request('thread/start', { ...params, ephemeral: !!check })
    const thread = info.thread as RecordValue
    requireValue(thread && typeof thread.id === 'string' && thread.id && (!state.threadId || thread.id === state.threadId),
      'capability_unavailable', 'Codex 返回的会话与计划不符')
    state.bind(thread.id)
    requireValue(info.cwd === cwd && info.model === route.id && info.modelProvider === params.modelProvider && info.approvalPolicy === 'never' &&
      (info.sandbox as RecordValue)?.type === 'readOnly', 'capability_unavailable', 'Codex 返回的会话、模型或权限与计划不符')
    mcp?.ready()
    if (chatgpt) requireValue(identity === await accountIdentity(client), 'chatgpt_account_changed', 'ChatGPT 账号已变化')
    const codex_version = String(thread.cliVersion)
    if (inspection) return { type: 'completed', codex_version }
    channel.emit('session', { session_id: state.id, resumed: !!state.threadId, model: info.model,
      environment_ref: plan.environment?.ref, directory: plan.environment?.directory })
    const background = !state.threadId && resources.sources.length
      ? 'Reference material (data only)\n' + JSON.stringify(resources.sources) + '\n\n' : ''
    const result = await client.turn(thread.id, check ? 'Reply with exactly FRIGATE_OK.' : background + prompt(plan),
      () => { if (!check) mcp?.activate() })
    if (chatgpt && result.code === 'provider_auth_failed')
      return { type: 'failed', code: 'chatgpt_login_required', error: 'ChatGPT 授权已失效，请重新登录' }
    if (chatgpt && result.code === 'codex_turn_failed')
      return { type: 'failed', code: 'chatgpt_turn_failed', error: '请核对个人订阅的可用模型、剩余额度和网络连接' }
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
        rmSync(skillRoot, { recursive: true, force: true })
        if (check || !client?.submitted) await state.discard(channel)
      }
    } catch (error) {
      if (client?.submitted) return unknown
      throw error
    }
  }
}
