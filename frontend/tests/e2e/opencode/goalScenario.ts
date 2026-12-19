import type { MockModelRule } from '../helpers/mockModelScript'

/**
 * The start of the prompt that OpenCode's goal reviewer sends as the last user message
 * (packages/core/src/plugin/goal/judge.txt of OpenCode 2.5.1). The reviewer runs on the session's own model when the
 * session goes idle with an active goal, and it reads the whole transcript before this prompt.
 */
const REVIEWER_PROMPT = '^Stop acting as the assistant\\. You are now the reviewer for the session\'s goal\\.'

/** The verdicts that OpenCode's goal reviewer can give, as `packages/core/src/plugin/goal.ts` decodes them. */
export type OpenCodeGoalVerdict = 'done' | 'continue' | 'blocked' | 'paused'

/**
 * A rule that answers each review of the goal with one verdict, as the one line of JSON that the reviewer prompt asks
 * for. `once` limits the rule to one review.
 */
export function openCodeGoalReview(name: string, verdict: OpenCodeGoalVerdict, reason: string, options: { once?: true, nextStep?: string } = {}): MockModelRule {
  return {
    name,
    when: { user: REVIEWER_PROMPT },
    respond: {
      text: JSON.stringify({
        verdict,
        reason,
        ...(options.nextStep === undefined
          ? {}
          : { next_step: options.nextStep }),
      }),
    },
    ...(options.once
      ? { once: true }
      : {}),
  }
}
