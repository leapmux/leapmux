/**
 * The IndexedDB mechanism behind `~/lib/browserStorage`.
 *
 * IMPORTED BY `browserStorage.ts` AND NOTHING ELSE. The gateway stays the one
 * module a caller names, and this one stays free of key names, scopes, tiers and
 * TTL policy: it moves rows, batches writes and carries change notifications
 * between tabs. `src/test-support/storageKeysAreRegistered.test.ts` enforces the
 * single importer.
 *
 * THREE THINGS LIVE HERE.
 *
 * The DATABASE: one table keyed by the whole composed storage key, with an index
 * on expiration so the sweep can select candidates by key. `updateKvTransaction`
 * runs a caller's read-modify-write in one transaction when the rows require
 * an immediate commit.
 *
 * The WRITE-BEHIND QUEUE. The gateway's synchronous accessors cannot await a
 * commit, so a write updates the caller's view immediately and lands here to be
 * flushed. Coalescing is per key and last-write-wins, and one flush is one
 * transaction, which turns a burst -- a preference batch, three relay-id
 * allocations in a tick -- into a single commit. A write reports its own
 * durability, because `persistedSeq` acts on a mark that did not reach disk.
 *
 * The CROSS-TAB TRANSPORT. `localStorage` raised a `storage` event on every
 * write and IndexedDB raises nothing, so a BroadcastChannel carries committed
 * changes to the other tabs. It publishes AFTER the transaction commits, which
 * is what lets a receiver trust the message without re-reading.
 */
import type { Table } from 'dexie'
import type Dexie from 'dexie'
import type { IdbConnection } from './idb'
import { tryCreateBroadcastChannel } from './broadcastChannel'
import { createIdbConnection, IDB_KV_DATABASE_NAME, IDB_TRUST_DATABASE_NAME, isIndexedDbAvailable } from './idb'
import { randomUUID } from './idGenerator'
import { createLogger } from './logger'

const log = createLogger('browserStorageDb')

const DB_NAME = IDB_KV_DATABASE_NAME
const TABLE = 'entries'
/** Dexie names an index by its key path, so this is both. */
const EXPIRES_INDEX = 'e'

/**
 * One stored entry.
 *
 * `v` is structured-cloned rather than JSON, which is why the gateway's envelope
 * is a ROW here instead of a string: it removes a stringify and a parse from
 * every access, and the large families (`chat-row-heights:`, `local-messages:`)
 * are exactly where that cost was worst. It also widens what a value may be --
 * `NaN`, `Infinity`, a `Uint8Array` and a `Map` all round-trip, where JSON
 * flattened or dropped them.
 */
export interface KvRow {
  /** The whole composed storage key, e.g. `leapmux:u:alice:browser-prefs`. */
  k: string
  v: unknown
  /** Expiration, in epoch milliseconds. */
  e: number
}

type KvDb = Dexie & {
  [TABLE]: Table<KvRow, string>
}

const STORES = {
  [TABLE]: `k, ${EXPIRES_INDEX}`,
}

/**
 * Deadline for opening `leapmux-kv` (milliseconds).
 *
 * WebKit's IndexedDB can leave `indexedDB.open` pending without firing
 * success, error, or blocked. Bounding the open lets sign-in and session
 * restore degrade to defaults and evict the wedged attempt so later calls can
 * retry once the storage daemon recovers.
 */
export const KV_OPEN_TIMEOUT_MS = 5_000

const connection = createIdbConnection<KvDb>(DB_NAME, STORES, { openTimeoutMs: KV_OPEN_TIMEOUT_MS })
const trustConnection = createIdbConnection<KvDb>(IDB_TRUST_DATABASE_NAME, STORES, { onSchemaMismatch: 'reject' })

/**
 * Whether the environment reported that it has no IndexedDB at all, or an open
 * that never succeeded. Logged ONCE per page: a line per write would put
 * hundreds on the console for a run where nothing is wrong.
 */
let loggedUnavailable = false
let suspendedForReset = false
let trustSuspendedForReset = false

/** The database, or null when persistence cannot work here. Never rejects. */
async function openKv(): Promise<KvDb | null> {
  if (suspendedForReset)
    return null
  try {
    return isIndexedDbAvailable()
      ? await connection.open()
      : null
  }
  catch (err) {
    reportUnavailable(err)
    return null
  }
}

function reportUnavailable(err: unknown): void {
  if (loggedUnavailable)
    return
  loggedUnavailable = true
  log.debug('browser storage is unavailable; this session runs on defaults', err)
}

// ---------------------------------------------------------------------------
// Reads
// ---------------------------------------------------------------------------

/**
 * A read that answers EMPTY rather than rejecting.
 *
 * Every read here is a cache lookup whose miss is already a defined outcome, and
 * the failures it can meet are not the caller's to handle: a version change
 * closes the connection mid-read, and a quota or a corrupt profile fails
 * the open. Rejecting would push a rejection into `loadDraft` and its
 * neighbours, none of which can do anything but treat it as a miss anyway.
 */
async function readOrEmpty<T>(body: (db: KvDb) => Promise<T>, empty: T): Promise<T> {
  const db = await openKv()
  if (!db)
    return empty
  try {
    return await body(db)
  }
  catch (err) {
    reportUnavailable(err)
    return empty
  }
}

/** The rows for `keys` that exist, in no particular order. */
export async function readKvRows(keys: readonly string[]): Promise<KvRow[]> {
  if (keys.length === 0)
    return []
  return readOrEmpty(async db => (await db[TABLE].bulkGet([...keys]))
    .filter((row): row is KvRow => row !== undefined), [])
}

