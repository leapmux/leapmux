import type { Accessor } from 'solid-js'
import type { RowHeightCache, RowHeightCommitEntry } from './chatRowHeightCache'
import type { ChatRowItem } from './chatRowItem'
import type { AsyncLocalKey } from '~/lib/browserStorage'
import { createEffect, onCleanup, untrack } from 'solid-js'
import { RETAINED_MESSAGE_LIMIT } from '~/generated/contracts/chat-history'
import { localStorageDrop, localStorageLoad, localStorageStore, onStorageAccountChange, PREFIX_CHAT_ROW_HEIGHTS, storageAccountId } from '~/lib/browserStorage'
import { capMapInsertionOrder } from '~/lib/mapLru'
import { fnv1a32Hex } from '~/lib/stringDigest'

/**
 * Reload warm-start for the measured-height cache of the chat rows.
 *
 * Without persistence every reload reopens the chat with no measured row:
 * a hidden copy has to render and measure each loaded row before the row
 * can join the list (see chatRowAdmission). Persisting (id, heightKey digest,
 * height) triples lets a reload adopt the heights at once, so a hidden copy
 * renders only for a row whose content or layout really changed.
 *
 * Correctness model: heights are keyed by the row's full heightKey, which
 * already folds in the content width, the fonts, layout-affecting
 * preferences, and content/UI versions (see ChatView's loadedItems). An
 * entry hydrates only when the digest of the row's LIVE key matches, so a
 * stored height can never be adopted for different content or a different
 * pane width — a mismatch leaves the row unmeasured, and a hidden copy
 * measures it. Keys are long, so only their fnv1a digest is stored; a
 * (astronomically unlikely) collision adopts a wrong warm-start height,
 * which the first read of the mounted row then corrects. Entries that don't
 * match YET (e.g. the pane width hasn't settled, or older history hasn't
 * paginated in) stay pending and are retried whenever the item list changes.
 */

/** One stored row: [message id, heightKey digest, height (px, 2dp)]. */
type StoredRow = [id: string, digest: string, height: number]

/**
 * Stored-payload version. A heightKey encodes the row's CONTENT, width and UI
 * state -- never the stylesheet -- so a layout change keeps every digest valid
 * while making every stored height wrong. Bump this whenever a change to the
 * chat CSS moves row heights, and the next load discards the whole payload
 * instead of hydrating heights that jump the offset map under the scroll anchor
 * until re-measurement heals them.
 *
 * 2: assistant messages and thoughts became full-bleed bands (row borders and
 *    band padding replaced the bubble's border, padding and 85% width cap).
 * 3: the height key became the one exact row revision key (chatRevisionKey.ts),
 *    so every stored digest identifies a key format no code builds any more. The old
 *    payload is discarded on load, never retained as a pending digest a new key
 *    cannot match.
 * 4: the hidden premeasure copy became as wide as the rows. Before, it was as wide as
 *    the 8px step of that width, up to 4px wider or narrower, so a stored height that
 *    it measured is wrong by each line that wrapped differently.
 * 5: the height key holds the exact row width and the fonts of the chat, where it held
 *    the 8px step of the width and no font. No stored digest of version 4 can match a
 *    key again.
 * 6: a tool request row draws its own message alone: no preview of the running call
 *    (a pending row draws it now) and a header of one line. The key of a request row
 *    that held no result revision is unchanged, so a stored height of version 5 could
 *    match it and admit the row at the height of the old drawing.
 * 7: a result row whose request lies outside the loaded window draws no header and no
 *    request side when the transcript draws that request as its own row (see
 *    createRequestRowPresence). Before, it drew both until the page of the request
 *    loaded. Its key is unchanged while the browser does not hold the request, so a
 *    stored height of version 6 could match it and admit the row at the height of the
 *    old drawing.
 * 8: tool extraction selects the block addressed by the stored span. A height
 *    measured from the wrong block can have the same row key as the corrected body.
 * 9: Antigravity changes span columns, question answers, and diff hunks.
 *    These rows can change height while their stored content stays identical.
 * 10: Markdown renders `mermaid` and `carousel` blocks as interactive rich
 *     segments with distinct layout heights from plain `<pre><code>` blocks.
 * 11: IEC units can wrap a Web Fetch summary onto another line.
 * 12: Hidden animated images reserve the playback viewport.
 * 13: Rendered `leapmux:` mention chips add pill padding and inline icons that alter line wrapping.
 */
