import { describe, expect, it } from 'vitest'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import { classifyCommandCodeMessage } from './classification'
import { commandCodeNotificationEntry } from './extractors/notification'
import { commandCodeResultDivider } from './extractors/resultDivider'
import { commandCodeNeedsRequest, commandCodeSpanRole } from './spanRole'
import './plugin'

const provider = AgentProvider.COMMAND_CODE
function event(type: string, fields: Record<string, unknown> = {}) {
  return {
    type: 'event',
    seq: 1,
    event: { type, ...fields },
  }
}

describe('command code provider', () => {
  it('identifies a stored start only for the history filter', () => {
    const plugin = providerFor(provider)
    expect(plugin?.transcript.compactionStart?.(event('compaction_start'))).toBe(true)
    expect(plugin?.transcript.compactionStart?.(event('compaction_outcome', { outcome: 'summarized' }))).toBe(false)
    expect(plugin?.transcript.compactionStart?.({
      event: { type: 'compaction_start' },
    })).toBe(false)
    expect(classifyCommandCodeMessage(input(event('compaction_start'), null, provider)).kind).toBe('unknown')
  })

  it('declares the native attachment and permission options', () => {
    const plugin = providerFor(provider)
    expect(plugin?.configuration?.attachments).toEqual({
      text: true,
      image: true,
      pdf: false,
      audio: false,
      binary: false,
    })
    expect(plugin?.configuration?.planMode?.currentMode({})).toBe('default')
    expect(plugin?.configuration?.planMode?.currentMode({
      optionValues: { permissionMode: 'plan' },
    })).toBe('plan')
    expect(plugin?.controls?.permissionPresets).toEqual({
      bypass: {
        sets: { permissionMode: 'bypass' },
      },
    })
    // The Worker reads each request and builds each answer, and the shared fallback
    // displays a saved answer, so the presets are the whole control registration.
    expect(Object.keys(plugin?.controls ?? {})).toEqual(['permissionPresets'])
    expect(plugin?.configuration?.supportsSubagentSend).toBeUndefined()
  })

  it.each([
    [
      event('message_end', {
        content: [
          { type: 'text', text: 'Native answer.' },
        ],
      }),
      'assistant_text',
    ],
    [
      event('message_end', { content: [] }),
      'hidden',
    ],
    [
      event('thinking_end', { text: 'Native reasoning.' }),
      'assistant_thinking',
    ],
    [
      event('tool_queued', { toolCallId: 'call', toolName: 'shell_command' }),
      'tool_use',
    ],
    [
      event('tool_completed', { toolCallId: 'call', toolName: 'shell_command', result: [] }),
      'tool_result',
    ],
    [
      event('tool_errored', { toolCallId: 'call', error: 'Native error.' }),
      'tool_result',
    ],
    [
      event('api_retry', { attempt: 0, delayMs: 0, error: 'Native retry.' }),
      'notification',
    ],
    [
      event('subagent_progress', { toolCallId: 'spawn', toolName: 'read_file', toolInput: '/work/file' }),
      'notification',
    ],
    [
      event('run_end', {
        result: {
          nextState: [
            { text: 'Repeated context.' },
          ],
        },
      }),
      'unknown',
    ],
    [
      event('new_native_event'),
      'unknown',
    ],
    [
      {
        event: {
          type: 'message_end',
          content: [
            { type: 'text', text: 'Wrong envelope.' },
          ],
        },
      },
      'unknown',
    ],
    [
      {
        jsonrpc: '2.0',
        method: 'turn/completed',
        params: { turnId: 'turn_1', stopReason: 'end_turn' },
      },
      'result_divider',
    ],
  ] satisfies Array<[Record<string, unknown>, string]>)('classifies a captured native frame as %s', (frame, category) => {
    expect(classifyCommandCodeMessage(input(frame, null, provider)).kind).toBe(category)
  })

  it('reads native event notification threads', () => {
    const retry = event('api_retry', { attempt: 0, delayMs: 0, error: 'Native retry.' })
    const category = classifyCommandCodeMessage(input(undefined, {
      old_seqs: [],
      messages: [retry],
    }, provider))
    expect(category.kind).toBe('notification')
    expect(category).toMatchObject({
      entries: [
        {
          kind: 'retry',
          attempt: 0,
          delayMs: 0,
          error: 'Native retry.',
        },
      ],
    })
  })

  it('keeps retry zero values and omits absent values', () => {
    expect(commandCodeNotificationEntry(event('api_retry', {
      attempt: 0,
      delayMs: 0,
      error: { message: 'Native retry.' },
    }))).toEqual([
      {
        kind: 'retry',
        scope: 'api',
        attempt: 0,
        delayMs: 0,
        error: 'Native retry.',
      },
    ])
    expect(commandCodeNotificationEntry(event('api_retry'))).toEqual([
      { kind: 'retry', scope: 'api' },
    ])
  })

  it('pairs only native opening and finished tool frames', () => {
    expect(commandCodeSpanRole(input(event('tool_queued', { toolCallId: 'call' }), null, provider))).toBe('request')
    expect(commandCodeSpanRole(input(event('tool_completed', { toolCallId: 'call' }), null, provider))).toBe('result')
    expect(commandCodeSpanRole(input(event('tool_update', { toolCallId: 'call' }), null, provider))).toBe('other')
    expect(commandCodeSpanRole(input(event('tool_completed'), null, provider))).toBe('other')
  })

  // A turn that ends while a call runs stores the queued frame AGAIN, with a completion,
  // as the closing row. That copy is the final row of the span, and it states its own
  // arguments.
  it('places the closing copy of a queued frame on the result side', () => {
    const copy = {
      ...input(event('tool_queued', { toolCallId: 'call', toolName: 'shell_command' }), null, provider),
      completion: MessageCompletion.INTERRUPTED,
    }
    expect(commandCodeSpanRole(copy)).toBe('result')
    expect(commandCodeNeedsRequest(copy)).toBe(false)
  })

  it.each([
    ['tool_queued', false],
    ['tool_completed', true],
    ['tool_errored', true],
    ['tool_denied', true],
    ['tool_hook_blocked', true],
    ['tool_update', false],
  ] as const)('answers whether a %s frame needs its request: %s', (type, expected) => {
    const needsRequest = providerFor(provider)?.transcript.needsRequest
    expect(needsRequest).toBe(commandCodeNeedsRequest)
    expect(needsRequest?.(input(event(type, { toolCallId: 'call', toolName: 'shell_command' }), null, provider))).toBe(expected)
  })

  it('shows an explicit native failure at the turn boundary', () => {
    expect(drawTurnEnd(commandCodeResultDivider, {
      method: 'turn/completed',
      params: {
        stopReason: 'run_error',
        error: { message: 'Native connection failed.' },
      },
    }, MessageCompletion.ERROR)).toMatchObject({
      isError: true,
      label: expect.stringContaining('Native connection failed.'),
    })
    expect(commandCodeResultDivider({ method: 'another/method' }, 'ended')).toBeNull()
  })
})
