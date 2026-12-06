import type { HandshakeState, NoiseEntropy, Session } from './noise'
import type { SlhDsaVerify } from './slhDsaVerifyHere'
import type { WorkerKeyBundle } from './workerKeyBundle'
import type { EncryptionMode } from '~/generated/proto/leapmux/v1/channel_pb'
import { ml_kem1024 } from '@noble/post-quantum/ml-kem.js'
import {
  AEAD_TAG_SIZE,
  HANDSHAKE_MODE_SIZE,
  MLKEM_CIPHERTEXT_SIZE,
  NOISE_HANDSHAKE_SIGNATURE_LABEL,
  P521_PUBLIC_KEY_SIZE,
  SLHDSA_SIG_SIZE,
} from '~/generated/contracts/wire'
import { concatBytes } from './bytes'
import { checkHandshakeMode, clearHandshakeSecrets, encapsulateMlkem, encryptStaticMlkem, mixP521, modePrefix, p521SharedSecret, prepareInitiatorHandshake, systemEntropy } from './noise'

const EMPTY = new Uint8Array(0)
const MESSAGE_2_CIPHERTEXT_OFFSET = HANDSHAKE_MODE_SIZE + P521_PUBLIC_KEY_SIZE
const MESSAGE_2_PAYLOAD_OFFSET = MESSAGE_2_CIPHERTEXT_OFFSET + MLKEM_CIPHERTEXT_SIZE + AEAD_TAG_SIZE
const MESSAGE_2_SIGNATURE_OFFSET = MESSAGE_2_PAYLOAD_OFFSET + AEAD_TAG_SIZE
const MESSAGE_2_SIZE = MESSAGE_2_SIGNATURE_OFFSET + SLHDSA_SIG_SIZE

export interface HybridHandshakeState extends HandshakeState {
  mlkemEphemeralSecretKey: Uint8Array
  slhdsaPublicKey: Uint8Array
}

function generateMlkemKey(entropy: NoiseEntropy): { publicKey: Uint8Array, secretKey: Uint8Array } {
  const seed = entropy.mlkemKeygenSeed()
  try {
    return ml_kem1024.keygen(seed)
  }
  finally {
    seed.fill(0)
  }
}

/** Build post-quantum message 1 with production randomness. */
export function initiatorHandshake1(workerId: string, mode: EncryptionMode, keys: WorkerKeyBundle): {
  handshakeState: HybridHandshakeState
  message1: Uint8Array
} {
  return initiatorHandshake1WithEntropy(systemEntropy, workerId, mode, keys)
}

export function initiatorHandshake1WithEntropy(entropy: NoiseEntropy, workerId: string, mode: EncryptionMode, keys: WorkerKeyBundle): {
  handshakeState: HybridHandshakeState
  message1: Uint8Array
} {
  const handshakeState = prepareInitiatorHandshake(entropy, workerId, mode, keys)
  const { ss, e } = handshakeState
  let ephemeralSecretKey: Uint8Array | null = null
  try {
    const ephemeral = generateMlkemKey(entropy)
    ephemeralSecretKey = ephemeral.secretKey
    const encryptedKey = ss.encryptAndHash(ephemeral.publicKey)
    const encryptedStatic = encryptStaticMlkem(ss, entropy, keys.mlkemPublicKey)
    const payload = ss.encryptAndHash(EMPTY)
    return {
      handshakeState: {
        ...handshakeState,
        mlkemEphemeralSecretKey: ephemeralSecretKey,
        slhdsaPublicKey: keys.slhdsaPublicKey.slice(),
      },
      message1: concatBytes(modePrefix(mode), e.publicKey, encryptedKey, encryptedStatic, payload),
    }
  }
  catch (err) {
    clearHandshakeSecrets(handshakeState)
    ephemeralSecretKey?.fill(0)
    throw err
  }
}

/** Zero every secret of a hybrid handshake state. Idempotent. */
export function clearHandshakeState(state: HybridHandshakeState): void {
  clearHandshakeSecrets(state)
  state.mlkemEphemeralSecretKey.fill(0)
}

export interface RekeyPQOffer {
  staticCipherText: Uint8Array
  ephemeralPublicKey: Uint8Array
  staticSharedSecret: Uint8Array
  ephemeralSecretKey: Uint8Array
}

export function offerRekeyPQ(workerMlkemPub: Uint8Array): RekeyPQOffer {
  return offerRekeyPQWithEntropy(systemEntropy, workerMlkemPub)
}

