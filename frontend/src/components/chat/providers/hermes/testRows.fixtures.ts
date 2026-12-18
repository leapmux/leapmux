import type { RowExtractionInput } from '../../rowExtractionTypes'
import type { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { input } from '../testUtils'
import { classifyHermesMessage } from './classification'
import { hermesSpanRole } from './spanRole'

type Json = Record<string, unknown>

/** One gateway event, as the Worker stores it. */
export function hermesEvent(type: string, payload: unknown = {}): Json {
  return {
    type,
    session_id: 'local-1',
    replay_epoch: 'epoch-1',
    seq: 1,
    payload,
  }
}

export function hermesToolStart(name: string, args: Json = {}, id = 'call-1'): Json {
  return hermesEvent('tool.start', { tool_id: id, name, args })
}

/** One live result. Hermes sends the answer of a tool as JSON text. */
export function hermesToolComplete(name: string, args: Json, answer: unknown, fields: Json = {}): Json {
  return hermesEvent('tool.complete', {
    tool_id: 'call-1',
    name,
    args,
    result: typeof answer === 'string'
      ? answer
      : JSON.stringify(answer),
    is_error: false,
    duration_s: 0.25,
    ...fields,
  })
}

/** One stored assistant message of a subagent, with the index of the call that a row shows. */
export function hermesStoredCalls(calls: Array<{ id: string, name: string, args: unknown }>, toolCallIndex?: number): Json {
  return {
    row_id: 3,
    role: 'assistant',
    content: '',
    tool_calls: calls.map(call => ({
      id: call.id,
      function: {
        name: call.name,
        arguments: typeof call.args === 'string'
          ? call.args
          : JSON.stringify(call.args),
      },
    })),
    ...(toolCallIndex !== undefined
      ? { toolCallIndex }
      : {}),
  }
}

export function hermesStoredResult(id: string, name: string, answer: unknown): Json {
  return {
    row_id: 4,
    role: 'tool',
    tool_call_id: id,
    tool_name: name,
    content: typeof answer === 'string'
      ? answer
      : JSON.stringify(answer),
  }
}

/** The extraction input of one row, beside the earlier request of its span. */
export function hermesRow(row: Json, request?: Json, completion?: MessageCompletion): RowExtractionInput {
  const resolved = {
    ...input(row, null, AgentProvider.HERMES),
    ...(completion !== undefined
      ? { completion }
      : {}),
  }
  return {
    resolved,
    category: classifyHermesMessage(resolved),
    span: {
      request: request
        ? input(request, null, AgentProvider.HERMES)
        : undefined,
      role: hermesSpanRole(resolved),
      visibleRows: { request: request !== undefined },
    },
    ...(completion !== undefined
      ? { completion }
      : {}),
  }
}
