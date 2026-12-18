import { describe, expect, it } from 'vitest'
import { MESSAGE_METADATA_FIELD } from '~/generated/contracts/worker-vocab'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { hermesEvent } from '../testRows.fixtures'
import { hermesResultDivider } from './resultDivider'
import '../plugin'

function end(payload: Record<string, unknown>, type = 'message.complete') {
  return {
    ...hermesEvent(type, payload),
    [MESSAGE_METADATA_FIELD.DurationMs]: 1200,
  }
}

describe('hermesResultDivider', () => {
  it('states the measured duration of a turn', () => {
    expect(drawTurnEnd(hermesResultDivider, end({ outcome: 'completed', text: 'Done.' }), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (1.2s)' })
    expect(drawTurnEnd(hermesResultDivider, end({ outcome: 'cancelled', text: 'Partial' }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted (1.2s)' })
  })

  it('states the failure in the words of Hermes', () => {
    expect(drawTurnEnd(hermesResultDivider, end({
      outcome: 'failed',
      text: 'custom rejected your API key.\n\nProvider said: HTTP 401',
      failure_reason: 'auth',
    }), MessageCompletion.ERROR)).toEqual({
      label: 'Turn failed (1.2s, auth)',
      isError: true,
      detail: 'custom rejected your API key.\n\nProvider said: HTTP 401',
    })
    expect(drawTurnEnd(hermesResultDivider, end({ outcome: 'failed', text: ' ' }), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed (1.2s)', isError: true })
  })

  it('states why a subagent failed', () => {
    expect(drawTurnEnd(hermesResultDivider, end({ status: 'timeout', summary: 'No answer in time' }, 'subagent.complete'), MessageCompletion.ERROR))
      .toMatchObject({ isError: true, detail: 'No answer in time' })
    expect(drawTurnEnd(hermesResultDivider, end({ status: 'error', error: 'HTTP 500', summary: 'x' }, 'subagent.complete'), MessageCompletion.ERROR))
      .toMatchObject({ detail: 'HTTP 500' })
  })

  it('refuses another row', () => {
    for (const row of [
      undefined,
      {},
      hermesEvent('tool.complete'),
      { type: 'message.complete' },
    ])
      expect(hermesResultDivider(row, 'ended')).toBeNull()
  })
})
