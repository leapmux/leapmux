/**
 * Centralized browser storage management.
 *
 * Callers pass a LOGICAL key name (`'key-pins'`, `'worker-info:w-1'`). This
 * module owns the physical layout and composes the whole stored key, so no call
 * site can build one by hand and no constant can drift from what is actually
 * stored.
 *
 * Every key declares an account or device scope. The scope determines how
 * the module builds the stored key.
 *
 *   - `account` -> `leapmux:u:<encoded account>:<name>`. The account includes
 *     the Hub origin and the user ID. Access throws until the account is set,
 *     because a value written before the identity resolves has no owner.
 *   - `device` -> `leapmux:<name>`, for the two relay sequence marks that fence
 *     a process-wide sidecar and therefore CANNOT be partitioned. See
 *     `LOCAL_KEY_SPECS`.
 *
 * Every key is registered in `LOCAL_KEY_SPECS` or `SESSION_KEY_SPECS` with its
 * match type, its scope and its TTL. An unregistered key throws, so a missed
 * registration fails loudly instead of disappearing on the next sweep.
 *
 * Every value carries an expiration; reads may refresh it on access. Long-lived
 * preferences use a 1-year TTL plus that refresh, so opening the app at any
 * point in a year keeps them alive; total inactivity for a year is the only way
 * they expire.
 *
 * `runCleanup` sweeps on a timer, deleting any `leapmux:`-family key that is
 * unregistered, that carries a scope its registration does not allow, or whose
 * expiration has passed. It keeps OTHER accounts' keys, which is the whole point
 * of scoping them.
 *
 * A module that MIRRORS an account-scoped key in memory subscribes to
 * `onStorageAccountChange`, so the mirror moves with the namespace instead of
 * serving the previous account's copy.
 *
 * `deleteAccountData` deletes everything that this browser stores for one account,
 * except the keys whose registration says `survivesDataDeletion`. No tab can
 * bring a deleted value back (see that function).
 *
 * TWO BACKENDS, AND THE SPLIT IS NOT ARBITRARY.
 *
 * The `localStorage` family moved to IndexedDB (see `~/lib/browserStorageDb`).
 * localStorage is synchronous main-thread I/O under a ~5 MB origin cap, and
 * several families here are unbounded -- a multi-KB composite public key per
 * worker, tens of KB of measured row heights per chat, base64 attachments,
 * arbitrary draft prose. Writing those on the main thread costs frames and the
 * cap is a real ceiling.
 *
 * IndexedDB is asynchronous, and many readers here cannot await: a
 * `createSignal` initializer, a `createMemo`, the synchronous
 * `onStorageAccountChange` callback, an xterm constructor. So every key
 * declares an `access` tier. The `sync` tier is MIRRORED IN MEMORY and keeps the
 * synchronous accessors; the `async` tier is not mirrored and returns promises.
 * `hydrateStorageAccount` loads the sync tier, and `setStorageAccount` refuses an
 * account it was not run for.
 *
 * ONE THING IS WEAKER THAN IT WAS, AND IT IS NOT REPAIRABLE HERE. Writes go
 * through a write-behind queue, so a write issued in the last moments before a
 * reload can be lost where the synchronous `setItem` it replaces could not be.
 * `App` registers `installStorageFlushListeners()` (`pagehide` and
 * `visibilitychange` when `hidden`), and the hot flush path opens a native
 * `IDBTransaction` synchronously when the connection is already open, which
 * narrows that window to what a hard process kill can interrupt. A caller that
 * must know whether its value reached disk reads `StorageWrite.durable`;
 * `persistedSeq` is the one that does. The pin rows are the one family that
 * never takes this path at all: their gateway commits a transaction and awaits
 * it (see the pin gateway below).
 *
 * `sessionStorage` STAYS on the Web Storage API. IndexedDB is per-origin and
 * shared by every tab, while sessionStorage is per-tab and dies with the tab --
 * and that lifetime is load-bearing for every key registered there: per-tab
 * scroll positions, directory listing caches, and transient auth drafts.
 */
import type { BrowserPreferences } from './browserPreferences'
import type { KeyInvalidationChange, KvRow, KvRowTransaction, StorageWrite } from './browserStorageDb'
import { browserPrefBatchOpen } from './browserPrefBatch'
import {
  applyKvPendingTransforms,
  dropPendingKvWrites,
  enqueueKvDelete,
  enqueueKvPut,
  enqueueKvTransform,
  flushKvWrites,
  kvWriteEpoch,
  listKvPendingForMirror,
  onKvBroadcast,
  peekKvPending,
  publishKvInvalidations,
  publishKvRemovals,
  readKvKeysAndPrefixes,
  readKvPrefix,
  readKvRow,
  readKvRowStrict,
  REFUSED_WRITE,
  resetKvForTests,
  resumeKvAfterReset,
  setKvWriteFence,
  suspendKvForReset,
  sweepKv,
  sweepTrustKv,
  updateKvTransaction,
  updateTrustTransaction,
} from './browserStorageDb'
import { isIndexedDbAvailable } from './idb'
import { cancelIdle, requestIdle } from './idleCallback'
import { createLogger } from './logger'
import { registerTestResetHook } from './testResetHooks'
import { isCompositeWorkerKeyHex } from './workerKeyBundle'

const log = createLogger('browserStorage')

export type { KeyInvalidationChange, StorageWrite } from './browserStorageDb'

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// Key registry
// ---------------------------------------------------------------------------

// Logical key names. They carry NO `leapmux:` prefix and no account segment:
// this module composes the stored key (see `storedKeyFor`). A constant that
// spelled out the stored form would be a second, drifting statement of a layout
// only this module can apply -- and the account segment is not knowable here.

/** Long-lived localStorage singletons (exact-match in the key registry). */
export const KEY_BROWSER_PREFS = 'browser-prefs'
export const KEY_MRU_AGENT_PROVIDERS = 'mru-agent-providers'
export const KEY_MRU_LAUNCHER_MODELS = 'mru-launcher-models'
/** The width of the tree pane in an artifact group tab, in pixels. */
export const KEY_ARTIFACT_GROUP_TREE_WIDTH = 'artifact-group-tree-width'
/** The width of the list in a Side Chats tab, in pixels. */
export const KEY_SIDE_CHATS_LIST_WIDTH = 'side-chats-list-width'
/** The base branch that the user chose for a review, by checkout. See `~/stores/reviewBases`. */
export const KEY_REVIEW_BASES = 'review-bases'
export const KEY_KEY_PINS = 'key-pins'
/**
 * The key pin store's removal revision: a counter that every pin removal
 * advances, so a decision taken against an older revision is refused at commit.
 *
 * Stored beside the pin map and read or changed in the SAME transaction as it
 * (see `readKeyPinState` / `updateKeyPinState`). Nonexpiring: a revision that
 * expired would reset to zero, and a stale commit would then sail through the
 * very check it exists to fail.
 */
export const KEY_KEY_PINS_REMOVAL_REVISION = 'key-pins-removal-revision'
export const KEY_PREFERRED_EXTERNAL_APP = 'preferred-external-app'
export const KEY_LAST_OVERVIEW_VISIT = 'last-overview-visit'
export const KEY_WORKSPACE_MRU = 'workspace-mru'
export const KEY_LOCATION_SORT = 'location-sort'
export const KEY_TAB_SORT = 'tab-sort'
export const KEY_WORKSPACE_SORT = 'workspace-sort'
/** The last known repository of each tab and each pin, while the sidebar groups the workspaces. See workspaceRepositories.ts. */
export const KEY_WORKSPACE_REPOSITORIES = 'workspace-repositories'
/** The groups of the sidebar that the user closed. See workspaceRepositories.ts. */
export const KEY_COLLAPSED_WORKSPACE_GROUPS = 'collapsed-workspace-groups'
export const KEY_USER_EVENTS_RELAY_SEQ = 'user-events-relay-seq'
export const KEY_CHANNEL_RELAY_SEQ = 'channel-relay-seq'
export const KEY_MEDIA_RELAY_SEQ = 'media-relay-seq'
export const KEY_LAYOUT_CHECKPOINT = 'layout-checkpoint'
/** Queued checkout-pin commands awaiting Hub confirmation or retry (`PendingPinCommand[]`). See useLayoutRuntime. */
export const KEY_PENDING_PIN_COMMANDS = 'pending-pin-commands'
export const PREFIX_LAUNCH_DIRECTORY = 'launch-directory:'
export const PREFIX_RECENT_LAUNCH_DIRECTORIES = 'recent-launch-directories:'
/** Per-tab MRU stamp map (`Record<tabId, number>`), single blob. See tabMetadata.store. */
export const KEY_TAB_MRU = 'tab-mru'
/** Per-tab display title cache (`Record<tabId, string>`), single blob. See tabMetadata.store. */
export const KEY_TAB_TITLES = 'tab-titles'
/** The workspace titles, with the position of the account store that they belong to, single blob. See workspaceTitles.store. */
export const KEY_WORKSPACE_TITLES = 'workspace-titles'
/** Per-Worker display name cache (`Record<workerId, string>`), single blob. See workerInfo.store. */
export const KEY_WORKER_NAMES = 'worker-names'
/** Per-Worker appearance cache (`Record<workerId, { icon: string, color: WorkerColor }>`), single blob. See workerInfo.store. */
export const KEY_WORKER_APPEARANCES = 'worker-appearances'
/** Queued Needs Attention acks awaiting Worker confirmation (`Record<workerId, Record<tabKey, number>>`). See tabAttentionAck.store. */
export const KEY_PENDING_ATTENTION_ACKS = 'pending-attention-acks'
/** Persisted local draft tabs snapshot per account. See draftTabs.persistence. */
export const KEY_DRAFT_TABS = 'draft-tabs'
/** Persisted closed-tab reopen stack per account. See closedTabs.persistence. */
export const KEY_CLOSED_TABS = 'closed-tabs'
/** Sidebar panel widths, collapse flags, and open/closed sections per account. */
export const KEY_SIDEBAR = 'sidebar'
/** Floating Markdown table of contents expanded preference on wide viewer panes per account. */
export const KEY_MARKDOWN_TOC_EXPANDED = 'markdown-toc-expanded'
/** Non-sensitive Search UI preferences (docked panel width, default scope, default sort). Never stores queries or snippets. */
export const KEY_SEARCH_UI_PREFS = 'search-ui-prefs'
/** Expanded workspace IDs in the sidebar workspace sections per account. */
export const KEY_EXPANDED_WORKSPACES = 'expandedWorkspaces'
/** Emoji completion frecency scores per account. */
export const KEY_COMPLETION_EMOJI_FRECENCY = 'completion-emoji-frecency'
/** HTML entity / Unicode character completion frecency scores per account. */
export const KEY_COMPLETION_ENTITY_FRECENCY = 'completion-entity-frecency'
/** Selected emoji skin-tone modifier (0..5) per account. */
export const KEY_COMPLETION_SKIN_TONE = 'completion-skin-tone'
/** Collapsed worker IDs in the Workers sidebar section per account. */
export const KEY_COLLAPSED_WORKERS = 'collapsed-workers'
/** User-confirmed cross-Worker usage account identity links per account. See usage.store. */
export const KEY_USAGE_ACCOUNT_LINKS = 'usage-account-links'
/**
 * How often this browser deleted the data of the account. A page keeps the
 * number that it read together with the data, and may write only while nobody
 * deleted that generation. See `deleteAccountData`.
 */
export const KEY_DATA_GENERATION = 'data-generation'
/** One row for each deleted generation (`<generation>`). While it exists, no write of that generation lands. */
export const PREFIX_DELETED_DATA_GENERATION = 'deleted-data-generation:'

/** Dynamic key prefixes — single source of truth for all consumers. */
export const PREFIX_EDITOR_DRAFT = 'editor-draft:'
export const PREFIX_COMPOSER_SCHEDULE_DRAFT = 'composer-schedule-draft:'
export const PREFIX_EDITOR_MIN_HEIGHT = 'editor-min-height:'
export const PREFIX_AGENT_SESSION = 'agent-session:'
export const PREFIX_CONTROL_STATE = 'control-state:'
export const PREFIX_WORKER_INFO = 'worker-info:'
export const PREFIX_FILES_SHOW_HIDDEN = 'files-show-hidden:'
export const PREFIX_FILES_SORT_ORDER = 'files-sort-order:'
export const PREFIX_FILES_VIEW_MODE = 'files-view-mode:'
export const PREFIX_WORKSPACE_GIT_MODE = 'workspace-git-mode:'
export const PREFIX_CHAT_ROW_HEIGHTS = 'chat-row-heights:'
export const PREFIX_ACTIVE_TAB = 'activeTab:'
export const PREFIX_TILE_ACTIVE_TABS = 'tileActiveTabs:'
export const PREFIX_FOCUSED_TILE = 'focusedTile:'
export const PREFIX_TAB_TREE = 'tabTree:'
export const PREFIX_DIRECTORY_TREE_EXPANDED = 'directory-tree-expanded:'
/** Offline per-Worker usage overview and quota cache (`<workerId>`). See usage.store. */
export const PREFIX_USAGE_WORKER_CACHE = 'usage-worker-cache:'

/** sessionStorage dynamic key prefixes. */
export const PREFIX_FILE_SCROLL = 'fileScroll:'
/** In-session directory listing cache (`childrenCache` + `truncatedDirs`). */
export const PREFIX_DIRECTORY_TREE = 'directoryTree:'

/** Singleton sessionStorage keys (exact-match in the key registry). */
/** The identity of one browser tab that survives a reload. See browserTabIdentity. */
export const KEY_BROWSER_TAB_ID = 'browser-tab-id'
/** Layout edits that exceed the keepalive budget when the page unloads. */
export const KEY_LAYOUT_RELOAD = 'layout-reload'
/** A private revision link waiting for the current browser tab to sign in. */
export const KEY_ARTIFACT_CONTINUATION = 'artifact-continuation'
/**
 * One-shot Desktop relay sequence floors saved across a troubleshooting
 * IndexedDB reset so the reloaded webview starts strictly above the Rust shell
 * and Go sidecar's in-memory owner fences.
 */
export const KEY_RELAY_SEQ_FLOORS = 'relay-seq-floors'

/**
 * The address a user typed into the account email field but has not sent yet.
 *
 * It exists for ONE journey. An account with no password and no passkey can
 * only elevate at its identity provider, and that option is a full-document
 * navigation out of the app and back. Without this the user typed the new
 * address, was asked to verify, came back to an empty field, and had to type
 * it again -- on the one account shape that has no other way to verify.
 *
 * sessionStorage, not localStorage: an unsent address is the tab's business,
 * and it must not reappear in a window the user opens tomorrow. The TTL is a
 * backstop for a tab that survives the round trip and is then abandoned; the
 * field clears itself on a successful send, which is the ordinary end.
 */
export const KEY_EMAIL_CHANGE_DRAFT = 'email-change-draft'
/** Per-window global navigation history trail (semantic anchors only). */
export const KEY_NAV_HISTORY = 'nav-history'

const DAY_MS = 24 * 60 * 60 * 1000
const EDITOR_DRAFT_TTL_MS = 7 * DAY_MS
const HOUR_MS = 60 * 60 * 1000
const MINUTE_MS = 60 * 1000
const REFRESH_THRESHOLD_MS = 3 * HOUR_MS
const CLEANUP_INTERVAL_MS = HOUR_MS
const YEAR_MS = 365 * DAY_MS
/** How long the first sweep waits for an idle window before it runs anyway. */
const IDLE_SWEEP_TIMEOUT_MS = 5000

/**
 * Which account namespace a key is stored under.
 *
 * `account` is the answer for anything a user can be said to own. `device` is
 * the narrow exception: state that fences a resource SHARED by every account on
 * the origin, and which therefore breaks when it is partitioned.
 */
export type StorageScope = 'account' | 'device'

/**
 * One key's registration: how its name is matched, whose namespace it lives in,
 * and how long a value survives without being touched.
 *
 * `scope` is deliberately not optional. `satisfies Record<string, KeySpec>`
 * below turns a new key that omits it into a COMPILE error, so the account
 * question is answered when the key is added rather than discovered later by
 * whoever finds their preferences on someone else's screen.
 */
export interface KeySpec {
  /**
   * `exact` matches the whole logical name; `prefix` matches any name that
   * starts with it.
   *
   * Kept as a field rather than as two tables so scope and TTL sit beside it,
   * but it carries the same rule the two tables did: a singleton must never
   * inherit a TTL because some prefix happens to be its leading substring, so
   * the exact entries are consulted first and never prefix-match.
   */
  readonly match: 'exact' | 'prefix'
  readonly scope: StorageScope
  readonly ttlMs: number
}

/**
 * How a localStorage-family key is READ.
 *
 * The backing store is IndexedDB, which is asynchronous, so this is the one
 * decision the move forced on every key.
 *
 * `sync` keys are MIRRORED IN MEMORY and keep `localStorageGet` /
 * `localStorageSet`. The mirror is the price: every tab holds every sync value
 * for the session and pays for them all on the sign-in path. So the tier is for
 * keys whose reader genuinely cannot await -- a `createSignal` initializer, a
 * `createMemo`, a synchronous `onStorageAccountChange` callback, a constructor.
 *
 * `async` keys are not mirrored and use `localStorageLoad` / `localStorageStore`.
 * It is the answer for everything else, and the answer a NEW key should take
 * unless it can name the reader that cannot await.
 *
 * THE TIER IS ABOUT THE READER, NOT ABOUT THE SIZE. Every family whose VALUE is
 * large is `async`, because a value big enough to matter already had something
 * asynchronous around it. But the converse does not hold: three `sync` families
 * are prefix families with no cap -- `files-show-hidden:`, `files-sort-order:`
 * and `workspace-git-mode:` grow one small row per (worker, directory) or per
 * repository the user ever opens, and the TTL is all that limits them. They keep
 * the synchronous tier because their readers are a `createSignal` initializer
 * and a `createMemo`, and a mirror that evicted one would serve that reader a
 * default it cannot correct.
 */
export type KeyAccess = 'sync' | 'async'

