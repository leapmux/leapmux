import { describe, expect, it } from 'vitest'
import { antigravityNotificationEntry } from './notification'

describe('antigravityNotificationEntry', () => {
  it.each([
    [
      { userErrorMessage: ' user ', shortError: ' short ' },
      'user\n\nshort',
    ],
    [
      { userErrorMessage: ' same ', shortError: 'same' },
      'same',
    ],
    [
      { modelErrorMessage: ' model ' },
      'model',
    ],
    [
      { fullError: ' full ' },
      'full',
    ],
    [
      { future: 'retained' },
      'Antigravity CLI reported an error.',
    ],
  ])('formats native error details %j', (error, text) => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_ERROR_MESSAGE',
      errorMessage: { error },
    })).toEqual([
      {
        kind: 'text',
        text: text === 'Antigravity CLI reported an error.'
          ? text
          : `Antigravity CLI reported an error: ${text}`,
      },
    ])
  })

  it('extracts structured terminal command output from task_notification renderInfo', () => {
    const entries = antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      status: 'CORTEX_STEP_STATUS_DONE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          content: 'Task id "conv/task-2041" finished with result:\nDuration: 15s\nCommand exited with code 0.\n\nCommand output:\nraw\nLog: file:///tmp/task-2041.log',
          sender: 'conv/task-2041',
          renderDetails: {
            messageTitle: 'Fallback title',
          },
          sourceMetadata: {
            tool: {
              toolCall: {
                name: 'run_command',
                argumentsJson: JSON.stringify({ CommandLine: 'bunx vitest run' }),
              },
            },
          },
        },
        renderInfo: {
          title: 'Run Vitest finished',
          contentBlocks: [
            {
              terminal: {
                command: 'cd frontend && bunx vitest run',
                cwd: '/Users/trustin/Workspaces/leapmux',
                exitCode: 0,
                output: ' \u001B[32m✓\u001B[0m |node| plan.test.ts\r\nEXIT: 0\r\n',
              },
            },
          ],
        },
      },
    })
    expect(entries).toEqual([
      {
        kind: 'command-output',
        title: 'Run Vitest finished',
        command: 'cd frontend && bunx vitest run',
        cwd: '/Users/trustin/Workspaces/leapmux',
        result: {
          output: ' \u001B[32m✓\u001B[0m |node| plan.test.ts\r\nEXIT: 0\r\n',
          exitCode: 0,
        },
      },
    ])
  })

  it('preserves nonzero exit code and empty output from terminal content blocks', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          content: 'Task finished',
          renderDetails: { messageTitle: 'Build failed' },
        },
        renderInfo: {
          contentBlocks: [
            {
              terminal: {
                command: 'make build',
                exitCode: 2,
                output: '',
              },
            },
          ],
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        title: 'Build failed',
        command: 'make build',
        result: {
          output: '',
          exitCode: 2,
        },
      },
    ])
  })

  it('attaches the renderInfo title only to the first of multiple terminal blocks', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: { content: 'done', sender: 'conv/task-1' },
        renderInfo: {
          title: 'Two commands finished',
          contentBlocks: [
            { note: 'ignored non-terminal block' },
            {
              terminal: { command: 'echo one', output: 'one\n', exitCode: 0 },
            },
            {
              terminal: {
                command: 'echo two',
                cwd: '/repo',
                output: 'two\n',
                exitCode: 1,
              },
            },
          ],
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        title: 'Two commands finished',
        command: 'echo one',
        result: { output: 'one\n', exitCode: 0 },
      },
      {
        kind: 'command-output',
        command: 'echo two',
        cwd: '/repo',
        result: { output: 'two\n', exitCode: 1 },
      },
    ])
  })

  it('falls back to parsing agentMessage content for run_command task_notification without renderInfo', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          sender: 'conv/task-9',
          renderDetails: { messageTitle: 'Test run finished' },
          content: [
            'Task id "conv/task-9" finished with result:',
            'Duration: 3s',
            'Command exited with code 1.',
            '',
            'Command output:',
            'FAIL src/a.test.ts',
            '',
            'Log: file:///tmp/task-9.log',
          ].join('\n'),
          sourceMetadata: {
            tool: {
              toolCall: {
                name: 'run_command',
                argumentsJson: JSON.stringify({ CommandLine: 'vitest run' }),
              },
            },
          },
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        title: 'Test run finished',
        command: 'vitest run',
        result: {
          output: 'FAIL src/a.test.ts',
          exitCode: 1,
        },
      },
    ])
  })

  it('handles run_command task_notification fallback with exit code and no Command output section', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          sender: 'conv/task-10',
          content: 'Task id "conv/task-10" finished with result:\nDuration: 1s\nCommand exited with code 0.',
          sourceMetadata: {
            tool: {
              toolCall: {
                name: 'run_command',
                argumentsJson: '{invalid',
              },
            },
          },
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        title: 'conv/task-10',
        result: {
          output: '',
          exitCode: 0,
        },
      },
    ])
  })

  it('keeps non-command task_notification and plain system messages as subagent reports', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          sender: 'timer-1',
          content: 'Timer fired.',
          sourceMetadata: {
            tool: {
              toolCall: { name: 'schedule' },
            },
          },
        },
      },
    })).toEqual([
      { kind: 'subagent-report', label: 'timer-1', text: 'Timer fired.' },
    ])
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        agentMessage: {
          sender: 'researcher',
          content: 'Found [row.ts](cci:7://file:///repo/row.ts:0:0-0:0) via [Peer](conversation://51d620af-a7ad-4eeb-8103-a4f2760d3312).\n\n<!-- GOAL_COMPLETE -->',
        },
      },
    })).toEqual([
      { kind: 'subagent-report', label: 'researcher', text: 'Found [row.ts](file:///repo/row.ts) via Peer (51d620af).' },
    ])
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        agentMessage: {
          sender: 'researcher',
          content: '  <!-- GOAL_COMPLETE -->  ',
        },
      },
    })).toEqual([])
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        agentMessage: {
          sender: 'researcher',
          content: 'Found the root cause.',
        },
      },
    })).toEqual([
      { kind: 'subagent-report', label: 'researcher', text: 'Found the root cause.' },
    ])
  })

  it('hides task_notification when hideFromUser is true even with terminal renderInfo', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          hideFromUser: true,
          content: 'hidden',
        },
        renderInfo: {
          title: 'Hidden task',
          contentBlocks: [
            {
              terminal: { command: 'echo secret', output: 'secret', exitCode: 0 },
            },
          ],
        },
      },
    })).toEqual([])
  })

  it('handles run_command task_notification fallback without exit line, negative exit code, empty content, and blank renderInfo title', () => {
    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          content: 'plain fallback output\n\nLog: file:///tmp/task-11.log',
          renderDetails: { messageTitle: 'Fallback message title' },
          sourceMetadata: {
            tool: {
              toolCall: {
                name: 'run_command',
                argumentsJson: '["not-an-object"]',
              },
            },
          },
        },
        renderInfo: {
          title: '   ',
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        title: 'Fallback message title',
        result: {
          output: 'plain fallback output',
        },
      },
    ])

    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          content: 'Command exited with code -1.',
          sourceMetadata: {
            tool: {
              toolCall: { name: 'run_command' },
            },
          },
        },
      },
    })).toEqual([
      {
        kind: 'command-output',
        result: {
          output: '',
          exitCode: -1,
        },
      },
    ])

    expect(antigravityNotificationEntry({
      type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
      systemMessage: {
        eventType: 'task_notification',
        agentMessage: {
          content: '',
          sourceMetadata: {
            tool: {
              toolCall: { name: 'run_command' },
            },
          },
        },
      },
    })).toEqual([])
  })
})
