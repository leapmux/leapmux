import type { ToolFailureFixture, ToolVocabularyCheck } from '~/test-support/toolVocabulary'
import { render } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { ToolMessage } from '~/components/chat/results/ToolMessage'
import { ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerRow, providerToolCall, toolRow } from '~/test-support/toolCallFixture'
import { describeToolFailureLadder, describeToolResultCorpus } from '~/test-support/toolResultCases'
import { fixturesOnTheUncategorizedKind, openingFrameOf } from '~/test-support/toolVocabulary'
import { antigravityToolKind } from './toolKinds'
import { ANTIGRAVITY_GENERIC_TOOLS, ANTIGRAVITY_TOOL_RESULTS } from './toolResults.fixtures'
import '~/components/chat/providers'

const KINDS: ToolVocabularyCheck = {
  names: Object.values(ANTIGRAVITY_TOOL),
  kindOf: antigravityToolKind,
  generic: ANTIGRAVITY_GENERIC_TOOLS,
  fallback: 'other',
}

function callOf(name: string) {
  const fixture = ANTIGRAVITY_TOOL_RESULTS.fixtures[name]
  return fixture === undefined
    ? null
    : providerToolCall(AgentProvider.ANTIGRAVITY_CLI, fixture.payload, fixture.options)
}
const failureCallOf = (fixture: ToolFailureFixture) => providerToolCall(AgentProvider.ANTIGRAVITY_CLI, fixture.payload, fixture.options)

function requestCallOf(name: string) {
  const fixture = ANTIGRAVITY_TOOL_RESULTS.fixtures[name]
  const frame = fixture === undefined
    ? null
    : openingFrameOf(fixture)
  return frame === null
    ? null
    : providerToolCall(AgentProvider.ANTIGRAVITY_CLI, frame, { role: 'request' })
}