/**
 * One localStorage-family key's registration.
 *
 * `access` is deliberately not optional, for the same reason `scope` is not:
 * `satisfies` below turns a new key that omits it into a COMPILE error, so the
 * question is answered when the key is added rather than discovered later by
 * whoever finds a `createSignal` initializer reading `undefined`.
 *
 * sessionStorage keys carry no `access`. They are still on the Web Storage API,
 * which is synchronous by nature, so the tier is a property of this store alone.
 */
export type LocalKeySpec = LocalKeyRetention & (
  /**
   * A `sync` key MAY declare `monotonic`: merge the value as a HIGH-WATER MARK
   * rather than last-write-wins. Only the two relay sequence marks do. See
   * `KvWriteOptions.monotonic` in `~/lib/browserStorageDb` for what it prevents.
   */
    | (KeySpec & { readonly access: 'sync', readonly monotonic?: true })
  /**
   * An `async` key MAY NOT, and the union is what makes that a COMPILE error
   * rather than a silent nothing. Only `localStorageSet` forwards the flag;
   * `localStorageStore` writes last-write-wins, so an `async` key that declared
   * `monotonic` would read as fenced and be written unfenced -- which is the
   * relay wedge the flag exists to prevent, arriving through the registry.
   */
    | (KeySpec & {
      readonly access: 'async'
      readonly monotonic?: never
      /**
       * Publish post-commit key-only invalidations over BroadcastChannel so
       * peer tabs evict in-memory caches and re-read from IndexedDB on demand.
       */
      readonly publishInvalidation?: true
    })
)

/** What happens to a key when the user deletes the data of the account at Log Out. */
interface LocalKeyRetention {
  /**
   * Keep the row in `deleteAccountData`. A new key omits this, so the deletion
   * takes it: a row that stays by mistake is a leak that nobody notices.
   *
   * These may stay: the settings that the user made for this device, a decision
   * about trust, a change that the Hub did not confirm and that holds no text of
   * the user, and the records of the deletion itself.
   */
  readonly survivesDataDeletion?: true
}

const sidebarSortSpec = {
  match: 'exact',
  scope: 'account',
  ttlMs: YEAR_MS,
  access: 'sync',
  survivesDataDeletion: true,
} as const

/**
 * Every localStorage key, by logical name.
 *
 * The `account` entries are the ordinary case and need no argument: a
 * preference, a cache or a piece of trust state belongs to the user who made
 * it, and a second account on this browser must neither read it nor overwrite
 * it.
 *
 * The two `device` entries are the exception, and it is a narrow one. Both are
 * high-water marks for relay ids that the Go sidecar compares through a
 * strictly-greater owner fence, and that sidecar is PROCESS-WIDE: it outlives a
 * webview reload and it serves every account on the origin. `persistedSeq`
 * spells out the failure -- the mark is the only shared state, so two
 * independent counters mint ids that both pass the fence, and one process's
 * close then tears down a relay another process already adopted, wedging the
 * channel until an app restart. Partitioning them per account rebuilds exactly
 * that. They hold no user data: an id sequence says nothing about who is signed
 * in.
 */
