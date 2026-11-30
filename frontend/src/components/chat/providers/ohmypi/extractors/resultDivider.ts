import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { OH_MY_PI_EVENT, OH_MY_PI_ROLE, OH_MY_PI_STOP_REASON } from '~/generated/contracts/ohmypi-protocol'
import { isObject, pickNumber, pickString } from '~/lib/jsonPick'

/** The last assistant message of a run, which states how the run ended. */
function lastAssistantMessage(messages: unknown): Record<string, unknown> | null {
  if (!Array.isArray(messages))
    return null
  for (let i = messages.length - 1; i >= 0; i--) {
    const message = messages[i]
    if (isObject(message) && pickString(message, 'role') === OH_MY_PI_ROLE.Assistant)
      return message
  }
  return null
}

/**
 * An omp `agent_end` read into turn-end divider details, or null for another frame.
 *
 * The run's last assistant message states how it ended in `stopReason`. The worker
 * measures the turn and adds `duration_ms`.
 *
 * `isTerminal: false` states that omp continues the work at once, and the frame does
 * not state why (`session/agent-session.ts`): a queued steer or follow-up, a waiting
 * agent-to-agent message, a retry, a compaction that continues the run. So the
 * divider states only that more work follows. A steer that LeapMux itself queued
 * draws no divider at all, because the worker keeps its turn open across that end.
 */
export function ohMyPiResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || pickString(parsed, 'type') !== OH_MY_PI_EVENT.AgentEnd)
    return null
  const durationMs = pickNumber(parsed, 'duration_ms')
  const continues = parsed.isTerminal === false && 'more work follows'
  const assistant = lastAssistantMessage(parsed.messages)
  const stopReason = assistant
    ? pickString(assistant, 'stopReason')
    : ''
  if (outcome === 'failed') {
    return {
      durationMs,
      qualifiers: [continues],
      reason: pickString(assistant, 'errorMessage'),
    }
  }
  if (outcome === 'interrupted') {
    return {
      durationMs,
      qualifiers: [continues],
    }
  }
  return {
    durationMs,
    qualifiers: [stopReason === OH_MY_PI_STOP_REASON.Length && 'length limit', continues],
  }
}
