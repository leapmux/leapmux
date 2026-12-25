import type { NoiseEntropy } from './noise'
import type { WorkerKeyBundle } from './workerKeyBundle'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { chacha20poly1305, xchacha20poly1305 } from '@noble/ciphers/chacha.js'
import { blake2b } from '@noble/hashes/blake2.js'
import { hmac } from '@noble/hashes/hmac.js'
import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex, randomBytes } from '@noble/hashes/utils.js'
import { ml_kem1024 } from '@noble/post-quantum/ml-kem.js'
import {
  AEAD_TAG_SIZE,
  HYBRID_SEAL_KDF_LABEL,
  HYBRID_SEAL_MAGIC,
  HYBRID_SEAL_MAX_ENVELOPE_BYTES,
  HYBRID_SEAL_VERSION,
  METADATA_SEAL_FINGERPRINT_LABEL,
  METADATA_SEAL_KEY_SIZE,
  METADATA_SEAL_MAGIC,
  METADATA_SEAL_NONCE_SIZE,
  METADATA_SEAL_SUBKEY_LABEL,
  METADATA_SEAL_VERSION,
  MLKEM_CIPHERTEXT_SIZE,
  P521_PUBLIC_KEY_SIZE,
  WORKSPACE_META_ENVELOPE_SIZES,
} from '~/generated/contracts/wire'
import { AccountMetadataKeyringSchema } from '~/generated/proto/leapmux/v1/account_key_pb'
import { WorkspacePrivateMetaSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { concatBytes } from './bytes'
import { encapsulateMlkem, generateP521Ephemeral, p521SharedSecret, parseP521PublicKey, systemEntropy } from './noise'
import { encodeWorkerKeyBundle } from './workerKeyBundle'

// ---------------------------------------------------------------------------
// The sealed formats of the account metadata
//
// - LMXS seals a payload to the public keys of one Worker (sealHybrid).
// - LMXM seals the private metadata of a workspace with an account metadata key
//   (sealWorkspaceTitle).
// - The Recovery Key is the text form of a keyring.
//
// `backend/internal/seal` implements the same formats. The files
// `testdata/hybrid_seal_vectors.json` and `testdata/metadata_seal_vectors.json`
// hold the vectors that both implementations must reproduce.
//
// Only the metadata crypto worker may load this module (see
// workerOnlyCode.test.ts). The main thread holds a key as opaque bytes and
// calls metadataCryptoClient.ts.
// ---------------------------------------------------------------------------

/** One account metadata key. The epoch and the fingerprint together identify it. */
export interface MetadataKey {
  epoch: number
  material: Uint8Array
}

/** The private halves of a Worker's composite key, as the vectors hold them. */
export interface HybridPrivateKeys {
  p521Scalar: Uint8Array
  mlkemSeed: Uint8Array
}

/** The purpose of an LMXS envelope that holds an AccountMetadataKeyring. */
export const PURPOSE_ACCOUNT_KEYRING = 'account-keyring'

/** What the workspace metadata format binds, apart from any other metadata that it can seal later. */
const WORKSPACE_META_PURPOSE = 'workspace-meta'

const MAX_UINT16 = 0xFFFF
const MAX_UINT32 = 0xFFFFFFFF

const MAGIC_SIZE = 4
const VERSION_END = MAGIC_SIZE + 1
const HYBRID_POINT_END = VERSION_END + P521_PUBLIC_KEY_SIZE
const HYBRID_HEADER_SIZE = HYBRID_POINT_END + MLKEM_CIPHERTEXT_SIZE
const HYBRID_MIN_ENVELOPE = HYBRID_HEADER_SIZE + AEAD_TAG_SIZE

const EPOCH_SIZE = 4
const LENGTH_SIZE = 4
const METADATA_HEADER_END = VERSION_END + EPOCH_SIZE
const METADATA_NONCE_END = METADATA_HEADER_END + METADATA_SEAL_NONCE_SIZE
const METADATA_OVERHEAD = METADATA_NONCE_END + LENGTH_SIZE + AEAD_TAG_SIZE

const RECOVERY_KEY_PREFIX = 'LMXR1-'
const RECOVERY_KEY_COUNT_SIZE = 2
const RECOVERY_KEY_ENTRY_SIZE = EPOCH_SIZE + METADATA_SEAL_KEY_SIZE
const RECOVERY_KEY_CHECK_SIZE = 4

const NOT_A_RECOVERY_KEY = `This text is not a LeapMux Recovery Key. A Recovery Key starts with ${RECOVERY_KEY_PREFIX}.`
const MISTYPED_RECOVERY_KEY = 'The Recovery Key is not complete, or a character is wrong. Copy the whole line again.'

const utf8 = new TextEncoder()

/** HMAC-BLAKE2b-512 over the concatenation of `data`. */
function hmacBlake2b(key: Uint8Array, ...data: Uint8Array[]): Uint8Array {
  const mac = hmac.create(blake2b, key)
  for (const part of data)
    mac.update(part)
  return mac.digest()
}

function uint32(value: number): Uint8Array {
  const out = new Uint8Array(4)
  new DataView(out.buffer).setUint32(0, value)
  return out
}

function readUint32(bytes: Uint8Array, offset: number): number {
  return new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength).getUint32(offset)
}

