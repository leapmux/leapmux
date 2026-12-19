import type { Page } from '@playwright/test'
import type { NativeCompactionOptions } from './manualCompaction'
import type { MockModelError, MockModelRequestRecord, MockModelRule, MockModelStep } from './mockModelScript'
import type { ModelScript } from './modelScriptFixture'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { CLAUDE_SUMMARIZER_PATTERN, COMPACTION_SEED_TURNS, compactionSummaryText, exerciseFailedNativeCompaction, exerciseNativeCompaction, MANUAL_COMPACTION_MARKER, MANUAL_COMPACTION_SUMMARY, OLDER_CONTEXT_MARKER } from './manualCompaction'
import { matchesRequest } from './mockModelScript'

/** A simulated native agent: what it sent, what the transcript shows, and how it compacts. */
const agent = vi.hoisted(() => ({
  send: (_text: string) => {},
  transcript: [] as string[],
  errors: [] as MockModelError[],
}))

vi.mock('./ui', () => ({
  sendMessage: async (_page: Page, text: string) => agent.send(text),
  waitForAgentIdle: async () => {},
  assistantBubbles: () => ({
    filter: ({ hasText }: { hasText: string }) => countableText(hasText),
  }),
  messageBubbles: () => ({
    filter: ({ hasText }: { hasText: string }) => countableText(hasText),
  }),
  messageContents: () => ({
    filter: ({ hasText }: { hasText: string }) => countableText(hasText),
  }),
}))

/** The transcript-counting locator stand-in that the helper's row assertions read. */
function countableText(hasText: string) {
  return {
    first: () => ({ fakeText: hasText }),
    toHaveCount: async (count: number) => {
      const occurrences = agent.transcript.join('\n').split(hasText).length - 1
      expect(occurrences, `the transcript shows ${JSON.stringify(hasText)} ${count} times`).toBe(count)
    },
  }
}

vi.mock('@playwright/test', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@playwright/test')>()
  const fake = Object.assign((value: unknown, message?: string) => {
    if (typeof value === 'object' && value !== null && 'fakeText' in value && typeof value.fakeText === 'string') {
      const text = value.fakeText
      return {
        toBeVisible: async () => expect(agent.transcript.join('\n'), `the transcript shows ${text}`).toContain(text),
      }
    }
    // The countable stand-in asserts itself: expect passes its matcher through.
    if (typeof value === 'object' && value !== null && 'toHaveCount' in value)
      return value
    return expect(value, message)
  }, { poll: expect.poll })
  return { ...actual, expect: fake }
})

interface SimulatedAgentOptions {
  /** Steps that an earlier turn of the test consumed. */
  earlierSteps?: number
  /** The text of the native summarizer request. */
  summarizerText?: string
  /** The agent adds the summary to its history, but keeps the whole history before it. */
  keepsHistory?: boolean
  /**
   * The message that the agent writes when its compaction ends. An empty string
   * states a silent agent, which the completion proof of the helper rejects.
   */
  completion?: string
}

/** A model script and a native agent that answers each prompt from it and compacts on `/compact`. */
function simulatedAgent(options: SimulatedAgentOptions = {}): { script: ModelScript, requests: MockModelRequestRecord[], gateEvents: string[] } {
  const steps: MockModelStep[] = Array.from({ length: options.earlierSteps ?? 0 }, () => ({ text: 'An earlier turn.' }))
  const requests: MockModelRequestRecord[] = steps.map((_, stepIndex) => ({
    stepIndex,
    body: { earlier: true },
  }) as unknown as MockModelRequestRecord)
  let nextStep = steps.length
  const rules: MockModelRule[] = []
  const ruleMatches: Record<string, number> = {}
  let fallback: MockModelStep | undefined
  let history: string[] = []
  const gateEvents: string[] = []
  let held: { gate: string, complete: () => void } | undefined
  const request = (texts: string[], extra: Partial<MockModelRequestRecord> = {}) => ({
    body: { messages: texts },
    ...extra,
  }) as unknown as MockModelRequestRecord
  const answer = (step: MockModelStep | undefined) => {
    if (!step)
      throw new Error('The simulated agent found no scripted answer.')
    if (step.error)
      agent.errors.push(step.error)
    return step.text ?? ''
  }
  agent.transcript = []
  agent.errors = []
  agent.send = (text) => {
    if (text !== '/compact') {
      history.push(text)
      const record = {
        ...request([...history]),
        stepIndex: nextStep,
      }
      requests.push(record)
      const reply = answer(steps[nextStep++])
      history.push(reply)
      agent.transcript.push(reply)
      return
    }
    const summarizer = options.summarizerText ?? 'Summarize the conversation.'
    const texts = [...history, summarizer]
    const rule = rules.find(candidate => typeof candidate.when.user === 'string' && summarizer.includes(candidate.when.user))
    let summaryStep: MockModelStep | undefined
    if (rule) {
      ruleMatches[rule.name] = (ruleMatches[rule.name] ?? 0) + 1
      requests.push(request(texts))
      summaryStep = rule.respond
    }
    else if (nextStep < steps.length) {
      requests.push({
        ...request(texts),
        stepIndex: nextStep,
      })
      summaryStep = steps[nextStep++]
    }
    else {
      requests.push(request(texts, { fallback: true }))
      summaryStep = fallback
    }
    const summary = answer(summaryStep)
    const complete = () => {
      history = options.keepsHistory
        ? [...history, summary]
        : [summary]
      // A compacting agent states the boundary that ended the compaction.
      agent.transcript.push(options.completion ?? 'Context compacted')
    }
    if (summaryStep?.gate) {
      held = { gate: summaryStep.gate, complete }
      gateEvents.push(`held:${summaryStep.gate}`)
    }
    else {
      complete()
    }
  }
  const script = {
    prompt: (text: string) => `${text}\n\nMARKER`,
    queue: async (...queued: MockModelStep[]) => {
      const index = steps.length
      steps.push(...queued)
      return index
    },
    rule: async (...added: MockModelRule[]) => {
      rules.push(...added)
    },
    fallback: async (step: MockModelStep) => {
      fallback = step
    },
    waitForSteps: async (count: number) => {
      if (nextStep < count)
        throw new Error(`The simulated agent consumed ${nextStep} steps, not ${count}.`)
    },
    requestAt: async (stepIndex: number) => {
      const record = requests.find(candidate => candidate.stepIndex === stepIndex)
      if (!record)
        throw new Error(`The simulated agent sent no request for step ${stepIndex}.`)
      return record
    },
    status: async () => ({ requests, ruleMatches }),
    waitForGate: async (gate: string) => {
      expect(held?.gate).toBe(gate)
      gateEvents.push(`observed:${gate}`)
    },
    releaseGate: async (gate: string) => {
      expect(held?.gate).toBe(gate)
      held?.complete()
      held = undefined
      gateEvents.push(`released:${gate}`)
    },
    releaseGateIfHeld: async (gate: string) => {
      if (held?.gate !== gate)
        return false
      held.complete()
      held = undefined
      gateEvents.push(`cleanup:${gate}`)
      return true
    },
  } as unknown as ModelScript
  return { script, requests, gateEvents }
}

