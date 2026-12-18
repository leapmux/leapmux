import { describe, expect, it } from 'vitest'
import { matchesRequest, systemText } from '../helpers/mockModelScript'
import { MUSE_REVIEWER_INSTRUCTIONS, museReviewRule } from './autoReview'

/** A Chat Completions request with one system row and one user row. */
function chatRequest(system: string, user = 'Run the command.') {
  return {
    protocol: 'openai-chat-completions' as const,
    body: {
      model: 'muse-spark-1.2',
      messages: [
        { role: 'system', content: system },
        { role: 'user', content: user },
      ],
    },
  }
}

function matches(rule: ReturnType<typeof museReviewRule>, request: ReturnType<typeof chatRequest>): boolean {
  return matchesRequest(rule.when, {
    ...request,
    systemText: systemText(request.protocol, request.body),
    userText: '',
  })
}

const REVIEW = `${MUSE_REVIEWER_INSTRUCTIONS} that a coding agent wants to run.`

describe('museReviewRule', () => {
  it('answers the review model with the verdict through its native tool', () => {
    const rule = museReviewRule('review', { outcome: 'escalate', rationale: 'Ask the user.' })
    expect(rule.name).toBe('review')
    expect(rule.respond.toolCalls).toEqual([
      {
        id: 'muse-review-escalate',
        name: 'submit_approval_assessment',
        namespace: 'muse',
        arguments: {
          outcome: 'escalate',
          rationale: 'Ask the user.',
          risk_level: 'high',
          user_authorization: 'unknown',
        },
      },
    ])
  })

  it('states a low risk and a high authorization for an approval', () => {
    const rule = museReviewRule('review', { outcome: 'approve', rationale: 'The user asked for it.' })
    expect(rule.respond.toolCalls?.[0]?.arguments).toMatchObject({ risk_level: 'low', user_authorization: 'high' })
  })

  it('matches a review request and not a turn of the agent', () => {
    const rule = museReviewRule('review', { outcome: 'approve', rationale: 'The user asked for it.' })
    expect(matches(rule, chatRequest(REVIEW))).toBe(true)
    expect(matches(rule, chatRequest('You are Muse, a coding agent.'))).toBe(false)
  })

  it('matches only the review of the stated action', () => {
    const rule = museReviewRule('review', { outcome: 'approve', rationale: 'The user asked for it.' }, 'second-file')
    expect(matches(rule, chatRequest(REVIEW, 'echo hi > second-file.txt'))).toBe(true)
    expect(matches(rule, chatRequest(REVIEW, 'echo hi > first-file.txt'))).toBe(false)
  })

  it('refuses an empty name, an empty rationale, and a blank action', () => {
    expect(() => museReviewRule(' ', { outcome: 'approve', rationale: 'Fine.' })).toThrow('needs a name')
    expect(() => museReviewRule('review', { outcome: 'approve', rationale: ' ' })).toThrow('needs a rationale')
    expect(() => museReviewRule('review', { outcome: 'approve', rationale: 'Fine.' }, ' ')).toThrow('nonblank action')
  })
})