export const STORED_ROW_HEIGHTS_VERSION = 13

interface StoredRowHeights {
  v: typeof STORED_ROW_HEIGHTS_VERSION
  rows: StoredRow[]
}

/**
 * Storage cap, matching the in-memory window ceiling
 * (RETAINED_MESSAGE_LIMIT): persisting more than the window can
 * ever hold buys nothing.
 */
export const PERSISTED_ROW_HEIGHTS_MAX = RETAINED_MESSAGE_LIMIT

/**
 * Save debounce. Measurements arrive in bursts (a premeasure band, a resize
 * re-measure sweep); one write per quiet second keeps storage traffic
 * negligible while staying well inside "toggle the sidebar then reload".
 */
export const ROW_HEIGHT_SAVE_DEBOUNCE_MS = 1000

export interface RowHeightPersistenceDeps {
  /**
   * Stable per-chat identity for the storage key (the agent id). Undefined
   * disables persistence entirely (nothing loads, nothing saves).
   *
   * STABLE MEANS STABLE FOR THE INSTANCE'S LIFE. The load runs once and its
   * result is adopted with no identity recheck, and `pending` accumulates
   * against this one chat, so an accessor that
   * moved would adopt one chat's heights into another and save them back under
   * the wrong key. `ChatView` satisfies this: `<For>` gives each agent tab its
   * own instance and disposes it rather than re-pointing it.
   */
  storageId: () => string | undefined
  /** The items of the loaded rows: a stored height can admit a row that no hidden copy rendered. */
  loadedItems: Accessor<ChatRowItem[]>
  heights: Pick<RowHeightCache, 'commitAll' | 'snapshot' | 'version' | 'isMeasured'>
  /**
   * Whether the height of the row with `rowId` belongs in the stored heights. The rows of
   * the messages do. A row that exists only for a while, such as the pending row of a
   * running call (see chatPendingRows), does not: no later mount adopts it.
   */
  storesRow: (rowId: string) => boolean
}

function parseStoredRows(raw: unknown): Map<string, { digest: string, height: number }> {
  const pending = new Map<string, { digest: string, height: number }>()
  if (raw === null || typeof raw !== 'object' || (raw as StoredRowHeights).v !== STORED_ROW_HEIGHTS_VERSION)
    return pending
  const rows = (raw as StoredRowHeights).rows
  if (!Array.isArray(rows))
    return pending
  for (const row of rows) {
    if (!Array.isArray(row) || row.length !== 3)
      continue
    const [id, digest, height] = row as unknown[]
    if (typeof id !== 'string' || id.length === 0 || typeof digest !== 'string')
      continue
    if (typeof height !== 'number' || height < 0 || !Number.isFinite(height))
      continue
    pending.set(id, { digest, height })
  }
  return pending
}

// A move between panes can leave one save waiting for the outgoing pane's initial
// read. The incoming pane waits for that save to reach the gateway's write queue.
const heightSavesInProgress = new Map<string, Promise<void>>()

/**
 * Wire height persistence to a height cache. Must be called inside a
 * reactive root (it creates effects and an onCleanup). Loading, hydration
 * retries, and debounced saving all happen internally.
 */
