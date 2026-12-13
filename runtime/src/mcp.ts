import { randomBytes, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Socket } from 'node:net'
import { join } from 'node:path'
import { type Plan, type RecordValue, Channel, Fault, frames, frameText, requireValue, versions } from './protocol.js'
import type { Provision } from './resources.js'
import type { openToolHost } from './tool-host.js'
import { platformActions } from './tools.js'

type Host = Awaited<ReturnType<typeof openToolHost>>
type Definition = Host['tools'][number]
const content = (text: string, isError = false) => ({ content: [{ type: 'text', text }], isError })

// One private stdio MCP endpoint per Run. Downstream services never receive
// the capability to perform platform actions or the model's credentials.
export async function openMcp(plan: Plan, channel: Channel, host: Host, skills: Provision['skills']) {
  const actions = plan.purpose === 'work' ? platformActions(!!(plan.leader || plan.agent?.leader)) : []
  const definitions: Definition[] = [
    ...host.tools,
    ...actions.map(({ name, description, inputSchema }) => ({ name, description, inputSchema })),
  ]
  if (skills.length) definitions.push({
    name: 'skill', description: 'Load the full instructions for a selected skill by name.',
    inputSchema: { type: 'object', properties: { name: { type: 'string', enum: skills.map(s => s.name) } }, required: ['name'] },
  })
  const allow = new Set(definitions.map(d => d.name))
  requireValue(allow.size === definitions.length, 'capability_unavailable', '工具名称冲突')
  const dir = mkdtempSync('/tmp/frigate-mcp-')
  const path = join(dir, 'ipc')
  const token = randomBytes(32).toString('hex')
  const sockets = new Set<Socket>()
  let peer: Socket | undefined
  let listed = false, active = false, uncertain = false
  const pending = new Set<string | number>()
  function lost() {
    uncertain = true
    channel.stop.abort()
  }
  async function invoke(name: string, args: RecordValue, id: string | number) {
    if (!active || uncertain || channel.stop.signal.aborted || !allow.has(name)) return content('Tool unavailable', true)
    const call = 'mcp-' + randomUUID()
    const start = Date.now()
    const event = (phase: string) => channel.emit('tool', { text: name,
      tool: { name, call_id: call, phase, duration_ms: Date.now() - start } })
    event('started')
    try {
      const action = actions.find(t => t.name === name)
      let result
      if (action) {
        const payload = action.action(args, JSON.stringify([plan.execution_instance, id]))
        const answer = await channel.request('action', payload)
        // A timeout is not proof that the underlying operation was rejected.
        if (answer.type !== 'action_result') lost()
        result = content(JSON.stringify(answer), !answer.ok)
      } else if (name === 'skill') {
        const skill = skills.find(s => s.name === args.name)
        result = skill ? content(skill.content) : content('Unknown skill', true)
      } else {
        result = await host.call(name, args, call)
      }
      event(result.isError ? 'failed' : 'completed')
      return result
    } catch (e) {
      if (e instanceof Fault && e.code === 'execution_state_unknown') lost()
      event('failed')
      return content('Tool call failed', true)
    }
  }

  async function serve(socket: Socket) {
    let initialized = false
    let queue = Promise.resolve()
    for await (const request of frames(socket)) {
      if (peer !== socket) {
        if (peer || request.token !== token) return
        peer = socket
        continue
      }
      const { method, id } = request
      const params = request.params as RecordValue
      if (method === 'notifications/cancelled' && pending.has(params.requestId as string | number)) lost()
      if (id === undefined) continue
      requireValue(typeof id === 'string' || typeof id === 'number')
      let result
      if (method === 'initialize' && !initialized) {
        initialized = true
        result = { protocolVersion: params.protocolVersion, capabilities: { tools: {} },
          serverInfo: { name: 'frigate', version: versions.runtime_version } }
      } else if (initialized && method === 'tools/list') {
        listed = true
        result = { tools: definitions }
      } else if (initialized && method === 'tools/call') {
        const args = params.arguments ?? {}
        requireValue(typeof args === 'object' && !Array.isArray(args) && !pending.has(id) && pending.size < 32)
        // Continue reading cancellation notifications while the call waits
        // for a human decision. Serialize side effects in receipt order.
        pending.add(id)
        queue = queue.then(async () => {
          const reply = await invoke(String(params.name), args as RecordValue, id)
          socket.write(frameText({ jsonrpc: '2.0', id, result: reply }))
        }).catch(lost).finally(() => { pending.delete(id) })
        continue
      } else if (method === 'ping') result = {}
      const reply = result ? { result } : { error: { code: -32601, message: 'Method not found' } }
      socket.write(frameText({ jsonrpc: '2.0', id, ...reply }))
    }
  }

  const server = createServer(socket => {
    sockets.add(socket)
    socket.on('error', () => {})
    void serve(socket).catch(() => {}).finally(() => {
      if (socket === peer && active && pending.size) lost()
      sockets.delete(socket)
      socket.destroy()
    })
  })
  const close = () => {
    active = false
    for (const socket of sockets) socket.destroy()
    server.close()
    rmSync(dir, { recursive: true, force: true })
    requireValue(!uncertain && !pending.size, 'execution_state_unknown', '工具执行结果待确认')
  }
  try {
    server.listen(path)
    await once(server, 'listening')
    return {
      env: { FRIGATE_MCP_SOCKET: path, FRIGATE_MCP_TOKEN: token },
      ready() { requireValue(listed && peer && !peer.destroyed, 'capability_unavailable', 'Codex 未完成 Frigate MCP 工具发现') },
      activate() { active = true },
      close,
    }
  } catch (e) { close(); throw e }
}
