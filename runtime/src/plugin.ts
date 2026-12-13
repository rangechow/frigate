// Loaded by DSH's Cordis host, never by the Frigate web client.
import { createConnection } from 'node:net'
import { once } from 'node:events'
import { lstatSync } from 'node:fs'
import { dirname, resolve, relative, sep } from 'node:path'
import type { Context } from '@deepseek-ai/cordis'
import { credentialRef } from '@deepseek-ai/dsh-credentials'
import { ToolCallId } from '@deepseek-ai/dsh-llm'
import type {} from '@deepseek-ai/dsh-agent'
import type {} from '@deepseek-ai/dsh-skill'
import { platformTools } from './tools.js'
import { frames, frameText, type RecordValue, requireValue } from './protocol.js'
import type { Provision } from './resources.js'

export const name = 'frigate'
export const inject = ['credentials', 'tools', 'skills']
type PluginOptions = {
  session: string; work: boolean; leader: boolean; tools: string[]; skills: Provision['skills']
  key: string; directory: string; remote: boolean; toolsOnly: boolean
}

function fileAllowed(root: string, file: unknown, local: boolean) {
  if (typeof file !== 'string' || !file || file.includes('\0')) return false
  // Check the same spelling the backend resolves. Local DSH expands a home
  // prefix, while dsh-remote trims spaces and interprets Windows separators.
  if (local && (file === '~' || file.startsWith('~/'))) return false
  if (!local && (file.trim() !== file || file.includes('\\') || /^[A-Za-z]:\//.test(file))) return false
  let child = resolve(root, file)
  const rel = relative(root, child)
  if (rel.startsWith('..' + sep) || rel === '..' || rel.startsWith(sep) || file.split(sep).includes('..')) return false
  if (!local) return true
  while (child !== root) {
    const stat = lstatSync(child, { throwIfNoEntry: false })
    if (stat?.isSymbolicLink() || (stat?.isFile() && stat.nlink > 1)) return false
    child = dirname(child)
  }
  return true
}

export async function apply(ctx: Context) {
  const { DSH_FRIGATE_IPC: path, DSH_FRIGATE_IPC_TOKEN: token } = process.env
  delete process.env.DSH_FRIGATE_IPC
  delete process.env.DSH_FRIGATE_IPC_TOKEN
  requireValue(path && token)
  const socket = createConnection(path)
  await once(socket, 'connect')
  socket.write(JSON.stringify({ kind: 'hello', token }) + '\n')
  const stream = frames(socket)
  const first = await stream.next()
  requireValue(first.value?.kind === 'configuration')
  const options = first.value as PluginOptions
  const source = async () => options.key ? (await ctx.credentials.describe(credentialRef(options.key))).source : ''
  socket.write(frameText({ kind: 'mounted', source: await source() }))
  const pending = new Map<string, (result: RecordValue) => void>()
  const stop = new AbortController()
  let invoke: ((message: RecordValue) => Promise<void>) | undefined
  let cancelled = false
  let cancelAgent = () => {}
  const cancel = () => { cancelled = true; stop.abort(); cancelAgent() }
  ctx.effect(() => () => { socket.destroy() })
  async function receive() {
    for await (const reply of stream) {
      if (reply.kind === 'cancel') cancel()
      if (reply.kind === 'reply') pending.get(String(reply.call))?.(reply.answer as RecordValue)
      if (reply.kind === 'tool-call') {
        requireValue(invoke && options.toolsOnly)
        // Keep receiving cancellation while an approval or tool is pending.
        void invoke(reply).catch(() => socket.destroy())
      }
    }
  }
  void receive().catch(() => {}).finally(() => {
    cancel()
    for (const finish of pending.values()) finish({ ok: false, error: 'Frigate channel closed' })
  })
  async function request(call: string, data: RecordValue) {
    requireValue(!cancelled && !pending.has(call))
    const { resolve, promise } = Promise.withResolvers<RecordValue>()
    pending.set(call, resolve)
    try {
      socket.write(frameText({ ...data, call }))
      return await promise
    } finally { pending.delete(call) }
  }
  const allows = new Set(options.tools)
  if (options.work) {
    const tools = platformTools(options.leader, async (call, action) =>
      JSON.stringify(await request(call, { kind: 'action', action })))
    for (const tool of tools) {
      allows.add(tool.name)
      ctx.tools.register(tool)
    }
  }
  for (const skill of options.skills) ctx.skills.register({ ...skill, source: 'runtime' })
  const needsApproval = (name: string) => name === 'rw_exec' || name.startsWith('mcp__')
  const approved = new Set<string>()
  ctx.tools.guard(exec => {
    if (cancelled || !allows.has(exec.name) || exec.agent?.id !== options.session) return 'Not authorized by the Frigate run'
    if (options.toolsOnly && needsApproval(exec.name) && !approved.delete(exec.callId)) return 'Missing one-time approval'
    const args = exec.arguments as RecordValue
    if (args?.sandbox_permissions || args?.run_in_background) return 'Permission changes and background execution are disabled'
    if (exec.name === 'rw_exec' && args.promoteOnTimeout !== false) return 'Set promoteOnTimeout=false for foreground execution'
    if (exec.name.startsWith('rw_')) {
      for (const key of ['path','file_path','cwd']) {
        if (args?.[key] !== undefined && !fileAllowed(options.directory, args[key], false)) return 'Outside remote workspace'
      }
    }
    if (['read','write','edit'].includes(exec.name) && !fileAllowed(options.directory, args?.file_path, true))
      return 'Outside local workspace'
  })
  ctx.on('tools/pre-execute', async (exec, next) => {
    const decision = await next()
    if (decision.kind === 'cancel' || decision.kind === 'deny' || !needsApproval(exec.name)) return decision
    const reason = 'Agent requests ' + exec.name + ' on ' + options.directory
    if (!options.toolsOnly) return decision.kind === 'ask' ? decision : { kind: 'ask', reason }
    // DSH approval/request requires an open model turn. This session never
    // prompts a model, so use the same Frigate approval channel directly.
    const reply = await request(exec.callId, { kind: 'approval', name: exec.name, reason })
    if (reply.allowed !== true || cancelled) return { kind: 'deny', reason: 'Approval denied' }
    approved.add(exec.callId)
    return { kind: 'allow' }
  })
  // A denial before dispatch is a known result. After dispatch a remote
  // command must supply terminal evidence, even when the tool returns an error.
  const dispatched = new Set<string>()
  if (options.toolsOnly) ctx.on('tools/execute', async (exec, next) => {
    if (needsApproval(exec.name)) dispatched.add(exec.callId)
    return next()
  })
  ctx.on('agent/created', async ({ agent }) => {
    if (agent.id !== options.session) throw new Error('Unexpected Session')
    cancelAgent = () => agent.cancel({ kind: 'user' })
    const send = (result: RecordValue) => socket.write(frameText({ kind: 'verified', ...result }))
    try {
      agent.ctx.tools.restrict({ allow: [...allows] })
      const selection = agent.model.current()
      requireValue(selection)
      let tools
      if (options.remote || options.toolsOnly) {
        const signal = AbortSignal.timeout(12_000)
        const toolSet = await ctx.tools.resolve({ agent, signal, modelSelection: selection })
        try {
          if (options.remote) {
            const probe = await ctx.tools.execute({ agent, signal, toolSet,
              calls: [{ type: 'tool-call', id: ToolCallId('frigate-probe'), name: 'rw_stat', arguments: JSON.stringify({ path: options.directory }) }] })
            const result = probe.results[0]?.result
            if (!result || result.isError || !result.content.some(block => block.type === 'text' && block.text.includes('type: directory'))) {
              send({ error: 'remote' })
              return
            }
          }
          if (options.toolsOnly) {
            tools = ctx.tools.schemas(agent, toolSet).filter(tool => allows.has(tool.name))
              .map(({ name, description, parameters }) => ({ name, description, inputSchema: parameters }))
            requireValue(tools.length === allows.size)
          }
        } finally { toolSet.dispose() }
      }
      if (options.toolsOnly) invoke = async ({ name, call, args }) => {
        requireValue(typeof name === 'string' && allows.has(name) && typeof call === 'string')
        const signal = stop.signal
        const toolSet = await ctx.tools.resolve({ agent, signal, modelSelection: selection })
        try {
          const batch = await ctx.tools.execute({ agent, signal, toolSet, calls: [
            { type: 'tool-call', id: ToolCallId(call), name, arguments: JSON.stringify(args) }
          ] })
          const reply = batch.results[0]
          requireValue(reply?.callId === call)
          const { content, isError, meta } = reply.result
          const proof = meta as RecordValue | undefined
          const unknown = dispatched.has(call) && (name === 'rw_exec'
            ? isError || proof?.kind !== 'dsh-remote.exec' || !['completed', 'failed'].includes(String(proof.status))
            : isError && signal.aborted)
          const text = content.filter(block => block.type === 'text').map(({ text }) => ({ type: 'text', text }))
          socket.write(frameText({ kind: 'tool-result', call, unknown, content: text, isError }))
        } finally {
          approved.delete(call)
          dispatched.delete(call)
          toolSet.dispose()
        }
      }
      send({ source: await source(), session: agent.id, provider: selection.provider, model: selection.model, tools })
    } catch {
      send({ error: 'capability' })
      throw new Error('Cannot verify Frigate tool scope')
    }
  })
}