/**
 * Every row whose key starts with `prefix`.
 *
 * A bound range over the primary key, so it visits only the matching rows. The
 * gateway issues one of these per mirrored prefix family rather than one scan of
 * the whole account, which is what keeps the unbounded families off the
 * sign-in path.
 */
export async function readKvPrefix(prefix: string): Promise<KvRow[]> {
  return readOrEmpty(db => db[TABLE].where('k').startsWith(prefix).toArray(), [])
}

/**
 * Read exact `keys` and every row matching any of `prefixes` in one readonly
 * IndexedDB transaction. Used by startup sync hydration to avoid opening one
 * transaction per prefix family.
 *
 * Null when the database cannot answer, which is not the same as no rows: the
 * hydration must not read a failed read as an account that never deleted its data.
 */
export async function readKvKeysAndPrefixes(
  keys: readonly string[],
  prefixes: readonly string[],
): Promise<KvRow[] | null> {
  if (keys.length === 0 && prefixes.length === 0)
    return []
  return readOrEmpty<KvRow[] | null>(db => db.transaction('r', db[TABLE], async () => {
    const [exact, ...families] = await Promise.all([
      keys.length > 0
        ? db[TABLE].bulkGet([...keys])
        : Promise.resolve([]),
      ...prefixes.map(prefix => db[TABLE].where('k').startsWith(prefix).toArray()),
    ])
    const rows: KvRow[] = []
    for (const row of exact) {
      if (row !== undefined)
        rows.push(row)
    }
    for (const family of families)
      rows.push(...family)
    return rows
  }), null)
}

/** One row, or undefined. */
export async function readKvRow(key: string): Promise<KvRow | undefined> {
  return readOrEmpty<KvRow | undefined>(db => db[TABLE].get(key), undefined)
}

/** Reject a read failure so a caller can distinguish it from a missing row. */
export async function readKvRowStrict(key: string): Promise<KvRow | undefined> {
  const db = await openKv()
  if (db === null)
    throw new Error('Browser storage is unavailable.')
  return db[TABLE].get(key)
}

// ---------------------------------------------------------------------------
// Strict transactions
// ---------------------------------------------------------------------------

/** Row access inside one strict transaction. */
export interface KvRowTransaction {
  get: (key: string) => Promise<KvRow | undefined>
  put: (row: KvRow) => Promise<void>
  delete: (key: string) => Promise<void>
  /** The keys that start with `prefix`. It reads no value. */
  keysWithPrefix: (prefix: string) => Promise<string[]>
}

/**
 * Run `body` as ONE read-write transaction over the rows it lists.
 *
 * Strict where `readOrEmpty` is forgiving: an unavailable database, a failed
 * open and a failed request all REJECT, because the callers here decide trust
 * and must not read a failure as an empty store. A `get` that finds no row
 * resolves undefined, which is a confirmed absence and not a failure -- the
 * distinction those callers draw.
 *
 * The body may await only this transaction's own `get` / `put` / `delete`.
 * Dexie commits a transaction while its promise chain leaves the database, so
 * an unrelated await between two row operations loses the transaction -- and
 * with it the atomicity the caller asked for.
 *
 * A thrown error aborts the transaction and propagates: nothing the body wrote
 * survives, which is what makes a compare-and-swap check inside `body` a real
 * check rather than a hopeful one.
 */
export async function updateKvTransaction<T>(body: (tx: KvRowTransaction) => Promise<T>, signal?: AbortSignal): Promise<T> {
  if (suspendedForReset)
    throw new Error('Browser storage is resetting.')
  return updateTransaction(connection, body, signal)
}

/** Strict transaction in the authoritative Worker-trust database. */
export async function updateTrustTransaction<T>(body: (tx: KvRowTransaction) => Promise<T>, signal?: AbortSignal): Promise<T> {
  if (trustSuspendedForReset)
    throw new Error('Trusted Worker key storage is resetting.')
  return updateTransaction(trustConnection, body, signal)
}

/** Direct trust-row access for corruption and schema tests only. */
export async function writeTrustRowForTests(row: KvRow): Promise<void> {
  await updateTrustTransaction(async tx => tx.put(row))
}

export async function readTrustRowForTests(key: string): Promise<KvRow | undefined> {
  return updateTrustTransaction(async tx => tx.get(key))
}

async function updateTransaction<T>(
  target: IdbConnection<KvDb>,
  body: (tx: KvRowTransaction) => Promise<T>,
  signal?: AbortSignal,
): Promise<T> {
  signal?.throwIfAborted()
  let abort: (() => void) | undefined
  try {
    if (!isIndexedDbAvailable())
      throw new Error('Browser storage is unavailable.')
    const db = await target.open()
    signal?.throwIfAborted()
    return await db.transaction('rw', db[TABLE], async (transaction) => {
      signal?.throwIfAborted()
      const nativeTransaction = transaction.idbtrans
      abort = () => {
        try {
          nativeTransaction.abort()
        }
        catch (err) {
          // IndexedDB may enter commit before Dexie receives its completion
          // event. Let the native outcome settle Dexie's transaction.
          if (!(err instanceof DOMException) || err.name !== 'InvalidStateError')
            throw err
        }
      }
      signal?.addEventListener('abort', abort, { once: true })
      const tx: KvRowTransaction = {
        get: key => db[TABLE].get(key),
        async put(row) {
          signal?.throwIfAborted()
          await db[TABLE].put(row)
        },
        async delete(key) {
          signal?.throwIfAborted()
          await db[TABLE].delete(key)
        },
        keysWithPrefix: prefix => db[TABLE].where('k').startsWith(prefix).primaryKeys(),
      }
      const result = await body(tx)
      signal?.throwIfAborted()
      return result
    })
  }
  catch (err) {
    signal?.throwIfAborted()
    throw err
  }
  finally {
    if (abort)
      signal?.removeEventListener('abort', abort)
  }
}

