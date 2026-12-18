import { describe, expect, it } from 'vitest'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { extractChatRow, extractedRow } from '../../rowExtraction'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import { classifyHermesMessage } from './classification'
import { hermesExtractRow } from './extractors/row'
import { hermesContextUsage } from './sessionMetadata'
import { hermesNeedsRequest, hermesSpanRole } from './spanRole'
import { hermesEvent, hermesRow, hermesStoredCalls, hermesStoredResult, hermesToolComplete, hermesToolStart } from './testRows.fixtures'
import './plugin'

const provider = AgentProvider.HERMES
function row(value?: Record<string, unknown>, completion?: MessageCompletion) {
  return {
    ...input(value, null, provider),
    ...(completion !== undefined
      ? { completion }
      : {}),
  }
}
const stored = hermesStoredCalls([
  {
    id: 'a',
    name: 'terminal',
    args: { command: 'ls' },
  },
], 0)

describe('hermes provider', () => {
  it('states what a Hermes session takes', () => {
    const configuration = providerFor(provider)?.configuration
    expect(configuration?.attachments).toEqual({
      text: true,
      image: true,
      pdf: true,
      audio: true,
      binary: true,
    })
    expect(configuration?.triggerModeGroupKey).toBe('permissionMode')
    // `/plan` is a command of one turn, so no axis of the session holds a plan mode.
    expect(configuration?.planMode).toBeUndefined()
  })

  it.each([
    {
      name: 'live call',
      value: hermesToolStart('terminal'),
      kind: 'tool_use',
    },
    {
      name: 'live result',
      value: hermesToolComplete('terminal', {}, '{}'),
      kind: 'tool_result',
    },
    { name: 'stored call', value: stored, kind: 'tool_use' },
    {
      name: 'stored result',
      value: hermesStoredResult('a', 'terminal', '{}'),
      kind: 'tool_result',
    },
    {
      name: 'stored message without an index',
      value: hermesStoredCalls([
        { id: 'a', name: 'terminal', args: {} },
      ]),
      kind: 'unknown',
    },
    {
      name: 'turn end',
      value: hermesEvent('message.complete', { outcome: 'completed' }),
      kind: 'result_divider',
    },
    {
      name: 'end of a subagent',
      value: hermesEvent('subagent.complete', { status: 'completed' }),
      kind: 'result_divider',
    },
    {
      name: 'user message',
      value: { content: 'Hi' },
      kind: 'user_content',
    },
    {
      name: 'plan execution',
      value: { content: 'Plan', planExecution: true },
      kind: 'plan_execution',
    },
    {
      name: 'status',
      value: hermesEvent('status.update', { kind: 'warn', text: 'Almost full' }),
      kind: 'notification',
    },
    {
      name: 'empty status',
      value: hermesEvent('status.update', { kind: 'warn', text: '' }),
      kind: 'hidden',
    },
    {
      name: 'output of a command',
      value: { type: 'exec', output: 'All good.' },
      kind: 'notification',
    },
    {
      name: 'event of a later version',
      value: hermesEvent('agent.later', {}),
      kind: 'unknown',
    },
    {
      name: 'call without an id',
      value: hermesEvent('tool.start', { name: 'terminal' }),
      kind: 'unknown',
    },
  ])('classifies a $name as $kind', ({ value, kind }) => {
    expect(classifyHermesMessage(row(value)).kind).toBe(kind)
  })

  it('classifies a thread of notifications', () => {
    const status = hermesEvent('status.update', { kind: 'warn', text: 'Almost full' })
    expect(classifyHermesMessage(input(undefined, {
      old_seqs: [],
      messages: [status],
    }, provider)).kind).toBe('notification')
    expect(classifyHermesMessage(input(undefined, { old_seqs: [], messages: [] }, provider)).kind).toBe('hidden')
    expect(classifyHermesMessage(row()).kind).toBe('unknown')
  })

  it('makes a call that ended without a result the last row of its span', () => {
    for (const value of [
      hermesToolStart('terminal'),
      stored,
    ]) {
      expect(hermesSpanRole(row(value))).toBe('request')
      expect(hermesSpanRole(row(value, MessageCompletion.INTERRUPTED))).toBe('result')
      expect(classifyHermesMessage(row(value, MessageCompletion.INTERRUPTED)).kind).toBe('tool_result')
    }
    expect(hermesSpanRole(row(hermesToolComplete('terminal', {}, '{}')))).toBe('result')
    expect(hermesSpanRole(row(hermesStoredResult('a', 'terminal', '{}')))).toBe('result')
    expect(hermesSpanRole(row({ content: 'Hi' }))).toBe('other')
  })

  it('needs the request only for a stored result', () => {
    expect(hermesNeedsRequest(row(hermesStoredResult('a', 'terminal', '{}')))).toBe(true)
    expect(hermesNeedsRequest(row(hermesToolComplete('terminal', {}, '{}')))).toBe(false)
    expect(hermesNeedsRequest(row(stored))).toBe(false)
  })

  it('extracts each row that it classifies', () => {
    const extracted = (value: Record<string, unknown>) => {
      const resolved = row(value)
      return extractedRow(extractChatRow(provider, resolved, classifyHermesMessage(resolved)))
    }
    expect(extracted({ content: 'Hi' })).toMatchObject({ kind: 'user', text: 'Hi' })
    expect(extracted({ content: 'Plan', planExecution: true })).toMatchObject({ kind: 'plan-execution' })
    expect(hermesExtractRow(hermesRow(hermesToolStart('terminal', { command: 'ls' })))).toMatchObject({
      kind: 'tool',
      role: 'request',
      call: {
        kind: 'execute',
        status: 'in_progress',
        request: { command: 'ls' },
      },
    })
    expect(hermesExtractRow(hermesRow(hermesEvent('agent.later')))).toBeNull()
  })
})

describe('hermesContextUsage', () => {
  const usage = (value: unknown) => hermesContextUsage(row(hermesEvent('message.complete', { usage: value })))

  it('reads the size of the context, and no total of the session', () => {
    expect(usage({ context_used: 1180, context_max: 128000, input: 99999 })).toEqual({
      inputTokens: 0,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
      contextTokens: 1180,
      contextWindow: 128000,
    })
    expect(usage({ context_used: 0 })).toMatchObject({ contextTokens: 0 })
    expect(usage({ context_used: 5, context_max: 0 })).not.toHaveProperty('contextWindow')
  })

  it.each([
    undefined,
    {},
    { context_used: -1 },
    { context_used: '5' },
  ])('reads nothing from %j', (value) => {
    expect(usage(value)).toBeNull()
  })

  it('reads nothing from another row', () => {
    expect(hermesContextUsage(row(hermesEvent('session.usage', {
      usage: { context_used: 5 },
    })))).toBeNull()
  })
})