function context(script: ModelScript) {
  return { page: {} as Page, modelScript: script, provider: AgentProvider.ZCODE }
}

beforeEach(() => {
  agent.transcript = []
})

describe('CLAUDE_SUMMARIZER_PATTERN', () => {
  const request = (userText: string) => ({
    protocol: 'anthropic-messages' as const,
    systemText: '',
    userText,
    body: {
      messages: [
        { role: 'user', content: userText },
      ],
    },
  })

  it('matches the summarizer directive of the Claude Code /compact prompt, as a user and as a body pattern', () => {
    const prompt = 'Keep it.\n\nCRITICAL: Respond with TEXT ONLY. Do NOT call any tools.'
    expect(matchesRequest({ user: CLAUDE_SUMMARIZER_PATTERN }, request(prompt))).toBe(true)
    expect(matchesRequest({ body: CLAUDE_SUMMARIZER_PATTERN }, request(prompt))).toBe(true)
  })

  it('does not match an ordinary turn', () => {
    expect(matchesRequest({ user: CLAUDE_SUMMARIZER_PATTERN }, request('Respond with the next step.'))).toBe(false)
  })
})

describe('compactionSummaryText', () => {
  it('puts the whole summary into the envelope of the provider', () => {
    expect(compactionSummaryText({
      summaryEnvelope: summary => `<summary>${summary}</summary>`,
    })).toBe(`<summary>${MANUAL_COMPACTION_SUMMARY}</summary>`)
  })

  it('refuses an envelope that drops the summary marker', () => {
    expect(() => compactionSummaryText({
      summaryEnvelope: () => 'An empty summary.',
    })).toThrow('must keep the whole summary')
  })
})

