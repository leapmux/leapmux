import type { AgentResult } from '../../../model/tools/agent'
import type { AntigravityGenericStepParts } from '~/test-support/antigravityFixtures'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { antigravityGenericStep } from '~/test-support/antigravityFixtures'
import { antigravityAgentCards } from './agentCards'
import { antigravitySwarmResult } from './swarm'
import { antigravityWorkflowResult } from './workflow'

function cardsPayload(...contentBlocks: unknown[]): unknown {
  return {
    result: {
      stepRenderInfo: { contentBlocks },
    },
  }
}

describe('antigravityAgentCards', () => {
  it('reads every card of any tool in block order', () => {
    const step = antigravityGenericStep('swarm', { action: 'add' }, {
      generic: cardsPayload(
        {
          agent: { conversationId: 'conv-b', title: ' B ' },
        },
        { markdown: '> Own src/parser.rs.' },
        {
          agent: { conversationId: 'conv-a', title: 'A' },
        },
      ),
    })
    expect(antigravityAgentCards(step)).toEqual([
      { conversationId: 'conv-b', title: 'B' },
      { conversationId: 'conv-a', title: 'A' },
    ])
  })

  it('skips the card of the cascade that ran the step, as the Worker does', () => {
    const step = antigravityGenericStep('swarm', { action: 'add' }, {
      generic: cardsPayload(
        {
          agent: { conversationId: 'coordinator', title: 'The coordinator' },
        },
        {
          agent: { conversationId: 'conv-a', title: 'A' },
        },
      ),
      metadata: {
        sourceTrajectoryStepInfo: { cascadeId: 'coordinator' },
      },
    })
    expect(antigravityAgentCards(step).map(card => card.conversationId)).toEqual(['conv-a'])
  })
})

interface AgentCardsCase {
  why: string
  generic?: unknown
  ownCascadeId?: string
  agents: { conversationId: string, title: string }[]
}

/**
 * The browser half of `testdata/antigravity_agent_cards_conformance.json`. The Worker suite replays the same file
 * against its own reader, so the transcript draws exactly the agents that the Worker opens. Each case replays through
 * every reader that draws cards.
 */
describe('antigravity agent card conformance', () => {
  const fixturePath = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../../../../testdata/antigravity_agent_cards_conformance.json')
  const fixture = JSON.parse(readFileSync(fixturePath, 'utf8')) as { cases: AgentCardsCase[] }
  const readers: { name: string, read: (parts: AntigravityGenericStepParts) => AgentResult | undefined }[] = [
    {
      name: 'run_workflow',
      read: parts => antigravityWorkflowResult(antigravityGenericStep('run_workflow', {}, parts), ''),
    },
    {
      name: 'swarm add',
      read: parts => antigravitySwarmResult(antigravityGenericStep('swarm', { action: 'add' }, parts), ''),
    },
    {
      name: 'swarm kill',
      read: parts => antigravitySwarmResult(antigravityGenericStep('swarm', { action: 'kill' }, parts), ''),
    },
  ]

  // A fixture that loads no case would pass while it asserts nothing.
  it('loads the shared fixture', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
  })

  for (const reader of readers) {
    describe(reader.name, () => {
      it.each(fixture.cases)('$why', (c) => {
        const result = reader.read({
          generic: 'generic' in c
            ? c.generic
            : undefined,
          metadata: c.ownCascadeId === undefined
            ? {}
            : {
                sourceTrajectoryStepInfo: { cascadeId: c.ownCascadeId },
              },
        })
        expect(result === undefined).toBe(c.agents.length === 0)
        expect(result?.agents.map(agent => ({ conversationId: agent.registryKey, title: agent.description })) ?? []).toEqual(c.agents)
      })
    })
  }
})