function uint16(value: number): Uint8Array {
  const out = new Uint8Array(2)
  new DataView(out.buffer).setUint16(0, value)
  return out
}

/** Each value after its length, so that no two lists of values give the same bytes. */
function encodeStrings(...values: string[]): Uint8Array {
  return concatBytes(...values.flatMap((value) => {
    const bytes = utf8.encode(value)
    if (bytes.length === 0 || bytes.length > MAX_UINT16)
      throw new Error(`a context value is ${bytes.length} bytes, want 1 to ${MAX_UINT16}`)
    return [uint16(bytes.length), bytes]
  }))
}

function checkMagic(envelope: Uint8Array, magic: string, version: number): void {
  if (new TextDecoder().decode(envelope.subarray(0, MAGIC_SIZE)) !== magic)
    throw new Error(`the envelope does not start with ${magic}`)
  if (envelope[MAGIC_SIZE] !== version)
    throw new Error(`the envelope has version ${envelope[MAGIC_SIZE]}, want ${version}`)
}

// ---- LMXS ----

/** The AEAD of one envelope. The associated data covers the whole header, so a changed header does not open. */
function hybridAead(dhSecret: Uint8Array, kemSecret: Uint8Array, aad: Uint8Array) {
  const ikm = concatBytes(dhSecret, kemSecret)
  const prk = hmacBlake2b(utf8.encode(HYBRID_SEAL_KDF_LABEL), ikm)
  const key = hmacBlake2b(prk, aad, Uint8Array.of(1))
  ikm.fill(0)
  prk.fill(0)
  // Each envelope has its own key, so the nonce is constant.
  return chacha20poly1305(key.subarray(0, 32), new Uint8Array(12), aad)
}

function hybridAad(header: Uint8Array, recipient: WorkerKeyBundle, workerId: string, purpose: string): Uint8Array {
  return concatBytes(header, sha256(encodeWorkerKeyBundle(recipient)), encodeStrings(workerId, purpose))
}

/**
 * Seal `plaintext` to the Worker that holds the private half of `keys`. The caller
 * must have checked `keys` against its pin of that Worker.
 */
export function sealHybrid(keys: WorkerKeyBundle, workerId: string, purpose: string, plaintext: Uint8Array): Uint8Array {
  return sealHybridWithEntropy(systemEntropy, keys, workerId, purpose, plaintext)
}

export function sealHybridWithEntropy(entropy: NoiseEntropy, keys: WorkerKeyBundle, workerId: string, purpose: string, plaintext: Uint8Array): Uint8Array {
  if (HYBRID_MIN_ENVELOPE + plaintext.length > HYBRID_SEAL_MAX_ENVELOPE_BYTES)
    throw new Error(`the payload is ${plaintext.length} bytes, and an envelope holds at most ${HYBRID_SEAL_MAX_ENVELOPE_BYTES - HYBRID_MIN_ENVELOPE}`)
  parseP521PublicKey(keys.p521PublicKey)
  const ephemeral = generateP521Ephemeral(entropy)
  const dhSecret = p521SharedSecret(ephemeral.privateKey, keys.p521PublicKey)
  const { cipherText, sharedSecret } = encapsulateMlkem(entropy, keys.mlkemPublicKey)
  try {
    const header = concatBytes(utf8.encode(HYBRID_SEAL_MAGIC), Uint8Array.of(HYBRID_SEAL_VERSION), ephemeral.publicKey, cipherText)
    const aad = hybridAad(header, keys, workerId, purpose)
    return concatBytes(header, hybridAead(dhSecret, sharedSecret, aad).encrypt(plaintext))
  }
  finally {
    ephemeral.privateKey.fill(0)
    dhSecret.fill(0)
    sharedSecret.fill(0)
  }
}