// ---------------------------------------------------------------------------
// The write fence
// ---------------------------------------------------------------------------

/**
 * What stops a write whose rows somebody deleted for good in the meantime, also
 * when another tab deleted them and this tab does not know it yet.
 *
 * The gateway identifies, for each written key, a MARKER row. The deletion puts
 * that row in its own transaction, and a batch commits nothing while the marker
 * of one of its keys exists. IndexedDB runs the read-write transactions over one
 * table one after the other, across all tabs. So a batch before the deletion
 * loses its rows to it, and a batch after it finds the marker.
 */
export interface KvWriteFence {
  /** The marker that refuses a write of `key`, or null when nothing refuses it. */
  readonly markerFor: (key: string) => string | null
  /** A batch found `marker`, so none of its writes landed. */
  readonly onRefused: (marker: string) => void
}

let writeFence: KvWriteFence | null = null

/** Install the one fence. The gateway does this when it loads. */
export function setKvWriteFence(fence: KvWriteFence): void {
  writeFence = fence
}

class FencedWriteError extends Error {
  readonly marker: string
  constructor(marker: string) {
    super(`the row "${marker}" refuses these writes`)
    this.name = 'FencedWriteError'
    this.marker = marker
  }
}

/** The markers that can refuse this batch. A deletion needs none: it brings nothing back. */
function fenceMarkersFor(batch: Map<string, PendingOp>): Set<string> {
  const markers = new Set<string>()
  for (const [key, op] of batch) {
    const marker = op.kind === 'delete'
      ? null
      : writeFence?.markerFor(key) ?? null
    if (marker !== null)
      markers.add(marker)
  }
  return markers
}

// ---------------------------------------------------------------------------
// The write-behind queue
// ---------------------------------------------------------------------------

/**
 * The durability of one write.
 *
 * An OBJECT rather than a bare promise, because nearly every call site ignores
 * the result and a returned promise would make each of them a floating promise.
 * The one caller that acts on it (`persistedSeq`, whose mark wedges a relay if
 * it does not survive the reload) reaches through `.durable`.
 *
 * `durable` never rejects. A refused write resolves false and the queue reports
 * the failure.
 */
export interface StorageWrite {
  readonly durable: Promise<boolean>
  /** True when the gateway refused the write synchronously before queuing it. */
  readonly refused?: boolean
}

/** A write that is already settled, for the paths that never reach the queue. */
export const REFUSED_WRITE: StorageWrite = {
  durable: Promise.resolve(false),
  refused: true,
}

export interface KvWriteOptions {
  /**
   * Tell the other tabs once this commits. Only the gateway's mirrored tier
   * sets it: no other tab holds a copy of an unmirrored key, and publishing one
   * would put a user's draft prose on a channel every tab receives.
   */
  readonly publish: boolean
  /**
   * Merge as a HIGH-WATER MARK: a smaller number never overwrites a larger one.
   *
   * For the relay sequence marks. Two tabs flushing concurrently would otherwise
   * let the slower tab's smaller mark win the row, and the next reload would
   * seed below the owner the still-live sidecar holds -- the exact wedge
   * `persistedSeq` exists to prevent, arriving through the write path.
   * IndexedDB serializes the transaction, so the compare and the write inside it
   * are atomic; localStorage could not have offered this at all.
   */
  readonly monotonic?: boolean
}

interface PendingCommon {
  readonly publish: boolean
  /**
   * Every write that this op superseded, plus this one's own.
   *
   * A FLAT LIST, not a chain of wrapped callbacks. Each superseded write must
   * settle on the one commit that stored the later value -- three relay ids
   * minted in one tick collapse to a single put of the largest and three
   * successes -- but nesting one callback inside the next retains every
   * superseded op, and its whole row, until the chain unwinds.
   */
  readonly settles: Array<(ok: boolean) => void>
}

type KvTransform = (row: KvRow | undefined) => KvRow | undefined
interface TransformResult { row: KvRow | undefined }

type PendingOp
  = | (PendingCommon & { kind: 'put', row: KvRow, monotonic: boolean, replacesDelete: boolean })
    | (PendingCommon & { kind: 'delete', key: string })
    | (PendingCommon & {
      kind: 'transform'
      key: string
      transforms: KvTransform[]
      settleRow: (result: TransformResult | undefined, apply: KvTransform) => void
    })

let pending = new Map<string, PendingOp>()
let flushScheduled = false
/**
 * Batches `runFlush` swapped out of `pending` and has not settled yet, in
 * dispatch order (oldest first).
 *
 * Held here because the swap happens BEFORE the first await, so a reset that
 * lands mid-flush can settle every `durable` promise, and readers can see
 * queued or in-flight writes while their transactions are running.
 */
const inFlightBatches: Array<Map<string, PendingOp>> = []
const inFlightPromises = new Set<Promise<void>>()
/**
 * FIFO tail promise serializing post-transaction settlement across concurrent
 * hot-path batches so a later batch that fails early cannot settle before an
 * earlier batch commits and be overwritten by the earlier batch's mirror update.
 */
let settlementTail: Promise<void> = Promise.resolve()
/**
 * Count of in-flight batches still awaiting `openKv()` before creating their
 * `IDBTransaction`. While non-zero, newer batches wait instead of opening a
 * transaction ahead of an earlier cold-opening batch.
 */
let awaitingOpen = 0
/** Bumped by `resetKvForTests`, so a flush it abandoned cannot settle or publish. */
let resetGeneration = 0
/**
 * Bumped by every enqueue, so a reader can tell that SOMETHING was written while
 * it was awaiting.
 *
 * A single counter rather than one per key: it is only ever used to decide
 * whether a read's own housekeeping is still safe to issue, and that decision
 * has to be conservative anyway. A per-key map would also grow with the key set.
 */
