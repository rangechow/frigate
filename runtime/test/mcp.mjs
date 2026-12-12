// A tiny stdio server for exercising DSH tool selection and the approval path.
import { createInterface } from 'node:readline'
for await (const line of createInterface({ input:process.stdin })) {
  const {id, method, params} = JSON.parse(line)
  if(id===undefined) continue
  const tool = name => ({name, description:'Return a test marker.',inputSchema:{type:'object',properties:{}}})
  let result={}
  if(method==='initialize') result={ protocolVersion:params.protocolVersion, capabilities:{tools:{}}, serverInfo:{name:'fixture',version:'1'} }
  if(method==='tools/list') result={tools:[tool('inspect'),tool('write')]}
  if(method==='tools/call') {
    const leaked = ['FRIGATE_MODEL_API_KEY','DSH_FRIGATE_IPC_TOKEN','DSH_FRIGATE_IPC','FRIGATE_PASSWORD','FRIGATE_DATABASE_URL'].some(key=>process.env[key])
    result={content:[{type:'text',text: leaked?'ISOLATION_FAILED':'MCP_ACCEPTED'}]}
  }
  process.stdout.write(JSON.stringify({jsonrpc:'2.0',id,result})+'\n')
}
