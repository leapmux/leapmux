import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { OPENCODE_PLAN_REMINDER, openCodePlanIsActive } from './settingsScenario'

function request(...messages: string[]): MockModelRequestRecord {
  return {
    protocol: 'openai-chat-completions',
    path: '/v1/chat/completions',
    body: {
      messages: messages.map(content => ({ role: 'user', content })),
    },
  }
}

describe('openCodePlanIsActive', () => {
  it('reads the native reminder before the latest user prompt', () => {
    expect(openCodePlanIsActive(request(OPENCODE_PLAN_REMINDER, 'Reply once.'))).toBe(true)
  })

  // OpenCode 2.5.1 keeps the system prompt of the Plan turn for its prompt cache, and states the switch back to Build
  // in a system update of the next user message (`unselected` in packages/core/src/plugin/plan.ts).
  it('reads the system update that leaves Plan after a system prompt that still holds the Plan reminder', () => {
    const native: MockModelRequestRecord = {
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: {
        messages: [
          { role: 'system', content: `Help the user.\n\n${OPENCODE_PLAN_REMINDER} Discuss the plan with the user directly in the conversation.` },
          { role: 'user', content: 'Plan once.' },
          { role: 'assistant', content: 'Planned.' },
          { role: 'user', content: '<system-update>\nYou are no longer the Plan agent, so you are NO LONGER in Plan mode. The previous Plan restrictions no longer apply.\n</system-update>' },
          { role: 'user', content: 'Reply once.' },
        ],
      },
    }
    expect(openCodePlanIsActive(native)).toBe(false)
  })

  it('honors the latest reminder while keeping the previous conversation', () => {
    const leave = 'You are no longer the Plan agent, so you are NO LONGER in Plan mode.'
    expect(openCodePlanIsActive(request(OPENCODE_PLAN_REMINDER, leave, 'Reply once.'))).toBe(false)
    expect(openCodePlanIsActive(request(OPENCODE_PLAN_REMINDER, leave, OPENCODE_PLAN_REMINDER, 'Reply once.'))).toBe(true)
    expect(openCodePlanIsActive(request('Reply once.'))).toBe(false)
  })
})
