import type { ParsedMessageContent } from '~/lib/messageParser'
import type { ContextUsageInfo } from '~/models/agentSession'
import { HERMES_EVENT } from '~/generated/contracts/hermes-protocol'
import { pickObject } from '~/lib/jsonPick'
import { tokenCount } from '../../model/notification'
import { hermesEventPayload } from './protocol'

/**
 * The size of the context at the end of a turn. Hermes states no token kinds for the
 * current context: its other counters are totals of the session.
 */
export function hermesContextUsage(parsed: ParsedMessageContent): ContextUsageInfo | null {
  const usage = pickObject(hermesEventPayload(parsed.parentObject, HERMES_EVENT.MessageComplete), 'usage')
  const contextTokens = tokenCount(usage?.context_used)
  if (contextTokens === undefined)
    return null
  const contextWindow = tokenCount(usage?.context_max)
  return {
    inputTokens: 0,
    cacheCreationInputTokens: 0,
    cacheReadInputTokens: 0,
    contextTokens,
    ...(contextWindow
      ? { contextWindow }
      : {}),
  }
}
