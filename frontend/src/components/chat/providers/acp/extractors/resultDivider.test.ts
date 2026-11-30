import { describe, expect, it, vi } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { turnEndDivider } from '../../../turnEndLabel'
import { acpDividerReader, acpResultDivider, acpStopReasonDivider } from './resultDivider'

// A wrapped turn end has to label the same way an unwrapped one does. The
// classifier and this reader read `stopReason` through one shared unwrap, so
// a row that classifies as `result_divider` always produces details here.
describe('acpResultDivider', () => {
  it('labels a wrapped turn end', () => {
    expect(drawTurnEnd(acpResultDivider, {
      id: 'msg-1',
      role: 'result',
      content: {
        stopReason: 'end_turn',
        usage: { totalTokens: 100 },
      },
    }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('qualifies a wrapped non-end_turn stop reason', () => {
    expect(drawTurnEnd(acpResultDivider, {
      role: 'result',
      content: { stopReason: 'max_tokens' },
    }, MessageCompletion.COMPLETE))
      .toEqual({ label: 'Turn ended (max_tokens)' })
  })

  it('reports a wrapped cancel as interrupted', () => {
    expect(drawTurnEnd(acpResultDivider, {
      role: 'result',
      content: { stopReason: 'cancelled' },
    }, MessageCompletion.INTERRUPTED))
      .toEqual({ label: 'Turn interrupted' })
  })
})

// A provider that ends a turn it started by itself states the protocol's own words,
// so the divider reads the same as the divider of a prompt.
describe('acpStopReasonDivider', () => {
  it.each([
    ['end_turn', 'ended', 'Turn ended'],
    ['max_tokens', 'ended', 'Turn ended (max_tokens)'],
    ['cancelled', 'interrupted', 'Turn interrupted'],
    ['', 'ended', 'Turn ended'],
  ] as const)('labels the stop reason %j for %s', (reason, outcome, label) => {
    expect(turnEndDivider(outcome, acpStopReasonDivider(reason, outcome))).toEqual({ label })
  })
})

describe('acpDividerReader', () => {
  const agentTurnEnd = (parent: Record<string, unknown>) => parent.method === 'vendor/end_turn'
    ? String(parent.reason ?? '')
    : undefined

  it('reads the provider\'s own turn end, and the prompt response otherwise', () => {
    const read = acpDividerReader(agentTurnEnd)
    expect(drawTurnEnd(read, { method: 'vendor/end_turn', reason: 'max_tokens' }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (max_tokens)' })
    expect(drawTurnEnd(read, { stopReason: 'cancelled' }, MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
    expect(drawTurnEnd(read, 'not an object', MessageCompletion.COMPLETE)).toBeNull()
  })

  // The hook answers undefined for "not a turn end" and the empty string for a turn
  // end that states no reason. The wrapped `max_tokens` below is what a truthiness
  // test would fall through to, so the label shows which of the two answered.
  it('reads an empty stop reason from the hook as a plain end, not as no answer', () => {
    const read = acpDividerReader(() => '')
    expect(drawTurnEnd(read, {
      role: 'result',
      content: { stopReason: 'max_tokens' },
    }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('asks the hook only about an object', () => {
    const agentTurnEnd = vi.fn(() => 'end_turn')
    const read = acpDividerReader(agentTurnEnd)
    expect(read(null, 'ended')).toBeNull()
    expect(read('end_turn', 'ended')).toBeNull()
    expect(read([
      { stopReason: 'end_turn' },
    ], 'ended')).toBeNull()
    expect(agentTurnEnd).not.toHaveBeenCalled()
  })

  it('reads the prompt response alone for a provider with no turn end of its own', () => {
    expect(drawTurnEnd(acpDividerReader(), { stopReason: 'end_turn' }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    expect(drawTurnEnd(acpDividerReader(), { method: 'vendor/end_turn', reason: 'x' }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })
})
