import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { isObject } from '../../../src/lib/jsonPick'
import { nativeToolResult } from '../helpers/nativeToolResult'

/**
 * The answers that the model read from one `clarify` call, one to a line. The native result also repeats each offered
 * choice, so a proof that a choice was not selected must read the answers alone.
 */
export function clarifyAnswers(request: MockModelRequestRecord, callId: string): string {
  const result: unknown = JSON.parse(nativeToolResult(request, callId))
  if (!isObject(result) || !Array.isArray(result.responses))
    throw new Error('The native clarify result states no responses.')
  return result.responses.map((response) => {
    if (!isObject(response))
      throw new Error('A native clarify response is no object.')
    return JSON.stringify(response.user_response)
  }).join('\n')
}
