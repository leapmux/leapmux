import type { EntropyVector } from '~/test-support/noiseVectors'
import { bytesToHex, hexToBytes } from '@noble/hashes/utils.js'
import { ml_kem1024 } from '@noble/post-quantum/ml-kem.js'
import { describe, expect, it, vi } from 'vitest'
import { HANDSHAKE_MODE_SIZE, NOISE_HANDSHAKE_SIGNATURE_LABEL, P521_PUBLIC_KEY_SIZE, SLHDSA_SIG_SIZE } from '~/generated/contracts/wire'
import { EncryptionMode } from '~/generated/proto/leapmux/v1/channel_pb'
import { allZero, entropy, expectHandshakeFrames, handshakeStateIsZero, handshakeVector, handshakeVectors, readNoiseVectors, vectorKeys } from '~/test-support/noiseVectors'
import { concatBytes } from './bytes'
import {
  acceptRekeyPQ,
  clearHandshakeState,
  initiatorHandshake1WithEntropy,
  initiatorHandshake2,
  offerRekeyPQWithEntropy,
} from './noise-hybrid'
import { verifySlhDsaHere } from './slhDsaVerifyHere'

interface RekeyVector {
  name: string
  workerMlkemSeedHex: string
  initiatorEntropy: EntropyVector
  staticCiphertextHex: string
  ephemeralPublicKeyHex: string
  ephemeralCiphertextHex: string
  pqSecretHex: string
}

const handshake = handshakeVector()
const rekey = readNoiseVectors<{ exchanges: RekeyVector[] }>('noise_rekey_pq_vectors.json').exchanges

function start(kept?: Uint8Array[], workerId = handshake.workerId, keys = vectorKeys(handshake)) {
  return initiatorHandshake1WithEntropy(entropy(handshake.initiatorEntropy, kept), workerId, EncryptionMode.POST_QUANTUM, keys)
}

function expectStateZero(state: ReturnType<typeof start>['handshakeState']): void {
  expect(handshakeStateIsZero(state)).toBe(true)
  expect(allZero(state.mlkemEphemeralSecretKey)).toBe(true)
}

function expectKeptZero(kept: Uint8Array[]): void {
  expect(kept.length).toBeGreaterThan(0)
  for (const bytes of kept)
    expect(allZero(bytes)).toBe(true)
}

describe('hybrid Noise handshake', () => {
  it('matches message 1 of the Go vector and wipes its ML-KEM seeds', () => {
    const kept: Uint8Array[] = []
    const { message1, handshakeState } = start(kept)
    expect(bytesToHex(message1)).toBe(handshake.message1Hex)
    expect(message1).toHaveLength(3321)
    expectKeptZero(kept.slice(1))
    clearHandshakeState(handshakeState)
    expectStateZero(handshakeState)
  })

  it.each(handshakeVectors())('replays the signed Go vector for $workerId', async (vector) => {
    expect(vector.encryptionMode).toBe(EncryptionMode.POST_QUANTUM)
    const started = initiatorHandshake1WithEntropy(entropy(vector.initiatorEntropy), vector.workerId, EncryptionMode.POST_QUANTUM, vectorKeys(vector))
    expect(bytesToHex(started.message1)).toBe(vector.message1Hex)
    const session = await initiatorHandshake2(started.handshakeState, hexToBytes(vector.message2Hex), verifySlhDsaHere)
    expectHandshakeFrames(session, vector)
    expectStateZero(started.handshakeState)
  })

  it('refuses another Worker id and zeroes the state', async () => {
    const { handshakeState } = start(undefined, 'worker-other')
    await expect(initiatorHandshake2(handshakeState, hexToBytes(handshake.message2Hex), verifySlhDsaHere)).rejects.toThrow('invalid tag')
    expectStateZero(handshakeState)
  })

  it('refuses a forged payload tag before the verifier and zeroes the state', async () => {
    const { handshakeState } = start()
    const message2 = hexToBytes(handshake.message2Hex)
    message2[1721]! ^= 1
    const verify = vi.fn(() => true)
    await expect(initiatorHandshake2(handshakeState, message2, verify)).rejects.toThrow('invalid tag')
    expect(verify).not.toHaveBeenCalled()
    expectStateZero(handshakeState)
  })

  it('refuses a forged signature and zeroes the state', async () => {
    const { handshakeState } = start()
    const message2 = hexToBytes(handshake.message2Hex)
    message2[message2.length - 1]! ^= 1
    await expect(initiatorHandshake2(handshakeState, message2, verifySlhDsaHere)).rejects.toThrow('SLH-DSA signature verification failed')
    expectStateZero(handshakeState)
  })

  it.each([16, 51594])('refuses a message 2 of %i bytes and zeroes the state', async (size) => {
    const { handshakeState } = start()
    const message = new Uint8Array(size)
    message[3] = EncryptionMode.POST_QUANTUM
    await expect(initiatorHandshake2(handshakeState, message, verifySlhDsaHere)).rejects.toThrow('wrong size')
    expectStateZero(handshakeState)
  })

  it('refuses an off-curve responder point before the verifier and zeroes the state', async () => {
    const { handshakeState } = start()
    const verify = vi.fn(() => true)
    const message = new Uint8Array(51593)
    message[3] = EncryptionMode.POST_QUANTUM
    message[4] = 4
    await expect(initiatorHandshake2(handshakeState, message, verify)).rejects.toThrow(/point|curve/i)
    expect(verify).not.toHaveBeenCalled()
    expectStateZero(handshakeState)
  })

  it.each([0, 2, 100, 0x8000_0000, 0xFFFF_FFFF])('refuses an invalid echoed mode %i before checking an off-curve point', async (mode) => {
    const { handshakeState } = start()
    const message = hexToBytes(handshake.message2Hex)
    new DataView(message.buffer, message.byteOffset).setUint32(0, mode)
    message.fill(0, HANDSHAKE_MODE_SIZE, HANDSHAKE_MODE_SIZE + P521_PUBLIC_KEY_SIZE)
    message[HANDSHAKE_MODE_SIZE] = 4
    const verify = vi.fn()
    await expect(initiatorHandshake2(handshakeState, message, verify)).rejects.toThrow(/encryption mode/i)
    expect(verify).not.toHaveBeenCalled()
    expectStateZero(handshakeState)
  })

  it.each([0, 1, 2, HANDSHAKE_MODE_SIZE - 1])('refuses a mode prefix of %i bytes and zeroes the state', async (size) => {
    const { handshakeState } = start()
    const prefix = hexToBytes(handshake.message2Hex).subarray(0, size)
    const verify = vi.fn()
    await expect(initiatorHandshake2(handshakeState, prefix, verify)).rejects.toThrow('missing handshake encryption mode')
    expect(verify).not.toHaveBeenCalled()
    expectStateZero(handshakeState)
  })

  it('refuses an empty Worker id', () => {
    expect(() => start(undefined, '')).toThrow('Worker id is required')
  })

  it('zeroes every seed when message 1 fails', () => {
    const kept: Uint8Array[] = []
    expect(() => start(kept, handshake.workerId, vectorKeys(handshake, new Uint8Array(1568).fill(0xFF)))).toThrow('wrong publicKey modulus')
    expectKeptZero(kept)
  })
})

