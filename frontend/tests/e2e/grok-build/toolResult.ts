import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { nativeToolResult } from '../helpers/nativeToolResult'

/**
 * The text of one tool result as the model reads it.
 *
 * Grok Build 2.0 sends every tool result to a Chat Completions model as a JSON string literal, quotes and escapes
 * included, so the literal is decoded once. A result that is no string literal is not the native shape.
 */
export function readGrokToolResult(request: MockModelRequestRecord, callId: string): string {
  const raw = nativeToolResult(request, callId)
  let text: unknown
  try {
    text = JSON.parse(raw)
  }
  catch (error) {
    throw new Error('The exact native Grok result is no JSON string literal.', { cause: error })
  }
  if (typeof text !== 'string')
    throw new TypeError('The exact native Grok result is no JSON string literal.')
  return text
}