export function offerRekeyPQWithEntropy(entropy: NoiseEntropy, workerMlkemPub: Uint8Array): RekeyPQOffer {
  let staticSharedSecret: Uint8Array | null = null
  try {
    const staticResult = encapsulateMlkem(entropy, workerMlkemPub)
    staticSharedSecret = staticResult.sharedSecret
    const ephemeral = generateMlkemKey(entropy)
    return {
      staticCipherText: staticResult.cipherText,
      ephemeralPublicKey: ephemeral.publicKey,
      staticSharedSecret,
      ephemeralSecretKey: ephemeral.secretKey,
    }
  }
  catch (err) {
    staticSharedSecret?.fill(0)
    throw err
  }
}

/** Complete an offer and clear its material on every exit. */
export function acceptRekeyPQ(offer: RekeyPQOffer, ephemeralCipherText: Uint8Array): Uint8Array {
  try {
    if (ephemeralCipherText.length !== MLKEM_CIPHERTEXT_SIZE)
      throw new Error(`noise: rekey ephemeral ML-KEM ciphertext is ${ephemeralCipherText.length} bytes, want ${MLKEM_CIPHERTEXT_SIZE}`)
    const ephemeralSharedSecret = ml_kem1024.decapsulate(ephemeralCipherText, offer.ephemeralSecretKey)
    try {
      return concatBytes(offer.staticSharedSecret, ephemeralSharedSecret)
    }
    finally {
      ephemeralSharedSecret.fill(0)
    }
  }
  finally {
    clearRekeyPQOffer(offer)
  }
}

export function clearRekeyPQOffer(offer: RekeyPQOffer): void {
  offer.staticCipherText.fill(0)
  offer.ephemeralPublicKey.fill(0)
  offer.staticSharedSecret.fill(0)
  offer.ephemeralSecretKey.fill(0)
}

/** Derive the fresh P-521 and paired ML-KEM inputs. */
export function deriveRekeySecrets(
  localEphemeralPriv: Uint8Array,
  peerEphemeralPub: Uint8Array,
  pqSharedSecret: Uint8Array,
): { dhSecret: Uint8Array, pqSecret: Uint8Array } {
  if (pqSharedSecret.length !== 64)
    throw new Error('noise: rekey requires both ML-KEM secrets')
  return {
    dhSecret: p521SharedSecret(localEphemeralPriv, peerEphemeralPub),
    pqSecret: pqSharedSecret,
  }
}

/** Complete the post-quantum handshake and verify its domain-separated hash. */
export async function initiatorHandshake2(state: HybridHandshakeState, message2: Uint8Array, verify: SlhDsaVerify): Promise<Session> {
  const { ss, e } = state
  try {
    checkHandshakeMode(message2, state.mode)
    if (message2.length !== MESSAGE_2_SIZE)
      throw new Error(`noise-hybrid: message2 wrong size (${message2.length} !== ${MESSAGE_2_SIZE})`)
    const responderEphemeral = message2.subarray(HANDSHAKE_MODE_SIZE, MESSAGE_2_CIPHERTEXT_OFFSET)
    ss.mixHash(responderEphemeral)
    mixP521(ss, e.privateKey, responderEphemeral)

    const ephemeralCiphertext = ss.decryptAndHash(message2.subarray(MESSAGE_2_CIPHERTEXT_OFFSET, MESSAGE_2_PAYLOAD_OFFSET))
    const ephemeralSharedSecret = ml_kem1024.decapsulate(ephemeralCiphertext, state.mlkemEphemeralSecretKey)
    try {
      ss.mixKey(ephemeralSharedSecret)
    }
    finally {
      ephemeralSharedSecret.fill(0)
    }
    ss.decryptAndHash(message2.slice(MESSAGE_2_PAYLOAD_OFFSET, MESSAGE_2_SIGNATURE_OFFSET))

    const signature = message2.slice(MESSAGE_2_SIGNATURE_OFFSET)
    const signatureInput = concatBytes(new TextEncoder().encode(NOISE_HANDSHAKE_SIGNATURE_LABEL), new Uint8Array([0]), ss.h)
    if (!await verify(signature, signatureInput, state.slhdsaPublicKey))
      throw new Error('noise-hybrid: SLH-DSA signature verification failed')
    const [c1, c2] = ss.split()
    return { send: c2, receive: c1 }
  }
  finally {
    clearHandshakeState(state)
  }
}