export const LOCAL_KEY_SPECS = {
  // User-level preferences and trust state -- values that should outlive
  // ordinary idle gaps but still self-clean if the app goes unopened for a
  // year. The on-read refresh -- `readMirror` for the `sync` tier and
  // `localStorageLoad` for the `async` one -- pushes the expiration forward once
  // it is within REFRESH_THRESHOLD_MS of the full TTL, so a user who opens the
  // app at any point during the year
  // keeps these forever; a year of total inactivity expires them.
  // `sync`: read inside the synchronous `onStorageAccountChange` callback (see
  // PreferencesContext.reseedBrowserTier), and by `~/lib/terminal` while it
  // constructs an xterm instance.
  [KEY_BROWSER_PREFS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
    survivesDataDeletion: true,
  },
  // `sync`: read from `useMruProviders.mruProviders()`, a plain accessor the
  // render path calls, and from the synchronous `pickDefaultProvider`.
  [KEY_MRU_AGENT_PROVIDERS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // `sync`: read inside `LauncherModelPicker` when opening the model menu.
  [KEY_MRU_LAUNCHER_MODELS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // `sync`: read while mounting Global Search / Docked Search so dock width and
  // non-sensitive UI defaults render on the first paint. Never stores query text or snippets.
  [KEY_SEARCH_UI_PREFS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
    survivesDataDeletion: true,
  },
  // `sync`: read while an artifact group tab mounts, so that the tree pane opens at
  // its width and does not move the gallery after the first paint.
  [KEY_ARTIFACT_GROUP_TREE_WIDTH]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // `sync`: read while the tab mounts, for the same reason.
  [KEY_SIDE_CHATS_LIST_WIDTH]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // `sync`: each read of a branch review asks for the base inside a memo.
  [KEY_REVIEW_BASES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // The worker key pin map. `async`: the pin gateway (readKeyPinState /
  // updateKeyPinState) reads and writes it in strict transactions -- no
  // mirror, no write-behind queue -- so a value a caller sees is a value that
  // reached the database, which is the property a trust decision rests on.
  // The year TTL with the on-read refresh is kept: a year of total inactivity
  // expires the pins, anything less does not.
  [KEY_KEY_PINS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'async',
    survivesDataDeletion: true,
  },
  // The removal revision that guards pin commits (see the constant's doc).
  // `async`, pin-gateway-only, like the map beside it. The TTL is the
  // NONEXPIRING one: the pin gateway stores this row with an infinite
  // expiration and the sweep never selects it, so the revision cannot silently
  // restart at zero. Only this row is exempt from expiry; the pin map expires
  // on its registered year like every other row.
  [KEY_KEY_PINS_REMOVAL_REVISION]: {
    match: 'exact',
    scope: 'account',
    ttlMs: Number.POSITIVE_INFINITY,
    access: 'async',
    survivesDataDeletion: true,
  },
  // Last selected launch directory per Worker, keyed by `<workerId>`. `sync`
  // so `createWorkerDialogContext` and the launcher read it synchronously on
  // open and on Worker switch without flashing an empty folder picker.
  [PREFIX_LAUNCH_DIRECTORY]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Recently chosen launch directories per Worker, keyed by `<workerId>`
  // (`string[]`, most recent first). `sync` so the launcher's Recent folders
  // list reads it synchronously on open and on Worker switch.
  [PREFIX_RECENT_LAUNCH_DIRECTORIES]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [KEY_DRAFT_TABS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'async',
  },
  [KEY_CLOSED_TABS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'async',
  },
  // Pending checkout-pin commands awaiting Hub confirmation or retry across
  // reloads or offline periods. Account-scoped sync tier so `useLayoutRuntime`
  // can hydrate and reconcile them synchronously on bootstrap. A deletion of the
  // data keeps them: they hold random IDs only, and dropping one would undo a pin
  // that the user sees as done.
  [KEY_PENDING_PIN_COMMANDS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
    survivesDataDeletion: true,
  },
  [KEY_LAYOUT_CHECKPOINT]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 10 * MINUTE_MS,
    access: 'async',
  },
  [KEY_PREFERRED_EXTERNAL_APP]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
    survivesDataDeletion: true,
  },
  // Most-recently-used workspaces for this account (most recent first, capped
  // at 100). Head [0] is where the app reopens; [1..n] provide the fallback
  // order when the active workspace is deleted. A year rather than the days
  // per-workspace caches get: this is a preference, not a cache.
  [KEY_LAST_OVERVIEW_VISIT]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [KEY_WORKSPACE_MRU]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // Per-tab MRU stamp map. Stored in IndexedDB (sync tier) so tab recency
  // survives closing/reopening browser tabs and Desktop app restarts.
  [KEY_TAB_MRU]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Per-tab display title cache. Stored in IndexedDB (sync tier, account-scoped)
  // so tabs render their last-known title on frame 0 and while their Worker is
  // offline, until live Worker metadata hydrates.
  [KEY_TAB_TITLES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // The workspace titles. The Hub does not have them, so this copy gives the
  // sidebar its titles on frame 0 and while no Worker is online. A title that a
  // launch gave its workspace also waits here until a Worker has it.
  [KEY_WORKSPACE_TITLES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Per-Worker display name cache. Stored in IndexedDB (sync tier, account-scoped)
  // so Worker rows and pickers render names on frame 0 and while offline.
  [KEY_WORKER_NAMES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Per-Worker icon and theme palette color cache. Stored in IndexedDB (sync
  // tier, account-scoped) so frame 0 and offline Workers paint their icons and
  // colors without waiting on async `PREFIX_WORKER_INFO` reads or E2EE channels.
  [KEY_WORKER_APPEARANCES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Queued Needs Attention acks (`Record<workerId, Record<tabKey, number>>`),
  // where `tabKey` is `"agent:<id>"` or `"terminal:<id>"`. `sync` so
  // `tabAttentionAck.store` reads pending optimistic acks synchronously on
  // mount and on `onStorageAccountChange` without flashing dismissed badges.
  [KEY_PENDING_ATTENTION_ACKS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // How the sidebar orders every workspace section. A preference the user set
  // once, like the browser preferences above -- so a year, not the seven days a
  // per-directory cache takes. `sync`: `createAccountScopedSignal` seeds it from
  // a synchronous `get()`.
  [KEY_WORKSPACE_SORT]: sidebarSortSpec,
  [KEY_LOCATION_SORT]: sidebarSortSpec,
  [KEY_TAB_SORT]: sidebarSortSpec,
  // High-water mark for the desktop userevents relay ids (see useUserEvents).
  // Device-scoped: see the note above the table. `sync` because the allocator is
  // a synchronous `() => number`, and `monotonic` because a smaller mark must
  // never overwrite a larger one.
  [KEY_USER_EVENTS_RELAY_SEQ]: {
    match: 'exact',
    scope: 'device',
    ttlMs: YEAR_MS,
    access: 'sync',
    monotonic: true,
  },
  // High-water mark for the desktop channel relay ids (see relayClaim). Same
  // reason, same sidecar fence.
  [KEY_CHANNEL_RELAY_SEQ]: {
    match: 'exact',
    scope: 'device',
    ttlMs: YEAR_MS,
    access: 'sync',
    monotonic: true,
  },
  // High-water mark for the desktop media relay ids (see mediaRelayClaim).
  // Independent from control relay so media reconnects never displace control.
  [KEY_MEDIA_RELAY_SEQ]: {
    match: 'exact',
    scope: 'device',
    ttlMs: YEAR_MS,
    access: 'sync',
    monotonic: true,
  },

  // Every `async` entry below is an unbounded family whose reader already sits
  // inside an effect or an async function. They are the reason the tier split
  // exists: mirroring them would read a user's whole draft and row-height
  // history into every tab on the sign-in path, which is exactly the cost the
  // move off localStorage was meant to stop paying.
  [PREFIX_EDITOR_DRAFT]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: EDITOR_DRAFT_TTL_MS,
    access: 'async',
    publishInvalidation: true,
  },
  [PREFIX_COMPOSER_SCHEDULE_DRAFT]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: EDITOR_DRAFT_TTL_MS,
    access: 'async',
    publishInvalidation: true,
  },
  [PREFIX_EDITOR_MIN_HEIGHT]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'async',
  },
  [PREFIX_AGENT_SESSION]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'async',
  },
  // `sync`: read synchronously inside a `createMemo` for quote destination
  // routing when an agent tab is unmounted, and avoids an async restore flash
  // when `AgentEditorPanel` mounts.
  [PREFIX_CONTROL_STATE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 1 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_WORKER_INFO]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'async',
  },
  // `sync`: all three are read inside a `createSignal` initializer (see
  // `createPersistedSignal`), so the file list would paint with the wrong
  // hidden-file, sort, or view-mode state and then flip.
  [PREFIX_FILES_SHOW_HIDDEN]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_FILES_SORT_ORDER]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_FILES_VIEW_MODE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'sync',
  },
  // The git mode a repository was last started with, keyed by
  // `<workerId>:<gitToplevel>` (see `gitModeStickyKey`). The TTL is the only
  // thing limiting growth -- there is one entry per repository the user ever
  // starts a workspace in -- and a read refreshes it, so a repository in weekly
  // use never expires while an abandoned one does. `sync`: read from a
  // `createMemo` in WorkspaceSectionMenu, which cannot await.
  [PREFIX_WORKSPACE_GIT_MODE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'sync',
  },
  // Measured chat-row heights (see chatRowHeightPersistence). A warm-start
  // cache: stale entries are harmless (each row's key digest must match its
  // live heightKey to hydrate), so the TTL only limits storage growth.
  [PREFIX_CHAT_ROW_HEIGHTS]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 7 * DAY_MS,
    access: 'async',
  },
  // Per-workspace tab/tile/focus selection state. Stored in IndexedDB (`sync`)
  // so active tabs and focused tiles survive tab close/reopen, new tabs, and
  // Desktop restarts while remaining synchronously readable during restore.
  [PREFIX_ACTIVE_TAB]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_TILE_ACTIVE_TABS]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_FOCUSED_TILE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Sidebar layout and tree expansion state. Stored in IndexedDB (`sync`) so
  // widths, collapsed sections, workspace/worker/directory tree expansion, and
  // per-workspace tab-tree collapse survive tab close/reopen, new tabs, and
  // Desktop restarts while remaining synchronously readable at mount.
  [KEY_SIDEBAR]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Floating Markdown table of contents expanded/minimized preference on wide
  // full-pane viewers. `sync` so `MarkdownToc` reads it synchronously on first
  // paint without flashing expanded then collapsed.
  [KEY_MARKDOWN_TOC_EXPANDED]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Both hold the names of repositories, so **Delete Data** removes them.
  [KEY_WORKSPACE_REPOSITORIES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [KEY_COLLAPSED_WORKSPACE_GROUPS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [KEY_EXPANDED_WORKSPACES]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [KEY_COLLAPSED_WORKERS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  [PREFIX_TAB_TREE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // Expanded directory paths for FilesSection and DirectorySelector, keyed by
  // `<workerId>:<rootPath>:<files|dirs>` under the account namespace. Only the
  // small expanded path list lives here; directory listings stay in
  // `sessionStorage` (`PREFIX_DIRECTORY_TREE`) so restarts fetch fresh entries.
  [PREFIX_DIRECTORY_TREE_EXPANDED]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'sync',
  },
  // User-confirmed links merging two Worker account identities into one quota
  // pool. `sync` so `usage.store` reads links synchronously inside reactive
  // memos without flashing unmerged quota bars.
  [KEY_USAGE_ACCOUNT_LINKS]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  // Cached per-Worker usage overview and quota snapshots for offline display.
  // `async` because the family is unbounded (one entry per Worker) and loaded
  // asynchronously during store hydration.
  [PREFIX_USAGE_WORKER_CACHE]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'async',
  },
  // The two records of `deleteAccountData`. The number is nonexpiring, like the
  // removal revision of the pins: a number that restarted would meet the row of a
  // generation that was deleted before, and every write would then be refused. The
  // row of one deleted generation serves only the tabs that were open during the
  // deletion, so it may expire.
  [KEY_DATA_GENERATION]: {
    match: 'exact',
    scope: 'account',
    ttlMs: Number.POSITIVE_INFINITY,
    access: 'async',
    survivesDataDeletion: true,
  },
  [PREFIX_DELETED_DATA_GENERATION]: {
    match: 'prefix',
    scope: 'account',
    ttlMs: 30 * DAY_MS,
    access: 'async',
    survivesDataDeletion: true,
  },
  [KEY_COMPLETION_EMOJI_FRECENCY]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  [KEY_COMPLETION_ENTITY_FRECENCY]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
  [KEY_COMPLETION_SKIN_TONE]: {
    match: 'exact',
    scope: 'account',
    ttlMs: YEAR_MS,
    access: 'sync',
  },
} as const satisfies Record<string, LocalKeySpec>

interface SessionKeySpec extends KeySpec {
  readonly fixedExpiration?: boolean
}

/**
 * Every sessionStorage key, by logical name.
 *
 * sessionStorage normally clears on tab close, but PWAs and "restore tabs on
 * restart" can keep it alive across sessions — capping retention limits the key
 * set without depending on tab-close cleanup.
 *
 * Only per-tab state lives here: the browser tab identity, transient auth drafts,
 * pending layout edits, file scroll positions, and the directory listing cache.
 * Durable UI state (sidebar layout, workspace/worker/directory tree expansion,
 * tab selection and focus) lives in `LOCAL_KEY_SPECS` (IndexedDB). Without
 * registration the on-load sweep wipes unregistered session keys.
 *
 * Authenticated UI state is account-scoped. A tab outlives a sign-out, so a
 * second account must not inherit its tab pointers or layout.
 * A revision link starts before the account is known. The app verifies
 * authority before using that private continuation.
 */
export const SESSION_KEY_SPECS = {
  // `device`: it identifies the browser tab itself, whichever account signs in there.
  [KEY_BROWSER_TAB_ID]: { match: 'exact', scope: 'device', ttlMs: 30 * DAY_MS },
  [KEY_LAYOUT_RELOAD]: {
    match: 'exact',
    scope: 'account',
    ttlMs: 10 * MINUTE_MS,
    fixedExpiration: true,
  },
  [KEY_ARTIFACT_CONTINUATION]: {
    match: 'exact',
    scope: 'device',
    ttlMs: 10 * MINUTE_MS,
    fixedExpiration: true,
  },
  [KEY_RELAY_SEQ_FLOORS]: {
    match: 'exact',
    scope: 'device',
    ttlMs: 5 * MINUTE_MS,
    fixedExpiration: true,
  },
  // An unsent email address, kept only long enough to survive the OAuth
  // round trip that the elevation prompt sends this account shape on. Half an
  // hour covers a provider that asks the user to sign in again; anything the
  // user still has not sent by then, they are no longer in the middle of.
  [KEY_EMAIL_CHANGE_DRAFT]: { match: 'exact', scope: 'account', ttlMs: 30 * MINUTE_MS },
  [KEY_NAV_HISTORY]: { match: 'exact', scope: 'account', ttlMs: 1 * DAY_MS },

  [PREFIX_FILE_SCROLL]: { match: 'prefix', scope: 'account', ttlMs: 1 * DAY_MS },
  [PREFIX_DIRECTORY_TREE]: { match: 'prefix', scope: 'account', ttlMs: 1 * DAY_MS },
} as const satisfies Record<string, SessionKeySpec>

// ---------------------------------------------------------------------------
// Key helpers
// ---------------------------------------------------------------------------

/** The namespace every stored key carries, and the marker for the scoped family. */
const NAMESPACE = 'leapmux:'
const ACCOUNT_SEGMENT = 'u:'

/**
 * The namespace of a build that predates the key registry.
 *
 * Nothing writes it. The sweep still recognises it, because a browser that ran
 * such a build holds keys that no other code path will ever name, and therefore
 * never deletes.
 */
const RETIRED_NAMESPACE = 'leapmux-'

/**
 * Split each table once, so a lookup is a Map hit plus a short prefix scan.
 *
 * The index carries the two names an error message needs -- the store it
 * describes and the table to register a key in. They are properties of the
 * table, so an index and its labels cannot be paired incorrectly.
 */
function indexSpecs<S extends KeySpec>(specs: Record<string, S>, store: string, table: string) {
  const exact = new Map<string, S>()
  const prefixes: Array<{ name: string, spec: S }> = []
  for (const [name, spec] of Object.entries(specs)) {
    if (spec.match === 'exact')
      exact.set(name, spec)
    else
      prefixes.push({ name, spec })
  }
  return { exact, prefixes, store, table }
}

const LOCAL_INDEX = indexSpecs<LocalKeySpec>(LOCAL_KEY_SPECS, 'localStorage', 'LOCAL_KEY_SPECS')
const SESSION_INDEX = indexSpecs<SessionKeySpec>(SESSION_KEY_SPECS, 'sessionStorage', 'SESSION_KEY_SPECS')

type SpecIndex<S extends KeySpec = KeySpec> = ReturnType<typeof indexSpecs<S>>

/**
 * The registration for a logical name, or null when nothing registers it.
 *
 * Exact entries are consulted FIRST and never prefix-match, so a singleton
 * cannot inherit a TTL because some prefix happens to be its leading substring.
 */
function specFor<S extends KeySpec>(name: string, index: SpecIndex<S>): S | null {
  const exact = index.exact.get(name)
  if (exact !== undefined)
    return exact
  for (const { name: prefix, spec } of index.prefixes) {
    if (name.startsWith(prefix))
      return spec
  }
  return null
}

// ---------------------------------------------------------------------------
// The two localStorage key vocabularies
// ---------------------------------------------------------------------------

type LocalSpecs = typeof LOCAL_KEY_SPECS

type ExactNamesOf<A extends KeyAccess> = {
  [K in keyof LocalSpecs]: LocalSpecs[K] extends { match: 'exact', access: A } ? K : never
}[keyof LocalSpecs] & string

type PrefixNamesOf<A extends KeyAccess> = {
  [K in keyof LocalSpecs]: LocalSpecs[K] extends { match: 'prefix', access: A } ? K : never
}[keyof LocalSpecs] & string

/**
 * A name the SYNCHRONOUS accessors take: an exact `sync` name, or a `sync`
 * prefix followed by anything.
 *
 * A composed key such as `` `${PREFIX_FILES_SHOW_HIDDEN}${workerId}` `` infers
 * as a template literal type and matches with no cast. Using the wrong accessor
 * is therefore a COMPILE error -- and `resolveLocalKey` throws for it too,
 * because a type cannot reach a key built from a runtime `string`.
 */
export type SyncLocalKey = ExactNamesOf<'sync'> | `${PrefixNamesOf<'sync'>}${string}`

/**
 * The names the PIN GATEWAY alone reads and writes.
 *
 * Excluded from both accessor tiers, so `localStorageLoad(KEY_KEY_PINS)` is a
 * compile error rather than a read that treats a failed transaction as an
 * empty pin map. `resolveLocalKey` enforces the same rule at runtime, for a
 * caller the types cannot see.
 */
type PinGatewayName = typeof KEY_KEY_PINS | typeof KEY_KEY_PINS_REMOVAL_REVISION

/** A name the ASYNCHRONOUS accessors take. See {@link SyncLocalKey}. */
export type AsyncLocalKey = Exclude<ExactNamesOf<'async'>, PinGatewayName> | `${PrefixNamesOf<'async'>}${string}`

/** Returns the TTL in ms for a registered localStorage name, or null if unknown. */
export function getTtlForKey(name: string): number | null {
  return specFor(name, LOCAL_INDEX)?.ttlMs ?? null
}

// ---------------------------------------------------------------------------
// The account namespace
// ---------------------------------------------------------------------------

/**
 * A composed storage account: `encodeURIComponent(hubOrigin) + '/' +
 * encodeURIComponent(hubUserId)`, the namespace every `account`-scoped key
 * resolves under. NOT a Hub user id.
 */
export type StorageAccount = string & { readonly _brand: 'storage-account' }

/**
 * The raw user id the Hub reports (`UserMaterialized.user_id`), the CRDT's
 * tenant. NOT a storage account: the account carries the Hub origin and is
 * percent-encoded, so the two never compare equal. The brands make passing one
 * where the other belongs a compile error.
 */
export type HubUserId = string & { readonly _brand: 'hub-user-id' }

/** The account every `account`-scoped key resolves under, or null before sign-in. */
let storageAccount: StorageAccount | null = null

/** One mirrored row, exactly as the database holds it. */
interface MirrorEntry {
  v: unknown
  e: number
}

/**
 * The synchronous tier, in memory, keyed by the STORED key.
 *
 * By the stored key rather than the logical name, because every other party
 * that talks about a row speaks stored keys: the write queue, the cross-tab
 * message (which may name an account that is not this one), the sweep, and
 * `parseStoredKey`. Keying by name would need a translation at each of those,
 * and each translation is a place to answer the account question differently.
 *
 * Holds the DEVICE rows plus the CURRENT account's synchronous rows. Another
 * account's rows stay on disk untouched, which is exactly what the sweep already
 * means by "keeps another account's fresh keys".
 */
const mirror = new Map<string, MirrorEntry>()

// The revision protects peer reads that overlap a local commit.
let preferenceMirrorRevision = 0
let preferenceReadToken: object | undefined
let preferenceHydration: { key: string, changed: boolean } | undefined
/**
 * Non-preference synchronous mutations (both local writes and peer broadcasts)
 * observed while `prepareStorageAccount` is open for `account`. Preserved
 * across `installMirror` even if a local write already flushed out of the write
 * queue or a peer broadcast arrived before `prepared.commit()` runs.
 */
let syncHydration: {
  readonly account: StorageAccount
  readonly mutations: Map<string, { entry: MirrorEntry | null, monotonic: boolean }>
} | undefined

/** Which account's rows the mirror holds, or null before the first hydration. */
let mirroredAccount: StorageAccount | null = null

/**
 * The account whose data was deleted while this page uses its namespace. It holds
 * no data and accepts none until the page loads the account again, which a
 * sign-in does. See `deleteAccountData`.
 */
let deletedAccount: StorageAccount | null = null

/**
 * Which generation of its data this page loaded for each account. An account is
 * absent when the read failed, and then only `deletedAccount` refuses its writes.
 */
const loadedGenerations = new Map<StorageAccount, number>()

/** The newest generation of each account that this page knows to be deleted. */
const deletedGenerations = new Map<StorageAccount, number>()

/** The deletions that this page runs now, so that a sign-in reads after them. */
const runningDeletions = new Map<StorageAccount, Promise<boolean>>()

/** Bumped by every hydration; one whose token went stale discards its rows. */
let hydrationToken = 0

/**
 * The stored key for `name` under `account`.
 *
 * The id is PERCENT-ENCODED, so the ':' that ends the account segment cannot
 * occur inside it and the parse back is unambiguous for ANY id the hub mints.
 * The alternative -- assert that ids are drawn from `[A-Za-z0-9]`, as
 * `internal/util/id` draws them today -- restates a backend property in the
 * frontend and turns the day it changes into a throw at sign-in, which
 * `AuthContext` can only report as a failed bootstrap. Encoding is the identity
 * function over that alphabet, so the stored keys are the same either way.
 *
 * Exported for the tests and the E2E helpers, which have to specify a key for
 * an account other than the signed-in one. Production never does -- `storedKeyFor`
 * answers that, and the accessors do it themselves.
 */
export function accountStorageKey(account: string, name: string): string {
  return `${NAMESPACE}${ACCOUNT_SEGMENT}${encodeURIComponent(account)}:${name}`
}

/** The prefix every key of `account` carries. For a caller that matches a whole namespace. */
export function accountStorageKeyPrefix(account: string): string {
  return accountStorageKey(account, '')
}

/**
 * Composes a storage account from a Hub origin and a user id. The bundled
 * origin serves solo mode and every remote Hub, so the account is the pair of
 * Hub and user. Two Hubs behind one origin can no longer share a namespace
 * when their user ids collide.
 */
export function storageAccountFor(hub: string, hubUserId: string): StorageAccount {
  return `${encodeURIComponent(hub)}/${encodeURIComponent(hubUserId)}` as StorageAccount
}

/**
 * The Hub user id a storage account identifies — the inverse of `storageAccountFor`.
 *
 * `storageAccountFor` composes `encodeURIComponent(hub) + '/' + encodeURIComponent(hubUserId)`,
 * and `encodeURIComponent` emits no `/`, so the last `/` separates the pair and
 * its tail decodes back to the user id. An account with NO separator is not a
 * composed account: the writer composes (`setStorageAccountForTests` under
 * `TEST_HUB`), so the bare form whose account IS its user id no longer exists,
 * and a bare string here is a programmer error. It throws rather than guess,
 * because the old fallback read a slash-bearing bare id as a `(hub, user)` pair
 * -- an account that identified the wrong user.
 *
 * Use it wherever a value in the CRDT's identity domain (`UserCrdtState.userId`,
 * the raw `user_id` the Hub reports) meets a storage account. The two never
 * compare equal: the account carries the Hub origin and is percent-encoded.
 */
export function storageAccountUserId(account: StorageAccount): HubUserId
export function storageAccountUserId(account: StorageAccount | null): HubUserId | null
export function storageAccountUserId(account: StorageAccount | null): HubUserId | null {
  if (account === null)
    return null
  const separator = account.lastIndexOf('/')
  if (separator === -1)
    throw new Error(`Invalid storage account id "${account}": a composed account carries a '/' separator.`)
  return decodeURIComponent(account.slice(separator + 1)) as HubUserId
}

/** The stored key for a `device`-scoped `name`. */
function deviceStorageKey(name: string): string {
  return `${NAMESPACE}${name}`
}

/**
 * What moved an account's data under a mirror of it.
 *
 * - `adopted`: the page now uses another account, or a new session of the same one.
 * - `deleted`: the user signed out and deleted the data of the account. Nobody is
 *   signed in, and the rows that survive are the only ones left to read.
 */
export type StorageAccountChange = 'adopted' | 'deleted'

type StorageAccountListener = (change: StorageAccountChange) => void

/** Listeners that `setStorageAccount` and `deleteAccountData` notify. */
const accountListeners = new Set<StorageAccountListener>()

/**
 * Notify a listener when the storage account changes or starts a new session, and
 * when its data is deleted.
 *
 * For a cache that MIRRORS an account-scoped key in memory. The mirror belongs
 * to the account it was read for, so it has to be dropped or re-read when the
 * namespace moves; a subscription is what makes that automatic rather than a
 * step each such cache has to remember.
 *
 * `setStorageAccount` calls the listeners synchronously, which is the property
 * a subscriber depends on: the namespace and every mirror of it move in the same
 * step, before the signal that carries the identity notifies, so no render effect
 * can observe one without the other.
 */
export function onStorageAccountChange(listener: StorageAccountListener): () => void {
  accountListeners.add(listener)
  return () => accountListeners.delete(listener)
}

/**
 * Point every `account`-scoped key at the account's namespace.
 *
 * Call this SYNCHRONOUSLY as the identity is written, before the signal that
 * carries it notifies. A render effect runs ahead of a user effect in the same
 * flush, so a subscriber can mount and read storage while an effect-based call
 * is still queued -- and it would read the previous account's values.
 *
 * IT NEVER RETURNS TO NULL, which is why it takes no null. Signing out tears
 * down the authenticated tree, and the writes that teardown makes -- a draft
 * flush, a layout snapshot -- belong to the account that is LEAVING. Clearing
 * the namespace would make each of them throw on the way out. A reader that
 * needs "is anyone signed in RIGHT NOW" must ask the identity, not this module:
 * `hasStorageAccount` answers whether a namespace exists to write into, which
 * stays true after a sign-out.
 */
export function setStorageAccount(account: StorageAccount, options: { newSession?: boolean } = {}): void {
  if (account === '')
    throw new Error('Invalid storage account id: the id must not be empty.')
  // A sign-in can adopt the same account after its device settings were cleared.
  // Ordinary user refreshes keep the current session.
  if (account === storageAccount) {
    if (options.newSession === true) {
      for (const listener of accountListeners)
        listener('adopted')
    }
    return
  }
  // The changes in an open batch belong to the current storage account.
  if (browserPrefBatchOpen())
    throw new Error('Cannot change the storage account while a browser-preference batch is open.')
  // THE MIRROR IS THE SYNCHRONOUS TIER, so pointing the namespace at an account
  // whose rows were never loaded would serve every consumer its built-in default
  // and then overwrite the stored values with those defaults on the first write.
  //
  // The invariant this establishes -- `hasStorageAccount()` implies the mirror
  // holds that account's rows -- is what every synchronous reader in the app
  // rests on, so it is checked HERE, at the one writer, rather than discovered
  // later at some unrelated read.
  if (mirroredAccount !== account) {
    throw new Error(
      `Storage account "${account}" is not hydrated. `
      + `Await hydrateStorageAccount(account) before setStorageAccount(account).`,
    )
  }
  storageAccount = account
  for (const listener of accountListeners)
    listener('adopted')
}

/** The account whose namespace synchronous storage operations currently use. */
export function storageAccountId(): StorageAccount | null {
  return storageAccount
}

/** Whether an account namespace is available, i.e. whether an identity resolved. */
export function hasStorageAccount(): boolean {
  return storageAccount !== null
}

/**
 * Drop the account namespace and its account listeners. FOR TESTS ONLY.
 *
 * Production has no path back to "no account": see `setStorageAccount`.
 */
export function resetStorageAccountForTests(): void {
  storageAccount = null
  accountListeners.clear()
}

/**
 * The sentinel Hub origin `setStorageAccountForTests` composes its account
 * under. A fixed origin, so one user id maps to exactly one test account and
 * the setter keeps its single job: move the namespace to THIS suite's identity.
 */
export const TEST_HUB = 'https://hub.example.com'

/**
 * Move the namespace to the account `hubUserId` composes under `TEST_HUB`,
 * synchronously, without reading a database. FOR TESTS.
 *
 * The parameter is a RAW Hub user id, and the account is composed HERE. Only
 * the writer composing closes the ambiguity between a slash-bearing user id and
 * a `(hub, user)` pair: the two then encode to different accounts, and no
 * caller can hand the setter a composed account by mistake.
 *
 * Production must `await hydrateStorageAccount` first, because it has rows on
 * disk to load and a synchronous reader downstream that would otherwise take
 * its default. A test has none unless it wrote them, and it wrote them into the
 * mirror -- which is keyed by the STORED key, so the outgoing account's rows
 * simply become unreachable rather than needing to be dropped. That models the
 * disk exactly: another account's rows are still there, and only its own
 * namespace can identify them.
 *
 * A test that seeds a DATABASE and wants it read awaits `hydrateStorageAccount`
 * itself. A test that needs an account of ANOTHER Hub composes it with
 * `storageAccountFor` and moves through `hydrateStorageAccount` +
 * `setStorageAccount`, the production seam.
 */
export function setStorageAccountForTests(hubUserId: string): void {
  if (hubUserId === '')
    throw new Error('Invalid storage account id: the user id must not be empty.')
  const account = storageAccountFor(TEST_HUB, hubUserId)
  hydrationToken++
  preferenceHydration = undefined
  syncHydration = undefined
  mirroredAccount = account
  deletedAccount = null
  setStorageAccount(account)
}

/**
 * The stored key `spec` puts `name` at, or null while an `account`-scoped name
 * has no account to resolve under.
 *
 * The one statement of the layout decision, so `storedKeyFor` and `resolveKey`
 * cannot answer it differently. They differ only in what they do with the null.
 */
function composeKey(name: string, spec: KeySpec, accountId: StorageAccount | null = storageAccount): string | null {
  if (spec.scope === 'device')
    return deviceStorageKey(name)
  return accountId === null
    ? null
    : accountStorageKey(accountId, name)
}

/**
 * The key `name` is stored under right now, or null while no account is set.
 *
 * For a caller that must COMPARE against a stored key it did not write, such as
 * the cross-tab `storage` listener: a null answer correctly matches no event,
 * where a throw would take down an event handler that fires on any tab's write.
 *
 * An UNREGISTERED name throws, as it does everywhere else in this module. Null
 * would be indistinguishable from "no account yet" at the one caller, so a
 * misspelled name would disable cross-tab sync in silence -- which is the exact
 * failure this listener already shipped with once.
 */
export function storedKeyFor(name: string): string | null {
  const spec = specFor(name, LOCAL_INDEX) ?? specFor(name, SESSION_INDEX)
  if (spec === null) {
    throw new Error(
      `Unknown storage key: "${name}". Register it in browserStorage.ts `
      + `(LOCAL_KEY_SPECS or SESSION_KEY_SPECS).`,
    )
  }
  return composeKey(name, spec)
}

/**
 * Where `name` is stored, and how long its value lives.
 *
 * Throws for an unregistered name, and for an `account`-scoped name while no
 * account is set. Both are programming errors that must not degrade quietly:
 * the first would write a key the sweep deletes on the next load, and the second
 * would write one account's value where no account can own it.
 */
function resolveKey<S extends KeySpec>(
  name: string,
  index: SpecIndex<S>,
  accountId: StorageAccount | null = storageAccount,
): { key: string, ttl: number, spec: S } {
  const spec = specFor(name, index)
  if (spec === null) {
    throw new Error(
      `Unknown ${index.store} key: "${name}". Register it in browserStorage.ts (${index.table}).`,
    )
  }
  const key = composeKey(name, spec, accountId)
  if (key === null) {
    throw new Error(
      `No storage account is set for account-scoped key "${name}". Call setStorageAccount() `
      + `once the identity resolves, or register the key as scope: 'device' in browserStorage.ts.`,
    )
  }
  return { key, ttl: spec.ttlMs, spec }
}

/**
 * `resolveKey` for the localStorage family, plus the tier check.
 *
 * The tier is enforced at RUNTIME as well as in the types, because the types
 * cannot reach a key composed from a runtime `string`, a JavaScript caller, or
 * an E2E helper. The message identifies the accessor to use, so a mismatch reads
 * as an instruction rather than a puzzle.
 *
 * The PIN GATEWAY names get their own refusal first: their rows are read and
 * written only by `readKeyPinState` / `updateKeyPinState`, because those are
 * the paths that validate the record and commit atomically. A generic accessor
 * over a pin row would read a failed transaction as an empty pin map.
 */
function resolveLocalKey(name: string, access: KeyAccess): { key: string, ttl: number, spec: LocalKeySpec } {
  if (isPinGatewayName(name)) {
    throw new Error(
      `Storage key "${name}" holds key pins. Use readKeyPinState / updateKeyPinState.`,
    )
  }
  const resolved = resolveKey(name, LOCAL_INDEX)
  if (resolved.spec.access !== access) {
    const use = resolved.spec.access === 'sync'
      ? 'localStorageGet / localStorageSet / localStorageRemove'
      : 'localStorageLoad / localStorageStore / localStorageDrop'
    throw new Error(
      `Storage key "${name}" is registered as access: '${resolved.spec.access}'. Use ${use}.`,
    )
  }
  return resolved
}

/** Whether `name` is one of the two pin rows the pin gateway owns. */
function isPinGatewayName(name: string): name is PinGatewayName {
  return name === KEY_KEY_PINS || name === KEY_KEY_PINS_REMOVAL_REVISION
}

// ---------------------------------------------------------------------------
// Reading a key back off the wire (the sweep)
// ---------------------------------------------------------------------------

/**
 * Split a key AS STORED into the scope it was written under and the logical
 * name it was written for, or null for anything this module could not have
 * written.
 *
 * The id segment is percent-encoded (see `accountStorageKey`), so the first ':'
 * ends it whatever the id holds. The segment is only VALIDATED here, never used:
 * the sweep judges a key by its name and scope, and which account owns it is
 * deliberately not part of that decision. A truncated segment, or one carrying a
 * malformed escape, returns null and the sweep treats the key as unknown.
 *
 * Exported for the tests and the E2E helpers, which select stored keys by their
 * logical name without restating the layout of a stored key.
 */
export function parseStoredKey(stored: string): { scope: StorageScope, name: string } | null {
  if (!stored.startsWith(NAMESPACE))
    return null
  const rest = stored.slice(NAMESPACE.length)
  if (!rest.startsWith(ACCOUNT_SEGMENT))
    return { scope: 'device', name: rest }
  const body = rest.slice(ACCOUNT_SEGMENT.length)
  const separator = body.indexOf(':')
  if (separator <= 0)
    return null
  try {
    decodeURIComponent(body.slice(0, separator))
  }
  catch {
    // A malformed escape ("%ZZ") is not something this module wrote.
    return null
  }
  return {
    scope: 'account',
    name: body.slice(separator + 1),
  }
}

/**
 * The TTL for a key as it sits in storage, or null when nothing registers it
 * under the scope it carries.
 *
 * Deliberately independent of the current account: the sweep runs before any
 * identity resolves and must judge every account's keys, keeping the ones that
 * are merely someone else's. A scope MISMATCH is unknown rather than a fallback
 * — that is what retires a flat key left by an earlier build, and what stops a
 * scoped copy of a device key from masquerading as registered.
 */
function ttlForStoredKey(stored: string, index: SpecIndex): number | null {
  const parsed = parseStoredKey(stored)
  if (parsed === null)
    return null
  const spec = specFor(parsed.name, index)
  if (spec === null || spec.scope !== parsed.scope)
    return null
  return spec.ttlMs
}

export function getTtlForStoredKey(stored: string): number | null {
  return ttlForStoredKey(stored, LOCAL_INDEX)
}

export function getSessionTtlForStoredKey(stored: string): number | null {
  return ttlForStoredKey(stored, SESSION_INDEX)
}

/** Whether the sweep should KEEP `stored` when its wrapper is fresh. */
function isRegisteredLocalKey(stored: string): boolean {
  return ttlForStoredKey(stored, LOCAL_INDEX) !== null
}

/** Whether the sweep should KEEP `stored` when its wrapper is fresh. */
function isRegisteredSessionKey(stored: string): boolean {
  return ttlForStoredKey(stored, SESSION_INDEX) !== null
}

/** Type guard: checks if a parsed value has the wrapped format { v, e }. */
export function isWrappedValue(raw: unknown): raw is { v: unknown, e: number } {
  return (
    typeof raw === 'object'
    && raw !== null
    && !Array.isArray(raw)
    && 'v' in raw
    && 'e' in raw
    && typeof (raw as Record<string, unknown>).e === 'number'
  )
}

/**
 * Check if a wrapped value's expiration should be refreshed on read.
 * Returns true if the expiration was last refreshed more than 3 hours ago
 * (i.e. the remaining lifetime is shorter than TTL minus 3 hours).
 */
export function shouldRefreshExpiration(e: number, ttlMs: number, now = Date.now()): boolean {
  return e < now + ttlMs - REFRESH_THRESHOLD_MS
}

// ---------------------------------------------------------------------------
// Safe localStorage wrappers
// ---------------------------------------------------------------------------

/**
 * Read and unwrap a dynamic key's value, handling expiration and refresh.
 * Returns the unwrapped value, or undefined if missing/expired/malformed.
 */
function readDynamic(storage: Storage, key: string, ttl: number, refreshExpiration = true): unknown {
  const raw = storage.getItem(key)
  if (raw === null)
    return undefined

  const parsed = JSON.parse(raw)
  if (!isWrappedValue(parsed))
    return undefined

  if (parsed.e <= Date.now()) {
    storage.removeItem(key)
    return undefined
  }

  if (refreshExpiration && shouldRefreshExpiration(parsed.e, ttl)) {
    // In a `try` OF ITS OWN. The refresh is a best-effort extension of a value
    // that is already read and parsed, and every caller wraps this whole
    // function in a catch that answers `undefined`. A refused write -- the
    // origin quota, which per-account partitioning reaches sooner -- would
    // therefore discard a value that is still on disk, and every device
    // preference would revert to its default while the document was intact.
    try {
      parsed.e = Date.now() + ttl
      storage.setItem(key, JSON.stringify(parsed))
    }
    catch { /* the value stands; it simply expires on its original schedule */ }
  }

  return parsed.v
}

/** Write a value wrapped with a TTL expiration to `storage`. */
function writeWrapped(storage: Storage, key: string, value: unknown, ttl: number): void {
  storage.setItem(key, JSON.stringify({ v: value, e: Date.now() + ttl }))
}

/**
 * Report a sessionStorage write that failed, and continue.
 *
 * ONLY sessionStorage reaches here. The localStorage family moved to IndexedDB,
 * whose write queue reports its own refusals; see `reportWriteFailure` in
 * `~/lib/browserStorageDb`, which is a separate function for a separate store
 * and shares no wording this one could drift from.
 *
 * A failed write is still not an error a caller can act on -- a scroll position
 * or a directory listing cache has nowhere else to go -- so it stays swallowed.
 * But a REFUSAL must not be silent: the usual cause is the origin quota, every
 * key is partitioned per account, and the symptom a user reports is "my tab
 * cache stops saving" with nothing anywhere to point at the cause.
 *
 * A `ReferenceError` is the other case and it is not a refusal: it means the
 * environment has no such global at all, which is true of Node -- server-side
 * rendering, and the E2E harness that drives the channel code outside a browser.
 * That is an expected property of where the code runs, so it stays at debug and
 * does not put a warning on the console for every write.
 */
function reportWriteFailure(name: string, err: unknown): void {
  const message = `sessionStorage write failed for "${name}"; the value is not persisted`
  if (err instanceof ReferenceError)
    log.debug(message, err)
  else
    log.warn(message, err)
}

// ---------------------------------------------------------------------------
// The mirror: the synchronous tier's view of the database
// ---------------------------------------------------------------------------

/** The local names whose registration satisfies `predicate`, computed once. */
function namesWhere(predicate: (spec: LocalKeySpec) => boolean): string[] {
  return Object.entries(LOCAL_KEY_SPECS)
    .filter(([, spec]) => predicate(spec))
    .map(([name]) => name)
}

/**
 * The three name lists the hydration reads, PARTITIONED so no name appears in
 * two of them.
 *
 * The two relay marks are `exact`, `sync` AND `device` at once, so a plain
 * "every sync exact name" list and a separate "every device name" list both
 * hold them -- and the hydration then asks for each of those keys twice.
 * Scoping the account list to `scope: 'account'` is what makes the three lists
 * disjoint, and it is also what lets each one compose its keys with the one
 * function that answers for its scope.
 */
const SYNC_EXACT_ACCOUNT_NAMES = namesWhere(spec => spec.match === 'exact' && spec.access === 'sync' && spec.scope === 'account')

/** Every account-scoped `sync` local prefix. */
const SYNC_PREFIX_NAMES = namesWhere(spec => spec.match === 'prefix' && spec.access === 'sync' && spec.scope === 'account')

/** The device-scoped names, which every account shares. */
const DEVICE_NAMES = namesWhere(spec => spec.scope === 'device')

/**
 * Load the account's synchronous rows, plus the device rows, into the mirror.
 *
 * AWAIT THIS BEFORE `setStorageAccount(account)`. It deliberately does NOT move
 * the namespace itself: that move must stay synchronous and adjacent to the
 * identity write, which is the ordering `AuthContext` and `PreferencesContext`
 * are built on.
 *
 * IT NEVER REJECTS. No IndexedDB, an open that failed and a read that threw all
 * leave an empty mirror for this account, which reads as "no stored value" and
 * takes every consumer's built-in default -- the same outcome as a fresh
 * profile, and never a reason a user cannot sign in.
 *
 * The device rows are loaded here too rather than at module evaluation. Their
 * one reader, `relayClaim.claim()`, runs in a channel-wrapper constructor with
 * no lifecycle hook to wait on -- but a channel only opens for an authenticated
 * session, so this gate is already ahead of it, and doing the work here keeps
 * the module free of asynchronous side effects at import time.
 */
export interface PreparedStorageAccount {
  commit: () => boolean
  /**
   * Release mid-hydration tracking state when the caller abandons this
   * preparation without calling `commit()`. Safe to call repeatedly or after
   * a newer `prepareStorageAccount` has already superseded this token.
   */
  cancel: () => void
}

/** What a hydration read: the rows of the mirror, and the generation that they belong to. */
interface AccountRows {
  readonly rows: readonly KvRow[]
  /** Null when the database did not answer. */
  readonly generation: number | null
}

const NO_ACCOUNT_ROWS: AccountRows = { rows: [], generation: null }

function splitGeneration(account: StorageAccount, rows: readonly KvRow[] | null): AccountRows {
  if (rows === null)
    return NO_ACCOUNT_ROWS
  const generationKey = accountStorageKey(account, KEY_DATA_GENERATION)
  return {
    rows: rows.filter(row => row.k !== generationKey),
    generation: parseDataGeneration(rows.find(row => row.k === generationKey)),
  }
}

/**
 * Deadline for hydrating the synchronous mirror during sign-in and session
 * restore (milliseconds).
 *
 * `openKv` already bounds a hung `indexedDB.open`, but a wedged IDB read
 * transaction after open would still leave `AuthContext.setUser` awaiting
 * forever (wedging `BrowserSignIn` in `completing` and `BootSplash` in
 * `Restoring session`). Racing the read against this deadline falls back
 * to built-in defaults instead of blocking sign-in.
 */
export const STORAGE_HYDRATION_TIMEOUT_MS = 10_000

function readSyncRowsWithTimeout(account: StorageAccount, timeoutMs: number): Promise<KvRow[] | null> {
  return new Promise<KvRow[] | null>((resolve, reject) => {
    let settled = false
    const timer = setTimeout(() => {
      if (settled)
        return
      settled = true
      log.warn('browser storage hydration timed out; this session runs on defaults', { timeoutMs })
      resolve(null)
    }, timeoutMs)
    readSyncRows(account).then(
      (rows) => {
        clearTimeout(timer)
        if (settled)
          return
        settled = true
        resolve(rows)
      },
      (err: unknown) => {
        clearTimeout(timer)
        if (settled)
          return
        settled = true
        reject(err)
      },
    )
  })
}

// This read races sign-in. It must neither change the outgoing namespace
// nor extend the lifetime of a checkpoint that the Hub may have evicted.
export async function readPreparedLayoutCheckpoint(account: StorageAccount): Promise<{ value: unknown, generation: number, expiresAt: number } | undefined> {
  const key = accountStorageKey(account, KEY_LAYOUT_CHECKPOINT)
  const generationKey = accountStorageKey(account, KEY_DATA_GENERATION)
  const result = await readKvKeysAndPrefixes([key, generationKey], [])
  const { rows, generation } = splitGeneration(account, result)
  const row = rows.find(r => r.k === key)
  const marker = result?.find(r => r.k === generationKey)
  if (!row || !Number.isFinite(row.e) || row.e <= Date.now() || generation === null || (marker && marker.v !== generation))
    return undefined
  return { value: row.v, generation, expiresAt: row.e }
}

export function hasLayoutCheckpointReadAuthority(account: StorageAccount, generation: number): boolean {
  return loadedGenerations.get(account) === generation
    && !runningDeletions.has(account) && account !== deletedAccount
    && (deletedGenerations.get(account) ?? -1) < generation
}

export function canAdoptLayoutCheckpoint(account: StorageAccount, generation: number, expiresAt: number): boolean {
  return Number.isFinite(expiresAt) && expiresAt > Date.now()
    && hasLayoutCheckpointReadAuthority(account, generation)
}

export async function prepareStorageAccount(account: StorageAccount): Promise<PreparedStorageAccount> {
  const token = ++hydrationToken
  // ALREADY HYDRATED FOR THIS ACCOUNT: nothing to do. The token still moves
  // first, so a hydration for a DIFFERENT account that is still in flight
  // cannot install its rows over the mirror this one is keeping.
  //
  // This is not only an optimization. `AuthContext.setUser` runs on every
  // `refreshUser` and every adopted account reply, and each settings mutation
  // causes one -- so without this a
  // routine profile save re-reads the whole synchronous tier and rebuilds the
  // mirror from disk, discarding any write this tab issued but has not flushed.
  // The BroadcastChannel keeps the mirror current across tabs, and the sweep
  // publishes its own evictions, so a re-read buys nothing.
  //
  // An account whose data was deleted is the exception: the mirror holds what
  // survived, and the page needs the new generation before it may write.
  if (mirroredAccount === account && deletedAccount !== account) {
    preferenceHydration = undefined
    syncHydration = undefined
    return {
      commit: () => token === hydrationToken,
      cancel: () => {},
    }
  }
  const preferences = {
    key: accountStorageKey(account, KEY_BROWSER_PREFS),
    changed: false,
  }
  const syncMutations = new Map<string, { entry: MirrorEntry | null, monotonic: boolean }>()
  preferenceHydration = preferences
  syncHydration = { account, mutations: syncMutations }
  let loaded: AccountRows = NO_ACCOUNT_ROWS
  try {
    await runningDeletions.get(account)
    // Another tab can delete the data while this read runs. Its message then
    // arrives before the read ends, and the rows of this read are gone. Only a
    // message that arrived meanwhile repeats the read, so a database that lost its
    // records cannot repeat it for ever.
    let known: number | undefined
    do {
      known = deletedGenerations.get(account)
      loaded = splitGeneration(account, await readSyncRowsWithTimeout(account, STORAGE_HYDRATION_TIMEOUT_MS))
    } while (deletedGenerations.get(account) !== known)
  }
  catch (err) {
    log.warn('browser storage hydration failed; this session runs on defaults', err)
  }
  // A newer identity started hydrating while this one was in flight. Installing
  // now would put the outgoing account's rows under the incoming account's
  // namespace -- the exact leak the scoping exists to close.
  return {
    commit: () => {
      if (token !== hydrationToken)
        return false
      preferenceHydration = undefined
      syncHydration = undefined
      installMirror(account, loaded.rows, syncMutations)
      if (deletedAccount === account)
        deletedAccount = null
      if (loaded.generation === null)
        loadedGenerations.delete(account)
      else
        loadedGenerations.set(account, loaded.generation)
      if (preferences.changed)
        void reloadBrowserPreferenceMirror(preferences.key)
      return true
    },
    cancel: () => {
      if (token !== hydrationToken)
        return
      hydrationToken++
      preferenceHydration = undefined
      syncHydration = undefined
    },
  }
}

export async function hydrateStorageAccount(account: StorageAccount): Promise<void> {
  const prepared = await prepareStorageAccount(account)
  prepared.commit()
}

/**
 * The rows the mirror needs, and the generation of the data: one keyed lookup for
 * the exact names, one bound range per synchronous prefix family. Null when the
 * database did not answer.
 *
 * Deliberately NOT one scan of `accountStorageKeyPrefix(account)`. That would
 * also materialize every `chat-row-heights:` and `local-messages:` row -- the
 * unbounded families -- on the sign-in path, which is precisely the cost the
 * tier split exists to avoid. A handful of index ranges is cheap; reading a
 * megabyte of drafts is not.
 */
async function readSyncRows(account: StorageAccount): Promise<KvRow[] | null> {
  // The two lists are disjoint by construction, so each name composes under the
  // one function that answers for its scope and no key is requested twice.
  const exactKeys = [
    ...SYNC_EXACT_ACCOUNT_NAMES.map(name => accountStorageKey(account, name)),
    accountStorageKey(account, KEY_DATA_GENERATION),
    ...DEVICE_NAMES.map(name => deviceStorageKey(name)),
  ]
  const accountPrefix = accountStorageKeyPrefix(account)
  const prefixes = SYNC_PREFIX_NAMES.map(prefix => accountPrefix + prefix)
  return readKvKeysAndPrefixes(exactKeys, prefixes)
}

function recordSyncHydration(key: string, entry: MirrorEntry | null, monotonic: boolean): void {
  if (syncHydration === undefined)
    return
  const mutations = syncHydration.mutations
  if (entry === null) {
    mutations.set(key, { entry: null, monotonic: false })
    return
  }
  const prev = mutations.get(key)
  // A put that follows a mid-hydration delete (or an earlier non-monotonic put)
  // keeps replacement semantics so `installMirror` does not merge a corrupt
  // disk value back over a reset.
  const effectiveMonotonic = monotonic && (prev === undefined || prev.monotonic)
  const nextEntry = effectiveMonotonic && prev?.entry != null
    ? mergeMonotonicEntry(prev.entry, entry, Date.now())
    : { v: entry.v, e: entry.e }
  mutations.set(key, { entry: nextEntry, monotonic: effectiveMonotonic })
}

function setSyncMirror(key: string, entry: MirrorEntry, monotonic: boolean): void {
  mirror.set(key, entry)
  recordSyncHydration(key, { v: entry.v, e: entry.e }, monotonic)
}

function deleteSyncMirror(key: string): void {
  mirror.delete(key)
  recordSyncHydration(key, null, false)
}

function localSpecForStoredKey(stored: string): LocalKeySpec | null {
  const parsed = parseStoredKey(stored)
  if (parsed === null)
    return null
  const spec = specFor(parsed.name, LOCAL_INDEX)
  if (spec === null || spec.scope !== parsed.scope)
    return null
  return spec
}

/**
 * Whether an unexpired numeric `existing` entry blocks `incomingValue` under
 * monotonic high-water-mark semantics. Rejects `NaN` so a corrupt `NaN` never
 * overwrites a valid high-water mark.
 */
function isMonotonicBlocked(
  existing: MirrorEntry | undefined,
  incomingValue: unknown,
  now: number,
  strictGreater = false,
): boolean {
  if (existing === undefined || existing.e <= now)
    return false
  if (typeof existing.v !== 'number' || Number.isNaN(existing.v))
    return false
  if (typeof incomingValue !== 'number')
    return false
  if (Number.isNaN(incomingValue))
    return true
  return strictGreater
    ? existing.v > incomingValue
    : existing.v >= incomingValue
}

function mergeMonotonicEntry(existing: MirrorEntry | undefined, incoming: MirrorEntry, now: number): MirrorEntry {
  if (isMonotonicBlocked(existing, incoming.v, now))
    return { v: existing!.v, e: incoming.e }
  return { v: incoming.v, e: incoming.e }
}

/**
 * Replace the mirror with `rows`, dropping whatever the previous account left.
 *
 * A row that already expired is not installed and its deletion is queued: a
 * hydration is a read, and a read has always been where an expired value is
 * noticed and removed. Mid-hydration writes (both still-queued and already
 * committed via `syncMutations`) are merged on top with `spec.monotonic` max
 * enforcement so neither newly created keys nor higher unexpired disk values
 * can be lost.
 */
function installMirror(
  account: StorageAccount,
  rows: readonly KvRow[],
  syncMutations?: ReadonlyMap<string, { entry: MirrorEntry | null, monotonic: boolean }>,
): void {
  const now = Date.now()
  mirror.clear()
  preferenceReadToken = undefined
  mirroredAccount = account
  for (const row of rows) {
    if (isBrowserPreferencesKey(row.k)) {
      if (row.e > now)
        mirror.set(row.k, { v: row.v, e: row.e })
      else
        expireBrowserPreferences(row.k, now)
      continue
    }
    if (row.e > now)
      mirror.set(row.k, { v: row.v, e: row.e })
    else if (peekKvPending(row.k) === undefined && !syncMutations?.has(row.k))
      enqueueKvDelete(row.k, { publish: true })
  }

  const applyOverlay = (key: string, entry: MirrorEntry | null, monotonic: boolean) => {
    if (isBrowserPreferencesKey(key) || !isMirroredKey(key))
      return
    if (entry === null || entry.e <= now) {
      mirror.delete(key)
      return
    }
    const spec = localSpecForStoredKey(key)
    const merged = monotonic && spec?.monotonic === true
      ? mergeMonotonicEntry(mirror.get(key), entry, now)
      : { v: entry.v, e: entry.e }
    mirror.set(key, merged)
  }

  if (syncMutations !== undefined) {
    for (const [key, mutation] of syncMutations)
      applyOverlay(key, mutation.entry, mutation.monotonic)
  }
  for (const { key, op } of listKvPendingForMirror()) {
    if ('removed' in op)
      applyOverlay(key, null, false)
    else
      applyOverlay(key, { v: op.row.v, e: op.row.e }, op.monotonic)
  }
}

/**
 * Read a mirrored row, applying the same expiration and refresh rules the
 * `{v, e}` envelope carried.
 *
 * No `try` of its own, unlike the localStorage version: the refresh moves a
 * number in a Map and appends to the write queue, neither of which can throw. A
 * refused FLUSH settles that write's durability false without touching the
 * value, which is the property the old inner `try` existed to guarantee.
 */
function readMirror(key: string, spec: LocalKeySpec): unknown {
  if (spec === LOCAL_KEY_SPECS[KEY_BROWSER_PREFS])
    return readBrowserPreferences(key, spec.ttlMs)
  const entry = mirror.get(key)
  if (entry === undefined)
    return undefined
  const now = Date.now()
  if (entry.e <= now) {
    deleteSyncMirror(key)
    enqueueKvDelete(key, { publish: true })
    return undefined
  }
  if (shouldRefreshExpiration(entry.e, spec.ttlMs, now)) {
    const refreshed: MirrorEntry = { v: entry.v, e: now + spec.ttlMs }
    setSyncMirror(key, refreshed, spec.monotonic === true)
    // `monotonic` travels with the KEY, not with the call. This refresh writes
    // the same row `localStorageSet` writes, so it must carry the same merge
    // policy: without it a refresh of a high-water mark whose mirror sits below
    // disk would write the smaller value back and un-fence the relay.
    enqueueKvPut({ k: key, v: refreshed.v, e: refreshed.e }, {
      publish: false,
      ...(spec.monotonic === true
        ? { monotonic: true }
        : {}),
    })
  }
  return cloneForRead(entry.v)
}

function isBrowserPreferencesKey(key: string): boolean {
  const parsed = parseStoredKey(key)
  return parsed?.scope === 'account' && parsed.name === KEY_BROWSER_PREFS
}

function preferenceMirrorRow(key: string): KvRow | undefined {
  const row = mirror.get(key)
  return row === undefined
    ? undefined
    : { k: key, ...row }
}

function updatePreferenceMirror(key: string, row: KvRow | undefined): void {
  preferenceMirrorRevision++
  if (row === undefined)
    mirror.delete(key)
  else
    mirror.set(key, { v: row.v, e: row.e })
}

function editBrowserPreferences(
  key: string,
  apply: (row: KvRow | undefined) => KvRow | undefined,
  publish: boolean,
): StorageWrite {
  return enqueueKvTransform(key, apply, { publish }, (result, applyBatch) => {
    if (preferenceHydration?.key === key)
      preferenceHydration.changed = true
    if (!isMirroredKey(key))
      return
    const previous = preferenceMirrorRow(key)
    const next = result === undefined
      ? applyBatch(previous)
      : result.row
    updatePreferenceMirror(key, next)
    // A commit can discover fields this tab had not heard about yet.
    notifyPreferenceChange(key)
  })
}

function expireBrowserPreferences(key: string, now: number): void {
  editBrowserPreferences(key, row => row !== undefined && row.e <= now
    ? undefined
    : row, true)
}

function readBrowserPreferences(key: string, ttl: number): unknown {
  const current = applyKvPendingTransforms(key, preferenceMirrorRow(key))
  if (current === undefined)
    return undefined
  const now = Date.now()
  if (current.e <= now) {
    expireBrowserPreferences(key, now)
    return undefined
  }
  if (shouldRefreshExpiration(current.e, ttl, now)) {
    editBrowserPreferences(key, row => row !== undefined && row.e > now && shouldRefreshExpiration(row.e, ttl, now)
      ? { ...row, e: now + ttl }
      : row, false)
  }
  return cloneForRead(current.v)
}

/** Merge only the changed fields of the active account's device preferences. */
export function patchBrowserPreferences(changes: Readonly<BrowserPreferences>): StorageWrite {
  const { key, ttl } = resolveLocalKey(KEY_BROWSER_PREFS, 'sync')
  const snapshot = snapshotValue(KEY_BROWSER_PREFS, changes)
  if (!snapshot.ok)
    return REFUSED_WRITE
  // The snapshot serializer may omit undefined fields. Keep deletions separate.
  const removed = Object.entries(changes).filter(([, value]) => value === undefined).map(([name]) => name)
  const now = Date.now()
  return editBrowserPreferences(key, (current) => {
    const existing = current !== undefined && current.e > now && current.v !== null
      && typeof current.v === 'object' && !Array.isArray(current.v)
      ? current.v
      : {}
    const value = {
      ...existing,
      ...snapshot.value as BrowserPreferences,
    } as Record<string, unknown>
    for (const name of removed)
      delete value[name]
    return { k: key, v: value, e: now + ttl }
  }, true)
}

async function reloadBrowserPreferenceMirror(key: string): Promise<void> {
  // A peer may change the row after another account's hydration read
  // starts. Re-read it after that account installs its prepared snapshot.
  if (preferenceHydration?.key === key)
    preferenceHydration.changed = true
  if (!isMirroredKey(key))
    return
  const token = {}
  preferenceReadToken = token
  // A peer message can arrive late. Read the current row and retry the read
  // if a local commit installed a newer view while this request was running.
  for (;;) {
    const revision = preferenceMirrorRevision
    let row
    try {
      row = await readKvRowStrict(key)
    }
    catch (err) {
      log.warn('browser preferences could not be refreshed', err)
      return
    }
    if (preferenceReadToken !== token || !isMirroredKey(key))
      return
    if (revision === preferenceMirrorRevision) {
      updatePreferenceMirror(key, row)
      notifyPreferenceChange(key)
      return
    }
  }
}

/**
 * A private copy of a mirrored value, so a caller cannot mutate the mirror.
 *
 * The synchronous tier used to answer from `JSON.parse`, which produced a fresh
 * object per read by construction. The mirror holds ONE object, and several
 * callers do a read-modify-write in place -- `updateBrowserPref` deletes a field
 * of the document it read. Without this they would mutate the mirror, and the
 * queued row beside it, before their own write validated anything.
 *
 * A primitive cannot be mutated, so it is returned as it is. Everything else is
 * already structured-cloneable, because `snapshotValue` cloned it on the way in.
 */
function cloneForRead(value: unknown): unknown {
  return typeof value === 'object' && value !== null
    ? structuredClone(value)
    : value
}

/**
 * Snapshot `value` for storage, or report that it cannot be stored.
 *
 * A snapshot rather than a reference, because the write is behind: without it a
 * caller that mutates the object before the flush would persist the mutation,
 * where the JSON serialization this replaces captured the value on the spot.
 *
 * TWO STRATEGIES, AND THE SECOND IS NOT A FALLBACK FOR RARE INPUT. Structured
 * clone is exact and cheap, and it is what widens a stored value beyond JSON --
 * `NaN`, a `Uint8Array`, a `Map` all survive it. But it REFUSES A PROXY, and
 * several callers here hand over a value read out of a Solid store, whose
 * nested objects are proxies: `agentSession.store` persists its `rateLimits`
 * and `contextUsage` straight from the reactive state. Those are ordinary data,
 * not a mistake, so a JSON round trip serializes them -- which is exactly what
 * every write here did before, so nothing regresses by taking it.
 *
 * THE SECOND STRATEGY IS LOSSY, and it cannot tell which loss it is taking.
 * `JSON.stringify` does not refuse a function, a DOM node or a `Symbol` -- it
 * DROPS the key and serializes the rest -- so the fallback stores a truncated
 * value where structured clone refused the whole one. It also undoes the
 * widening that made structured clone worth taking: `NaN` and `Infinity` become
 * `null`, a `Map` and a `Set` become `{}`, a `Date` becomes a string, and a
 * `Uint8Array` becomes an object keyed by index. A value that merely CONTAINS a
 * Solid proxy takes all of that for its other fields too.
 *
 * So the fallback WARNS. It is the expected path for the store-backed writers
 * and there is nothing a caller can do about it, which is why it stores rather
 * than refuses -- but a field that silently stopped round-tripping is exactly
 * the defect nobody finds by reading the code. Only a value neither strategy can
 * serialize (a cycle survives structured clone, so in practice a `BigInt`) is a
 * refusal.
 */
function snapshotValue(name: string, value: unknown): { ok: true, value: unknown } | { ok: false } {
  try {
    return {
      ok: true,
      value: structuredClone(value),
    }
  }
  catch {
    // Fall through to the serializer that reads properties rather than
    // inspecting the object's internals.
  }
  try {
    const serialized = {
      ok: true,
      value: JSON.parse(JSON.stringify(value)) as unknown,
    } as const
    log.debug(
      `browser storage value for "${name}" is not structured-cloneable; stored through JSON, `
      + 'which drops a function or a DOM node and narrows NaN, Map, Set, Date and a typed array',
    )
    return serialized
  }
  catch (err) {
    log.error(`browser storage value for "${name}" cannot be stored; it must be plain data`, err)
    return { ok: false }
  }
}

// ---------------------------------------------------------------------------
// The synchronous tier
// ---------------------------------------------------------------------------

/**
 * Read a mirrored value. Returns undefined when it is missing or expired.
 *
 * Synchronous, and answers entirely from memory: no IndexedDB request is issued
 * on this path at all.
 */
export function localStorageGet<T>(name: SyncLocalKey): T | undefined {
  const { key, spec } = resolveLocalKey(name, 'sync')
  return readMirror(key, spec) as T | undefined
}

/**
 * Cheap existence check for a mirrored synchronous key: true iff an unexpired
 * entry exists in the mirror (including pending preference transforms).
 * Does not clone or refresh TTL.
 */
export function localStorageHas(name: SyncLocalKey): boolean {
  const { key, spec } = resolveLocalKey(name, 'sync')
  const now = Date.now()
  if (spec === LOCAL_KEY_SPECS[KEY_BROWSER_PREFS]) {
    const current = applyKvPendingTransforms(key, preferenceMirrorRow(key))
    return current !== undefined && current.e > now
  }
  const entry = mirror.get(key)
  return entry !== undefined && entry.e > now
}

/**
 * Write a mirrored value.
 *
 * The mirror moves SYNCHRONOUSLY and the row is queued, so a read-after-write in
 * the same turn already sees the new value. That total ordering against the
 * mirror is what keeps a same-turn read-modify-write -- a preference document
 * updated in place -- from writing back what it never changed.
 */
export function localStorageSet(name: SyncLocalKey, value: unknown): StorageWrite {
  const { key, ttl, spec } = resolveLocalKey(name, 'sync')
  if (isDeleted(key, spec))
    return REFUSED_WRITE
  const snapshot = snapshotValue(name, value)
  if (!snapshot.ok)
    return REFUSED_WRITE
  const now = Date.now()
  const entry: MirrorEntry = { v: snapshot.value, e: now + ttl }
  if (name === KEY_BROWSER_PREFS)
    return editBrowserPreferences(key, () => ({ k: key, ...entry }), true)
  // THE MIRROR OBEYS THE SAME MERGE POLICY THE TRANSACTION DOES. `applyBatchOnTransaction`
  // skips a monotonic put that would lower the row, and it neither publishes
  // that skip nor reports it, so a mirror updated unconditionally here keeps the
  // smaller value for the rest of the session -- and the next read serves it and
  // refreshes it back onto disk. The expiration still moves, because the row
  // stays in use whichever value won.
  const merged = spec.monotonic === true
    ? mergeMonotonicEntry(mirror.get(key), entry, now)
    : entry
  setSyncMirror(key, merged, spec.monotonic === true)
  return enqueueKvPut({ k: key, v: merged.v, e: merged.e }, {
    publish: true,
    ...(spec.monotonic === true
      ? { monotonic: true }
      : {}),
  })
}

/**
 * Default dedupe window for {@link localStorageSetIfChanged}. Shorter than the
 * 30-day TTL of persisted UI keys so long-lived tabs periodically re-stamp the
 * expiration without rewriting IndexedDB on every reactive tick.
 */
export const STORAGE_DEDUP_REFRESH_INTERVAL_MS = 60 * 60 * 1000

/**
 * Write `value` to a synchronous IndexedDB key only when the live mirror does
 * not already hold an equal unexpired value stamped within `refreshIntervalMs`.
 *
 * Checking the mirror directly (rather than a caller-local cache) stays
 * automatically consistent across cross-tab `BroadcastChannel` updates,
 * removals, and account switches without extra cache-invalidation listeners.
 */
export function localStorageSetIfChanged(
  name: SyncLocalKey,
  value: unknown,
  refreshIntervalMs = STORAGE_DEDUP_REFRESH_INTERVAL_MS,
  isEqual: (existing: unknown, incoming: unknown) => boolean = Object.is,
): boolean {
  const { key, ttl } = resolveLocalKey(name, 'sync')
  const existing = mirror.get(key)
  const now = Date.now()
  if (
    existing !== undefined
    && existing.e > now
    && now + ttl - existing.e < refreshIntervalMs
    && isEqual(existing.v, value)
  ) {
    return false
  }
  localStorageSet(name, value)
  return true
}

/**
 * Remove a mirrored value.
 *
 * It validates the name, unlike a call that took a whole stored key: composing
 * the stored key requires the registration that says which namespace the name
 * lives in, so an unregistered name has no key to remove and a silent no-op
 * would leave the caller believing it deleted something.
 */
export function localStorageRemove(name: SyncLocalKey): StorageWrite {
  const { key } = resolveLocalKey(name, 'sync')
  if (name === KEY_BROWSER_PREFS)
    return editBrowserPreferences(key, () => undefined, true)
  deleteSyncMirror(key)
  return enqueueKvDelete(key, { publish: true })
}

// ---------------------------------------------------------------------------
// The asynchronous tier
// ---------------------------------------------------------------------------

/**
 * Read an unmirrored value straight from the database.
 *
 * Consults the write queue first, so a read issued before the flush sees what
 * the caller just wrote. The synchronous tier gets that from the mirror; this
 * tier has none, and two of its callers do a read-modify-write over a list.
 */
export async function localStorageLoad<T>(name: AsyncLocalKey): Promise<T | undefined> {
  const { key, ttl, spec } = resolveLocalKey(name, 'async')
  if (isDeleted(key, spec))
    return undefined
  const now = Date.now()
  const epoch = kvWriteEpoch()
  const queued = peekKvPending(key)
  if (queued !== undefined) {
    if ('removed' in queued || queued.row.e <= now)
      return undefined
    // CLONED, because the queue still holds this exact object and will write it.
    // Handing the reference out would let a caller that mutates what it read --
    // which a read-modify-write over a list does by construction -- mutate the
    // pending row underneath the flush. A read from disk is already a fresh
    // structured clone, so this is what makes the two paths behave alike.
    return structuredClone(queued.row.v) as T
  }
  // NO WAIT FOR THE QUEUE. `peekKvPending` above consults the in-flight batch as
  // well as the pending map, so it already answered for every write this tab has
  // issued for this key, whichever side of the drain it sits on. Waiting for a
  // commit could therefore only ever be a wait for OTHER keys.
  const row = await readKvRow(key)
  // The user deleted the data of the account while this read was awaiting. The
  // refresh below must not queue the row again.
  if (isDeleted(key, spec))
    return undefined
  // A WRITE LANDED WHILE THIS READ WAS AWAITING, so none of the housekeeping
  // below may run. `enqueue` supersedes by key, so a refresh put or an expiry
  // delete issued now would REPLACE the caller's row -- and its settle is
  // appended to the winner's list, so the discarded write still reports itself
  // durable and nothing anywhere says the value was dropped.
  //
  // The epoch is deliberately global: any write is enough to make this read's
  // view of the row untrustworthy, and skipping a best-effort expiry refresh
  // costs nothing. `peekKvPending` then answers for THIS key, consulting the
  // in-flight batch as well as the queue, because a write can be in neither the
  // queue nor the database while its transaction commits.
  if (kvWriteEpoch() !== epoch) {
    const raced = peekKvPending(key)
    if (raced !== undefined) {
      if ('removed' in raced || raced.row.e <= Date.now())
        return undefined
      return structuredClone(raced.row.v) as T
    }
    return row === undefined || row.e <= now
      ? undefined
      : structuredClone(row.v) as T
  }
  if (row === undefined)
    return undefined
  if (row.e <= now) {
    enqueueKvDelete(key, { publish: false })
    return undefined
  }
  if (shouldRefreshExpiration(row.e, ttl))
    enqueueKvPut({ k: key, v: row.v, e: now + ttl }, { publish: false })
  // CLONED for the same reason the queued branch above clones: the row object
  // is the one the refresh put just queued, so a caller that mutates what it
  // read would mutate the row underneath the flush.
  return structuredClone(row.v) as T
}

function publishAsyncInvalidationsAfterCommit(write: StorageWrite, storedKeys: readonly string[]): void {
  if (storedKeys.length === 0 || write.refused)
    return
  void write.durable.then((ok) => {
    if (ok)
      publishKvInvalidations(storedKeys)
  })
}

/** Write an unmirrored value. See {@link localStorageSet} for the shared contract. */
export function localStorageStore(name: AsyncLocalKey, value: unknown): StorageWrite {
  const { key, ttl, spec } = resolveLocalKey(name, 'async')
  if (isDeleted(key, spec))
    return REFUSED_WRITE
  const snapshot = snapshotValue(name, value)
  if (!snapshot.ok)
    return REFUSED_WRITE
  const write = enqueueKvPut({ k: key, v: snapshot.value, e: Date.now() + ttl }, { publish: false })
  if (spec.access === 'async' && spec.publishInvalidation === true)
    publishAsyncInvalidationsAfterCommit(write, [key])
  return write
}

/** One value in a coordinated write to the asynchronous storage tier. */
export interface StorageEntryWrite {
  name: AsyncLocalKey
  value: unknown
}

/**
 * Prepare every value before enqueueing any of them. The complete collection
 * enters one write batch with one captured clock, so related records commit
 * together and equal retention policies give them equal expiration times.
 */
export function localStorageStoreMany(entries: readonly StorageEntryWrite[]): StorageWrite {
  const account = storageAccount
  const rows = []
  const invalidationKeys: string[] = []
  for (const { name, value } of entries) {
    const { key, ttl, spec } = resolveLocalKey(name, 'async')
    if (isDeleted(key, spec))
      return REFUSED_WRITE
    const snapshot = snapshotValue(name, value)
    if (!snapshot.ok)
      return REFUSED_WRITE
    rows.push({ key, ttl, value: snapshot.value })
    if (spec.access === 'async' && spec.publishInvalidation === true)
      invalidationKeys.push(key)
  }
  if (storageAccount !== account)
    throw new Error('Cannot store related values after the storage account changes.')
  const now = Date.now()
  const writes = rows.map(({ key, ttl, value }) => enqueueKvPut({ k: key, v: value, e: now + ttl }, { publish: false }))
  if (writes.some(write => write.refused === true))
    return REFUSED_WRITE
  const combined: StorageWrite = {
    durable: Promise.all(writes.map(write => write.durable)).then(results => results.every(Boolean)),
  }
  if (invalidationKeys.length > 0)
    publishAsyncInvalidationsAfterCommit(combined, invalidationKeys)
  return combined
}

/** Remove an unmirrored value. See {@link localStorageRemove}. */
export function localStorageDrop(name: AsyncLocalKey): StorageWrite {
  const { key, spec } = resolveLocalKey(name, 'async')
  if (isDeleted(key, spec))
    return REFUSED_WRITE
  const write = enqueueKvDelete(key, { publish: false })
  if (spec.access === 'async' && spec.publishInvalidation === true)
    publishAsyncInvalidationsAfterCommit(write, [key])
  return write
}

/**
 * Remove a retired family's entries, including writes that have not flushed.
 * Resolve the account before awaiting, so a later account change cannot move
 * the deletion into another account. Callers stop writing the retired family
 * before calling this function.
 */
export async function localStorageDropPrefix(prefix: AsyncLocalKey): Promise<void> {
  const { key, spec } = resolveLocalKey(prefix, 'async')
  await flushKvWrites()
  const rows = await readKvPrefix(key)
  const dropped = rows.map(row => ({
    key: row.k,
    write: enqueueKvDelete(row.k, { publish: false }),
  }))
  await flushKvWrites()
  if (spec.access === 'async' && spec.publishInvalidation === true && dropped.length > 0) {
    const committed: string[] = []
    for (const item of dropped) {
      if (!item.write.refused && await item.write.durable)
        committed.push(item.key)
    }
    if (committed.length > 0)
      publishKvInvalidations(committed)
  }
}

// ---------------------------------------------------------------------------
// The key pin rows (the pin gateway)
// ---------------------------------------------------------------------------
//
// Two account-scoped rows read and changed in ONE transaction: the pin map
// (`KEY_KEY_PINS`) and the removal revision (`KEY_KEY_PINS_REMOVAL_REVISION`).
// These are the only reads and writes of those rows anywhere; the generic
// tiers refuse the names (see `resolveLocalKey`).
//
// The access is STRICT, and that is the security property. The mirror and the
// write-behind queue answer a read from memory and settle a write later, so a
// pin decision could read a value that never reached the database and commit a
// map that never was. Here a missing record is CONFIRMED EMPTY state (first
// contact is allowed), a failed read is a failure (trust cannot be
// established, so the open fails), and a stored record that does not parse is
// a failure too -- never a silent "no pins".
//
// The EXPIRY POLICY of each row lives here. The map keeps its registered year
// with the on-read refresh, so active use keeps pins alive and a year of
// inactivity expires them. The revision row is nonexpiring: it is stored with
// an infinite expiration and its stored expiration is not consulted, because a
// revision that silently restarted at zero would re-validate every stale
// decision the counter exists to refuse.

/** One worker's stored key pin. */
export interface WorkerKeyPinRecord {
  publicKeyHex: string
  firstSeen: number
}

/** The pin row: every pinned worker by ID. */
export type WorkerKeyPinMap = Record<string, WorkerKeyPinRecord>

/** Both pin rows as one state. A missing row reads as its empty state. */
export interface KeyPinState {
  pins: WorkerKeyPinMap
  removalRevision: number
}

export interface KeyPinStorageScope {
  accountId?: StorageAccount | null
  signal?: AbortSignal
}

export class CorruptKeyPinMapError extends Error {
  constructor() {
    super('The stored key pin map is corrupt. It requires valid pin records and a finite expiration time.')
    this.name = 'CorruptKeyPinMapError'
  }
}

export class KeyPinPresentFirstContactError extends Error {
  constructor() {
    super('A Worker key was recorded before first-contact review completed. Verify the stored key instead.')
    this.name = 'KeyPinPresentFirstContactError'
  }
}

export class KeyPinMissingReviewError extends Error {
  constructor() {
    super('The Worker has no stored key to review.')
    this.name = 'KeyPinMissingReviewError'
  }
}

export class KeyPinConflictError extends Error {
  constructor(message: string) {
    super(message)
    this.name = 'KeyPinConflictError'
  }
}

/**
 * One pin-state mutation for `updateKeyPinState`.
 *
 * The `record` and `revalidate` kinds carry the expectation captured when the
 * trust decision was TAKEN, and the transaction validates it before anything
 * changes. That compare-and-swap is what stops a decision from committing over
 * a removal or a replacement that landed in the meantime -- in this tab or
 * another -- including for `revalidate`, which writes nothing at all.
 */
export type KeyPinStateChange
  = | {
    /**
     * Record `pin` for `workerId`. A first contact passes `expectPin: null`
     * and commits when the worker is still unpinned; if a concurrent first
     * contact installed the SAME keys meanwhile, the commit keeps that
     * record's `firstSeen` and changes nothing. A different key already
     * installed fails the commit.
     */
    kind: 'record'
    workerId: string
    pin: WorkerKeyPinRecord
    expectRevision: number
    expectPin: WorkerKeyPinRecord | null
    /** Reject even an identical concurrent pin. Deliberate first contact uses this. */
    requireAbsent?: boolean
  }
  | {
    /** Revalidate a decision whose key already matches; writes nothing. */
    kind: 'revalidate'
    workerId: string
    expectRevision: number
    expectPin: WorkerKeyPinRecord
  }
  | { kind: 'remove', workerId: string }
  | { kind: 'removeAll' }

/** The stored keys of the two pin rows under the captured account. */
function resolvePinKeys(accountId: StorageAccount | null): { pins: string, revision: string, pinsTtl: number } {
  const pins = resolveKey(KEY_KEY_PINS, LOCAL_INDEX, accountId)
  return {
    pins: pins.key,
    revision: resolveKey(KEY_KEY_PINS_REMOVAL_REVISION, LOCAL_INDEX, accountId).key,
    pinsTtl: pins.ttl,
  }
}

function isPinObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object'
    && value !== null
    && Object.prototype.toString.call(value) === '[object Object]'
}

