import type { MockModelRule } from '../helpers/mockModelScript'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { createGoalToolCall } from '../helpers/providerToolCalls'

/** The reason that LeapMux states for the pause that Grok Build 2.0 makes after three rounds without a tool call. */
export const GROK_GOAL_AUTO_PAUSE_DETAIL = 'auto-paused after 3 rounds in a row without a tool call'

/** The words of the goal skill that Grok Build 2.0 attaches to a `/goal <objective>` prompt. */
const GROK_GOAL_SKILL = 'Skill Name: goal'

/**
 * Answer the turn that `/goal <objective>` starts on Grok Build 2.0.15.
 *
 * The prompt attaches Grok's goal skill, which tells the model to call `CreateGoal` once with the objective. Grok
 * creates no goal without that call. The model then ends the turn with a short answer, and Grok starts the goal's own
 * rounds, each a turn of its own that opens with `<system_notification source="goal">`.
 *
 * Every later request of the session repeats the skill in its history, so each rule also states the last message:
 * the `/goal` query for the call, and the result of the call for the answer. The call states the objective that the
 * query holds, as the skill asks.
 */
export function grokGoalSkillRules(marker: string): MockModelRule[] {
  return [
    {
      name: `grok-goal-create-${marker}`,
      priority: 'high',
      once: true,
      when: {
        body: [GROK_GOAL_SKILL, marker],
        lastMessage: { role: 'user', text: '<user_query>\\s*/goal\\s' },
      },
      respond: {
        captures: { objective: '<user_query>\\s*/goal\\s([\\s\\S]+?)\\s*</user_query>' },
        toolCalls: [
          createGoalToolCall(AgentProvider.GROK_BUILD, `grok-goal-create-${marker}`, '{{objective}}'),
        ],
      },
    },
    {
      name: `grok-goal-armed-${marker}`,
      priority: 'high',
      once: true,
      when: {
        body: [GROK_GOAL_SKILL, marker],
        lastMessage: { role: 'tool', text: 'Goal created' },
      },
      respond: { text: 'The goal is armed.' },
    },
  ]
}
