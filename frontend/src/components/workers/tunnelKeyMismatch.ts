import type { TunnelKeyMismatch } from '~/api/platformBridge'
import { keyFingerprintHex } from '~/lib/fingerprint'

/**
 * The words that explain a Worker key mismatch of a Desktop tunnel. Flows
 * outside the Add tunnel dialog (such as Open in system browser) show
 * `tunnelKeyMismatchMessage` in a toast so the user sees the SHA-256 digests
 * of both keys and what to compare them against.
 */
export const TUNNEL_KEY_MISMATCH_LEAD = 'The Hub reported a different Worker key.'
export const TUNNEL_KEY_MISMATCH_ADVICE = 'Compare the announced key with the Worker console before creating this tunnel.'

/** The mismatch as one message, for a toast. */
export function tunnelKeyMismatchMessage(mismatch: TunnelKeyMismatch): string {
  return `${TUNNEL_KEY_MISMATCH_LEAD} Expected: ${keyFingerprintHex(mismatch.expectedPublicKeyHex)}. Presented: ${keyFingerprintHex(mismatch.presentedPublicKeyHex)}. ${TUNNEL_KEY_MISMATCH_ADVICE}`
}
