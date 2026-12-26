import { describe, expect, it, vi } from 'vitest'
import { ANTIGRAVITY_FRAME, ANTIGRAVITY_STEP_TYPE } from '~/generated/contracts/antigravity-protocol'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { classifyAntigravityMessage } from './classification'
import { antigravityExtractRow } from './extractors/row'
import { antigravitySpanRole } from './spanRole'

function input(parentObject: Record<string, unknown>) {
  return { parentObject, wrapper: undefined } as never
}

describe('classifyAntigravityMessage', () => {
  it('classifies every member of a notification thread', () => {
    const first = { type: 'settings_changed', changes: {} }
    const second = { type: 'pending_requests_approved' }
    expect(classifyAntigravityMessage({
      parentObject: first,
      wrapper: {
        messages: [first],
      },
    } as never).kind).toBe('hidden')
    expect(classifyAntigravityMessage({
      parentObject: first,
      wrapper: {
        messages: [first, second],
      },
    } as never)).toMatchObject({
      kind: 'notification',
      entries: [
        { kind: 'text', text: 'Bypass permissions approved the pending requests.' },
      ],
    })
  })

  it('classifies steps, interactions and turn ends', () => {
    expect(classifyAntigravityMessage(input({ name: ANTIGRAVITY_FRAME.TurnEnd })).kind).toBe('result_divider')
    expect(classifyAntigravityMessage(input({ name: ANTIGRAVITY_FRAME.Interaction, modelRequest: {} })).kind).toBe('notification')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: 'text' },
    })).kind).toBe('assistant_text')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: 'answer', thinking: 'reasoning' },
    })).kind).toBe('assistant_text')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: ' ', response: 'fallback answer' },
    })).kind).toBe('assistant_text')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { thinking: 'reasoning' },
    })).kind).toBe('assistant_thinking')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: {
        toolCalls: [
          { id: 'call_1', name: 'run_command', argumentsJson: '{}' },
        ],
        stopReason: 'STOP_REASON_STOP_PATTERN',
      },
    })).kind).toBe('hidden')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: ' \t', response: '\uFEFF', thinking: '\n' },
    })).kind).toBe('hidden')
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
    })).kind).toBe('hidden')
    expect(classifyAntigravityMessage(input({ type: ANTIGRAVITY_STEP_TYPE.RunCommand, status: 'CORTEX_STEP_STATUS_RUNNING' })).kind).toBe('tool_use')
    expect(classifyAntigravityMessage(input({ type: ANTIGRAVITY_STEP_TYPE.RunCommand, status: 'CORTEX_STEP_STATUS_DONE' })).kind).toBe('tool_result')
    expect(classifyAntigravityMessage(input({ type: ANTIGRAVITY_STEP_TYPE.UserInput })).kind).toBe('user_content')
    expect(classifyAntigravityMessage(input({ type: ANTIGRAVITY_STEP_TYPE.SystemMessage })).kind).toBe('hidden')
    const status = { type: 'agent_status', text: 'Extension X announced Y' }
    expect(classifyAntigravityMessage({
      parentObject: status,
      wrapper: {
        messages: [status],
      },
    } as never).kind).toBe('notification')
    expect(classifyAntigravityMessage(input({ type: 'CORTEX_STEP_TYPE_FUTURE', status: 'CORTEX_STEP_STATUS_DONE' })).kind).toBe('tool_result')
  })

  it.each(['manual', 'auto'])('renders the stored compaction trigger %s', (trigger) => {
    const checkpoint = {
      type: ANTIGRAVITY_STEP_TYPE.Checkpoint,
      ...(trigger === 'manual'
        ? { trigger }
        : {}),
    }
    expect(classifyAntigravityMessage(input(checkpoint))).toMatchObject({
      kind: 'notification',
      entries: [
        {
          kind: 'compaction',
          phase: 'end',
          detail: { trigger },
        },
      ],
    })
  })

  // When a turn ends while a step runs, the Worker stores the open step again with a
  // completion, as the closing row. That copy is the final row of its call.
  it.each([MessageCompletion.COMPLETE, MessageCompletion.INTERRUPTED])('classifies the closing copy of an open step as a result, with completion %s', (completion) => {
    expect(classifyAntigravityMessage({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.RunCommand, status: 'CORTEX_STEP_STATUS_RUNNING' },
      wrapper: undefined,
      completion,
    } as never).kind).toBe('tool_result')
  })

  it('classifies a web search step as tool_use while running and tool_result when done', () => {
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.SearchWeb,
      status: 'CORTEX_STEP_STATUS_RUNNING',
    }))).toEqual({ kind: 'tool_use' })
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.SearchWeb,
      status: 'CORTEX_STEP_STATUS_DONE',
    }))).toEqual({ kind: 'tool_result' })
  })

  it('classifies goal-marker-only planner steps as hidden or assistant_thinking', () => {
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: '  <!-- GOAL_COMPLETE -->  ' },
    }))).toEqual({ kind: 'hidden' })
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: { modifiedResponse: '<!-- GOAL_CANCELLED -->' },
    }))).toEqual({ kind: 'hidden' })
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: {
        modifiedResponse: '  <!-- GOAL_COMPLETE -->  ',
        thinking: 'Checked tests.',
      },
    }))).toEqual({ kind: 'assistant_thinking' })
    expect(classifyAntigravityMessage(input({
      type: ANTIGRAVITY_STEP_TYPE.PlannerResponse,
      plannerResponse: {
        modifiedResponse: '<!-- GOAL_COMPLETE -->',
        response: 'raw fallback',
      },
    }))).toEqual({ kind: 'hidden' })
  })
})

