import type { AntigravityStep } from './toolCommon'
import { describe, expect, it } from 'vitest'
import { antigravityPostMessageRequest, antigravityRunsSwarm, antigravitySwarmRequest, antigravitySwarmResult } from './swarm'
import { antigravityStep } from './toolCommon'

/** A swarm step with the arguments and the generic payload, as the parser reads it. */
function swarmStep(args: Record<string, unknown>, generic?: unknown, tool = 'swarm'): AntigravityStep {
  const step = antigravityStep({
    type: 'CORTEX_STEP_TYPE_GENERIC',
    status: 'CORTEX_STEP_STATUS_DONE',
    metadata: {
      toolCall: {
        id: 'swarm-call',
        name: tool,
        argumentsJson: JSON.stringify(args),
      },
    },
    ...(generic === undefined
      ? {}
      : { generic }),
  })
  if (!step)
    throw new Error('The swarm step does not parse.')
  return step
}

/** The render info of a finished swarm step, as agy 1.5.14 writes it. */
function rendered(titlePrefix: string, title: string, contentBlocks: unknown[] = []): unknown {
  return {
    result: {
      stepRenderInfo: {
        titlePrefix,
        titleParts: [
          { text: title },
        ],
        contentBlocks,
      },
    },
  }
}

const PROBER_CARD = {
  agent: { conversationId: 'conv-w', title: 'prober', subtitle: 'gemini-3.8-flash-high' },
}
const ADD = { action: 'add', name: 'prober', brief: 'Own src/parser.rs.' }

describe('antigravityRunsSwarm', () => {
  it('recognizes the swarm tool alone', () => {
    expect(antigravityRunsSwarm(swarmStep(ADD))).toBe(true)
    expect(antigravityRunsSwarm(swarmStep(ADD, undefined, 'run_workflow'))).toBe(false)
  })
})

describe('antigravitySwarmRequest', () => {
  it('titles an add by the rendered title and states its brief', () => {
    expect(antigravitySwarmRequest(swarmStep(ADD, rendered('Spawned', 'worker @prober', [PROBER_CARD])))).toEqual({
      description: 'Spawned worker @prober',
      agentType: 'Swarm',
      prompt: 'Own src/parser.rs.',
      promptLabel: 'Brief',
    })
  })

  it('titles a step that is not rendered yet by its action', () => {
    expect(antigravitySwarmRequest(swarmStep(ADD))).toEqual({
      description: 'Swarm add',
      prompt: 'Own src/parser.rs.',
      promptLabel: 'Brief',
    })
  })

  // The parser drops a step whose arguments are not a JSON object, so such a step never reaches this reader.
  it('titles a step with no readable action by its kind alone', () => {
    for (const args of [
      { action: 7 },
      { action: '  ' },
      {},
    ])
      expect(antigravitySwarmRequest(swarmStep(args))).toEqual({ description: 'Swarm', prompt: '' })
  })

  it('states no brief for any other action', () => {
    expect(antigravitySwarmRequest(swarmStep({ action: 'kill', name: 'prober', brief: 'ignored' }, rendered('Killed', 'worker @prober', [PROBER_CARD])))).toEqual({
      description: 'Killed worker @prober',
      agentType: 'Swarm',
      prompt: '',
    })
  })

  it('joins the title parts after the prefix', () => {
    const step = swarmStep({ action: 'title', title: 'probe' }, {
      result: {
        stepRenderInfo: {
          titlePrefix: ' Titled ',
          titleParts: [
            { text: 'swarm ' },
            'not a part',
            { text: '"probe"' },
          ],
        },
      },
    })
    expect(antigravitySwarmRequest(step).description).toBe('Titled swarm "probe"')
  })
})

describe('antigravitySwarmResult', () => {
  it('links the worker of an add to its row, with no outcome of its own', () => {
    expect(antigravitySwarmResult(swarmStep(ADD, rendered('Spawned', 'worker @prober', [
      PROBER_CARD,
      { markdown: '> Own src/parser.rs.' },
    ])), '')).toEqual({
      agents: [
        {
          description: 'prober',
          registryKey: 'conv-w',
          agentId: 'conv-w',
          outcome: 'unknown',
          metadata: [],
          body: '',
        },
      ],
    })
  })

  it('states each worker of a kill as killed', () => {
    expect(antigravitySwarmResult(swarmStep({ action: 'kill', name: 'prober' }, rendered('Killed', 'worker @prober', [PROBER_CARD])), '')).toEqual({
      agents: [
        {
          description: 'prober',
          registryKey: 'conv-w',
          agentId: 'conv-w',
          statusLabel: 'killed',
          outcome: 'stopped',
          metadata: [],
          body: '',
        },
      ],
    })
  })

  it('keeps the text of a failed step beside its workers', () => {
    expect(antigravitySwarmResult(swarmStep(ADD, rendered('Spawned', 'worker @prober', [PROBER_CARD])), 'The worker did not start.')?.launchOutput).toBe('The worker did not start.')
  })

  it('states no result for a step with no card, which keeps its native text', () => {
    expect(antigravitySwarmResult(swarmStep({ action: 'title', title: 'probe' }, rendered('Titled', 'swarm "probe"')), '')).toBeUndefined()
    expect(antigravitySwarmResult(swarmStep({ action: 'status' }, rendered('Checked', 'swarm status', [
      { markdown: '- **@prober** waiting' },
    ])), '')).toBeUndefined()
  })

  it('states no worker for content blocks of another shape or a card with no cascade', () => {
    expect(antigravitySwarmResult(swarmStep(ADD, {
      result: {
        stepRenderInfo: { contentBlocks: 'none' },
      },
    }), '')).toBeUndefined()
    expect(antigravitySwarmResult(swarmStep(ADD, rendered('Spawned', 'worker @prober', [
      {
        agent: { conversationId: '', title: 'prober' },
      },
    ])), '')).toBeUndefined()
  })
})

describe('antigravityPostMessageRequest', () => {
  it('states the channel of a post', () => {
    expect(antigravityPostMessageRequest({ text: '@coordinator [done]', channel: 'parser' })).toEqual({ to: '#parser', text: '@coordinator [done]' })
  })

  it('states no recipient for a post to the whole board', () => {
    expect(antigravityPostMessageRequest({ text: '@coordinator [done]' })).toEqual({ text: '@coordinator [done]' })
    expect(antigravityPostMessageRequest({ text: '@all stop', channel: '  ' })).toEqual({ text: '@all stop' })
  })

  it('states a channel that the model wrote with its sign once', () => {
    expect(antigravityPostMessageRequest({ text: 'hi', channel: '#parser' })).toEqual({ to: '#parser', text: 'hi' })
  })
})
