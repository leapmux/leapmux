import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { workerArtifact } from '~/api/workerRpc'
import { showInfoToast, showNotificationToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { invalidateArtifactHistory } from './artifactHistory'

export interface ArtifactCatalogQuery {
  kinds?: readonly ArtifactKind[] | undefined
  query?: string | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  sourcePath?: string | undefined
  includeHidden?: boolean | undefined
  limit?: number | undefined
}

export interface ArtifactCatalogCacheEntry {
  items: ArtifactSummary[]
  nextCursor: string
}

const catalogCache = new Map<string, ArtifactCatalogCacheEntry>()
let cacheEpoch = 0

export function clearArtifactCatalogCache(): void {
  cacheEpoch += 1
  catalogCache.clear()
}

/**
 * Reset module cache state between unit tests and re-subscribe to storage
 * account changes (since `resetStorageAccountForTests` in vitest setup clears
 * module-level account listeners before each test).
 */
export function _resetArtifactCatalogCacheForTest(): void {
  clearArtifactCatalogCache()
  onStorageAccountChange(clearArtifactCatalogCache)
}

// Switching accounts must never leak previously cached artifact summaries or cursors.
onStorageAccountChange(clearArtifactCatalogCache)

export function artifactCatalogCacheKey(workerId: string, q: ArtifactCatalogQuery): string {
  return JSON.stringify([
    workerId,
    q.kinds ?? [],
    q.query ?? '',
    q.agentIds ?? [],
    q.workingDirs ?? [],
    q.sourcePath ?? '',
    Boolean(q.includeHidden),
    q.limit ?? 50,
  ])
}

export function peekArtifactCatalogCache(workerId: string, q: ArtifactCatalogQuery): ArtifactCatalogCacheEntry | undefined {
  return catalogCache.get(artifactCatalogCacheKey(workerId, q))
}

export async function fetchArtifactCatalogPage(
  workerId: string,
  q: ArtifactCatalogQuery,
  opts: { cursor?: string | undefined, signal?: AbortSignal | undefined } = {},
): Promise<ArtifactCatalogCacheEntry> {
  const key = artifactCatalogCacheKey(workerId, q)
  const epoch = cacheEpoch
  const response = await workerArtifact.listArtifacts(workerId, {
    kinds: q.kinds
      ? [...q.kinds]
      : [],
    query: q.query ?? '',
    agentIds: q.agentIds
      ? [...q.agentIds]
      : [],
    workingDirs: q.workingDirs
      ? [...q.workingDirs]
      : [],
    sourcePath: q.sourcePath ?? '',
    includeHidden: Boolean(q.includeHidden),
    limit: q.limit ?? 50,
    cursor: opts.cursor ?? '',
  }, opts.signal
    ? { signal: opts.signal }
    : undefined)

  // If the cache was cleared while the RPC was in flight (e.g. account switch
  // or hide/unhide mutation), never merge prior entries or repopulate the cache.
  const stale = epoch !== cacheEpoch
  const prior = !stale && opts.cursor
    ? catalogCache.get(key)
    : undefined
  const seen = new Set<string>()
  const merged: ArtifactSummary[] = []
  for (const item of [
    ...(prior?.items ?? []),
    ...response.artifacts,
  ]) {
    const id = item.latest?.revision?.ref?.artifactId
    if (!id || seen.has(id))
      continue
    seen.add(id)
    merged.push(item)
  }
  const entry: ArtifactCatalogCacheEntry = {
    items: merged,
    nextCursor: response.nextCursor,
  }
  if (!stale)
    catalogCache.set(key, entry)
  return entry
}

export function artifactSummaryAddress(summary: ArtifactSummary): ArtifactAddress | undefined {
  const ref = summary.latest?.revision?.ref
  if (!ref?.artifactId || !ref.revisionId)
    return undefined
  return create(ArtifactAddressSchema, {
    ref,
    source: {
      reference: { case: 'library', value: true },
    },
  })
}

export function artifactKindLabel(kind: ArtifactKind): string {
  switch (kind) {
    case ArtifactKind.REPORT:
      return 'Report'
    case ArtifactKind.MARKDOWN:
      return 'Markdown'
    case ArtifactKind.HTML:
      return 'HTML'
    case ArtifactKind.SVG:
      return 'SVG'
    case ArtifactKind.PDF:
      return 'PDF'
    case ArtifactKind.IMAGE:
      return 'Image'
    case ArtifactKind.MERMAID:
      return 'Mermaid'
    case ArtifactKind.CAROUSEL:
      return 'Carousel'
    case ArtifactKind.TABLE:
      return 'Table'
    case ArtifactKind.CHART:
      return 'Chart'
    case ArtifactKind.CSV:
      return 'CSV'
    case ArtifactKind.TSV:
      return 'TSV'
    case ArtifactKind.BINARY:
      return 'Binary'
    default:
      return 'Artifact'
  }
}

export const ARTIFACT_FILTER_KINDS: readonly ArtifactKind[] = [
  ArtifactKind.MARKDOWN,
  ArtifactKind.REPORT,
  ArtifactKind.HTML,
  ArtifactKind.SVG,
  ArtifactKind.PDF,
  ArtifactKind.IMAGE,
  ArtifactKind.MERMAID,
  ArtifactKind.CHART,
  ArtifactKind.TABLE,
  ArtifactKind.CSV,
  ArtifactKind.TSV,
  ArtifactKind.CAROUSEL,
  ArtifactKind.BINARY,
]

export async function hideCatalogArtifacts(
  workerId: string,
  items: readonly { artifactId: string, title: string }[],
  opts: { signal?: AbortSignal | undefined } = {},
): Promise<void> {
  if (items.length === 0)
    return
  for (const item of items) {
    await workerArtifact.hideArtifact(
      workerId,
      { artifactId: item.artifactId },
      opts.signal
        ? { signal: opts.signal }
        : undefined,
    )
  }
  clearArtifactCatalogCache()
  for (const item of items)
    invalidateArtifactHistory(workerId, item.artifactId)

  const title = items.length === 1
    ? `Hidden "${items[0]!.title || 'Artifact'}"`
    : `Hidden ${items.length} artifacts`
  showNotificationToast({
    title,
    body: 'Hidden from the Artifacts Library. Existing chat links stay readable.',
    sourceTabTitle: undefined,
    destination: {
      label: 'Undo',
      open: () => {
        void unhideCatalogArtifacts(workerId, items.map(i => i.artifactId)).catch((err: unknown) => {
          showWarnToast('Could not restore hidden artifacts.', err)
        })
      },
    },
  })
}

export async function unhideCatalogArtifacts(
  workerId: string,
  artifactIds: readonly string[],
  opts: { signal?: AbortSignal | undefined, announce?: boolean | undefined } = {},
): Promise<void> {
  if (artifactIds.length === 0)
    return
  for (const artifactId of artifactIds) {
    await workerArtifact.unhideArtifact(
      workerId,
      { artifactId },
      opts.signal
        ? { signal: opts.signal }
        : undefined,
    )
  }
  clearArtifactCatalogCache()
  for (const artifactId of artifactIds)
    invalidateArtifactHistory(workerId, artifactId)
  if (opts.announce !== false) {
    showInfoToast(artifactIds.length === 1
      ? 'Restored artifact to the Artifacts Library.'
      : `Restored ${artifactIds.length} artifacts to the Artifacts Library.`)
  }
}
