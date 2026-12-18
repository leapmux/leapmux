import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { input } from '../../testUtils'
import { classifyHermesMessage } from '../classification'
import { hermesEvent } from '../testRows.fixtures'
import { hermesCompactionBoundary, hermesNotificationEntry } from './notification'
import '../plugin'

const status = (kind: string, text: string) => hermesEvent('status.update', { kind, text })
const compress = (summary?: Record<string, unknown>) => hermesEvent('session.updated', { operation: 'compress', summary })

describe('hermesNotificationEntry', () => {
  // The texts of Hermes 1.0.5.
  it.each([
    {
      text: '⏳ Provider temporarily unavailable — retrying automatically in 15s (cycle 1/5); press Esc to stop',
      entry: {
        kind: 'retry',
        scope: 'api',
        attempt: 1,
        maxAttempts: 5,
        delayMs: 15_000,
        error: 'Provider temporarily unavailable',
      },
    },
    {
      text: '⏱️ Rate limited. Waiting 1.0s (attempt 2/3)...',
      entry: {
        kind: 'retry',
        scope: 'api',
        attempt: 2,
        maxAttempts: 3,
        delayMs: 1000,
        error: 'Rate limited',
      },
    },
    {
      text: 'Retrying (attempt 3/3)',
      entry: {
        kind: 'retry',
        scope: 'api',
        attempt: 3,
        maxAttempts: 3,
        error: 'Retrying',
      },
    },
  ])('reads the retry $text', ({ text, entry }) => {
    expect(hermesNotificationEntry(status('lifecycle', text))).toEqual([entry])
  })

  it('reads the next call of the model from the wait line', () => {
    const line = (text: string) => hermesEvent('thinking.delta', { text })
    expect(hermesNotificationEntry(line('⏳ rate limited — resets in 5m, retrying in 4s (attempt 1/3)'))).toEqual([
      {
        kind: 'retry',
        scope: 'api',
        attempt: 1,
        maxAttempts: 3,
        delayMs: 4000,
        error: 'rate limited',
      },
    ])
    expect(hermesNotificationEntry(line('(°ロ°) deliberating...'))).toEqual([])
  })

  it('keeps any other notice as text, without its symbol', () => {
    expect(hermesNotificationEntry(status('goal', '↻ Continuing toward goal (1/250): not yet'))).toEqual([
      { kind: 'text', text: 'Continuing toward goal (1/250): not yet' },
    ])
    expect(hermesNotificationEntry(status('lifecycle', 'Switched the model'))).toEqual([
      { kind: 'text', text: 'Switched the model' },
    ])
    expect(hermesNotificationEntry(status('warn', '(attempt 1/2)'))).toEqual([
      { kind: 'text', text: '(attempt 1/2)' },
    ])
    expect(hermesNotificationEntry(status('warn', ' ⚠️ '))).toEqual([])
  })

  it('shows the output of a command', () => {
    expect(hermesNotificationEntry({ type: 'exec', output: 'Model: x\nMode: y' })).toEqual([
      { kind: 'text', text: 'Model: x\nMode: y' },
    ])
    expect(hermesNotificationEntry({ type: 'exec', output: ' ' })).toEqual([])
  })

  it('reads a compaction inside a turn', () => {
    const row = status('compacted', '✓ Context compaction complete — continuing turn...')
    expect(hermesNotificationEntry(row)).toEqual([
      {
        kind: 'compaction',
        phase: 'end',
        outcome: 'completed',
        detail: { trigger: 'auto' },
      },
    ])
    expect(hermesCompactionBoundary(input(row, null, AgentProvider.HERMES))).toEqual({ trigger: 'auto' })
  })

  it.each([
    {
      summary: { token_line: 'Approx request size: ~3,870 → ~1,792 tokens' },
      entry: {
        outcome: 'completed',
        detail: { trigger: 'manual', pre: 3870, post: 1792 },
      },
    },
    {
      summary: undefined,
      entry: {
        outcome: 'completed',
        detail: { trigger: 'manual' },
      },
    },
    {
      summary: { noop: true },
      entry: {
        outcome: 'skipped',
        detail: { trigger: 'manual' },
      },
    },
    {
      summary: { refused_would_grow: true },
      entry: {
        outcome: 'skipped',
        detail: { trigger: 'manual' },
      },
    },
    {
      summary: { aborted: true },
      entry: {
        outcome: 'aborted',
        detail: { trigger: 'manual' },
      },
    },
    {
      summary: { blocked_by_data_policy: true, headline: 'Blocked by policy' },
      entry: {
        outcome: 'failed',
        detail: { trigger: 'manual' },
        error: 'Blocked by policy',
      },
    },
  ])('reads the manual compaction $summary', ({ summary, entry }) => {
    expect(hermesNotificationEntry(compress(summary))).toEqual([
      { kind: 'compaction', phase: 'end', ...entry },
    ])
    expect(hermesCompactionBoundary(input(compress(summary), null, AgentProvider.HERMES))).toEqual(entry.outcome === 'completed'
      ? entry.detail
      : null)
  })

  it.each([
    {
      type: 'review.summary',
      payload: { text: 'Saved one memory.' },
      entry: { kind: 'text', text: 'Saved one memory.' },
    },
    {
      type: 'plugin.card',
      payload: { text: 'A card' },
      entry: { kind: 'text', text: 'A card' },
    },
    {
      type: 'notification.show',
      payload: { text: 'Low disk space', detail: '1 GB left' },
      entry: { kind: 'text', text: 'Low disk space\n1 GB left' },
    },
    {
      type: 'background.complete',
      payload: { text: 'Done.' },
      entry: { kind: 'subagent-report', label: 'Background task', text: 'Done.' },
    },
    {
      type: 'btw.complete',
      payload: { text: 'Yes.', question: 'Is it ready?' },
      entry: { kind: 'subagent-report', label: 'Is it ready?', text: 'Yes.' },
    },
    {
      type: 'moa.reference',
      payload: { label: 'Advisor 1', text: 'Use a map.' },
      entry: { kind: 'subagent-report', label: 'Advisor 1', text: 'Use a map.' },
    },
    {
      type: 'tool.output_risk',
      payload: {
        name: 'web_extract',
        risk: 'high',
        findings: ['prompt injection', 7],
      },
      entry: { kind: 'text', text: 'The output of web_extract looks risky (high): prompt injection' },
    },
    {
      type: 'free_tier.challenge',
      payload: { message: 'Confirm in the browser', url: 'https://a.test/c' },
      entry: { kind: 'text', text: 'Confirm in the browser\nhttps://a.test/c' },
    },
    {
      type: 'billing.step_up.verification',
      payload: { verification_url: 'https://a.test/v', user_code: 'ABCD' },
      entry: { kind: 'text', text: 'Confirm the billing change with the code ABCD\nhttps://a.test/v' },
    },
    {
      type: 'connection.request',
      payload: {
        targets: [
          { name: 'GitHub' },
          {},
        ],
      },
      entry: { kind: 'text', text: 'Hermes asks you to connect GitHub. Answer in the desktop app or the terminal UI of Hermes.' },
    },
  ])('reads the notice $type', ({ type, payload, entry }) => {
    expect(hermesNotificationEntry(hermesEvent(type, payload))).toEqual([entry])
    expect(classifyHermesMessage(input(hermesEvent(type, payload), null, AgentProvider.HERMES)).kind).toBe('notification')
  })

  it('shows nothing for a notice without a text, or for another event', () => {
    for (const type of [
      'review.summary',
      'background.complete',
      'moa.reference',
      'agent.later',
    ])
      expect(hermesNotificationEntry(hermesEvent(type, {}))).toEqual([])
    expect(hermesNotificationEntry({ type: 'review.summary' })).toEqual([])
  })

  it('ignores another change of the session', () => {
    const row = hermesEvent('session.updated', { operation: 'model' })
    expect(hermesNotificationEntry(row)).toEqual([])
    expect(hermesCompactionBoundary(input(row, null, AgentProvider.HERMES))).toBeNull()
  })

  it('reads the report of a background command', () => {
    expect(hermesNotificationEntry(hermesEvent('message.start', {
      display_kind: 'process_complete',
      display_text: 'Background Process Finished: make',
      text: '[IMPORTANT: Background process proc_1 completed normally (exit code 2).\nCommand: make\nOutput:\ntick [1]\ntick 2\n]\n\n[INTERNAL NOTIFICATION — generated by the Hermes gateway.]',
    }))).toEqual([
      {
        kind: 'command-output',
        title: 'Background Process Finished: make',
        command: 'make',
        result: { output: 'tick [1]\ntick 2', exitCode: 2 },
      },
    ])
    expect(hermesNotificationEntry(hermesEvent('message.start', { display_kind: 'process_complete', display_text: 'Finished: make', text: 'another form' })))
      .toEqual([
        { kind: 'text', text: 'Finished: make' },
      ])
  })

  it('reads the report of a subagent and any other cause', () => {
    expect(hermesNotificationEntry(hermesEvent('message.start', { display_kind: 'async_delegation_complete', display_text: 'Subagent Task Completed: Look', text: 'All rooms are empty.' })))
      .toEqual([
        { kind: 'subagent-report', label: 'Subagent Task Completed: Look', text: 'All rooms are empty.' },
      ])
    expect(hermesNotificationEntry(hermesEvent('message.start', { display_kind: 'async_delegation_complete', display_text: 'Done' })))
      .toEqual([
        { kind: 'subagent-report', label: 'Done', text: 'Done' },
      ])
    expect(hermesNotificationEntry(hermesEvent('message.start', { display_kind: 'later', text: 'A cause' }))).toEqual([
      { kind: 'text', text: 'A cause' },
    ])
    expect(hermesNotificationEntry(hermesEvent('message.start', { display_kind: 'later' }))).toEqual([])
  })
})