function isWorkerKeyPinRecord(value: unknown): value is WorkerKeyPinRecord {
  return isPinObject(value)
    && Object.hasOwn(value, 'publicKeyHex')
    && isCompositeWorkerKeyHex(value.publicKeyHex)
    && Object.hasOwn(value, 'firstSeen')
    && typeof value.firstSeen === 'number'
    && Number.isInteger(value.firstSeen)
    && Number.isFinite(new Date(value.firstSeen).getTime())
}

function isValidPinMapRow(row: KvRow): row is KvRow & { v: WorkerKeyPinMap } {
  return Number.isFinite(row.e)
    && isPinObject(row.v)
    && Object.values(row.v).every(isWorkerKeyPinRecord)
}

function parseRemovalRevision(raw: unknown): number {
  if (typeof raw !== 'number' || !Number.isSafeInteger(raw) || raw < 0) {
    throw new Error('Stored key pin removal revision is corrupt; it must be a nonnegative safe integer.')
  }
  return raw
}

function sameKeyPinRecord(a: WorkerKeyPinRecord, b: WorkerKeyPinRecord): boolean {
  return a.publicKeyHex === b.publicKeyHex && a.firstSeen === b.firstSeen
}

/**
 * Read both pin rows in the open transaction, applying the expiry policy.
 *
 * A valid, expired map row is confirmed absence. The transaction deletes it
 * and sets `expiredPins` so the caller can publish the invalidation.
 * The revision row's expiration is deliberately not consulted (nonexpiring).
 */
