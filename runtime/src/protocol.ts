import { randomUUID } from 'node:crypto'
import type { Readable } from 'node:stream'

export const versions = { runtime_version: '2.0.0', sdk_version: '0.2.2-rc.5', dsh_version: '0.2.2-rc.5', remote_version: '1.6.8' }
export const capabilities = ['session', 'resume', 'action', 'platform_tools', 'interaction', 'approval', 'question',
  'cancel', 'tools', 'usage', 'local', 'remote', 'mcp', 'skills', 'memory', 'knowledge', 'cleanup', 'check']
export const limit = 1024 * 1024
export type RecordValue = Record<string, unknown>
export type Resource = { ref: string; version?: string; options?: RecordValue }
export interface Plan {
  purpose: 'work' | 'debug' | 'check'
  run_id?: string
  execution_instance?: string
  debug_session_id?: string
  binding_id?: string
  thread_id?: string
  agent?: { id: string; version_id?: string; leader?: boolean }
  config?: { instructions?: string; skills?: Resource[]; mcp?: Resource[]; memory?: Resource; knowledge?: Resource[] }
  runtime: {
    engine?: 'dsh' | 'codex'
    profile: string
    model: Resource & { id: string; provider: string; base_url?: string; auth_mode?: 'api_key' | 'chatgpt' }
    timeout_seconds?: number
  }
  session?: { mode: 'new' | 'resume'; id?: string }
  environment: {
    kind: 'local' | 'remote'; ref: string; workspace_ref?: string; root: string; directory: string; cwd?: string; access: 'read' | 'write'
  }
  task?: { work_id?: string; goal?: string; triggers?: RecordValue[] }
  work?: unknown
  team?: unknown
  leader?: boolean
  comments?: RecordValue[]
  children?: unknown[]
  artifacts?: unknown[]
  agent_versions?: unknown
  collaboration_protocol?: string
  message?: string
  previous_actions?: unknown[]
}

export class Fault extends Error {
  constructor(public readonly code: string, message: string) { super(message) }
}

export function requireValue(value: unknown, code = 'protocol_mismatch', message = '请求与运行时协议不匹配'): asserts value {
  if (!value) throw new Fault(code, message)
}

export function publicError(error: unknown) {
  if (error instanceof Fault) return { code: error.code, error: error.message }
  // SDK transport exceptions can include stderr or full model requests.
  if (error instanceof Error && /(?:401|403|invalid api key|missing_credential|unauthorized)/i.test(error.message))
    return { code: 'provider_auth_failed', error: '提供方拒绝鉴权，请检查模型、地址和凭据' }
  return { code: 'capability_unavailable', error: 'DSH 未能提供所需能力，请核对版本、配置或工作区' }
}

export function sanitize(text: string) {
  for (const key of [process.env.DEEPSEEK_API_KEY, process.env.FRIGATE_MODEL_API_KEY, process.env.FRIGATE_CODEX_ACCOUNT]) {
    if (key) text = text.replaceAll(key, '[redacted]')
  }
  return text.replace(/\b(?:sk-[A-Za-z0-9_-]{8,}|Bearer\s+[^"'\s,]+)/gi, '[redacted]')
    .replace(/-----BEGIN [\w ]*PRIVATE KEY-----[\s\S]*?(?:-----END [\w ]*PRIVATE KEY-----|$)/g, '[redacted]')
}

export function frameText(value: unknown) {
  const line = JSON.stringify(value, (_, x) => typeof x === 'string' ? sanitize(x) : x)
  requireValue(Buffer.byteLength(line) < limit, 'frame_too_large', '运行事件超出大小限制')
  return line + '\n'
}

// Reject oversized or unterminated messages before executing any action.
export async function* frames(input: Readable, max = limit): AsyncGenerator<RecordValue> {
  let buffer = Buffer.alloc(0)
  for await (const data of input) {
    buffer = Buffer.concat([buffer, data])
    let newline: number
    while ((newline = buffer.indexOf(10)) >= 0) {
      requireValue(newline < max)
      const message = JSON.parse(buffer.toString('utf8', 0, newline))
      requireValue(message && typeof message === 'object' && !Array.isArray(message))
      buffer = buffer.subarray(newline + 1)
      yield message
    }
    requireValue(buffer.length < max)
  }
  requireValue(!buffer.length)
}

type Pending = { type: string; resolve: (frame: RecordValue) => void }
export class Channel {
  private seq = 0
  readonly stop = new AbortController()
  private pending = new Map<string, Pending>()
  constructor(
    private readonly run: string,
    private readonly instance: string,
    private readonly send: (frame: RecordValue) => void,
  ) {}

  emit(type: string, data: RecordValue = {}) {
    this.send({ ...data, v: 2, run_id: this.run, execution_instance: this.instance, type, seq: ++this.seq })
  }

  process(frame: RecordValue) {
    requireValue(frame.v === 2 && frame.run_id === this.run && frame.execution_instance === this.instance)
    if (frame.type === 'cancel') return this.stop.abort()
    requireValue(frame.type === 'action_result' || frame.type === 'interaction_result')
    const pending = this.pending.get(String(frame.request_id))
    if (pending?.type === frame.type) pending.resolve(frame)
  }

  async request(type: 'action' | 'interaction', payload: RecordValue, signal?: AbortSignal) {
    const request_id = randomUUID()
    const timeoutMs = type === 'action' ? 30_000 : 300_000
    const data = type === 'action' ? { action: payload } :
      { interaction: { ...payload, id: request_id, expires_at: new Date(Date.now() + timeoutMs).toISOString() } }
    const cancelled = AbortSignal.any([this.stop.signal, AbortSignal.timeout(timeoutMs), ...(signal ? [signal] : [])])
    const { resolve, promise } = Promise.withResolvers<RecordValue>()
    const abort = () => resolve({ ok: false, error: '请求已取消或过期', result: { outcome: 'cancelled' } })
    this.pending.set(request_id, { type: type + '_result', resolve })
    try {
      if (cancelled.aborted) abort()
      else {
        cancelled.addEventListener('abort', abort, { once: true })
        this.emit(type, { request_id, ...data })
      }
      return await promise
    } finally {
      this.pending.delete(request_id)
      cancelled.removeEventListener('abort', abort)
    }
  }
}
