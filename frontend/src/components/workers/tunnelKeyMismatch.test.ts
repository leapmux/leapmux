import { describe, expect, it } from 'vitest'
import { TUNNEL_KEY_MISMATCH_ADVICE, TUNNEL_KEY_MISMATCH_LEAD, tunnelKeyMismatchMessage } from './tunnelKeyMismatch'

describe('tunnelKeyMismatchMessage', () => {
  // A toast holds one line of text, so the message states the explanation,
  // both fingerprints and the advice in the order that the Add tunnel dialog
  // lays them out.
  it('states the lead, the expected and the presented fingerprint, then the advice', () => {
    expect(tunnelKeyMismatchMessage({
      expectedFingerprint: 'deep-idea-obey-tack',
      presentedFingerprint: 'calm-lion-fern-arch',
    })).toBe(
      'The Hub reported a different Worker key. '
      + 'Expected: deep-idea-obey-tack. '
      + 'Presented: calm-lion-fern-arch. '
      + 'Compare the presented fingerprint with the one the Worker logs when it starts.',
    )
  })

  it('builds on the same two sentences that the Add tunnel dialog shows', () => {
    const message = tunnelKeyMismatchMessage({ expectedFingerprint: 'a', presentedFingerprint: 'b' })
    expect(message.startsWith(`${TUNNEL_KEY_MISMATCH_LEAD} `)).toBe(true)
    expect(message.endsWith(` ${TUNNEL_KEY_MISMATCH_ADVICE}`)).toBe(true)
  })
})
