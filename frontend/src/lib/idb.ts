// ---------------------------------------------------------------------------
// Shared IndexedDB connection scaffold, over Dexie
//
// Every IDB-backed store in the app needs the same four things: an
// availability probe, a lazily-opened singleton connection whose promise is
// dropped on failure so a later call retries, a shape check, and a test hook to
// forget the cached connection after the IDBFactory is swapped. This module
// owns that skeleton so each store only declares its own schema.
//
// SCHEMA MISMATCH HANDLING
//
// Cache databases can be rebuilt because the authoritative state is elsewhere.
// A database that holds authoritative rows rejects a schema mismatch and leaves
// the existing database intact. Neither policy migrates an existing schema.
//
// DEXIE CAN PATCH OR UPGRADE A SCHEMA DURING OPEN.
//
// Dexie's own `verifyInstalledSchema` tests only whether parts are MISSING
// (`diff.add`, `change.add`, `change.change`). Three drifts therefore pass it
// silently and leave Dexie running against a wrong-shaped database:
//
//   - a removed object store        (`diff.del`, never consulted)
//   - a removed index               (`change.del`, never consulted)
//   - a changed primary key         (`change.recreate`, whose add/change
//                                    arrays are empty)
//
// And the one drift it does see -- a missing store or index -- it answers by
// MIGRATING: it reopens at native version + 1 and adds the missing parts. That
// is exactly the upgrade path this module exists to not have.
//
// Each store declares its shape once as a Dexie `.stores()` spec. Dexie builds
// from that declaration and this module checks every opened database against
// it. A mismatch rebuilds a cache or rejects an open of an authoritative store.
//
// The check compares two fingerprints. The EXPECTED one is read from Dexie's
// own parse of the declaration, and the ACTUAL one from the raw IDBDatabase.
//
// A shape check catches what a version number CANNOT. A database left
// half-built by an aborted upgrade (a tab killed mid-versionchange, a quota
// failure part way) carries the RIGHT version and the wrong stores, so no
// future bump would ever revisit it. The declared version is therefore a
// constant that never has to move -- structurally so now, since
// `createIdbConnection` takes no version at all.
// ---------------------------------------------------------------------------

import type { DBCoreCursor } from 'dexie'
import Dexie from 'dexie'

/** Key-value browser storage database. */
export const IDB_KV_DATABASE_NAME = 'leapmux-kv'
/** Persistent cache for rendered Markdown and syntax-highlight artifacts. */
export const IDB_RENDER_CACHE_DATABASE_NAME = 'leapmux-render-cache'
/** Authoritative Worker trust decisions. */
export const IDB_TRUST_DATABASE_NAME = 'leapmux-trust'

/** Prefix shared by every IndexedDB database LeapMux creates. */
export const IDB_LEAPMUX_DATABASE_PREFIX = 'leapmux'

/** Whether persistence can work here at all -- callers short-circuit synchronously on false. */
export function isIndexedDbAvailable(): boolean {
  return typeof indexedDB !== 'undefined'
}

/**
 * Pick the entries a TTL + entry-cap sweep should delete, from a
 * recency-ASCENDING list.
 *
 * Both IDB stores behind this scaffold sweep on the same two rules, and both
 * read their candidates off a `writtenAt`/`at` index key cursor, which yields
 * exactly that ascending order:
 *
 *   - TTL -- anything last touched at or before `now - ttlMs` goes.
 *   - CAP -- of the survivors, the oldest go until at most `maxEntries` remain,
 *     counting `reserved` entries that are exempt from collection but still
 *     occupy the budget (the sweeping tab's own row, its live siblings').
 *
 * Because the input is ascending, both arms select a PREFIX: every expired
 * entry precedes every fresh one, and the over-cap victims are the oldest of
 * what is left. So the result is `ascending.slice(0, ttlVictims + capVictims)`,
 * which is also why the two stores' hand-written arithmetic was provably the
 * same modulo the `reserved` term.
 *
 * Omit `maxEntries` to apply the TTL alone (the checkpoint sweep does this for
 * other accounts' rows: "this user has too many tabs" says nothing about how
 * many rows another account may keep).
 */
