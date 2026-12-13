import { createHash } from 'node:crypto'
import { defineTool, parameterSchemaSpecToJsonSchema, validateArgs, type ParameterSchemaSpec } from '@deepseek-ai/dsh-tools'
import type { RecordValue } from './protocol.js'

const string = { type: 'string' } as const
const required = { type: 'string', required: true } as const
const replay = { ...string, description: 'Only for a retry. Original operation_id to recover a receipt.' }
type Tool = {
  name: string
  type: string
  description: string
  params: ParameterSchemaSpec
  leader?: boolean
  payload: (args: RecordValue) => RecordValue
}

const tools: Tool[] = [
  { name: 'get_work', type: 'get_work', description: 'Read live Work details. Optionally read an authorized child.',
    params: { work_id: string }, payload: a => ({ work_id: a.work_id }) },
  { name: 'list_comments', type: 'list_comments', description: 'Read visible comments in the current Work.',
    params: {}, payload: () => ({}) },
  { name: 'get_team', type: 'get_team', description: 'Read roles and members frozen for this Work.',
    params: {}, payload: () => ({}) },
  { name: 'comment', type: 'comment', description: 'Report progress or a result. Leaders can delegate by exact member IDs. Check the receipt.',
    params: { content: required, parent_comment_id: string, mention_agent_ids: { type: 'array', items: string } },
    payload: a => ({ comment: { content: a.content, parent_comment_id: a.parent_comment_id,
      mentions: (a.mention_agent_ids as string[] | undefined)?.map(id => ({ type: 'agent', id })) } }) },
  { name: 'create_child_work', type: 'create_child', leader: true, description: 'Create and assign one child Work. Do not duplicate delegation by mention.',
    params: { title: required, description: required, acceptance_criteria: string, assignee_id: required },
    payload: a => ({ work: { title: a.title, description: a.description, acceptance_criteria: a.acceptance_criteria,
      assignee_id: a.assignee_id, assignee_type: 'agent', status: 'todo' } }) },
  { name: 'update_work', type: 'update_work', description: 'Update an owned work. Submit for human acceptance with in_review.',
    params: { work_id: string, status: { ...required, enum: ['in_progress', 'blocked', 'in_review'] }, result_comment_id: string },
    payload: a => ({ work_id: a.work_id, work: { status: a.status, result_comment_id: a.result_comment_id } }) },
  { name: 'add_artifact', type: 'artifact', description: 'Register a deliverable on this Work.',
    params: { kind: required, name: required, content_or_ref: required, comment_id: string },
    payload: a => ({ comment_id: a.comment_id, artifact: { kind: a.kind, name: a.name, content_or_ref: a.content_or_ref } }) },
  { name: 'team_activity', type: 'team_activity', leader: true, description: 'Record the team leader decision for this turn.',
    params: { outcome: { ...required, enum: ['action', 'no_action', 'failed'] }, reason: required },
    payload: a => ({ outcome: a.outcome, reason: a.reason }) }
]

// Both transports must project exactly the same role, argument schema and
// idempotency keys. Never forward model-supplied identities to the scheduler.
export function platformActions(leader: boolean) {
  return tools.filter(tool => !tool.leader || leader).map(tool => {
    const parameters: ParameterSchemaSpec = { ...tool.params, replay_of_operation_id: replay }
    return {
      name: 'frigate_' + tool.name, description: tool.description, parameters,
      inputSchema: parameterSchemaSpecToJsonSchema(parameters) as unknown as RecordValue,
      action(params: RecordValue, call: string) {
        if (validateArgs(parameters, params).length) throw new Error('Invalid tool arguments')
        const key = 'tool-' + createHash('sha256').update(call).digest('hex')
        return { ...tool.payload(params), idempotency_key: key, type: tool.type,
          replay_of_operation_id: params.replay_of_operation_id }
      }
    }
  })
}

export function platformTools(leader: boolean, send: (call: string, action: RecordValue) => Promise<string>) {
  return platformActions(leader).map(tool => defineTool({
    name: tool.name, description: tool.description, parameters: tool.parameters,
    output: { schema: { type: 'string' }, render: (_, text) => [{ type: 'text', text }] },
    async execute(params, exec) {
      const call = String(exec.callId)
      return send(call, tool.action(params, call))
    },
  }))
}