describe('exerciseNativeCompaction', () => {
  const queued: NativeCompactionOptions = {
    summary: { route: 'queued' },
  }

  it.each(['queued', 'rule', 'fallback'] as const)('holds the %s summary while onHeld runs', async (route) => {
    const { script, gateEvents } = simulatedAgent()
    const summary: NativeCompactionOptions['summary'] = route === 'queued'
      ? { route }
      : route === 'rule'
        ? {
            route,
            when: { user: 'Summarize the conversation.' },
            respond: { text: MANUAL_COMPACTION_SUMMARY },
          }
        : { route, requestMarker: 'Summarize the conversation.' }
    const options = {
      summary,
      summaryGate: 'held-summary',
      onHeld: async () => {
        expect(gateEvents).toEqual(['held:held-summary', 'observed:held-summary'])
        gateEvents.push('callback')
      },
    }
    await exerciseNativeCompaction(context(script), options)
    expect(gateEvents).toEqual([
      'held:held-summary',
      'observed:held-summary',
      'callback',
      'released:held-summary',
    ])
  })

  it('releases a held summary when onHeld fails', async () => {
    const { script, gateEvents } = simulatedAgent()
    const cause = new Error('the compaction indicator did not show')
    const options = {
      ...queued,
      summaryGate: 'held-summary',
      onHeld: async () => { throw cause },
    }
    await expect(exerciseNativeCompaction(context(script), options)).rejects.toBe(cause)
    expect(gateEvents).toEqual(['held:held-summary', 'observed:held-summary', 'cleanup:held-summary'])
  })

  it('reads every request from the queue index after an earlier turn, and returns the queued summarizer request', async () => {
    const { script } = simulatedAgent({ earlierSteps: 2 })
    const result = await exerciseNativeCompaction(context(script), queued)
    expect(result.summaryRequest?.stepIndex).toBe(5)
    expect(result.nextRequest.stepIndex).toBe(6)
    expect(JSON.stringify(result.nextRequest.body)).toContain(MANUAL_COMPACTION_MARKER)
  })

  it('proves a fallback summarizer by its request marker', async () => {
    const { script } = simulatedAgent({ summarizerText: 'NATIVE SUMMARIZER PROMPT' })
    const result = await exerciseNativeCompaction(context(script), {
      summary: { route: 'fallback', requestMarker: 'NATIVE SUMMARIZER PROMPT' },
    })
    expect(result.summaryRequest).toBeUndefined()
  })

  it('fails for a fallback request without the marker of the native summarizer', async () => {
    const { script } = simulatedAgent({ summarizerText: 'Another prompt.' })
    await expect(exerciseNativeCompaction(context(script), {
      summary: { route: 'fallback', requestMarker: 'NATIVE SUMMARIZER PROMPT' },
    }))
      .rejects
      .toThrow('a native summary request reached the model')
  })

  it('proves a fallback summarizer that the proof cannot read by its completion message', async () => {
    const { script } = simulatedAgent({ completion: 'Context compacted' })
    await exerciseNativeCompaction(context(script), {
      summary: { route: 'fallback', completionText: 'Context compacted' },
    })
    const silent = simulatedAgent({ completion: '' })
    await expect(exerciseNativeCompaction(context(silent.script), {
      summary: { route: 'fallback', completionText: 'Context compacted' },
    }))
      .rejects
      .toThrow('Context compacted')
  })

  it('proves a rule summarizer by its match', async () => {
    const { script } = simulatedAgent({ summarizerText: 'RULE SUMMARIZER PROMPT' })
    await exerciseNativeCompaction(context(script), {
      summary: {
        route: 'rule',
        when: { user: 'RULE SUMMARIZER' },
      },
    })
  })

  it('fails when the old context remains in the next request', async () => {
    const { script } = simulatedAgent({ keepsHistory: true })
    await expect(exerciseNativeCompaction(context(script), queued)).rejects.toThrow(OLDER_CONTEXT_MARKER)
  })

  it('reports the input tokens of each seed turn when the provider compares the history size', async () => {
    const { script } = simulatedAgent()
    const queue = vi.spyOn(script, 'queue')
    await exerciseNativeCompaction(context(script), { ...queued, reportedInputTokens: 6000 })
    expect(queue.mock.calls.slice(0, 3).map(([step]) => step?.usage?.inputTokens)).toEqual([6000, 6500, 7000])
  })

  it('adds the filler to the answer of the last seed turn alone', async () => {
    const { script } = simulatedAgent()
    const queue = vi.spyOn(script, 'queue')
    await exerciseNativeCompaction(context(script), { ...queued, lastAnswerFiller: 'FILLER' })
    const answers = queue.mock.calls.slice(0, COMPACTION_SEED_TURNS.length).map(([step]) => step?.text)
    expect(answers).toEqual([
      ...COMPACTION_SEED_TURNS.slice(0, -1).map(turn => turn.answer),
      `${COMPACTION_SEED_TURNS.at(-1)!.answer}\n\nFILLER`,
    ])
  })

  it('answers through the native text step of the provider', async () => {
    const { script } = simulatedAgent()
    const queue = vi.spyOn(script, 'queue')
    await exerciseNativeCompaction({
      ...context(script),
      textStep: text => ({ text: `NATIVE ${text}` }),
    }, queued)
    expect(queue.mock.calls[0]?.[0]?.text).toMatch(/^NATIVE OLDER_CONTEXT/)
    expect(queue.mock.calls[3]?.[0]?.text).toBe(MANUAL_COMPACTION_SUMMARY)
  })
})

describe('exerciseFailedNativeCompaction', () => {
  it('scripts a refused summary after one seed turn', async () => {
    const { script, requests } = simulatedAgent()
    await exerciseFailedNativeCompaction(context(script), {
      summary: {
        route: 'rule',
        when: { user: 'Summarize the conversation.' },
      },
    })
    expect(requests).toHaveLength(2)
    expect(requests[0]?.stepIndex).toBe(0)
    expect(JSON.stringify(requests[1]?.body)).toContain('Summarize the conversation.')
    expect(agent.errors).toEqual([
      { status: 400, message: 'probe compaction refused' },
    ])
  })

  it('refuses a route that cannot select the summarizer with a rule', async () => {
    const { script } = simulatedAgent()
    await expect(exerciseFailedNativeCompaction(context(script), {
      summary: { route: 'queued' },
    }))
      .rejects
      .toThrow('needs a summarizer rule')
  })
})
