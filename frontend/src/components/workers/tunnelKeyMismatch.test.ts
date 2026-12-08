import { describe, expect, it } from 'vitest'
import { keyFingerprintHex } from '~/lib/fingerprint'
import { testKeyPinHex } from '~/test-support/keyPins'
import { TUNNEL_KEY_MISMATCH_ADVICE, TUNNEL_KEY_MISMATCH_LEAD, tunnelKeyMismatchMessage } from './tunnelKeyMismatch'

describe('tunnelKeyMismatchMessage', () => {
  // A toast holds one line of text, so the message states the explanation,
  // both SHA-256 digests and the advice.
  it('states the lead, the expected and the presented fingerprint, then the advice', () => {
    const expectedPublicKeyHex = testKeyPinHex('10')
    const presentedPublicKeyHex = testKeyPinHex('11')
    expect(tunnelKeyMismatchMessage({
      expectedPublicKeyHex,
      presentedPublicKeyHex,
    })).toBe(
      'The Hub reported a different Worker key. '
      + `Expected: ${keyFingerprintHex(expectedPublicKeyHex)}. `
      + `Presented: ${keyFingerprintHex(presentedPublicKeyHex)}. `
      + 'Compare the announced key with the Worker console before creating this tunnel.',
    )
  })

  it('builds on the same two sentences that the Add tunnel dialog shows', () => {
    const message = tunnelKeyMismatchMessage({
      expectedPublicKeyHex: 'aa'.repeat(32),
      presentedPublicKeyHex: 'bb'.repeat(32),
    })
    expect(message.startsWith(`${TUNNEL_KEY_MISMATCH_LEAD} `)).toBe(true)
    expect(message.endsWith(` ${TUNNEL_KEY_MISMATCH_ADVICE}`)).toBe(true)
  })
})
