import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { isObject, pickNumber, pickString, stringArray } from '~/lib/jsonPick'
import { humanizeWireWord } from '../../../rendererUtils'

const apiErrorPattern = /^API Error: (\d+) (.*)$/

/**
 * Cleans up synthetic API error messages from Claude Code.
 * Extracts a human-readable message from the embedded JSON body, e.g.:
 *   "API Error: 529 {\"type\":\"error\",...,\"message\":\"Overloaded...\"}"
 * becomes:
 *   "API Error: 529 Overloaded..."
 */
function cleanAPIErrorMessage(msg: string): string {
  const match = apiErrorPattern.exec(msg)
  if (!match)
    return msg
  // Both groups always participate in a match of this regex; the defaults are
  // the type-level guard alone.
  const [, statusCode = '', body = ''] = match
  if (body.startsWith('{')) {
    try {
      const parsed = JSON.parse(body)
      const message = parsed?.error?.message
      if (typeof message === 'string')
        return `API Error: ${statusCode} ${message}`
    }
    catch { /* not parseable JSON */ }
    return `API Error: ${statusCode}`
  }
  return msg
}

/**
 * Build the divider details for a failed result. Non-success subtypes get a
 * humanized reason plus an errors/result detail block; generic errors include
 * the cleaned API-error message in the reason. `durationMs` is null when the
 * envelope omitted `duration_ms`, in which case the duration suffix is dropped.
 */
function buildErrorResult(
  parsed: Record<string, unknown>,
  resultText: string,
  durationMs: number | null,
  subtype: string,
): TurnEndDetails {
  // `stringArray`, never a cast: `errors` arrives off the wire, and both branches below
  // JOIN the list into the divider's own words. A cast let an object through, and the
  // join wrote "[object Object]" where the reason belongs.
  const errors = stringArray(parsed.errors)

  if (subtype && subtype !== 'success') {
    const errorDetail = errors.length > 0
      ? errors.join('\n')
      : resultText
    return {
      durationMs,
      reason: humanizeWireWord(subtype),
      // `detail` must be absent (never '') so the shared renderer skips the <pre>.
      ...(errorDetail
        ? { detail: errorDetail }
        : {}),
    }
  }

  const errorMsg = errors.length > 0
    ? errors.join('; ')
    : resultText || 'Unknown error'
  return {
    durationMs,
    reason: cleanAPIErrorMessage(errorMsg),
  }
}

/**
 * Build the divider details for a non-error result. Keep the result text only
 * for a genuine non-success subtype so zero-turn local commands do not leak
 * their already-shown output into the label.
 */
function buildPlainResult(
  resultText: string,
  durationMs: number | null,
  subtype: string,
): TurnEndDetails {
  const displayText = subtype && subtype !== 'success'
    ? resultText
    : ''
  // Any other non-success subtype's own text qualifies the turn end rather than
  // replacing it, so the row still opens with the words every other provider uses.
  return {
    durationMs,
    qualifiers: [displayText],
  }
}

/**
 * Claude result_divider hook: {"type":"result","duration_ms":865,"is_error":...}.
 * Returns the frame details for the stored outcome; `extractChatRow` supplies the
 * outcome word and danger colour from the Worker's completion column.
 */
export function claudeResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || parsed.type !== 'result')
    return null

  // Shared reads — every branch needs these fields. `duration_ms` defaults to
  // null (not 0) so the builders can tell a missing duration from a real 0.
  const resultText = pickString(parsed, 'result')
  const durationMs = pickNumber(parsed, 'duration_ms')
  const subtype = pickString(parsed, 'subtype')

  if (outcome === 'interrupted')
    return { durationMs }
  if (outcome === 'failed')
    return buildErrorResult(parsed, resultText, durationMs, subtype)
  return buildPlainResult(resultText, durationMs, subtype)
}
