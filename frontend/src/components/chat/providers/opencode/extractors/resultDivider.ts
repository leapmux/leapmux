import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { OPENCODE_NATIVE_EVENT, OPENCODE_NATIVE_MESSAGE_TYPE, OPENCODE_NATIVE_OUTCOME } from '~/generated/contracts/opencode-native-protocol'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { openCodeErrorText } from './notification'

const KNOWN_OPENCODE_OUTCOMES: ReadonlySet<string> = new Set([
  OPENCODE_NATIVE_OUTCOME.Succeeded,
  OPENCODE_NATIVE_OUTCOME.Failed,
  OPENCODE_NATIVE_OUTCOME.Interrupted,
])

/** Read the native event or projected idle record that finished a Worker turn into divider details. */
export function openCodeResultDivider(parsed: unknown, outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed))
    return null
  const type = pickString(parsed, 'type')
  let data: Record<string, unknown>
  if (type === OPENCODE_NATIVE_MESSAGE_TYPE.Idle) {
    const idleOutcome = pickString(parsed, 'outcome')
    if (!KNOWN_OPENCODE_OUTCOMES.has(idleOutcome))
      return null
    data = parsed
  }
  else {
    switch (type) {
      case OPENCODE_NATIVE_EVENT.ExecutionSucceeded:
      case OPENCODE_NATIVE_EVENT.ExecutionFailed:
      case OPENCODE_NATIVE_EVENT.ExecutionInterrupted:
        data = pickObject(parsed, 'data') ?? {}
        break
      default:
        return null
    }
  }
  if (outcome === 'failed') {
    const error = openCodeErrorText(pickObject(data, 'error'))
    return {
      ...(error.type
        ? {
            qualifiers: [error.type],
          }
        : {}),
      ...(error.message
        ? { reason: error.message }
        : {}),
    }
  }
  return {}
}
