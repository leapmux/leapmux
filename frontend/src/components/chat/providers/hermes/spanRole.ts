import type { ResolvedMessageContent } from '../../rowExtractionTypes'
import type { ToolSpanRole } from '~/lib/messageSpan'
import { retainedRowIsFinal } from '../registry'
import { hermesToolOutcome, hermesToolRequest } from './protocol'

export function hermesSpanRole(parsed: ResolvedMessageContent): ToolSpanRole {
  if (hermesToolOutcome(parsed.parentObject))
    return 'result'
  if (!hermesToolRequest(parsed.parentObject))
    return 'other'
  return retainedRowIsFinal(parsed.completion)
    ? 'result'
    : 'request'
}

/** A stored result states no arguments. A live result repeats them. */
export function hermesNeedsRequest(parsed: ResolvedMessageContent): boolean {
  const outcome = hermesToolOutcome(parsed.parentObject)
  return outcome !== undefined && outcome.payload === undefined
}
