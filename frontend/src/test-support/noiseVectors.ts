import type { HandshakeState, NoiseEntropy, Session } from '~/lib/noise'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { bytesToHex, hexToBytes } from '@noble/hashes/utils.js'
import { expect } from 'vitest'
import { openFrame, sealFrame } from '~/test-support/channelFrames'

export interface EntropyVector {
  p521_scalar_hex?: string
  mlkemKeygenSeedHex?: string
  mlkemEncapsulationSeedHex?: string
}

interface FrameVector {
  correlationId: string
  flags: number
  plaintext: string
  ciphertextHex: string
}

interface HandshakeVector {
  encryptionMode: number
  workerId: string
  channelId: string
  responderPublic: { p521_hex: string, mlkemHex: string, slhdsaHex: string }
  initiatorEntropy: EntropyVector
  message1Hex: string
  message2Hex: string
  initiatorFrames: FrameVector[]
  responderFrames: FrameVector[]
}

export function readNoiseVectors<T>(name: string): T {
  return JSON.parse(readFileSync(resolve(dirname(fileURLToPath(import.meta.url)), `../../../testdata/${name}`), 'utf8')) as T
}

export function handshakeVectors(): HandshakeVector[] {
  return readNoiseVectors<{ vectors: HandshakeVector[] }>('noise_handshake_vectors.json').vectors
}

export function handshakeVector(): HandshakeVector {
  const first = handshakeVectors()[0]
  if (!first)
    throw new Error('missing signed Noise handshake vectors')
  return first
}

export function entropy(vector: EntropyVector, kept?: Uint8Array[]): NoiseEntropy {
  const draw = (field: keyof EntropyVector): Uint8Array => {
    const hex = vector[field]
    if (hex === undefined)
      throw new Error(`Noise vector has no ${field}`)
    const bytes = hexToBytes(hex)
    kept?.push(bytes)
    return bytes
  }
  return {
    p521Scalar: () => draw('p521_scalar_hex'),
    mlkemKeygenSeed: () => draw('mlkemKeygenSeedHex'),
    mlkemEncapsulationSeed: () => draw('mlkemEncapsulationSeedHex'),
  }
}

export function vectorKeys(vector: HandshakeVector, mlkem = hexToBytes(vector.responderPublic.mlkemHex)) {
  return {
    p521PublicKey: hexToBytes(vector.responderPublic.p521_hex),
    mlkemPublicKey: mlkem,
    slhdsaPublicKey: hexToBytes(vector.responderPublic.slhdsaHex),
  }
}

export function allZero(bytes: Uint8Array): boolean {
  return bytes.every(byte => byte === 0)
}

export function handshakeStateIsZero(state: HandshakeState): boolean {
  return [
    state.e.privateKey,
    state.ss.h,
    state.ss.ck,
    state.ss.k,
  ].every(allZero)
}

export function expectHandshakeFrames(session: Session, vector: HandshakeVector): void {
  const encoder = new TextEncoder()
  const decoder = new TextDecoder()
  try {
    for (const frame of vector.initiatorFrames) {
      expect(bytesToHex(sealFrame(session.send, vector.channelId, BigInt(frame.correlationId), frame.flags, encoder.encode(frame.plaintext)))).toBe(frame.ciphertextHex)
    }
    for (const frame of vector.responderFrames) {
      const { correlationId, chunk } = openFrame(session.receive, {
        channelId: vector.channelId,
        flags: frame.flags,
        ciphertext: hexToBytes(frame.ciphertextHex),
      })
      expect(correlationId).toBe(BigInt(frame.correlationId))
      expect(decoder.decode(chunk)).toBe(frame.plaintext)
    }
  }
  finally {
    session.send.destroy()
    session.receive.destroy()
  }
}
