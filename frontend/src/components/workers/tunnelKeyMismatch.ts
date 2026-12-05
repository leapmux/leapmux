import type { TunnelKeyMismatch } from '~/api/platformBridge'

/**
 * The words that explain a Worker key mismatch of a Desktop tunnel. The Add
 * tunnel dialog lays them out around the two fingerprints, and every other
 * flow that creates a tunnel shows `tunnelKeyMismatchMessage`, so the user
 * reads one explanation wherever the mismatch appears.
 */
export const TUNNEL_KEY_MISMATCH_LEAD = 'The Hub reported a different Worker key.'
export const TUNNEL_KEY_MISMATCH_ADVICE = 'Compare the presented fingerprint with the one the Worker logs when it starts.'

/** The mismatch as one message, for a toast. */
export function tunnelKeyMismatchMessage(mismatch: TunnelKeyMismatch): string {
  return `${TUNNEL_KEY_MISMATCH_LEAD} Expected: ${mismatch.expectedFingerprint}. Presented: ${mismatch.presentedFingerprint}. ${TUNNEL_KEY_MISMATCH_ADVICE}`
}
