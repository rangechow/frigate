import { createServer, type Socket } from 'node:net'
import { once } from 'node:events'
import { randomBytes } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { Channel, Fault, type RecordValue, frames, frameText, limit, requireValue } from './protocol.js'

/** One private, authenticated, single-use socket between the trusted Cordis
 * plugin and this parent. Neither stdio stream is shared with tool processes. */
export async function bridge(channel: Channel, config: RecordValue) {
  const dir = mkdtempSync('/tmp/frigate-')
  const path = join(dir, 'ipc')
  const token = randomBytes(32).toString('hex')
  const mounted = Promise.withResolvers<RecordValue>()
  const verified = Promise.withResolvers<RecordValue>()
  const sockets = new Set<Socket>()
  const pending = new Map<string, (message: RecordValue) => void>()
  const disconnected = new AbortController()
  let peer: Socket | undefined
  let lost = false
  function invalidate() {
    lost = true
    disconnected.abort()
    mounted.resolve({ kind: 'lost' })
    verified.resolve({ kind: 'lost' })
    for (const finish of pending.values()) finish({ kind: 'lost' })
  }
  let drain: NodeJS.Timeout | undefined
  function cancel() {
    peer?.write('{"kind":"cancel"}\n')
    // Wait briefly for calls to settle. A lost reply is never a clean stop.
    if (pending.size && !drain) drain = setTimeout(invalidate, 5_000)
  }
  async function serve(socket: Socket) {
    for await (const message of frames(socket)) {
      if (socket !== peer) {
        if (peer || message.kind !== 'hello' || message.token !== token) return
        peer = socket
        socket.once('close', invalidate)
        socket.write(frameText({ kind: 'configuration', ...config }))
        if (channel.stop.signal.aborted) cancel()
        continue
      }
      if (message.kind === 'mounted') {
        mounted.resolve(message)
      } else if (message.kind === 'verified') {
        verified.resolve(message)
      } else if (message.kind === 'tool-result') {
        pending.get(String(message.call))?.(message)
      } else if (message.kind === 'approval') {
        requireValue(config.toolsOnly && typeof message.call === 'string' && pending.has(message.call))
        const frame = await channel.request('interaction', { kind: 'approval', payload: {
          tool_name: message.name, call_id: message.call, reason: message.reason, environment_ref: config.environmentRef
        } }, disconnected.signal)
        const allowed = frame.ok === true && (frame.result as RecordValue)?.outcome === 'allowed-once'
        if (!socket.destroyed) socket.write(frameText({ kind: 'reply', call: message.call, answer: { allowed } }))
      } else if (message.kind === 'action') {
        requireValue(!config.toolsOnly && typeof message.action === 'object' && message.action && typeof message.call === 'string')
        const answer = await channel.request('action', message.action as RecordValue)
        if (!socket.destroyed) socket.write(frameText({ kind: 'reply', call: message.call, answer }))
      }
    }
  }
  const server = createServer(socket => {
    sockets.add(socket)
    socket.on('error', () => {})
    serve(socket).catch(() => {}).finally(() => {
      socket.destroy()
      sockets.delete(socket)
    })
  })
  try {
    server.listen(path)
    await once(server, 'listening')
  } catch (error) {
    rmSync(dir, { recursive: true, force: true })
    throw error
  }
  channel.stop.signal.addEventListener('abort', cancel, { once: true })
  return {
    env: { DSH_FRIGATE_IPC: path, DSH_FRIGATE_IPC_TOKEN: token },
    async mounted() {
      const timeout = setTimeout(() => mounted.resolve({ kind: 'timeout' }), 12_000)
      try {
        const info = await mounted.promise
        requireValue(!lost && info.kind === 'mounted', 'capability_unavailable', 'DSH 未能加载 Frigate 插件')
        return info
      } finally { clearTimeout(timeout) }
    },
    async ready() {
      const timeout = setTimeout(() => verified.resolve({ kind: 'timeout' }), 12_000)
      try {
        const evidence = await verified.promise
        if (lost || evidence.kind !== 'verified') throw new Fault('capability_unavailable', 'Frigate 插件未返回实例证据')
        if (evidence.error === 'remote') throw new Fault('workspace_mismatch', '远程主机或目录核对失败')
        if (evidence.error) throw new Fault('capability_unavailable', '执行环境缺少所选工具或资源')
        return evidence
      } finally { clearTimeout(timeout) }
    },
    async call(name: string, args: RecordValue, call: string) {
      requireValue(config.toolsOnly && call && !pending.has(call))
      requireValue(peer && !lost && !peer.destroyed, 'capability_unavailable', '工具通道不可用')
      requireValue(!channel.stop.signal.aborted, 'cancelled', '已停止工具调用')
      // This private request carries file edits verbatim, not a log message.
      const line = JSON.stringify({ kind: 'tool-call', call, name, args })
      requireValue(Buffer.byteLength(line) < limit, 'frame_too_large', '工具输入超出大小限制')
      const { promise, resolve } = Promise.withResolvers<RecordValue>()
      pending.set(call, resolve)
      try {
        peer.write(line + '\n')
        return await promise
      } finally { pending.delete(call) }
    },
    close() {
      channel.stop.signal.removeEventListener('abort', cancel)
      clearTimeout(drain)
      invalidate()
      for (const socket of sockets) socket.destroy()
      server.close()
      rmSync(dir, { recursive: true, force: true })
    }
  }
}
