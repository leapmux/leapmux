import type { TunnelKeyMismatch } from '~/api/platformBridge'
import { keyFingerprintHex } from '~/lib/fingerprint'
import { WORKER_KEY_COMMAND, WORKER_KEY_LINE } from '~/lib/workerKeyStatus'

/**
 * The words that explain a Worker key mismatch of a Desktop tunnel. Flows
 * outside the Add Tunnel dialog (such as Open in System Browser) show
 * `tunnelKeyMismatchMessage` in a toast so the user sees the SHA-256 digests
 * of both keys and what to compare them against.
 */
export const TUNNEL_KEY_MISMATCH_LEAD = 'The Hub reported a different Worker key.'
export const TUNNEL_KEY_MISMATCH_ADVICE = `Before you create this tunnel, run ${WORKER_KEY_COMMAND} on the machine of the Worker, and compare its line “${WORKER_KEY_LINE}” with the key that the Hub presented.`

/** The mismatch as one message, for a toast. */
export function tunnelKeyMismatchMessage(mismatch: TunnelKeyMismatch): string {
  return `${TUNNEL_KEY_MISMATCH_LEAD} Expected: ${keyFingerprintHex(mismatch.expectedPublicKeyHex)}. Presented: ${keyFingerprintHex(mismatch.presentedPublicKeyHex)}. ${TUNNEL_KEY_MISMATCH_ADVICE}`
}