export function createRowHeightPersistence(deps: RowHeightPersistenceDeps): void {
  // Entries loaded from storage that haven't hydrated yet. An entry leaves
  // when it is adopted or superseded by a real measurement; a digest
  // mismatch keeps it pending, because the layout epoch it was measured
  // under may still arrive (width settling, pagination).
  const pending = new Map<string, { digest: string, height: number }>()
  const account = storageAccountId()
  let accountActive = true
  let disposed = false
  let baselineReady = false
  let saveDue = false
  let initialLoad: Promise<StoredRowHeights | undefined> | undefined
  let lastSave: Promise<void> | undefined
  let saveTimer: ReturnType<typeof setTimeout> | undefined

  const storageKey = (id: string): AsyncLocalKey => `${PREFIX_CHAT_ROW_HEIGHTS}${id}`
  const saveIdentity = (id: string): string => JSON.stringify([account, id])

  function clearSaveTimer(): void {
    if (saveTimer !== undefined)
      clearTimeout(saveTimer)
    saveTimer = undefined
  }

  const unsubscribeAccount = onStorageAccountChange(() => {
    accountActive = false
    pending.clear()
    clearSaveTimer()
  })

  const tryAdopt = (items: readonly ChatRowItem[]): void => {
    if (!accountActive || pending.size === 0)
      return
    const adoptable: RowHeightCommitEntry[] = []
    for (const item of items) {
      const entry = pending.get(item.id)
      if (entry === undefined)
        continue
      // A real measurement (visible or premeasure) supersedes the stored
      // warm-start value — retire the entry instead of re-priming.
      if (deps.heights.isMeasured(item)) {
        pending.delete(item.id)
        continue
      }
      // Live key drifted off the stored digest (width/UI/chrome epoch changed): the
      // entry stays pending, because its epoch may still arrive.
      if (fnv1a32Hex(item.heightKey ?? '') !== entry.digest)
        continue
      adoptable.push({
        row: item,
        height: entry.height,
      })
    }
    if (adoptable.length === 0)
      return
    // One version change for the whole batch: one offset-map rebuild instead of one per row.
    const adopted = deps.heights.commitAll(adoptable)
    for (const entry of adoptable) {
      // An entry that the cache did not adopt stays pending, and the next change
      // of the item list tries it again.
      if (adopted === adoptable.length || deps.heights.isMeasured(entry.row))
        pending.delete(entry.row.id)
    }
  }

  function snapshot(): StoredRow[] {
    const rows: StoredRow[] = []
    for (const row of deps.heights.snapshot()) {
      if (deps.storesRow(row.id)) {
        rows.push([
          row.id,
          fnv1a32Hex(row.heightKey ?? ''),
          Math.round(row.height * 100) / 100,
        ])
      }
    }
    return rows
  }

  function saveNow(id: string, rows: readonly StoredRow[], baseline: typeof pending): void {
    // Merge the fresh snapshot OVER the still-pending entries: rows whose
    // layout epoch hasn't matched yet (unpaginated history, unsettled
    // width) must survive the save, or the first post-reload write would
    // clobber everything the reload hadn't re-measured yet.
    const merged = new Map<string, StoredRow>()
    for (const [rowId, entry] of baseline)
      merged.set(rowId, [rowId, entry.digest, entry.height])
    for (const row of rows) {
      // delete+set (not a bare set) so a row that is ALSO still pending moves to
      // the freshly-measured end: a bare set on an existing key keeps its early
      // pending insertion position, which the over-cap slice below would shed
      // BEFORE older measurements -- dropping the newest real geometry.
      merged.delete(row[0])
      merged.set(row[0], row)
    }
    if (merged.size === 0)
      return // never replace stored data with nothing
    // Pending entries were inserted first, so the shared insertion-order cap
    // (mapLru.capMapInsertionOrder) sheds them before it sheds freshly measured
    // rows (the snapshot is LRU-ordered, oldest first), keeping the most recent
    // measurements -- and the eviction limit matches the render and token caches.
    capMapInsertionOrder(merged, PERSISTED_ROW_HEIGHTS_MAX)
    localStorageStore(storageKey(id), {
      v: STORED_ROW_HEIGHTS_VERSION,
      rows: [
        ...merged.values(),
      ],
    } satisfies StoredRowHeights)
  }

  function save(id: string, rows: readonly StoredRow[]): void {
    if (!accountActive || rows.length === 0)
      return
    const identity = saveIdentity(id)
    const previous = heightSavesInProgress.get(identity)
    if (baselineReady && previous === undefined) {
      saveNow(id, rows, pending)
      return
    }
    const write = (async () => {
      try {
        if (previous !== undefined)
          await previous
        if (!accountActive)
          return
        const stored = previous === undefined
          ? await initialLoad
          : await localStorageLoad<StoredRowHeights>(storageKey(id))
        if (accountActive)
          saveNow(id, rows, parseStoredRows(stored))
      }
      catch (error) {
        console.warn('Cannot save chat row heights', error)
      }
    })()
    lastSave = write
    heightSavesInProgress.set(identity, write)
    void write.then(() => {
      if (heightSavesInProgress.get(identity) === write)
        heightSavesInProgress.delete(identity)
    })
  }

  // Load once, as soon as the storage identity is available.
  //
  // The read is ASYNCHRONOUS -- a stored payload is tens of KB, so this family
  // is on the unmirrored tier -- so the effect returns before the rows arrive.
  //
  // ONE LOAD PER INSTANCE IS THE WHOLE CONTRACT, and it rests on `storageId`
  // being stable for the instance's life: `ChatView` passes `() => props.agentId`
  // and is rendered one instance per agent tab by a `<For>`, which binds the id
  // as a constant per row and disposes the pane rather than re-pointing it. A
  // post-await identity recheck would therefore be unreachable code, and keying
  // the latch by id would not be enough on its own to support a changing id:
  // `pending` still holds the previous chat's rows, and the debounced save would
  // write them under the new key. If `storageId` ever becomes movable, both have to
  // move with it.
  createEffect(() => {
    const id = deps.storageId()
    if (id === undefined || initialLoad !== undefined || !accountActive)
      return
    initialLoad = Promise.resolve().then(async () => {
      // A cross-pane move may construct the incoming owner before disposing its
      // predecessor in the same batch. Look for the predecessor after that batch.
      if (!disposed)
        await heightSavesInProgress.get(saveIdentity(id))
      return accountActive
        ? localStorageLoad<StoredRowHeights>(storageKey(id))
        : undefined
    })
    void initialLoad.then((stored) => {
      if (disposed || !accountActive)
        return
      baselineReady = true
      if (stored !== undefined) {
        const rows = parseStoredRows(stored)
        // A payload from an older version parses to nothing. Drop it now rather
        // than leaving it: the read that just returned it also refreshed its
        // expiry, so a chat that never commits a height (one the reader opens and
        // leaves) would keep tens of KB of dead rows alive indefinitely.
        if (rows.size === 0)
          localStorageDrop(storageKey(id))
        for (const [rowId, entry] of rows)
          pending.set(rowId, entry)
      }
      tryAdopt(untrack(deps.loadedItems))
      if (saveDue && saveTimer === undefined) {
        saveDue = false
        save(id, snapshot())
      }
    }).catch((error: unknown) => {
      console.warn('Cannot load chat row heights', error)
    })
  })

  // Retry hydration whenever the item list changes (pagination brings older
  // rows in; the width settling rewrites every heightKey). Everything but
  // the item read is untracked: isMeasured would otherwise subscribe
  // this effect to every commit of a height.
  createEffect(() => {
    const items = deps.loadedItems()
    untrack(() => tryAdopt(items))
  })

  // Debounced save on each change of the cache (measurement commits, hydrations).
  createEffect(() => {
    deps.heights.version()
    const id = untrack(deps.storageId)
    if (id === undefined || !accountActive)
      return
    clearSaveTimer()
    saveTimer = setTimeout(() => {
      saveTimer = undefined
      if (!baselineReady) {
        saveDue = true
        return
      }
      saveDue = false
      save(id, snapshot())
    }, ROW_HEIGHT_SAVE_DEBOUNCE_MS)
  })

  onCleanup(() => {
    disposed = true
    if (saveTimer !== undefined || saveDue) {
      clearSaveTimer()
      // A save was owed — flush it so a tab switch right after a measurement
      // burst doesn't lose the freshest heights.
      const id = untrack(deps.storageId)
      if (id !== undefined && accountActive)
        save(id, snapshot())
    }
    if (lastSave === undefined)
      unsubscribeAccount()
    else
      void lastSave.then(unsubscribeAccount)
  })
}
