import type { ImageDimensions } from './imageDimensions'
import type { LocalLinkResolveOptions } from './localLinks'
import { onStorageAccountChange } from './browserStorage'
import { getImageMimeType, sniffImageMime } from './fileType'
import { fileImageRefusal, MAX_FILE_IMAGE_BYTES, RENDERABLE_IMAGE_MIME_TYPES } from './imageBlocks'
import { imageHeaderBytesNeeded, sniffImageDimensionsFromBytes } from './imageDimensions'
import { resolveLocalLinkCandidates } from './localLinks'
import { isLocalPathFallbackRpcError, localPathRpcErrorMessage } from './localPathRpc'
import { lruGet, lruSet } from './mapLru'
import { readWorkerFile, readWorkerFileHead, statWorkerFile } from './readWorkerFile'

/** Maximum number of cached local Markdown image blob entries. */
export const LOCAL_MARKDOWN_IMAGE_MAX_ENTRIES = 64
/** Maximum total decoded byte footprint across cached local Markdown image entries. */
export const LOCAL_MARKDOWN_IMAGE_MAX_BYTES = 32 * 1024 * 1024
/** Maximum number of per-scope lookup bindings kept in memory. */
const LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES = 512
/** Initial header read size used for MIME sniffing on non-image extensions and premeasure sizing. */
const LOCAL_IMAGE_HEAD_BYTES = 4096

export interface LocalMarkdownImageRequest extends LocalLinkResolveOptions {
  workerId: string
  rawSrc: string
  /**
   * Logical owner of this image reference (such as a chat message ID, artifact
   * revision ID, or Markdown viewer snapshot). Requests in the same scope reuse
   * their bound snapshot synchronously across remounts; a new scope validates
   * file freshness against the worker before reusing a cached blob.
   */
  scope?: string | undefined
}

export type LocalMarkdownImageResult
  = | {
    kind: 'ok'
    url: string
    resolvedPath: string
    width?: number
    height?: number
  }
  | {
    kind: 'error'
    reason: string
  }

export interface LocalMarkdownImageLease {
  result: LocalMarkdownImageResult
  release: () => void
}

interface FileStamp {
  modTime: string
  totalSize: bigint
}

interface CacheEntry {
  id: string
  workerId: string
  resolvedPath: string
  stamp: FileStamp
  result: Extract<LocalMarkdownImageResult, { kind: 'ok' }>
  bytes: number
  refCount: number
  evicted: boolean
  revoked: boolean
}

interface ScopedDimensionEntry {
  dims: ImageDimensions | null
  resolvedPath?: string
  stamp?: FileStamp
}

interface Waiter {
  resolve: (lease: LocalMarkdownImageLease) => void
  detach: () => void
}

interface InFlightEntry {
  epoch: number
  controller: AbortController
  waiters: Set<Waiter>
}

function noopRelease(): void {}

// The CSP permits blob URLs in images but forbids fetching them. Keep the
// original Blob available for download for exactly the lifetime of its URL.
const liveBlobs = new Map<string, Blob>()

export function localMarkdownImageBlob(url: string): Blob | undefined {
  return liveBlobs.get(url)
}

const blobCache = new Map<string, CacheEntry>()
const scopeImageCache = new Map<string, CacheEntry>()
const scopeImageByPath = new Map<string, CacheEntry>()
const scopeRefusalCache = new Map<string, Extract<LocalMarkdownImageResult, { kind: 'error' }>>()
const scopeDimensionCache = new Map<string, ScopedDimensionEntry>()
const inFlight = new Map<string, InFlightEntry>()
let totalCachedBytes = 0
let cacheEpoch = 0
let nextUnstampedEntryId = 0

function scopePathIndexKey(scope: string, workerId: string, resolvedPath: string): string {
  return JSON.stringify([scope, workerId, resolvedPath])
}

function versionBlobKey(workerId: string, resolvedPath: string, stamp: FileStamp): string {
  return JSON.stringify([workerId, resolvedPath, stamp.modTime, stamp.totalSize.toString()])
}

