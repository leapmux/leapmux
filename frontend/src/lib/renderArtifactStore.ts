import type { Table } from 'dexie'
import type Dexie from 'dexie'
import type { StorageAccount } from './browserStorage'
import { createIdbConnection, IDB_RENDER_CACHE_DATABASE_NAME, isIndexedDbAvailable, selectSweepVictims } from './idb'
import { fnv1a32Hex } from './stringDigest'

// ---------------------------------------------------------------------------
// Persistent (IndexedDB) store for rendered artifacts
//
// The in-memory render caches (markdown HTML, syntax tokens) die with the page,
// so every reload was a fully cold render: worker spawn, `@pierre/highlights`
// WASM compile, and a re-highlight of everything in the restored
// window. This store persists those artifacts across reloads, keyed by content
// digest and VERIFIED against the exact source on read, so a warm reload can
// serve final HTML/tokens without touching a worker.
//
// Staleness across DEPLOYMENTS is the real hazard: a persisted artifact
// outlives the bundle that produced it, so anything build-dependent in the
// artifact (pipeline output shape, sanitizer schema, syntax theme contract —
// and any build-hashed class name someone later lets leak into rendered HTML)
// would silently rot. Consumers guard this by folding a pipeline fingerprint
// into their namespace (see RENDER_ARTIFACT_CACHE_VERSION below): a fingerprint
// change orphans every old entry wholesale, and the TTL sweep deletes them.
//
// The store holds the text of chats and files, decrypted. So it holds the text of
// at most ONE account, the one that is signed in, and the database itself stores
// which account that is: the owner row. setArtifactOwner moves it, and deletes
// everything when the owner changes. Every read and every write compares its
// account with the owner row in its own transaction. IndexedDB runs the readwrite
// transactions over the same stores one after the other, across all tabs. So a
// write that a render finishes after a sign-out finds another owner and does
// nothing, also in a tab that did not notice the sign-out.
//
// Every operation is best-effort and no-throw: without indexedDB (jsdom, SSR)
// or when it fails (private browsing, quota), reads miss and writes drop.
// ---------------------------------------------------------------------------

/**
 * Schema/fingerprint version folded into every consumer namespace. Persisted
 * entries survive deployments, so the invariant is: BUMP THIS whenever the
 * NEW bundle could misinterpret or mis-render an artifact written by an OLD
 * bundle. For any change, ask "would HTML/tokens persisted last week still be
 * read and rendered correctly by this code?" — if not, bump.
 *
 * Bump for:
 * - Persisted value SHAPE changes — a consumer's stored value layout (e.g.
 *   the markdown artifact's {d, s} record, the interned token wire shape),
 *   where old values fail or, worse, PASS the new read validation wrongly.
 * - Rendered-markup CONTRACT changes — markdown pipeline/plugin/sanitizer
 *   output, the shared style-class naming scheme or canonical declaration
 *   format (syntaxStyleClass), or any markup/attributes the consuming CSS or
 *   renderers key off — anything where old markup would render wrongly under
 *   the new consumers. A build-hashed (vanilla-extract) class leaking into
 *   rendered HTML is the canonical example: it changes EVERY build, so it
 *   must never appear in an artifact at all.
 *
 * No bump needed for:
 * - Changes that touch neither the persisted bytes nor how they are
 *   interpreted: refactors, in-memory cache policy, CSS that targets
 *   structural selectors (pre.highlights span, [data-syntax-token]).
 * - Syntax theme changes — the consumer namespaces fold the theme names in
 *   separately (see `markdownArtifactNs()` / `tokenArtifactNs()`). Those are
 *   FUNCTIONS, not constants: the syntax theme is a run-time preference, so the
 *   namespace a caller writes under is the one live at its dispatch, and entries
 *   written under an abandoned theme are simply never looked up again.
 * - Output that merely gets BETTER but stays valid (e.g. tighter token
 *   merging): old artifacts still render correctly, just less optimally.
 *   Bumping anyway is a judgment call to re-render the population uniformly.
 */
export const RENDER_ARTIFACT_CACHE_VERSION = 12

/** Entries older than this are dropped by the sweep (TTL since last use). */
export const ARTIFACT_TTL_MS = 7 * 24 * 60 * 60 * 1000

/**
 * A read only rewrites the record's recency stamp when the stored `at` is at
 * least this stale. The stamp feeds only the 7-day TTL and the oldest-first cap
 * -- both indifferent to sub-hour precision -- so refreshing an already-recent
 * entry buys nothing but re-serializes and re-writes the WHOLE payload (up to
 * ~512 KB of HTML / a large token array) to IndexedDB on every hit. On a warm
 * reload that is one redundant full-payload write per restored row; gating it on
 * a coarse interval (1h << the TTL) keeps "hot entries outlive the sweep" while
 * eliminating the per-read write in the common case.
 */
