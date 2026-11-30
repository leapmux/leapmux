import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { ampResultDivider } from './resultDivider'

describe('ampResultDivider', () => {
  it('reads a turn that ended', () => {
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'success',
      is_error: false,
      result: 'done',
      duration_ms: 2000,
    }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (2.0s)' })
    expect(drawTurnEnd(ampResultDivider, { type: 'result', subtype: 'success', is_error: false }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('reads a turn that failed, with Amp\'s reason', () => {
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'error_during_execution',
      is_error: true,
      error: 'Model Provider Overloaded',
    }, MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed — Model Provider Overloaded', isError: true })
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'error_during_execution',
      is_error: false,
      error: 'Tool failed',
    }, MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed — Tool failed', isError: true })
    expect(drawTurnEnd(ampResultDivider, { type: 'result', subtype: 'error_during_execution' }, MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('reads a failed row with its error reason regardless of subtype', () => {
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'success',
      is_error: true,
      error: 'boom',
    }, MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed — boom', isError: true })
  })

  it('states no duration that is not a number', () => {
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'success',
      is_error: false,
      duration_ms: '2000',
    }, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  // Amp reports a stop that the reader asked for as an error. LeapMux knows that it asked.
  it('reads a turn the reader stopped as interrupted, whatever the row says', () => {
    expect(drawTurnEnd(ampResultDivider, {
      type: 'result',
      subtype: 'error_during_execution',
      is_error: true,
      error: 'User cancelled (SIGINT/SIGTERM)',
    }, MessageCompletion.INTERRUPTED))
      .toEqual({ label: 'Turn interrupted' })
  })

  it('answers null for another row', () => {
    expect(ampResultDivider({ type: 'assistant' }, 'ended')).toBeNull()
    expect(ampResultDivider(null, 'ended')).toBeNull()
    expect(ampResultDivider('result', 'ended')).toBeNull()
  })
})
