import type { MockModelMatcher, MockModelPattern } from '../helpers/mockModelScript'

/**
 * The words that open the last user turn of a Grok Build subagent's own request.
 *
 * Grok Build 2.0.15 gives a subagent the system prompt of its parent, and opens the child's task with this reminder.
 * Only the own turn of the child states these words, so a rule that requires them takes no other request that carries
 * the same user text. The session title of the child carries the child prompt too, but the housekeeping title rule
 * has high priority and answers it first.
 */
export const GROK_SUBAGENT_REMINDER = '<system_reminder>\\s*You are running as a subagent under a parent agent\\b'

/** Match the own turn of a Grok Build child whose last user text matches `user`. */
export function grokChildTurn(user: MockModelPattern): MockModelMatcher {
  return {
    user: [
      GROK_SUBAGENT_REMINDER,
      ...(Array.isArray(user)
        ? user
        : [user]),
    ],
  }
}