function cacheKeyFor(req: LocalMarkdownImageRequest): { scope: string, scopeKey: string, candidates: string[] } | undefined {
  if (!req.workerId)
    return undefined
  const candidates = resolveLocalLinkCandidates(req.rawSrc, req)
  if (candidates.length === 0)
    return undefined
  const scope = req.scope ?? ''
  return {
    scope,
    scopeKey: JSON.stringify([scope, req.workerId, ...candidates]),
    candidates,
  }
}

function revokeEntry(entry: CacheEntry): void {
  if (entry.revoked)
    return
  entry.revoked = true
  liveBlobs.delete(entry.result.url)
  URL.revokeObjectURL(entry.result.url)
}

function createLease(entry: CacheEntry): LocalMarkdownImageLease {
  entry.refCount++
  let released = false
  return {
    result: entry.result,
    release: () => {
      if (released)
        return
      released = true
      entry.refCount--
      if (entry.refCount === 0 && entry.evicted)
        revokeEntry(entry)
    },
  }
}

function findVersionedBlob(workerId: string, resolvedPath: string, stamp: FileStamp): CacheEntry | undefined {
  if (stamp.modTime === '')
    return undefined
  const entry = lruGet(blobCache, versionBlobKey(workerId, resolvedPath, stamp))
  if (entry && !entry.evicted)
    return entry
  return undefined
}

function bindScopeEntry(scope: string, workerId: string, scopeKey: string, entry: CacheEntry): void {
  scopeDimensionCache.delete(scopeKey)
  lruSet(scopeImageCache, scopeKey, entry, LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES)
  lruSet(scopeImageByPath, scopePathIndexKey(scope, workerId, entry.resolvedPath), entry, LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES)
}

function imageDimensionsOf(result: Extract<LocalMarkdownImageResult, { kind: 'ok' }>): ImageDimensions | undefined {
  return result.width !== undefined && result.height !== undefined
    ? { width: result.width, height: result.height }
    : undefined
}

function takeLiveScopedEntry(cache: Map<string, CacheEntry>, key: string): CacheEntry | undefined {
  const entry = lruGet(cache, key)
  if (!entry)
    return undefined
  if (!entry.evicted) {
    lruGet(blobCache, entry.id)
    return entry
  }
  cache.delete(key)
  return undefined
}

function findScopeEntry(
  scope: string,
  workerId: string,
  scopeKey: string,
  candidates: readonly string[],
): CacheEntry | undefined {
  const direct = takeLiveScopedEntry(scopeImageCache, scopeKey)
  if (direct)
    return direct
  for (const candidate of candidates) {
    const aliased = takeLiveScopedEntry(scopeImageByPath, scopePathIndexKey(scope, workerId, candidate))
    if (aliased)
      return aliased
  }
  return undefined
}

function hasStampedCachedCandidate(workerId: string, candidates: readonly string[]): boolean {
  for (const entry of blobCache.values()) {
    if (!entry.evicted && entry.workerId === workerId && entry.stamp.modTime !== '' && candidates.includes(entry.resolvedPath))
      return true
  }
  return false
}

function evictEntry(entry: CacheEntry): void {
  blobCache.delete(entry.id)
  totalCachedBytes -= entry.bytes
  entry.evicted = true
  if (entry.refCount === 0)
    revokeEntry(entry)
}

function evictIfNeeded(protectedId: string): void {
  const overCap = () =>
    blobCache.size > LOCAL_MARKDOWN_IMAGE_MAX_ENTRIES || totalCachedBytes > LOCAL_MARKDOWN_IMAGE_MAX_BYTES

  if (!overCap())
    return

  // Pass 1: evict oldest unreferenced entries first so active leases stay cached when possible.
  for (const [id, entry] of blobCache) {
    if (!overCap())
      return
    if (id === protectedId || entry.refCount > 0)
      continue
    evictEntry(entry)
  }

  // Pass 2: if still over cap, evict oldest entries regardless of refCount;
  // active leases keep their blob URL alive until the last lease calls release().
  for (const [id, entry] of blobCache) {
    if (!overCap())
      return
    if (id === protectedId)
      continue
    evictEntry(entry)
  }
}