describe('antigravityExtractRow', () => {
  it('reads the original child prompt from native user input', () => {
    expect(antigravityExtractRow({
      category: { kind: 'user_content' },
      resolved: {
        parentObject: {
          userInput: {
            items: [
              { text: 'first part' },
              { text: 'second part' },
            ],
          },
        },
      },
    } as never)).toEqual({
      kind: 'user',
      text: 'first part\nsecond part',
      attachments: [],
    })
  })
})

describe('antigravitySpanRole', () => {
  it('opens a span for a tool and none for a planner step', () => {
    expect(antigravitySpanRole({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.RunCommand, status: 'CORTEX_STEP_STATUS_RUNNING' },
    } as never)).toBe('request')
    expect(antigravitySpanRole({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.PlannerResponse, status: 'CORTEX_STEP_STATUS_DONE' },
    } as never)).toBe('other')
  })

  it('places the closing copy of an open step on the result side', () => {
    expect(antigravitySpanRole({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.RunCommand, status: 'CORTEX_STEP_STATUS_RUNNING' },
      completion: MessageCompletion.COMPLETE,
    } as never)).toBe('result')
  })

  it('maps a web search step to request while running and result when done', () => {
    expect(antigravitySpanRole({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.SearchWeb, status: 'CORTEX_STEP_STATUS_RUNNING' },
    } as never)).toBe('request')
    expect(antigravitySpanRole({
      parentObject: { type: ANTIGRAVITY_STEP_TYPE.SearchWeb, status: 'CORTEX_STEP_STATUS_DONE' },
    } as never)).toBe('result')
  })
})

describe('antigravity metadata extraction', () => {
  it('does not parse tool arguments during classification and span detection', () => {
    const argumentsJson = JSON.stringify({
      Content: 'distinct large content'.repeat(1000),
    })
    const parsed = {
      parentObject: {
        type: 'CORTEX_STEP_TYPE_CODE_ACTION',
        status: 'CORTEX_STEP_STATUS_RUNNING',
        metadata: {
          toolCall: { name: 'write_file', argumentsJson },
        },
      },
    }
    const parse = vi.spyOn(JSON, 'parse')
    try {
      expect(classifyAntigravityMessage(parsed as never).kind).toBe('tool_use')
      expect(antigravitySpanRole(parsed as never)).toBe('request')
      expect(parse.mock.calls.filter(args => args[0] === argumentsJson)).toHaveLength(0)
    }
    finally { parse.mockRestore() }
  })

  it('reads the initial native agent message as a child prompt', () => {
    const parentObject = {
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        agentMessage: {
          content: 'initial child task',
          sourceMetadata: {
            tool: {
              toolCall: { name: 'invoke_subagent' },
            },
          },
        },
      },
    }
    expect(classifyAntigravityMessage(input(parentObject)).kind).toBe('user_content')
    expect(antigravityExtractRow({
      category: { kind: 'user_content' },
      resolved: { parentObject },
    } as never)).toEqual({ kind: 'user', text: 'initial child task', attachments: [] })
    expect(classifyAntigravityMessage(input({
      ...parentObject,
      systemMessage: {
        agentMessage: { content: 'hidden', hideFromUser: true },
      },
    })).kind).toBe('hidden')
  })
  it('keeps a wrapped initial child prompt on the user-content path', () => {
    const parentObject = {
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        agentMessage: {
          content: 'initial task',
          sourceMetadata: {
            tool: {
              toolCall: { name: 'invoke_subagent' },
            },
          },
        },
      },
    }
    expect(classifyAntigravityMessage({
      parentObject,
      wrapper: {
        messages: [parentObject],
      },
    } as never).kind).toBe('user_content')
  })

  it('classifies a task_notification with terminal renderInfo as a notification and respects hideFromUser', () => {
    const taskNotification = {
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        renderInfo: {
          title: 'Tests finished',
          contentBlocks: [
            {
              terminal: {
                command: 'bun test',
                cwd: '/repo',
                exitCode: 0,
                output: 'ok\n',
              },
            },
          ],
        },
      },
    }
    expect(classifyAntigravityMessage(input(taskNotification))).toEqual({
      kind: 'notification',
      entries: [
        {
          kind: 'command-output',
          title: 'Tests finished',
          command: 'bun test',
          cwd: '/repo',
          result: { output: 'ok\n', exitCode: 0 },
        },
      ],
    })
    expect(classifyAntigravityMessage(input({
      ...taskNotification,
      systemMessage: {
        ...taskNotification.systemMessage,
        agentMessage: { hideFromUser: true, content: 'hidden' },
      },
    }))).toEqual({ kind: 'hidden' })
  })
})
