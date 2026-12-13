import { spawn } from 'node:child_process'
import { once } from 'node:events'
import { Channel, Fault, frames, limit, type RecordValue, requireValue, sanitize, versions } from './protocol.js'

function object(value: unknown): RecordValue {
  requireValue(value && typeof value === 'object' && !Array.isArray(value))
  return value as RecordValue
}

// Single reader for the app-server stream. Requests are serialized except
// turn/interrupt, which must be delivered even while a question is pending.
export class CodexClient {
  private child
  private exit
  private stream
  private seq = 0
  private threadId = ''
  private turnId = ''
  private started = false
  private early: RecordValue[] = []
  submitted = false

  constructor(bin: string, cwd: string, env: NodeJS.ProcessEnv, private channel: Channel, settings: string[] = []) {
    // Only non-secret configuration may appear in the process arguments.
    this.child = spawn(bin, ['app-server', '--stdio', ...settings.flatMap(kv => ['-c', kv])],
      { cwd, env, stdio: ['pipe', 'pipe', 'ignore'] })
    this.exit = once(this.child, 'exit').catch(() => [-1])
    this.child.stdin.on('error', () => this.child.kill())
    // A resumed thread or a completed turn may include a transcript.
    this.stream = frames(this.child.stdout, 16 * limit)
  }

  private send(message: RecordValue) {
    this.child.stdin.write(JSON.stringify(message) + '\n')
  }

  private async read() {
    const next = await this.stream.next()
    requireValue(!next.done, 'capability_unavailable', 'Codex App Server 提前退出，请核对程序版本与运行配置')
    return next.value
  }

  async initialize() {
    const info = await this.request('initialize', { clientInfo: { name: 'frigate', version: versions.runtime_version } })
    this.send({ method: 'initialized', params: {} })
    return info
  }

  private async respond(frame: RecordValue) {
    const { id, method } = frame
    const params = object(frame.params)
    if (method === 'item/tool/requestUserInput' && this.started &&
        params.threadId === this.threadId && params.turnId === this.turnId && Array.isArray(params.questions) &&
        params.questions.length && params.questions.every(q => !q.isSecret)) {
      const answer = await this.channel.request('interaction', { kind: 'question', payload: { questions: params.questions } })
      const replies = (answer.result as { answers?: { id: string; selected?: string[]; custom?: string }[] })?.answers ?? []
      this.send({ id, result: { answers: Object.fromEntries(replies.map(a =>
        [a.id, { answers: a.custom ? [a.custom] : a.selected ?? [] }])) } })
    } else if (method === 'item/commandExecution/requestApproval' || method === 'item/fileChange/requestApproval') {
      // Native host tools have no Frigate resource binding. Only the tool
      // host can ask the operator for a scoped, one-time approval.
      this.send({ id, result: { decision: 'decline' } })
    } else {
      this.send({ id, error: { code: -32601, message: 'Unavailable in Frigate' } })
    }
  }

  async request(method: string, params: RecordValue) {
    const id = ++this.seq
    this.send({ id, method, params })
    for (;;) {
      const frame = await this.read()
      if (frame.method) {
        if (frame.id !== undefined) await this.respond(frame)
        else if (method === 'turn/start') this.early.push(frame)
        continue
      }
      requireValue(frame.id === id)
      if (frame.error) {
        if (method === 'thread/resume') throw new Fault('resume_rejected', 'Codex 无法恢复原会话')
        throw new Fault('capability_unavailable', 'Codex 未能完成 ' + method + '，请核对配置与 CLI 版本')
      }
      return object(frame.result)
    }
  }

  async turn(threadId: string, text: string, activate: () => void) {
    const { signal } = this.channel.stop
    if (signal.aborted) return { type: 'cancelled' }
    this.threadId = threadId
    this.submitted = true
    const response = await this.request('turn/start', { threadId, input: [{ type: 'text', text }] })
    const id = object(response.turn).id
    requireValue(typeof id === 'string' && id)
    this.turnId = id
    this.channel.emit('accepted', { message_id: id })
    const interrupt = () => this.send({ id: ++this.seq, method: 'turn/interrupt', params: { threadId, turnId: id } })
    if (signal.aborted) interrupt()
    else signal.addEventListener('abort', interrupt, { once: true })
    let final = ''
    try {
      for (;;) {
        const frame = this.early.shift() ?? await this.read()
        if (!frame.method) continue // interrupt acknowledgement is not a terminal event
        if (frame.id !== undefined) { await this.respond(frame); continue }
        const p = object(frame.params)
        if (p.threadId !== threadId || p.turnId && p.turnId !== id) continue
        if (frame.method === 'turn/started' && object(p.turn).id === id) {
          requireValue(!this.started)
          this.started = true
          this.channel.emit('started', { message_id: id })
          activate()
        } else if (frame.method === 'turn/completed') {
          const turn = object(p.turn)
          requireValue(this.started && turn.id === id)
          if (turn.status === 'completed') return { type: 'completed', text: final.slice(0, 128 * 1024) }
          if (turn.status === 'interrupted') return { type: 'cancelled' }
          requireValue(turn.status === 'failed')
          if (/401|403|unauthorized|invalid.api.key/i.test(JSON.stringify(turn.error ?? {})))
            return { type: 'failed', code: 'provider_auth_failed', error: '模型服务拒绝鉴权' }
          return { type: 'failed', code: 'codex_turn_failed', error: 'Codex 执行失败，请核对 Responses API、模型与网络' }
        } else if (this.started && frame.method === 'item/completed') {
          const item = object(p.item)
          if (item.type === 'agentMessage' && typeof item.text === 'string') {
            // Sanitize complete messages before chunking, including secrets
            // split across multiple deltas by an upstream provider.
            final = sanitize(item.text)
            for (let i = 0; i < final.length; i += 32768) this.channel.emit('text', { text: final.slice(i, i + 32768) })
          }
        } else if (this.started && frame.method === 'thread/tokenUsage/updated') {
          const usage = object(object(p.tokenUsage).last)
          this.channel.emit('usage', { usage: { input_tokens: usage.inputTokens, output_tokens: usage.outputTokens } })
        }
      }
    } finally {
      this.started = false
      signal.removeEventListener('abort', interrupt)
    }
  }

  async close() {
    this.child.stdout.resume()
    this.child.stdin.end()
    const kill = setTimeout(() => this.child.kill('SIGKILL'), 2000)
    try {
      const [status] = await this.exit
      requireValue(status === 0, 'capability_unavailable', 'Codex 未正常退出')
    } finally { clearTimeout(kill) }
  }
}
