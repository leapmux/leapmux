import { HERMES_EVENT, HERMES_SUPPLEMENT, HERMES_TOOL_WRAPPER } from '~/generated/contracts/hermes-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'

// A row of the main agent holds the parameter object of a gateway event:
// `{type, session_id, payload}`. A row of a subagent holds one stored message of the
// child session: `{row_id, role, content, tool_calls, tool_call_id, tool_name}`.

/** The payload of one gateway event of the given type, or undefined for another row. */
export function hermesEventPayload(row: unknown, type: string): Record<string, unknown> | undefined {
  return isObject(row) && row.type === type
    ? pickObject(row, 'payload') ?? undefined
    : undefined
}

/** Decode a JSON object that the wire carries as text. Any other text gives undefined. */
export function hermesJsonObject(text: string): Record<string, unknown> | undefined {
  try {
    const value: unknown = JSON.parse(text)
    return isObject(value)
      ? value
      : undefined
  }
  catch {
    return undefined
  }
}

/** The request half of one tool call. */
export interface HermesToolRequest {
  id: string
  name: string
  args: Record<string, unknown>
}

/** The result half of one tool call. `payload` is absent for a stored message. */
export interface HermesToolOutcome {
  id: string
  name: string
  content: unknown
  payload?: Record<string, unknown>
}

/**
 * The call behind a wrapper. The model calls a tool that its request did not list
 * through `tool_call`, and the live events show the inner tool. A wrapper with several
 * calls has one result for all of them, so it stays one call.
 */
function unwrapped(name: string, args: Record<string, unknown>): Pick<HermesToolRequest, 'name' | 'args'> {
  if (name !== HERMES_TOOL_WRAPPER.ToolCall || !Array.isArray(args.calls) || args.calls.length !== 1)
    return { name, args }
  const inner: unknown = args.calls[0]
  const innerName = pickString(isObject(inner)
    ? inner
    : undefined, 'name')
  return innerName
    ? { name: innerName, args: pickObject(inner as Record<string, unknown>, 'arguments') ?? {} }
    : { name, args }
}

/** The call of a stored assistant message that this row shows. */
function storedRequest(row: Record<string, unknown>): HermesToolRequest | undefined {
  const index = row[HERMES_SUPPLEMENT.ToolCallIndex]
  if (row.role !== 'assistant' || typeof index !== 'number' || !Array.isArray(row.tool_calls))
    return undefined
  const call: unknown = row.tool_calls[index]
  if (!isObject(call))
    return undefined
  const id = pickString(call, 'id')
  const fn = pickObject(call, 'function')
  const name = pickString(fn, 'name')
  return id && name
    ? {
        id,
        ...unwrapped(name, hermesJsonObject(pickString(fn, 'arguments')) ?? {}),
      }
    : undefined
}

/** The call that a row opens. */
export function hermesToolRequest(row: unknown): HermesToolRequest | undefined {
  const payload = hermesEventPayload(row, HERMES_EVENT.ToolStart)
  if (payload)
    return liveRequest(payload)
  return isObject(row)
    ? storedRequest(row)
    : undefined
}

function liveRequest(payload: Record<string, unknown>): HermesToolRequest | undefined {
  const id = pickString(payload, 'tool_id')
  const name = pickString(payload, 'name')
  return id && name
    ? { id, name, args: pickObject(payload, 'args') ?? {} }
    : undefined
}

/** The result that a row states. */
export function hermesToolOutcome(row: unknown): HermesToolOutcome | undefined {
  const payload = hermesEventPayload(row, HERMES_EVENT.ToolComplete)
  if (payload) {
    const id = pickString(payload, 'tool_id')
    return id
      ? {
          id,
          name: pickString(payload, 'name'),
          content: payload.result,
          payload,
        }
      : undefined
  }
  if (!isObject(row) || row.role !== 'tool')
    return undefined
  const id = pickString(row, 'tool_call_id')
  return id
    ? {
        id,
        name: pickString(row, 'tool_name'),
        content: row.content,
      }
    : undefined
}

/**
 * The call that a result row states by itself. A live result repeats the name and the
 * arguments of its call, and a stored result states neither the arguments nor, for a
 * wrapped call, the real name.
 */
export function hermesResultRequest(outcome: HermesToolOutcome): HermesToolRequest | undefined {
  return outcome.payload
    ? liveRequest(outcome.payload)
    : undefined
}
