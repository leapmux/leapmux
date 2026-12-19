import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import './plugin'

const retryFrame = {
  jsonrpc: '2.0',
  method: '_x.ai/session_notification',
  params: {
    sessionId: 's1',
    update: {
      sessionUpdate: 'retry_state',
      type: 'retrying',
      attempt: 2,
      max_retries: 15,
      reason: 'reqwest error stream',
    },
  },
}

function notification(update: Record<string, unknown>): Record<string, unknown> {
  return {
    jsonrpc: '2.0',
    method: '_x.ai/session_notification',
    params: { sessionId: 's1', update },
  }
}

describe('grok native notifications', () => {
  const plugin = providerFor(AgentProvider.GROK_BUILD)!

  it('reads a retry state as one api retry entry', () => {
    const entries = [
      {
        kind: 'retry',
        scope: 'api',
        attempt: 2,
        maxAttempts: 15,
        error: 'reqwest error stream',
      },
    ]
    expect(plugin.transcript.notificationEntry?.(retryFrame)).toEqual(entries)
    expect(plugin.transcript.classify(input(retryFrame, undefined, AgentProvider.GROK_BUILD))).toEqual({ kind: 'notification', entries })
  })

  it('reads a completed compaction with its token counts', () => {
    const frame = notification({ sessionUpdate: 'auto_compact_completed', tokens_before: 120000, tokens_after: 30000 })
    const entries = [
      {
        kind: 'compaction',
        phase: 'end',
        detail: { pre: 120000, post: 30000 },
        outcome: 'completed',
      },
    ]
    expect(plugin.transcript.notificationEntry?.(frame)).toEqual(entries)
    expect(plugin.session?.compactionBoundaryFromMessage?.(input(frame))).toEqual({ pre: 120000, post: 30000 })
  })

  it('reads a failed compaction with its error', () => {
    const frame = notification({ sessionUpdate: 'auto_compact_failed', error: 'the provider refused the summary' })
    expect(plugin.transcript.notificationEntry?.(frame)).toEqual([
      {
        kind: 'compaction',
        phase: 'end',
        outcome: 'failed',
        error: 'the provider refused the summary',
      },
    ])
  })

  it('reads a cancelled compaction as aborted', () => {
    const frame = notification({ sessionUpdate: 'auto_compact_cancelled' })
    expect(plugin.transcript.notificationEntry?.(frame)).toEqual([
      { kind: 'compaction', phase: 'end', outcome: 'aborted' },
    ])
    expect(plugin.session?.compactionBoundaryFromMessage?.(input(frame))).toEqual({})
  })

  it('leaves other frames unknown', () => {
    for (const frame of [
      notification({ sessionUpdate: 'auto_compact_started', percent_of_window: 81 }),
      notification({ sessionUpdate: 'retry_state', type: 'exhausted' }),
      {},
    ]) {
      expect(plugin.transcript.notificationEntry?.(frame)).toEqual([])
      expect(plugin.transcript.classify(input(frame, undefined, AgentProvider.GROK_BUILD))).toEqual({ kind: 'unknown' })
    }
  })
})

describe('stored Grok notifications', () => {
  const plugin = providerFor(AgentProvider.GROK_BUILD)!

  it('hides settings and each announcement snapshot but preserves unknown methods and requests', () => {
    for (const method of ['_x.ai/settings/update', '_x.ai/announcements/update']) {
      for (const gen of [1797693829, 1797693844]) {
        const frame = {
          jsonrpc: '2.0',
          method,
          params: { gen },
        }
        expect(plugin.transcript.classify(input(frame, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'hidden' })
        expect(plugin.transcript.classify(input({ ...frame, id: null }, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'hidden' })
        expect(plugin.transcript.classify(input({ ...frame, id: 0 }, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'unknown' })
      }
    }
    expect(plugin.transcript.classify(input({ method: '_x.ai/unknown/update' }, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'unknown' })
  })

  it('uses structured quota details independently of diagnostic wording', () => {
    const frame = {
      type: 'agent_error',
      error: 'A different diagnostic.',
      rpc_error: {
        code: -32003,
        message: 'Rate limited',
        data: { message: 'Weekly usage limit reached.' },
      },
    }
    expect(plugin.transcript.classify(input(frame, null, AgentProvider.GROK_BUILD))).toEqual({
      kind: 'notification',
      entries: [
        { kind: 'text', text: 'Weekly usage limit reached.' },
      ],
    })
  })

  it('preserves unrelated or malformed diagnostics', () => {
    for (const error of [
      'prompt failed: json-rpc error -32603: Rate limited: {"message":"another error"}',
      'prompt failed: json-rpc error -32003: Rate limited: {',
      'prompt failed: json-rpc error -32003: Rate limited: {"message":null}',
      'prompt failed: json-rpc error -32003: Rate limited: {"message":"  "}',
    ]) {
      expect(plugin.transcript.classify(input({ type: 'agent_error', error }, null, AgentProvider.GROK_BUILD))).toEqual({
        kind: 'notification',
        entries: [
          { kind: 'text', text: error },
        ],
      })
    }
  })

  it('shows the weekly limit and recovery options in a mixed notification thread', () => {
    const message = 'Weekly usage limit reached. It resets in 4 days.: Buy credits to keep going now, or upgrade your plan for more weekly usage.'
    const error = `prompt failed: json-rpc error -32003: Rate limited: ${JSON.stringify({ message, failure: 'usage_pricing_required' })}`
    const wrapper = {
      old_seqs: [],
      messages: [
        { type: 'agent_error', error },
        { type: 'agent_error', error: 'another failure' },
      ],
    }
    expect(plugin.transcript.classify(input(undefined, wrapper, AgentProvider.GROK_BUILD))).toEqual({
      kind: 'notification',
      entries: [
        { kind: 'text', text: 'Weekly usage limit reached. It resets in 4 days. Buy credits to keep going now, or upgrade your plan for more weekly usage.' },
        { kind: 'text', text: 'another failure' },
      ],
    })
    expect(wrapper.messages[0]?.error).toBe(error)
  })
})
