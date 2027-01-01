import type { ArtifactAddress, ArtifactOrigin, ArtifactRevision, ArtifactRevisionView, GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create, equals } from '@bufbuild/protobuf'
import { workerArtifact } from '~/api/workerRpc'
import { MAX_ARTIFACT_MARKUP_BYTES, MAX_ARTIFACT_SOURCE_BYTES, MAX_ARTIFACT_THUMBNAIL_BYTES } from '~/generated/contracts/artifacts'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRefSchema, ArtifactRepresentation, ArtifactRevisionSchema, ArtifactSourceSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createAccountScopedCache } from '~/lib/accountScopedCache'
import { createConcurrencyLimit } from '~/lib/concurrencyLimit'
import { createBudgetedLru } from '~/lib/mapLru'
import { hasArtifactThumbnail } from './artifactKind'

export interface ArtifactBody {
  revision: ArtifactRevision
  origin: ArtifactOrigin | undefined
  bytes: Uint8Array<ArrayBuffer>
  representation: ArtifactRepresentation
  /** The media type of `bytes`. A thumbnail can have another one than its revision. */
  contentMediaType?: string
}

const MAX_CACHED_BODIES = 32
const MAX_CACHED_BODY_BYTES = 16 * 1024 * 1024
const MAX_SINGLE_CACHED_BODY_BYTES = 4 * 1024 * 1024

const bodyCache = createBudgetedLru<string, ArtifactBody>({
  maxEntries: MAX_CACHED_BODIES,
  maxCost: MAX_CACHED_BODY_BYTES,
  cost: (_, body) => body.bytes.byteLength,
})

const MAX_CACHED_THUMBNAILS = 128
const MAX_CACHED_THUMBNAIL_BYTES = 16 * 1024 * 1024

/** Thumbnails have a cache of their own, so that scrolling a gallery never evicts an open artifact. */
const thumbnailCache = createBudgetedLru<string, ArtifactBody>({
  maxEntries: MAX_CACHED_THUMBNAILS,
  maxCost: MAX_CACHED_THUMBNAIL_BYTES,
  cost: (_, body) => body.bytes.byteLength,
})
const bodyCacheAccount = createAccountScopedCache(() => {
  bodyCache.clear()
  thumbnailCache.clear()
})

const MAX_CONCURRENT_GALLERY_READS = 4

/** All previews of all galleries and chat cards share this limit, so that they leave the channel free for other requests. */
const limitGalleryRead = createConcurrencyLimit(MAX_CONCURRENT_GALLERY_READS)

export function clearArtifactBodyCache(): void {
  bodyCacheAccount.clear()
}

function artifactBodyCacheKey(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
): string | undefined {
  const ref = address.ref
  const source = address.source?.reference
  if (!workerId || !ref?.artifactId || !ref.revisionId || !source?.case)
    return undefined
  const sourceVal = source.case === 'library'
    ? (source.value ? 'library' : '')
    : source.value
  if (!sourceVal)
    return undefined
  return JSON.stringify([
    workerId,
    ref.artifactId,
    ref.revisionId,
    source.case,
    sourceVal,
    representation,
  ])
}

/** Return an immutable artifact body cached for this exact worker, revision, authorization source, and representation. */
export function peekCachedArtifactBody(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
): ArtifactBody | undefined {
  bodyCacheAccount.sync()
  const key = artifactBodyCacheKey(workerId, address, representation)
  if (!key)
    return undefined
  return bodyCache.get(key)
}

export function storeCachedArtifactBody(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
  body: ArtifactBody,
): void {
  bodyCacheAccount.sync()
  const size = body.bytes.byteLength
  if (size > MAX_SINGLE_CACHED_BODY_BYTES)
    return
  const key = artifactBodyCacheKey(workerId, address, representation)
  if (!key)
    return
  bodyCache.set(key, body)
}

