import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { CODEX_STATUS } from '../itemVocabulary'

/**
 * Codex `turn/completed` → result_divider details. Returns null when the turn
 * carries no status; classify only routes a status-bearing turn here, so the
 * null branch is a defensive guard rather than a routine "render nothing" path.
 */
export function codexResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed))
    return null
  const turn = pickObject(parsed, 'turn')
  const status = pickString(turn, 'status')
  if (!status)
    return null

  if (outcome === 'interrupted')
    return {}

  if (outcome === 'failed') {
    const qualifiers = [status !== CODEX_STATUS.FAILED && status]
    const error = pickObject(turn, 'error')
    if (error) {
      // `|| 'Unknown error'` (not just pickString's missing-key fallback) so an
      // explicit empty-string message doesn't render a label-less failure reason.
      const message = pickString(error, 'message') || 'Unknown error'
      const details = pickString(error, 'additionalDetails')
      return {
        qualifiers,
        reason: message,
        ...(details
          ? { detail: details }
          : {}),
      }
    }
    return { qualifiers }
  }

  return {
    qualifiers: [status !== CODEX_STATUS.COMPLETED && status],
  }
}