export const ARTIFACT_TOUCH_INTERVAL_MS = 60 * 60 * 1000

/** Global entry cap across all namespaces, enforced oldest-first by the sweep. */
export const ARTIFACT_MAX_ENTRIES = 2000

const DB_NAME = IDB_RENDER_CACHE_DATABASE_NAME
const STORE_NAME = 'artifacts'
const OWNER_STORE_NAME = 'owner'
// Dexie names an index by its key path, so this constant is the index name and
// the key path at once.
const AT_INDEX = 'at'

/** Which entries a consumer reads and writes: those of one account, under one name. */
export interface ArtifactNamespace {
  /** The account whose text the entries hold. Only the owner of the store can read or write. */
  readonly account: StorageAccount
  /** Separates the consumers, and folds in whatever makes an old entry stale. */
  readonly name: string
}

interface ArtifactRecord {
  /** `${name of the namespace}:${digest}:${length}` — see artifactKey. */
  k: string
  /** The exact source input, for collision verification on read. */
  source: string
  value: unknown
  /** Last-used timestamp (refreshed on read), the sweep's recency key. */
  at: number
}

/** The key of the only row in the owner store. No row means that nobody owns the store. */
const OWNER_KEY = 'owner'

interface OwnerRecord {
  k: typeof OWNER_KEY
  account: StorageAccount
}

type ArtifactDb = Dexie & {
  artifacts: Table<ArtifactRecord, string>
  owner: Table<OwnerRecord, string>
}

/** Whether persistence can work here at all — callers short-circuit synchronously on false. */
export function isArtifactStoreAvailable(): boolean {
  return isIndexedDbAvailable()
}

/**
 * The record key. The 32-bit digest alone could collide across distinct
 * sources; the length term makes that rarer and the stored `source` check on
 * read makes it harmless (a mismatch is a miss, never a wrong artifact). The
 * account is no part of the key, because every entry belongs to the owner.
 */
function artifactKey(ns: ArtifactNamespace, source: string): string {
  return `${ns.name}:${fnv1a32Hex(source)}:${source.length.toString(36)}`
}

/**
 * The database's shape, in one place. Dexie builds the store from it, and the
 * scaffold checks every opened database against it and rebuilds one that does
 * not match -- see ~/lib/idb's header for why recreating rather than migrating
 * is the policy. This store is a cache over artifacts the app can always
 * re-render, so a rebuild costs one cold render.
 *
 * `k` is the primary key. `AT_INDEX` carries the sweep's recency ordering, so a
 * database missing it would throw on first use rather than degrade.
 */
const STORES = {
  [STORE_NAME]: `k, ${AT_INDEX}`,
  [OWNER_STORE_NAME]: 'k',
}

/**
 * Deadline for opening the store (milliseconds). A browser can leave an open
 * pending for ever, and a sign-out that deletes the data of the account must then
 * report that the text is still here.
 */
const OPEN_TIMEOUT_MS = 5_000

const connection = createIdbConnection<ArtifactDb>(DB_NAME, STORES, { openTimeoutMs: OPEN_TIMEOUT_MS })

let suspendedForReset = false

const openDb = connection.open

/** Close the render-cache handle and suppress new reads/writes while resetting IndexedDB. */
export async function suspendRenderArtifactStoreForReset(closeTimeoutMs?: number): Promise<void> {
  suspendedForReset = true
  await connection.close(closeTimeoutMs)
}

/** Re-enable the render-cache store after a failed or cancelled storage reset. */
export function resumeRenderArtifactStoreAfterReset(): void {
  suspendedForReset = false
}

/** Whether the store belongs to `account`. Call it in the transaction that reads or writes the artifacts. */
async function isOwner(db: ArtifactDb, account: StorageAccount): Promise<boolean> {
  return (await db.owner.get(OWNER_KEY))?.account === account
}

/**
 * Give the store to `account`, or to nobody. A new owner deletes every artifact,
 * because each one holds the text of the previous owner. The same owner keeps
 * them all, so a reload is a warm start. Resolves false when the database did not
 * confirm it, and never rejects.
 *
 * Call it for every answer about the identity, "nobody" included. A session can
 * end while no page is open, and then the first answer of the next load is the
 * only sign of it.
 */
export async function setArtifactOwner(account: StorageAccount | null): Promise<boolean> {
  if (suspendedForReset)
    return false
  if (!isArtifactStoreAvailable())
    return true
  try {
    const db = await openDb()
    await db.transaction('rw', db.artifacts, db.owner, async () => {
      const current = await db.owner.get(OWNER_KEY)
      if ((current?.account ?? null) === account)
        return
      await db.artifacts.clear()
      if (account === null)
        await db.owner.delete(OWNER_KEY)
      else
        await db.owner.put({ k: OWNER_KEY, account })
    })
    return true
  }
  catch {
    // Nothing changed: the previous owner keeps the store, and no other account can
    // read or write it. The next answer about the identity tries again.
    return false
  }
}

