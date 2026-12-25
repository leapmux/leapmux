import type { MetadataKey } from './metadataCrypto'
import type { NoiseEntropy } from './noise'
import type { WorkerKeyBundle } from './workerKeyBundle'
import { create, toBinary } from '@bufbuild/protobuf'
import { bytesToHex, hexToBytes } from '@noble/hashes/utils.js'
import { describe, expect, it } from 'vitest'
import { HYBRID_SEAL_MAX_ENVELOPE_BYTES, MLKEM_CIPHERTEXT_SIZE, P521_PUBLIC_KEY_SIZE } from '~/generated/contracts/wire'
import { AccountMetadataKeyringSchema } from '~/generated/proto/leapmux/v1/account_key_pb'
import { readNoiseVectors } from '~/test-support/noiseVectors'
import {
  formatRecoveryKey,
  keyFingerprint,
  newMetadataKey,
  openHybrid,
  openWorkspaceTitle,
  openWorkspaceTitleWithAny,
  parseRecoveryKey,
  PURPOSE_ACCOUNT_KEYRING,
  sealHybrid,
  sealHybridWithEntropy,
  sealKeyring,
  sealWorkspaceTitle,
  sealWorkspaceTitleWithEntropy,
  workspaceMetaEpoch,
} from './metadataCrypto'

interface HybridVector {
  name: string
  workerPrivate: { p521_scalar_hex: string, mlkemSeedHex: string }
  workerPublic: { p521_hex: string, mlkemHex: string, slhdsaHex: string }
  workerId: string
  purpose: string
  ephemeralScalarHex: string
  encapsulationSeedHex: string
  plaintextHex: string
  envelopeHex: string
}

interface MetadataVector {
  name: string
  epoch: number
  keyHex: string
  keyFingerprint: string
  ownerUserId: string
  workspaceId: string
  nonceHex: string
  title: string
  envelopeHex: string
}

interface RecoveryKeyVector {
  name: string
  keys: { epoch: number, keyHex: string }[]
  text: string
}

const hybridVectors = readNoiseVectors<{ vectors: HybridVector[] }>('hybrid_seal_vectors.json').vectors
const { vectors: metadataVectors, recoveryKeys } = readNoiseVectors<{ vectors: MetadataVector[], recoveryKeys: RecoveryKeyVector[] }>('metadata_seal_vectors.json')

const HYBRID_POINT_END = 5 + P521_PUBLIC_KEY_SIZE
const HYBRID_HEADER_SIZE = HYBRID_POINT_END + MLKEM_CIPHERTEXT_SIZE

function workerKeys(vector: HybridVector): WorkerKeyBundle {
  return {
    p521PublicKey: hexToBytes(vector.workerPublic.p521_hex),
    mlkemPublicKey: hexToBytes(vector.workerPublic.mlkemHex),
    slhdsaPublicKey: hexToBytes(vector.workerPublic.slhdsaHex),
  }
}

function workerPrivate(vector: HybridVector) {
  return {
    p521Scalar: hexToBytes(vector.workerPrivate.p521_scalar_hex),
    mlkemSeed: hexToBytes(vector.workerPrivate.mlkemSeedHex),
  }
}

function entropyOf(vector: HybridVector): NoiseEntropy {
  return {
    p521Scalar: () => hexToBytes(vector.ephemeralScalarHex),
    mlkemKeygenSeed: () => { throw new Error('a seal creates no ML-KEM key') },
    mlkemEncapsulationSeed: () => hexToBytes(vector.encapsulationSeedHex),
  }
}

function open(vector: HybridVector, envelope: Uint8Array, workerId = vector.workerId, purpose = vector.purpose): Uint8Array {
  return openHybrid(workerPrivate(vector), workerKeys(vector), workerId, purpose, envelope)
}

/** `bytes` with one bit of the byte at `offset` changed. */
function flipped(bytes: Uint8Array, offset: number): Uint8Array {
  const out = bytes.slice()
  out[offset]! ^= 1
  return out
}

function metadataKey(epoch: number, fill: number): MetadataKey {
  return { epoch, material: new Uint8Array(32).fill(fill) }
}

