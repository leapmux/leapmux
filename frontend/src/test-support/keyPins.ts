import type { WorkerKeyPinRecord } from '~/lib/browserStorage'
import type { WorkerKeyBundle } from '~/lib/workerKeyBundle'
import { p521 } from '@noble/curves/nist.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PRIVATE_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '~/generated/contracts/wire'
import { updateKeyPinState } from '~/lib/browserStorage'
import { readWorkerKeyPin } from '~/lib/keyPinStore'
import { encodeWorkerKeyBundle } from '~/lib/workerKeyBundle'

/** A complete composite key for storage tests that do not perform a handshake. */
export function testKeyPinHex(byte: string): string {
  return bytesToHex(encodeWorkerKeyBundle(testWorkerKeyBundle(Number.parseInt(byte, 16))))
}

/** Full-width keys for channel tests that replace the handshake. */
export function testWorkerKeyBundle(fill = 0): WorkerKeyBundle {
  const scalar = new Uint8Array(P521_PRIVATE_KEY_SIZE)
  new DataView(scalar.buffer).setUint16(scalar.length - 2, fill + 1)
  return {
    p521PublicKey: p521.getPublicKey(scalar, false),
    mlkemPublicKey: new Uint8Array(MLKEM_PUBLIC_KEY_SIZE).fill(fill),
    slhdsaPublicKey: new Uint8Array(SLHDSA_PUBLIC_KEY_SIZE).fill(fill),
  }
}

/**
 * Seed (or replace) one worker's stored key pin through the pin gateway.
 *
 * The gateway is the only writer of the pin rows, and its `record` change
 * validates the expectation a decision carries. A seed has no earlier
 * decision, so it reads the current state first and passes exactly what it
 * observed -- the same pair a `resolve` commit would carry. `firstSeen` is a
 * parameter on purpose: ordering assertions need values that do not depend on
 * the wall clock.
 */
export async function seedKeyPin(workerId: string, pin: WorkerKeyPinRecord): Promise<void> {
  const { pin: expectPin, removalRevision: expectRevision } = await readWorkerKeyPin(workerId)
  await updateKeyPinState({
    kind: 'record',
    workerId,
    pin,
    expectRevision,
    expectPin,
  })
}