describe('the injected signature verifier', () => {
  it('receives the signature, the domain-separated handshake hash, and the key', async () => {
    const { handshakeState } = start()
    const verify = vi.fn(verifySlhDsaHere)
    await initiatorHandshake2(handshakeState, hexToBytes(handshake.message2Hex), verify)
    expect(verify).toHaveBeenCalledOnce()
    const [signature, message, publicKey] = verify.mock.calls[0]!
    expect(signature).toHaveLength(SLHDSA_SIG_SIZE)
    expect(message).toHaveLength(new TextEncoder().encode(NOISE_HANDSHAKE_SIGNATURE_LABEL).length + 65)
    expect(message).toEqual(concatBytes(new TextEncoder().encode(NOISE_HANDSHAKE_SIGNATURE_LABEL), new Uint8Array([0]), message.slice(-64)))
    expect(publicKey).toEqual(hexToBytes(handshake.responderPublic.slhdsaHex))
    expect(verifySlhDsaHere(signature, message, publicKey)).toBe(true)
  })

  it('rejects a false answer and zeroes the state', async () => {
    const { handshakeState } = start()
    await expect(initiatorHandshake2(handshakeState, hexToBytes(handshake.message2Hex), () => false)).rejects.toThrow('SLH-DSA signature verification failed')
    expectStateZero(handshakeState)
  })

  it('propagates a verifier failure and zeroes the state', async () => {
    const { handshakeState } = start()
    const failure = new Error('the verifier crashed')
    const verify = () => {
      throw failure
    }
    await expect(initiatorHandshake2(handshakeState, hexToBytes(handshake.message2Hex), verify)).rejects.toBe(failure)
    expectStateZero(handshakeState)
  })
})

function rekeyWorkerPublicKey(vector: RekeyVector): Uint8Array {
  const seed = hexToBytes(vector.workerMlkemSeedHex)
  try {
    return ml_kem1024.keygen(seed).publicKey
  }
  finally {
    seed.fill(0)
  }
}

describe('post-quantum rekey exchange', () => {
  it('matches every Go rekey vector and wipes its seeds and offer', () => {
    for (const vector of rekey) {
      const kept: Uint8Array[] = []
      const offer = offerRekeyPQWithEntropy(entropy(vector.initiatorEntropy, kept), rekeyWorkerPublicKey(vector))
      // The Worker's private seed belongs to the vector, so derive its public key independently.
      expect(offer).not.toBeNull()
      expectKeptZero(kept)
      expect(bytesToHex(offer!.staticCipherText)).toBe(vector.staticCiphertextHex)
      expect(bytesToHex(offer!.ephemeralPublicKey)).toBe(vector.ephemeralPublicKeyHex)
      const secret = acceptRekeyPQ(offer, hexToBytes(vector.ephemeralCiphertextHex))
      expect(secret).not.toBeNull()
      expect(bytesToHex(secret!)).toBe(vector.pqSecretHex)
      expect(allZero(offer!.staticSharedSecret)).toBe(true)
      expect(allZero(offer!.ephemeralSecretKey)).toBe(true)
      secret!.fill(0)
    }
  })

  it('zeroes every seed when the offer fails', () => {
    const kept: Uint8Array[] = []
    expect(() => offerRekeyPQWithEntropy(entropy(rekey[0]!.initiatorEntropy, kept), new Uint8Array(1568).fill(0xFF))).toThrow('wrong publicKey modulus')
    expectKeptZero(kept)
  })

  it('refuses a malformed ciphertext', () => {
    const offer = offerRekeyPQWithEntropy(entropy(rekey[0]!.initiatorEntropy), rekeyWorkerPublicKey(rekey[0]!))
    expect(() => acceptRekeyPQ(offer, new Uint8Array(1567))).toThrow('ciphertext')
    expect(allZero(offer!.staticCipherText)).toBe(true)
    expect(allZero(offer!.ephemeralPublicKey)).toBe(true)
    expect(allZero(offer!.staticSharedSecret)).toBe(true)
    expect(allZero(offer!.ephemeralSecretKey)).toBe(true)
  })
})
