import type { MessageCategory } from '../../messageClassifier'
import type { ResolvedMessageContent } from '../../rowExtractionTypes'
import type { ClassificationInput } from '../capabilities'
import type { ToolSpanRole } from '~/lib/messageSpan'
import { MUSE_ITEM_KIND, MUSE_METHOD } from '~/generated/contracts/muse-protocol'
import { notificationClassifierFor } from '../../notificationClassification'
import { museNativeParentInput } from './delivery'
import { museNotificationEntry } from './extractors/notification'
import { museReviewVerdictEntry } from './extractors/review'
import { museItemLifecycle } from './extractors/toolCommon'
import { museViewProjectionUnavailable } from './projection'
import { museItem, museItemText } from './protocol'

export function classifyMuseMessage(input: ClassificationInput): MessageCategory {
  const payload = input.parentObject
  if (museViewProjectionUnavailable(payload, input.supplementalContent))
    return { kind: 'hidden' }
  const notification = notificationClassifierFor(input.agentProvider, museNotificationEntry)
  if (input.wrapper)
    return notification(input.wrapper.messages, 'hidden')
  if (!payload)
    return { kind: 'unknown' }
  if (museNativeParentInput(payload, input.supplementalContent, input.agentSessionId) !== undefined)
    return { kind: 'user_content' }
  if (!payload.method && typeof payload.content === 'string') {
    return payload.planExecution === true
      ? { kind: 'plan_execution' }
      : { kind: 'user_content' }
  }
  if (payload.method === MUSE_METHOD.TurnCompleted)
    return { kind: 'result_divider' }
  if (payload.method === MUSE_METHOD.TodoListChanged)
    return notification([payload], 'hidden')
  const item = museItem(payload)
  switch (item?.kind) {
    case MUSE_ITEM_KIND.AgentMessage:
      return museItemText(item)
        ? { kind: 'assistant_text' }
        : { kind: 'hidden' }
    case MUSE_ITEM_KIND.Reasoning:
      return museItemText(item)
        ? { kind: 'assistant_thinking' }
        : { kind: 'hidden' }
    case MUSE_ITEM_KIND.UserMessage:
      return { kind: 'user_content' }
    case MUSE_ITEM_KIND.ToolCall:
    case MUSE_ITEM_KIND.UserShell:
      return museItemLifecycle(item.status, input.completion).facts.rowFinal
        ? { kind: 'tool_result' }
        : { kind: 'tool_use' }
    case MUSE_ITEM_KIND.Workflow:
      return museItemLifecycle(item.status, input.completion).facts.rowFinal
        ? { kind: 'tool_result' }
        : { kind: 'unknown' }
    case MUSE_ITEM_KIND.Compaction:
      return notification([payload], 'hidden')
    case MUSE_ITEM_KIND.HookRun:
      return notification([payload])
    default: {
      // Only a standalone row carries the mark of a verdict. A notification thread
      // merges the supplements of its members, so its members draw no verdict.
      const verdict = museReviewVerdictEntry(payload, input.supplementalContent)
      if (verdict) {
        return {
          kind: 'notification',
          entries: [verdict],
        }
      }
      const entries = museNotificationEntry(payload)
      return entries.length
        ? { kind: 'notification', entries }
        : { kind: 'unknown' }
    }
  }
}

export function museSpanRole(parsed: ResolvedMessageContent): ToolSpanRole {
  if (museViewProjectionUnavailable(parsed.parentObject, parsed.supplementalContent))
    return 'other'
  const item = museItem(parsed.parentObject)
  if (!item || (item.kind !== MUSE_ITEM_KIND.ToolCall && item.kind !== MUSE_ITEM_KIND.UserShell))
    return 'other'
  return museItemLifecycle(item.status, parsed.completion).facts.rowFinal
    ? 'result'
    : 'request'
}
