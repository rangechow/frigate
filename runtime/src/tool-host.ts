import { Channel, Fault, type Plan, type RecordValue, requireValue } from './protocol.js'
import { openHarness } from './run.js'

type Tool = { name: string; description: string; inputSchema: RecordValue }
type Result = { content: { type: 'text'; text: string }[]; isError?: boolean }

function denied(text: string): Result {
  return { content: [{ type: 'text', text }], isError: true }
}

/** A disposable DSH session for workspace and MCP tools only. No model
 * credential, prompt, persistent conversation or Frigate action is attached. */
export async function openToolHost(plan: Plan, channel: Channel) {
  const host = await openHarness(plan, channel, { toolsOnly: true })
  if (!Array.isArray(host.evidence.tools)) {
    await host.close()
    throw new Fault('capability_unavailable', 'DSH 未返回已授权工具')
  }
  const tools = host.evidence.tools as Tool[]
  const allowed = new Set(tools.map(tool => tool.name))
  const pending = new Set<string>()
  let closed = false
  let unknown = false
  function confirm() {
    requireValue(!unknown, 'execution_state_unknown', '无法确认工具执行结果')
  }
  return {
    tools,
    async call(name: string, args: RecordValue, callId: string): Promise<Result> {
      confirm()
      if (closed || channel.stop.signal.aborted) return denied('已停止工具调用')
      if (!allowed.has(name)) return denied('工具未获授权')
      if (!callId || pending.has(callId)) return denied('工具调用编号无效或重复')
      pending.add(callId)
      try {
        const result = await host.ipc.call(name, args, callId)
        if (result.kind !== 'tool-result' || result.unknown || !Array.isArray(result.content)) unknown = true
        confirm()
        return { content: result.content as Result['content'], isError: Boolean(result.isError) }
      } finally { pending.delete(callId) }
    },
    async close() {
      closed = true
      if (pending.size) unknown = true
      try { await host.close() }
      finally { confirm() }
    },
  }
}
