import { describe, expect, it } from 'vitest'
import { ZCODE_EVENT, ZCODE_FAILED_RESULT, ZCODE_RESULT } from '~/generated/contracts/zcode-protocol'
import { zcodeResultDivider } from './resultDivider'

function zcodeEvent(type: string, payload: Record<string, unknown>) {
  return {
    type,
    payload,
  }
}

describe('zcodeResultDivider', () => {
  it('gives each member of ZCODE_FAILED_RESULT a non-empty reason text for failed', () => {
    for (const resultType of ZCODE_FAILED_RESULT) {
      const details = zcodeResultDivider(
        zcodeEvent(ZCODE_EVENT.TurnCompleted, { resultType, duration: 1200 }),
        'failed',
      )
      expect(details?.reason, `missing reason for ${resultType}`).toBeTruthy()
      expect(details?.durationMs).toBe(1200)
    }
  })

  it('gives success no reason for ended and cancelled the duration only for interrupted', () => {
    expect(zcodeResultDivider(
      zcodeEvent(ZCODE_EVENT.TurnCompleted, { resultType: ZCODE_RESULT.Success, duration: 2400 }),
      'ended',
    )).toEqual({ durationMs: 2400 })
    expect(zcodeResultDivider(
      zcodeEvent(ZCODE_EVENT.TurnCompleted, { resultType: ZCODE_RESULT.Cancelled, duration: 900 }),
      'interrupted',
    )).toEqual({ durationMs: 900 })
  })

  it('gives a turn.failed frame its code, its message and its detail block', () => {
    expect(zcodeResultDivider(
      zcodeEvent(ZCODE_EVENT.TurnFailed, {
        error: {
          code: 'provider_error',
          message: 'Upstream failed',
          detail: 'HTTP 502\nBad Gateway',
        },
      }),
      'failed',
    )).toEqual({
      qualifiers: ['provider_error'],
      reason: 'Upstream failed',
      detail: 'HTTP 502\nBad Gateway',
    })
  })
})
