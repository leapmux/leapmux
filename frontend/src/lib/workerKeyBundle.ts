import type { EncryptionMode, WorkerPublicKeys } from '~/generated/proto/leapmux/v1/channel_pb'
import { MLKEM_PUBLIC_KEY_SIZE, P521_PUBLIC_KEY_SIZE, SLHDSA_PUBLIC_KEY_SIZE } from '~/generated/contracts/wire'
import { concatBytes } from './bytes'
import { protocolNameForMode } from './channelEncryptionMode'
import { ChannelError } from './channelError'
import { formatErrorMessage } from './errors'

const COMPOSITE_WORKER_KEY_HEX_LENGTH = 2 * (P521_PUBLIC_KEY_SIZE + MLKEM_PUBLIC_KEY_SIZE + SLHDSA_PUBLIC_KEY_SIZE)

/** Whether the pin contains the canonical hex encoding of all three public keys. */
export function isCompositeWorkerKeyHex(value: unknown): value is string {
  return typeof value === 'string'
    && value.length === COMPOSITE_WORKER_KEY_HEX_LENGTH
    && !/[^0-9a-f]/.test(value)
}

/**
 * Worker Noise public-key material shared by transport open, TOFU pin resolve,
 * and ChannelSession handshake. One type so the three seams cannot drift.
 */
export interface WorkerKeyBundle {
  p521PublicKey: Uint8Array
  mlkemPublicKey: Uint8Array
  slhdsaPublicKey: Uint8Array
}

export function validateWorkerHandshakeMode(workerId: string, mode: EncryptionMode): void {
  try {
    protocolNameForMode(mode)
  }
  catch (err) {
    throw malformedReply(`worker ${workerId} advertised an unsupported encryption mode: ${formatErrorMessage(err)}`)
  }
}

export function requireP521Encoding(encoded: Uint8Array): void {
  if (encoded.length !== P521_PUBLIC_KEY_SIZE)
    throw new Error(`P-521 public key is ${encoded.length} bytes, want ${P521_PUBLIC_KEY_SIZE}`)
  if (encoded[0] !== 4)
    throw new Error('P-521 public key must start with the uncompressed SEC 1 prefix')
}

export function encodeWorkerKeyBundle(bundle: WorkerKeyBundle): Uint8Array {
  requireP521Encoding(bundle.p521PublicKey)
  if (bundle.mlkemPublicKey.length !== MLKEM_PUBLIC_KEY_SIZE || bundle.slhdsaPublicKey.length !== SLHDSA_PUBLIC_KEY_SIZE)
    throw new Error('The Worker public key bundle has incomplete post-quantum keys.')
  return concatBytes(bundle.p521PublicKey, bundle.mlkemPublicKey, bundle.slhdsaPublicKey)
}

/**
 * The key bundle of the worker public keys that the hub reported, or a
 * ChannelError when the Hub sent an invalid encoding. The session worker checks
 * the point on the curve before the client resolves trust.
 *
 * The check runs before any pin decision. An absent key set used to become
 * three empty keys: a pinned worker then showed a "key differs" prompt with a
 * zero-byte fingerprint, and accepting it started a handshake with an empty
 * P521 key. Every encryption mode takes all three keys, because the hub
 * refuses a worker hello without them and the pin covers all three.
 */
export function workerKeyBundleFromWire(workerId: string, keys: WorkerPublicKeys | undefined): WorkerKeyBundle {
  if (!keys)
    throw malformedReply(`the hub sent no public keys for worker ${workerId}`)
  const bundle = {
    p521PublicKey: requireKeySize(workerId, 'P-521', keys.p521, P521_PUBLIC_KEY_SIZE),
    mlkemPublicKey: requireKeySize(workerId, 'ML-KEM', keys.mlkem, MLKEM_PUBLIC_KEY_SIZE),
    slhdsaPublicKey: requireKeySize(workerId, 'SLH-DSA', keys.slhdsa, SLHDSA_PUBLIC_KEY_SIZE),
  }
  try {
    requireP521Encoding(bundle.p521PublicKey)
  }
  catch (err) {
    throw malformedReply(`the hub sent an invalid P-521 public key for worker ${workerId}: ${formatErrorMessage(err)}`)
  }
  return bundle
}

function requireKeySize(workerId: string, algorithm: string, key: Uint8Array, size: number): Uint8Array {
  if (key.length !== size)
    throw malformedReply(`the ${algorithm} public key that the hub sent for worker ${workerId} is ${key.length} bytes, not ${size}`)
  return key
}

/** A malformed hub reply is a transport fault, but not a dropped link. */
function malformedReply(detail: string): ChannelError {
  return new ChannelError('transport', `open channel: ${detail}`, { disconnected: false })
}
