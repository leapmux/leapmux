import type { AgentResult } from '../../../model/tools/agent'
import type { AntigravityStep } from './toolCommon'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { antigravityAgentCards } from './agentCards'
import { antigravitySwarmResult } from './swarm'
import { antigravityStep } from './toolCommon'
import { antigravityWorkflowResult } from './workflow'

/** A finished generic step of the tool, with the arguments and the generic payload, as the parser reads it. */
function parsedCardStep(tool: string, args: Record<string, unknown>, generic: unknown, metadata: Record<string, unknown> = {}): AntigravityStep {
  const step = antigravityStep({
    type: 'CORTEX_STEP_TYPE_GENERIC',
    status: 'CORTEX_STEP_STATUS_DONE',
    metadata: {
      ...metadata,
      toolCall: {
        id: 'card-call',
        name: tool,
        argumentsJson: JSON.stringify(args),
      },
    },
    ...(generic === undefined
      ? {}
      : { generic }),
  })
  if (!step)
    throw new Error('The step does not parse.')
  return step
}

function cardsPayload(...contentBlocks: unknown[]): unknown {
  return {
    result: {
      stepRenderInfo: { contentBlocks },
    },
  }
}

describe('antigravityAgentCards', () => {
  it('reads every card of any tool in block order', () => {
    const step = parsedCardStep('swarm', { action: 'add' }, cardsPayload(
      {
        agent: { conversationId: 'conv-b', title: ' B ' },
      },
      { markdown: '> Own src/parser.rs.' },
      {
        agent: { conversationId: 'conv-a', title: 'A' },
      },
    ))
    expect(antigravityAgentCards(step)).toEqual([
      { conversationId: 'conv-b', title: 'B' },
      { conversationId: 'conv-a', title: 'A' },
    ])
  })

  it('skips the card of the cascade that ran the step, as the Worker does', () => {
    const step = parsedCardStep('swarm', { action: 'add' }, cardsPayload(
      {
        agent: { conversationId: 'coordinator', title: 'The coordinator' },
      },
      {
        agent: { conversationId: 'conv-a', title: 'A' },
      },
    ), {
      sourceTrajectoryStepInfo: { cascadeId: 'coordinator' },
    })
    expect(antigravityAgentCards(step).map(card => card.conversationId)).toEqual(['conv-a'])
  })
})

interface AgentCardsCase {
  why: string
  generic?: unknown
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
  const readers: { name: string, read: (generic: unknown) => AgentResult | undefined }[] = [
    {
      name: 'run_workflow',
      read: generic => antigravityWorkflowResult(parsedCardStep('run_workflow', {}, generic), ''),
    },
    {
      name: 'swarm add',
      read: generic => antigravitySwarmResult(parsedCardStep('swarm', { action: 'add' }, generic), ''),
    },
    {
      name: 'swarm kill',
      read: generic => antigravitySwarmResult(parsedCardStep('swarm', { action: 'kill' }, generic), ''),
    },
  ]

  // A fixture that loads no case would pass while it asserts nothing.
  it('loads the shared fixture', () => {
    expect(fixture.cases.length).toBeGreaterThan(0)
  })

  for (const reader of readers) {
    it.each(fixture.cases)(`${reader.name}: $why`, (c) => {
      const result = reader.read('generic' in c
        ? c.generic
        : undefined)
      expect(result === undefined).toBe(c.agents.length === 0)
      expect(result?.agents.map(agent => ({ conversationId: agent.registryKey, title: agent.description })) ?? []).toEqual(c.agents)
    })
  }
})