async function loadKeyPinState(
  tx: KvRowTransaction,
  keys: { pins: string, revision: string },
  signal?: AbortSignal,
): Promise<{ state: KeyPinState, expiredPins: boolean, freshMapRow: KvRow | undefined, now: number }> {
  const [mapRow, revisionRow] = await Promise.all([
    tx.get(keys.pins),
    tx.get(keys.revision),
  ])
  signal?.throwIfAborted()
  const now = Date.now()
  let expiredPins = false
  let pins: WorkerKeyPinMap = {}
  let freshMapRow: KvRow | undefined
  if (mapRow !== undefined) {
    if (!isValidPinMapRow(mapRow))
      throw new CorruptKeyPinMapError()
    if (mapRow.e <= now) {
      await tx.delete(keys.pins)
      expiredPins = true
    }
    else {
      pins = mapRow.v
      freshMapRow = mapRow
    }
  }
  // A missing revision row is confirmed zero; a present one is validated, and
  // its stored expiration means nothing (see the policy note above).
  const removalRevision = revisionRow === undefined
    ? 0
    : parseRemovalRevision(revisionRow.v)
  return {
    state: { pins, removalRevision },
    expiredPins,
    freshMapRow,
    now,
  }
}

/**
 * Read both pin rows in one transaction.
 *
 * Resolves with the CONFIRMED state: a missing map row is an empty pin map and
 * a missing revision row is zero. It rejects when storage cannot answer (no
 * database, a failed request) and when a stored record does not parse -- the
 * caller cannot tell those from "no pins", and treating them as empty is how a
 * failed read becomes a silent first contact.
 *
 * Keeps the map's expiry policy: a read that finds the expiration within the
 * refresh window extends it in the same transaction, so active use keeps pins
 * alive. The refresh is part of the transaction, so a refused write fails the
 * read rather than quietly dropping the extension; the stored rows survive
 * untouched either way.
 */
