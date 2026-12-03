import { describe, expect, it } from 'vitest'
import { ANTIGRAVITY_STEP_STATUS } from '~/generated/contracts/antigravity-protocol'
import { antigravityGenericStep } from '~/test-support/antigravityFixtures'
import { antigravityPostMessageRequest, antigravitySwarmRequest, antigravitySwarmResult } from './swarm'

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

describe('antigravitySwarmRequest', () => {
  it('titles an add by the rendered title and states its brief', () => {
    expect(antigravitySwarmRequest(antigravityGenericStep('swarm', ADD, {
      generic: rendered('Spawned', 'worker @prober', [PROBER_CARD]),
    }))).toEqual({
      description: 'Spawned worker @prober',
      agentType: 'Swarm',
      prompt: 'Own src/parser.rs.',
      promptLabel: 'Brief',
    })
  })

  it('titles a step that is not rendered yet by its action', () => {
    expect(antigravitySwarmRequest(antigravityGenericStep('swarm', ADD))).toEqual({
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
      expect(antigravitySwarmRequest(antigravityGenericStep('swarm', args))).toEqual({ description: 'Swarm', prompt: '' })
  })

  it('states no brief for any other action', () => {
    expect(antigravitySwarmRequest(antigravityGenericStep('swarm', { action: 'kill', name: 'prober', brief: 'ignored' }, {
      generic: rendered('Killed', 'worker @prober', [PROBER_CARD]),
    }))).toEqual({
      description: 'Killed worker @prober',
      agentType: 'Swarm',
      prompt: '',
    })
  })

  it('joins the title parts after the prefix', () => {
    const step = antigravityGenericStep('swarm', { action: 'title', title: 'probe' }, {
      generic: {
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
      },
    })
    expect(antigravitySwarmRequest(step).description).toBe('Titled swarm "probe"')
  })
})

describe('antigravitySwarmResult', () => {
  it('links the worker of an add to its row, with no outcome of its own', () => {
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', ADD, {
      generic: rendered('Spawned', 'worker @prober', [
        PROBER_CARD,
        { markdown: '> Own src/parser.rs.' },
      ]),
    }), '')).toEqual({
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
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', { action: 'kill', name: 'prober' }, {
      generic: rendered('Killed', 'worker @prober', [PROBER_CARD]),
    }), '')).toEqual({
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

  // The Worker kills a worker only for a kill that finished. A kill that the user canceled, or that failed, ended no
  // worker, so its card states no outcome, and the worker's row states how the worker runs.
  it('states no outcome for the workers of a kill that did not finish', () => {
    for (const status of [ANTIGRAVITY_STEP_STATUS.Canceled, ANTIGRAVITY_STEP_STATUS.Error]) {
      const kill = antigravityGenericStep('swarm', { action: 'kill', name: 'prober' }, {
        generic: rendered('Killed', 'worker @prober', [PROBER_CARD]),
        status,
      })
      expect(antigravitySwarmResult(kill, '')?.agents).toEqual([
        {
          description: 'prober',
          registryKey: 'conv-w',
          agentId: 'conv-w',
          outcome: 'unknown',
          metadata: [],
          body: '',
        },
      ])
    }
  })

  it('keeps the text of a failed step beside its workers', () => {
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', ADD, {
      generic: rendered('Spawned', 'worker @prober', [PROBER_CARD]),
    }), 'The worker did not start.')?.launchOutput).toBe('The worker did not start.')
  })

  it('states no result for a step with no card, which keeps its native text', () => {
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', { action: 'title', title: 'probe' }, {
      generic: rendered('Titled', 'swarm "probe"'),
    }), '')).toBeUndefined()
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', { action: 'status' }, {
      generic: rendered('Checked', 'swarm status', [
        { markdown: '- **@prober** waiting' },
      ]),
    }), '')).toBeUndefined()
  })

  it('states no worker for content blocks of another shape or a card with no cascade', () => {
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', ADD, {
      generic: {
        result: {
          stepRenderInfo: { contentBlocks: 'none' },
        },
      },
    }), '')).toBeUndefined()
    expect(antigravitySwarmResult(antigravityGenericStep('swarm', ADD, {
      generic: rendered('Spawned', 'worker @prober', [
        {
          agent: { conversationId: '', title: 'prober' },
        },
      ]),
    }), '')).toBeUndefined()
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
