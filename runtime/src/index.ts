import { Channel, capabilities, frameText, frames, publicError, requireValue, versions, type RecordValue, type Plan } from './protocol.js'
import { checkDetails, run } from './run.js'

const send = (frame: RecordValue) => process.stdout.write(frameText(frame))

async function main() {
  send({ v: 2, type: 'ready', ...versions, capabilities })
  const input = frames(process.stdin)
  const first = await input.next()
  if (first.done) return
  const message = first.value
  requireValue(message.v === 2 && message.plan)
  const plan = message.plan as Plan
  if (message.type === 'check') {
    const kind = String(message.kind)
    const result = await run(plan, new Channel('', '', () => {}), kind).catch(e => ({ type: 'failed', ...publicError(e) }))
    const ok = result.type === 'completed'
    send({ v: 2, type: 'check_result', request_id: message.request_id, ok,
      ...(ok ? { result: checkDetails(plan, kind) } : { error: result.error, code: result.code || 'check_failed' }) })
    return
  }
  const id = String(message.run_id || '')
  const instance = String(message.execution_instance || '')
  requireValue(message.type === 'execute' && id && instance)
  const channel = new Channel(id, instance, send)
  requireValue(id === plan.run_id && instance === plan.execution_instance && ['work','debug'].includes(plan.purpose))
  async function controls() {
    try { for await (const frame of input) channel.process(frame) }
    finally { channel.stop.abort() }
  }
  void controls().catch(() => {})
  const result = await run(plan, channel).catch(error => ({ type: channel.stop.signal.aborted ? 'cancelled' : 'failed', ...publicError(error) }))
  channel.emit(result.type, result)
}

main().catch(() => { process.exitCode = 1 }).finally(() => process.stdin.destroy())