describe('sealHybrid', () => {
  it.each(hybridVectors)('reproduces the Go envelope of $name, and opens it', (vector) => {
    const envelope = sealHybridWithEntropy(entropyOf(vector), workerKeys(vector), vector.workerId, vector.purpose, hexToBytes(vector.plaintextHex))
    expect(bytesToHex(envelope)).toBe(vector.envelopeHex)
    expect(bytesToHex(open(vector, envelope))).toBe(vector.plaintextHex)
  })

  it('gives each envelope its own ephemeral keys', () => {
    const vector = hybridVectors[0]!
    const seal = () => sealHybrid(workerKeys(vector), 'worker-1', 'p', Uint8Array.of(1, 2, 3))
    const first = seal()
    const second = seal()
    expect(first).not.toEqual(second)
    expect(open(vector, first, 'worker-1', 'p')).toEqual(open(vector, second, 'worker-1', 'p'))
  })

  it('refuses a payload that exceeds the largest envelope, a Worker without an ID, and a point that is not on the curve', () => {
    const vector = hybridVectors[0]!
    const keys = workerKeys(vector)
    const largest = HYBRID_SEAL_MAX_ENVELOPE_BYTES - HYBRID_HEADER_SIZE - 16
    expect(sealHybrid(keys, 'w', 'p', new Uint8Array(largest))).toHaveLength(HYBRID_SEAL_MAX_ENVELOPE_BYTES)
    expect(() => sealHybrid(keys, 'w', 'p', new Uint8Array(largest + 1))).toThrow('an envelope holds at most')
    expect(() => sealHybrid(keys, '', 'p', new Uint8Array(0))).toThrow('a context value is 0 bytes')
    expect(() => sealHybrid({ ...keys, p521PublicKey: flipped(keys.p521PublicKey, 40) }, 'w', 'p', new Uint8Array(0))).toThrow('bad point: is not on curve')
  })
})

describe('openHybrid', () => {
  const vector = hybridVectors[0]!
  const envelope = hexToBytes(vector.envelopeHex)

  it.each([
    ['the ephemeral key', 45, 'bad point: is not on curve'],
    ['the ML-KEM ciphertext', HYBRID_POINT_END + 700, 'invalid tag'],
    ['the ciphertext', HYBRID_HEADER_SIZE, 'invalid tag'],
    ['the tag', envelope.length - 1, 'invalid tag'],
  ])('refuses a changed byte in %s', (_name, offset, reason) => {
    expect(() => open(vector, flipped(envelope, offset))).toThrow(reason)
  })

  it('refuses another Worker ID and another purpose', () => {
    expect(() => open(vector, envelope, 'worker-2')).toThrow('invalid tag')
    expect(() => open(vector, envelope, vector.workerId, 'another-purpose')).toThrow('invalid tag')
  })

  it('refuses another magic, another version, and a size outside the limits', () => {
    expect(() => open(vector, flipped(envelope, 3))).toThrow('does not start with LMXS')
    expect(() => open(vector, flipped(envelope, 4))).toThrow('version 0')
    expect(() => open(vector, envelope.subarray(0, 1721))).toThrow('1721 bytes')
    expect(() => open(vector, new Uint8Array(HYBRID_SEAL_MAX_ENVELOPE_BYTES + 1))).toThrow('65537 bytes')
  })
})

describe('sealKeyring', () => {
  it('seals the protobuf form of the keyring, so that a Worker reads the same keys in the same order', () => {
    const vector = hybridVectors[0]!
    const keys = [metadataKey(1, 1), metadataKey(2, 2), metadataKey(2, 3)]
    const plaintext = open(vector, sealKeyring(keys, workerKeys(vector), 'worker-1'), 'worker-1', PURPOSE_ACCOUNT_KEYRING)
    expect(plaintext).toEqual(toBinary(AccountMetadataKeyringSchema, create(AccountMetadataKeyringSchema, {
      keys: keys.map(({ epoch, material }) => ({ epoch, keyMaterial: material })),
    })))
  })
})

