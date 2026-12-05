import { bytesToHex, hexToBytes } from '@noble/hashes/utils.js'
import { describe, expect, it, vi } from 'vitest'
import { allZero, readNoiseVectors } from '~/test-support/noiseVectors'
import { concatBytes } from './bytes'
import { CipherState, p521SharedSecret, SymmetricState } from './noise'

const EMPTY = new Uint8Array(0)

describe('SymmetricState', () => {
  it('replaces key material in the owned buffers and clears them together', () => {
    const state = new SymmetricState('test')
    const chainingKey = state.ck
    const cipherKey = state.k
    state.mixKey(new Uint8Array(32).fill(1))
    const firstChainingKey = chainingKey.slice()
    const firstCipherKey = cipherKey.slice()

    state.mixKey(new Uint8Array(32).fill(2))

    expect(state.ck).toBe(chainingKey)
    expect(state.k).toBe(cipherKey)
    expect(chainingKey).not.toEqual(firstChainingKey)
    expect(cipherKey).not.toEqual(firstCipherKey)
    state.clear()
    expect(allZero(chainingKey)).toBe(true)
    expect(allZero(cipherKey)).toBe(true)
  })
})

describe('CipherState limits', () => {
  it('clears the previous receive key while idle', () => {
    vi.useFakeTimers()
    try {
      const oldKey = new Uint8Array(32).fill(1)
      const cipher = new CipherState(oldKey)
      cipher.rekeyWithSecret(new Uint8Array(32).fill(2), new Uint8Array(64), true)
      expect(allZero(oldKey)).toBe(false)
      vi.advanceTimersByTime(10_000)
      expect(allZero(oldKey)).toBe(true)
      cipher.destroy()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('rejects plaintext above the chunk limit', () => {
    const cs = new CipherState(new Uint8Array(32).fill(1))
    expect(() => cs.encrypt(EMPTY, new Uint8Array(65520))).toThrow('plaintext too large')
  })

  it('accepts plaintext at the chunk limit', () => {
    const cs = new CipherState(new Uint8Array(32).fill(1))
    expect(() => cs.encrypt(EMPTY, new Uint8Array(65519))).not.toThrow()
  })

  it('returns false from needsRekey initially', () => {
    expect(new CipherState(new Uint8Array(32)).needsRekey()).toBe(false)
  })

  it('zeroes the key and previous key in destroy and refuses every later use', () => {
    const key = Uint8Array.from({ length: 32 }, (_, i) => i + 1)
    const cs = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    // @ts-expect-error access the private current key to verify its cleanup
    const current: Uint8Array = cs.k
    expect(allZero(current)).toBe(false)
    cs.destroy()
    expect(allZero(key)).toBe(true)
    expect(allZero(current)).toBe(true)
    // @ts-expect-error assert that destroy dropped prev
    expect(cs.prev).toBeNull()
    expect(() => cs.encrypt(EMPTY, new Uint8Array(1))).toThrow(/destroyed/)
    expect(() => cs.decrypt(EMPTY, new Uint8Array(17))).toThrow(/destroyed/)
    expect(() => cs.destroy()).not.toThrow()
  })

  it('refuses a rekey after destroy and zeroes both supplied secrets', () => {
    const cs = new CipherState(new Uint8Array(32).fill(7))
    cs.destroy()
    const dhSecret = new Uint8Array(32).fill(9)
    const pqSecret = new Uint8Array(32).fill(5)
    expect(() => cs.rekeyWithSecret(dhSecret, pqSecret, false)).toThrow(/destroyed/)
    expect(allZero(dhSecret)).toBe(true)
    expect(allZero(pqSecret)).toBe(true)
    // @ts-expect-error assert that no new key was installed
    expect(allZero(cs.k)).toBe(true)
  })

  it('changes the key, resets the nonce, and decrypts new traffic', () => {
    const key = Uint8Array.from({ length: 32 }, (_, i) => i + 1)
    const cs = new CipherState(key)
    const peer = new CipherState(key)
    cs.encrypt(EMPTY, new TextEncoder().encode('before'))
    expect(cs.nonce()).toBe(1)
    const dh = new Uint8Array(32).fill(0xA0)
    const peerDH = dh.slice()
    cs.rekeyWithSecret(dh, new Uint8Array(64), true)
    peer.rekeyWithSecret(peerDH, new Uint8Array(64), true)
    expect(cs.nonce()).toBe(0)
    const ciphertext = cs.encrypt(EMPTY, new TextEncoder().encode('after'))
    expect(new TextDecoder().decode(peer.decrypt(EMPTY, ciphertext))).toBe('after')
  })

  it('matches the Go rekey ratchet vectors in both directions', () => {
    const fixture = readNoiseVectors<{
      vectors: {
        keyHex: string
        dhSecretHex: string
        initiator_scalar_hex: string
        initiator_point_hex: string
        responder_scalar_hex: string
        responder_point_hex: string
        static_secret_hex: string
        ephemeral_secret_hex: string
        oldFrameHex: string
        warmupPlaintext: string
        plaintext: string
        expectedCiphertextHex: string
      }[]
    }>('noise_rekey_vectors.json')
    for (const vector of fixture.vectors) {
      const toBytes = new TextEncoder()
      const fromBytes = new TextDecoder()
      const initiator = p521SharedSecret(hexToBytes(vector.initiator_scalar_hex), hexToBytes(vector.responder_point_hex))
      const responder = p521SharedSecret(hexToBytes(vector.responder_scalar_hex), hexToBytes(vector.initiator_point_hex))
      expect(bytesToHex(initiator)).toBe(vector.dhSecretHex)
      expect(responder).toEqual(initiator)

      const cs = new CipherState(hexToBytes(vector.keyHex))
      try {
        cs.encrypt(EMPTY, toBytes.encode(vector.warmupPlaintext))
        cs.rekeyWithSecret(initiator, concatBytes(hexToBytes(vector.static_secret_hex), hexToBytes(vector.ephemeral_secret_hex)), true)
        expect(fromBytes.decode(cs.decrypt(EMPTY, hexToBytes(vector.oldFrameHex)))).toBe('in flight during rekey')
        const ciphertext = cs.encrypt(EMPTY, toBytes.encode(vector.plaintext))
        expect(bytesToHex(ciphertext)).toBe(vector.expectedCiphertextHex)
      }
      finally {
        responder.fill(0)
        cs.destroy()
      }
    }
  })

  it('decrypts an old-key straddling frame through the grace window', () => {
    const key = new Uint8Array(32).fill(1)
    const cs = new CipherState(key)
    const oldKey = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    const ciphertext = oldKey.encrypt(EMPTY, new TextEncoder().encode('straddle'))
    expect(new TextDecoder().decode(cs.decrypt(EMPTY, ciphertext))).toBe('straddle')
  })

  it('fails an old-key frame after the grace window expires', () => {
    const key = new Uint8Array(32).fill(1)
    const cs = new CipherState(key)
    const oldKey = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    // @ts-expect-error move the private deadline into the past
    cs.prevExpiresAt = -1
    const ciphertext = oldKey.encrypt(EMPTY, new TextEncoder().encode('straddle'))
    expect(() => cs.decrypt(EMPTY, ciphertext)).toThrow('invalid tag')
  })

  it('drops the previous key in clearPrev', () => {
    const key = new Uint8Array(32).fill(1)
    const cs = new CipherState(key)
    const oldKey = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    cs.clearPrev()
    const ciphertext = oldKey.encrypt(EMPTY, new TextEncoder().encode('straddle'))
    expect(() => cs.decrypt(EMPTY, ciphertext)).toThrow('invalid tag')
  })

  it('keeps no previous key for a send-direction rekey', () => {
    const key = new Uint8Array(32).fill(1)
    const cs = new CipherState(key)
    const oldKey = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), false)
    // @ts-expect-error assert that send retained no previous key
    expect(cs.prev).toBeNull()
    const ciphertext = oldKey.encrypt(EMPTY, new TextEncoder().encode('straddle'))
    expect(() => cs.decrypt(EMPTY, ciphertext)).toThrow('invalid tag')
  })

  it('zeroes and drops an expired previous key on the next decrypt', () => {
    const key = new Uint8Array(32).fill(1)
    const cs = new CipherState(key)
    const oldKey = new CipherState(key)
    cs.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    // @ts-expect-error move the private deadline into the past
    cs.prevExpiresAt = -1
    const ciphertext = oldKey.encrypt(EMPTY, new TextEncoder().encode('straddle'))
    expect(() => cs.decrypt(EMPTY, ciphertext)).toThrow('invalid tag')
    // @ts-expect-error assert that expiry dropped prev
    expect(cs.prev).toBeNull()
  })
})

describe('CipherState associated data', () => {
  it('decrypts only with the encryption associated data, without advancing on failure', () => {
    const key = new Uint8Array(32).fill(3)
    const receiver = new CipherState(key)
    const sender = new CipherState(key)
    const ad = new TextEncoder().encode('envelope')
    const ciphertext = sender.encrypt(ad, new TextEncoder().encode('payload'))
    expect(() => receiver.decrypt(new TextEncoder().encode('other'), ciphertext)).toThrow('invalid tag')
    expect(() => receiver.decrypt(EMPTY, ciphertext)).toThrow('invalid tag')
    expect(new TextDecoder().decode(receiver.decrypt(ad, ciphertext))).toBe('payload')

    const previousKey = new Uint8Array(32).fill(4)
    const rotated = new CipherState(previousKey)
    const oldSender = new CipherState(previousKey)
    rotated.rekeyWithSecret(new Uint8Array(32).fill(0xA0), new Uint8Array(64), true)
    const oldCiphertext = oldSender.encrypt(ad, new TextEncoder().encode('old epoch'))
    expect(() => rotated.decrypt(new TextEncoder().encode('other'), oldCiphertext)).toThrow('invalid tag')
    expect(() => rotated.decrypt(EMPTY, oldCiphertext)).toThrow('invalid tag')
    expect(new TextDecoder().decode(rotated.decrypt(ad, oldCiphertext))).toBe('old epoch')
  })
})
