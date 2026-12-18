import type { MockModelRule } from '../helpers/mockModelScript'
import { escapeRegExp } from '../../../src/lib/regexp'

/** The opening of the system prompt with which Hermes asks the model, after each turn, whether the goal holds. */
const JUDGE_SYSTEM = escapeRegExp('You are a strict judge evaluating whether an autonomous agent has achieved a user\'s stated goal.')

/** The opening of the prompt with which Hermes starts each later turn of a goal. */
export const CONTINUATION_PATTERN = escapeRegExp('[Continuing toward your standing goal]')

/** Answer the judge of Hermes. The judge reads the goal and the last answer, so one of them must hold the scenario marker. */
export function judgeRule(name: string, options: { verdict: 'continue' | 'done', answer: string, reason: string }): MockModelRule {
  return {
    name,
    priority: 'high',
    when: {
      system: JUDGE_SYSTEM,
      user: escapeRegExp(options.answer),
    },
    once: true,
    respond: {
      text: JSON.stringify({ verdict: options.verdict, reason: options.reason }),
    },
  }
}
