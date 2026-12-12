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
  key: string; directory: string; remote: boolean
}

function fileAllowed(root: string, file: unknown, local: boolean) {
  if (typeof file !== 'string' || !file || file.includes('\0')) return false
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
  const pending = new Map<string, (result: string) => void>()
  let cancelled = false
  let cancelAgent = () => {}
  const cancel = () => { cancelled = true; cancelAgent() }
  ctx.effect(() => () => { socket.destroy() })
  async function receive() {
    for await (const reply of stream) {
      if (reply.kind === 'cancel') cancel()
      if (reply.kind === 'reply') pending.get(String(reply.call))?.(JSON.stringify(reply.answer))
    }
  }
  void receive().catch(() => {}).finally(() => {
    cancel()
    for (const finish of pending.values()) finish('{"ok":false,"error":"Frigate channel closed"}')
  })
  const allows = new Set(options.tools)
  if (options.work) {
    const tools = platformTools(options.leader, async (call, action) => {
      requireValue(!cancelled && !pending.has(call))
      const { resolve, promise } = Promise.withResolvers<string>()
      pending.set(call, resolve)
      try {
        socket.write(frameText({ kind: 'action', call, action }))
        return await promise
      } finally { pending.delete(call) }
    })
    for (const tool of tools) {
      allows.add(tool.name)
      ctx.tools.register(tool)
    }
  }
  for (const skill of options.skills) ctx.skills.register({ ...skill, source: 'runtime' })
  ctx.tools.guard(exec => {
    if (cancelled || !allows.has(exec.name) || exec.agent?.id !== options.session) return 'Not authorized by the Frigate run'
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
    if (decision.kind === 'allow' && (exec.name === 'rw_exec' || exec.name.startsWith('mcp__'))) {
      return { kind: 'ask', reason: 'Agent requests ' + exec.name + ' on ' + options.directory }
    }
    return decision
  })
  ctx.on('agent/created', async ({ agent }) => {
    if (agent.id !== options.session) throw new Error('Unexpected Session')
    cancelAgent = () => agent.cancel({ kind: 'user' })
    const send = (result: RecordValue) => socket.write(frameText({ kind: 'verified', ...result }))
    try {
      agent.ctx.tools.restrict({ allow: [...allows] })
      const selection = agent.model.current()
      requireValue(selection)
      if (options.remote) {
        const signal = AbortSignal.timeout(12_000)
        const toolSet = await ctx.tools.resolve({ agent, signal, modelSelection: selection })
        try {
          const probe = await ctx.tools.execute({ agent, signal, toolSet,
            calls: [{ type: 'tool-call', id: ToolCallId('frigate-probe'), name: 'rw_stat', arguments: JSON.stringify({ path: options.directory }) }] })
          const result = probe.results[0]?.result
          if (!result || result.isError || !result.content.some(block => block.type === 'text' && block.text.includes('type: directory'))) {
            send({ error: 'remote' })
            return
          }
        } finally { toolSet.dispose() }
      }
      send({ source: await source(), session: agent.id, provider: selection.provider, model: selection.model })
    } catch {
      send({ error: 'capability' })
      throw new Error('Cannot verify Frigate tool scope')
    }
  })
}