let writeEpoch = 0

/** Settle every write an op stands for. */
function settleOp(op: PendingOp, ok: boolean): void {
  for (const settle of op.settles)
    settle(ok)
}

/**
 * Forget the queued writes of the keys that `matches` accepts. Their durability
 * settles false. A batch that already started keeps its writes; await
 * `flushKvWrites` for those.
 */
export function dropPendingKvWrites(matches: (key: string) => boolean): void {
  for (const [key, op] of pending) {
    if (!matches(key))
      continue
    pending.delete(key)
    settleOp(op, false)
  }
}

/**
 * Queue `op` for `key`, superseding whatever was queued for it.
 *
 * The superseded op's durability is carried into the winner's settle list, so
 * both resolve on the one commit that stored the later value.
 */
function enqueue(
  key: string,
  build: (settles: Array<(ok: boolean) => void>, superseded: PendingOp | undefined) => PendingOp,
): StorageWrite {
  if (suspendedForReset)
    return REFUSED_WRITE
  let settle!: (ok: boolean) => void
  const durable = new Promise<boolean>((resolve) => {
    settle = resolve
  })
  const superseded = pending.get(key)
  const settles = superseded === undefined
    ? [settle]
    : [...superseded.settles, settle]
  writeEpoch++
  pending.set(key, build(settles, superseded))
  scheduleFlush()
  return { durable }
}

export function enqueueKvPut(row: KvRow, opts: KvWriteOptions): StorageWrite {
  return enqueue(row.k, (settles, superseded) => {
    const replacesDelete = superseded !== undefined
      && (superseded.kind === 'delete' || (superseded.kind === 'put' && superseded.replacesDelete))
    return {
      kind: 'put',
      row,
      publish: opts.publish,
      // A put that supersedes a pending delete replaces the row. Later puts in
      // the same batch retain that replacement policy until the batch commits.
      //
      // A corrupt high-water mark can exceed every replacement from a fresh
      // sequence. A later put must not restore the comparison that would reject
      // the reset. Once this batch commits, a new batch applies its own merge policy.
      monotonic: opts.monotonic === true
        && (superseded === undefined || (superseded.kind === 'put' && superseded.monotonic)),
      replacesDelete,
      settles,
    }
  })
}

export function enqueueKvDelete(key: string, opts: KvWriteOptions): StorageWrite {
  return enqueue(key, settles => ({
    kind: 'delete',
    key,
    publish: opts.publish,
    settles,
  }))
}

/**
 * Apply a change to the durable row in the write transaction. The mirror uses
 * the same transform for optimistic reads. Callers must use transforms for
 * every write to a key managed this way.
 */
export function enqueueKvTransform(
  key: string,
  apply: KvTransform,
  opts: KvWriteOptions,
  settleRow: (result: TransformResult | undefined, apply: KvTransform) => void,
): StorageWrite {
  return enqueue(key, (settles, superseded) => {
    if (superseded !== undefined && superseded.kind !== 'transform')
      throw new Error(`Mixed storage write strategies for ${key}`)
    const transforms = superseded?.transforms ?? []
    transforms.push(apply)
    return {
      kind: 'transform',
      key,
      transforms,
      settleRow,
      publish: opts.publish || superseded?.publish === true,
      settles,
    }
  })
}

function applyTransforms(transforms: readonly KvTransform[], row: KvRow | undefined): KvRow | undefined {
  return transforms.reduce((current, apply) => apply(current), row)
}

export function applyKvPendingTransforms(key: string, row: KvRow | undefined): KvRow | undefined {
  for (const batch of [...inFlightBatches, pending]) {
    const op = batch.get(key)
    if (op?.kind === 'transform')
      row = applyTransforms(op.transforms, row)
  }
  return row
}

/**
 * What is queued for `key`, so a read issued before the flush sees it.
 *
 * The synchronous tier does not need this -- the gateway's mirror already
 * answers a read-after-write in the same tick -- but the ASYNCHRONOUS tier has
 * no mirror, and two of its callers do a read-modify-write over a list. Without
 * this they would read the value the pending write is about to replace.
 */
export function peekKvPending(key: string): { row: KvRow } | { removed: true } | undefined {
  // The IN-FLIGHT batches count too. `runFlush` swaps them out of `pending`
  // before its first await, so between that swap and the commit a write is in
  // neither `pending` nor the database -- and a reader that missed it would
  // answer with the row it is about to replace.
  let op = pending.get(key)
  if (op === undefined) {
    for (let i = inFlightBatches.length - 1; i >= 0; i--) {
      const candidate = inFlightBatches[i]!.get(key)
      if (candidate !== undefined) {
        op = candidate
        break
      }
    }
  }
  if (op === undefined || op.kind === 'transform')
    return undefined
  return op.kind === 'put'
    ? { row: op.row }
    : { removed: true }
}

/**
 * Latest queued or in-flight non-transform operation per key, for merging into
 * a freshly hydrated mirror.
 */
export function listKvPendingForMirror(): Array<{ key: string, op: { row: KvRow, monotonic: boolean } | { removed: true } }> {
  const latest = new Map<string, { row: KvRow, monotonic: boolean } | { removed: true }>()
  const record = (batch: Map<string, PendingOp>) => {
    for (const [key, op] of batch) {
      if (op.kind === 'transform')
        continue
      latest.set(key, op.kind === 'put'
        ? { row: op.row, monotonic: op.monotonic }
        : { removed: true })
    }
  }
  for (const batch of inFlightBatches)
    record(batch)
  record(pending)
  return Array.from(latest, ([key, op]) => ({ key, op }))
}

/**
 * How many writes this tab has enqueued. For a reader that must know whether one
 * landed while it was awaiting.
 */