export function artifactViewAddress(view: ArtifactRevisionView | undefined): ArtifactAddress | undefined {
  const ref = view?.revision?.ref
  const source = view?.source
  const sourceRef = source?.reference
  const hasSource = sourceRef?.case === 'library'
    ? sourceRef.value === true
    : Boolean(sourceRef?.value)
  return ref && source && hasSource
    ? create(ArtifactAddressSchema, { ref, source })
    : undefined
}

function representationLimit(
  requested: ArtifactRepresentation,
  returned: ArtifactRepresentation,
  kind: ArtifactKind,
): number {
  const delimited = kind === ArtifactKind.CSV || kind === ArtifactKind.TSV
  switch (returned) {
    case ArtifactRepresentation.SOURCE:
      return requested === ArtifactRepresentation.SOURCE || (requested === ArtifactRepresentation.PREVIEW && !delimited)
        ? MAX_ARTIFACT_SOURCE_BYTES
        : requested === ArtifactRepresentation.THUMBNAIL && hasArtifactThumbnail(kind)
          // The Worker returns a small image and an SVG without a conversion.
          ? MAX_ARTIFACT_THUMBNAIL_BYTES
          : 0
    case ArtifactRepresentation.THUMBNAIL:
      return requested === ArtifactRepresentation.THUMBNAIL && kind === ArtifactKind.IMAGE
        ? MAX_ARTIFACT_THUMBNAIL_BYTES
        : 0
    case ArtifactRepresentation.PREVIEW: {
      const markdown = kind === ArtifactKind.MERMAID || kind === ArtifactKind.CAROUSEL || kind === ArtifactKind.TABLE
      return requested === ArtifactRepresentation.PREVIEW && markdown
        ? MAX_ARTIFACT_MARKUP_BYTES
        : 0
    }
    case ArtifactRepresentation.DELIMITED_TABLE:
      return delimited && (requested === ArtifactRepresentation.DELIMITED_TABLE || requested === ArtifactRepresentation.PREVIEW)
        ? MAX_ARTIFACT_MARKUP_BYTES * 4
        : 0
    default:
      return 0
  }
}

/** Check one reply against the address and the offset of its request, and return the revision that it describes. */
function checkedArtifactRange(
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
  offset: number,
  reply: GetArtifactResponse,
): ArtifactRevision {
  const { ref, source } = address
  const view = reply.view
  const current = view?.revision
  if (ref === undefined || source === undefined || current?.ref === undefined || view?.source === undefined
    || !equals(ArtifactRefSchema, current.ref, ref)
    || !equals(ArtifactSourceSchema, view.source, source)
    || current.sourceSize < 1n || current.sourceSize > BigInt(MAX_ARTIFACT_SOURCE_BYTES)
    || reply.totalSize < 1n || reply.totalSize > BigInt(representationLimit(representation, reply.representation, current.kind))
    || (reply.representation === ArtifactRepresentation.SOURCE && reply.totalSize !== current.sourceSize)
    || reply.chunk.length === 0 || reply.chunk.length > Number(reply.totalSize) - offset) {
    throw new Error('Worker returned an invalid artifact range')
  }
  return current
}

/** Fetch one immutable representation and check that its metadata stays stable. */
export async function readArtifactBody(
  workerId: string,
  address: ArtifactAddress,
  representation: ArtifactRepresentation,
  signal?: AbortSignal,
): Promise<ArtifactBody> {
  let offset = 0
  let body: ArtifactBody | undefined
  do {
    signal?.throwIfAborted()
    const reply = await workerArtifact.getArtifact(workerId, {
      address,
      representation,
      offset: BigInt(offset),
      limit: MAX_ARTIFACT_SOURCE_BYTES,
    }, signal
      ? { signal }
      : undefined)
    signal?.throwIfAborted()
    const current = checkedArtifactRange(address, representation, offset, reply)
    const contentMediaType = reply.mediaType || current.mediaType
    if (body === undefined) {
      body = {
        revision: current,
        origin: undefined,
        bytes: new Uint8Array(Number(reply.totalSize)),
        representation: reply.representation,
        contentMediaType,
      }
    }
    else if (Number(reply.totalSize) !== body.bytes.length || reply.representation !== body.representation
      || contentMediaType !== body.contentMediaType || !equals(ArtifactRevisionSchema, body.revision, current)) {
      throw new Error('Artifact range changed during transfer')
    }
    body.origin = reply.view?.origin
    body.bytes.set(reply.chunk, offset)
    offset += reply.chunk.length
  } while (offset < body.bytes.length)
  return body
}

