// Loopback-only OpenAI Chat Completions fixture. Never forwards a request.
import { createServer } from 'node:https'
import { readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { randomUUID } from 'node:crypto'

export function mockProvider({ onRequest, answer, key } = {}) {
  return async (req, res) => {
    if (key && req.headers.authorization !== 'Bearer ' + key) return res.writeHead(401).end()
    if (req.method !== 'POST' || !req.url.endsWith('/chat/completions')) return res.writeHead(404).end()
    let data = ''
    for await (const part of req) data += part
    const body = JSON.parse(data)
    onRequest?.(body)
    const context = JSON.stringify(body.messages)
    const remembered = context.match(/REMEMBER-([A-Za-z0-9_]+)/)?.[1]
    const value = answer ? await answer(body) : body.messages.some(message => message.role === 'tool') ? 'FRIGATE_TOOL_OK'
      : context.includes('TEST_COMMENT') ? { name: 'frigate_comment', args: { content: 'FRIGATE_MOCK_COMMENT' } }
      : context.includes('HOLD_OPEN') ? null : remembered || 'FRIGATE_OK'
    if (value === null) return
    const id = 'chatcmpl-' + randomUUID()
    const base = { id, created: Math.floor(Date.now()/1000), object: 'chat.completion.chunk', model: body.model }
    const tool = typeof value === 'object'
    const delta = tool ? {
      tool_calls: [{ index: 0, type: 'function', id: 'call-' + randomUUID(),
        function: { name: value.name, arguments: JSON.stringify(value.args) } }]
    } : { content: value }
    res.writeHead(200, { 'Content-Type': 'text/event-stream', 'Cache-Control': 'no-store' })
    const send = (chunk) => res.write('data: ' + JSON.stringify({ ...base, ...chunk }) + '\n\n')
    send({ choices: [{ index: 0, delta: { role: 'assistant', ...delta }, finish_reason: null }] })
    send({ choices: [{ index: 0, delta: {}, finish_reason: tool ? 'tool_calls' : 'stop' }],
      usage: { prompt_tokens: 4, completion_tokens: 2, total_tokens: 6 } })
    res.end('data: [DONE]\n\n')
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [cert, key, port = '0'] = process.argv.slice(2)
  const server = createServer({ cert: readFileSync(cert), key: readFileSync(key) }, mockProvider())
  server.listen(Number(port), '127.0.0.1', () => console.log('https://127.0.0.1:' + server.address().port + '/v1'))
}
