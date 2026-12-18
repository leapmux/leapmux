import type { MockModelRule } from '../helpers/mockModelScript'

/**
 * The sentence that opens the instructions of every review request of Muse Code 1.5.0.
 * No turn of the agent holds it, so a rule that matches it answers the review model and
 * never the agent.
 */
export const MUSE_REVIEWER_INSTRUCTIONS = 'You are judging one planned coding-agent action'

/** The LeapMux permission mode of the Smart preset for Muse. */
export const MUSE_AUTO_REVIEW_MODE = 'permissionMode-autoReview'

/** The verdict that the review model submits through `muse.submit_approval_assessment`. */
export interface MuseReviewVerdict {
  outcome: 'approve' | 'escalate' | 'refuse'
  rationale: string
}

/**
 * A rule that answers each review request with one verdict. The review request quotes the
 * transcript of the agent, which holds the marked prompt, so it reaches the script of the
 * test.
 *
 * `action` limits the rule to the review requests whose body matches it, such as a file
 * name in the command under review. The request of a later review quotes the earlier
 * actions too, so a test registers the rule of the later action first.
 */
export function museReviewRule(name: string, verdict: MuseReviewVerdict, action?: string): MockModelRule {
  if (name.trim() === '')
    throw new Error('A Muse review rule needs a name.')
  if (verdict.rationale.trim() === '')
    throw new Error('A Muse review verdict needs a rationale.')
  if (action !== undefined && action.trim() === '')
    throw new Error('A Muse review rule needs a nonblank action pattern.')
  return {
    name,
    when: {
      system: MUSE_REVIEWER_INSTRUCTIONS,
      ...(action === undefined
        ? {}
        : { body: action }),
    },
    respond: {
      toolCalls: [
        {
          id: `muse-review-${verdict.outcome}`,
          name: 'submit_approval_assessment',
          namespace: 'muse',
          arguments: {
            outcome: verdict.outcome,
            rationale: verdict.rationale,
            risk_level: verdict.outcome === 'approve'
              ? 'low'
              : 'high',
            user_authorization: verdict.outcome === 'approve'
              ? 'high'
              : 'unknown',
          },
        },
      ],
    },
  }
}