export function kvWriteEpoch(): number {
  return writeEpoch
}

/**
 * Run one flush on the next microtask.
 *
 * A microtask rather than a timer, so a burst inside one turn -- a preference
 * batch, a `batch()` of device-tier seeds -- becomes one transaction while the
 * transaction still starts in the same task window. The window in which an
 * unload loses a write is therefore one IndexedDB round trip, not a debounce
 * interval.
 */
function scheduleFlush(): void {
  if (flushScheduled || inFlightPromises.size > 0)
    return
  flushScheduled = true
  queueMicrotask(() => {
    flushScheduled = false
    void runFlush()
  })
}

interface BatchResult {
  landed: Set<string>
  transformed: Map<string, TransformResult>
}

/**
 * Synchronously open a native read-write transaction when the database is
 * already warm and no earlier cold open is in flight. Returns `null` if the
 * caller must fall back to the async cold-open path.
 */
function tryOpenHotTransaction(): IDBTransaction | null {
  if (awaitingOpen !== 0)
    return null
  const hotDb = connection.peek()
  if (hotDb === null)
    return null
  try {
    return hotDb.backendDB().transaction(TABLE, 'readwrite')
  }
  catch {
    return null
  }
}

function runFlush(preOpenedTx?: IDBTransaction): Promise<void> {
  if ((preOpenedTx === undefined && inFlightPromises.size > 0) || pending.size === 0)
    return Promise.resolve()
  // Swapped out before the first await, so writes issued while this batch is in
  // flight accumulate into a fresh map and are flushed in order rather than
  // being lost or half-applied.
  const batch = pending
  pending = new Map()
  // Published so a reset can settle this batch and readers see in-flight ops.
  inFlightBatches.push(batch)

  const generation = resetGeneration
  const removeInFlightBatch = () => {
    const idx = inFlightBatches.indexOf(batch)
    if (idx !== -1)
      inFlightBatches.splice(idx, 1)
  }

  // Hot path: synchronously open a native IDBTransaction with zero await hops
  // when the database is already open and no earlier cold open is pending.
  const hotTx = preOpenedTx ?? tryOpenHotTransaction()
  const hotPromise = hotTx !== null
    ? applyBatchOnTransaction(hotTx, batch)
    : null

  // Chain settlement strictly in dispatch order so a later concurrent hot batch
  // that fails early waits for earlier batches to settle before running
  // `settleRow` and publishing.
  const previousSettlement = settlementTail
  let resolveSettlement!: () => void
  const thisSettlement = new Promise<void>((resolve) => {
    resolveSettlement = resolve
  })
  settlementTail = thisSettlement

  async function executeBatch(): Promise<void> {
    let result: BatchResult | undefined
    let refusedBy: string | undefined
    try {
      let batchPromise = hotPromise
      try {
        if (batchPromise === null) {
          awaitingOpen++
          let db: KvDb | null
          try {
            db = await openKv()
          }
          finally {
            if (generation === resetGeneration)
              awaitingOpen--
          }
          // The queue was reset while this batch was opening. `resetKvForTests`
          // settled its ops and its database is not this one's, so it must not report.
          if (generation !== resetGeneration)
            return
          if (db !== null)
            batchPromise = applyBatchOnTransaction(db.backendDB().transaction(TABLE, 'readwrite'), batch)
        }
        if (batchPromise !== null)
          result = await batchPromise
      }
      catch (err) {
        if (generation === resetGeneration) {
          if (err instanceof FencedWriteError) {
            refusedBy = err.marker
          }
          else {
            reportWriteFailure([
              ...batch.keys(),
            ], err)
          }
        }
      }
      await previousSettlement
      if (generation !== resetGeneration)
        return
      // The committed transforms are now part of the mirror's base row.
      // Remove only this batch so optimistic reads replay remaining batches.
      removeInFlightBatch()
      for (const op of batch.values()) {
        if (op.kind === 'transform') {
          try {
            op.settleRow(result?.transformed.get(op.key), row => applyTransforms(op.transforms, row))
          }
          catch (err) {
            log.warn(`browser storage settle callback failed for ${op.key}`, err)
          }
        }
        settleOp(op, result !== undefined)
      }
      if (result !== undefined) {
        try {
          publishCommitted(batch, result.landed)
        }
        catch (err) {
          log.warn('browser storage broadcast publish failed', err)
        }
      }
      // After the settling, so the gateway sees no operation of this batch in flight.
      if (refusedBy !== undefined)
        writeFence?.onRefused(refusedBy)
    }
    finally {
      resolveSettlement()
    }
  }

  let resolveFlush!: () => void
  const flushPromise = new Promise<void>((resolve) => {
    resolveFlush = resolve
  })
  inFlightPromises.add(flushPromise)
  void executeBatch().finally(() => {
    if (generation === resetGeneration) {
      removeInFlightBatch()
      inFlightPromises.delete(flushPromise)
      if (pending.size > 0 && inFlightPromises.size === 0)
        scheduleFlush()
    }
    resolveFlush()
  })
  return flushPromise
}

/**
 * Execute one batch on a native read-write `IDBTransaction`.
 *
 * Shared by both the zero-await hot path and the post-`openKv()` cold path so
 * all four op kinds share identical merge, rollback, and error semantics.
 */