/** Visible for testing: forget the cached connection (e.g. after swapping the IDBFactory). */
export function _resetArtifactStoreForTest(): void {
  suspendedForReset = false
  connection.reset()
}

/**
 * Read an artifact. Resolves undefined on any miss, mismatch, or failure, and for
 * an account that does not own the store. A hit refreshes the record's recency
 * stamp so hot entries outlive the TTL sweep -- but only when the stored stamp is
 * already at least `touchIntervalMs` stale, so a hot entry read repeatedly isn't
 * rewritten (full payload and all) on every access (see ARTIFACT_TOUCH_INTERVAL_MS).
 */
export async function getArtifact<V>(
  ns: ArtifactNamespace,
  source: string,
  now = Date.now(),
  touchIntervalMs = ARTIFACT_TOUCH_INTERVAL_MS,
): Promise<V | undefined> {
  if (suspendedForReset || !isArtifactStoreAvailable())
    return undefined
  try {
    const db = await openDb()
    const key = artifactKey(ns, source)
    const record = await db.transaction('r', db.artifacts, db.owner, async () =>
      await isOwner(db, ns.account)
        ? await db.artifacts.get(key)
        : undefined)
    // Digest collision or corruption: the stored source must match EXACTLY,
    // or the artifact belongs to some other input — a miss, never a serve.
    if (record === undefined || record.source !== source)
      return undefined
    // Touch: refresh recency so hot entries outlive the TTL sweep. Skipped while
    // the stored stamp is still fresh (< touchIntervalMs old) -- rewriting the
    // whole payload just to move `at` by minutes is pure waste against a 7-day
    // TTL. Awaited when it does run so a sweep issued after this resolves sees the
    // new stamp -- but a FAILED refresh (quota, a blocked write) must not turn
    // this valid hit into a miss, so its rejection is swallowed here and the read
    // still serves the artifact read above. (A dropped touch only risks the entry
    // aging out sooner.) An `update` and never a `put`: a sign-out or a sweep can
    // delete the record after the read above, and a `put` would bring it back.
    if (now - record.at >= touchIntervalMs) {
      try {
        await db.artifacts.update(key, { at: now })
      }
      catch {
        // Recency refresh is best-effort; the artifact was already read successfully.
      }
    }
    return record.value as V
  }
  catch {
    return undefined
  }
}

/**
 * Write (or refresh) an artifact. An account that does not own the store writes
 * nothing. Best-effort; failures drop silently.
 */
export async function putArtifact(ns: ArtifactNamespace, source: string, value: unknown, now = Date.now()): Promise<void> {
  if (suspendedForReset || !isArtifactStoreAvailable())
    return
  try {
    const db = await openDb()
    await db.transaction('rw', db.artifacts, db.owner, async () => {
      if (!await isOwner(db, ns.account))
        return
      await db.artifacts.put({
        k: artifactKey(ns, source),
        source,
        value,
        at: now,
      })
    })
  }
  catch {
    // Quota/private-browsing failures: persistence is an optimization only.
  }
}

/**
 * Delete expired entries (TTL since last use) and, past the entry cap, the
 * oldest-used survivors. Run once per session at idle (see
 * scheduleRenderPipelineWarmup). Resolves the number of deleted entries.
 */
export async function sweepArtifacts(opts: { ttlMs?: number, maxEntries?: number, now?: number } = {}): Promise<number> {
  if (suspendedForReset || !isArtifactStoreAvailable())
    return 0
  const ttlMs = opts.ttlMs ?? ARTIFACT_TTL_MS
  const maxEntries = opts.maxEntries ?? ARTIFACT_MAX_ENTRIES
  const now = opts.now ?? Date.now()
  try {
    const db = await openDb()
    // Key-only walk of the recency index (ascending = oldest first): collect
    // [primaryKey, at] without materializing values. `eachKey` is what keeps it
    // key-only -- adding a `.filter()` or an `.and()` to this chain sets Dexie's
    // isMatch flag, which silently switches it to a value cursor and fetches
    // every payload.
    const entries: Array<{ key: string, at: number }> = []
    await db.artifacts.orderBy(AT_INDEX).eachKey((at, cursor) => {
      entries.push({ key: cursor.primaryKey, at: at as number })
    })
    // `entries` is at-ascending (the index cursor's order), which is the
    // precondition selectSweepVictims is written against. No entry is reserved
    // here: unlike the checkpoint store, this cache has no "current" row that a
    // sweep must keep. See ~/lib/idb for the shared TTL + cap arithmetic.
    const victims = selectSweepVictims(entries, { now, ttlMs, maxEntries })
    if (victims.length === 0)
      return 0
    await db.artifacts.bulkDelete(victims.map(e => e.key))
    return victims.length
  }
  catch {
    return 0
  }
}
