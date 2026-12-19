import type { MessageCategory } from '../../messageClassifier'
import type { ClassificationInput } from '../capabilities'
import { HERMES_EVENT } from '~/generated/contracts/hermes-protocol'
import { pickString } from '~/lib/jsonPick'
import { isNotificationThreadWrapper } from '../../messageUtils'
import { notificationClassifierFor } from '../../notificationClassification'
import { retainedRowIsFinal } from '../registry'
import { HERMES_NOTICE_TYPES, hermesNotificationEntry } from './extractors/notification'
import { hermesToolOutcome, hermesToolRequest } from './protocol'

const TURN_END_EVENTS: ReadonlySet<string> = new Set<string>([
  HERMES_EVENT.MessageComplete,
  HERMES_EVENT.SubagentComplete,
])

export function classifyHermesMessage(input: ClassificationInput): MessageCategory {
  const notification = notificationClassifierFor(input.agentProvider, hermesNotificationEntry)
  if (input.wrapper?.messages.length === 0)
    return { kind: 'hidden' }
  if (isNotificationThreadWrapper(input.wrapper, HERMES_NOTICE_TYPES))
    return notification(input.wrapper.messages, 'hidden')
  const row = input.parentObject
  if (!row)
    return { kind: 'unknown' }
  if (hermesToolOutcome(row))
    return { kind: 'tool_result' }
  if (hermesToolRequest(row)) {
    return retainedRowIsFinal(input.completion)
      ? { kind: 'tool_result' }
      : { kind: 'tool_use' }
  }
  const type = pickString(row, 'type')
  if (!type && !row.role && typeof row.content === 'string') {
    return row.planExecution === true
      ? { kind: 'plan_execution' }
      : { kind: 'user_content' }
  }
  if (TURN_END_EVENTS.has(type))
    return { kind: 'result_divider' }
  if (HERMES_NOTICE_TYPES.has(type))
    return notification([row], 'hidden')
  return { kind: 'unknown' }
}
