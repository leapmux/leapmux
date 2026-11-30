import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { openCodeResultDivider } from './resultDivider'

describe('openCodeResultDivider', () => {
  it('reads live execution and recovered idle endings', () => {
    expect(drawTurnEnd(openCodeResultDivider, { type: 'session.execution.succeeded', data: {} }, MessageCompletion.COMPLETE)?.label).toContain('ended')
    expect(drawTurnEnd(openCodeResultDivider, { type: 'idle', outcome: 'succeeded' }, MessageCompletion.COMPLETE)?.label).toContain('ended')
    expect(drawTurnEnd(openCodeResultDivider, {
      type: 'session.execution.interrupted',
      data: { reason: 'shutdown' },
    }, MessageCompletion.INTERRUPTED)?.label).toContain('interrupted')
  })

  it('keeps native failure details and the Worker interruption override', () => {
    const native = {
      type: 'session.execution.failed',
      data: {
        error: { type: 'api', message: 'model unavailable' },
      },
    }
    expect(drawTurnEnd(openCodeResultDivider, native, MessageCompletion.ERROR)).toMatchObject({ isError: true })
    expect(drawTurnEnd(openCodeResultDivider, native, MessageCompletion.ERROR)?.label).toContain('model unavailable')
    expect(drawTurnEnd(openCodeResultDivider, native, MessageCompletion.INTERRUPTED)?.label).toContain('interrupted')
  })

  it('rejects unrelated records and unknown projected outcomes', () => {
    expect(openCodeResultDivider(null, 'ended')).toBeNull()
    expect(openCodeResultDivider({ type: 'compaction' }, 'ended')).toBeNull()
    expect(openCodeResultDivider({ type: 'idle', outcome: 'unknown' }, 'ended')).toBeNull()
  })
})
