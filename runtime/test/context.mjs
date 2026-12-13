import assert from 'node:assert/strict'
import { once } from 'node:events'
import { spawn } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import { randomUUID } from 'node:crypto'
import { createInterface } from 'node:readline'

export function context(t) {
  const dir = mkdtempSync('/tmp/frigate-e2e-')
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const home = dir + '/home'
  const cwd = dir + '/cwd'
  mkdirSync(cwd)
  const key = 'key-' + randomUUID()
  const plan = { run_id: 'r1', execution_instance: 'i1', purpose: 'debug', debug_session_id: randomUUID(),
    runtime: { profile: 'frigate', model: { id: 'frigate-test', provider: 'local' } },
    environment: { ref: 'local', kind: 'local', root: cwd, directory: cwd, access: 'read' },
    config: { instructions: 'Role: QA' }, message: 'REMEMBER-' + randomUUID().replaceAll('-','') }
  async function run({ check, answer, request = plan, env } = {}) {
    const proc = spawn(process.execPath, ['dist/index.js'], { env: { PATH: process.env.PATH, HOME: dir, FRIGATE_DSH_HOME: home,
      FRIGATE_EXPECT_CREDENTIAL_SOURCE: 'environment', FRIGATE_MODEL_API_KEY: key, ...env }, timeout: 30_000 })
    const exit = once(proc, 'exit')
    const messages = []
    let stderr = ''
    proc.stderr.on('data', chunk => { stderr += chunk })
    const send = frame => proc.stdin.write(JSON.stringify({ v: 2, run_id: request.run_id,
      execution_instance: request.execution_instance, ...frame }) + '\n')
    for await (const line of createInterface({ input: proc.stdout })) {
      assert(!line.includes(key))
      const event = JSON.parse(line)
      if (event.type === 'ready') {
        send(check ? { type: 'check', kind: check, request_id: 'check-1', plan: request } : { type: 'execute', plan: request })
      } else {
        if (!check) assert.equal(event.seq, messages.length + 1)
        messages.push(event)
        answer?.(event, send)
      }
    }
    const [status] = await exit
    assert.equal(status, 0, stderr)
    assert(!stderr.includes(key))
    assert(messages.length > 0)
    return messages
  }
  return { dir, home, key, plan, run }
}
