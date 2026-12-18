import { describe, expect, it } from 'vitest'
import { matchesRequest } from '../helpers/mockModelScript'
import { ZCODE_CHILD, zcodeChildReportRule } from './childScenario'

const task = 'Use Bash to run printf child-proof, then report its bytes.'
const reminder = '<system-reminder>\n<total_tokens>14999998 tokens left</total_tokens>\n</system-reminder>'

describe('ZCODE_CHILD', () => {
  it('matches the child prompt before the native token-budget reminder', () => {
    expect(matchesRequest(ZCODE_CHILD.childTask(task), {
      protocol: 'openai-chat-completions',
      systemText: '',
      userText: reminder,
      body: {
        messages: [
          { role: 'user', content: task },
          { role: 'user', content: reminder },
        ],
      },
    })).toBe(true)
  })
  it('keeps the parent tool arguments separate from child user prompts', () => {
    expect(matchesRequest(ZCODE_CHILD.childTask(task), {
      protocol: 'openai-chat-completions',
      systemText: '',
      userText: reminder,
      body: {
        messages: [
          { role: 'user', content: 'Spawn one child.' },
          {
            role: 'assistant',
            tool_calls: [
              {
                id: 'spawn',
                function: {
                  name: 'Agent',
                  arguments: JSON.stringify({ prompt: task }),
                },
              },
            ],
          },
          { role: 'user', content: reminder },
        ],
      },
    })).toBe(false)
  })
})

/** The last user text of the parent request that delivers a child report, as ZCode 4.2.0 sends it. */
function notificationRequest(spawnCallId: string): Parameters<typeof matchesRequest>[1] {
  const userText = [
    '<system-reminder>',
    '[SYSTEM NOTIFICATION - NOT USER INPUT]',
    'This is an automated background-task event, NOT a message from the user.',
    '',
    '<task-notification>',
    '<task-id>agent_1</task-id>',
    `<tool-use-id>${spawnCallId}</tool-use-id>`,
    '<output-file>/tmp/agents/agent_1/output.txt</output-file>',
    '<status>completed</status>',
    '<summary>Agent "Probe" finished</summary>',
    '<result>PONG</result>',
    '</task-notification>',
    '</system-reminder>',
  ].join('\n')
  return {
    protocol: 'openai-chat-completions',
    systemText: '',
    userText,
    body: {
      messages: [
        { role: 'user', content: userText },
      ],
    },
  }
}

describe('zcodeChildReportRule', () => {
  it('answers the parent turn that delivers the report of its own spawn', () => {
    const rule = zcodeChildReportRule('spawn-live-child')
    expect(matchesRequest(rule.when, notificationRequest('spawn-live-child'))).toBe(true)
    expect(rule.respond).toEqual({ text: 'The parent received the child report.' })
  })
  it('leaves the report of another spawn to its own rule', () => {
    expect(matchesRequest(zcodeChildReportRule('spawn-live-child').when, notificationRequest('spawn-live-child-2'))).toBe(false)
  })
  it('treats the call ID as text, not as a pattern', () => {
    expect(matchesRequest(zcodeChildReportRule('spawn.1').when, notificationRequest('spawnX1'))).toBe(false)
  })
  it('leaves a turn without a notification alone', () => {
    expect(matchesRequest(zcodeChildReportRule('spawn-live-child').when, {
      protocol: 'openai-chat-completions',
      systemText: '',
      userText: 'Spawn one subagent. spawn-live-child',
      body: {
        messages: [
          { role: 'user', content: 'Spawn one subagent. spawn-live-child' },
        ],
      },
    })).toBe(false)
  })
  it('refuses an empty call ID', () => {
    expect(() => zcodeChildReportRule(' ')).toThrow('needs the call ID of the spawn')
  })
  it('answers with the text that the caller states', () => {
    expect(zcodeChildReportRule('spawn-1', 'Noted.').respond).toEqual({ text: 'Noted.' })
  })
})