describe('sealWorkspaceTitle', () => {
  it.each(metadataVectors)('reproduces the Go envelope and fingerprint of $name, and opens it', (vector) => {
    const key = { epoch: vector.epoch, material: hexToBytes(vector.keyHex) }
    const envelope = sealWorkspaceTitleWithEntropy(() => hexToBytes(vector.nonceHex), key, vector.ownerUserId, vector.workspaceId, vector.title)
    expect(bytesToHex(envelope)).toBe(vector.envelopeHex)
    expect(keyFingerprint(key)).toBe(vector.keyFingerprint)
    expect(workspaceMetaEpoch(envelope)).toBe(vector.epoch)
    expect(openWorkspaceTitle(key, vector.ownerUserId, vector.workspaceId, envelope)).toBe(vector.title)
  })

  it('takes a new nonce for each envelope, and pads each title to a size class', () => {
    const key = newMetadataKey(1)
    const seal = (title: string) => sealWorkspaceTitle(key, 'user-1', 'workspace-1', title)
    expect(seal('x')).not.toEqual(seal('x'))
    expect([0, 200, 201, 456, 457, 968].map(length => seal('a'.repeat(length)).length)).toEqual([256, 256, 512, 512, 1024, 1024])
    expect(() => seal('a'.repeat(969))).toThrow('an envelope holds at most')
  })

  it('refuses a key without an epoch or with material of another size', () => {
    expect(() => sealWorkspaceTitle({ epoch: 0, material: new Uint8Array(32) }, 'u', 'd', 'x')).toThrow('has no epoch')
    expect(() => sealWorkspaceTitle({ epoch: 1, material: new Uint8Array(31) }, 'u', 'd', 'x')).toThrow('31 bytes')
    expect(() => newMetadataKey(0)).toThrow('has no epoch')
    expect(() => newMetadataKey(2 ** 32)).toThrow('has no epoch')
  })
})

describe('openWorkspaceTitle', () => {
  const key = metadataKey(3, 7)
  const envelope = sealWorkspaceTitle(key, 'user-1', 'workspace-1', 'Auth PKCE')

  it.each([
    ['the epoch', 8],
    ['the nonce', 9],
    ['the ciphertext', 33],
    ['the tag', envelope.length - 1],
  ])('refuses a changed byte in %s', (_name, offset) => {
    expect(() => openWorkspaceTitle(key, 'user-1', 'workspace-1', flipped(envelope, offset))).toThrow('invalid tag')
  })

  it('refuses another workspace, another owner, and another key of the same epoch', () => {
    expect(() => openWorkspaceTitle(key, 'user-1', 'workspace-2', envelope)).toThrow('invalid tag')
    expect(() => openWorkspaceTitle(key, 'user-2', 'workspace-1', envelope)).toThrow('invalid tag')
    expect(() => openWorkspaceTitle(metadataKey(3, 8), 'user-1', 'workspace-1', envelope)).toThrow('invalid tag')
  })
})

describe('a content that no client writes', () => {
  // Go sealed this envelope with the key of 32 bytes 0x07. Its length says one byte more than the padding has.
  const TOO_LONG = '4c4d584d0100000001c5ef54fe386eecf0ce86ef49b9126f7328ee51948e38d1075d79454427f2d35da0b9c0d7c7e4230d67cc6bf1da89f78aca3a844cd32a90680f76a47ed829a7dd97bd633ab5df3e59748985d735de8536a89ba825dae403c098b5734e1e21704ca28dd3523e288d4f70c74dd48e62a9da7807e6a761c87f99da0306b923c3092d0ac69667e9b866d4d28d770c42430c321f5fa6e61a1e0ba0f92321635b5e08f6ace9f56dcc9f26cda8881cfc1bd78c4b5f1770ab76028d90d3a942e4babcc63572d6d596a37e4794731c85598858c4aa8bc61b7c7b4bb1ce0250526cfa6fe82af1169f3afb521a9870b1f416ec397ad62a4ffb238d0ec5'

  it('opens no title whose length exceeds the envelope', () => {
    const key = metadataKey(1, 7)
    expect(() => openWorkspaceTitle(key, 'user-1', 'ws-1', hexToBytes(TOO_LONG))).toThrow('states a length beyond its envelope')
    expect(openWorkspaceTitleWithAny([key], 'user-1', 'ws-1', hexToBytes(TOO_LONG))).toBeNull()
  })

  // The checksum of both texts is right, so only the count refuses them.
  it.each([
    ['no key', 'LMXR1-AAAJNIUW2I'],
    ['one key less than it says', 'LMXR1-AABAAAAAAEDQOBYHA4DQOBYHA4DQOBYHA4DQOBYHA4DQOBYHA4DQOBYHA4DQOVRAXSBQ'],
  ])('refuses a Recovery Key with %s', (_name, value) => {
    expect(() => parseRecoveryKey(value)).toThrow('is not complete')
  })
})