export function selectSweepVictims<T extends { at: number }>(
  ascending: readonly T[],
  opts: { now: number, ttlMs: number, maxEntries?: number, reserved?: number },
): T[] {
  const cutoff = opts.now - opts.ttlMs
  let expired = 0
  while (expired < ascending.length && ascending[expired]!.at <= cutoff)
    expired++
  const fresh = ascending.length - expired
  const overCap = opts.maxEntries === undefined
    ? 0
    : Math.max(0, fresh + (opts.reserved ?? 0) - opts.maxEntries)
  return ascending.slice(0, expired + overCap)
}

/**
 * Stop a Dexie cursor walk from inside `each` / `eachKey`.
 *
 * Dexie's public `Collection.until()` cannot serve either walk that needs this.
 * It filters on `cursor.value`, which a keys-only walk never fetches, and it
 * decides from the row alone, while the op-log walk decides from an
 * accumulator (the running frame and byte totals). The DBCoreCursor handed to
 * the callback exposes `stop()`; the public `each` typing narrows that argument
 * to `{key, primaryKey}`, hence the cast.
 *
 * `stop()` rebinds `cursor.continue` to a thrower, and Dexie's iterator calls
 * it right after the callback returns -- but that throw lands in Dexie's own
 * guarded callback and the walk terminates cleanly.
 */
export function stopWalk(cursor: { primaryKey: unknown }): void {
  (cursor as unknown as DBCoreCursor).stop()
}

/** A database's whole shape: object-store name -> that store's Dexie index spec. */
export type IdbStores = Record<string, string>

/** A lazily-opened, cached connection to one database. */
export interface IdbConnection<T extends Dexie = Dexie> {
  /** Open (or reuse) the connection. Rejects on open failure; the cache is cleared so a later call retries. */
  open: () => Promise<T>
  /** Return the already-open, shape-verified connection synchronously, or null when not open. */
  peek: () => T | null
  /** Close any open or in-flight handle and wait for it to close (bounded by `timeoutMs`). */
  close: (timeoutMs?: number) => Promise<void>
  /** Visible for testing: forget the cached connection (e.g. after swapping the IDBFactory). */
  reset: () => void
}

/**
 * The one version any database behind this scaffold declares.
 *
 * It never moves: a schema change is a rebuild, not an upgrade. See the header.
 */
const DECLARED_VERSION = 1

/**
 * Dexie stores its declared version TIMES TEN (`db.verno = idbdb.version / 10`),
 * leaving the units digit for its own intermediate upgrades.
 */
const NATIVE_VERSION_FACTOR = 10

export const IDB_NATIVE_SCHEMA_VERSION = DECLARED_VERSION * NATIVE_VERSION_FACTOR

/**
 * The open failures that mean "the stored database is unusable", and so are
 * answered by deleting and rebuilding it.
 *
 *   - VersionError  -- the stored database is NEWER than this build asks for.
 *     Dexie already retried versionless before surfacing this, so reaching here
 *     means even attaching to it failed.
 *   - UpgradeError  -- Dexie's own upgrader refused, which a changed primary
 *     key on a pre-Dexie database produces ("Not yet support for changing
 *     primary key").
 *   - SchemaError   -- Dexie rejected the declaration against what it found.
 *   - NotFoundError -- a store the declaration names was absent when Dexie
 *     built its middleware stacks.
 *
 * Deliberately NOT an unconditional retry. A QuotaExceededError, an
 * UnknownError or an AbortError still rejects WITHOUT deleting, so a transient
 * problem never destroys a cache that is merely unreachable right now.
 */
const RECREATE_ON_OPEN_ERROR: ReadonlySet<string> = new Set([
  'VersionError',
  'UpgradeError',
  'SchemaError',
  'NotFoundError',
])

/** Key paths compare as text: IndexedDB and Dexie both give a string or a string[]. */
function keyPathText(keyPath: string | readonly string[] | null | undefined): string {
  if (keyPath == null)
    return ''
  return Array.isArray(keyPath)
    ? `[${keyPath.join('+')}]`
    : String(keyPath)
}

