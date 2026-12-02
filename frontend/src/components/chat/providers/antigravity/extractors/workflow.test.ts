import type { AntigravityStep } from './toolCommon'
import { describe, expect, it } from 'vitest'
import { antigravityWorkflowRequest, antigravityWorkflowResult } from './workflow'

function workflowStep(args: Record<string, unknown>, contentBlocks: unknown[] = []): AntigravityStep {
  return {
    type: 'CORTEX_STEP_TYPE_GENERIC',
    status: 'CORTEX_STEP_STATUS_DONE',
    metadata: {},
    toolCall: { id: 'workflow-call', name: 'run_workflow' },
    args,
    raw: {
      generic: {
        args,
        result: {
          stepRenderInfo: { contentBlocks },
        },
      },
    },
  }
}

function card(conversationId: string, title: string): Record<string, unknown> {
  return {
    agent: { conversationId, title, subtitle: 'self' },
  }
}

describe('antigravityWorkflowRequest', () => {
  it('reads the goal, and the inline script as preformatted text', () => {
    expect(antigravityWorkflowRequest(workflowStep({ Description: ' Review the change ', Script: 'print(1)', Cwd: '/work' }))).toEqual({
      description: 'Review the change',
      agentType: 'workflow',
      prompt: 'print(1)',
      promptLabel: 'Script',
      promptFormat: 'pre',
      metadata: [
        { label: 'Working directory', value: '/work', path: true },
      ],
    })
  })

  it('states the script file of a workflow with no inline script', () => {
    const request = antigravityWorkflowRequest(workflowStep({ Description: 'Review', ScriptPath: '/work/.tmp/review.py' }))
    expect(request.prompt).toBe('')
    expect(request.metadata).toEqual([
      { label: 'Script file', value: '/work/.tmp/review.py', path: true },
    ])
  })

  it('shows the inline script, not the script file, of a workflow that states both', () => {
    const request = antigravityWorkflowRequest(workflowStep({ Description: 'Review', Script: 'print(1)', ScriptPath: '/work/.tmp/review.py' }))
    expect(request.prompt).toBe('print(1)')
    expect(request).not.toHaveProperty('metadata')
  })

  it('names a workflow with no description by its kind', () => {
    const request = antigravityWorkflowRequest(workflowStep({}))
    expect(request.description).toBe('Workflow')
    expect(request).not.toHaveProperty('metadata')
  })
})

describe('antigravityWorkflowResult', () => {
  it('reads one launched agent for each card, with the outcome and the report that the log states', () => {
    const step = workflowStep({ Description: 'Verify' }, [
      {
        step: {
          renderInfo: {
            titleParts: [
              { text: 'Workflow script' },
            ],
          },
        },
      },
      { markdown: '### Phase 2' },
      card('agent-1', 'Verify G01 (ChatView.tsx:1825)'),
      card('agent-2', 'Verify G02'),
      card('agent-3', 'Verify G03'),
      card('agent-4', 'Verify G04'),
      card('agent-5', 'Verify G05'),
    ])
    const log = [
      'Workflow "Verify" completed.',
      'Logs:',
      '- [agent:self] Verify G01 (ChatView.tsx:1825): done (agent-1): "No defect found."',
      '- [agent:self] Verify G02: done (agent-2): {"verdict": "REFUTED"}',
      '- [agent:self] Verify G03: error (agent-3): agent "agent-3": the agent ended without calling finish',
      '- [agent:self] Verify G04: running (agent-4)',
      '- [agent:self] Verify G05: paused (agent-5)',
    ].join('\n')
    expect(antigravityWorkflowResult(step, log)).toEqual({
      agents: [
        {
          description: 'Verify G01 (ChatView.tsx:1825)',
          registryKey: 'agent-1',
          agentId: 'agent-1',
          outcome: 'completed',
          metadata: [],
          body: 'No defect found.',
        },
        {
          description: 'Verify G02',
          registryKey: 'agent-2',
          agentId: 'agent-2',
          outcome: 'completed',
          metadata: [],
          body: '```json\n{\n  "verdict": "REFUTED"\n}\n```',
        },
        {
          description: 'Verify G03',
          registryKey: 'agent-3',
          agentId: 'agent-3',
          outcome: 'failed',
          metadata: [],
          body: 'agent "agent-3": the agent ended without calling finish',
        },
        {
          description: 'Verify G04',
          registryKey: 'agent-4',
          agentId: 'agent-4',
          outcome: 'running',
          metadata: [],
          body: '',
        },
        // A state that the table does not know stays the runtime's own word.
        {
          description: 'Verify G05',
          registryKey: 'agent-5',
          agentId: 'agent-5',
          statusLabel: 'paused',
          outcome: 'unknown',
          metadata: [],
          body: '',
        },
      ],
    })
  })

  it.each(['constructor', 'toString', '__proto__'])('reads the state word %s as an unknown state, not as an inherited member', (state) => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('agent-1', 'One'),
    ]), `- [agent:self] One: ${state} (agent-1)`)
    expect(result?.agents[0]?.outcome).toBe('unknown')
  })

  it('leaves the outcome to the registry for an agent that the log does not state', () => {
    // A killed workflow writes no log.
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('agent-1', 'Verify G01'),
    ]), '')
    expect(result?.agents).toEqual([
      {
        description: 'Verify G01',
        registryKey: 'agent-1',
        agentId: 'agent-1',
        outcome: 'unknown',
        metadata: [],
        body: '',
      },
    ])
  })

  it.each([
    ['a canceled agent', 'canceled', 'stopped'],
    ['a cancelled agent', 'Cancelled', 'stopped'],
  ] as const)('reads %s as stopped', (_name, state, outcome) => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('agent-1', 'One'),
    ]), `- [agent:self] One: ${state} (agent-1)`)
    expect(result?.agents[0]?.outcome).toBe(outcome)
  })

  it('skips every block that names no agent', () => {
    const step = workflowStep({}, [
      'not an object',
      { agent: 'not an object' },
      {
        agent: { title: 'No conversation' },
      },
      {
        agent: { conversationId: 7, title: 'Not a string' },
      },
      card('agent-1', 'Readable'),
    ])
    expect(antigravityWorkflowResult(step, '')?.agents.map(agent => agent.agentId)).toEqual(['agent-1'])
  })

  it.each([
    [
      'no render info',
      {
        generic: { result: {} },
      },
    ],
    [
      'no result',
      { generic: {} },
    ],
    ['no generic payload', {}],
    [
      'content blocks that are not a list',
      {
        generic: {
          result: {
            stepRenderInfo: { contentBlocks: 'none' },
          },
        },
      },
    ],
  ])('states no launch for a step with %s', (_name, raw) => {
    expect(antigravityWorkflowResult({
      ...workflowStep({}),
      raw,
    }, '')).toBeUndefined()
  })
})