describe('antigravity tool results', () => {
  it('keeps every fixture off the uncategorized kind but the documented one', () => {
    expect(fixturesOnTheUncategorizedKind(ANTIGRAVITY_TOOL_RESULTS, callOf).filter(name => !(name in ANTIGRAVITY_GENERIC_TOOLS))).toStrictEqual([])
  })

  describeToolResultCorpus(KINDS, ANTIGRAVITY_TOOL_RESULTS, callOf)
  describeToolFailureLadder(ANTIGRAVITY_TOOL_RESULTS, { callOf, failureCallOf, requestCallOf })

  it('renders a native refusal as declined rather than error', () => {
    const fixture = ANTIGRAVITY_TOOL_RESULTS.failures.find(candidate => candidate.status === 'declined')
    if (!fixture)
      throw new Error('The Antigravity refusal fixture is missing.')
    const call = failureCallOf(fixture)
    if (!call)
      throw new Error('The Antigravity refusal did not produce a tool call.')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)
    expect(container.textContent).toContain('Declined')
    expect(container.textContent).not.toContain('Error')
  })
  it.each([
    '{broken',
    'null',
    '[]',
    '0',
    '"scalar"',
  ])('retains malformed arguments through unsupported extraction: %s', (argumentsJson) => {
    expect(providerRow(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'bad', name: 'future', argumentsJson },
      },
    })).toBeNull()
  })

  it('retains unknown native payloads through unsupported extraction', () => {
    expect(providerRow(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_FUTURE',
      status: 'CORTEX_STEP_STATUS_DONE',
      futurePayload: { text: 'retain me' },
    })).toBeNull()
  })

  it.each([
    [
      'read_file',
      'CORTEX_STEP_TYPE_VIEW_FILE',
      { Path: '/p/a.ts' },
    ],
    [
      'run_command',
      'CORTEX_STEP_TYPE_RUN_COMMAND',
      { CommandLine: 'echo x' },
    ],
    [
      'edit_file',
      'CORTEX_STEP_TYPE_CODE_ACTION',
      { Path: '/p/a.ts', Target: 'x', Replacement: 'y' },
    ],
    [
      'write_file',
      'CORTEX_STEP_TYPE_CODE_ACTION',
      { Path: '/p/a.ts', Content: 'y' },
    ],
    [
      'invoke_subagent',
      'CORTEX_STEP_TYPE_INVOKE_SUBAGENT',
      { Prompt: 'task' },
    ],
    ['call_mcp_tool', 'CORTEX_STEP_TYPE_MCP_TOOL', {}],
    [
      'search_web',
      'CORTEX_STEP_TYPE_SEARCH_WEB',
      { query: 'LeapMux' },
    ],
  ])('retains generic output when %s has no structured result', (name, type, args) => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type,
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: {
          id: 'fallback',
          name,
          argumentsJson: JSON.stringify(args),
        },
      },
      generic: {
        result: { result: 'NATIVE_GENERIC_OUTPUT' },
      },
    })
    expect(JSON.stringify(call?.result)).toContain('NATIVE_GENERIC_OUTPUT')
  })
  it('renders a launched subagent as launched asynchronously rather than completed', () => {
    const call = callOf(ANTIGRAVITY_TOOL.InvokeSubagent)
    if (!call)
      throw new Error('The Antigravity subagent fixture did not produce a tool call.')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)
    expect(container.textContent).toContain('Agent "Researcher" launched asynchronously')
    expect(container.textContent).not.toContain('completed')
    const icons = [
      ...container.querySelectorAll('svg'),
    ].map(node => node.getAttribute('class') ?? '')
    expect(icons.some(name => name.includes('lucide-bot'))).toBe(true)
    expect(icons.some(name => name.includes('lucide-check'))).toBe(false)
  })

  // Every workflow agent ends with this step, in the shape an actual `finish` call stored. A step type that the
  // contract does not list draws no tool row, and the transcript then shows the raw frame as an unrecognized row.
  it('reads the finish step of a workflow agent as the report of its result', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_FINISH',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-finish', name: 'finish', argumentsJson: '{"result":"No defect found."}' },
        toolSource: 'CORTEX_COMPONENT_SOURCE_BUILTIN',
      },
      finish: {
        output: { arguments_json: '{"result":"No defect found."}' },
        outputString: '{"result":"No defect found."}',
      },
    })
    if (!call)
      throw new Error('The finish step drew no tool row.')
    expect(call.kind).toBe('report')
    expect(call.request).toEqual({
      payload: { result: 'No defect found.' },
    })
    expect(call.result).toEqual({ text: 'No defect found.', format: 'markdown' })
  })

  // The shape of an actual finished workflow step, which states its agents only in its agent cards.
  it('reads a finished workflow as the agents that its script launched', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Cwd":"/p","Description":"Run 2 agents","Script":"print(1)"}' },
      },
      generic: {
        args: { Cwd: '/p', Description: 'Run 2 agents', Script: 'print(1)' },
        result: {
          result: 'Workflow "Run 2 agents" completed.\nOutput:\nWORKFLOW RESULTS [\'Result A\']\nLogs:\n- [agent:self] Agent A: done (cascade-a): "Result A"\n- [agent:self] Agent B: error (cascade-b): the agent ended without calling finish',
          stepRenderInfo: {
            contentBlocks: [
              {
                step: {
                  renderInfo: {
                    titleParts: [
                      { text: 'Workflow script' },
                    ],
                  },
                  status: 'CORTEX_STEP_STATUS_DONE',
                },
              },
              {
                agent: { conversationId: 'cascade-a', title: 'Agent A', subtitle: 'self' },
              },
              {
                agent: { conversationId: 'cascade-b', title: 'Agent B', subtitle: 'self' },
              },
              {
                step: {
                  renderInfo: {
                    contentBlocks: [
                      {
                        terminal: { output: 'printed\n' },
                      },
                    ],
                  },
                },
              },
            ],
          },
        },
      },
    })
    if (call?.kind !== 'agent')
      throw new Error(`The workflow step drew a ${call?.kind ?? 'missing'} row, not an agent row.`)
    expect(call.request).toMatchObject({
      description: 'Run 2 agents',
      agentType: 'Workflow',
      prompt: 'print(1)',
      promptLabel: 'Script',
      promptFormat: 'pre',
    })
    if (!call.result || !('agents' in call.result))
      throw new Error('The workflow step states no launched agents.')
    expect(call.result.agents.map(agent => [
      agent.registryKey,
      agent.description,
      agent.outcome,
      agent.body,
    ])).toEqual([
      [
        'cascade-a',
        'Agent A',
        'completed',
        'Result A',
      ],
      [
        'cascade-b',
        'Agent B',
        'failed',
        'the agent ended without calling finish',
      ],
    ])
    expect(call.result.launchOutput).toContain('WORKFLOW RESULTS')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)
    expect(container.textContent).toContain('Agent A')
    expect(container.textContent).toContain('Agent B')
    // The workflow's own verdict and what its script printed stay on the row.
    expect(container.textContent).toContain('Workflow "Run 2 agents" completed.')
    expect(container.textContent).toContain('WORKFLOW RESULTS')
  })

  // The parent killed this workflow: the step ends canceled with its agent cards and no log, as an actual killed
  // workflow stored it. Its call row still lists the agents, so each one stays reachable from the transcript.
  it('reads a killed workflow as the agents that it had launched, and as cancelled', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_CANCELED',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Description":"Run 2 agents","Script":"print(1)"}' },
      },
      generic: {
        result: {
          stepRenderInfo: {
            contentBlocks: [
              {
                agent: { conversationId: 'cascade-a', title: 'Agent A', subtitle: 'self' },
              },
              {
                agent: { conversationId: 'cascade-b', title: 'Agent B', subtitle: 'self' },
              },
            ],
          },
        },
      },
    })
    if (call?.kind !== 'agent')
      throw new Error(`The killed workflow drew a ${call?.kind ?? 'missing'} row, not an agent row.`)
    expect(call.status).toBe('cancelled')
    if (!call.result || !('agents' in call.result))
      throw new Error('The killed workflow states no launched agents.')
    expect(call.result.agents.map(agent => [
      agent.registryKey,
      agent.outcome,
    ])).toEqual([
      [
        'cascade-a',
        'unknown',
      ],
      [
        'cascade-b',
        'unknown',
      ],
    ])
  })

  it('keeps the failure text of a failed workflow', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_ERROR',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Description":"Run 1 agent","Script":"raise"}' },
      },
      generic: {
        result: {
          result: 'Workflow "Run 1 agent" failed: the script raised an exception.',
          stepRenderInfo: {
            contentBlocks: [
              {
                agent: { conversationId: 'cascade-a', title: 'Agent A', subtitle: 'self' },
              },
            ],
          },
        },
      },
    })
    if (call?.kind !== 'agent')
      throw new Error(`The failed workflow drew a ${call?.kind ?? 'missing'} row, not an agent row.`)
    expect(call.status).toBe('failed')
    if (!call.result || !('agents' in call.result))
      throw new Error('The failed workflow states no launched agents.')
    expect(call.result.agents.map(agent => agent.registryKey)).toEqual(['cascade-a'])
    expect(call.result.launchOutput).toContain('the script raised an exception')
  })

  // The script can raise after each agent finished. Every card then states a completed agent, and the row must still
  // state that the workflow failed.
  it('states the failure of a workflow whose agents all finished', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_ERROR',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Description":"Run 1 agent","Script":"raise"}' },
      },
      generic: {
        result: {
          result: 'Workflow "Run 1 agent" failed.\nLogs:\n- [agent:self] Agent A: done (cascade-a): "A"',
          stepRenderInfo: {
            contentBlocks: [
              {
                agent: { conversationId: 'cascade-a', title: 'Agent A', subtitle: 'self' },
              },
            ],
          },
        },
      },
    })
    if (!call)
      throw new Error('The failed workflow drew no tool row.')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result', { request: true })} />)
    expect(container.textContent).toContain('Agent "Agent A" completed')
    expect(container.textContent).toContain('Error')
  })

  it('keeps the native text of a finished workflow that states no agent', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Description":"Call tools","Script":"print(1)"}' },
      },
      generic: {
        result: { result: 'Workflow "Call tools" completed.\nOutput:\n1' },
      },
    })
    expect(call?.kind).toBe('agent')
    expect(JSON.stringify(call?.result)).toContain('Workflow \\"Call tools\\" completed.')
  })

  it('reads a finished workflow that states neither an agent nor text as a launch of no agent', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson: '{"Description":"Quiet","Script":"pass"}' },
      },
      generic: {
        result: {
          stepRenderInfo: { contentBlocks: [] },
        },
      },
    })
    expect(call?.kind).toBe('agent')
    expect(call?.result).toEqual({ agents: [] })
  })

  // A finish step whose tool call states no name is still the report of its result: the step type alone selects
  // the kind, as it does for every other dedicated step type.
  it('reads a finish step that states no tool name as a report', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_FINISH',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-finish', argumentsJson: '{"result":"No defect found."}' },
      },
    })
    expect(call?.kind).toBe('report')
    expect(call?.result).toEqual({ text: 'No defect found.', format: 'markdown' })
  })

  it('keeps the native text of a finish step that states no result', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_FINISH',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'workflow-finish', name: 'finish', argumentsJson: '{}' },
      },
      generic: { resultString: 'NATIVE TEXT' },
    })
    expect(call?.kind).toBe('report')
    expect(call?.result).toEqual({ unparsed: true, text: 'NATIVE TEXT' })
  })

  it.each([
    [
      'no description',
      '{"Script":"print(1)"}',
      'Workflow',
      'Workflow (Workflow)',
    ],
    [
      'a description that starts with the kind',
      '{"Description":"Workflow for the review","Script":"print(1)"}',
      'Workflow: for the review',
      'workflow: for the review',
    ],
  ])('titles a workflow call with %s once by its kind', (_name, argumentsJson, title, wrong) => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_RUNNING',
      metadata: {
        toolCall: { id: 'workflow-call', name: 'run_workflow', argumentsJson },
      },
    })
    if (!call)
      throw new Error('The workflow step drew no tool row.')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'request')} />)
    expect(container.textContent).toContain(title)
    expect(container.textContent).not.toContain(wrong)
    expect(container.textContent).not.toContain('(workflow)')
  })

  it('reads the native recipient and message arguments', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'native-message', name: 'send_message', argumentsJson: '{"Recipient":"child-cascade","Message":"Continue the native task"}' },
      },
      generic: {
        result: { result: 'Message sent' },
      },
    })
    expect(call?.request).toEqual({ to: 'child-cascade', text: 'Continue the native task' })
    if (!call)
      throw new Error('The native message did not produce a tool call.')
    const { container } = render(() => <ToolMessage row={toolRow(call, 'request')} />)
    expect(container.textContent).toContain('child-cascade')
    expect(container.textContent).toContain('Continue the native task')
  })

  it('reads a post to the board of a swarm, with its channel', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'swarm-post', name: 'post_message', argumentsJson: '{"text":"@coordinator [done] parser","channel":"parser"}' },
      },
      generic: {
        result: { result: '{"status":"posted","seq":2}' },
      },
    })
    expect(call?.kind).toBe('message')
    expect(call?.request).toEqual({ to: '#parser', text: '@coordinator [done] parser' })
  })

  it('draws a swarm add as a launch whose card opens the worker', () => {
    const call = callOf(ANTIGRAVITY_TOOL.Swarm)
    if (!call)
      throw new Error('The swarm add drew no tool row.')
    expect(call.kind).toBe('agent')
    expect(call.request).toMatchObject({
      description: 'Spawned worker @prober',
      agentType: 'Swarm',
      prompt: 'Own src/parser.rs.',
      promptLabel: 'Brief',
    })
    expect(call.result).toEqual({
      agents: [
        {
          description: 'prober',
          registryKey: 'swarm-worker-cascade',
          agentId: 'swarm-worker-cascade',
          outcome: 'unknown',
          metadata: [],
          body: '',
        },
      ],
    })
    const { container } = render(() => <ToolMessage row={toolRow(call, 'result')} />)
    // The card's own words: the title of the row states the worker's name too, so the name alone proves no card.
    expect(container.textContent).toContain('Agent "prober"')
  })

  it('keeps the native text of a swarm step that states no worker', () => {
    const call = providerToolCall(AgentProvider.ANTIGRAVITY_CLI, {
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: { id: 'swarm-title', name: 'swarm', argumentsJson: '{"action":"title","title":"probe swarm"}' },
      },
      generic: {
        result: {
          result: '{"status":"titled","title":"probe swarm"}',
          stepRenderInfo: {
            titlePrefix: 'Titled',
            titleParts: [
              { text: 'swarm "probe swarm"' },
            ],
          },
        },
      },
    })
    expect(call?.kind).toBe('agent')
    expect(call?.request).toMatchObject({ description: 'Titled swarm "probe swarm"' })
    expect(call?.result).toEqual({ unparsed: true, text: '{"status":"titled","title":"probe swarm"}' })
  })

  it('draws a swarm wait as a wait with no duration', () => {
    const call = callOf(ANTIGRAVITY_TOOL.SwarmWait)
    expect(call?.kind).toBe('wait')
    expect(call?.request).toEqual({})
  })
})