export async function readKeyPinState({ accountId = storageAccount, signal }: KeyPinStorageScope = {}): Promise<KeyPinState> {
  const keys = resolvePinKeys(accountId)
  const { state, hint } = await updateTrustTransaction(async (tx) => {
    const loaded = await loadKeyPinState(tx, keys, signal)
    if (loaded.freshMapRow !== undefined && shouldRefreshExpiration(loaded.freshMapRow.e, keys.pinsTtl, loaded.now))
      await tx.put({ ...loaded.freshMapRow, e: loaded.now + keys.pinsTtl })
    return {
      state: loaded.state,
      hint: loaded.expiredPins
        ? { k: keys.pins, invalidate: true as const }
        : undefined,
    }
  }, signal)
  if (hint !== undefined)
    commitPinInvalidations([hint])
  return state
}

/**
 * Change both pin rows in one transaction, validating the caller's expectation
 * before anything is written.
 *
 * Rejects when a `record` or `revalidate` expectation no longer holds (the
 * removal revision moved, or the observed pin disappeared or differs), when a
 * first contact finds a different key already installed, and when the removal
 * revision would overflow. A failure writes NOTHING, so the previous trust
 * decision stands and a repaired document serves a later attempt.
 *
 * Every successful removal advances the revision, even if the map stays the
 * same. That advance invalidates decisions that observed the older revision.
 */
export async function updateKeyPinState(
  change: KeyPinStateChange,
  { accountId = storageAccount, signal }: KeyPinStorageScope = {},
): Promise<KeyPinState> {
  const keys = resolvePinKeys(accountId)
  const { state, hint } = await updateTrustTransaction(async (tx) => {
    const { state, expiredPins, now } = await loadKeyPinState(tx, keys, signal)
    const map = applyKeyPinMap(state.pins, change)
    const removalRevision = nextRemovalRevision(state.removalRevision, change)
    const bumpRevision = removalRevision !== state.removalRevision
    if (map.kind === 'write')
      await tx.put({ k: keys.pins, v: map.pins, e: now + keys.pinsTtl })
    else if (map.kind === 'delete')
      await tx.delete(keys.pins)
    if (bumpRevision) {
      await tx.put({
        k: keys.revision,
        v: removalRevision,
        e: Number.POSITIVE_INFINITY,
      })
    }
    const changed = map.kind !== 'unchanged' || bumpRevision || expiredPins
    return {
      state: {
        pins: map.kind === 'write'
          ? map.pins
          : map.kind === 'delete'
            ? {}
            : state.pins,
        removalRevision,
      },
      hint: changed
        ? { k: keys.pins, invalidate: true as const }
        : undefined,
    }
  }, signal)
  if (hint !== undefined)
    commitPinInvalidations([hint])
  return state
}

/** Deliberately discard a still-corrupt pin map for one captured account. */
export async function discardCorruptKeyPinMap(
  { accountId = storageAccount, signal }: KeyPinStorageScope = {},
): Promise<void> {
  const keys = resolvePinKeys(accountId)
  const hint = await updateTrustTransaction(async (tx) => {
    const [mapRow, revisionRow] = await Promise.all([
      tx.get(keys.pins),
      tx.get(keys.revision),
    ])
    signal?.throwIfAborted()
    if (mapRow === undefined || isValidPinMapRow(mapRow))
      throw new Error('The stored key pin map is no longer corrupt. Refresh the list before changing it.')
    const revision = revisionRow === undefined
      ? 0
      : parseRemovalRevision(revisionRow.v)
    if (revision >= Number.MAX_SAFE_INTEGER)
      throw new Error('The key pin removal revision cannot advance past its maximum. The corrupt map was preserved.')
    await tx.delete(keys.pins)
    await tx.put({
      k: keys.revision,
      v: revision + 1,
      e: Number.POSITIVE_INFINITY,
    })
    return { k: keys.pins, invalidate: true as const }
  }, signal)
  commitPinInvalidations([hint])
}