/** Tell whether two addresses lead to the same version on the same path. A live change makes new objects for old addresses. */
export function sameArtifactAddress(a: ArtifactAddress | undefined, b: ArtifactAddress | undefined): boolean {
  return a === b || (a !== undefined && b !== undefined && equals(ArtifactAddressSchema, a, b))
}

/** Return the thumbnail that an earlier read left in the cache. */
export function peekCachedArtifactThumbnail(workerId: string, address: ArtifactAddress): ArtifactBody | undefined {
  bodyCacheAccount.sync()
  const key = artifactBodyCacheKey(workerId, address, ArtifactRepresentation.THUMBNAIL)
  return key
    ? thumbnailCache.get(key)
    : undefined
}

/** Fetch the thumbnail of an image or an SVG, or answer it from the cache. */
export async function readArtifactThumbnail(workerId: string, address: ArtifactAddress, signal?: AbortSignal): Promise<ArtifactBody> {
  const cached = peekCachedArtifactThumbnail(workerId, address)
  if (cached !== undefined)
    return cached
  const body = await limitGalleryRead(
    () => readArtifactBody(workerId, address, ArtifactRepresentation.THUMBNAIL, signal),
    signal,
  )
  bodyCacheAccount.sync()
  const key = artifactBodyCacheKey(workerId, address, ArtifactRepresentation.THUMBNAIL)
  if (key)
    thumbnailCache.set(key, body)
  // The Worker returned the original file, so an artifact view (which requests
  // PREVIEW or SOURCE) needs no second read.
  if (body.representation === ArtifactRepresentation.SOURCE) {
    storeCachedArtifactBody(workerId, address, ArtifactRepresentation.SOURCE, body)
    storeCachedArtifactBody(workerId, address, ArtifactRepresentation.PREVIEW, body)
  }
  return body
}

export interface ArtifactTextPreview {
  revision: ArtifactRevision
  /** The complete lines of the first bytes of the file. */
  text: string
  /** Tells that `text` holds the whole file. */
  complete: boolean
}

/**
 * Fetch the first `limit` bytes of a text file, for a preview.
 *
 * The slice can end inside a line or inside a character. The preview therefore drops
 * the last line of a longer file, and the decoder replaces bytes that it cannot read.
 */
export async function readArtifactTextPreview(
  workerId: string,
  address: ArtifactAddress,
  limit: number,
  signal?: AbortSignal,
): Promise<ArtifactTextPreview> {
  const reply = await limitGalleryRead(() => workerArtifact.getArtifact(workerId, {
    address,
    representation: ArtifactRepresentation.SOURCE,
    offset: 0n,
    limit,
  }, signal
    ? { signal }
    : undefined), signal)
  signal?.throwIfAborted()
  const revision = checkedArtifactRange(address, ArtifactRepresentation.SOURCE, 0, reply)
  const complete = BigInt(reply.chunk.length) === reply.totalSize
  const text = new TextDecoder('utf-8').decode(reply.chunk)
  const lastLineEnd = text.lastIndexOf('\n')
  return {
    revision,
    text: complete
      ? text
      : lastLineEnd < 0
        // One long line stays, without the character that the slice cut.
        ? text.replace(/\uFFFD+$/u, '')
        : text.slice(0, lastLineEnd),
    complete,
  }
}

/** Fetch a small file completely, outside the body cache, within the limit of the galleries. */
export function readArtifactGallerySource(workerId: string, address: ArtifactAddress, signal?: AbortSignal): Promise<ArtifactBody> {
  return limitGalleryRead(() => readArtifactBody(workerId, address, ArtifactRepresentation.SOURCE, signal), signal)
}
