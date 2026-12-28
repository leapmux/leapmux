import type { StorageEntryWrite } from '~/lib/browserStorage'
import {
  localStorageDrop,
  localStorageLoad,
  localStorageStoreMany,
  onAccountDataDeleted,
  onAsyncKeyInvalidated,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_EDITOR_DRAFT,
  storageAccountId,
} from '~/lib/browserStorage'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { utf8ByteLength } from '~/lib/validate'

/** Metadata records that share the text draft's persistence lifetime. */
export type DraftMetadataRecord = StorageEntryWrite

export interface Draft {
  content: string
  cursor: number
}

const MAX_DRAFT_CACHE_ENTRIES = 32
const MAX_DRAFT_CACHE_BYTES = 2 * 1024 * 1024

interface CachedDraftEntry {
  draft: Draft
  bytes: number
}

const draftCache = new Map<string, CachedDraftEntry>()
const keyVersions = new Map<string, number>()
let totalCachedBytes = 0
let cacheEpoch = 0

function bumpKeyVersion(agentId: string): number {
  const next = (keyVersions.get(agentId) ?? 0) + 1
  keyVersions.set(agentId, next)
  return next
}

function deleteCachedEntry(agentId: string): void {
  const existing = draftCache.get(agentId)
  if (!existing)
    return
  draftCache.delete(agentId)
  totalCachedBytes -= existing.bytes
}

function putCachedEntry(agentId: string, draft: Draft): void {
  deleteCachedEntry(agentId)
  const bytes = utf8ByteLength(draft.content)
  if (bytes > MAX_DRAFT_CACHE_BYTES)
    return
  while (draftCache.size >= MAX_DRAFT_CACHE_ENTRIES || totalCachedBytes + bytes > MAX_DRAFT_CACHE_BYTES) {
    const oldestKey = draftCache.keys().next().value
    if (oldestKey === undefined)
      break
    deleteCachedEntry(oldestKey)
  }
  draftCache.set(agentId, {
    draft: { content: draft.content, cursor: draft.cursor },
    bytes,
  })
  totalCachedBytes += bytes
}

function clearAllCachedDrafts(): void {
  draftCache.clear()
  keyVersions.clear()
  totalCachedBytes = 0
  cacheEpoch++
}

function subscribeAccountLifecycle(): void {
  onStorageAccountChange(clearAllCachedDrafts)
  onAccountDataDeleted(clearAllCachedDrafts)
}

subscribeAccountLifecycle()

onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (logicalKey) => {
  invalidateDraftCache(logicalKey.slice(PREFIX_EDITOR_DRAFT.length))
})

onStorageChanged((storedKeys) => {
  if (storedKeys === null)
    clearAllCachedDrafts()
})

registerTestResetHook(() => {
  clearAllCachedDrafts()
  subscribeAccountLifecycle()
}, 'afterStorageAccount')

/** Read a draft synchronously from the account-scoped LRU cache, or undefined on miss. */
export function getCachedDraft(agentId: string): Draft | undefined {
  const entry = draftCache.get(agentId)
  if (!entry)
    return undefined
  // Refresh LRU recency.
  draftCache.delete(agentId)
  draftCache.set(agentId, entry)
  return { content: entry.draft.content, cursor: entry.draft.cursor }
}

/** Seed the account-scoped LRU cache for `agentId` after an in-memory edit or load. */
export function seedDraftCache(agentId: string, draft: Draft): void {
  if (storageAccountId() === null)
    return
  bumpKeyVersion(agentId)
  putCachedEntry(agentId, draft)
}

/** Evict one key (or the whole cache when `agentId` is omitted) and fence in-flight reads. */
export function invalidateDraftCache(agentId?: string): void {
  if (agentId === undefined) {
    clearAllCachedDrafts()
    return
  }
  bumpKeyVersion(agentId)
  deleteCachedEntry(agentId)
}

/**
 * Read an agent's saved draft, or an empty one.
 *
 * ASYNCHRONOUS: a draft is arbitrary user prose, so the family is unbounded and
 * lives on the unmirrored storage tier. Populates the synchronous LRU cache
 * only when neither the account epoch nor this key's version moved while the
 * IndexedDB read was in flight.
 */
export async function loadDraft(agentId: string): Promise<Draft> {
  const epoch = cacheEpoch
  const version = keyVersions.get(agentId) ?? 0
  const parsed = await localStorageLoad<{ content?: string, cursor?: number }>(`${PREFIX_EDITOR_DRAFT}${agentId}`)
  const draft: Draft = parsed
    ? { content: parsed.content ?? '', cursor: parsed.cursor ?? -1 }
    : { content: '', cursor: -1 }
  if (storageAccountId() !== null && cacheEpoch === epoch && (keyVersions.get(agentId) ?? 0) === version)
    putCachedEntry(agentId, draft)
  return draft
}

export function saveDraft(agentId: string, content: string, cursor: number, metadata: readonly DraftMetadataRecord[] = []): void {
  bumpKeyVersion(agentId)
  const write = content
    ? localStorageStoreMany([
        {
          name: `${PREFIX_EDITOR_DRAFT}${agentId}`,
          value: { content, cursor },
        },
        ...metadata,
      ])
    : (() => {
        localStorageStoreMany(metadata)
        return localStorageDrop(`${PREFIX_EDITOR_DRAFT}${agentId}`)
      })()
  if (storageAccountId() !== null && !write.refused)
    putCachedEntry(agentId, { content, cursor })
  else
    deleteCachedEntry(agentId)
}

export function clearDraft(agentId: string): void {
  bumpKeyVersion(agentId)
  const write = localStorageDrop(`${PREFIX_EDITOR_DRAFT}${agentId}`)
  if (storageAccountId() !== null && !write.refused) {
    if (draftCache.has(agentId))
      putCachedEntry(agentId, { content: '', cursor: -1 })
  }
  else {
    deleteCachedEntry(agentId)
  }
}