/** What the transaction does to the pin map row. */
type PinMapAction
  = | { kind: 'unchanged' }
    | { kind: 'write', pins: WorkerKeyPinMap }
    | { kind: 'delete' }

/**
 * The map row action one committed change takes. Throws on every refused case,
 * so the transaction aborts and nothing partial lands.
 */
function applyKeyPinMap(pins: WorkerKeyPinMap, change: KeyPinStateChange): PinMapAction {
  if (change.kind === 'remove') {
    if (!Object.hasOwn(pins, change.workerId))
      return { kind: 'unchanged' }
    const { [change.workerId]: _removed, ...rest } = pins
    return Object.keys(rest).length === 0
      ? { kind: 'delete' }
      : { kind: 'write', pins: rest }
  }
  if (change.kind === 'removeAll') {
    return Object.keys(pins).length === 0
      ? { kind: 'unchanged' }
      : { kind: 'delete' }
  }
  const current = Object.hasOwn(pins, change.workerId)
    ? pins[change.workerId] ?? null
    : null
  if (change.kind === 'revalidate') {
    if (current === null)
      throw new KeyPinMissingReviewError()
    if (!sameKeyPinRecord(current, change.expectPin)) {
      throw new KeyPinConflictError('The stored key pin changed since the decision was taken; the update is refused.')
    }
    return { kind: 'unchanged' }
  }
  if (!isWorkerKeyPinRecord(change.pin))
    throw new Error('Cannot store an invalid pin record.')
  if (change.expectPin === null && current !== null) {
    if (change.requireAbsent)
      throw new KeyPinPresentFirstContactError()
    if (current.publicKeyHex === change.pin.publicKeyHex) {
      // A concurrent first contact installed the same keys. Its `firstSeen`
      // stands, and this commit is the idempotent one.
      return { kind: 'unchanged' }
    }
    throw new Error('A different key was already recorded for this worker; the update is refused.')
  }
  if (change.expectPin !== null) {
    if (current === null)
      throw new KeyPinMissingReviewError()
    if (current.publicKeyHex === change.pin.publicKeyHex) {
      // A concurrent open of the same Worker recorded the same accepted key. Its
      // `firstSeen` stands, and this commit is the idempotent one.
      return { kind: 'unchanged' }
    }
    if (!sameKeyPinRecord(current, change.expectPin))
      throw new KeyPinConflictError('The stored key pin changed since the decision was taken; the update is refused.')
  }
  return {
    kind: 'write',
    pins: { ...pins, [change.workerId]: change.pin },
  }
}

/** Advance a removal or validate the revision that a pin decision observed. */
function nextRemovalRevision(revision: number, change: KeyPinStateChange): number {
  if (change.kind === 'remove' || change.kind === 'removeAll') {
    if (revision >= Number.MAX_SAFE_INTEGER)
      throw new Error('The key pin removal revision cannot advance past its maximum. The removal failed.')
    return revision + 1
  }
  if (revision !== change.expectRevision)
    throw new KeyPinConflictError('The trusted Worker keys changed since your decision. Verify the Worker key again.')
  return revision
}

/**
 * Publish a committed pin change: a key-only hint to the other tabs and to this
 * tab's own subscribers. No pin bytes travel either way.
 */
function commitPinInvalidations(changes: readonly KeyInvalidationChange[]): void {
  if (changes.length === 0)
    return
  try {
    publishKvInvalidations(changes.map(change => change.k))
  }
  catch (err) {
    log.warn('failed to broadcast committed key pin invalidations', err)
  }
  deliverPinInvalidations(changes)
}

/** Wait for every queued write to reach disk. For a teardown, and for tests. */
export function flushStorageWrites(): Promise<void> {
  return flushKvWrites()
}

/**
 * Install `pagehide` and `visibilitychange` (`hidden`) listeners that flush
 * queued browser-storage writes synchronously when the database is already open.
 * Returns a cleanup function that removes both listeners.
 */
const beforeFlushHooks = new Set<() => void>()
let flushListenerRefCount = 0
let storageResetInProgress = false

/**
 * Freeze queued browser-storage writes, suppress unload flushes, and close
 * IndexedDB handles so a troubleshooting reset can delete databases cleanly.
 */
export async function suspendBrowserStorageForReset(opts: { includeTrust: boolean, closeTimeoutMs?: number }): Promise<void> {
  storageResetInProgress = true
  await suspendKvForReset(opts)
}

/** Re-enable browser-storage writes and unload flushes after an aborted reset. */
export function resumeBrowserStorageAfterReset(): void {
  storageResetInProgress = false
  resumeKvAfterReset()
}

function runUnloadFlush(): void {
  if (storageResetInProgress)
    return
  // Run hooks in reverse registration (LIFO) order so inner/child writers
  // (such as MarkdownEditor) flush into outer stores before outer stores
  // serialize into IndexedDB, then commit once.
  const hooks = [...beforeFlushHooks].reverse()
  for (const hook of hooks) {
    try {
      hook()
    }
    catch (err) {
      log.warn('Storage pre-flush hook failed', err)
    }
  }
  void flushStorageWrites()
}

function onUnloadVisibilityChange(): void {
  if (document.visibilityState === 'hidden')
    runUnloadFlush()
}

function acquireFlushListeners(): () => void {
  if (flushListenerRefCount === 0) {
    window.addEventListener('pagehide', runUnloadFlush)
    document.addEventListener('visibilitychange', onUnloadVisibilityChange)
  }
  flushListenerRefCount++
  let released = false
  return () => {
    if (released)
      return
    released = true
    flushListenerRefCount = Math.max(0, flushListenerRefCount - 1)
    if (flushListenerRefCount === 0) {
      window.removeEventListener('pagehide', runUnloadFlush)
      document.removeEventListener('visibilitychange', onUnloadVisibilityChange)
    }
  }
}

/**
 * Install `pagehide` and `visibilitychange` (when `hidden`) listeners that
 * drain registered {@link onBeforeStorageFlush} hooks and commit queued
 * browser-storage writes synchronously when the database is already open.
 * Reference-counted so `<App />` and debounced writers share one listener pair.
 */
export function installStorageFlushListeners(): () => void {
  return acquireFlushListeners()
}

/**
 * Register a synchronous pre-flush hook invoked on `pagehide` and
 * `visibilitychange` (`hidden`) before {@link flushStorageWrites} commits
 * queued IndexedDB writes. Hooks run in reverse registration (LIFO) order.
 * Returns a cleanup function that unregisters the hook and releases the
 * shared unload listener reference.
 */
export function onBeforeStorageFlush(cb: () => void): () => void {
  beforeFlushHooks.add(cb)
  const release = acquireFlushListeners()
  return () => {
    beforeFlushHooks.delete(cb)
    release()
  }
}

/**
 * Clear the legacy localStorage entries. For tests only.
 *
 * The `leapmux:` family no longer lives in localStorage at all; this exists so
 * the retirement sweep has something to test against, and so a fixture that
 * resets both Web Storage stores still routes through this module rather than
 * reaching for a raw `clear()`. `resetBrowserStorageForTests` is what resets the
 * IndexedDB-backed half.
 */
export function localStorageClearForTests(): void {
  try {
    localStorage.clear()
  }
  catch { /* ignore errors */ }
}

/**
 * The mirrored entry at `storedKey`, or undefined. FOR TESTS ONLY.
 *
 * The expiration is not readable as text any more -- a value is a structured
 * row, not a JSON envelope -- so a test that means to assert a TTL reads it
 * here rather than parsing something out of a store.
 */
export function mirrorEntryForTests(storedKey: string): { v: unknown, e: number } | undefined {
  return isBrowserPreferencesKey(storedKey)
    ? applyKvPendingTransforms(storedKey, preferenceMirrorRow(storedKey))
    : mirror.get(storedKey)
}

/**
 * Drop the mirror, the write queue and the cached connection. FOR TESTS ONLY.
 *
 * Synchronous, and it touches no database: see `resetKvForTests` for why
 * awaiting an in-flight flush here would hang the wrong test.
 */
export function resetBrowserStorageForTests(): void {
  if (flushListenerRefCount > 0) {
    if (typeof window !== 'undefined')
      window.removeEventListener('pagehide', runUnloadFlush)
    if (typeof document !== 'undefined')
      document.removeEventListener('visibilitychange', onUnloadVisibilityChange)
    flushListenerRefCount = 0
  }
  beforeFlushHooks.clear()
  storageResetInProgress = false
  resetKvForTests()
  preferenceReadToken = undefined
  preferenceHydration = undefined
  syncHydration = undefined
  mirror.clear()
  mirroredAccount = null
  deletedAccount = null
  loadedGenerations.clear()
  deletedGenerations.clear()
  runningDeletions.clear()
  hydrationToken++
}

// ---------------------------------------------------------------------------
// Safe sessionStorage wrappers
// ---------------------------------------------------------------------------

/** Read and unwrap a value from sessionStorage. Returns undefined on missing/expired/malformed. */
export function sessionStorageGet<T>(name: string): T | undefined {
  const { key, ttl, spec } = resolveKey(name, SESSION_INDEX)
  try {
    return readDynamic(sessionStorage, key, ttl, !spec.fixedExpiration) as T | undefined
  }
  catch { /* ignore parse errors */ }
  return undefined
}

/** Stringify and write a value to sessionStorage wrapped with a TTL. Write errors are logged, not thrown. */
export function sessionStorageSet(name: string, value: unknown): void {
  const { key, ttl, spec } = resolveKey(name, SESSION_INDEX)
  if (isDeleted(key, spec))
    return
  try {
    writeWrapped(sessionStorage, key, value, ttl)
  }
  catch (err) {
    reportWriteFailure(name, err)
  }
}

/**
 * Cheap existence check: true iff the key has any value in sessionStorage.
 * Skips the wrapper parse / TTL refresh that `sessionStorageGet` performs —
 * use this when callers only need "did anything write here?".
 */
export function sessionStorageHas(name: string): boolean {
  const { key } = resolveKey(name, SESSION_INDEX)
  try {
    return sessionStorage.getItem(key) !== null
  }
  catch { /* ignore access errors */ }
  return false
}

/** Remove a key from sessionStorage. Silently ignores errors. See `localStorageRemove`. */
export function sessionStorageRemove(name: string): void {
  const { key } = resolveKey(name, SESSION_INDEX)
  try {
    sessionStorage.removeItem(key)
  }
  catch { /* ignore errors */ }
}

/** Clear sessionStorage. For tests only. See `localStorageClearForTests`. */
export function sessionStorageClearForTests(): void {
  try {
    sessionStorage.clear()
  }
  catch { /* ignore errors */ }
}

// ---------------------------------------------------------------------------
// Deleting the data of an account
// ---------------------------------------------------------------------------

/**
 * How long `deleteAccountData` waits for the database before it reports that the
 * data is still there. The same limit as a hydration, for the same reason: a
 * browser can leave an IndexedDB request pending for ever.
 */
export const STORAGE_DELETION_TIMEOUT_MS = 10_000

function survivesDataDeletion(stored: string): boolean {
  return localSpecForStoredKey(stored)?.survivesDataDeletion === true
}

/** Whether the row at `key` belongs to data that was deleted and that this page did not load again. */
function isDeleted(key: string, spec: KeySpec & LocalKeyRetention): boolean {
  return deletedAccount !== null
    && spec.scope === 'account'
    && spec.survivesDataDeletion !== true
    && key.startsWith(accountStorageKeyPrefix(deletedAccount))
}

/** The stored generation. A missing row and a corrupt one are both generation 0, in every tab. */
function parseDataGeneration(row: KvRow | undefined): number {
  return typeof row?.v === 'number' && Number.isSafeInteger(row.v) && row.v >= 0
    ? row.v
    : 0
}

/** The row that exists once `generation` of the account's data is deleted. */
function deletedGenerationKey(account: StorageAccount, generation: number): string {
  return accountStorageKey(account, `${PREFIX_DELETED_DATA_GENERATION}${generation}`)
}

/** The inverse of `deletedGenerationKey`, or null for every other key. */
function parseDeletedGenerationKey(stored: string): { account: StorageAccount, generation: number } | null {
  const parsed = parseStoredKey(stored)
  if (parsed?.scope !== 'account' || !parsed.name.startsWith(PREFIX_DELETED_DATA_GENERATION))
    return null
  const generation = Number(parsed.name.slice(PREFIX_DELETED_DATA_GENERATION.length))
  if (!Number.isSafeInteger(generation))
    return null
  const encodedAccount = stored.slice(NAMESPACE.length + ACCOUNT_SEGMENT.length, -(parsed.name.length + 1))
  return {
    account: decodeURIComponent(encodedAccount) as StorageAccount,
    generation,
  }
}

/**
 * Run `forget` when this tab or another one deleted the data of the account that
 * this page uses.
 *
 * For a cache in memory that holds text of the account and survives the end of a
 * session on purpose, such as rendered Markdown or the files of an unsent message.
 * A mirror of a stored key subscribes to `onStorageAccountChange` instead, which
 * reports a deletion too.
 */
export function onAccountDataDeleted(forget: () => void): () => void {
  return onStorageAccountChange((change) => {
    if (change === 'deleted')
      forget()
  })
}

/** Subscribers to a deletion that another tab made. */
const dataDeletionListeners = new Set<(account: StorageAccount) => void>()

/**
 * Run `listener` when another tab deleted the data of the account that this page
 * uses. The page still holds the data then, so a listener can end the session and
 * unmount what shows it. This module forgets the data afterwards.
 */
export function onAccountDataDeletedElsewhere(listener: (account: StorageAccount) => void): () => void {
  dataDeletionListeners.add(listener)
  return () => dataDeletionListeners.delete(listener)
}

/**
 * Delete every row that this browser stores for `account`, except the ones whose
 * registration says `survivesDataDeletion`. Resolves false when the database did
 * not confirm it, and never rejects.
 *
 * Call it AFTER the account ended in this page. The unmounting of the app saves
 * the open drafts on purpose, and this deletes what it saved. From the call on,
 * the page refuses every write for the account until it loads the account again,
 * so a late save of an editor changes nothing.
 *
 * NO OTHER TAB CAN BRING THE DATA BACK, and no tab has to be reachable for that.
 * The transaction that deletes the rows also marks their generation as deleted.
 * Each tab writes under the generation that it loaded, and a write of a deleted
 * generation does not commit (see `KvWriteFence`). The message to the other tabs
 * only makes them notice at once. A message that arrives late, when somebody
 * signed in again, identifies an older generation and changes nothing.
 *
 * The rows of `sessionStorage` belong to one tab each, so each open tab deletes
 * its own when the message arrives.
 */
export function deleteAccountData(account: StorageAccount): Promise<boolean> {
  forgetAccountData(account)
  const deletion = deleteAccountRows(account).finally(() => {
    if (runningDeletions.get(account) === deletion)
      runningDeletions.delete(account)
  })
  runningDeletions.set(account, deletion)
  return deletion
}

/** Drop what this page holds of the account outside the database, and refuse its writes. */
function forgetAccountData(account: StorageAccount): void {
  deletedAccount = account
  const prefix = accountStorageKeyPrefix(account)
  const isGone = (key: string) => key.startsWith(prefix) && !survivesDataDeletion(key)
  dropPendingKvWrites(isGone)
  for (const key of mirror.keys()) {
    if (isGone(key))
      mirror.delete(key)
  }
  removeSessionRows(prefix)
  if (account !== storageAccount)
    return
  for (const listener of accountListeners) {
    try {
      listener('deleted')
    }
    catch (err) {
      // One mirror that fails must not stop the deletion of the rows.
      log.warn('a mirror of the deleted account data did not reset', err)
    }
  }
}

/** Remove the rows of one account from this tab's `sessionStorage`. None of them survives a deletion. */
function removeSessionRows(prefix: string): void {
  try {
    // From the end, because a removal moves the keys after it.
    for (let i = sessionStorage.length - 1; i >= 0; i--) {
      const key = sessionStorage.key(i)
      if (key?.startsWith(prefix))
        sessionStorage.removeItem(key)
    }
  }
  catch { /* no such store here (Node, SSR): nothing to remove */ }
}

async function deleteAccountRows(account: StorageAccount): Promise<boolean> {
  if (!isIndexedDbAvailable())
    return true
  const deadline = new AbortController()
  const timer = setTimeout(
    () => deadline.abort(new Error('The database did not answer in time.')),
    STORAGE_DELETION_TIMEOUT_MS,
  )
  try {
    const generation = await Promise.race([
      deleteAccountRowsBefore(account, deadline.signal),
      new Promise<never>((_, reject) => {
        deadline.signal.addEventListener('abort', () => reject(deadline.signal.reason), { once: true })
      }),
    ])
    recordDeletedGeneration(account, generation)
    publishDeletedGeneration(account, generation)
    return true
  }
  catch (err) {
    log.warn('the data of the account could not be deleted from this browser', err)
    return false
  }
  finally {
    clearTimeout(timer)
  }
}

function publishDeletedGeneration(account: StorageAccount, generation: number): void {
  try {
    publishKvInvalidations([
      deletedGenerationKey(account, generation),
    ])
  }
  catch (err) {
    // The rows are gone all the same. A tab that misses the message notices at its next write.
    log.warn('failed to tell the other tabs about the deleted account data', err)
  }
}