describe('workspaceMetaEpoch', () => {
  it('refuses a plain title, a blob of another size, another magic, version 2, and epoch 0', () => {
    const envelope = sealWorkspaceTitle(metadataKey(1, 1), 'u', 'd', 'x')
    expect(() => workspaceMetaEpoch(new TextEncoder().encode('{}'))).toThrow('2 bytes')
    expect(() => workspaceMetaEpoch(new Uint8Array(300))).toThrow('300 bytes')
    expect(() => workspaceMetaEpoch(new Uint8Array(256))).toThrow('does not start with LMXM')
    expect(() => workspaceMetaEpoch(envelope.with(4, 2))).toThrow('version 2')
    expect(() => workspaceMetaEpoch(envelope.with(8, 0))).toThrow('no key epoch')
  })
})

describe('openWorkspaceTitleWithAny', () => {
  it('tries each key of the epoch, because two keys can have one epoch after a restore of the Hub', () => {
    const keys = [metadataKey(1, 1), metadataKey(2, 2), metadataKey(2, 3)]
    const open = (key: MetadataKey) => openWorkspaceTitleWithAny(keys, 'u', 'd', sealWorkspaceTitle(key, 'u', 'd', `epoch ${key.epoch}`))
    expect(keys.map(open)).toEqual(['epoch 1', 'epoch 2', 'epoch 2'])
    expect(open(metadataKey(2, 9))).toBeNull()
    expect(open(metadataKey(3, 1))).toBeNull()
  })

  it('returns null for an envelope that is malformed', () => {
    expect(openWorkspaceTitleWithAny([metadataKey(1, 1)], 'u', 'd', new Uint8Array(0))).toBeNull()
  })
})

describe('formatRecoveryKey', () => {
  it.each(recoveryKeys)('writes the same text as Go for $name, and reads it', (vector) => {
    const keys = vector.keys.map(({ epoch, keyHex }) => ({ epoch, material: hexToBytes(keyHex) }))
    expect(formatRecoveryKey(keys)).toBe(vector.text)
    expect(parseRecoveryKey(vector.text)).toEqual(keys)
  })

  it('round-trips 300 keys', () => {
    const keys = Array.from({ length: 300 }, (_, i) => metadataKey(i + 1, i & 0xFF))
    expect(parseRecoveryKey(formatRecoveryKey(keys))).toEqual(keys)
  })

  it('refuses an empty keyring', () => {
    expect(() => formatRecoveryKey([])).toThrow('1 to 65535 keys')
  })
})

describe('parseRecoveryKey', () => {
  const text = recoveryKeys[0]!.text

  it('ignores white space and the case of the letters', () => {
    expect(parseRecoveryKey(`  ${text.slice(0, 20).toLowerCase()}\r\n\t${text.slice(20)}\n`)).toEqual(parseRecoveryKey(text))
  })

  it('refuses each single changed character', () => {
    for (let i = 'LMXR1-'.length; i < text.length; i++) {
      const changed = `${text.slice(0, i)}${text[i] === 'A' ? 'B' : 'A'}${text.slice(i + 1)}`
      expect(() => parseRecoveryKey(changed), `character ${i}`).toThrow('a character is wrong')
    }
  })

  it('refuses a change in the unused bits of the last character', () => {
    const last = text.charCodeAt(text.length - 1)
    expect(() => parseRecoveryKey(text.slice(0, -1) + String.fromCharCode(last + 1))).toThrow('a character is wrong')
  })

  it.each([
    ['an empty string', '', 'is not a LeapMux Recovery Key'],
    ['another text', 'hunter2', 'is not a LeapMux Recovery Key'],
    ['only the prefix', 'LMXR1-', 'is not complete'],
    ['a missing last character', text.slice(0, -1), 'is not complete'],
    ['a character that base32 does not have', `${text.slice(0, 10)}1${text.slice(11)}`, 'is not complete'],
  ])('refuses %s', (_name, value, message) => {
    expect(() => parseRecoveryKey(value)).toThrow(message)
  })
})