/** One object store's shape, in the form both sides of the check can produce. */
interface StoreShape {
  name: string
  primKeyPath: string | readonly string[] | null | undefined
  autoIncrement: boolean
  indexes: Array<{
    name: string
    keyPath: string | readonly string[] | null | undefined
    unique: boolean
    multiEntry: boolean
  }>
}

/**
 * Reduce a whole database's shape to one comparable string.
 *
 * Total by construction: an extra or missing store, an extra or missing index,
 * a changed key path, a changed index NAME, and a changed autoIncrement /
 * unique / multiEntry flag all move it. Both lists are sorted, so declaration
 * order is not part of the identity.
 *
 * It deliberately omits the PRIMARY key's `unique` and `multi`. Dexie's parser
 * forces `primKey.unique = true` while IndexedDB exposes no such attribute for
 * a primary key at all, so comparing them could only ever produce a mismatch
 * that is not one.
 */
function fingerprint(stores: readonly StoreShape[]): string {
  return stores
    .map(store => [
      store.name,
      keyPathText(store.primKeyPath),
      store.autoIncrement ? '++' : '',
      store.indexes
        .map(index => `${index.name}=${keyPathText(index.keyPath)}${index.unique ? '&' : ''}${index.multiEntry ? '*' : ''}`)
        .sort()
        .join(','),
    ].join('|'))
    .sort()
    .join('\n')
}

/**
 * The shape the declaration asks for, read from Dexie's own parse of it.
 *
 * CALL THIS BETWEEN `.stores()` AND `.open()`, NEVER AFTER. `.stores()` fills
 * `db.tables` synchronously, but Dexie's `adjustToExistingIndexNames` runs on
 * EVERY open and RENAMES these very IndexSpec objects in place, to whatever the
 * database it just opened calls the same key path. A fingerprint taken
 * afterwards would therefore agree with any database whose key paths match --
 * including one still carrying an older build's index names, which is exactly
 * the drift the check exists to catch.
 */
function declaredFingerprint(db: Dexie): string {
  return fingerprint(db.tables.map(table => ({
    name: table.name,
    primKeyPath: table.schema.primKey.keyPath,
    autoIncrement: !!table.schema.primKey.auto,
    indexes: table.schema.indexes.map(index => ({
      name: index.name,
      keyPath: index.keyPath,
      unique: !!index.unique,
      multiEntry: !!index.multi,
    })),
  })))
}

/**
 * The shape the stored database actually has, read from the raw handle.
 *
 * NOT from `db.table(name).core.schema`: Dexie's virtual-index middleware
 * replaces that list with synthetic prefix entries of the compound primary key,
 * so it describes what Dexie can query, not what is on disk.
 *
 * `indexNames` and `keyPath` are only reachable through an object store, which
 * is only reachable through a transaction. Read-only and request-free, so it
 * commits on its own without touching a row.
 */
function installedFingerprint(idb: IDBDatabase): string {
  const names = Array.from(idb.objectStoreNames)
  if (names.length === 0)
    return ''
  const tx = idb.transaction(names, 'readonly')
  return fingerprint(names.map((storeName) => {
    const store = tx.objectStore(storeName)
    return {
      name: storeName,
      primKeyPath: store.keyPath,
      autoIncrement: store.autoIncrement,
      indexes: Array.from(store.indexNames).map((indexName) => {
        const index = store.index(indexName)
        return {
          name: indexName,
          keyPath: index.keyPath,
          unique: index.unique,
          multiEntry: index.multiEntry,
        }
      }),
    }
  }))
}

/**
 * What one open attempt produced: a connection that passed the shape check, or
 * the fact that it did not.
 *
 * A VALUE rather than a thrown carrier. Schema drift is an ordinary outcome of
 * this module's policy, not an error, and returning it keeps the close of the
 * drifted handle at the one place that knows the handle is unusable -- instead
 * of obliging every catcher to remember.
 */
type OpenAttempt = { ok: true, db: Dexie } | { ok: false }

function errorName(err: unknown): string {
  return (err as { name?: string } | null | undefined)?.name ?? ''
}

