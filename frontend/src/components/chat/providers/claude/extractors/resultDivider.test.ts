import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { claudeResultDivider } from './resultDivider'

/** The envelope the command line interface closes a turn with. */
function resultFrame(extra: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    type: 'result',
    duration_ms: 1200,
    is_error: true,
    ...extra,
  }
}

describe('claudeResultDivider', () => {
  it('answers null for a frame that is no result envelope', () => {
    expect(claudeResultDivider({ type: 'assistant' }, 'ended')).toBeNull()
    expect(claudeResultDivider('not an object', 'ended')).toBeNull()
  })

  it('joins the stated reasons into the detail of a non-success subtype', () => {
    const divider = drawTurnEnd(claudeResultDivider, resultFrame({
      subtype: 'error_during_execution',
      errors: ['first', 'second'],
    }), MessageCompletion.ERROR)
    expect(divider?.detail).toBe('first\nsecond')
    expect(divider?.isError).toBe(true)
  })

  // `errors` arrives off the wire, and both branches JOIN the list into the words a
  // reader sees. A cast let an object through, and the join wrote "[object Object]"
  // where the reason belongs.
  it('drops a reason entry that is no string', () => {
    const errors = [
      'first',
      { code: 500 },
      42,
      null,
      'second',
    ]
    expect(drawTurnEnd(claudeResultDivider, resultFrame({ subtype: 'error_during_execution', errors }), MessageCompletion.ERROR)?.detail).toBe('first\nsecond')
    expect(drawTurnEnd(claudeResultDivider, resultFrame({ errors }), MessageCompletion.ERROR)?.label).toContain('first; second')
  })

  it('falls back to the result text when every stated reason is unreadable', () => {
    const divider = drawTurnEnd(claudeResultDivider, resultFrame({
      subtype: 'error_during_execution',
      errors: [
        { code: 500 },
      ],
      result: 'the raw reason',
    }), MessageCompletion.ERROR)
    expect(divider?.detail).toBe('the raw reason')
  })

  it('answers an interrupted turn with duration and no reason or detail', () => {
    const divider = drawTurnEnd(claudeResultDivider, resultFrame({
      errors: ['ignored'],
    }), MessageCompletion.INTERRUPTED)
    expect(divider).toEqual({ label: 'Turn interrupted (1.2s)' })
  })

  it('draws a result with terminal_reason aborted_tools as interrupted with no reason', () => {
    const divider = drawTurnEnd(claudeResultDivider, {
      type: 'result',
      subtype: 'error_during_execution',
      is_error: true,
      terminal_reason: 'aborted_tools',
      errors: ['aborted'],
    }, MessageCompletion.INTERRUPTED)
    expect(divider).toEqual({ label: 'Turn interrupted' })
  })
})