type ProbeOutcome
  = | {
    kind: 'ok'
    bytes: Uint8Array
    mime: string
    resolvedPath: string
    stamp: FileStamp
    width?: number
    height?: number
  }
  | {
    kind: 'reuse'
    entry: CacheEntry
    lease: LocalMarkdownImageLease
  }
  | {
    kind: 'error'
    reason: string
    cacheable: boolean
  }

function probeFallbackOutcome(lastError: unknown): Extract<ProbeOutcome, { kind: 'error' }> {
  const rpcMsg = localPathRpcErrorMessage(lastError)
  return { kind: 'error', reason: rpcMsg || 'Unable to load image', cacheable: false }
}

async function tryCandidates<T>(
  candidates: readonly string[],
  signal: AbortSignal | undefined,
  attempt: (path: string, index: number) => Promise<T>,
  onAborted: () => T,
  onExhausted: (lastError: unknown) => T,
): Promise<T> {
  let lastError: unknown
  for (let i = 0; i < candidates.length; i++) {
    if (signal?.aborted)
      return onAborted()
    try {
      return await attempt(candidates[i]!, i)
    }
    catch (error) {
      if (signal?.aborted)
        return onAborted()
      lastError = error
      if (isLocalPathFallbackRpcError(error))
        continue
      break
    }
  }
  return onExhausted(lastError)
}

function abortedOutcome(): Extract<ProbeOutcome, { kind: 'error' }> {
  return {
    kind: 'error',
    reason: 'Image load aborted',
    cacheable: false,
  }
}

async function probeCandidates(
  workerId: string,
  candidates: readonly string[],
  signal: AbortSignal,
): Promise<ProbeOutcome> {
  return tryCandidates(
    candidates,
    signal,
    async (path): Promise<ProbeOutcome> => {
      // For files without a known renderable image extension, inspect the leading
      // header first so non-image payloads (e.g. multi-MiB PDFs or videos) are
      // refused without transferring up to MAX_FILE_IMAGE_BYTES.
      let resp
      if (!RENDERABLE_IMAGE_MIME_TYPES.has(getImageMimeType(path))) {
        const head = await readWorkerFileHead({
          workerId,
          path,
          bytes: LOCAL_IMAGE_HEAD_BYTES,
          signal,
        })
        const headPath = head.path || path
        const headMime = sniffImageMime(headPath, head.content)
        const headRefusal = fileImageRefusal(head.totalSize, headMime)
        if (headRefusal !== undefined)
          return { kind: 'error', reason: headRefusal, cacheable: true }
        if (BigInt(head.content.length) === head.totalSize)
          resp = head
      }
      resp ??= await readWorkerFile({
        workerId,
        path,
        maxBytes: MAX_FILE_IMAGE_BYTES,
        signal,
      })

      const bytes = resp.content
      const resolvedPath = resp.path || path
      const mime = sniffImageMime(resolvedPath, bytes)
      const refusal = fileImageRefusal(resp.totalSize, mime)
      if (refusal !== undefined)
        return { kind: 'error', reason: refusal, cacheable: true }
      const dims = sniffImageDimensionsFromBytes(bytes)
      return {
        kind: 'ok',
        bytes,
        mime,
        resolvedPath,
        stamp: { modTime: resp.modTime, totalSize: resp.totalSize },
        ...(dims
          ? { width: dims.width, height: dims.height }
          : {}),
      }
    },
    abortedOutcome,
    probeFallbackOutcome,
  )
}

async function resolveForFlight(
  workerId: string,
  scopeKey: string,
  candidates: readonly string[],
  epoch: number,
  signal: AbortSignal,
): Promise<ProbeOutcome> {
  const probed = scopeDimensionCache.get(scopeKey)
  if (probed?.resolvedPath && probed.stamp && probed.stamp.modTime !== '') {
    if (epoch === cacheEpoch) {
      const hit = findVersionedBlob(workerId, probed.resolvedPath, probed.stamp)
      if (hit)
        return { kind: 'reuse', entry: hit, lease: createLease(hit) }
    }
    // Premeasure already observed a stamp absent from blobCache; skip StatFile and read directly.
    return probeCandidates(workerId, candidates, signal)
  }

  if (!hasStampedCachedCandidate(workerId, candidates))
    return probeCandidates(workerId, candidates, signal)

  return tryCandidates(
    candidates,
    signal,
    async (path, index): Promise<ProbeOutcome> => {
      const stat = await statWorkerFile({ workerId, path, signal })
      if (signal.aborted)
        return abortedOutcome()
      const stamp: FileStamp = { modTime: stat.modTime, totalSize: stat.totalSize }
      if (epoch === cacheEpoch) {
        const hit = findVersionedBlob(workerId, stat.path, stamp)
        if (hit)
          return { kind: 'reuse', entry: hit, lease: createLease(hit) }
      }
      // File changed (or metadata lacks a stamp); read starting at this resolved candidate.
      return probeCandidates(workerId, candidates.slice(index), signal)
    },
    abortedOutcome,
    probeFallbackOutcome,
  )
}