export type IdbDeleteOutcome = 'deleted' | 'blocked' | 'timed-out' | 'error'

export interface IdbDeleteResult {
  name: string
  outcome: IdbDeleteOutcome
  error?: string
}

export interface DeleteIdbDatabaseOptions {
  /** Overall maximum wait for the delete request (milliseconds). */
  timeoutMs?: number
  /** Maximum wait after an `onblocked` event while peer connections close via `versionchange`. */
  blockedGraceMs?: number
}

const DEFAULT_DELETE_TIMEOUT_MS = 10_000
const DEFAULT_BLOCKED_GRACE_MS = 1_500
const DEFAULT_LIST_TIMEOUT_MS = 3_000

/**
 * List IndexedDB database names on this origin that belong to LeapMux.
 * Best-effort: returns an empty list when `indexedDB.databases()` is unavailable,
 * fails, or times out.
 */
export async function listLeapMuxDatabases(timeoutMs = DEFAULT_LIST_TIMEOUT_MS): Promise<string[]> {
  if (!isIndexedDbAvailable() || typeof indexedDB.databases !== 'function')
    return []
  let timer: ReturnType<typeof setTimeout> | undefined
  try {
    const query = indexedDB.databases()
    const databases = timeoutMs > 0
      ? await Promise.race([
          query,
          new Promise<never>((_, reject) => {
            timer = setTimeout(() => reject(new Error('indexedDB.databases timed out')), timeoutMs)
          }),
        ])
      : await query
    const names = new Set<string>()
    for (const entry of databases) {
      if (typeof entry.name === 'string' && entry.name.startsWith(IDB_LEAPMUX_DATABASE_PREFIX))
        names.add(entry.name)
    }
    return [...names].sort()
  }
  catch {
    return []
  }
  finally {
    if (timer !== undefined)
      clearTimeout(timer)
  }
}

/**
 * Delete an IndexedDB database by name and report the exact outcome.
 *
 * Unlike `deleteDatabaseByName` (which abandons immediately on `blocked` so
 * background schema repair never stalls), this waits a short grace period after
 * `blocked` so peer tabs closing on `versionchange` can finish cleanly before
 * reporting `{ outcome: 'blocked' }`.
 */
export function deleteIdbDatabase(
  name: string,
  { timeoutMs = DEFAULT_DELETE_TIMEOUT_MS, blockedGraceMs = DEFAULT_BLOCKED_GRACE_MS }: DeleteIdbDatabaseOptions = {},
): Promise<IdbDeleteResult> {
  if (!isIndexedDbAvailable())
    return Promise.resolve({ name, outcome: 'deleted' })
  return new Promise<IdbDeleteResult>((resolve) => {
    let settled = false
    let overallTimer: ReturnType<typeof setTimeout> | undefined
    let blockedTimer: ReturnType<typeof setTimeout> | undefined
    const finish = (result: IdbDeleteResult) => {
      if (settled)
        return
      settled = true
      if (overallTimer !== undefined) {
        clearTimeout(overallTimer)
        overallTimer = undefined
      }
      if (blockedTimer !== undefined) {
        clearTimeout(blockedTimer)
        blockedTimer = undefined
      }
      resolve(result)
    }

    if (timeoutMs > 0) {
      overallTimer = setTimeout(() => {
        finish({ name, outcome: 'timed-out' })
      }, timeoutMs)
    }

    let request: IDBOpenDBRequest
    try {
      request = indexedDB.deleteDatabase(name)
    }
    catch (err) {
      finish({
        name,
        outcome: 'error',
        error: err instanceof Error
          ? err.message
          : String(err),
      })
      return
    }

    request.onsuccess = () => finish({ name, outcome: 'deleted' })
    request.onerror = () => finish({
      name,
      outcome: 'error',
      error: request.error?.message ?? 'IndexedDB delete failed',
    })
    request.onblocked = () => {
      if (settled || blockedTimer !== undefined)
        return
      if (blockedGraceMs <= 0) {
        finish({ name, outcome: 'blocked' })
        return
      }
      blockedTimer = setTimeout(() => {
        finish({ name, outcome: 'blocked' })
      }, blockedGraceMs)
    }
  })
}

