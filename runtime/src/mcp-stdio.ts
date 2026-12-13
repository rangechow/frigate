// Spawned by Codex. Only this short-lived transport gets the one-run socket
// credentials. All authorization and tool execution stays in the parent.
import { createConnection } from 'node:net'

const { FRIGATE_MCP_SOCKET: path, FRIGATE_MCP_TOKEN: token } = process.env
if (!path || !token) throw new Error('Missing Frigate MCP transport')
const socket = createConnection(path)
socket.on('error', () => { process.exitCode = 1 })
socket.on('close', () => process.stdin.destroy())
socket.write(JSON.stringify({ token }) + '\n')
process.stdin.pipe(socket).pipe(process.stdout)
