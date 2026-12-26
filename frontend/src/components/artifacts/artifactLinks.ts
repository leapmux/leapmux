import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema, ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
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
    sourceKind: 'message' | 'tab' | 'groupTab' | 'groupMessage'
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

/** A link to an artifact group. */
export interface ArtifactGroupLink {
  workspaceId: string
  workerId: string
  groupId: string
  sourceKind: 'message' | 'tab' | 'library'
  /** The message or the tab that holds the group. Empty for the library. */
  sourceId: string
}

/** Every link that an artifact fragment can hold. */
export type AnyArtifactLink = ArtifactLink | ArtifactGroupLink

export function isArtifactGroupLink(link: AnyArtifactLink): link is ArtifactGroupLink {
  return 'groupId' in link
}

const HASH_PREFIX = '#artifact='
const GROUP_HASH_PREFIX = '#artifact-group='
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
  if (sourceKind !== 'message' && sourceKind !== 'tab' && sourceKind !== 'groupTab' && sourceKind !== 'groupMessage')
    return undefined
  if (!(sourceKind === 'message' || sourceKind === 'groupMessage'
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

function groupLinkFields(value: unknown): ArtifactGroupLink | undefined {
  if (!Array.isArray(value) || value.length !== 6)
    return undefined
  const [version, workspaceId, workerId, groupId, sourceKind, sourceId] = value as unknown[]
  if (version !== LINK_FORMAT
    || typeof workspaceId !== 'string' || !opaqueId.test(workspaceId)
    || typeof workerId !== 'string' || !opaqueId.test(workerId)
    || typeof groupId !== 'string' || !opaqueId.test(groupId)
    || typeof sourceId !== 'string' || sourceId.length > 255) {
    return undefined
  }
  switch (sourceKind) {
    case 'library':
      return sourceId === ''
        ? { workspaceId, workerId, groupId, sourceKind, sourceId }
        : undefined
    case 'message':
      return messageId.test(sourceId)
        ? { workspaceId, workerId, groupId, sourceKind, sourceId }
        : undefined
    case 'tab':
      return opaqueId.test(sourceId)
        ? { workspaceId, workerId, groupId, sourceKind, sourceId }
        : undefined
    default:
      return undefined
  }
}

function tuple(link: AnyArtifactLink) {
  if (isArtifactGroupLink(link)) {
    return [
      LINK_FORMAT,
      link.workspaceId,
      link.workerId,
      link.groupId,
      link.sourceKind,
      link.sourceId,
    ] as const
  }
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

export function artifactGroupLinkHash(link: ArtifactGroupLink): string {
  const fields = tuple(link)
  if (groupLinkFields(fields) === undefined)
    throw new Error('Cannot make a link for an invalid artifact group address')
  return GROUP_HASH_PREFIX + base64Url(JSON.stringify(fields))
}

/** Decode the fields after `prefix`. */
function parseLinkHash<T>(hash: string, prefix: string, read: (value: unknown) => T | undefined): T | undefined {
  if (!hash.startsWith(prefix) || hash.length > prefix.length + MAX_ENCODED_LENGTH)
    return undefined
  const encoded = hash.slice(prefix.length)
  if (!/^[\w-]+$/u.test(encoded))
    return undefined
  try {
    const text = utf8.decode(base64ToUint8Array(encoded.replaceAll('-', '+').replaceAll('_', '/')))
    // Require the canonical base64url encoding so malformed trailing bits
    // cannot lead to two spellings for the same link.
    if (base64Url(text) !== encoded)
      return undefined
    return read(JSON.parse(text) as unknown)
  }
  catch {
    return undefined
  }
}

export function parseArtifactLinkHash(hash: string): ArtifactLink | undefined {
  return parseLinkHash(hash, HASH_PREFIX, linkFields)
}

export function parseArtifactGroupLinkHash(hash: string): ArtifactGroupLink | undefined {
  return parseLinkHash(hash, GROUP_HASH_PREFIX, groupLinkFields)
}

/** Read a link to an artifact or to a group. */
export function parseAnyArtifactLinkHash(hash: string): AnyArtifactLink | undefined {
  return parseArtifactGroupLinkHash(hash) ?? parseArtifactLinkHash(hash)
}

export function isArtifactLinkHash(hash: string): boolean {
  return hash.startsWith(HASH_PREFIX) || hash.startsWith(GROUP_HASH_PREFIX)
}

const SOURCE_CASES = {
  message: 'messageId',
  tab: 'tabId',
  groupTab: 'groupTabId',
  groupMessage: 'groupMessageId',
} as const

export function artifactLinkAddress(link: ArtifactLink): ArtifactAddress {
  return create(ArtifactAddressSchema, {
    ref: { artifactId: link.artifactId, revisionId: link.revisionId },
    source: {
      reference: link.sourceKind === 'library'
        ? { case: 'library', value: true }
        : { case: SOURCE_CASES[link.sourceKind], value: link.sourceId },
    },
  })
}

/** The link to the revision at an address, or undefined for an incomplete address. */
export function artifactAddressLink(workspaceId: string, workerId: string, address: ArtifactAddress): ArtifactLink | undefined {
  const source = address.source?.reference
  if (!address.ref || source?.case === undefined)
    return undefined
  const { artifactId, revisionId } = address.ref
  const target = { workspaceId, workerId, artifactId, revisionId }
  switch (source.case) {
    case 'library':
      return { ...target, sourceKind: 'library', sourceId: '' }
    case 'messageId':
      return { ...target, sourceKind: 'message', sourceId: source.value }
    case 'tabId':
      return { ...target, sourceKind: 'tab', sourceId: source.value }
    case 'groupTabId':
      return { ...target, sourceKind: 'groupTab', sourceId: source.value }
    case 'groupMessageId':
      return { ...target, sourceKind: 'groupMessage', sourceId: source.value }
  }
}

/** The link to the group at an address, or undefined for an incomplete address. */
export function artifactGroupAddressLink(workspaceId: string, workerId: string, address: ArtifactGroupAddress): ArtifactGroupLink | undefined {
  const source = address.source?.reference
  if (!address.ref || source?.case === undefined)
    return undefined
  const target = { workspaceId, workerId, groupId: address.ref.groupId }
  switch (source.case) {
    case 'library':
      return { ...target, sourceKind: 'library', sourceId: '' }
    case 'messageId':
      return { ...target, sourceKind: 'message', sourceId: source.value }
    case 'tabId':
      return { ...target, sourceKind: 'tab', sourceId: source.value }
  }
}

export function artifactGroupLinkAddress(link: ArtifactGroupLink): ArtifactGroupAddress {
  return create(ArtifactGroupAddressSchema, {
    ref: { groupId: link.groupId },
    source: {
      reference: link.sourceKind === 'library'
        ? { case: 'library', value: true }
        : { case: SOURCE_CASES[link.sourceKind], value: link.sourceId },
    },
  })
}

/** Remember the exact revision or the group privately across an unauthenticated navigation. */
export function saveArtifactContinuation(hash: string, origin: string): void {
  if (!isArtifactLinkHash(hash))
    return
  const link = parseAnyArtifactLinkHash(hash)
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
  authorize: (link: AnyArtifactLink) => Promise<boolean>,
  open: (link: AnyArtifactLink) => Promise<boolean>,
): Promise<AnyArtifactLink | undefined> {
  const saved = readArtifactContinuation()
  const link = saved?.origin === origin && typeof saved.id === 'string'
    ? (linkFields(saved.fields) ?? groupLinkFields(saved.fields))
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
  return origin
    ? copyLink(artifactLinkHash(link), origin, 'version link', options)
    : false
}

export async function copyArtifactGroupLink(
  link: ArtifactGroupLink,
  origin: string | undefined,
  options?: { toast?: boolean },
): Promise<boolean> {
  return origin
    ? copyLink(artifactGroupLinkHash(link), origin, 'group link', options)
    : false
}

async function copyLink(hash: string, origin: string, noun: string, options: { toast?: boolean } | undefined): Promise<boolean> {
  const copied = await copyTextToClipboard(new URL(`/${hash}`, origin).href)
  if (options?.toast !== false) {
    if (copied)
      showInfoToast(`${noun.charAt(0).toUpperCase()}${noun.slice(1)} copied.`)
    else
      showWarnToast(`Could not copy the ${noun}.`)
  }
  return copied
}