/**
 * Delete a database outright, by name. Best-effort: every outcome resolves,
 * because the only callers are already on a degraded path and a failed delete
 * just means the reopen below fails too.
 *
 * `blocked` fires when another connection (another tab) still holds the
 * database. We do NOT wait for it: that tab is running the newer build and will
 * keep the handle open indefinitely, so blocking here would hang the open
 * forever instead of degrading to a cold start.
 *
 * This is why the repair path does not use Dexie's `db.delete()`, which is
 * otherwise the natural call: its promise settles on success or error only, and
 * a `blocked` delete leaves it PENDING FOREVER. Close the instance first, then
 * come here.
 */
function deleteDatabaseByName(name: string, timeoutMs?: number): Promise<void> {
  return new Promise<void>((resolve) => {
    let settled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = () => {
      if (settled)
        return
      settled = true
      if (timer !== undefined) {
        clearTimeout(timer)
        timer = undefined
      }
      resolve()
    }
    if (timeoutMs !== undefined && timeoutMs > 0)
      timer = setTimeout(finish, timeoutMs)
    const request = indexedDB.deleteDatabase(name)
    request.onsuccess = finish
    request.onerror = finish
    request.onblocked = finish
  })
}

/**
 * Abort an existing database's upgrade before Dexie can patch its schema.
 * Upgrades with an old version of zero are first opens and may create stores.
 */
function preserveExistingSchema(factory: IDBFactory): IDBFactory {
  return new Proxy(factory, {
    get(target, property) {
      if (property === 'open') {
        return (name: string, version?: number) => {
          const request = target.open(name, version)
          request.addEventListener('upgradeneeded', (event) => {
            if (event.oldVersion === 0)
              return
            event.stopImmediatePropagation()
            request.transaction?.abort()
          }, { once: true })
          return request
        }
      }
      const value: unknown = Reflect.get(target, property, target)
      return typeof value === 'function'
        ? value.bind(target)
        : value
    },
  })
}

/**
 * Create a cached connection to `name`, built from `stores`.
 *
 * `stores` is the single declaration of the database's shape: Dexie builds from
 * it and every open is checked against it. A schema mismatch recreates a cache
 * by default. Use `onSchemaMismatch: 'reject'` for authoritative rows. That
 * policy also blocks upgrades of existing databases.
 *
 * A rejected open drops the cached promise, so the next call retries rather
 * than latching the failure for the page's lifetime.
 */
