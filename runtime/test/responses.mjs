// The local Responses fixture mirrors the protocol used by the CLI. It never
// calls a model. Use the exact tool name and namespace advertised by Codex.
import { randomUUID } from 'node:crypto'

export function mockResponses({ key, answer }) {
  return async (req, res) => {
    if (req.headers.authorization !== 'Bearer ' + key) return res.writeHead(401).end()
    if (req.method !== 'POST' || req.url !== '/v1/responses') return res.writeHead(404).end()
    let data = ''
    for await (const chunk of req) data += chunk
    const body = JSON.parse(data)
    const value = answer(body)
    if (value === null) return
    const id = 'resp_' + randomUUID()
    const item = typeof value === 'string'
      ? { type: 'message', id: 'msg_' + randomUUID(), role: 'assistant', content: [{ type: 'output_text', text: value }] }
      : { type: 'function_call', id: 'fc_' + randomUUID(), call_id: 'call_' + randomUUID(),
          namespace: value.namespace ?? 'mcp__frigate', name: value.name, arguments: JSON.stringify(value.args) }
    res.writeHead(200, {'content-type':'text/event-stream'})
    const send = event => res.write('event: ' + event.type + '\ndata: ' + JSON.stringify(event) + '\n\n')
    send({type:'response.created',response:{id}})
    send({type:'response.output_item.added',item:{...item,...(item.type==='message'?{content:[]}:{arguments:''})}})
    if (item.type==='message') send({type:'response.output_text.delta',item_id:item.id,delta:value})
    send({type:'response.output_item.done',item})
    send({type:'response.completed',response:{id,status:'completed',output:[item],usage:{input_tokens:15,output_tokens:3,total_tokens:18}}})
    res.end()
  }
}