/** Delete the rows in one transaction, and resolve the generation that it deleted. */
async function deleteAccountRowsBefore(account: StorageAccount, deadline: AbortSignal): Promise<number> {
  // A batch that already started can hold rows of the account, and it can still wait
  // for the database to open. It must finish first, so that the transaction below
  // finds its rows, and so that the other tabs hear of them before they hear of the
  // deletion.
  await flushKvWrites()
  return updateKvTransaction(async (tx) => {
    const generationKey = accountStorageKey(account, KEY_DATA_GENERATION)
    const [row, keys] = await Promise.all([
      tx.get(generationKey),
      tx.keysWithPrefix(accountStorageKeyPrefix(account)),
    ])
    const generation = parseDataGeneration(row)
    await Promise.all([
      ...keys.filter(key => !survivesDataDeletion(key)).map(key => tx.delete(key)),
      tx.put({
        k: deletedGenerationKey(account, generation),
        v: null,
        e: Date.now() + LOCAL_KEY_SPECS[PREFIX_DELETED_DATA_GENERATION].ttlMs,
      }),
      tx.put({
        k: generationKey,
        v: generation + 1,
        e: Number.POSITIVE_INFINITY,
      }),
    ])
    return generation
  }, deadline)
}

function recordDeletedGeneration(account: StorageAccount, generation: number): void {
  deletedGenerations.set(account, Math.max(generation, deletedGenerations.get(account) ?? -1))
}

/** Another tab deleted `generation` of the account's data. End the account here when this page holds it. */
function noticeDeletedGeneration(marker: string): void {
  const deletion = parseDeletedGenerationKey(marker)
  if (deletion === null)
    return
  const { account, generation } = deletion
  recordDeletedGeneration(account, generation)
  if (account !== storageAccount || account === deletedAccount)
    return
  const loaded = loadedGenerations.get(account)
  if (loaded !== undefined && loaded > generation)
    return
  // Refuse the writes before anything unmounts, because an unmount saves drafts.
  deletedAccount = account
  for (const listener of dataDeletionListeners) {
    try {
      listener(account)
    }
    catch (err) {
      log.warn('an account whose data was deleted did not end', err)
    }
  }
  forgetAccountData(account)
}

setKvWriteFence({
  markerFor: (key) => {
    if (survivesDataDeletion(key))
      return null
    for (const [account, generation] of loadedGenerations) {
      if (key.startsWith(accountStorageKeyPrefix(account)))
        return deletedGenerationKey(account, generation)
    }
    return null
  },
  onRefused: noticeDeletedGeneration,
})

// ---------------------------------------------------------------------------
// Cleanup
// ---------------------------------------------------------------------------

/**
 * Delete every `leapmux:`-family key of one Web Storage store that `isRegistered`
 * rejects, or whose wrapper is missing, malformed or expired.
 *
 * `() => false` makes it an unconditional retirement of the whole family, which
 * is what the localStorage half now wants: nothing registers there any more.
 *
 * The WHOLE walk is guarded, not each access. A store that throws on `length`
 * -- Node and server-side rendering have no such global at all -- must not
 * reject `runCleanup`, because that would skip every sweep after it.
 */
function sweepStorage(
  storage: () => Storage,
  isRegistered: (key: string) => boolean,
): void {
  try {
    const store = storage()
    const now = Date.now()
    const keysToDelete: string[] = []
    for (let i = 0; i < store.length; i++) {
      const key = store.key(i)
      if (!key)
        continue
      if (!key.startsWith(NAMESPACE) && !key.startsWith(RETIRED_NAMESPACE))
        continue
      if (isRegistered(key)) {
        try {
          const raw = store.getItem(key)
          if (raw !== null) {
            const parsed = JSON.parse(raw)
            if (isWrappedValue(parsed) && parsed.e > now)
              continue
          }
        }
        catch { /* parse error → treat as stale */ }
      }
      keysToDelete.push(key)
    }
    for (const key of keysToDelete) {
      try {
        store.removeItem(key)
      }
      catch { /* ignore removal errors */ }
    }
  }
  catch { /* no such store here (Node, SSR): nothing to sweep */ }
}

/**
 * Scan localStorage and sessionStorage and delete every `leapmux:`-family key
 * that is unregistered, that carries a scope its registration does not allow,
 * or whose wrapper is missing / malformed / expired.
 *
 * It judges a key by the key itself, never by the current account, because it
 * runs before any identity resolves and it has to answer for EVERY account's
 * keys. Another account's fresh key is registered and unexpired, so it is kept;
 * that is the whole point of scoping. Another account's expired key still goes,
 * so a TTL is not something an unused account can dodge.
 *
 * A flat key left by an earlier build resolves to the `device` scope, does not
 * match the `account` scope its name is registered under, and is therefore
 * unknown -- which is how the move to scoped keys retires the old ones without
 * a migration step.
 */
export async function runCleanup(opts: { checkRegistrations: boolean } = { checkRegistrations: true }): Promise<void> {
  sweepStorage(() => sessionStorage, isRegisteredSessionKey)
  // The `leapmux:` family no longer lives in localStorage at all, so nothing
  // there is registered and every namespaced key goes. No values are copied
  // across: the local UI state, drafts and worker key pins a browser holds are
  // re-earned on the next load, and carrying them would mean maintaining a
  // translation between two layouts for the sake of one release.
  sweepStorage(() => localStorage, () => false)
  const now = Date.now()
  const deleted = await sweepKv(now, isRegisteredLocalKey, opts)
  // Drop what the sweep deleted from the mirror, so a synchronous read cannot
  // serve a value that is no longer on disk. Pin rows are never mirrored.
  for (const key of deleted) {
    if (isBrowserPreferencesKey(key))
      void reloadBrowserPreferenceMirror(key)
    else
      mirror.delete(key)
  }
  // Notify peers about every preference deletion, including unmirrored rows
  // for another account. That peer may still hold the deleted row in memory.
  publishKvRemovals(deleted)

  let deletedPins: string[]
  try {
    deletedPins = await sweepTrustKv(now, isRegisteredLocalKey, {
      ...opts,
      // The one nonexpiring row: expiry may not take the removal revision, or a
      // stale pin commit would re-validate against a revision that restarted.
      isExemptFromExpiry: isPinRemovalRevisionStoredKey,
      // A corrupt pin row must remain visible to the strict read as a failure.
      expiryValidatorForKey: key => isPinStoredKey(key)
        ? isValidPinMapRow
        : undefined,
    })
  }
  catch (err) {
    log.warn('trusted Worker key cleanup failed; the trust rows were preserved', err)
    return
  }
  // A PIN ROW goes through the pin notification path even here, so a pin map
  // the sweep expired is announced exactly like a committed removal -- and
  // including when this tab is the one sweeping it.
  commitPinInvalidations(deletedPins.map(k => ({ k, invalidate: true as const })))
}

// ---------------------------------------------------------------------------
// Cross-tab changes
// ---------------------------------------------------------------------------

/** Subscribers to another tab's committed changes. */
const changeListeners = new Set<(storedKeys: ReadonlySet<string> | null) => void>()

// Stores created without a Solid owner cannot unsubscribe on unmount.
// Clear their listeners between tests in a shared Vitest worker. Module
// singletons subscribe again in the afterStorageAccount phase.
registerTestResetHook(() => changeListeners.clear())

function notifyPreferenceChange(key: string): void {
  if (storedKeyFor(KEY_BROWSER_PREFS) === key) {
    const keys = new Set([key])
    for (const listener of changeListeners) {
      try {
        listener(keys)
      }
      catch (err) {
        log.warn('browser preference listener failed', err)
      }
    }
  }
}

/**
 * Subscribers to pin-only invalidation hints.
 *
 * A pin hint says "a pin row changed; re-read it" and identifies the stored row --
 * it carries no pin bytes, so key material never reaches the BroadcastChannel
 * every tab receives. Both this tab's own commits and another tab's broadcast
 * arrive here through the same shape.
 */
const pinInvalidationListeners = new Set<(change: KeyInvalidationChange) => void>()

/**
 * Run `listener` when a pin row changes -- a committed update or removal in any
 * tab, or an expiry the sweep or a read noticed. Returns the unsubscribe.
 */
export function onKeyPinsInvalidated(listener: (change: KeyInvalidationChange) => void): () => void {
  pinInvalidationListeners.add(listener)
  return () => pinInvalidationListeners.delete(listener)
}

/** Whether `stored` is one of the two pin rows, under any account. */
function isPinStoredKey(stored: string): boolean {
  const parsed = parseStoredKey(stored)
  return parsed !== null && parsed.scope === 'account' && isPinGatewayName(parsed.name)
}

/** Whether `stored` is the nonexpiring removal revision row, under any account. */
function isPinRemovalRevisionStoredKey(stored: string): boolean {
  const parsed = parseStoredKey(stored)
  return parsed !== null && parsed.scope === 'account' && parsed.name === KEY_KEY_PINS_REMOVAL_REVISION
}

/** Whether `stored` is one of the CURRENT account's two pin rows. */
function isActiveAccountPinKey(stored: string): boolean {
  if (!isPinStoredKey(stored))
    return false
  const parsed = parseStoredKey(stored)
  return parsed !== null
    && storageAccount !== null
    && stored === accountStorageKey(storageAccount, parsed.name)
}

/**
 * Deliver pin hints to this tab's subscribers, for the ACTIVE account's rows
 * only. Another account's pin change is nobody's business in this tab, and the
 * mirror never holds a pin row to update.
 */
function deliverPinInvalidations(changes: readonly KeyInvalidationChange[]): void {
  if (pinInvalidationListeners.size === 0)
    return
  for (const change of changes) {
    if (!isActiveAccountPinKey(change.k))
      continue
    for (const listener of pinInvalidationListeners) {
      try {
        listener(change)
      }
      catch (err) {
        log.warn('key pin invalidation listener failed', err)
      }
    }
  }
}

/**
 * Notify a listener after a peer write or local preference reconciliation
 * updates the mirror. The payload identifies stored keys, or null when the
 * entire store changed.
 */
export function onStorageChanged(listener: (storedKeys: ReadonlySet<string> | null) => void): () => void {
  changeListeners.add(listener)
  return () => changeListeners.delete(listener)
}

interface AsyncKeyInvalidationSubscription {
  readonly prefix: string
  readonly listener: (key: string) => void
}

const asyncKeyInvalidationListeners = new Set<AsyncKeyInvalidationSubscription>()

/**
 * Notify a listener when another tab commits a write or delete to an async key
 * under the active storage account matching `prefix`. Receives the logical key
 * (stripped of the active account prefix, keeping `prefix` intact).
 */
export function onAsyncKeyInvalidated(prefix: string, listener: (key: string) => void): () => void {
  const subscription: AsyncKeyInvalidationSubscription = { prefix, listener }
  asyncKeyInvalidationListeners.add(subscription)
  return () => asyncKeyInvalidationListeners.delete(subscription)
}

function deliverAsyncKeyInvalidations(storedKey: string): void {
  if (storageAccount === null || asyncKeyInvalidationListeners.size === 0)
    return
  const accountPrefix = accountStorageKeyPrefix(storageAccount)
  if (!storedKey.startsWith(accountPrefix))
    return
  const logicalKey = storedKey.slice(accountPrefix.length)
  for (const subscription of asyncKeyInvalidationListeners) {
    if (!logicalKey.startsWith(subscription.prefix))
      continue
    try {
      subscription.listener(logicalKey)
    }
    catch (err) {
      log.warn('async key invalidation listener failed', err)
    }
  }
}

onKvBroadcast((changes) => {
  if (changes === null) {
    if (preferenceHydration !== undefined)
      preferenceHydration.changed = true
    if (mirroredAccount !== null)
      void reloadBrowserPreferenceMirror(accountStorageKey(mirroredAccount, KEY_BROWSER_PREFS))
    for (const listener of changeListeners)
      listener(null)
    // A whole-store change leaves the pin rows as unknown as everything else;
    // the answer is the same -- re-read. Another account's rows are not ours to
    // announce, so only the active account's two keys are hinted.
    if (storageAccount !== null) {
      deliverPinInvalidations([
        {
          k: accountStorageKey(storageAccount, KEY_KEY_PINS),
          invalidate: true,
        },
        {
          k: accountStorageKey(storageAccount, KEY_KEY_PINS_REMOVAL_REVISION),
          invalidate: true,
        },
      ])
    }
    return
  }
  const touched = new Set<string>()
  const pinHints: KeyInvalidationChange[] = []
  for (const change of changes) {
    // PIN ROWS never enter the mirror and their values never travel on the
    // channel: every variant that identifies one means "re-read", because the
    // pin gateway never accepts a value from this notification path.
    if (isPinStoredKey(change.k)) {
      pinHints.push({ k: change.k, invalidate: true })
      continue
    }
    if (isBrowserPreferencesKey(change.k)) {
      void reloadBrowserPreferenceMirror(change.k)
      continue
    }
    // A key-only variant for any other row carries no value for the mirror.
    // Another tab sends it either when deleting the account's data or after
    // committing a write/delete to an async draft family.
    if ('invalidate' in change) {
      noticeDeletedGeneration(change.k)
      deliverAsyncKeyInvalidations(change.k)
      continue
    }
    const forCurrentMirror = mirror.has(change.k) || isMirroredKey(change.k)
    const forHydratingAccount = syncHydration !== undefined && isMirroredKey(change.k, syncHydration.account)
    // Only rows THIS tab mirrors (now or once the open hydration commits). An
    // unmirrored key, an unregistered key and another ACCOUNT's key all fall
    // out here -- matched on the key as stored, which is the same rule a
    // subscriber matches on.
    if (!forCurrentMirror && !forHydratingAccount)
      continue
    // A pending local write owns the mirror until it commits; do not let an
    // older peer broadcast clobber it.
    if (peekKvPending(change.k) !== undefined)
      continue
    const spec = localSpecForStoredKey(change.k)
    const enforceMonotonic = !('removed' in change) && change.replace !== true && spec?.monotonic === true
    if (forHydratingAccount) {
      recordSyncHydration(
        change.k,
        'removed' in change
          ? null
          : { v: change.v, e: change.e },
        enforceMonotonic,
      )
    }
    // A value that a tab published before the deletion can arrive after it.
    if (!forCurrentMirror || (spec !== null && isDeleted(change.k, spec)))
      continue
    if ('removed' in change) {
      mirror.delete(change.k)
    }
    else {
      if (enforceMonotonic && isMonotonicBlocked(mirror.get(change.k), change.v, Date.now(), true))
        continue
      mirror.set(change.k, { v: change.v, e: change.e })
    }
    touched.add(change.k)
  }
  deliverPinInvalidations(pinHints)
  if (touched.size > 0) {
    for (const listener of changeListeners)
      listener(touched)
  }
})

/**
 * Deliver a change notification as if another tab had sent one. FOR TESTS.
 *
 * The values are assumed to be in the mirror already, which is what a test that
 * wrote them through the ordinary accessors has. It exists so a SUBSCRIBER's
 * test can drive the callback synchronously and stay about the subscriber; the
 * transport itself -- the channel, the echo suppression, the key filtering --
 * is covered in this module's own tests.
 */
export function deliverStorageChangeForTests(storedKeys: ReadonlySet<string> | null): void {
  for (const listener of changeListeners)
    listener(storedKeys)
}

/** Whether `stored` is a key the mirror for `account` is responsible for holding. */
function isMirroredKey(stored: string, account: StorageAccount | null = mirroredAccount): boolean {
  const spec = localSpecForStoredKey(stored)
  if (spec === null || spec.access !== 'sync')
    return false
  if (spec.scope === 'device')
    return true
  return account !== null && stored.startsWith(accountStorageKeyPrefix(account))
}

/**
 * Run `body` once the browser is idle. Returns the cancel.
 *
 * `~/lib/idleCallback` owns the fallback, and the reason to route through it
 * rather than to test `requestIdleCallback` here is its `hasIdleCallback`: it
 * requires BOTH halves of the pair, so a webview that exposes the request and
 * not the cancel takes the timer path for both. Scheduling with one mechanism
 * and cancelling with the other throws out of the dispose that `App` registers.
 */
function whenIdle(body: () => void): () => void {
  const handle = requestIdle(body, { timeout: IDLE_SWEEP_TIMEOUT_MS })
  return () => cancelIdle(handle)
}

/**
 * Start the storage cleanup: one sweep when the browser next goes idle, then
 * one every hour. Returns a dispose function that cancels both.
 *
 * THE FIRST SWEEP IS DEFERRED, because `App` starts it in its own body: it
 * walks every key in the origin, and every key is partitioned per account, so a
 * browser several accounts have signed in to pays for all of them on the
 * critical path to first paint. The sessionStorage half and the legacy
 * localStorage pass are both SYNCHRONOUS main-thread walks, which is what makes
 * that cost land on the frame rather than behind it.
 *
 * Deferring is safe because the sweep reclaims SPACE and is not a correctness
 * gate. A read cannot see a value the sweep would have deleted: `readMirror` and
 * `readDynamic` check the same expiration and remove the entry themselves, and a
 * flat key from an earlier build has no name any accessor composes.
 */
export function initStorageCleanup(): () => void {
  // A latch, not a queue: a sweep that is still running has already read every
  // key the next one would, so starting a second is pure duplicate work -- and
  // two concurrent passes would each report the other's deletions as their own.
  let sweeping = false
  let cancelIdleSweep: (() => void) | null = null
  // The registration pass runs ONCE per page, on the first sweep. It walks every
  // primary key in the table (see `sweepKv` for why it cannot be ranged), and
  // what it looks for changes only when a deploy changes the registry.
  let checkRegistrations = true
  const sweep = (): void => {
    if (sweeping)
      return
    sweeping = true
    const withRegistrations = checkRegistrations
    checkRegistrations = false
    void runCleanup({ checkRegistrations: withRegistrations })
      .catch((err: unknown) => log.warn('browser storage cleanup failed; the next scheduled sweep will retry', err))
      .finally(() => {
        sweeping = false
      })
  }
  // EVERY sweep waits for an idle window, not only the first. The two Web
  // Storage walks are synchronous main-thread work, so an hourly one that fired
  // straight off the timer would land in the middle of whatever the user is
  // doing. `IDLE_SWEEP_TIMEOUT_MS` caps the wait, so a page that never idles
  // still sweeps.
  const scheduleIdleSweep = (): void => {
    cancelIdleSweep?.()
    cancelIdleSweep = whenIdle(sweep)
  }
  scheduleIdleSweep()
  const id = setInterval(scheduleIdleSweep, CLEANUP_INTERVAL_MS)
  return () => {
    cancelIdleSweep?.()
    clearInterval(id)
  }
}