export function createIdbConnection<T extends Dexie = Dexie>(
  name: string,
  stores: IdbStores,
  { onSchemaMismatch = 'recreate', openTimeoutMs }: { onSchemaMismatch?: 'recreate' | 'reject', openTimeoutMs?: number } = {},
): IdbConnection<T> {
  let dbPromise: Promise<Dexie> | null = null
  let openDb: Dexie | null = null

  /**
   * Whether `db` is the database the declaration asks for.
   *
   * Two independent tests, and neither alone is sufficient.
   */
  function shapeMatches(db: Dexie, expected: string): boolean {
    const idb = db.backendDB()
    // The VERSION. There is no legitimate path to a native version other than
    // DECLARED_VERSION * 10 for a database this module built, so any other
    // value proves something else wrote it:
    //   - Dexie's own auto-patch, which reopens at version + 1 to ADD the parts
    //     its verify found missing. That is a migration; see the header.
    //   - a NEWER build, whose `version(2)` is native 20. Dexie does not fail
    //     on that: it swallows the VersionError and RETRIES VERSIONLESS, so it
    //     attaches happily and this is the only place that notices.
    //
    // A cache opened from a matching pre-Dexie schema may already be at version
    // 10 by this point because Dexie upgraded it during open. The reject policy
    // prevents that upgrade before Dexie can touch an existing database.
    if (idb.version !== IDB_NATIVE_SCHEMA_VERSION)
      return false
    // And the SHAPE, because the version alone cannot see the three drifts
    // Dexie's own verify passes silently -- a removed store, a removed index,
    // and a changed primary key all leave the version at 10.
    try {
      return installedFingerprint(idb) === expected
    }
    catch {
      return false
    }
  }

  /**
   * One open attempt. Resolves the connection when it passed the shape check,
   * and `{ ok: false }` -- with the drifted handle already closed -- when it did
   * not. Rejects only when the open itself failed.
   */
  async function openOnce(): Promise<OpenAttempt> {
    // CONSTRUCTED PER ATTEMPT, never once at module scope. Dexie snapshots
    // `indexedDB` and `IDBKeyRange` into `db._deps` in its CONSTRUCTOR, from the
    // options given here -- and its own `Dexie.dependencies` defaults were read
    // off the globals at MODULE EVALUATION. Passing them explicitly, from a
    // constructor that runs per attempt, is what lets a test swap the
    // IDBFactory after import and still get a connection into the new universe.
    const db = new Dexie(name, {
      indexedDB: onSchemaMismatch === 'reject'
        ? preserveExistingSchema(indexedDB)
        : indexedDB,
      IDBKeyRange,
      // Load-bearing: nothing may run against a database that has not passed
      // shapeMatches. It also disables Dexie's `idbdb.onclose` auto-reopen,
      // which would otherwise reopen WITHOUT the check.
      autoOpen: false,
      // There is no liveQuery here, so Dexie's query cache buys nothing and
      // costs a second consistency surface plus a deep clone per read.
      cache: 'disabled',
    })
    db.version(DECLARED_VERSION).stores(stores)
    // BEFORE open(). See declaredFingerprint for why the order is not a style
    // choice.
    const expected = declaredFingerprint(db)

    let settled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const clearOpenTimer = () => {
      if (timer !== undefined) {
        clearTimeout(timer)
        timer = undefined
      }
    }
    const opened = await new Promise<Dexie>((resolve, reject) => {
      // WebKit can leave `indexedDB.open` pending without firing success,
      // error, or blocked. Bound the wait when requested, and keep the late
      // handle cleanup below so an eventual open still closes cleanly.
      if (openTimeoutMs !== undefined && openTimeoutMs > 0) {
        timer = setTimeout(() => {
          if (settled)
            return
          settled = true
          timer = undefined
          reject(new Error(`indexedDB ${name} open timed out`))
        }, openTimeoutMs)
      }
      // Dexie does NOT reject a blocked open. It fires this event and leaves
      // the request pending while another tab holds an older connection, so
      // without this the caller waits forever instead of degrading.
      //
      // IT DOES NOT CLOSE HERE, and that is the whole repair. `close()` runs
      // Dexie's `cancelOpen`, which makes the pending `db.open()` REJECT with
      // DatabaseClosedError -- while the raw request underneath keeps running
      // and, once the peer tab yields, fires its own `onsuccess` and re-assigns
      // `db.idbdb`. The result is an OPEN connection this module closed and
      // therefore believes is gone. Leaving the promise alone lets the
      // fulfilled branch below run for real, which is the only place that can
      // close the handle the late open produced.
      db.on('blocked', () => {
        if (settled)
          return
        settled = true
        clearOpenTimer()
        reject(new Error(`indexedDB ${name} open blocked`))
      })
      db.open().then(
        () => {
          clearOpenTimer()
          // A `blocked` event or timeout already rejected for us and the open
          // completed anyway. Close the connection nothing will ever hold: it
          // would otherwise answer `versionchange` for an instance no caller
          // holds, and block the next schema repair's deleteDatabase.
          if (settled) {
            db.close({ disableAutoOpen: true })
            return
          }
          settled = true
          resolve(db)
        },
        (err: unknown) => {
          clearOpenTimer()
          if (settled)
            return
          settled = true
          reject(err)
        },
      )
    })

    if (!shapeMatches(opened, expected)) {
      // Closed HERE, at the one place that knows the handle is unusable, so no
      // catcher has to remember to do it.
      opened.close({ disableAutoOpen: true })
      return { ok: false }
    }
    return { ok: true, db: opened }
  }

  /**
   * Delete and rebuild, exactly ONCE.
   *
   * A freshly built database that still fails the check means Dexie and
   * `installedFingerprint` disagree about the same declaration, which is a bug
   * in this module -- and no amount of deleting fixes it, so spinning would
   * just hang every caller.
   */
  async function recreate(): Promise<Dexie> {
    await deleteDatabaseByName(name, openTimeoutMs)
    const attempt = await openOnce()
    if (!attempt.ok)
      throw new Error(`indexedDB ${name}: schema still unusable after recreate`)
    return attempt.db
  }

  function open(): Promise<T> {
    if (!dbPromise) {
      // Every path that drops the cache compares against THIS attempt first.
      // Nulling the shared variable unconditionally let a stale attempt clobber
      // a newer, healthy connection: a rejection (or a `close` on a superseded
      // handle) settling after `reset()` had already installed a different
      // promise would drop that one instead, and the next caller reopened for
      // no reason while the discarded handle stayed open.
      let attempt: Promise<Dexie>
      const invalidate = (): void => {
        if (dbPromise === attempt) {
          dbPromise = null
          openDb = null
        }
      }
      attempt = openOnce()
        .catch(async (err: unknown) => {
          if (onSchemaMismatch === 'reject' || !RECREATE_ON_OPEN_ERROR.has(errorName(err)))
            throw err
          return { ok: false } as const
        })
        .then(async (result) => {
          if (result.ok)
            return result.db
          if (onSchemaMismatch === 'reject')
            throw new Error(`IndexedDB schema does not match the declaration for ${name}.`)
          return await recreate()
        })
        .then((db) => {
          // Registered only now, AFTER the repair path above, so the deliberate
          // closes in it cannot invalidate a cache entry they do not own.
          //
          // `close` fires when a peer tab's schema repair deletes this database
          // (versionchange -> Dexie's default handler closes) and when the
          // browser closes the connection abnormally. Dropping the cached
          // promise is REQUIRED, not tidiness: every later open() would
          // otherwise hand back this closed handle, whose operations reject
          // DatabaseClosedError -- and every call site here swallows, so both
          // stores would go quietly dead for the page's lifetime.
          db.on('close', invalidate)
          // A `reset()` while the open was in flight already cleared `dbPromise`;
          // do not leak the superseded handle into `openDb` and close it cleanly.
          if (dbPromise !== attempt) {
            db.close({ disableAutoOpen: true })
            return db
          }
          // Closes the window between the shape check and the line above: a
          // close that landed in it fired no handler and would leave a dead
          // handle cached.
          if (!db.isOpen())
            invalidate()
          else
            openDb = db
          return db
        })
      void attempt.catch(invalidate)
      dbPromise = attempt
    }
    return dbPromise as Promise<T>
  }

  function peek(): T | null {
    return openDb !== null && openDb.isOpen()
      ? (openDb as T)
      : null
  }

  function close(timeoutMs = 2_000): Promise<void> {
    const current = dbPromise
    const immediate = openDb
    dbPromise = null
    openDb = null
    if (immediate !== null) {
      try {
        immediate.close({ disableAutoOpen: true })
      }
      catch { /* ignore close errors */ }
      return Promise.resolve()
    }
    if (current === null)
      return Promise.resolve()
    const settle = current
      .then((db) => {
        try {
          db.close({ disableAutoOpen: true })
        }
        catch { /* ignore close errors */ }
      })
      .catch(() => {})
    if (timeoutMs <= 0)
      return settle
    return new Promise<void>((resolve) => {
      let done = false
      const timer = setTimeout(() => {
        if (done)
          return
        done = true
        resolve()
      }, timeoutMs)
      void settle.finally(() => {
        if (done)
          return
        done = true
        clearTimeout(timer)
        resolve()
      })
    })
  }

  function reset(): void {
    // Nulled FIRST, so the `close` handler's identity check sees a mismatch and
    // does not clear a promise a concurrent open() may already have installed.
    const current = dbPromise
    dbPromise = null
    openDb = null
    void current?.then(db => db.close({ disableAutoOpen: true })).catch(() => {})
  }

  return { open, peek, close, reset }
}
