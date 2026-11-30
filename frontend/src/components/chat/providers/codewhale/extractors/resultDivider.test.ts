import { describe, expect, it } from 'vitest'
import { CODEWHALE_EVENT, CODEWHALE_TURN_STATUS } from '~/generated/contracts/codewhale-protocol'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { codewhaleEvent, itemFinished, turnCompleted } from '../toolResults.fixtures'
import { codewhaleResultDivider } from './resultDivider'

describe('codewhaleResultDivider', () => {
  it('states each ending the turn record reports', () => {
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Completed, { duration_ms: 2380 }), MessageCompletion.COMPLETE)).toStrictEqual({ label: 'Turn ended (2.4s)' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Interrupted), MessageCompletion.INTERRUPTED)).toStrictEqual({ label: 'Turn interrupted' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Canceled), MessageCompletion.INTERRUPTED)).toStrictEqual({ label: 'Turn interrupted' })
  })

  it('states the reason of a failed turn, and its long form as the detail', () => {
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed, { error: 'The model returned no output' }), MessageCompletion.ERROR))
      .toStrictEqual({ label: 'Turn failed — The model returned no output', isError: true })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed, { error: 'HTTP 500\n{"error":"boom"}' }), MessageCompletion.ERROR))
      .toStrictEqual({ label: 'Turn failed — HTTP 500', isError: true, detail: '{"error":"boom"}' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed), MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed', isError: true })
  })

  it('states the duration beside every ending, and no duration the record does not state', () => {
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Completed), MessageCompletion.COMPLETE)).toStrictEqual({ label: 'Turn ended' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Interrupted, { duration_ms: 1500 }), MessageCompletion.INTERRUPTED)).toStrictEqual({ label: 'Turn interrupted (1.5s)' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed, { duration_ms: 1500, error: 'boom' }), MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed (1.5s) — boom', isError: true })
    // A duration in another shape states none, rather than a wrong one.
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Completed, { duration_ms: '1500' }), MessageCompletion.COMPLETE)).toStrictEqual({ label: 'Turn ended' })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Completed, { duration_ms: 0 }), MessageCompletion.COMPLETE)).toStrictEqual({ label: 'Turn ended (0ms)' })
  })

  it('states a failure whose error holds no words, or only a body, without a blank reason', () => {
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed, { error: ' \n \n' }), MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed', isError: true })
    expect(drawTurnEnd(codewhaleResultDivider, turnCompleted(CODEWHALE_TURN_STATUS.Failed, { error: 'HTTP 500\n\n  \n' }), MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed — HTTP 500', isError: true })
  })

  it('answers null for a status it does not know and for any other row', () => {
    expect(codewhaleResultDivider(turnCompleted('a_later_status'), 'ended')).toBeNull()
    expect(codewhaleResultDivider(itemFinished('agent_message', 'x'), 'ended')).toBeNull()
    expect(codewhaleResultDivider({ type: 'result' }, 'ended')).toBeNull()
  })

  it('answers null for a turn end that carries no turn record', () => {
    expect(codewhaleResultDivider(codewhaleEvent(CODEWHALE_EVENT.TurnCompleted, {}), 'ended')).toBeNull()
    expect(codewhaleResultDivider(codewhaleEvent(CODEWHALE_EVENT.TurnCompleted, { turn: 'completed' }), 'ended')).toBeNull()
  })
})
