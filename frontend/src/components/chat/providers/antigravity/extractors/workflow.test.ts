import type { AntigravityStep } from './toolCommon'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { antigravityStep } from './toolCommon'
import { antigravityWorkflowRequest, antigravityWorkflowResult } from './workflow'

/** A finished `run_workflow` step with the arguments and the rest of its native payload, as the parser reads it. */
function parsedWorkflowStep(args: Record<string, unknown>, payload: Record<string, unknown>, metadata: Record<string, unknown> = {}): AntigravityStep {
  const step = antigravityStep({
    type: 'CORTEX_STEP_TYPE_GENERIC',
    status: 'CORTEX_STEP_STATUS_DONE',
    metadata: {
      ...metadata,
      toolCall: {
        id: 'workflow-call',
        name: 'run_workflow',
        argumentsJson: JSON.stringify(args),
      },
    },
    ...payload,
  })
  if (!step)
    throw new Error('The workflow step does not parse.')
  return step
}

function workflowStep(args: Record<string, unknown>, contentBlocks: unknown[] = [], metadata: Record<string, unknown> = {}): AntigravityStep {
  return parsedWorkflowStep(args, {
    generic: {
      args,
      result: {
        stepRenderInfo: { contentBlocks },
      },
    },
  }, metadata)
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
      agentType: 'Workflow',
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

  it('names a workflow with no description by its kind, which it then states once', () => {
    const request = antigravityWorkflowRequest(workflowStep({ Description: '  ' }))
    expect(request.description).toBe('Workflow')
    expect(request).not.toHaveProperty('agentType')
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
          body: '```json\n{"verdict": "REFUTED"}\n```',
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
      launchOutput: log,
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

  it('reads a line by the cascade ID that its own entry states, not by one that another report quotes', () => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('conv-a', 'A'),
      card('conv-b', 'B'),
    ]), [
      '- [agent:self] A: done (conv-a): "duplicate of (conv-b)"',
      '- [agent:self] B: error (conv-b): crashed',
    ].join('\n'))
    expect(result?.agents.map(agent => [
      agent.agentId,
      agent.outcome,
      agent.body,
    ])).toEqual([
      [
        'conv-a',
        'completed',
        'duplicate of (conv-b)',
      ],
      [
        'conv-b',
        'failed',
        'crashed',
      ],
    ])
  })

  // A report can span lines, and so can a message that the script logs, whose line format no recording shows. The
  // reader keeps the first line of a report, and the whole text stays with the launch.
  it('keeps the first line of a report that spans lines, and the whole text as the launch output', () => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('conv-a', 'A'),
      card('conv-b', 'B'),
    ]), [
      '- [agent:self] A: done (conv-a): "ok"',
      '- [agent:self] B: error (conv-b): first',
      '  second',
    ].join('\n'))
    expect(result?.agents[1]?.body).toBe('first')
    expect(result?.launchOutput).toContain('  second')
  })

  it('keeps each token of a JSON report, so a large number keeps its digits', () => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('conv-a', 'A'),
    ]), '- [agent:self] A: done (conv-a): {"id": 9007199254740993, "2": "b", "1": "a"}')
    expect(result?.agents[0]?.body).toBe('```json\n{"id": 9007199254740993, "2": "b", "1": "a"}\n```')
  })

  it.each([
    ['0', '```json\n0\n```'],
    ['false', '```json\nfalse\n```'],
    ['null', ''],
    ['"  "', ''],
  ])('formats the report %s as the finish call formats the same value', (report, body) => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('conv-a', 'A'),
    ]), `- [agent:self] A: done (conv-a): ${report}`)
    expect(result?.agents[0]?.body).toBe(body)
  })

  it('skips the card of the cascade that ran the workflow', () => {
    const result = antigravityWorkflowResult(workflowStep({}, [
      card('parent-cascade', 'The workflow itself'),
      card('conv-a', 'A'),
    ], {
      sourceTrajectoryStepInfo: { cascadeId: 'parent-cascade' },
    }), '')
    expect(result?.agents.map(agent => agent.agentId)).toEqual(['conv-a'])
  })
})

interface WorkflowAgentsCase {
  why: string
  generic?: unknown
  agents: { conversationId: string, title: string }[]
}

/**
 * The browser half of `testdata/antigravity_workflow_agents_conformance.json`. The Worker suite replays the same file
 * against its own reader, so the transcript draws exactly the agents that the Worker opens.
 */
describe('antigravity workflow agent conformance', () => {
  const fixturePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../../../../testdata/antigravity_workflow_agents_conformance.json')
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as { cases: WorkflowAgentsCase[] }

  // A fixture that loads no case would pass while it asserts nothing.
  it('loads the shared fixture', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
  })

  it.each(fixture.cases)('$why', (c) => {
    const result = antigravityWorkflowResult(parsedWorkflowStep({}, 'generic' in c
      ? { generic: c.generic }
      : {}), '')
    expect(result === undefined).toBe(c.agents.length === 0)
    expect(result?.agents.map(agent => ({ conversationId: agent.registryKey, title: agent.description })) ?? []).toEqual(c.agents)
  })
})
