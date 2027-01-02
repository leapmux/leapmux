import type { ArtifactViewMode, FileDiffBase, FileOpenSource, FileViewMode, TabAttentionEvent, TabAttentionKind, UsageViewMode } from './tab.types'
import type { ArtifactGroupLeafSelection } from '~/components/artifacts/artifactGroupData'
import type { AutomationView } from '~/components/automation/automationShell'
import type { MemoryTarget } from '~/components/memory/memoryShell'
import type { SearchPreviousAttemptTarget } from '~/components/shell/createSearchController'
import type { OverviewSelection } from '~/components/shell/OverviewOverlay'
import type { AgentActivityState, AgentGoalSnapshot, AgentStartupPrompt, AvailableOptionGroup, BackgroundTaskStatus, PermissionPreset, PermissionPresetKind, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import type { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import type { AgentStateLevel, TabAttentionState, TerminalStateLevel } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { StorageAccount } from '~/lib/browserStorage'
import type { LayoutState, LayoutTab } from '~/lib/layout'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { TabPayloadView } from '~/lib/tabPayload'
import type { SearchSeed } from '~/stores/search.store'
import { equals, isMessage } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, getOwner, onCleanup } from 'solid-js'
import { createStore, produce, reconcile, unwrap } from 'solid-js/store'
import { AgentGoalSnapshotSchema, AgentProvider, AgentStartupPromptSchema, AgentStatus, PermissionPresetSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactAddressSchema, ArtifactGroupAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType as TabTypeEnum } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalProgress_State, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind as ProtoTabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '~/lib/assertNever'
import { KEY_TAB_MRU, KEY_TAB_TITLES, localStorageGet, localStorageHas, localStorageRemove, localStorageSetIfChanged, onBeforeStorageFlush, onStorageAccountChange, onStorageChanged, STORAGE_DEDUP_REFRESH_INTERVAL_MS, storageAccountId, storageAccountUserId, storedKeyFor } from '~/lib/browserStorage'
import { assignDefined } from '~/lib/jsonPick'
import { basename } from '~/lib/paths'
import { loadStringRecord, ownString, persistStringRecord, reactiveString } from '~/lib/persistedStringMap'
import { shallowEqual, shallowEqualArrays } from '~/lib/shallowEqual'
import { registerTestResetHook } from '~/lib/testResetHooks'
import { browserUrlHost } from '~/lib/url'

/**
 * Worker-sourced and client-local tab metadata.
 *
 * `TabRecord` owns identity and placement — `tab_type`, `tab_id`, `tile_id`,
 * `position`, `worker_id`, and `tombstone_at`. The join reads those from the
 * projection. Canonical presentation registers supply initial FILE preferences.
 * Metadata holds subsequent client-local presentation overrides.
 *
 * What is left splits in two, and both are keyed by tab id — which is globally
 * unique across the user's whole account per the `TabRecord` protocol invariant,
 * so one flat map holds every workspace at once:
 *
 *   - **worker-sourced**: fetched by `listAgents` / `listTerminals` and kept
 *     fresh by the per-worker `WatchEvents` stream. The hub never sees most of
 *     it and the CRDT has no field for any of it.
 *   - **client-local**: MRU, notification dot, and the file-open provenance that
 *     only this browser knows.
 *
 * The four sections below are what `tabView.assemble` reads, expressed as types
 * rather than as comment headers. `TabMetadata` is their intersection, so
 * `patch` still accepts any of them and no call site changes. What the split
 * buys is that the partition this doc has always described is now something the
 * compiler and the reader share: a field added to `AgentMeta` and forgotten in
 * `assemble`'s AGENT arm is a type error, where before both were prose.
 *
 * Deliberately NOT a discriminated union keyed on tab type. Doing that would
 * mean storing the kind here, and `tab_type` is owned by the projection --
 * storing it a second time is precisely what `reconcileFromProjection` existed
 * to repair. A kind PARAMETER on `patch` was the alternative; it would make a
 * mis-targeted write a compile error at ~72% of call sites, but the discriminant
 * would be a caller-supplied literal with nothing tying it to the tab id. The
 * worst outcome of a mis-targeted
 * write today is a field no `assemble` branch reads back -- dead, not corrupting.
 */

/** Fields every tab kind carries. */
export interface SharedMeta {
  // Optional metadata fields are `T | undefined`: producers routinely build a
  // patch whose absent proto fields arrive as explicit undefined, and
  // `mergeDefined` SKIPS those by design (see its doc). Only a real value
  // ('', false) clears a stored field.
  title?: string | undefined
  /**
   * Single source of truth for unseen tab attention and badge state.
   * `tabView` derives `hasNotification` from this field after applying
   * `resolveTabAttentionPolicy` for the tab's `TabAttentionMode`.
   * Uses `null` as an explicit clearing value because `mergeDefined` skips `undefined`.
   */
  attentionEvent?: TabAttentionEvent | null | undefined
  /**
   * Set after a complete Worker snapshot answers for this tab.
   * AgentInfo and private payload snapshots are complete.
   * OpenTerminal returns only identity, title, and publication, so ordinary
   * terminal creation leaves this unset until ListTerminals supplies its state.
   * A local resize or partial status event also leaves it unset.
   */
  hydrated?: boolean | undefined
  workingDir?: string | undefined
  createdAt?: string | undefined
  /** Repo toplevel linking this tab to the repo-keyed git store entry. */
  gitToplevel?: string | undefined
  /** A Worker-verified working checkout. An empty string identifies a directory outside Git. */
  checkoutRoot?: string | undefined
  /** Worker-authoritative archived workspace state from Option 1b state levels. */
  workspaceArchived?: boolean | undefined
  /** Worker-authoritative cross-device attention sequence (`TabAttentionState`). */
  attentionSeq?: bigint | undefined
  /** Worker-authoritative acknowledged attention sequence (`TabAttentionState`). */
  ackSeq?: bigint | undefined
  /** Worker-authoritative attention kind (`TabAttentionState`). */
  attentionKind?: ProtoTabAttentionKind | undefined
  /** Optional process exit code carried by `TabAttentionState` (`null` clears). */
  attentionExitCode?: number | null | undefined
  /** Epoch milliseconds when the latest `TabAttentionState` occurred. */
  attentionOccurredAtMs?: bigint | undefined
  /** Epoch milliseconds until which the user or an agent hides the entry. Zero while no snooze runs. */
  attentionSnoozedUntilMs?: bigint | undefined
  /** An agent asked for this snooze, and not the user. */
  attentionSnoozedByAgent?: boolean | undefined
}

export interface AgentMeta {
  replacesAgentId?: string | undefined
  replacedByAgentId?: string | undefined
  attemptNumber?: number | undefined
  supportsSideQuestion?: boolean | undefined
  failedTurnSeq?: bigint | undefined
  failedTurnSummary?: string | undefined
  todoInProgress?: number | undefined
  todoCurrent?: string | undefined
  agentProvider?: AgentProvider | undefined
  agentStatus?: AgentStatus | undefined
  publishedActivityState?: AgentActivityState | undefined
  settleSeq?: bigint | undefined
  lastSettleCause?: AgentSettleCause | undefined
  lastSettleToolUses?: number | null | undefined
  titleAutoGenerated?: boolean | undefined
  agentSessionId?: string | undefined
  resumeHandle?: string | undefined
  additionalDirs?: string[] | undefined
  /** Local Files and Diff choice. No effect on the agent working directory. */
  inspectedRoot?: string | undefined
  scratchId?: string | undefined
  optionValues?: Record<string, string> | undefined
  optionGroups?: AvailableOptionGroup[] | undefined
  /** The permission presets of the agent's provider (`AgentInfo.permissionPresets`). */
  permissionPresets?: PermissionPreset[] | undefined
  pendingPermissionPreset?: PermissionPresetKind | null | undefined
  /**
   * Subagent linkage. parentAgentId is set only for virtual child agents
   * (protoToAgentTabFields hydrates it from AgentInfo). Without it in AgentMeta
   * the field is written into the metadata store by patch() but never copied
   * back out by assemble(), so every consumer reading the assembled Tab sees
   * undefined -- composer gating, the corner icon, MRU exclusion and
   * rootAgentIdFor all silently break.
   */
  parentAgentId?: string | undefined
  spawnedByAgentId?: string | undefined
  spawnSpanId?: string | undefined
  /** Backend-authoritative: a child that accepts user messages is steerable. */
  acceptsMessages?: boolean | undefined
  /** Backend-authoritative: whether the tab can interrupt this agent's turn. */
  acceptsInterrupt?: boolean | undefined
  supportsFork?: boolean | undefined
  supportsAgentRestart?: boolean | undefined
  /** The role of the agent. Empty without one. */
  roleId?: string | undefined
  /** The agent started without the entries and the instructions of its workspace. */
  withoutWorkspaceMemory?: boolean | undefined
  /** Nobody hears that a turn or the program of this agent ends (`AgentInfo.quiet_turn_end`). */
  quietTurnEnd?: boolean | undefined
  automationRunStartedAt?: string | undefined
  /** How a queued input reaches the agent while its turn runs (see AgentInfo.queued_input_dispatch). */
  queuedInputDispatch?: QueuedInputDispatch | undefined
  providerChildKey?: string | undefined
  forkedFromAgentId?: string | undefined
  backgroundTaskStatus?: BackgroundTaskStatus | undefined
  /** The root agent that owns this agent's process and notification streams. */
  rootAgentId?: string | undefined
  /** Pending one-time startup confirmation prompt while STARTING (`null` clears). */
  startupPrompt?: AgentStartupPrompt | null | undefined
  messageSeqHwm?: bigint | undefined
  readSeq?: bigint | undefined
  readAtMs?: bigint | undefined
  goal?: AgentGoalSnapshot | null | undefined
  todoTotal?: number | undefined
  todoCompleted?: number | undefined
  bgTaskTotal?: number | undefined
  bgTaskActive?: number | undefined
  planFilePath?: string | undefined
  planTitle?: string | undefined
  inputQueueRevision?: bigint | undefined
}

export interface TerminalMeta {
  isQuake?: boolean | undefined
  terminalStatus?: TerminalStatus | undefined
  exitCode?: number | null | undefined
  scratchId?: string | undefined
  shellStartDir?: string | undefined
  shell?: string | undefined
  shellInstanceId?: string | undefined
  screen?: Uint8Array | undefined
  /**
   * Cumulative PTY byte offset this tab has already applied to its xterm.
   * Seeded at hydration from the backend's `screen_end_offset` (the offset at
   * the end of `screen`, which equals `screen.length` before the ring wraps and
   * is larger once bytes fall off), then advanced monotonically as TerminalData
   * events arrive. A later `ListTerminals` reply never moves it: see
   * `withoutClientHeldTerminalFields`. Echoed back as
   * `WatchTerminalEntry.after_offset` on resubscribe so the handler skips bytes
   * we already have.
   *
   * Read from HERE, never through the assembled `Tab` -- and that is the point.
   * The worker emits one `TerminalEvent_Data` per `ptmx.Read` with no
   * coalescing, so this is written at PTY-read frequency. `tabView`'s join
   * subscribes to every metadata field it reads, so keeping this one on the
   * assembled `Tab` made a busy terminal re-run the O(all-tabs) join and re-sort
   * every workspace on each chunk (measured 0.247ms at 100 tabs, 0.750ms at
   * 300). Reading it straight off the store is also strictly more correct for
   * the resubscribe cursor: it cannot lag behind a join that has not recomputed.
   */
  lastOffset?: number | undefined
  /** Each loss of queued output requests a new screen. Zero means no recovery is pending. */
  resyncId?: bigint | undefined
  /** PTY-driven title from OSC 0/2; does not replace a user rename (`title`). */
  ptyTitle?: string | undefined
  /** Task progress from OSC 9;4 (ConEmu / Windows Terminal protocol). */
  progressState?: TerminalProgress_State | undefined
  progressPercent?: number | undefined
  terminalGeneration?: bigint | undefined
  cols?: number | undefined
  rows?: number | undefined
  contentReady?: boolean | undefined
}

/**
 * Shared by name, NOT by meaning: an agent's startup error is its provider
 * failing to launch, a terminal's is the shell. They live in one place only
 * because `assemble` copies them into both shapes.
 */
export interface StartupMeta {
  startupError?: string | undefined
  startupMessage?: string | undefined
}

export interface FileMeta {
  /**
   * Registered with the worker over E2EE (`RegisterTabPayload`) so peers can
   * resolve it; the hub never sees a file path, which is why it cannot live in
   * the CRDT.
   */
  filePath?: string | undefined
  fileOpenSource?: FileOpenSource | undefined
  /**
   * Viewer controls store per-client overrides here. The join falls back to
   * the canonical creation preferences when this client has no override.
   */
  displayMode?: string | undefined
  fileViewMode?: FileViewMode | undefined
  fileDiffBase?: FileDiffBase | undefined
  /** The base branch of the payload. It is private, so the Worker holds it and not the Hub. */
  fileBaseRef?: string | undefined
  /**
   * Client-local pending anchor/line navigation target with a monotonic nonce (`null` clears).
   * Read directly from metadata by `TileRenderer` (never by `tabView.assemble`)
   * so updating it does not re-run the O(all-tabs) join or remount `FileViewer`.
   */
  fileTarget?: FileNavigationTarget | null | undefined
}

/**
 * An IMAGE tab: one image an agent returned inside one chat message.
 *
 * Deliberately a REFERENCE and not the bytes. The pixels already live in the
 * chat store (or one `GetAgentMessages` lookup away), and copying a screenshot into tab
 * state would put it in a layer that is swept, mirrored and persisted for
 * reasons that have nothing to do with images. The three fields travel to the
 * worker over E2EE for the same reason `filePath` does: message seqs are
 * worker-local, and which one a user opened is a fact about their reading.
 */
export interface ImageMeta {
  /** The agent whose transcript holds the message. */
  imageAgentId?: string | undefined
  /** Per-agent message seq. */
  imageSeq?: bigint | undefined
  /** Index in `imagesForRow` for a tool result or `mermaidDiagrams` for assistant text. */
  imageIndex?: number | undefined
}

/**
 * Browser tab fields from its `BrowserTabPayload`.
 *
 * They travel to the worker over E2EE for the reason `filePath` does: a URL
 * can identify a signed-in page, so the hub must never see it. The worker rewrites
 * the payload when the page URL or title changes or the user binds an agent, and
 * publishes it again, so every field here can change after the tab opened.
 */
export interface BrowserMeta {
  /** The last committed URL of the active page, as the worker stored it. */
  browserUrl?: string | undefined
  /** The active page title from the private tab payload. */
  browserTitle?: string | undefined
  /** The agent or terminal tab that opened the tab; `''` when a user opened it. */
  browserOwnerTabId?: string | undefined
  /** The agent the user bound to the tab; `''` when none is bound. */
  browserBoundAgentId?: string | undefined
  /** The network Worker, or `''` for the Worker that runs the browser. */
  browserNetworkWorkerId?: string | undefined
  browserProfileId?: string | undefined
  /** True when the browser tab runs in hermetic offline artifact preview mode. */
  browserOffline?: boolean | undefined
  /** Revision of the complete browser payload that populated these fields. */
  browserPayloadRevision?: bigint | undefined
}

export interface ComputerMeta {
  computerMode?: ComputerSessionMode | undefined
  computerDisplayId?: string | undefined
  computerOwnerTabId?: string | undefined
  computerBoundAgentId?: string | undefined
}

export interface UsageModeRequest {
  mode: UsageViewMode
  nonce: number
}

export interface UsageMeta {
  /**
   * Client-local requested Usage sub-view mode with a monotonic nonce (`null` clears).
   * Read directly from metadata by `UsageTabView` (never by `tabView.assemble`)
   * so switching sub-views does not re-run the O(all-tabs) join or remount the view.
   */
  usageModeTarget?: UsageModeRequest | null | undefined
}

/** One saved side chat. Its ID is unique only on its Worker. */
export interface SideChatRef {
  workerId: string
  chatId: string
}

export interface SideChatsMeta {
  /**
   * The side chat that the Side Chats tab must select, with a monotonic nonce (`null` clears).
   * The tab reads it directly from the metadata, as the Usage tab reads `usageModeTarget`.
   */
  sideChatTarget?: (SideChatRef & { nonce: number }) | null | undefined
}

export interface ArtifactGroupLeafTarget {
  selection: ArtifactGroupLeafSelection
  /** Distinguishes two requests for the same artifact, such as two clicks on one thumbnail. */
  nonce: number
}

/**
 * Everything about a tab the CRDT does not carry. The intersection is what
 * `patch` accepts, so a caller may still write any field -- see `SharedMeta`
 * for why that laxity is deliberate rather than an oversight.
 */
export type TabMetadata = SharedMeta & AgentMeta & TerminalMeta & StartupMeta & FileMeta & ImageMeta & BrowserMeta & ComputerMeta & UsageMeta & SideChatsMeta & {
  automationId?: string | undefined
  attemptAgentId?: string | undefined
  /** Window-local navigation. The Worker payload contains only the identity. */
  automationTarget?: { view: AutomationView, nonce: number }
  memoryTarget?: MemoryTarget
  attemptTarget?: SearchPreviousAttemptTarget
  overviewTarget?: OverviewSelection
  searchSeed?: SearchSeed
  artifactAddress?: ArtifactAddress | undefined
  artifactGroupAddress?: ArtifactGroupAddress | undefined
  /**
   * Client-local pending leaf selection target with a monotonic nonce (`null` clears).
   * Read directly from metadata by `TileRenderer` (never by `tabView.assemble`)
   * so updating it does not re-run the O(all-tabs) join or remount `ArtifactGroupTabView`.
   */
  artifactGroupLeafTarget?: ArtifactGroupLeafTarget | null | undefined
  artifactViewMode?: ArtifactViewMode | undefined
  artifactOriginAgentId?: string | undefined
  artifactRevisionOrdinal?: bigint | undefined
}

/** Narrowing helpers for callers that only hold a `FileViewMode`-ish value. */
export type { FileDiffBase, FileViewMode }

/**
 * The metadata patch a decoded `TabPayload` implies.
 *
 * Three callers write it -- the private-event stream (bootstrap replay and live
 * updates), the optimistic creation of a tab, and the read of the tab that an
 * artifact link refers to -- and they must agree field for field, because each
 * marks the tab `hydrated` and whichever runs last is what the tab keeps.
 *
 * An ARTIFACT or an ARTIFACT_GROUP payload is only an address. Its title, its version
 * number, and its source agent come from the details that the Worker sends beside it. Without details,
 * the patch says nothing about them.
 *
 * Empty proto strings of a FILE or an IMAGE payload map to ABSENCE (via
 * assignDefined) rather than `''` because they arrive as proto3 fields: an
 * absent one is `''`, and `mergeDefined` treats a real `''` as a CLEARING write
 * rather than as "no opinion". The BROWSER and COMPUTER payloads are the
 * exceptions, and the case of BROWSER below says why.
 */
export function tabPayloadMetadata(payload: TabPayloadView): TabMetadata {
  const shared: TabMetadata = { hydrated: true }
  switch (payload.kind) {
    case 'artifact':
      shared.artifactAddress = payload.address
      if (payload.details) {
        shared.title = payload.details.title
        shared.artifactRevisionOrdinal = payload.details.ordinal
        shared.artifactOriginAgentId = payload.details.originAgentId
      }
      return shared
    case 'artifactGroup':
      shared.artifactGroupAddress = payload.address
      if (payload.details) {
        shared.title = payload.details.title
        shared.artifactOriginAgentId = payload.details.originAgentId
      }
      return shared
    case 'automation':
      return { ...shared, automationId: payload.automationId }
    case 'previousAttempt':
      return { ...shared, attemptAgentId: payload.agentId }
    case 'memory':
    case 'overview':
    case 'search':
      return shared
    case 'artifactLibrary':
    case 'usage':
    case 'sideChats':
      assignDefined(shared, 'workingDir', payload.workingDir || undefined)
      return shared
    case 'file':
      assignDefined(shared, 'workingDir', payload.workingDir || undefined)
      assignDefined(shared, 'filePath', payload.filePath || undefined)
      assignDefined(shared, 'fileBaseRef', payload.baseRef || undefined)
      return shared
    case 'image':
      assignDefined(shared, 'title', payload.title || undefined)
      assignDefined(shared, 'imageAgentId', payload.agentId || undefined)
      shared.imageSeq = payload.seq
      shared.imageIndex = payload.imageIndex
      return shared
    case 'browser':
      // The real values, `''` included, and NOT through `assignDefined`. The
      // Worker publishes the whole payload again on every change. An empty
      // binding clears the old agent, and an empty route uses the browser host.
      assignDefined(shared, 'workingDir', payload.workingDir || undefined)
      shared.browserUrl = payload.url
      shared.browserTitle = payload.title
      shared.browserOwnerTabId = payload.ownerTabId
      shared.browserBoundAgentId = payload.boundAgentId
      shared.browserNetworkWorkerId = payload.networkWorkerId
      shared.browserProfileId = payload.profileId
      assignDefined(shared, 'browserOffline', payload.offline || undefined)
      assignDefined(shared, 'browserPayloadRevision', payload.revision)
      return shared
    case 'computer':
      // The real values also, for the reason that the case of `browser` gives. Only a
      // payload of the Worker has a title.
      assignDefined(shared, 'title', payload.title)
      shared.computerMode = payload.mode
      shared.computerDisplayId = payload.displayId
      shared.computerOwnerTabId = payload.ownerTabId
      shared.computerBoundAgentId = payload.boundAgentId
      return shared
    default:
      return assertNever(payload)
  }
}

/**
 * The tab ids a metadata sweep must treat as live: the CRDT holds an
 * untombstoned record for them.
 *
 * A tombstone is what says the tab is gone. `applyTombstoneTab` REPLACES the
 * record with a tombstoned one rather than deleting the map key, so
 * `Object.keys(state.tabs)` alone lists every tab the account ever opened
 * -- reading that as "still here" made this sweep a no-op and let closed
 * terminals' `screen` buffers accumulate for the life of the page, the exact
 * leak its caller exists to prevent.
 *
 * Deliberately the raw `TabRecord` set, NOT the projection's `ownedTabs`. A tab
 * whose tile chain is momentarily unresolvable -- mid-batch during a close's
 * undo-split, or between a Batch frame and the `EntityMaterialized` frame that
 * creates its new tile -- drops out of the projection while remaining perfectly
 * alive. Sweeping on that signal deletes live state: the tab reappears a tick
 * later with its title, git badges and terminal scrollback gone for good, and
 * nothing refetches them because the tab already "exists".
 *
 * Whether a tab EXISTS and where it SITS are different questions. Only the
 * first one may retire its metadata.
 *
 * NOT-LIVE IS NOT THE SAME AS RETIRED, and that distinction belongs to the
 * caller -- see {@link useMetadataSweep}. An id this set omits may be a tab the
 * CRDT has not heard of YET rather than one that went away.
 */
export function liveTabIds(state: { tabs: Readonly<Record<string, unknown>> }): Set<string> {
  const live = new Set<string>()
  forEachLiveTab(state, tabId => live.add(tabId))
  return live
}

function forEachLiveTab<T>(state: { tabs: Readonly<Record<string, T>> }, visit: (tabId: string, tab: T) => void): void {
  for (const [tabId, rec] of Object.entries(state.tabs)) {
    if (rec !== undefined)
      visit(tabId, rec)
  }
}

/**
 * Merge `fields` into `target`, SKIPPING undefined values.
 *
 * The skip is load-bearing, not an optimisation: a partial update from one
 * source (a git-status event, a hydration reply) must not blank fields another
 * source owns. Both write paths below need exactly this loop, and they used to
 * carry byte-identical copies of it — which is one copy too many for a rule
 * whose whole point is that it holds everywhere. It also means a producer that
 * wants to CLEAR a field has to write a real value (`''`, `false`), never
 * `undefined`; see `protoToTerminalTabFields`.
 */
function mergeDefined(target: TabMetadata, fields: TabMetadata): void {
  // `unwrap` because `target` is a store DRAFT: Solid wraps every nested plain
  // object and array in a proxy, so reading `target.optionValues` hands back a
  // proxy that can never be `Object.is`-equal to the raw object a producer is
  // trying to write. Comparing against the unwrapped row is what makes the
  // check below answer about VALUES rather than about proxy identity.
  const current = unwrap(target) as Record<string, unknown>
  for (const [k, v] of Object.entries(fields)) {
    if (v !== undefined && !sameStoredValue(current[k], v))
      (target as Record<string, unknown>)[k] = v
  }
}

/** Whether two arrays hold permission presets that are equal by content. */
function samePermissionPresets(prev: unknown[], next: unknown[]): boolean {
  return prev.length === next.length && prev.every((preset, index) => {
    const other = next[index]
    return isMessage(preset, PermissionPresetSchema) && isMessage(other, PermissionPresetSchema)
      && equals(PermissionPresetSchema, preset, other)
  })
}

/**
 * Would writing `next` over `prev` change anything a consumer can observe?
 *
 * Reference reuse for object-valued fields, enforced HERE — at the single write
 * point — rather than by each producer remembering to thread the previous value
 * in and report `undefined` for "unchanged".
 *
 * The worker re-decodes and re-ships whole payloads on every push, so an
 * unchanged repo or catalog arrives as an equal-but-FRESH object. A `Tab` is a
 * join result compared with `shallowEqual` (per-key `Object.is`) and `<For>`
 * keys its rows by that identity, so writing one of those back re-keys the tab
 * and tears down every row rendered from it. Skipping the write is
 * observationally identical — the values are equal by content, and the tab keeps
 * the object it already had — which is exactly what makes a no-op re-broadcast a
 * no-op. Primitives fall through to the assignment and Solid's own store
 * equality drops them, so this only ever decides the object cases.
 *
 * `ArrayBuffer.isView` FIRST, and it is not an optimisation. `screen` is a
 * `Uint8Array`; `Array.isArray` is false for it and `shallowEqual` would fall
 * through to `Object.keys`, allocating one index string PER BYTE of a serialized
 * terminal scrollback to answer a question reference identity already answers.
 * The writer replaces that buffer rather than mutating it, so reference identity
 * IS the correct test.
 *
 * Arrays element-wise: `optionGroups` reaches this already
 * reference-stabilised per group by `mergeStableOptionGroupRefs`, which knows
 * how to compare a proto and is where that belongs. All this needs to see is
 * whether the stabiliser handed back the same elements.
 *
 * `permissionPresets` arrives as new messages in each `ListAgents` reply, although
 * the presets of a provider never change, so its elements compare by content.
 */
function sameStoredValue(prev: unknown, next: unknown): boolean {
  if (Object.is(prev, next))
    return true
  if (ArrayBuffer.isView(prev) || ArrayBuffer.isView(next))
    return false
  if (Array.isArray(prev) && Array.isArray(next))
    return shallowEqualArrays(prev, next) || samePermissionPresets(prev, next)
  if (isMessage(prev, AgentStartupPromptSchema) && isMessage(next, AgentStartupPromptSchema))
    return equals(AgentStartupPromptSchema, prev, next)
  if (isMessage(prev, AgentGoalSnapshotSchema) && isMessage(next, AgentGoalSnapshotSchema))
    return equals(AgentGoalSnapshotSchema, prev, next)
  if (isMessage(prev, ArtifactAddressSchema) && isMessage(next, ArtifactAddressSchema))
    return equals(ArtifactAddressSchema, prev, next)
  if (isMessage(prev, ArtifactGroupAddressSchema) && isMessage(next, ArtifactGroupAddressSchema))
    return equals(ArtifactGroupAddressSchema, prev, next)
  return shallowEqual(prev, next)
}

/**
 * Read and validate the persisted MRU stamp map.
 *
 * Returns the cleaned `Record<tabId, number>` (finite, positive stamps only)
 * plus the high-water mark, or `{ stamps: {}, max: 0 }` if storage is empty or
 * every entry was invalid. Validating here means the seed loop below can index
 * straight in without re-checking.
 *
 * One JSON blob keyed by tab id — no workspace dimension, because `tabMetadata`
 * itself is keyed by globally-unique tab id and holds every workspace at once.
 * Exact-match (a singleton), not a templated prefix family: see `KEY_TAB_MRU`.
 */
function loadMru(): { stamps: Record<string, number>, max: number } {
  if (storageAccountId() === null)
    return { stamps: {}, max: 0 }
  const raw = localStorageGet<unknown>(KEY_TAB_MRU)
  if (!raw || typeof raw !== 'object' || Array.isArray(raw))
    return { stamps: {}, max: 0 }
  const stamps: Record<string, number> = {}
  let max = 0
  for (const [tabId, stamp] of Object.entries(raw as Record<string, unknown>)) {
    if (typeof stamp === 'number' && Number.isFinite(stamp) && stamp > 0) {
      stamps[tabId] = stamp
      if (stamp > max)
        max = stamp
    }
  }
  return { stamps, max }
}

const MRU_PERSIST_DEBOUNCE_MS = 500
const activeMruCancelers = new Set<() => void>()
registerTestResetHook(() => {
  for (const cancel of activeMruCancelers)
    cancel()
  activeMruCancelers.clear()
})

/**
 * Copy a plain MRU map into a plain `Record<tabId, number>` for IndexedDB
 * persistence. Reads the non-reactive map directly without walking store proxies.
 */
function mruSnapshot(mruByTabId: ReadonlyMap<string, number>): Record<string, number> {
  const mru: Record<string, number> = {}
  for (const [tabId, stamp] of mruByTabId)
    mru[tabId] = stamp
  return mru
}

/** Whether two plain MRU maps hold identical keys and monotonic stamps. */
function sameMruMap(a: ReadonlyMap<string, number>, b: ReadonlyMap<string, number>): boolean {
  if (a.size !== b.size)
    return false
  for (const [tabId, stamp] of a) {
    if (b.get(tabId) !== stamp)
      return false
  }
  return true
}

/**
 * Write the MRU stamp map back to IndexedDB via {@link localStorageSetIfChanged}
 * on a 500 ms trailing debounce, flushed immediately on unload (`onBeforeStorageFlush`),
 * `remove`, and `dropTabs`.
 *
 * When the map becomes empty, removes `KEY_TAB_MRU` if present rather than
 * persisting an empty object.
 */
function createMruPersister(readMap: () => ReadonlyMap<string, number>, onFlushed?: () => void) {
  let lastSyncedAt = Date.now()
  let mirrorDirty = false
  let debounceTimer: ReturnType<typeof setTimeout> | undefined

  function cancelPending(): void {
    if (debounceTimer !== undefined) {
      clearTimeout(debounceTimer)
      debounceTimer = undefined
    }
    activeMruCancelers.delete(cancelPending)
  }

  function flushNow(): void {
    cancelPending()
    if (storageAccountId() === null) {
      mirrorDirty = false
      onFlushed?.()
      return
    }
    const mru = mruSnapshot(readMap())
    const now = Date.now()
    if (Object.keys(mru).length === 0) {
      if (localStorageHas(KEY_TAB_MRU))
        localStorageRemove(KEY_TAB_MRU)
      lastSyncedAt = now
      mirrorDirty = false
      onFlushed?.()
      return
    }
    localStorageSetIfChanged(KEY_TAB_MRU, mru, STORAGE_DEDUP_REFRESH_INTERVAL_MS, shallowEqual)
    lastSyncedAt = now
    mirrorDirty = false
    onFlushed?.()
  }

  function schedulePersist(): void {
    cancelPending()
    const account = storageAccountId()
    if (account === null)
      return
    activeMruCancelers.add(cancelPending)
    debounceTimer = setTimeout(() => {
      debounceTimer = undefined
      activeMruCancelers.delete(cancelPending)
      if (storageAccountId() !== account)
        return
      flushNow()
    }, MRU_PERSIST_DEBOUNCE_MS)
  }

  return {
    flushNow,
    schedulePersist,
    cancelPending,
    hasPendingPersist(): boolean {
      return debounceTimer !== undefined
    },
    /**
     * O(1) guard for the `touchMru` head-hit fast path: skips scheduling a write
     * on every focus click while no peer tab touched `KEY_TAB_MRU` and the TTL
     * refresh interval has not elapsed.
     */
    refreshHeadIfDue(): void {
      if (storageAccountId() === null)
        return
      if (
        !mirrorDirty
        && debounceTimer === undefined
        && Date.now() - lastSyncedAt < STORAGE_DEDUP_REFRESH_INTERVAL_MS
        && localStorageHas(KEY_TAB_MRU)
      ) {
        return
      }
      schedulePersist()
    },
    markDirty(): void {
      mirrorDirty = true
    },
    markClean(): void {
      lastSyncedAt = Date.now()
      mirrorDirty = false
    },
  }
}

function hasTitleRelevantField(fields: TabMetadata): boolean {
  return (
    fields.title !== undefined
    || fields.browserTitle !== undefined
    || fields.ptyTitle !== undefined
    || fields.filePath !== undefined
    || fields.browserUrl !== undefined
  )
}

function deriveCachedTitle(meta: TabMetadata): string | undefined {
  if (meta.title)
    return meta.title
  if (meta.browserTitle)
    return meta.browserTitle
  if (meta.ptyTitle)
    return meta.ptyTitle
  if (meta.filePath)
    return basename(meta.filePath) || undefined
  if (meta.browserUrl)
    return browserUrlHost(meta.browserUrl) || undefined
  return undefined
}

/**
 * What a live event can write that a snapshot reply of the worker (`ListAgents`,
 * `ListTerminals`) also states. Each kind has its own count, because an event of
 * one kind says nothing about the other. See `patchLive`.
 *
 * - `'status'`: the lifecycle of the tab.
 * - `'catalog'`: the option-group catalog of an agent.
 * - `'git'`: the repository snapshot of the tab.
 */
export type LiveWrite = 'status' | 'catalog' | 'git'

/** Composite key for Worker-scoped metadata in `state.byWorkerTab`. */
export function workerTabKey(workerId: string, tabId: string): string {
  return `${workerId}\0${tabId}`
}

/** Composite key for Worker-scoped `tab_attention` rows (`"${tabType}:${tabId}"`). */
export function tabAttentionKey(tabType: TabType, tabId: string): string {
  return `${tabType}:${tabId}`
}

function parseAttentionKeyTabId(key: string): string {
  const idx = key.indexOf(':')
  return idx >= 0
    ? key.slice(idx + 1)
    : key
}

/** Map Option 1b `AgentStateLevel` fields onto `TabMetadata`. */
export function agentStateLevelMetadata(
  level: AgentStateLevel,
): TabMetadata {
  const fields: TabMetadata = {
    hydrated: true,
    publishedActivityState: level.publishedActivityState,
    settleSeq: level.settleSeq,
    lastSettleCause: level.lastSettleCause,
    lastSettleToolUses: level.lastSettleToolUses ?? null,
    title: level.title,
    titleAutoGenerated: level.titleAutoGenerated,
    workingDir: level.workingDir,
    gitToplevel: level.gitToplevel,
    agentSessionId: level.agentSessionId,
    parentAgentId: level.parentAgentId,
    spawnedByAgentId: level.spawnedByAgentId,
    startupError: level.startupError,
    startupMessage: level.startupMessage,
    startupPrompt: level.startupPrompt ?? null,
    spawnSpanId: level.spawnSpanId,
    acceptsMessages: level.acceptsMessages,
    acceptsInterrupt: level.acceptsInterrupt,
    rootAgentId: level.rootAgentId,
    queuedInputDispatch: level.queuedInputDispatch,
    providerChildKey: level.providerChildKey,
    forkedFromAgentId: level.forkedFromAgentId,
    supportsFork: level.supportsFork,
    supportsAgentRestart: level.supportsAgentRestart,
    roleId: level.roleId,
    withoutWorkspaceMemory: level.withoutWorkspaceMemory,
    quietTurnEnd: level.quietTurnEnd,
    backgroundTaskStatus: level.backgroundTaskStatus,
    resumeHandle: level.resumeHandle,
    permissionPresets: [...level.permissionPresets],
    pendingPermissionPreset: level.pendingPermissionPreset ?? null,
    scratchId: level.scratchId,
    automationRunStartedAt: level.automationRunStartedAt || undefined,
    additionalDirs: [...level.additionalDirs],
    createdAt: level.createdAt,
    messageSeqHwm: level.messageSeqHwm,
    readSeq: level.readSeq,
    readAtMs: level.readAtMs,
    goal: level.goal ?? null,
    replacesAgentId: level.replacesAgentId,
    replacedByAgentId: level.replacedByAgentId,
    attemptNumber: level.attemptNumber,
    supportsSideQuestion: level.supportsSideQuestion,
    failedTurnSeq: level.failedTurnSeq,
    failedTurnSummary: level.failedTurnSummary,
    todoInProgress: level.todoInProgress,
    todoCurrent: level.todoCurrent,
    todoTotal: level.todoTotal,
    todoCompleted: level.todoCompleted,
    bgTaskTotal: level.bgTaskTotal,
    bgTaskActive: level.bgTaskActive,
    planFilePath: level.planFilePath,
    planTitle: level.planTitle,
    workspaceArchived: level.workspaceArchived,
  }
  if (level.provider !== AgentProvider.UNSPECIFIED)
    fields.agentProvider = level.provider
  if (level.status !== AgentStatus.UNSPECIFIED)
    fields.agentStatus = level.status
  if (level.optionValues) {
    const optionValues: Record<string, string> = {}
    for (const [k, v] of Object.entries(level.optionValues)) {
      if (v)
        optionValues[k] = v
    }
    if (Object.keys(optionValues).length > 0)
      fields.optionValues = optionValues
  }
  return fields
}

/** Map Option 1b `TerminalStateLevel` fields onto `TabMetadata`. */
export function terminalStateLevelMetadata(
  level: TerminalStateLevel,
  opts?: { skipStatus?: boolean },
): TabMetadata {
  const fields: TabMetadata = {
    hydrated: true,
    isQuake: level.isQuake,
    exitCode: level.exitCode ?? null,
    title: level.title,
    ptyTitle: level.ptyTitle,
    workingDir: level.workingDir,
    shellStartDir: level.shellStartDir,
    scratchId: level.scratchId,
    automationRunStartedAt: level.automationRunStartedAt || undefined,
    gitToplevel: level.gitToplevel,
    shell: level.shell,
    startupError: level.startupError,
    startupMessage: level.startupMessage,
    shellInstanceId: level.status === TerminalStatus.READY ? level.shellInstanceId : '',
    progressState: level.progress?.state ?? TerminalProgress_State.UNSPECIFIED,
    progressPercent: level.progress?.percent ?? 0,
    terminalGeneration: level.generation,
    workspaceArchived: level.workspaceArchived,
  }
  if (!opts?.skipStatus && level.status !== TerminalStatus.UNSPECIFIED) {
    fields.terminalStatus = level.status
    if (level.status === TerminalStatus.EXITED)
      fields.contentReady = true
  }
  return fields
}

/** Map an Option 1b `TabAttentionState` onto `TabMetadata`. */
export function tabAttentionStateMetadata(attention: TabAttentionState): TabMetadata {
  return {
    attentionSeq: attention.attentionSeq,
    ackSeq: attention.ackSeq,
    attentionKind: attention.kind,
    attentionExitCode: attention.exitCode ?? null,
    attentionOccurredAtMs: attention.occurredAtMs,
    attentionSnoozedUntilMs: attention.snoozedUntilMs ?? 0n,
    attentionSnoozedByAgent: attention.snoozedByAgent,
  }
}

const CLEARED_ATTENTION_METADATA: TabMetadata = {
  attentionSeq: 0n,
  ackSeq: 0n,
  attentionKind: ProtoTabAttentionKind.UNSPECIFIED,
  attentionExitCode: null,
  attentionOccurredAtMs: 0n,
  attentionSnoozedUntilMs: 0n,
  attentionSnoozedByAgent: false,
}

export interface ReconcileWorkerSnapshotResult {
  removedAgentIds: string[]
  removedTerminalIds: string[]
  clearedAttentionKeys: string[]
}

export function createTabMetadataStore() {
  // Seed MRU eagerly into a dedicated plain Map, before any render can read
  // `mruHead`. Keeping MRU out of `state.byTabId` keeps `tabView.assemble` and
  // its downstream maps (`byWorkspace`, `byKey`, `byTile`) untouched on tab
  // switches; only explicit MRU subscribers observe `mruVersion`.
  const { stamps: seedStamps, max: seedMax } = loadMru()
  const mruByTabId = new Map<string, number>(Object.entries(seedStamps))
  const [mruVersion, setMruVersion] = createSignal(0)
  const dirtyMruTabIds = new Set<string>()
  const clearDirtyMru = () => dirtyMruTabIds.clear()
  let persistMru = createMruPersister(() => mruByTabId, clearDirtyMru)

  const [state, setState] = createStore<{
    userId: StorageAccount | null
    accountGeneration: number
    byTabId: Record<string, TabMetadata>
  }>({
    userId: storageAccountId(),
    accountGeneration: 0,
    byTabId: {},
  })
  // Account-scoped tab display title cache mirrored synchronously from
  // IndexedDB (`KEY_TAB_TITLES`). Kept in its own reactive store so
  // `metadata.get(tabId)` carries only real live/client metadata and never
  // duplicates or masks live `title`, `ptyTitle`, `filePath`, or `browserTitle`.
  const [cachedTitles, setCachedTitles] = createStore<Record<string, string>>(loadStringRecord(KEY_TAB_TITLES))
  let cachedTitlesDirty = false
  let mruCounter = seedMax

  // Per-Worker Option 1b entity tracking for bootstrap reconciliation.
  const workerAgents = new Map<string, Set<string>>()
  const workerTerminals = new Map<string, Set<string>>()
  const workerAttentionKeys = new Map<string, Set<string>>()
  const payloadOwners = new Map<string, { workerId: string, type: TabType, fields: Set<keyof TabMetadata> }>()
  const lostLevels = new Map<string, number>()
  const invalidate = (workerId: string) => lostLevels.set(workerId, (lostLevels.get(workerId) ?? 0) + 1)
  const ownerWorkerByTabId = new Map<string, string>()

  const flushCachedTitles = () => {
    if (!cachedTitlesDirty)
      return
    cachedTitlesDirty = false
    persistStringRecord(KEY_TAB_TITLES, unwrap(cachedTitles))
  }

  const trackInWorkerSet = (index: Map<string, Set<string>>, workerId: string, id: string) => {
    let set = index.get(workerId)
    if (!set) {
      set = new Set()
      index.set(workerId, set)
    }
    set.add(id)
  }

  const removeFromWorkerSet = (index: Map<string, Set<string>>, workerId: string, id: string) => {
    const set = index.get(workerId)
    if (!set)
      return
    set.delete(id)
    if (set.size === 0)
      index.delete(workerId)
  }

  const deleteCachedTitles = (tabIds: Iterable<string>, defer = false) => {
    const raw = unwrap(cachedTitles)
    const toDelete: string[] = []
    for (const tabId of tabIds) {
      if (ownString(raw, tabId) !== undefined)
        toDelete.push(tabId)
    }
    if (toDelete.length === 0)
      return
    setCachedTitles(produce((draft) => {
      for (const tabId of toDelete)
        delete draft[tabId]
    }))
    cachedTitlesDirty = true
    if (!defer)
      flushCachedTitles()
  }

  // How many live events of each kind every tab applied. Plain data, not store state:
  // no reader renders it, and a counter that sits in a reactive row would turn every
  // repeated status push into a write that `sameStoredValue` could not drop.
  const liveEpochs: Record<LiveWrite, Map<string, number>> = {
    status: new Map(),
    catalog: new Map(),
    git: new Map(),
  }

  const titleEpochs = new Map<string, number>()

  const replaceMruMap = (next: ReadonlyMap<string, number>): boolean => {
    if (sameMruMap(mruByTabId, next))
      return false
    mruByTabId.clear()
    for (const [tabId, stamp] of next)
      mruByTabId.set(tabId, stamp)
    return true
  }

  const syncMruFromPeer = () => {
    const { stamps: peerStamps, max: peerMax } = loadMru()
    const peerMap = new Map<string, number>(Object.entries(peerStamps))
    const hadPending = persistMru.hasPendingPersist()
    let localExceededPeer = false
    if (hadPending) {
      // Merge only keys touched locally since the last flush so tabs deleted
      // or swept by a peer are never resurrected.
      for (const tabId of dirtyMruTabIds) {
        const localStamp = mruByTabId.get(tabId)
        if (localStamp === undefined)
          continue
        const peerStamp = peerMap.get(tabId)
        if (peerStamp === undefined || localStamp > peerStamp) {
          peerMap.set(tabId, localStamp)
          localExceededPeer = true
        }
      }
    }
    const changed = replaceMruMap(peerMap)
    mruCounter = Math.max(mruCounter, peerMax)
    if (changed)
      setMruVersion(v => v + 1)
    if (!hadPending) {
      persistMru.markDirty()
      return
    }
    if (localExceededPeer) {
      persistMru.markDirty()
      persistMru.flushNow()
    }
    else {
      persistMru.cancelPending()
      clearDirtyMru()
      persistMru.markClean()
    }
  }

  const unsubscribe = onStorageAccountChange(() => {
    persistMru.cancelPending()
    clearDirtyMru()
    const { stamps, max } = loadMru()
    titleEpochs.clear()
    workerAgents.clear()
    workerTerminals.clear()
    workerAttentionKeys.clear()
    ownerWorkerByTabId.clear()
    payloadOwners.clear()
    lostLevels.clear()
    cachedTitlesDirty = false
    mruByTabId.clear()
    for (const [id, mru] of Object.entries(stamps))
      mruByTabId.set(id, mru)
    mruCounter = max
    persistMru = createMruPersister(() => mruByTabId, clearDirtyMru)
    for (const epochs of Object.values(liveEpochs))
      epochs.clear()
    batch(() => {
      setMruVersion(v => v + 1)
      setState(reconcile({
        userId: storageAccountId(),
        accountGeneration: state.accountGeneration + 1,
        byTabId: {},
      }))
      setCachedTitles(reconcile(loadStringRecord(KEY_TAB_TITLES)))
    })
  })
  const unsubscribeChanges = onStorageChanged((keys) => {
    if (keys === null) {
      // Authoritative full-storage reset (for example, deleteAccountData): cancel
      // any pending local MRU debounce so wiped stamps are never written back.
      persistMru.cancelPending()
      clearDirtyMru()
      syncMruFromPeer()
      setCachedTitles(reconcile(loadStringRecord(KEY_TAB_TITLES)))
      return
    }
    const storedKey = storedKeyFor(KEY_TAB_MRU)
    if (storedKey !== null && keys.has(storedKey))
      syncMruFromPeer()
    const titlesKey = storedKeyFor(KEY_TAB_TITLES)
    if (titlesKey !== null && keys.has(titlesKey))
      setCachedTitles(reconcile(loadStringRecord(KEY_TAB_TITLES)))
  })
  const unsubscribeBeforeFlush = onBeforeStorageFlush(() => {
    if (persistMru.hasPendingPersist())
      persistMru.flushNow()
  })
  if (getOwner()) {
    onCleanup(() => {
      persistMru.cancelPending()
      unsubscribe()
      unsubscribeChanges()
      unsubscribeBeforeFlush()
    })
  }

  const recordTitleWrite = (tabId: string, fields: TabMetadata) => {
    if (fields.title !== undefined)
      titleEpochs.set(tabId, (titleEpochs.get(tabId) ?? 0) + 1)
  }

  const patch = (tabId: string, fields: TabMetadata, opts?: { deferTitlePersist?: boolean }) => {
    recordTitleWrite(tabId, fields)
    const touchesTitle = hasTitleRelevantField(fields)
    const touchesBrowser = fields.browserUrl !== undefined || fields.browserTitle !== undefined
    let nextCachedTitle: string | null | undefined
    batch(() => {
      setState(produce((s) => {
        const existing = s.byTabId[tabId] ?? {}
        const prevRevisionId = existing.artifactAddress?.ref?.revisionId
        const nextRevisionId = fields.artifactAddress?.ref?.revisionId
        if (prevRevisionId && nextRevisionId && prevRevisionId !== nextRevisionId) {
          if (fields.artifactRevisionOrdinal === undefined)
            delete existing.artifactRevisionOrdinal
          if (fields.artifactOriginAgentId === undefined)
            delete existing.artifactOriginAgentId
        }
        mergeDefined(existing, fields)
        if (touchesTitle) {
          const derived = deriveCachedTitle(existing)
          if (derived !== undefined)
            nextCachedTitle = derived
          else if (touchesBrowser && existing.hydrated)
            nextCachedTitle = null
        }
        s.byTabId[tabId] = existing
      }))
      if (nextCachedTitle === null) {
        deleteCachedTitles([tabId], opts?.deferTitlePersist)
      }
      else if (nextCachedTitle !== undefined) {
        const prev = ownString(unwrap(cachedTitles), tabId)
        if (prev !== nextCachedTitle) {
          setCachedTitles(tabId, nextCachedTitle)
          cachedTitlesDirty = true
          if (!opts?.deferTitlePersist)
            flushCachedTitles()
        }
      }
    })
  }

  const patchPayload = (tabId: string, fields: TabMetadata, opts?: {
    deferTitlePersist?: boolean
    source?: { workerId: string, type: TabType }
  }) => {
    if (fields.browserUrl !== undefined && (fields.browserPayloadRevision ?? 0n) < (state.byTabId[tabId]?.browserPayloadRevision ?? 0n))
      return
    const previous = payloadOwners.get(tabId)
    if (previous && opts?.source && (previous.workerId !== opts.source.workerId || previous.type !== opts.source.type)) {
      invalidate(previous.workerId)
      payloadOwners.delete(tabId)
    }
    // Merging additional fields into a streamed row preserves its ownership.
    // A local seed without a preceding Worker row stays local.
    const source = opts?.source ?? previous
    if (source) {
      const owned = payloadOwners.get(tabId) ?? { ...source, fields: new Set<keyof TabMetadata>() }
      for (const key of Object.keys(fields) as (keyof TabMetadata)[])
        owned.fields.add(key)
      // The hydrator derives this from the directory supplied by the stream.
      if (fields.workingDir !== undefined)
        owned.fields.add('checkoutRoot')
      payloadOwners.set(tabId, owned)
    }
    patch(tabId, fields, opts)
  }

  const forgetLiveEpochs = (tabId: string) => {
    titleEpochs.delete(tabId)
    for (const epochs of Object.values(liveEpochs))
      epochs.delete(tabId)
  }

  const patchLive = (tabId: string, fields: TabMetadata, writes: readonly LiveWrite[], opts?: { deferTitlePersist?: boolean }) => {
    patch(tabId, fields, opts)
    for (const write of writes) {
      const epochs = liveEpochs[write]
      epochs.set(tabId, (epochs.get(tabId) ?? 0) + 1)
    }
  }

  const writeWorkerScoped = (
    workerId: string,
    tabId: string,
    fields: TabMetadata,
    writes: readonly LiveWrite[] = [],
    opts?: { deferTitlePersist?: boolean },
  ) => {
    if (!workerId || !tabId)
      return
    const owner = ownerWorkerByTabId.get(tabId)
    if (owner !== undefined && owner !== workerId)
      return
    if (owner === undefined)
      ownerWorkerByTabId.set(tabId, workerId)

    if (writes.length > 0)
      patchLive(tabId, fields, writes, opts)
    else
      patch(tabId, fields, opts)
  }

  const dropWorkerAttentionKeysForTab = (workerId: string, tabId: string) => {
    const keys = workerAttentionKeys.get(workerId)
    if (!keys)
      return
    keys.delete(tabAttentionKey(TabTypeEnum.AGENT, tabId))
    keys.delete(tabAttentionKey(TabTypeEnum.TERMINAL, tabId))
    if (keys.size === 0)
      workerAttentionKeys.delete(workerId)
  }

  const dropTabRecord = (tabId: string, deferTitlePersist = false) => {
    const removedMru = mruByTabId.delete(tabId)
    dirtyMruTabIds.delete(tabId)
    batch(() => {
      if (removedMru)
        setMruVersion(v => v + 1)
      setState(produce((s) => {
        delete s.byTabId[tabId]
      }))
      deleteCachedTitles([tabId], deferTitlePersist)
    })
    forgetLiveEpochs(tabId)
    persistMru.flushNow()
  }

  const removeWorkerEntity = (
    index: Map<string, Set<string>>,
    workerId: string,
    tabId: string,
  ) => {
    if (!workerId || !tabId)
      return
    removeFromWorkerSet(index, workerId, tabId)
    dropWorkerAttentionKeysForTab(workerId, tabId)
    if (ownerWorkerByTabId.get(tabId) !== workerId)
      return
    ownerWorkerByTabId.delete(tabId)
    dropTabRecord(tabId)
  }

  /**
   * Whether `tabId` is a subagent that its Worker still reports as open.
   *
   * The Worker ends that report with `AgentStateRemoved`, or by leaving the
   * agent out of its next bootstrap. See `endedTabs`.
   *
   * Reads the raw row, because the sweep calls this from inside its effect. A
   * tracked read would run the sweep again for each later change of the row.
   */
  const isOpenSubagent = (tabId: string): boolean => {
    const workerId = ownerWorkerByTabId.get(tabId)
    return workerId !== undefined
      && Boolean(unwrap(state).byTabId[tabId]?.parentAgentId)
      && workerAgents.get(workerId)?.has(tabId) === true
  }

  const endedTabs = (retired: ReadonlySet<string>): Set<string> =>
    new Set([...retired].filter(tabId => !isOpenSubagent(tabId)))

  const clearWorkerTrackingForFlatRemoval = (tabIds: Iterable<string>) => {
    for (const tabId of tabIds) {
      const source = payloadOwners.get(tabId)
      if (source) {
        invalidate(source.workerId)
        payloadOwners.delete(tabId)
      }
      const workerId = ownerWorkerByTabId.get(tabId)
      if (!workerId)
        continue
      invalidate(workerId)
      ownerWorkerByTabId.delete(tabId)
      removeFromWorkerSet(workerAgents, workerId, tabId)
      removeFromWorkerSet(workerTerminals, workerId, tabId)
      dropWorkerAttentionKeysForTab(workerId, tabId)
    }
  }

  const applyAgentStateLevel = (
    workerId: string,
    level: AgentStateLevel,
    opts?: { deferTitlePersist?: boolean, pendingAxes?: ReadonlySet<string> },
  ) => {
    if (!workerId || !level.agentId)
      return
    trackInWorkerSet(workerAgents, workerId, level.agentId)
    const fields = agentStateLevelMetadata(level)
    if (fields.optionValues && opts?.pendingAxes && opts.pendingAxes.size > 0) {
      const prevValues = state.byTabId[level.agentId]?.optionValues
      if (prevValues) {
        let suppressed: Record<string, string> | undefined
        for (const axis of opts.pendingAxes) {
          if (prevValues[axis] !== undefined && fields.optionValues[axis] !== prevValues[axis]) {
            suppressed ??= { ...fields.optionValues }
            suppressed[axis] = prevValues[axis]
          }
        }
        if (suppressed)
          fields.optionValues = suppressed
      }
    }
    const writes: LiveWrite[] = ['status']
    if (level.gitToplevel)
      writes.push('git')
    writeWorkerScoped(workerId, level.agentId, fields, writes, opts)
  }

  const removeAgentState = (workerId: string, agentId: string) => {
    removeWorkerEntity(workerAgents, workerId, agentId)
  }

  const applyTerminalStateLevel = (
    workerId: string,
    level: TerminalStateLevel,
    opts?: { skipStatus?: boolean, deferTitlePersist?: boolean },
  ) => {
    if (!workerId || !level.terminalId)
      return
    trackInWorkerSet(workerTerminals, workerId, level.terminalId)
    const fields = terminalStateLevelMetadata(level, opts)
    const writes: LiveWrite[] = []
    if (!opts?.skipStatus && level.status !== TerminalStatus.UNSPECIFIED)
      writes.push('status')
    if (level.gitToplevel)
      writes.push('git')
    writeWorkerScoped(workerId, level.terminalId, fields, writes, opts)
  }

  const removeTerminalState = (workerId: string, terminalId: string) => {
    removeWorkerEntity(workerTerminals, workerId, terminalId)
  }

  const applyTabAttentionState = (workerId: string, attention: TabAttentionState) => {
    const tab = attention.tab
    if (!workerId || !tab?.tabId)
      return
    trackInWorkerSet(workerAttentionKeys, workerId, tabAttentionKey(tab.tabType, tab.tabId))
    writeWorkerScoped(workerId, tab.tabId, tabAttentionStateMetadata(attention))
  }

  const applyAgentInputQueueRevision = (workerId: string, agentId: string, revision: bigint) => {
    if (!workerId || !agentId)
      return
    writeWorkerScoped(workerId, agentId, { inputQueueRevision: revision })
  }

  function revokePayload(workerId: string, tabId: string, type: TabType, placed: LayoutTab | undefined, defer = false) {
    const source = payloadOwners.get(tabId)
    if (!source || source.workerId !== workerId || source.type !== type)
      return
    payloadOwners.delete(tabId)
    if (!placed) {
      dropTabRecord(tabId, defer)
      return
    }
    if (placed.workerId !== workerId || placed.tabType !== type)
      return
    setState(produce((s) => {
      const row = s.byTabId[tabId]
      if (row) {
        for (const field of source.fields)
          delete row[field]
      }
    }))
    const remaining = unwrap(state).byTabId[tabId]
    if (!remaining || deriveCachedTitle(remaining) === undefined)
      deleteCachedTitles([tabId], defer)
  }

  function reconcilePayloads(workerId: string, seen: ReadonlySet<string>, tabs: LayoutState['tabs']) {
    for (const [tabId, source] of payloadOwners) {
      if (source.workerId === workerId && !seen.has(tabId))
        revokePayload(workerId, tabId, source.type, tabs[tabId], true)
    }
  }

  const reconcileWorkerSnapshot = (
    workerId: string,
    seenAgentIds: ReadonlySet<string>,
    seenTerminalIds: ReadonlySet<string>,
    seenAttentionKeys: ReadonlySet<string>,
  ): ReconcileWorkerSnapshotResult => {
    const removedAgentIds: string[] = []
    for (const agentId of workerAgents.get(workerId) ?? []) {
      if (!seenAgentIds.has(agentId))
        removedAgentIds.push(agentId)
    }
    const removedTerminalIds: string[] = []
    for (const terminalId of workerTerminals.get(workerId) ?? []) {
      if (!seenTerminalIds.has(terminalId))
        removedTerminalIds.push(terminalId)
    }
    const clearedAttentionKeys: string[] = []
    for (const attKey of workerAttentionKeys.get(workerId) ?? []) {
      if (!seenAttentionKeys.has(attKey))
        clearedAttentionKeys.push(attKey)
    }

    batch(() => {
      for (const agentId of removedAgentIds)
        removeAgentState(workerId, agentId)
      for (const terminalId of removedTerminalIds)
        removeTerminalState(workerId, terminalId)
      for (const attKey of clearedAttentionKeys) {
        removeFromWorkerSet(workerAttentionKeys, workerId, attKey)
        const tabId = parseAttentionKeyTabId(attKey)
        if (ownerWorkerByTabId.get(tabId) === workerId && state.byTabId[tabId] !== undefined)
          patch(tabId, CLEARED_ATTENTION_METADATA)
      }
    })
    flushCachedTitles()

    return { removedAgentIds, removedTerminalIds, clearedAttentionKeys }
  }

  return {
    state,

    get(tabId: string): TabMetadata | undefined {
      return state.byTabId[tabId]
    },

    /** Apply an Option 1b `AgentStateLevel` snapshot for `(workerId, level.agentId)`. */
    applyAgentStateLevel,

    /** Remove Worker-owned agent metadata for `(workerId, agentId)`. */
    removeAgentState,

    /** Apply an Option 1b `TerminalStateLevel` snapshot for `(workerId, level.terminalId)`. */
    applyTerminalStateLevel,

    /** Remove Worker-owned terminal metadata for `(workerId, terminalId)`. */
    removeTerminalState,

    /** Apply an Option 1b `TabAttentionState` snapshot for `(workerId, state.tab.tabId)`. */
    applyTabAttentionState,

    /** Apply an Option 1b `AgentInputQueueRevisionLevel` for `(workerId, agentId)`. */
    applyAgentInputQueueRevision,

    /**
     * Reconcile Worker-owned agents, terminals, and `tab_attention` rows on
     * `WorkerBootstrapComplete`, removing tabs and clearing attention entries
     * absent from the fresh bootstrap snapshot.
     */
    reconcileWorkerSnapshot,

    /** Persist any deferred `KEY_TAB_TITLES` writes accumulated during bootstrap. */
    flushCachedTitles,

    /** Last-known display title restored from IndexedDB (`KEY_TAB_TITLES`), if any. */
    getCachedTitle(tabId: string): string | undefined {
      return reactiveString(cachedTitles, tabId)
    },

    /** All tab IDs currently holding a cached display title, for retirement sweeping. */
    cachedTitleIds(): string[] {
      return Object.keys(unwrap(cachedTitles))
    },

    /** All tab IDs currently holding an MRU stamp, for retirement sweeping. */
    mruTabIds(): string[] {
      return [...mruByTabId.keys()]
    },

    /** Monotonic MRU counter for `tabId` (non-reactive map read). */
    getMru(tabId: string): number | undefined {
      return mruByTabId.get(tabId)
    },

    /** Reactive version bumped whenever any tab's MRU stamp changes. */
    mruVersion,

    /**
     * Merge `fields` into a tab's metadata, creating the row if absent.
     * Undefined values are skipped rather than written, so a partial update from
     * one source (say a git-status event) can't blank fields another source owns.
     */
    patch,

    /**
     * Merge metadata derived from a worker-private `TabPayload`. Rejects stale
     * browser payloads whose `browserPayloadRevision` lags the stored revision
     * without affecting generic `patch` writes.
     */
    patchPayload,
    revokePayload,
    reconcilePayloads,
    privateStateGeneration: (workerId: string) => lostLevels.get(workerId) ?? 0,

    /**
     * Apply a live event and advance each supplied observation kind.
     * Status, catalog, and Git counters protect pending snapshot replies.
     * Every supplied title also advances titleEpoch through patch.
     */
    patchLive,

    /** `patchLive` for an event that writes the lifecycle of the tab and nothing else that a snapshot states. */
    patchLiveStatus(tabId: string, fields: TabMetadata) {
      patchLive(tabId, fields, ['status'])
    },

    /**
     * The number of live status events that this tab applied. The value changes
     * when one more event lands, and for no other reason.
     *
     * A reader that fetches a snapshot of the worker's state (`ListAgents`,
     * `ListTerminals`) reads it before it sends the request, and again when the
     * reply lands. A different value means the live stream wrote a status while
     * the reply was pending. The worker can read the snapshot before it sends
     * those events, so the reply can hold the older answer, and it must not
     * replace the status. Nothing sends the status again, so the tab would keep
     * the older one for as long as the page lives.
     *
     * Zero for a tab that applied no event, and for a tab that was removed.
     */
    liveStatusEpoch(tabId: string): number {
      return liveEpochs.status.get(tabId) ?? 0
    },

    /**
     * The number of live events with an option-group catalog that this tab applied.
     * It counts apart from {@link liveStatusEpoch}, because the two kinds of event
     * differ: a status event such as STARTING carries no catalog, and a settings
     * refresh carries a catalog and no status.
     *
     * A reader of a `ListAgents` reply compares it across the request, as it does
     * for the status. A different value means the tab holds a catalog that the
     * live stream wrote while the reply was pending. That catalog is newer than the
     * reply, so the reply must not replace it.
     *
     * Zero for a tab that applied no such event, and for a tab that was removed.
     */
    liveCatalogEpoch(tabId: string): number {
      return liveEpochs.catalog.get(tabId) ?? 0
    },

    /** Number of supplied titles, including local renames and private events. */
    titleEpoch(tabId: string): number {
      return titleEpochs.get(tabId) ?? 0
    },

    /** Number of live Git snapshots applied to this tab. */
    liveGitEpoch(tabId: string): number {
      return liveEpochs.git.get(tabId) ?? 0
    },

    /**
     * Merge `fields` into a tab's metadata ONLY when a row already exists.
     *
     * The counterpart to `patch` for a writer that fires on the way DOWN. `patch`
     * creates the row, which is what an open path needs -- it writes the metadata
     * before the op that creates the tab, and the row must survive that window
     * (see {@link useMetadataSweep}). A teardown writer has the opposite need: by
     * the time it runs, the tab may already be retired, and creating the row
     * again resurrects it permanently, because the sweep retires an id once and
     * that id can never be live again.
     *
     * The terminal screen-capture sink is the writer this exists for. It fires
     * from `disposeTerminalInstance`, which the view's unmount defers to a
     * microtask -- so for a terminal closed on another device it runs AFTER the
     * tombstone already reclaimed the row, and a `patch` there strands a full
     * serialized scrollback for the life of the page.
     */
    patchExisting(tabId: string, fields: TabMetadata) {
      if (state.byTabId[tabId] === undefined)
        return
      patch(tabId, fields)
    },

    remove(tabId: string) {
      clearWorkerTrackingForFlatRemoval([tabId])
      dropTabRecord(tabId)
    },

    /**
     * The tabs of `retired` whose Worker state ends with them.
     *
     * It leaves out a subagent that its Worker still reports as open. Its tab id
     * is its agent id, so the same id can return to the layout, and closing its
     * tab leaves the agent open. The Worker sends an agent's state and its
     * status when they change, never because a tab returned. A client that drops
     * them with the view therefore shows the returned tab without them, with the
     * generic `Agent` label. The Worker's own removal ends them. Every other tab
     * id leaves the layout for good.
     */
    endedTabs,

    /**
     * Drop metadata for every tab id in `retired`, except the Worker-sourced
     * state of a subagent that is still open (see `endedTabs`). Such a subagent
     * loses only the fields of the closed view.
     *
     * States what to DELETE, not what to keep, and that direction is the point:
     * a row the caller has formed no opinion about is never collateral. The one
     * caller is {@link useMetadataSweep} -- read its doc before changing this.
     * "Retired" is neither "not in the projection" (a tab whose tile chain is
     * momentarily unresolvable leaves the projection while remaining alive) nor
     * "not live" (a tab whose metadata is written before its creation op is not
     * live either, and it is about to be).
     *
     * "The worker has answered for this tab" is a field on the row swept here
     * (`hydrated`), deliberately NOT a companion cache keyed by tab id. Such a
     * cache would be swept on a different schedule than the row it describes,
     * so it could still say "already answered" for a row that is gone -- and
     * the FILE hydrator, reading that, would never ask again, stranding the tab
     * with no path for the life of the page.
     */
    dropTabs(retired: Set<string>) {
      if (retired.size === 0)
        return
      const ended = endedTabs(retired)
      clearWorkerTrackingForFlatRemoval(ended)
      let removedMru = false
      for (const tabId of retired) {
        if (mruByTabId.delete(tabId))
          removedMru = true
      }
      batch(() => {
        if (removedMru)
          setMruVersion(v => v + 1)
        setState(produce((s) => {
          for (const tabId of retired) {
            if (ended.has(tabId)) {
              delete s.byTabId[tabId]
              continue
            }
            const row = s.byTabId[tabId]
            if (row) {
              delete row.attentionEvent
              delete row.inspectedRoot
            }
          }
        }))
        deleteCachedTitles(ended)
      })
      for (const tabId of ended)
        forgetLiveEpochs(tabId)
      persistMru.flushNow()
    },

    /**
     * Stamp a tab as most-recently-used and return the counter value used.
     *
     * Stored in a plain map outside `state.byTabId` so activating a tab never
     * invalidates `tabView.assemble` or downstream tab maps. Persisted on a
     * 500 ms trailing debounce (flushed immediately on `onBeforeStorageFlush`,
     * `remove`, and `dropTabs`).
     */
    touchMru(tabId: string): number {
      if (mruByTabId.get(tabId) === mruCounter) {
        if (mruCounter > 0)
          persistMru.refreshHeadIfDue()
        return mruCounter
      }
      mruCounter += 1
      mruByTabId.set(tabId, mruCounter)
      dirtyMruTabIds.add(tabId)
      setMruVersion(v => v + 1)
      persistMru.schedulePersist()
      return mruCounter
    },
  }
}

export type TabMetadataStore = ReturnType<typeof createTabMetadataStore>

const ATTENTION_SEVERITY: Record<TabAttentionKind, number> = {
  input: 3,
  error: 2,
  exit: 2,
  completed: 1,
  activity: 1,
}

/**
 * Record an unseen tab attention event without downgrading a higher-severity
 * event (for example, keeping an earlier `input`, `error`, or `exit` event
 * when a later `completed` or `activity` event arrives). Repeated `activity`
 * events preserve the existing timestamp so background bells do not defeat
 * metadata deduplication.
 */
export function recordTabAttentionEvent(
  metadata: Pick<TabMetadataStore, 'get' | 'patch'>,
  tabId: string,
  event: TabAttentionEvent,
): void {
  const existing = metadata.get(tabId)?.attentionEvent ?? undefined
  if (existing && ATTENTION_SEVERITY[existing.kind] > ATTENTION_SEVERITY[event.kind])
    return
  const next = existing && event.kind === 'activity' && existing.kind === 'activity'
    ? existing
    : event
  metadata.patch(tabId, { attentionEvent: next })
}

/**
 * Drop metadata rows for tabs the Hub layout no longer has.
 *
 * Lives here rather than in the shell because every half it coordinates does —
 * `forEachLiveTab` and `dropTabs` — and the rule binding them ("read
 * `state.tabs`, NOT the projection's `ownedTabs`") was previously written out
 * three times, twice verbatim, because the caller sat in a different module.
 *
 * The sweep reclaims canonically retired rows, including terminal screen
 * buffers. Private revocation also removes unpublished or retired payload
 * metadata. Without the sweep, a long session retains closed terminal buffers.
 *
 * A row is retired when its tab was LIVE and then stopped being live — never
 * merely because it is not live now. `seen` is what encodes the difference, and
 * it is the whole reason this function holds state at all.
 *
 * Retiring every not-live id instead was a defect. An id absent from
 * `state.tabs` is not a tab that went away; it is one the Hub layout has not heard of
 * YET. Local creation seeds metadata before the Worker can publish the tab.
 * Opening a subagent view also seeds metadata before its layout command commits, because the
 * projection renders the tab synchronously and patching afterwards paints it
 * untitled. Any effect flush inside that window — and the metadata write itself
 * causes one, since a store write outside a batch runs the effects a previous
 * update queued — caught the row of a tab that was about to exist and deleted
 * it. A file opened from a git filter tab lost `fileViewMode`, `fileDiffBase`
 * and `fileOpenSource` that way, so it opened as a plain read of the working
 * copy with no diff-mode toolbar at all; the FILE hydrator then re-fetched the
 * path, which is why the tab still looked right.
 *
 * A tab closes when its available layout omits it. Removing a workspace from
 * the subscriber's allowed set also retires every tab it held. Keep known
 * tabs while a workspace still belongs to the account and its layout is unavailable.
 *
 * `seen` retains each observed tab's last workspace until the sweep retires it.
 *
 * The memo compares the live tab IDs and workspace ownership. A tile or
 * floating window can move every frame without changing either.
 *
 * `onRetire` lets sibling per-tab stores use this same proven lifecycle edge.
 * It runs before metadata drops the rows and only when at least one tab left.
 * `retired` holds every tab that left, for a store of view state. `ended` holds
 * the tabs whose Worker state ends with them, for a store of what a Worker
 * reports (see `endedTabs`).
 *
 * Must be called inside a SolidJS reactive root.
 */
export function useMetadataSweep(
  layoutState: () => LayoutState | null,
  metadata: TabMetadataStore,
  opts: {
    isBootstrapped: () => boolean
    /** Whether the account holds the workspace and its layout is unavailable. */
    workspaceLayoutUnavailable?: (workspaceId: string) => boolean
    onRetire?: (retired: ReadonlySet<string>, ended: ReadonlySet<string>) => void
  },
): void {
  const liveTabs = createMemo<{ userId: string, workspacesByTab: ReadonlyMap<string, string> } | null>(
    () => {
      const state = layoutState()
      if (!state || state.userId !== storageAccountUserId(metadata.state.userId))
        return null
      const workspacesByTab = new Map<string, string>()
      forEachLiveTab(state, (id, tab) => workspacesByTab.set(id, tab.workspaceId))
      return { userId: state.userId, workspacesByTab }
    },
    null,
    {
      equals: (a, b) => {
        if (a === b)
          return true
        if (!a || !b || a.userId !== b.userId || a.workspacesByTab.size !== b.workspacesByTab.size)
          return false
        for (const [id, workspaceId] of a.workspacesByTab) {
          if (!b.workspacesByTab.has(id) || b.workspacesByTab.get(id) !== workspaceId)
            return false
        }
        return true
      },
    },
  )

  // The tab ids the CRDT has reported live at least once. See above: this is
  // what tells a tab that WENT AWAY from one that has not ARRIVED.
  //
  // Seeded with the rows the store already holds, which at construction are the
  // ones it restored from the persisted MRU map. Those are tabs that WERE live
  // in an earlier session, so "was live, now is not" is exactly true for them --
  // and without the seed nothing ever reclaims a row for a tab closed on another
  // device while this page was away, because an id the CRDT never reports can
  // never enter this set.
  const seedSeen = () => new Map<string, string | undefined>([
    ...Object.keys(metadata.state.byTabId),
    ...metadata.cachedTitleIds(),
    ...metadata.mruTabIds(),
  ].map(id => [id, undefined]))
  let seen = seedSeen()
  let owner = metadata.state.userId
  let accountGeneration = metadata.state.accountGeneration

  createEffect(() => {
    const nextOwner = metadata.state.userId
    if (nextOwner !== owner || metadata.state.accountGeneration !== accountGeneration) {
      owner = nextOwner
      accountGeneration = metadata.state.accountGeneration
      seen = seedSeen()
    }
    const snapshot = liveTabs()
    if (!opts.isBootstrapped()) {
      // Record warm-checkpoint tabs in `seen` before canonical bootstrap lands
      // so checkpoint-only tabs closed offline are retired once canonical state
      // arrives without them.
      if (snapshot) {
        for (const [tabId, workspaceId] of snapshot.workspacesByTab)
          seen.set(tabId, workspaceId)
      }
      return
    }
    if (!snapshot)
      return
    const live = snapshot.workspacesByTab
    const retired = new Set<string>()
    for (const [tabId, workspaceId] of seen) {
      if (!live.has(tabId) && (workspaceId === undefined || !opts.workspaceLayoutUnavailable?.(workspaceId)))
        retired.add(tabId)
    }
    for (const tabId of retired)
      seen.delete(tabId)
    for (const [tabId, workspaceId] of live)
      seen.set(tabId, workspaceId)
    if (retired.size > 0)
      opts.onRetire?.(retired, metadata.endedTabs(retired))
    metadata.dropTabs(retired)
  })
}

/** Writes that arrived while a tab snapshot request waited. */
export interface TabWritesLanded {
  /** The live stream wrote a status, so the reply holds an older lifecycle. */
  status: (tabId: string) => boolean
  /** The live stream wrote an option-group catalog, so the reply holds an older catalog. */
  catalog: (tabId: string) => boolean
  git: (tabId: string) => boolean
  title: (tabId: string) => boolean
}

/**
 * Capture tab observation counters before requesting a snapshot.
 * Check the returned functions before mapping the reply, because a mapper
 * can update repository and catalog caches before returning metadata fields.
 */
export function watchTabWrites(metadata: TabMetadataStore, tabIds: readonly string[]): TabWritesLanded {
  const statusBefore = new Map(tabIds.map(tabId => [
    tabId,
    metadata.liveStatusEpoch(tabId),
  ]))
  const catalogBefore = new Map(tabIds.map(tabId => [
    tabId,
    metadata.liveCatalogEpoch(tabId),
  ]))
  const gitBefore = new Map(tabIds.map(tabId => [
    tabId,
    metadata.liveGitEpoch(tabId),
  ]))
  const titleBefore = new Map(tabIds.map(tabId => [
    tabId,
    metadata.titleEpoch(tabId),
  ]))
  return {
    title: tabId => metadata.titleEpoch(tabId) !== titleBefore.get(tabId),
    git: tabId => metadata.liveGitEpoch(tabId) !== gitBefore.get(tabId),
    status: tabId => metadata.liveStatusEpoch(tabId) !== statusBefore.get(tabId),
    catalog: tabId => metadata.liveCatalogEpoch(tabId) !== catalogBefore.get(tabId),
  }
}
