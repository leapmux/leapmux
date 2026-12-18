import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import { devinCompactionBoundary, devinNotificationEntry } from './notification'
import './plugin'

function line(method: string, params: Record<string, unknown>): Record<string, unknown> {
  return {
    jsonrpc: '2.0',
    method: `_cognition.ai/${method}`,
    params: { sessionId: 's', ...params },
  }
}

describe('devin native notifications', () => {
  const plugin = providerFor(AgentProvider.DEVIN)!

  it.each([
    [
      'a retry',
      line('connection_retry', { attempt: 2, maxAttempts: 3, isStreamRetry: false }),
      {
        kind: 'retry',
        scope: 'api',
        attempt: 2,
        maxAttempts: 3,
      },
    ],
    [
      'a completed compaction',
      line('compaction', { status: 'completed', summary: 'what happened' }),
      { kind: 'compaction', phase: 'end', outcome: 'completed' },
    ],
    [
      'a failed compaction',
      line('compaction', { status: 'failed' }),
      { kind: 'compaction', phase: 'end', outcome: 'failed' },
    ],
    [
      'a notice about the account',
      line('agentNotification', { severity: 'warning', title: 'Low balance', body: 'Add credits.' }),
      { kind: 'text', text: 'Low balance: Add credits.' },
    ],
    [
      'a notice without a title',
      line('agentNotification', { title: ' ', body: 'Add credits.' }),
      { kind: 'text', text: 'Add credits.' },
    ],
  ])('reads %s', (_name, message, expected) => {
    expect(plugin.transcript.classify(input(message, null, AgentProvider.DEVIN))).toEqual({
      kind: 'notification',
      entries: [expected],
    })
    expect(plugin.transcript.notificationEntry?.(message)).toEqual([expected])
  })

  it('leaves out counts that are no counts', () => {
    expect(devinNotificationEntry(line('connection_retry', { attempt: -1, maxAttempts: 'many' }))).toEqual([
      { kind: 'retry', scope: 'api' },
    ])
  })

  it.each([
    [
      'a start',
      line('compaction', { status: 'started' }),
    ],
    [
      'an unknown status',
      line('compaction', { status: 'paused' }),
    ],
    [
      'an empty notice',
      line('agentNotification', {}),
    ],
    [
      'another method',
      line('turn_stats', { used: 1 }),
    ],
    [
      'a line without params',
      { jsonrpc: '2.0', method: '_cognition.ai/compaction' },
    ],
  ])('reads no entry from %s', (_name, message) => {
    expect(devinNotificationEntry(message)).toEqual([])
    expect(devinCompactionBoundary(message)).toBeNull()
  })

  it('takes each end of a compaction as a boundary of the context', () => {
    expect(devinCompactionBoundary(line('compaction', { status: 'completed' }))).toEqual({})
    expect(devinCompactionBoundary(line('compaction', { status: 'failed' }))).toEqual({})
    expect(devinCompactionBoundary(line('connection_retry', { attempt: 1 }))).toBeNull()
    expect(plugin.session?.compactionBoundaryFromMessage?.(input(line('compaction', { status: 'completed' })))).toEqual({})
  })
})