/**
 * Synchronously acquire a lease from the LRU cache if this scope already holds a
 * cached image (or a deterministic content refusal). Refreshes LRU recency on hit;
 * returns `undefined` on cache miss or invalid request.
 */
export function peekLocalMarkdownImage(req: LocalMarkdownImageRequest): LocalMarkdownImageLease | undefined {
  const resolved = cacheKeyFor(req)
  if (!resolved)
    return undefined
  const entry = findScopeEntry(resolved.scope, req.workerId, resolved.scopeKey, resolved.candidates)
  if (entry)
    return createLease(entry)
  const refused = lruGet(scopeRefusalCache, resolved.scopeKey)
  if (refused)
    return { result: refused, release: noopRelease }
  return undefined
}

/**
 * Read only the leading header bytes of a local Markdown image to determine its
 * intrinsic dimensions for offscreen height premeasurement without transferring
 * multi-megabyte payloads or evicting visible `blob:` cache entries.
 *
 * When a new scope probes a file whose `(modTime, totalSize)` matches an already-cached
 * blob, this binds the scope to that blob immediately so the visible mount hits
 * `peekLocalMarkdownImage` synchronously without a second RPC.
 */
export async function probeLocalMarkdownImageDimensions(
  req: LocalMarkdownImageRequest,
  signal?: AbortSignal,
): Promise<ImageDimensions | undefined> {
  const resolved = cacheKeyFor(req)
  if (!resolved || signal?.aborted)
    return undefined

  const cachedOk = findScopeEntry(resolved.scope, req.workerId, resolved.scopeKey, resolved.candidates)
  if (cachedOk)
    return imageDimensionsOf(cachedOk.result)
  if (lruGet(scopeRefusalCache, resolved.scopeKey))
    return undefined
  const cachedDims = lruGet(scopeDimensionCache, resolved.scopeKey)
  if (cachedDims !== undefined)
    return cachedDims.dims ?? undefined

  const epoch = cacheEpoch
  return tryCandidates<ImageDimensions | undefined>(
    resolved.candidates,
    signal,
    async (path) => {
      const head = await readWorkerFileHead({
        workerId: req.workerId,
        path,
        bytes: LOCAL_IMAGE_HEAD_BYTES,
        ...(signal
          ? { signal }
          : {}),
      })
      if (signal?.aborted)
        return undefined
      const resolvedPath = head.path || path
      const stamp: FileStamp = { modTime: head.modTime, totalSize: head.totalSize }
      if (epoch === cacheEpoch) {
        const existing = findVersionedBlob(req.workerId, resolvedPath, stamp)
        if (existing) {
          bindScopeEntry(resolved.scope, req.workerId, resolved.scopeKey, existing)
          return imageDimensionsOf(existing.result)
        }
      }
      const mime = sniffImageMime(resolvedPath, head.content)
      const refusal = fileImageRefusal(head.totalSize, mime)
      if (refusal !== undefined) {
        if (epoch === cacheEpoch)
          lruSet(scopeRefusalCache, resolved.scopeKey, { kind: 'error', reason: refusal }, LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES)
        return undefined
      }
      let dims = sniffImageDimensionsFromBytes(head.content)
      if (!dims) {
        const needed = imageHeaderBytesNeeded(head.content)
        if (needed !== null && needed > head.content.length && head.totalSize > BigInt(head.content.length)) {
          const longer = await readWorkerFileHead({
            workerId: req.workerId,
            path,
            bytes: needed,
            ...(signal
              ? { signal }
              : {}),
          })
          if (signal?.aborted)
            return undefined
          dims = sniffImageDimensionsFromBytes(longer.content)
        }
      }
      if (epoch === cacheEpoch)
        lruSet(scopeDimensionCache, resolved.scopeKey, { dims: dims ?? null, resolvedPath, stamp }, LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES)
      return dims ?? undefined
    },
    () => undefined,
    () => undefined,
  )
}