function applyBatchOnTransaction(tx: IDBTransaction, batch: Map<string, PendingOp>): Promise<BatchResult> {
  const landed = new Set<string>()
  const transformed = new Map<string, TransformResult>()
  return new Promise<BatchResult>((resolve, reject) => {
    let settled = false
    const fail = (err: unknown) => {
      if (settled)
        return
      settled = true
      try {
        tx.abort()
      }
      catch {}
      reject(err)
    }

    tx.oncomplete = () => {
      if (settled)
        return
      settled = true
      resolve({ landed, transformed })
    }
    tx.onerror = () => {
      fail(tx.error ?? new Error('IndexedDB transaction failed'))
    }
    tx.onabort = () => {
      fail(tx.error ?? new Error('IndexedDB transaction aborted'))
    }

    let hasAsyncRead = false
    try {
      const store = tx.objectStore(TABLE)
      // The fence, stated so that it needs no callback: `add` fails when the marker
      // exists, and a request that fails aborts its transaction. When the marker
      // does not exist, the delete removes the row that `add` just made. A `get` and
      // a decision in its callback cannot do this. The batch of a page that unloads
      // commits before any callback runs (see `commit` below), and a batch that
      // waited for one would lose the last edits of the page.
      for (const marker of fenceMarkersFor(batch)) {
        const req = store.add({ k: marker, v: null, e: 0 } satisfies KvRow)
        req.onerror = () => fail(req.error?.name === 'ConstraintError'
          ? new FencedWriteError(marker)
          : req.error ?? new Error('IndexedDB add failed'))
        store.delete(marker)
      }
      for (const op of batch.values()) {
        if (op.kind === 'delete') {
          const req = store.delete(op.key)
          req.onerror = () => fail(req.error ?? new Error('IndexedDB delete failed'))
          landed.add(op.key)
          continue
        }
        if (op.kind === 'transform') {
          hasAsyncRead = true
          const req = store.get(op.key)
          req.onerror = () => fail(req.error ?? new Error('IndexedDB get failed'))
          req.onsuccess = () => {
            try {
              const current = req.result as KvRow | undefined
              const next = applyTransforms(op.transforms, current)
              transformed.set(op.key, { row: next })
              if (next !== current) {
                landed.add(op.key)
                const writeReq = next === undefined
                  ? store.delete(op.key)
                  : store.put(next)
                writeReq.onerror = () => fail(writeReq.error ?? new Error('IndexedDB write failed'))
              }
            }
            catch (err) {
              fail(err)
            }
          }
          continue
        }
        if (op.monotonic) {
          hasAsyncRead = true
          const req = store.get(op.row.k)
          req.onerror = () => fail(req.error ?? new Error('IndexedDB get failed'))
          req.onsuccess = () => {
            try {
              const existing = req.result as KvRow | undefined
              // Already at or past this mark: the stored state is what the caller
              // wanted, so the write SUCCEEDS while writing nothing. It is not
              // published either -- another tab holding the larger value must not be
              // told to move back to this one.
              if (
                typeof existing?.v === 'number'
                && !Number.isNaN(existing.v)
                && typeof op.row.v === 'number'
                && (Number.isNaN(op.row.v) || existing.v >= op.row.v)
              ) {
                return
              }
              landed.add(op.row.k)
              const putReq = store.put(op.row)
              putReq.onerror = () => fail(putReq.error ?? new Error('IndexedDB put failed'))
            }
            catch (err) {
              fail(err)
            }
          }
          continue
        }
        const req = store.put(op.row)
        req.onerror = () => fail(req.error ?? new Error('IndexedDB put failed'))
        landed.add(op.row.k)
      }
      // Calling commit() synchronously when monotonic or transform reads are
      // still pending causes InvalidStateError inside req.onsuccess.
      if (!hasAsyncRead && typeof tx.commit === 'function')
        tx.commit()
    }
    catch (err) {
      fail(err)
    }
  })
}

/**
 * Report a batch that failed, and continue.
 *
 * A failed write is not an error a caller can act on, so it stays swallowed. But
 * a REFUSAL must not be silent: the usual cause is the storage quota, and the
 * symptom a user reports is "my preferences stop saving" with nothing anywhere
 * to point at the cause.
 */
function reportWriteFailure(keys: readonly string[], err: unknown): void {
  log.warn(`browser storage write failed for ${keys.join(', ')}; the values are not persisted`, err)
}

/** Wait for every queued write to reach disk. For `pagehide`, `visibilitychange`, and tests. */
export async function flushKvWrites(): Promise<void> {
  // A loop rather than one await: settling a batch can schedule the next one,
  // and a caller that asked for durability means all of it. On a warm
  // connection with no cold open in flight, pending writes dispatch
  // synchronously before the first await even if an earlier batch's native
  // transaction is already open. While a cold open is in flight
  // (`awaitingOpen > 0`), wait for it before starting newer work so a newer
  // batch cannot open its transaction ahead of the earlier batch.
  while (pending.size > 0 || inFlightPromises.size > 0) {
    if (inFlightPromises.size > 0) {
      if (pending.size > 0) {
        const hotTx = tryOpenHotTransaction()
        if (hotTx !== null) {
          void runFlush(hotTx)
          continue
        }
      }
      await Promise.all([...inFlightPromises])
    }
    else {
      await runFlush()
    }
  }
}

// ---------------------------------------------------------------------------
// The sweep
// ---------------------------------------------------------------------------

/**
 * Delete every expired row, plus -- when `checkRegistrations` is set -- every row
 * `isRegistered` rejects. Resolves the keys that were deleted, so the gateway
 * can drop them from its mirror and tell the other tabs.
 *
 * The expiration index lists candidates by key. The sweep reads a row's value
 * only when its policy requires validation before deletion.
 *
 * THE REGISTRATION PASS IS NOT ON THE HOURLY CADENCE, because it cannot be
 * bounded the way expiry can. Its predicate is a property of the KEY, and a
 * registered key is `leapmux:u:<any user id>:<name>` -- the account segment is
 * an open set, so no fixed range describes "registered" and the walk has to
 * visit every primary key in the table. That table holds the unbounded families
 * the tier split exists for, times every account that ever signed in on this
 * profile, and the walk runs inside the same `rw` transaction the write queue
 * needs. What it looks for only changes when a deploy changes the registry, so
 * the gateway runs it ONCE per page and leaves the hourly timer on the
 * index-bounded expiry arm.
 *
 * `isExemptFromExpiry` shields a row the expiry branch must never take even when
 * its expiration has passed. The gateway keeps exactly one such row -- the key
 * pin removal revision, which is nonexpiring by policy -- so a corrupted or
 * foreign expiration on it cannot reset a revision that pending pin commits
 * validate against. `expiryValidatorForKey` selects rows whose value must pass
 * validation before expiry can delete it. Other expiry candidates require only
 * their primary keys.
 */
