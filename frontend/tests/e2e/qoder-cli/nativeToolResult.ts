import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { NativeToolOutcome } from '../helpers/nativeScenario'
import { isObject } from '../../../src/lib/jsonPick'
import { nativeToolResult } from '../helpers/nativeToolResult'

const REMINDER_START = '\n\n<system-reminder>\n'
const REMINDER_END = '\n</system-reminder>'

/**
 * Read the output of one tool call from a model request.
 *
 * Qoder CLI 1.2.1 can append `<system-reminder>` blocks to a tool result, such as the list of the agent types. They are
 * context for the model and not output of the tool, so this reader removes the blocks at the end of the result. It keeps
 * a block that other output follows, because the tool can print such text itself.
 */
export function readQoderToolResult(request: MockModelRequestRecord, callId: string): NativeToolOutcome {
  let text = nativeToolResult(request, callId)
  while (text.endsWith(REMINDER_END)) {
    const start = text.lastIndexOf(REMINDER_START)
    if (start === -1)
      break
    text = text.slice(0, start)
  }
  return { text }
}

/** Read the actual native result without assuming that its Worker span equals the call ID. */
export function qoderNativeToolResult(frames: readonly unknown[], callId: string): { original: Record<string, unknown>, text: string } {
  if (!callId)
    throw new Error('The native Qoder tool result requires its exact call ID.')
  const results = frames.filter(isObject).filter(frame => frame.type === 'user').flatMap((frame) => {
    const message = isObject(frame.message)
      ? frame.message
      : undefined
    const content = Array.isArray(message?.content)
      ? message.content
      : []
    return content.filter(isObject).filter(block => block.type === 'tool_result' && block.tool_use_id === callId)
  })
  const original = results.length === 1
    ? results[0]
    : undefined
  if (!original || original.is_error === true)
    throw new Error('The native Qoder tool result requires one exact successful tool result.')
  if (typeof original.content === 'string')
    return { original, text: original.content }
  if (!Array.isArray(original.content) || original.content.length === 0)
    throw new Error('The native Qoder result has no text content.')
  const texts: string[] = []
  for (const block of original.content) {
    if (!isObject(block) || block.type !== 'text' || typeof block.text !== 'string')
      throw new Error('The native Qoder text result contains another content type.')
    texts.push(block.text)
  }
  return {
    original,
    text: texts.join(''),
  }
}
