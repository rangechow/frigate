import { createServer, type Socket } from 'node:net'
import { once } from 'node:events'
import { randomBytes } from 'node:crypto'
import { mkdtempSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import { Channel, Fault, type RecordValue, frames, frameText, requireValue } from './protocol.js'

/** One private, authenticated, single-use socket between the trusted Cordis
 * plugin and this parent. Neither stdio stream is shared with tool processes. */
export async function bridge(channel: Channel, config: RecordValue) {
  const dir = mkdtempSync('/tmp/frigate-')
  const path = join(dir, 'ipc')
  const token = randomBytes(32).toString('hex')
  const mounted = Promise.withResolvers<RecordValue>()
  const verified = Promise.withResolvers<RecordValue>()
  const sockets = new Set<Socket>()
  let peer: Socket | undefined
  let lost = false
  const cancel = () => peer?.write('{"kind":"cancel"}\n')
  async function serve(socket: Socket) {
    for await (const message of frames(socket)) {
      if (socket !== peer) {
        if (peer || message.kind !== 'hello' || message.token !== token) return
        peer = socket
        socket.write(frameText({ kind: 'configuration', ...config }))
        if (channel.stop.signal.aborted) cancel()
        continue
      }
      if (message.kind === 'mounted') {
        mounted.resolve(message)
      } else if (message.kind === 'verified') {
        verified.resolve(message)
      } else if (message.kind === 'action') {
        requireValue(typeof message.action === 'object' && message.action && typeof message.call === 'string')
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
      if (socket === peer) {
        lost = true
        mounted.resolve({ kind: 'lost' })
        verified.resolve({ kind: 'lost' })
      }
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
    close() {
      channel.stop.signal.removeEventListener('abort', cancel)
      for (const socket of sockets) socket.destroy()
      server.close()
      rmSync(dir, { recursive: true, force: true })
    }
  }
}