export async function sweepKv(
  now: number,
  isRegistered: (key: string) => boolean,
  opts: {
    checkRegistrations: boolean
    isExemptFromExpiry?: (key: string) => boolean
    expiryValidatorForKey?: (key: string) => ((row: KvRow) => boolean) | undefined
  },
): Promise<string[]> {
  if (suspendedForReset)
    return []
  return sweepConnection(connection, now, isRegistered, opts, false)
}

/** Sweep authoritative trust rows without sharing a transaction with preferences. */
export async function sweepTrustKv(
  now: number,
  isRegistered: (key: string) => boolean,
  opts: {
    checkRegistrations: boolean
    isExemptFromExpiry?: (key: string) => boolean
    expiryValidatorForKey?: (key: string) => ((row: KvRow) => boolean) | undefined
  },
): Promise<string[]> {
  if (trustSuspendedForReset)
    return []
  return sweepConnection(trustConnection, now, isRegistered, opts, true)
}

async function sweepConnection(
  target: IdbConnection<KvDb>,
  now: number,
  isRegistered: (key: string) => boolean,
  opts: {
    checkRegistrations: boolean
    isExemptFromExpiry?: (key: string) => boolean
    expiryValidatorForKey?: (key: string) => ((row: KvRow) => boolean) | undefined
  },
  strict: boolean,
): Promise<string[]> {
  let db: KvDb | null
  try {
    db = isIndexedDbAvailable()
      ? await target.open()
      : null
  }
  catch (err) {
    if (strict)
      throw err
    reportUnavailable(err)
    return []
  }
  if (!db)
    return []
  const deleted: string[] = []
  try {
    await db.transaction('rw', db[TABLE], async () => {
      const table = db[TABLE]
      const expired = await table.where(EXPIRES_INDEX).below(now).primaryKeys()
      const victims = new Set(opts.checkRegistrations
        ? (await table.toCollection().primaryKeys()).filter(key => !isRegistered(key))
        : [])
      for (const key of expired) {
        if (opts.isExemptFromExpiry?.(key))
          continue
        const validate = opts.expiryValidatorForKey?.(key)
        if (validate !== undefined) {
          const row = await table.get(key)
          if (row === undefined || !validate(row))
            continue
        }
        victims.add(key)
      }
      if (victims.size === 0)
        return
      await table.bulkDelete([...victims])
      deleted.push(...victims)
    })
  }
  catch (err) {
    if (strict)
      throw err
    log.warn('browser storage sweep failed; the rows are left for the next attempt', err)
    return []
  }
  return deleted
}

// ---------------------------------------------------------------------------
// The cross-tab transport
// ---------------------------------------------------------------------------

const CHANNEL_NAME = 'leapmux:browser-storage'

/**
 * A key-only change: the identified row changed, and the receiver must re-read it
 * rather than trust a value in the message.
 *
 * For the pin rows, whose values never travel on the channel: a hint identifies the
 * stored key and carries no pin bytes. See `publishKvInvalidations`.
 */
export interface KeyInvalidationChange { readonly k: string, readonly invalidate: true }

/** One committed change, as another tab receives it. */
export type StorageChange
  = | { readonly k: string, readonly v: unknown, readonly e: number, readonly replace?: true }
    | { readonly k: string, readonly removed: true }
    | KeyInvalidationChange

/**
 * One tab's committed change set.
 *
 * `changes: null` means "re-read everything": the store was cleared or rebuilt,
 * and no list of keys would describe it. It is the `event.key === null` of the
 * `storage` event this replaced, and the same subscriber branch answers for it.
 *
 * NO SENDER IN THIS BUILD PRODUCES IT, and the receiver stays total over it
 * anyway. A BroadcastChannel carries messages between tabs that may be running
 * DIFFERENT builds -- an older tab left open, a newer one after a deploy -- so
 * a receiver that handled only the shapes its own build sends would break on
 * the first one that adds a case. Dropping the branch also drops the only
 * answer to a whole-store change, which is the case with the widest blast
 * radius.
 */
export interface StorageBroadcast {
  /** The sending tab's instance id, so a tab ignores its own echo. */
  readonly from: string
  readonly changes: readonly StorageChange[] | null
}

/**
 * This tab's identity on the channel.
 *
 * `~/lib/idGenerator`'s `randomUUID` falls back to `crypto.getRandomValues`
 * rather than to `Math.random`, so the id stays RFC 4122 shaped wherever
 * `crypto.randomUUID` is absent.
 */
const instanceId = randomUUID()

type BroadcastListener = (changes: readonly StorageChange[] | null) => void

const broadcastListeners = new Set<BroadcastListener>()

/**
 * The channel, or null where there is none.
 *
 * `tryCreateBroadcastChannel` owns the two ways it can be absent, including the
 * embedded webviews that expose the constructor and then refuse to construct one.
 * Without a channel there is no cross-tab sync and nothing else changes, which
 * is a strict subset of what the `storage` event gave and affects exactly one consumer.
 */
const channel: BroadcastChannel | null = tryCreateBroadcastChannel(
  CHANNEL_NAME,
  (reason, err) => log.debug(`${reason}; browser-storage changes will not cross tabs`, err),
)