/** Open an envelope that a client sealed to `keys` for `workerId` and `purpose`. Throws when it does not open. */
export function openHybrid(privateKeys: HybridPrivateKeys, keys: WorkerKeyBundle, workerId: string, purpose: string, envelope: Uint8Array): Uint8Array {
  if (envelope.length < HYBRID_MIN_ENVELOPE || envelope.length > HYBRID_SEAL_MAX_ENVELOPE_BYTES)
    throw new Error(`the sealed keyring is ${envelope.length} bytes, want ${HYBRID_MIN_ENVELOPE} to ${HYBRID_SEAL_MAX_ENVELOPE_BYTES}`)
  checkMagic(envelope, HYBRID_SEAL_MAGIC, HYBRID_SEAL_VERSION)
  const header = envelope.subarray(0, HYBRID_HEADER_SIZE)
  const point = header.subarray(VERSION_END, HYBRID_POINT_END)
  parseP521PublicKey(point)
  const dhSecret = p521SharedSecret(privateKeys.p521Scalar, point)
  const { secretKey } = ml_kem1024.keygen(privateKeys.mlkemSeed)
  const kemSecret = ml_kem1024.decapsulate(header.subarray(HYBRID_POINT_END), secretKey)
  try {
    const aad = hybridAad(header, keys, workerId, purpose)
    return hybridAead(dhSecret, kemSecret, aad).decrypt(envelope.subarray(HYBRID_HEADER_SIZE))
  }
  finally {
    dhSecret.fill(0)
    kemSecret.fill(0)
    secretKey.fill(0)
  }
}

/** Seal a keyring to one Worker. */
export function sealKeyring(keys: readonly MetadataKey[], worker: WorkerKeyBundle, workerId: string): Uint8Array {
  const keyring = create(AccountMetadataKeyringSchema, {
    keys: keys.map(({ epoch, material }) => ({ epoch, keyMaterial: material })),
  })
  const plaintext = toBinary(AccountMetadataKeyringSchema, keyring)
  try {
    return sealHybrid(worker, workerId, PURPOSE_ACCOUNT_KEYRING, plaintext)
  }
  finally {
    plaintext.fill(0)
  }
}

// ---- LMXM ----

/** Refuse a key without an epoch or with material of another size. */
function checkMetadataKey(key: MetadataKey): void {
  if (!Number.isInteger(key.epoch) || key.epoch < 1 || key.epoch > MAX_UINT32)
    throw new Error('the account metadata key has no epoch')
  if (key.material.length !== METADATA_SEAL_KEY_SIZE)
    throw new Error(`the account metadata key is ${key.material.length} bytes, want ${METADATA_SEAL_KEY_SIZE}`)
}

export function newMetadataKey(epoch: number): MetadataKey {
  const key = { epoch, material: randomBytes(METADATA_SEAL_KEY_SIZE) }
  checkMetadataKey(key)
  return key
}

/** Identify a key without disclosing it. The Hub compares only fingerprints. */
export function keyFingerprint(key: MetadataKey): string {
  checkMetadataKey(key)
  return bytesToHex(sha256(concatBytes(utf8.encode(METADATA_SEAL_FINGERPRINT_LABEL), Uint8Array.of(0), uint32(key.epoch), key.material)))
}

function workspaceMetaAead(key: MetadataKey, nonce: Uint8Array, header: Uint8Array, ownerUserId: string, workspaceId: string) {
  const subkey = hmacBlake2b(key.material, utf8.encode(METADATA_SEAL_SUBKEY_LABEL), Uint8Array.of(0), utf8.encode(WORKSPACE_META_PURPOSE))
  const aad = concatBytes(header, encodeStrings(ownerUserId, WORKSPACE_META_PURPOSE, workspaceId))
  return xchacha20poly1305(subkey.subarray(0, METADATA_SEAL_KEY_SIZE), nonce, aad)
}

