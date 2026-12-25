import type { MetadataKey } from './metadataCrypto'
import type { WorkerKeyBundle } from './workerKeyBundle'
import { ownedBytes } from './bytes'
import { formatErrorMessage } from './errors'
import { formatRecoveryKey, keyFingerprint, newMetadataKey, openWorkspaceTitleWithAny, parseRecoveryKey, sealKeyring, sealWorkspaceTitle } from './metadataCrypto'

// ---------------------------------------------------------------------------
// Metadata crypto worker
//
// Does all browser work with the account metadata keys, so that the main thread
// holds a key only as opaque bytes and never loads the cryptography libraries.
// The worker keeps no key between two requests.
//
// This module must not import metadataCryptoClient, or the worker bundle would
// hold a `new Worker(...)` of its own.
// ---------------------------------------------------------------------------

/** One sealed workspace of a request. */
export interface SealedWorkspace {
  workspaceId: string
  sealedMeta: Uint8Array
}

/** One Worker that a keyring is sealed to. */
export interface KeyringRecipient {
  workerId: string
  keys: WorkerKeyBundle
}

/** One envelope for a Worker. */
export interface SealedKeyring {
  workerId: string
  sealedKeyring: Uint8Array
}

/** A key with its fingerprint. */
export interface FingerprintedKey extends MetadataKey {
  fingerprint: string
}

/** Each operation: its input, and its result. */
export interface MetadataCryptoOperations {
  newKey: { input: { epoch: number }, output: FingerprintedKey }
  fingerprints: { input: { keys: readonly MetadataKey[] }, output: string[] }
  sealTitle: { input: { key: MetadataKey, ownerUserId: string, workspaceId: string, title: string }, output: Uint8Array }
  /** The title of each workspace in order; null for one that no key opens. */
  openTitles: { input: { keys: readonly MetadataKey[], ownerUserId: string, workspaces: readonly SealedWorkspace[] }, output: (string | null)[] }
  sealKeyring: { input: { keys: readonly MetadataKey[], recipients: readonly KeyringRecipient[] }, output: SealedKeyring[] }
  formatRecoveryKey: { input: { keys: readonly MetadataKey[] }, output: string }
  parseRecoveryKey: { input: { text: string }, output: FingerprintedKey[] }
}

export type MetadataCryptoKind = keyof MetadataCryptoOperations

export type MetadataCryptoRequest = {
  [K in MetadataCryptoKind]: { id: number, kind: K, input: MetadataCryptoOperations[K]['input'] }
}[MetadataCryptoKind]

export type MetadataCryptoResponse
  = | { id: number, ok: true, output: unknown }
    | { id: number, ok: false, error: string }

function withFingerprint(key: MetadataKey): FingerprintedKey {
  return { ...key, fingerprint: keyFingerprint(key) }
}

const OPERATIONS: { [K in MetadataCryptoKind]: (input: MetadataCryptoOperations[K]['input']) => MetadataCryptoOperations[K]['output'] } = {
  newKey: ({ epoch }) => withFingerprint(newMetadataKey(epoch)),
  fingerprints: ({ keys }) => keys.map(keyFingerprint),
  sealTitle: ({ key, ownerUserId, workspaceId, title }) => sealWorkspaceTitle(key, ownerUserId, workspaceId, title),
  openTitles: ({ keys, ownerUserId, workspaces }) =>
    workspaces.map(({ workspaceId, sealedMeta }) => openWorkspaceTitleWithAny(keys, ownerUserId, workspaceId, sealedMeta)),
  sealKeyring: ({ keys, recipients }) =>
    recipients.map(recipient => ({
      workerId: recipient.workerId,
      sealedKeyring: ownedBytes(sealKeyring(keys, recipient.keys, recipient.workerId)),
    })),
  formatRecoveryKey: ({ keys }) => formatRecoveryKey(keys),
  parseRecoveryKey: ({ text }) => parseRecoveryKey(text).map(withFingerprint),
}

/** Answer one request, under its id. A failed operation answers with its message. */
export function answerMetadataCryptoRequest(request: MetadataCryptoRequest): MetadataCryptoResponse {
  try {
    // Each kind has its own input type, and TypeScript does not carry the pair through the lookup.
    const operation = OPERATIONS[request.kind] as (input: unknown) => unknown
    return { id: request.id, ok: true, output: operation(request.input) }
  }
  catch (err) {
    return { id: request.id, ok: false, error: formatErrorMessage(err) }
  }
}

globalThis.onmessage = (event: MessageEvent<MetadataCryptoRequest>) => {
  globalThis.postMessage(answerMetadataCryptoRequest(event.data))
}