function settleFlight(
  workerId: string,
  resolved: { scope: string, scopeKey: string },
  startedFlight: InFlightEntry,
  outcome: ProbeOutcome,
): void {
  if (inFlight.get(resolved.scopeKey) === startedFlight)
    inFlight.delete(resolved.scopeKey)

  const liveWaiters = [...startedFlight.waiters]
  startedFlight.waiters.clear()
  for (const waiter of liveWaiters)
    waiter.detach()

  if (outcome.kind === 'error') {
    const errorResult: Extract<LocalMarkdownImageResult, { kind: 'error' }> = {
      kind: 'error',
      reason: outcome.reason,
    }
    if (outcome.cacheable && startedFlight.epoch === cacheEpoch)
      lruSet(scopeRefusalCache, resolved.scopeKey, errorResult, LOCAL_MARKDOWN_IMAGE_MAX_SCOPE_ENTRIES)
    for (const waiter of liveWaiters)
      waiter.resolve({ result: errorResult, release: noopRelease })
    return
  }

  // All callers aborted before settlement: skip creating a blob URL and drop any temporary reuse lease.
  if (liveWaiters.length === 0) {
    if (outcome.kind === 'reuse')
      outcome.lease.release()
    return
  }

  let entry: CacheEntry
  let reuseLease: LocalMarkdownImageLease | undefined
  if (outcome.kind === 'reuse') {
    entry = outcome.entry
    reuseLease = outcome.lease
    if (startedFlight.epoch === cacheEpoch && !entry.evicted)
      bindScopeEntry(resolved.scope, workerId, resolved.scopeKey, entry)
  }
  else {
    try {
      const existingVersion = startedFlight.epoch === cacheEpoch
        ? findVersionedBlob(workerId, outcome.resolvedPath, outcome.stamp)
        : undefined
      const existingSameScopeAlias = !existingVersion
        && startedFlight.epoch === cacheEpoch
        && outcome.stamp.modTime === ''
        ? takeLiveScopedEntry(scopeImageByPath, scopePathIndexKey(resolved.scope, workerId, outcome.resolvedPath))
        : undefined
      const reused = existingVersion ?? existingSameScopeAlias

      if (reused) {
        lruGet(blobCache, reused.id)
        entry = reused
        bindScopeEntry(resolved.scope, workerId, resolved.scopeKey, entry)
      }
      else {
        const blob = new Blob([outcome.bytes as BlobPart], { type: outcome.mime })
        const url = URL.createObjectURL(blob)
        liveBlobs.set(url, blob)
        const result: Extract<LocalMarkdownImageResult, { kind: 'ok' }> = {
          kind: 'ok',
          url,
          resolvedPath: outcome.resolvedPath,
          ...(outcome.width !== undefined && outcome.height !== undefined
            ? { width: outcome.width, height: outcome.height }
            : {}),
        }
        const id = outcome.stamp.modTime !== ''
          ? versionBlobKey(workerId, outcome.resolvedPath, outcome.stamp)
          : `${workerId}\0${outcome.resolvedPath}\0#${++nextUnstampedEntryId}`
        entry = {
          id,
          workerId,
          resolvedPath: outcome.resolvedPath,
          stamp: outcome.stamp,
          result,
          bytes: outcome.bytes.byteLength,
          refCount: 0,
          evicted: false,
          revoked: false,
        }

        if (startedFlight.epoch === cacheEpoch) {
          blobCache.set(entry.id, entry)
          totalCachedBytes += entry.bytes
          evictIfNeeded(entry.id)
          bindScopeEntry(resolved.scope, workerId, resolved.scopeKey, entry)
        }
        else {
          // Cache was cleared while this probe was in flight: keep it out of the
          // new epoch's cache and revoke as soon as all pre-clear waiters release.
          entry.evicted = true
        }
      }
    }
    catch {
      const fallback: Extract<LocalMarkdownImageResult, { kind: 'error' }> = {
        kind: 'error',
        reason: 'Unable to load image',
      }
      for (const waiter of liveWaiters)
        waiter.resolve({ result: fallback, release: noopRelease })
      return
    }
  }

  // Allocate all leases synchronously before releasing any temporary reuse lease or
  // resolving promises so refCount never drops to 0 prematurely.
  const leases = liveWaiters.map(() => createLease(entry))
  reuseLease?.release()
  for (let i = 0; i < liveWaiters.length; i++)
    liveWaiters[i]!.resolve(leases[i]!)
}