/**
 * Seal the title of the workspace `workspaceId` that `ownerUserId` owns. The size of the
 * envelope is one of WORKSPACE_META_ENVELOPE_SIZES, so the Hub sees only a size class
 * of the title.
 */
export function sealWorkspaceTitle(key: MetadataKey, ownerUserId: string, workspaceId: string, title: string): Uint8Array {
  return sealWorkspaceTitleWithEntropy(() => randomBytes(METADATA_SEAL_NONCE_SIZE), key, ownerUserId, workspaceId, title)
}

export function sealWorkspaceTitleWithEntropy(newNonce: () => Uint8Array, key: MetadataKey, ownerUserId: string, workspaceId: string, title: string): Uint8Array {
  checkMetadataKey(key)
  const plaintext = toBinary(WorkspacePrivateMetaSchema, create(WorkspacePrivateMetaSchema, { title }))
  const size = WORKSPACE_META_ENVELOPE_SIZES.find(size => METADATA_OVERHEAD + plaintext.length <= size)
  if (size === undefined)
    throw new Error(`the workspace metadata is ${plaintext.length} bytes, and an envelope holds at most ${WORKSPACE_META_ENVELOPE_SIZES.at(-1)! - METADATA_OVERHEAD}`)
  const header = concatBytes(utf8.encode(METADATA_SEAL_MAGIC), Uint8Array.of(METADATA_SEAL_VERSION), uint32(key.epoch))
  const nonce = newNonce()
  const padded = new Uint8Array(size - METADATA_NONCE_END - AEAD_TAG_SIZE)
  padded.set(uint32(plaintext.length))
  padded.set(plaintext, LENGTH_SIZE)
  return concatBytes(header, nonce, workspaceMetaAead(key, nonce, header, ownerUserId, workspaceId).encrypt(padded))
}

/** Check what a reader without the key can check, and return the epoch of the key that sealed the envelope. */
export function workspaceMetaEpoch(envelope: Uint8Array): number {
  if (!WORKSPACE_META_ENVELOPE_SIZES.some(size => size === envelope.length))
    throw new Error(`the sealed workspace metadata is ${envelope.length} bytes, want one of ${WORKSPACE_META_ENVELOPE_SIZES.join(', ')}`)
  checkMagic(envelope, METADATA_SEAL_MAGIC, METADATA_SEAL_VERSION)
  const epoch = readUint32(envelope, VERSION_END)
  if (epoch === 0)
    throw new Error('the sealed workspace metadata states no key epoch')
  return epoch
}

/** The title of a workspace. Throws when the envelope does not open with this key and context. */
export function openWorkspaceTitle(key: MetadataKey, ownerUserId: string, workspaceId: string, envelope: Uint8Array): string {
  checkMetadataKey(key)
  workspaceMetaEpoch(envelope)
  const header = envelope.subarray(0, METADATA_HEADER_END)
  const nonce = envelope.subarray(METADATA_HEADER_END, METADATA_NONCE_END)
  const padded = workspaceMetaAead(key, nonce, header, ownerUserId, workspaceId).decrypt(envelope.subarray(METADATA_NONCE_END))
  const length = readUint32(padded, 0)
  if (length > padded.length - LENGTH_SIZE)
    throw new Error('the workspace metadata states a length beyond its envelope')
  return fromBinary(WorkspacePrivateMetaSchema, padded.subarray(LENGTH_SIZE, LENGTH_SIZE + length)).title
}

/**
 * The title of a workspace, opened with any key of its epoch, or null when no key opens
 * it. Two keys can have one epoch after a restore of the Hub, so each one gets a try.
 */
export function openWorkspaceTitleWithAny(keys: readonly MetadataKey[], ownerUserId: string, workspaceId: string, envelope: Uint8Array): string | null {
  let epoch: number
  try {
    epoch = workspaceMetaEpoch(envelope)
  }
  catch {
    return null
  }
  for (const key of keys) {
    if (key.epoch !== epoch)
      continue
    try {
      return openWorkspaceTitle(key, ownerUserId, workspaceId, envelope)
    }
    catch {
      // Another key of this epoch can still open the envelope.
    }
  }
  return null
}

