import type { StorageEntryWrite } from '~/lib/browserStorage'
import {
  localStorageDrop,
  localStorageLoad,
  localStorageStoreMany,
  onAsyncKeyInvalidated,
  onStorageAccountChange,
  onStorageChanged,
  PREFIX_EDITOR_DRAFT,
  storageAccountId,
} from '~/lib/browserStorage'
import { createBudgetedLru } from '~/lib/mapLru'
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

const draftCache = createBudgetedLru<string, Draft>({
  maxEntries: MAX_DRAFT_CACHE_ENTRIES,
  maxCost: MAX_DRAFT_CACHE_BYTES,
  cost: (_key, draft) => utf8ByteLength(draft.content),
})
const keyVersions = new Map<string, number>()
let cacheEpoch = 0

function bumpKeyVersion(agentId: string): number {
  const next = (keyVersions.get(agentId) ?? 0) + 1
  keyVersions.set(agentId, next)
  return next
}

function putCachedEntry(agentId: string, draft: Draft): void {
  const bytes = utf8ByteLength(draft.content)
  if (bytes > MAX_DRAFT_CACHE_BYTES) {
    // Skip caching oversized drafts so a single huge draft does not evict every
    // other warm entry; drop any prior entry for this key so reads miss to disk.
    draftCache.delete(agentId)
    return
  }
  draftCache.set(agentId, { content: draft.content, cursor: draft.cursor })
}

function clearAllCachedDrafts(): void {
  draftCache.clear()
  keyVersions.clear()
  cacheEpoch++
}

function subscribeAccountLifecycle(): void {
  // `onStorageAccountChange` also delivers `'deleted'` events; registering
  // `onAccountDataDeleted` alongside it would run teardown twice.
  onStorageAccountChange(clearAllCachedDrafts)
  onStorageChanged(onPeerStorageChanged)
}

subscribeAccountLifecycle()

onAsyncKeyInvalidated(PREFIX_EDITOR_DRAFT, (logicalKey) => {
  invalidateDraftCache(logicalKey.slice(PREFIX_EDITOR_DRAFT.length))
})

function onPeerStorageChanged(storedKeys: ReadonlySet<string> | null): void {
  if (storedKeys === null)
    clearAllCachedDrafts()
}

registerTestResetHook(() => {
  clearAllCachedDrafts()
  subscribeAccountLifecycle()
}, 'afterStorageAccount')

/** Read a draft synchronously from the account-scoped LRU cache, or undefined on miss. */
export function getCachedDraft(agentId: string): Draft | undefined {
  const entry = draftCache.get(agentId)
  if (!entry)
    return undefined
  return { content: entry.content, cursor: entry.cursor }
}

/** Evict one key (or the whole cache when `agentId` is omitted) and fence in-flight reads. */
export function invalidateDraftCache(agentId?: string): void {
  if (agentId === undefined) {
    clearAllCachedDrafts()
    return
  }
  bumpKeyVersion(agentId)
  draftCache.delete(agentId)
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
    draftCache.delete(agentId)
}

const draftClearedListeners = new Set<(agentId: string) => void>()

/** Subscribe to local `clearDraft(agentId)` calls (e.g. agent retirement cleanup). */
export function onDraftCleared(listener: (agentId: string) => void): () => void {
  draftClearedListeners.add(listener)
  return () => {
    draftClearedListeners.delete(listener)
  }
}

export function clearDraft(agentId: string): void {
  bumpKeyVersion(agentId)
  const write = localStorageDrop(`${PREFIX_EDITOR_DRAFT}${agentId}`)
  if (storageAccountId() !== null && !write.refused) {
    if (draftCache.has(agentId))
      putCachedEntry(agentId, { content: '', cursor: -1 })
  }
  else {
    draftCache.delete(agentId)
  }
  for (const listener of draftClearedListeners)
    listener(agentId)
}
