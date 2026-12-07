import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { arrayBufferToBase64, base64ToUint8Array } from '~/lib/base64'
import {
  KEY_ARTIFACT_CONTINUATION,
  sessionStorageGet,
  sessionStorageRemove,
  sessionStorageSet,
} from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { randomUUID } from '~/lib/idGenerator'

export type ArtifactLink
  = | {
    workspaceId: string
    workerId: string
    artifactId: string
    revisionId: string
    sourceKind: 'message' | 'tab'
    sourceId: string
  }
  | {
    workspaceId: string
    workerId: string
    artifactId: string
    revisionId: string
    sourceKind: 'library'
    sourceId: ''
  }

const HASH_PREFIX = '#artifact='
const LINK_FORMAT = 1
// Every identifier can be at most 255 ASCII characters. Allow for base64
// framing around the tuple, and cap the input before decoding it.
const MAX_ENCODED_LENGTH = 1800
const opaqueId = /^[\w-]{1,255}$/u
// Resuming a transcript gives its cloned messages IDs of the form agentId:seq.
const messageId = /^[\w-]+(?::\d+)?$/u
const utf8 = new TextDecoder('utf-8', { fatal: true })

function linkFields(value: unknown): ArtifactLink | undefined {
  if (!Array.isArray(value) || value.length !== 7)
    return undefined
  const [version, workspaceId, workerId, artifactId, revisionId, sourceKind, sourceId] = value as unknown[]
  if (version !== LINK_FORMAT
    || typeof workspaceId !== 'string' || !opaqueId.test(workspaceId)
    || typeof workerId !== 'string' || !opaqueId.test(workerId)
    || typeof artifactId !== 'string' || !opaqueId.test(artifactId)
    || typeof revisionId !== 'string' || !opaqueId.test(revisionId)
    || typeof sourceId !== 'string' || sourceId.length > 255) {
    return undefined
  }
  if (sourceKind === 'library') {
    if (sourceId !== '')
      return undefined
    return {
      workspaceId,
      workerId,
      artifactId,
      revisionId,
      sourceKind: 'library',
      sourceId: '',
    }
  }
  if (sourceKind !== 'message' && sourceKind !== 'tab')
    return undefined
  if (!(sourceKind === 'message'
    ? messageId
    : opaqueId).test(sourceId)) {
    return undefined
  }
  return {
    workspaceId,
    workerId,
    artifactId,
    revisionId,
    sourceKind,
    sourceId,
  }
}

function tuple(link: ArtifactLink) {
  return [
    LINK_FORMAT,
    link.workspaceId,
    link.workerId,
    link.artifactId,
    link.revisionId,
    link.sourceKind,
    link.sourceId,
  ] as const
}

function base64Url(text: string): string {
  return arrayBufferToBase64(text).replaceAll('+', '-').replaceAll('/', '_').replace(/=+$/u, '')
}

export function artifactLinkHash(link: ArtifactLink): string {
  const fields = tuple(link)
  if (linkFields(fields) === undefined)
    throw new Error('Cannot make a link for an invalid artifact address')
  return HASH_PREFIX + base64Url(JSON.stringify(fields))
}

export function parseArtifactLinkHash(hash: string): ArtifactLink | undefined {
  if (!isArtifactLinkHash(hash) || hash.length > HASH_PREFIX.length + MAX_ENCODED_LENGTH)
    return undefined
  const encoded = hash.slice(HASH_PREFIX.length)
  if (!/^[\w-]+$/u.test(encoded))
    return undefined
  try {
    const text = utf8.decode(base64ToUint8Array(encoded.replaceAll('-', '+').replaceAll('_', '/')))
    // Require the canonical base64url encoding so malformed trailing bits
    // cannot lead to two spellings for the same link.
    if (base64Url(text) !== encoded)
      return undefined
    return linkFields(JSON.parse(text) as unknown)
  }
  catch {
    return undefined
  }
}

export function isArtifactLinkHash(hash: string): boolean {
  return hash.startsWith(HASH_PREFIX)
}

export function artifactLinkAddress(link: ArtifactLink): ArtifactAddress {
  return create(ArtifactAddressSchema, {
    ref: { artifactId: link.artifactId, revisionId: link.revisionId },
    source: {
      reference: link.sourceKind === 'library'
        ? { case: 'library', value: true }
        : {
            case: link.sourceKind === 'message'
              ? 'messageId'
              : 'tabId',
            value: link.sourceId,
          },
    },
  })
}

/** Remember the exact revision privately across an unauthenticated navigation. */
export function saveArtifactContinuation(hash: string, origin: string): void {
  if (!isArtifactLinkHash(hash))
    return
  const link = parseArtifactLinkHash(hash)
  if (link === undefined) {
    clearArtifactContinuation()
    return
  }
  sessionStorageSet(KEY_ARTIFACT_CONTINUATION, {
    origin,
    id: randomUUID(),
    fields: tuple(link),
  })
}

function readArtifactContinuation() {
  return sessionStorageGet<{ id?: unknown, origin?: unknown, fields?: unknown }>(KEY_ARTIFACT_CONTINUATION)
}

const openingContinuations = new Set<string>()

/** Authorize the saved link, then start opening it while the same continuation is current. */
export async function takeArtifactContinuation(
  origin: string,
  authorize: (link: ArtifactLink) => Promise<boolean>,
  open: (link: ArtifactLink) => Promise<boolean>,
): Promise<ArtifactLink | undefined> {
  const saved = readArtifactContinuation()
  const link = saved?.origin === origin && typeof saved.id === 'string'
    ? linkFields(saved.fields)
    : undefined
  if (!link || typeof saved?.id !== 'string') {
    clearArtifactContinuation()
    return undefined
  }
  const id = saved.id
  const permitted = await authorize(link)
  if (readArtifactContinuation()?.id !== id || openingContinuations.has(id))
    return undefined
  if (!permitted)
    throw new Error('The artifact link is unavailable.')

  openingContinuations.add(id)
  try {
    if (!await open(link))
      throw new Error('The artifact link is unavailable.')
    if (readArtifactContinuation()?.id === id)
      clearArtifactContinuation()
    return link
  }
  finally {
    openingContinuations.delete(id)
  }
}

export function clearArtifactContinuation(): void {
  sessionStorageRemove(KEY_ARTIFACT_CONTINUATION)
}

export async function copyArtifactRevisionLink(
  link: ArtifactLink,
  origin: string | undefined,
  options?: { toast?: boolean },
): Promise<boolean> {
  if (!origin)
    return false
  const hash = artifactLinkHash(link)
  const copied = await copyTextToClipboard(new URL(`/${hash}`, origin).href)
  if (options?.toast !== false) {
    if (copied)
      showInfoToast('Revision link copied.')
    else
      showWarnToast('Could not copy the revision link.')
  }
  return copied
}