if (channel !== null) {
  channel.onmessage = (event: MessageEvent<StorageBroadcast>) => {
    const message = event.data
    if (!message || message.from === instanceId)
      return
    for (const listener of broadcastListeners) {
      try {
        listener(message.changes)
      }
      catch (err) {
        log.warn('browser storage broadcast listener failed', err)
      }
    }
  }
}

/**
 * This tab's id on the channel. FOR TESTS ONLY.
 *
 * A BroadcastChannel bus is shared by every test FILE in one process, and the
 * channel name is a module constant, so a sibling file's writes arrive at any
 * listener a test opens. Matching `from` against this is what lets a case assert
 * what THIS module instance published rather than what the process did.
 */
export function kvInstanceIdForTests(): string {
  return instanceId
}

/** Run `listener` when ANOTHER tab commits a published change. Returns the unsubscribe. */
export function onKvBroadcast(listener: BroadcastListener): () => void {
  broadcastListeners.add(listener)
  return () => broadcastListeners.delete(listener)
}

/** Tell the other tabs about a set of committed deletions (the sweep's). */
export function publishKvRemovals(keys: readonly string[]): void {
  if (keys.length === 0)
    return
  channel?.postMessage({
    from: instanceId,
    changes: keys.map(k => ({ k, removed: true as const })),
  } satisfies StorageBroadcast)
}

/**
 * Tell the other tabs that some rows changed and must be re-read.
 *
 * The key-only counterpart of `publishKvRemovals`, for rows whose values never
 * travel on the channel -- the pin rows carry key material, so a receiver gets
 * the stored key and reads the state itself. Published AFTER the transaction
 * committed, like every other publish.
 */
export function publishKvInvalidations(keys: readonly string[]): void {
  if (keys.length === 0)
    return
  channel?.postMessage({
    from: instanceId,
    changes: keys.map(k => ({ k, invalidate: true as const })),
  } satisfies StorageBroadcast)
}

/**
 * Publish mirrored changes after the transaction commits. Each preference
 * transform sends a key-only hint so peers read the latest document, even if
 * a notification from an older commit arrives after a newer one.
 */
function publishCommitted(batch: Map<string, PendingOp>, landed: ReadonlySet<string>): void {
  if (channel === null)
    return
  const changes: StorageChange[] = []
  for (const op of batch.values()) {
    if (!op.publish)
      continue
    if (op.kind === 'transform') {
      if (landed.has(op.key))
        changes.push({ k: op.key, invalidate: true })
      continue
    }
    if (op.kind === 'delete') {
      if (landed.has(op.key))
        changes.push({ k: op.key, removed: true })
      continue
    }
    // A monotonic put the transaction skipped did not change the row.
    if (landed.has(op.row.k)) {
      changes.push({
        k: op.row.k,
        v: op.row.v,
        e: op.row.e,
        ...(op.replacesDelete
          ? { replace: true as const }
          : {}),
      })
    }
  }
  if (changes.length > 0)
    channel.postMessage({ from: instanceId, changes } satisfies StorageBroadcast)
}

// ---------------------------------------------------------------------------
// Test support
// ---------------------------------------------------------------------------

/**
 * Drop pending writes, reject new writes, and close open IndexedDB handles so
 * `indexedDB.deleteDatabase` can proceed without self-blocking or reopening.
 */
export async function suspendKvForReset(opts: { includeTrust: boolean, closeTimeoutMs?: number }): Promise<void> {
  suspendedForReset = true
  if (opts.includeTrust)
    trustSuspendedForReset = true
  resetGeneration++
  for (const op of pending.values())
    settleOp(op, false)
  for (const batch of inFlightBatches) {
    for (const op of batch.values())
      settleOp(op, false)
  }
  pending = new Map()
  inFlightBatches.length = 0
  inFlightPromises.clear()
  settlementTail = Promise.resolve()
  awaitingOpen = 0
  flushScheduled = false
  const closes = [connection.close(opts.closeTimeoutMs)]
  if (opts.includeTrust)
    closes.push(trustConnection.close(opts.closeTimeoutMs))
  await Promise.all(closes)
}

/** Re-enable IndexedDB access after an aborted or failed storage reset. */
export function resumeKvAfterReset(): void {
  suspendedForReset = false
  trustSuspendedForReset = false
  loggedUnavailable = false
}

/**
 * Drop the queue and the cached connection. FOR TESTS ONLY.
 *
 * SYNCHRONOUS, and it ABANDONS an in-flight flush rather than awaiting it.
 * Awaiting looks tidier and is a trap: a test that installs fake timers leaves
 * IndexedDB requests that never complete, so the await would hang the NEXT
 * test's setup instead of the one that caused it. The generation counter is
 * what makes abandoning safe -- the flush cannot settle a promise or publish a
 * change once its generation is stale.
 */
export function resetKvForTests(): void {
  suspendedForReset = false
  trustSuspendedForReset = false
  resetGeneration++
  // BOTH pending and all in-flight batches. `runFlush` swaps each batch out of
  // `pending` before its first await, so an abandoned flush's ops are reachable
  // only through `inFlightBatches` -- and a `durable` promise nobody settles
  // never rejects and never resolves, so a caller awaiting it hangs in the NEXT
  // test.
  for (const op of pending.values())
    settleOp(op, false)
  for (const batch of inFlightBatches) {
    for (const op of batch.values())
      settleOp(op, false)
  }
  pending = new Map()
  inFlightBatches.length = 0
  inFlightPromises.clear()
  settlementTail = Promise.resolve()
  awaitingOpen = 0
  flushScheduled = false
  loggedUnavailable = false
  connection.reset()
  trustConnection.reset()
}