// ---- The Recovery Key ----

const BASE32_ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'

/** RFC 4648 base32 without padding. */
function encodeBase32(bytes: Uint8Array): string {
  let out = ''
  let buffer = 0
  let bits = 0
  for (const byte of bytes) {
    buffer = (buffer << 8) | byte
    bits += 8
    while (bits >= 5) {
      bits -= 5
      out += BASE32_ALPHABET[(buffer >>> bits) & 31]
    }
    buffer &= (1 << bits) - 1
  }
  if (bits > 0)
    out += BASE32_ALPHABET[(buffer << (5 - bits)) & 31]
  return out
}

/** The bytes of a base32 text, or null for a character that base32 does not have. */
function decodeBase32(text: string): Uint8Array | null {
  const out = new Uint8Array(Math.floor(text.length * 5 / 8))
  let buffer = 0
  let bits = 0
  let length = 0
  for (const char of text) {
    const value = BASE32_ALPHABET.indexOf(char)
    if (value < 0)
      return null
    buffer = (buffer << 5) | value
    bits += 5
    if (bits >= 8) {
      bits -= 8
      out[length++] = buffer >>> bits
      buffer &= (1 << bits) - 1
    }
  }
  return out
}

function recoveryKeyCheck(body: Uint8Array): Uint8Array {
  return sha256(body).subarray(0, RECOVERY_KEY_CHECK_SIZE)
}

/**
 * Write a keyring as one line of text. The text ends with a checksum, so that
 * parseRecoveryKey can tell a mistyped key from a wrong one.
 */
export function formatRecoveryKey(keys: readonly MetadataKey[]): string {
  if (keys.length === 0 || keys.length > MAX_UINT16)
    throw new Error(`a Recovery Key holds 1 to ${MAX_UINT16} keys, not ${keys.length}`)
  const body = concatBytes(uint16(keys.length), ...keys.flatMap((key) => {
    checkMetadataKey(key)
    return [uint32(key.epoch), key.material]
  }))
  return RECOVERY_KEY_PREFIX + encodeBase32(concatBytes(body, recoveryKeyCheck(body)))
}

/**
 * Read the text of formatRecoveryKey. It ignores white space and the case of the
 * letters, because a person can copy the text by hand. Throws a sentence for the
 * user when the text is not a complete Recovery Key.
 */
export function parseRecoveryKey(text: string): MetadataKey[] {
  const compact = text.replace(/\s+/g, '').toUpperCase()
  if (!compact.startsWith(RECOVERY_KEY_PREFIX))
    throw new Error(NOT_A_RECOVERY_KEY)
  const encoded = compact.slice(RECOVERY_KEY_PREFIX.length)
  const payload = decodeBase32(encoded)
  // The decoder ignores the unused bits of the last character. The second encoding
  // catches a mistake there.
  if (payload === null || encodeBase32(payload) !== encoded || payload.length < RECOVERY_KEY_COUNT_SIZE + RECOVERY_KEY_CHECK_SIZE)
    throw new Error(MISTYPED_RECOVERY_KEY)
  const body = payload.subarray(0, payload.length - RECOVERY_KEY_CHECK_SIZE)
  const check = payload.subarray(body.length)
  if (recoveryKeyCheck(body).some((byte, i) => byte !== check[i]))
    throw new Error(MISTYPED_RECOVERY_KEY)
  const count = new DataView(body.buffer, body.byteOffset).getUint16(0)
  if (count === 0 || body.length !== RECOVERY_KEY_COUNT_SIZE + count * RECOVERY_KEY_ENTRY_SIZE)
    throw new Error(MISTYPED_RECOVERY_KEY)
  const keys: MetadataKey[] = []
  for (let offset = RECOVERY_KEY_COUNT_SIZE; offset < body.length; offset += RECOVERY_KEY_ENTRY_SIZE) {
    const key = {
      epoch: readUint32(body, offset),
      material: body.slice(offset + EPOCH_SIZE, offset + RECOVERY_KEY_ENTRY_SIZE),
    }
    checkMetadataKey(key)
    keys.push(key)
  }
  return keys
}
