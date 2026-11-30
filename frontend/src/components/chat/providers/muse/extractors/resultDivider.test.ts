import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { museResultDivider } from './resultDivider'

describe('museResultDivider', () => {
  it('keeps an unknown native outcome visible without inventing an error', () => {
    const frame = {
      method: 'turn/completed',
      params: { terminal: 'futureFinal', durationMs: 0 },
    }
    expect(drawTurnEnd(museResultDivider, frame, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (0ms) — Unknown Muse outcome: futureFinal' })
    expect(frame.params.terminal).toBe('futureFinal')
  })

  it.each([
    [
      'completed',
      MessageCompletion.COMPLETE,
      'Turn ended — Native reason',
      undefined,
    ],
    [
      'cancelled',
      MessageCompletion.INTERRUPTED,
      'Turn interrupted — Native reason',
      undefined,
    ],
    [
      'failed',
      MessageCompletion.ERROR,
      'Turn failed — Native reason',
      true,
    ],
  ])('keeps the native %s outcome and cause', (terminal, completion, label, isError) => {
    const result = drawTurnEnd(museResultDivider, {
      method: 'turn/completed',
      params: {
        terminal,
        error: { message: 'Native reason' },
      },
    }, completion)
    expect(result?.label).toBe(label)
    expect(result?.isError).toBe(isError)
  })

  it.each([
    null,
    {},
    { method: 'other' },
  ])('ignores a frame with no native turn completion: %s', (frame) => {
    expect(museResultDivider(frame, 'ended')).toBeNull()
  })
})