/**
 * Acquire a ref-counted `blob:` URL lease for a local Markdown image, fetching over the
 * worker E2EE file RPC on cache miss and deduplicating concurrent in-flight loads.
 */
export function acquireLocalMarkdownImage(
  req: LocalMarkdownImageRequest,
  signal?: AbortSignal,
): Promise<LocalMarkdownImageLease> {
  const resolved = cacheKeyFor(req)
  if (!resolved) {
    return Promise.resolve({
      result: { kind: 'error', reason: 'Image path cannot be resolved' },
      release: noopRelease,
    })
  }

  if (signal?.aborted) {
    return Promise.resolve({
      result: { kind: 'error', reason: 'Image load aborted' },
      release: noopRelease,
    })
  }

  const cached = findScopeEntry(resolved.scope, req.workerId, resolved.scopeKey, resolved.candidates)
  if (cached)
    return Promise.resolve(createLease(cached))

  const refused = lruGet(scopeRefusalCache, resolved.scopeKey)
  if (refused)
    return Promise.resolve({ result: refused, release: noopRelease })

  let flight = inFlight.get(resolved.scopeKey)
  if (!flight) {
    const startedFlight: InFlightEntry = {
      epoch: cacheEpoch,
      controller: new AbortController(),
      waiters: new Set(),
    }
    flight = startedFlight
    inFlight.set(resolved.scopeKey, startedFlight)

    void resolveForFlight(
      req.workerId,
      resolved.scopeKey,
      resolved.candidates,
      startedFlight.epoch,
      startedFlight.controller.signal,
    ).then(outcome => settleFlight(req.workerId, resolved, startedFlight, outcome))
  }

  const activeFlight = flight
  return new Promise<LocalMarkdownImageLease>((resolve) => {
    const waiter: Waiter = {
      resolve,
      detach: noopRelease,
    }

    const onAbort = () => {
      if (!activeFlight.waiters.delete(waiter))
        return
      waiter.detach()
      resolve({
        result: { kind: 'error', reason: 'Image load aborted' },
        release: noopRelease,
      })
      if (activeFlight.waiters.size === 0) {
        if (inFlight.get(resolved.scopeKey) === activeFlight)
          inFlight.delete(resolved.scopeKey)
        activeFlight.controller.abort()
      }
    }

    waiter.detach = () => {
      signal?.removeEventListener('abort', onAbort)
    }

    activeFlight.waiters.add(waiter)
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

/**
 * Evict every cached local Markdown image entry, bump the cache epoch, and drop
 * in-flight coalescing entries so subsequent acquisitions start fresh in the new epoch.
 */
export function clearLocalMarkdownImageCache(): void {
  cacheEpoch++
  inFlight.clear()
  scopeImageCache.clear()
  scopeImageByPath.clear()
  scopeRefusalCache.clear()
  scopeDimensionCache.clear()
  for (const entry of Array.from(blobCache.values()))
    evictEntry(entry)
  totalCachedBytes = 0
}

/**
 * Reset module cache state between unit tests and re-subscribe to storage account
 * changes (since `resetStorageAccountForTests` in vitest.setup clears all account
 * listeners before each test).
 */
export function _resetLocalMarkdownImageCacheForTest(): void {
  clearLocalMarkdownImageCache()
  onStorageAccountChange(clearLocalMarkdownImageCache)
}

onStorageAccountChange(clearLocalMarkdownImageCache)
