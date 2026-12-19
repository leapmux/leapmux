import { describe, expect, it } from 'vitest'
import { PASSED_VERDICT, ZCODE_VERIFIER_PROMPT, zcodeVerifierRule } from './goalVerifier'

describe('zcodeVerifierRule', () => {
  it('answers each verifier call with the verdict, and with no gate unless asked', () => {
    const rule = zcodeVerifierRule('verifier', PASSED_VERDICT)
    expect(rule).toMatchObject({
      name: 'verifier',
      priority: 'high',
      respond: { text: PASSED_VERDICT },
    })
    const body = rule.when?.body
    if (typeof body !== 'string')
      throw new TypeError('The verifier rule states one body pattern.')
    expect(ZCODE_VERIFIER_PROMPT).toMatch(new RegExp(body))
    expect(rule.respond).not.toHaveProperty('gate')
    expect(rule).not.toHaveProperty('once')
  })

  it('holds the verdict behind a gate, once', () => {
    const rule = zcodeVerifierRule('verifier', PASSED_VERDICT, { once: true, gate: 'first-check' })
    expect(rule).toMatchObject({
      once: true,
      respond: { text: PASSED_VERDICT, gate: 'first-check' },
    })
  })
})
