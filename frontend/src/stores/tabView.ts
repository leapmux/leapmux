import type { AgentActivityStore } from './agentActivity.store'
import type { AgentTab, ArtifactGroupTab, ArtifactsTab, ArtifactTab, BrowserTab, ComputerTab, FileTab, ImageTab, SideChatsTab, Tab, TerminalTab, UsageTab } from './tab.types'
import type { TabMetadataStore } from './tabMetadata.store'
import type { TabStatusStore } from './tabStatus.store'
import type { TabAttentionSurfacePolicy } from '~/lib/attentionPolicy'
import type { LayoutState, LayoutTab, Projection, RenderedTab } from '~/lib/layout'
import type { WorkerMetaSyncRegistry } from '~/lib/workerMetaSync'
import { createMemo, mapArray } from 'solid-js'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TabAttentionKind as ProtoTabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '~/lib/assertNever'
import { allowsAttentionKind, effectiveTabAttentionMode, resolveTabAttentionPolicy } from '~/lib/attentionPolicy'
import { renderedTabFrom } from '~/lib/layout/project'
import { comparePinnedFirst } from '~/lib/layout/state'
import { shallowEqual, shallowEqualArraysDeep } from '~/lib/shallowEqual'
import { cmpStr } from '~/lib/sync/id'
import { workerMetaSync } from '~/lib/workerMetaSync'
import { tabKey } from './tab.helpers'
import { decodeArtifactViewMode, decodeDisplayMode, decodeFileDiffBase, decodeFileViewMode } from './tabPresentation'

/**
 * The join.
 *
 * A `Tab` is not stored anywhere — it is assembled from the layout projection
 * (identity and placement), `tabMetadata` (everything the Hub layout does not
 * carry) and the tab status store (the status a process reports).
 *
 * There is no second copy of the placement, so a tab cannot drift from the
 * projection. A remote move shows up everywhere at once, in every workspace,
 * with no active/inactive distinction.
 */

export interface CreateTabViewOpts {
  orderedKeys?: (workspaceId: string, tileId: string) => readonly string[] | undefined
  /**
   * The shared user-wide projection; null before the layout bootstrap arrives.
   *
   * Identity is meaningful: with a `ProjectionCache` wired (production, and
   * `test-support/tabStores`) `projectLayout()` hands back the same `renderedTabs`
   * array whenever no tab's placement moved, which is what lets `placedTabs`
   * below skip its walk entirely.
   */
  projection: () => Projection | null
  /**
   * Raw layout state, for the alive-but-unresolved check.
   *
   * MUST notify on every change of the layout state. The sync engine never
   * mutates a `LayoutState` in place: each snapshot, and each command that
   * changes something, produces a new object. A memo with the default equality
   * is therefore correct here.
   */
  state: () => LayoutState | null
  metadata: TabMetadataStore
  isWorkerOnline?: (workerId: string) => boolean
  /** The name of a Worker, or an empty string while this client does not know it. */
  workerName?: (workerId: string) => string
  /**
   * The status each tab shows beside its title. Its own store rather than a
   * metadata field, because a status can arrive before its tab does; see
   * `createTabStatusStore`.
   */
  statuses: TabStatusStore
  /**
   * Terminals that exist on a WORKER but not in the Hub layout: the shells behind the
   * quake panels. They belong to a working DIRECTORY rather than to a tile, so
   * the projection has nothing to render them from.
   *
   * They are reachable through `getTerminalTab` and `detachedTerminalTabs`, and
   * NOTHING ELSE. `byKey`, `byWorkspace`, `byTile`, `all`, `mruOrder`, `get`
   * and `getById` all derive from `placedTabs`, which derives from the
   * projection -- so a detached terminal cannot reach the tab strip, the
   * sidebar tree, `app.switchToTabN`, a tab drag or an MRU promotion by
   * CONSTRUCTION, rather than because every one of those remembered to filter
   * it out.
   *
   * That asymmetry is the design, not an oversight. `getTerminalTab` is the
   * narrowed lookup the terminal data path uses -- the event router, the input
   * drain, the resize handler, the bell and notification helpers -- and every
   * one of them must resolve a quake terminal or the panel receives no bytes and
   * swallows every keystroke. `detachedTerminalTabs` is the same family as a
   * LIST, for the callers that must walk it: the hydrators, whose retry keeps
   * a quake terminal's status moving, and the quake panel. `get`/`getById`
   * are the PLACEMENT-shaped lookups that selection, tile drag and tile move
   * read, and a quake terminal must stay invisible to all of those. Do not "fix"
   * the inconsistency by widening one of THOSE.
   */
  detachedTerminals?: () => readonly DetachedTerminal[]

  /**
   * Whether a workspace accepts writes, for `findTabInWorkingDir`'s ranking.
   *
   * Injected rather than derived here, because archive state is workspace
   * policy and this projection holds none of it. Absent means "every workspace
   * is reachable", which is what a test that does not care should get.
   */
  isWorkspaceMutatable?: (workspaceId: string) => boolean

  /**
   * Optimistic local pending ack sequence for `(workerId, tabType, tabId)` so
   * `hasNotification` clears at 0 ms when the user views or dismisses a tab.
   */
  pendingAckSeq?: (workerId: string, tabType: TabType, tabId: string) => number
  /**
   * Optional `worker-meta` `SyncEngine` registry (defaults to shared
   * `workerMetaSync`) supplying fine-grained speculative title overlays.
   */
  metaSync?: WorkerMetaSyncRegistry
  /**
   * Optional agent activity store supplying each agent's live published
   * `AgentActivityState` so tabs can reflect active work without plumbing the
   * store through every tab surface.
   */
  agentActivity?: Pick<AgentActivityStore, 'publishedStateIfKnown'>
  /** Optional predicate reporting whether a `DELEGATED` tab is currently in Tier-1 fail-open. */
  isDelegatedFailOpen?: (tabId: string) => boolean
  /** Optional predicate reporting whether an agent tab currently has live pending control requests. */
  hasLiveControlRequests?: (tabId: string) => boolean
  /**
   * Optional Hub-confirmed layout state. When provided, an optimistic
   * `DELEGATED|MUTED -> NORMAL` transition keeps its confirmed suppression mode
   * for badge/auto-ack evaluation until Hub confirmation lands and clears prior
   * historical attention.
   */
  confirmedState?: () => LayoutState | null
}

/**
 * A worker-hosted terminal with no layout record. Placement fields are absent
 * because there is no placement: a tab in its working directory supplies the
 * workspace, and nothing supplies a tile.
 */
export interface DetachedTerminal {
  id: string
  workerId: string
  workspaceId: string
}

/**
 * The one empty result `placedTabs` hands out, so a run before the layout
 * bootstrap arrives returns the array Solid already retains rather than a fresh
 * equal one.
 */
const NO_PLACEMENTS: readonly RenderedTab[] = []
const EMPTY_PROMOTION_MAP: ReadonlyMap<string, TabAttentionMode> = new Map()

function samePromotionMap(a: ReadonlyMap<string, TabAttentionMode>, b: ReadonlyMap<string, TabAttentionMode>): boolean {
  if (a === b)
    return true
  if (a.size !== b.size)
    return false
  for (const [key, value] of a) {
    if (b.get(key) !== value)
      return false
  }
  return true
}

/**
 * Do two `placedTabs` results describe the same tabs in the same places?
 *
 * Every field a `Tab` derives from the projection is compared; anything else on
 * a `Tab` comes from `tabMetadata`, which consumers subscribe to separately.
 * Order is part of the comparison because the projection emits a stable order
 * and a genuine reorder must propagate.
 *
 * Through the shared element-wise comparator rather than a local field list: a
 * `RenderedTab` is exactly its projection-derived fields, so a hand-maintained
 * list of them was a restatement of the type that a NEW field would silently
 * fall out of -- compared nowhere, and so invisible to this guard. `shallowEqual`
 * checks key count first, so it tracks the type by construction.
 */
function samePlacements(a: readonly RenderedTab[], b: readonly RenderedTab[]): boolean {
  // `shallowEqualArraysDeep` short-circuits on `a === b` first, which is
  // reachable and the common case: `placedTabs` returns its previous array
  // outright when the projection's rows did not move.
  return shallowEqualArraysDeep(a, b)
}

export function createTabView(opts: CreateTabViewOpts) {
  /**
   * Last placement rendered for a tab, whether the projection resolved it or
   * this store held it in place.
   *
   * The `tileId` of a tab can refer to a node that this client does not have.
   * The Hub reads the nodes and the tabs of one `LayoutStateSnapshot` with
   * separate queries, and PostgreSQL at READ COMMITTED can show a commit to the
   * second query only. A split that commits in between then delivers the tab
   * without the node of its new tile, and the next snapshot repairs it. Until
   * then, this store renders the tab where it last resolved.
   *
   * Every successful resolve replaces the entry. Two events drop it: the tab
   * leaves the layout state, or the projection shows that it MOVED to a tile
   * this client can see (see `takeCandidate`, which stops a stale placement from
   * coming back a tick later). So this never accumulates — see `lastWalk` for
   * why the fast path cannot skip that sweep on a tick that needs it.
   *
   * Holds the whole `RenderedTab`. A HELD row is stored back here too, so the
   * next tick that still holds the tab reuses that exact object instead of
   * minting an equal one — `mapArray` keys by reference, so a fresh object would
   * remount the tab's row.
   *
   * A tile whose node this client has is deliberately NOT covered. The
   * projection dropped such a tab on purpose, for example because the tile is a
   * SPLIT now, and holding it would re-assert the tab on a tile it has left. The
   * `state.nodes[tileId] !== undefined` test below draws that line.
   */
  const lastResolved = new Map<string, RenderedTab>()

  /**
   * What the last walk saw: the projection rows it ran against, and the ids of
   * the hold-in-place CANDIDATES it found — alive tabs absent from
   * `renderedTabs` that `lastResolved` still remembers a placement for, whether
   * or not they ended up held.
   *
   * Carrying the ids rather than a count is what lets a tick whose rows did not
   * move re-check just those tabs instead of rescanning the account. Null before
   * the first walk and whenever the projection goes away.
   */
  let lastWalk: { rows: readonly RenderedTab[], candidates: readonly string[] } | null = null

  /**
   * Every tab that should render, tagged with its workspace: the projection's
   * own rows, plus any alive tab the projection could not resolve, held at its
   * last known placement.
   *
   * The `equals` is load-bearing, not an optimization. `state` notifies on
   * EVERY change of the layout state (it must — see `CreateTabViewOpts.state`), and a tile drag
   * or floating-window move enqueues one command per coalesced pointermove. Without
   * the structural comparison this memo would hand a fresh array to `assembled`
   * ~50 times a second during a drag; `mapArray` reuses each row's computation
   * by reference, so no `Tab` would be rebuilt, but its own output array is
   * fresh on every run, so `byWorkspace` would re-group and re-sort every tab in
   * the account and `byKey` / `byTile` would rebuild behind it — for geometry
   * the tabs do not participate in. The old tab store got this for free by being
   * a fine-grained store; a join has to say it.
   *
   * `prev` is the value Solid RETAINED, i.e. the array this memo last handed
   * out — when `equals` holds, Solid keeps the old value and discards the new
   * one. Returning `prev` on the fast paths is therefore exact, and there is no
   * second copy of "what we last returned" to keep in step.
   */
  const placedTabs = createMemo<readonly RenderedTab[]>((prev) => {
    // BOTH accessors are read before any early return, and that is load-bearing:
    // Solid re-collects a memo's dependencies on every run, so returning before
    // reading `state` would unsubscribe this memo from the layout state and it would
    // never run again.
    const proj = opts.projection()
    const state = opts.state()
    if (!proj || !state) {
      // Forget the last walk entirely: what this memo returns now is empty, so
      // the fast paths below may not hand back a candidate list from before the
      // gap.
      lastWalk = null
      return NO_PLACEMENTS
    }

    const rows = proj.renderedTabs
    // A tab can only BECOME a hold candidate on a tick where `renderedTabs`
    // changed — a brand-new tab has no `lastResolved` entry, and an existing tab
    // can only stop being rendered by leaving `renderedTabs`. So while the
    // projection hands back the same rows, the last walk's candidate list is
    // still the complete set, and the account-wide scan below has nothing left
    // to find: every `lastResolved` entry names a tab that is either in `rows`
    // or in that list.
    const reuse = lastWalk?.rows === rows
      ? lastWalk
      : null
    // Re-checking the candidates is still required on every tick, which is why
    // the gate is "no candidates" and not "nothing was held". A candidate whose
    // tile is currently KNOWN is not held, and it starts being held the moment
    // a snapshot no longer holds that tile's node — which need not touch
    // `renderedTabs` at all, because the tab had already been dropped from it.
    // The same tick is where a held tab picks up a `worker_id` / `position`
    // write, and where a tab that left the layout state is swept from
    // `lastResolved`.
    if (reuse && reuse.candidates.length === 0)
      return prev

    // Held rows are collected separately so the common case -- a walk that holds
    // nothing -- can hand back the projection's own array untouched instead of
    // copying it.
    const held: RenderedTab[] = []
    const candidates: string[] = []

    /** Decide whether one alive, unrendered tab is held, and with which row. */
    const takeCandidate = (rec: LayoutTab): void => {
      const previous = lastResolved.get(rec.tabId)
      if (!previous)
        return
      candidates.push(rec.tabId)
      const tileId = rec.tileId
      if (state.nodes[tileId] !== undefined) {
        if (tileId !== previous.tileId)
          lastResolved.delete(rec.tabId)
        return
      }
      // The tab stays in the workspace and on the tile where it last resolved.
      const fresh: RenderedTab = {
        ...renderedTabFrom(rec, previous.workspaceId),
        tileId: previous.tileId,
      }
      const row = shallowEqual(previous, fresh)
        ? previous
        : fresh
      lastResolved.set(rec.tabId, row)
      held.push(row)
    }

    if (reuse) {
      for (const tabId of reuse.candidates) {
        const rec = state.tabs[tabId]
        // The tab left the layout state. On a rescan the
        // sweep below catches this; here the candidate list is the only thing
        // that still names it.
        if (rec)
          takeCandidate(rec)
        else
          lastResolved.delete(tabId)
      }
    }
    else {
      const resolved = new Set<string>()
      for (const r of rows) {
        resolved.add(r.tabId)
        lastResolved.set(r.tabId, r)
      }
      for (const rec of Object.values(state.tabs)) {
        if (!resolved.has(rec.tabId))
          takeCandidate(rec)
      }
      // Forget tabs that the layout state no longer holds. Only the rescan
      // needs this: it is the one branch that can see a `lastResolved` entry the
      // loop above never visited, because the loop is driven by `state.tabs`.
      for (const tabId of lastResolved.keys()) {
        if (!state.tabs[tabId])
          lastResolved.delete(tabId)
      }
    }

    lastWalk = { rows, candidates }
    // Nothing held: hand back the projection's own array. It is `readonly` and
    // nothing here mutates it, and reusing it means a walk that found no hold
    // allocates nothing at all.
    return held.length === 0
      ? rows
      : [
          ...rows,
          ...held,
        ]
  }, NO_PLACEMENTS, { equals: samePlacements })

  /**
   * Every field of a tab variant, with each key REQUIRED in the object literal.
   *
   * `Record<keyof T, unknown>` makes each key mandatory, and `unknown` accepts the
   * `undefined` that an absent metadata field reads as. The intersection with `T`
   * keeps the real type of each value. Thus `satisfies Complete<AgentTab>` turns a
   * forgotten field into a compile error, instead of a UI affordance that silently
   * disappears, as the Steer action once did while the steering capability and
   * `rootAgentId` were missing here.
   *
   * The mapped form `{ [K in keyof T]-?: T[K] | undefined }` is impossible here:
   * TypeScript strips `undefined` from the property type when `-?` removes the
   * optional marker, so each key then rejects the `undefined` that `metadata.get`
   * returns for an unset field.
   */
  type Complete<T> = T & Record<keyof T, unknown>

  /** Assemble one `Tab` from its projected placement plus its metadata. */
  const metaSync = opts.metaSync ?? workerMetaSync
  const unconfirmedPromotions = createMemo<ReadonlyMap<string, TabAttentionMode>>(() => {
    const confirmed = opts.confirmedState?.()
    const speculative = opts.state()
    if (!confirmed || !speculative || confirmed === speculative)
      return EMPTY_PROMOTION_MAP
    let map: Map<string, TabAttentionMode> | undefined
    for (const [tabId, specTab] of Object.entries(speculative.tabs)) {
      if (effectiveTabAttentionMode(specTab) !== TabAttentionMode.NORMAL)
        continue
      const confTab = confirmed.tabs[tabId]
      if (!confTab)
        continue
      const confMode = effectiveTabAttentionMode(confTab)
      if (confMode === TabAttentionMode.DELEGATED || confMode === TabAttentionMode.MUTED) {
        map ??= new Map()
        map.set(tabId, confMode)
      }
    }
    return map ?? EMPTY_PROMOTION_MAP
  }, EMPTY_PROMOTION_MAP, { equals: samePromotionMap })

  function evaluateAttentionPolicy(
    tabId: string,
    tabType: TabType,
    nativeRootAgentId: string | undefined,
    parentAgentId: string | undefined,
    attentionMode: TabAttentionMode | undefined,
  ): TabAttentionSurfacePolicy {
    const mode = effectiveTabAttentionMode({ attentionMode })
    const policyMode = mode === TabAttentionMode.NORMAL
      ? (unconfirmedPromotions().get(tabId) ?? mode)
      : mode
    const isNativeSubagent = Boolean(nativeRootAgentId || parentAgentId)
    const isDelegatedAgent = !isNativeSubagent
      && policyMode === TabAttentionMode.DELEGATED
      && tabType === TabType.AGENT
    const hasLiveControlRequest = isDelegatedAgent
      && Boolean(opts.hasLiveControlRequests?.(tabId))
    const parentFailOpen = hasLiveControlRequest
      && Boolean(opts.isDelegatedFailOpen?.(tabId))
    return resolveTabAttentionPolicy({
      nativeRootAgentId,
      parentAgentId,
      attentionMode: policyMode,
      hasLiveControlRequest,
      parentFailOpen,
    })
  }

  function assemble(r: RenderedTab): Tab {
    const m = opts.metadata.get(r.tabId) ?? {}
    const pendingTitle = r.workerId
      ? (r.tabType === TabType.AGENT
          ? metaSync.pendingAgentTitle(r.workerId, r.tabId)
          : r.tabType === TabType.TERMINAL
            ? metaSync.pendingTerminalTitle(r.workerId, r.tabId)
            : undefined)
      : undefined
    const rawAttention = m.attentionEvent ?? undefined
    const policy = evaluateAttentionPolicy(
      r.tabId,
      r.tabType,
      r.nativeRootAgentId,
      m.parentAgentId,
      r.attentionMode,
    )
    const attentionEvent = rawAttention && allowsAttentionKind(policy, rawAttention.kind)
      ? rawAttention
      : undefined
    const attentionSeq = m.attentionSeq !== undefined && m.attentionSeq > 0n
      ? m.attentionSeq
      : undefined
    const ackSeq = m.ackSeq !== undefined && m.ackSeq > 0n
      ? m.ackSeq
      : undefined
    const attentionKind = m.attentionKind !== undefined && m.attentionKind !== ProtoTabAttentionKind.UNSPECIFIED
      ? m.attentionKind
      : undefined
    const attentionExitCode = m.attentionExitCode ?? undefined
    const attentionOccurredAtMs = m.attentionOccurredAtMs !== undefined && m.attentionOccurredAtMs > 0n
      ? m.attentionOccurredAtMs
      : undefined
    const attentionSnoozedUntilMs = m.attentionSnoozedUntilMs || undefined
    const attentionSnoozedByAgent = m.attentionSnoozedByAgent || undefined
    const pendingAck = r.workerId
      ? (opts.pendingAckSeq?.(r.workerId, r.tabType, r.tabId) ?? 0)
      : 0
    const hasUnackedSyncedAttention = attentionSeq !== undefined
      && attentionKind !== undefined
      && Number(attentionSeq) > Math.max(Number(ackSeq ?? 0n), pendingAck)
    // A non-blocking question can leave a live control request open after the
    // turn completes (overwriting attentionKind from INPUT to COMPLETED), so
    // active Tier-1 fail-open surfaces while unacked (or before attentionSeq
    // arrives) and clears once the user views and acks attentionSeq.
    const hasUnackedFailOpen = policy.isFailOpenActive
      && (attentionSeq === undefined || hasUnackedSyncedAttention)
    const hasNotification = hasUnackedFailOpen
      || (hasUnackedSyncedAttention && allowsAttentionKind(policy, attentionKind))
      || attentionEvent !== undefined
    const base = {
      id: r.tabId,
      workspaceId: r.workspaceId,
      tileId: r.tileId,
      position: r.position,
      pinned: r.pinned,
      createdRev: r.createdRev,
      workerId: r.workerId || undefined,
      parentTabId: r.parentTabId,
      nativeRootAgentId: r.nativeRootAgentId,
      attentionMode: r.attentionMode,
      title: pendingTitle ?? m.title,
      cachedTitle: opts.metadata.getCachedTitle(r.tabId),
      hasNotification,
      attentionEvent,
      attentionSeq,
      ackSeq,
      attentionKind,
      attentionExitCode,
      attentionOccurredAtMs,
      attentionSnoozedUntilMs,
      attentionSnoozedByAgent,
      workingDir: m.workingDir,
      createdAt: m.createdAt,
      gitToplevel: m.checkoutRoot ?? m.gitToplevel,
      tabStatus: opts.statuses.get(r.tabId),
    }
    switch (r.tabType) {
      case TabType.AGENT: {
        // Hide unavailable actions without changing the level a resume can omit.
        const offline = opts.isWorkerOnline?.(r.workerId) === false
        return {
          ...base,
          type: TabType.AGENT,
          agentProvider: m.agentProvider,
          agentStatus: offline && m.agentStatus === AgentStatus.ACTIVE ? AgentStatus.INACTIVE : m.agentStatus,
          agentActivityState: opts.agentActivity?.publishedStateIfKnown(r.tabId),
          agentSessionId: m.agentSessionId,
          resumeHandle: m.resumeHandle,
          scratchId: m.scratchId,
          automationRunStartedAt: m.automationRunStartedAt,
          additionalDirs: m.additionalDirs,
          optionValues: m.optionValues,
          optionGroups: m.optionGroups,
          permissionPresets: m.permissionPresets,
          startupError: m.startupError,
          startupMessage: m.startupMessage,
          startupPrompt: offline ? null : m.startupPrompt,
          parentAgentId: m.parentAgentId,
          acceptsMessages: m.acceptsMessages,
          acceptsInterrupt: m.acceptsInterrupt,
          supportsFork: m.supportsFork,
          supportsAgentRestart: m.supportsAgentRestart,
          supportsSideQuestion: m.supportsSideQuestion,
          replacesAgentId: m.replacesAgentId,
          replacedByAgentId: m.replacedByAgentId,
          attemptNumber: m.attemptNumber,
          failedTurnSeq: m.failedTurnSeq,
          failedTurnSummary: m.failedTurnSummary,
          todoInProgress: m.todoInProgress,
          todoCurrent: m.todoCurrent,
          roleId: m.roleId,
          withoutWorkspaceMemory: m.withoutWorkspaceMemory,
          quietTurnEnd: m.quietTurnEnd,
          queuedInputDispatch: m.queuedInputDispatch,
          rootAgentId: m.rootAgentId,
          readSeq: m.readSeq,
          readAtMs: m.readAtMs,
        } satisfies Complete<AgentTab>
      }
      case TabType.TERMINAL:
        return {
          ...base,
          type: TabType.TERMINAL,
          status: m.terminalStatus,
          shellStartDir: m.shellStartDir,
          scratchId: m.scratchId,
          automationRunStartedAt: m.automationRunStartedAt,
          shell: m.shell,
          screen: m.screen,
          cols: m.cols,
          rows: m.rows,
          contentReady: m.contentReady,
          startupError: m.startupError,
          startupMessage: m.startupMessage,
          ptyTitle: pendingTitle !== undefined
            ? ''
            : m.ptyTitle,
          progressState: m.progressState,
          progressPercent: m.progressPercent,
        } satisfies Complete<TerminalTab>
      case TabType.IMAGE:
        return {
          ...base,
          type: TabType.IMAGE,
          imageAgentId: m.imageAgentId,
          imageSeq: m.imageSeq,
          imageIndex: m.imageIndex,
          workingDir: undefined,
          gitToplevel: undefined,
        } satisfies Complete<ImageTab>
      case TabType.ARTIFACT: {
        const activeWorkspace = opts.isWorkspaceMutatable?.(r.workspaceId) !== false
        const syncedArtifactViewMode = decodeArtifactViewMode(r.artifactViewMode)
        return {
          ...base,
          type: TabType.ARTIFACT,
          artifactAddress: m.artifactAddress,
          artifactOriginAgentId: m.artifactOriginAgentId,
          artifactRevisionOrdinal: m.artifactRevisionOrdinal,
          artifactViewMode: activeWorkspace
            ? syncedArtifactViewMode
            : (m.artifactViewMode ?? syncedArtifactViewMode),
          workingDir: undefined,
          gitToplevel: undefined,
        } satisfies Complete<ArtifactTab>
      }
      case TabType.ARTIFACT_GROUP:
        return {
          ...base,
          type: TabType.ARTIFACT_GROUP,
          artifactGroupAddress: m.artifactGroupAddress,
          artifactOriginAgentId: m.artifactOriginAgentId,
          workingDir: undefined,
          gitToplevel: undefined,
        } satisfies Complete<ArtifactGroupTab>
      case TabType.ARTIFACTS:
        return {
          ...base,
          type: TabType.ARTIFACTS,
          gitToplevel: undefined,
        } satisfies Complete<ArtifactsTab>
      case TabType.USAGE:
        return {
          ...base,
          type: TabType.USAGE,
          gitToplevel: undefined,
        } satisfies Complete<UsageTab>
      case TabType.SIDE_CHATS:
        return {
          ...base,
          type: TabType.SIDE_CHATS,
          gitToplevel: undefined,
        } satisfies Complete<SideChatsTab>
      case TabType.MEMORY:
      case TabType.OVERVIEW:
      case TabType.SEARCH:
        return { ...base, type: r.tabType, workingDir: undefined, gitToplevel: undefined }
      case TabType.AUTOMATION:
        return { ...base, type: r.tabType, automationId: m.automationId, workingDir: undefined, gitToplevel: undefined }
      case TabType.PREVIOUS_ATTEMPT:
        return { ...base, type: r.tabType, attemptAgentId: m.attemptAgentId, workingDir: undefined, gitToplevel: undefined }
      case TabType.FILE: {
        const activeWorkspace = opts.isWorkspaceMutatable?.(r.workspaceId) !== false
        const syncedDisplayMode = decodeDisplayMode(r.displayMode)
        const syncedFileViewMode = decodeFileViewMode(r.fileViewMode)
        const syncedFileDiffBase = decodeFileDiffBase(r.fileDiffBase)
        return {
          ...base,
          type: TabType.FILE,
          filePath: m.filePath,
          // Active workspaces read presentation directly from Hub layout state
          // without a local override shadow; archived workspaces fall back to
          // local metadata overrides so read-only inspection keeps working.
          displayMode: activeWorkspace
            ? syncedDisplayMode
            : (m.displayMode ?? syncedDisplayMode),
          fileViewMode: activeWorkspace
            ? syncedFileViewMode
            : (m.fileViewMode ?? syncedFileViewMode),
          fileDiffBase: activeWorkspace
            ? syncedFileDiffBase
            : (m.fileDiffBase ?? syncedFileDiffBase),
          initialFileViewMode: syncedFileViewMode,
          initialFileDiffBase: syncedFileDiffBase,
          fileOpenSource: m.fileOpenSource,
          fileBaseRef: m.fileBaseRef,
        } satisfies Complete<FileTab>
      }
      case TabType.BROWSER:
        return {
          ...base,
          type: TabType.BROWSER,
          url: m.browserUrl,
          title: m.browserTitle,
          ownerTabId: m.browserOwnerTabId,
          boundAgentId: m.browserBoundAgentId,
          networkWorkerId: m.browserNetworkWorkerId,
          profileId: m.browserProfileId,
          offline: m.browserOffline === true,
        } satisfies Complete<BrowserTab>
      case TabType.COMPUTER: {
        // The Worker makes the title. This one shows until its first event, and for a
        // Worker that was offline since this client knows the tab.
        const workerName = base.title || base.cachedTitle
          ? ''
          : opts.workerName?.(r.workerId)
        return {
          ...base,
          type: TabType.COMPUTER,
          cachedTitle: workerName ? `${workerName} · Computer` : base.cachedTitle,
          mode: m.computerMode,
          displayId: m.computerDisplayId,
          ownerTabId: m.computerOwnerTabId,
          boundAgentId: m.computerBoundAgentId,
        } satisfies Complete<ComputerTab>
      }
      case TabType.UNSPECIFIED:
        // Unreachable through a valid record: `tabcreation.Validate` on the Hub
        // refuses a tab whose type is UNSPECIFIED, and the Hub's CHECK stores
        // no 0. A kind that this
        // build does not know reaches `assertNever` below. Neither one renders
        // as a tab of some other kind.
        throw new Error(`tab ${r.tabId} has no tab type`)
      default:
        return assertNever(r.tabType)
    }
  }

  /**
   * One computation per placed tab.
   *
   * `assemble` reads `metadata.get(tabId)` plus ~20 tracked fields, so running
   * it for every tab in the account inside ONE computation made a single
   * `metadata.patch` anywhere — an agent status flip, a git-status refresh, an
   * MRU touch — re-assemble and re-compare every live tab in every workspace
   * (measured 0.247ms at 100 tabs, 0.750ms at 300). Scoped per tab, a patch
   * re-runs exactly one of these.
   *
   * `mapArray` keys by item REFERENCE, which is exactly right here because
   * `projectLayout()`'s `ProjectionCache` keeps a `RenderedTab` reference stable for as
   * long as the placement is: an untouched tab's computation survives, and a tab
   * whose placement moved gets a fresh one, which is the only case where its
   * `Tab` genuinely differs. `mapArray` also runs each mapping under its own
   * root and disposes it when the item leaves, which retires the hand-rolled
   * cache-plus-eviction this used to carry. A HELD tab keeps its reference for
   * the same reason — see `lastResolved`, which is where that half is paid for.
   *
   * `equals: shallowEqual` is what keeps a tab's object identity across
   * recomputes. `Tab` is a flat record, and its two non-scalar fields are meant
   * to be compared by reference: `screen` is a `Uint8Array` the terminal writer
   * REPLACES rather than mutates, and `optionGroups` is rebuilt per patch.
   * The consumers iterate with `<For>`, which keys by item IDENTITY, so without
   * it the tab strip and the sidebar tree tear down and re-create every row on
   * any recompute — DOM churn on every keystroke that touches metadata, and a
   * detached element under anything holding a reference (a drag in progress, a
   * `boundingBox()` call, a focused input).
   *
   * Scoping the remaining group-and-sort per workspace would be a further step,
   * and is deliberately NOT taken: what it saves is O(tabs) pointer work (tens
   * of microseconds), it does nothing for the single-workspace user whose active
   * workspace holds every tab, and it costs a second keyed map plus a
   * per-workspace memo registry. It composes on top if a profile ever asks.
   */
  const assembled = createMemo(mapArray(
    placedTabs,
    r => createMemo(() => assemble(r), undefined, { equals: shallowEqual }),
  ))

  /**
   * All tabs, grouped by workspace. One memo feeds every workspace's view, so
   * the grouping runs once per tick no matter how many workspaces are on screen.
   */
  const byWorkspace = createMemo<Map<string, Tab[]>>(() => {
    // Deliberately does NOT read `opts.state()`: that notifies on every tick,
    // which would defeat `placedTabs`' equality guard. `placedTabs` is already
    // empty when there is no state.
    const grouped = new Map<string, Tab[]>()
    for (const read of assembled()) {
      const tab = read()
      const list = grouped.get(tab.workspaceId)
      if (list)
        list.push(tab)
      else
        grouped.set(tab.workspaceId, [tab])
    }
    // Pinned tabs first, then `position`, then `id`. `cmpStr` (bytewise), NOT
    // `localeCompare`: both string keys are ordered by code point everywhere else
    // in the system, and Intl collation disagrees.
    //
    //   - `position` is a LexoRank over `a`-`z`. Under a Lithuanian or Latvian
    //     collation `localeCompare` sorts `y` before `j`..`x`, so a rank
    //     containing `y` renders left of its own predecessors.
    //   - `id` is a MIXED-CASE nanoid, and case-insensitive collation reorders
    //     it in EVERY locale: `'Zx7QpLm'.localeCompare('ax7QpLm')` is 1 while
    //     `'Zx7QpLm' < 'ax7QpLm'` is true.
    //
    // `sortTabsDeterministically` in `reducer.ts` and the `ORDER BY` of the Hub's
    // tab queries compare the same keys for the tabs of one tile. A different
    // order here would show an order that a tab migration does not keep.
    for (const list of grouped.values()) {
      list.sort((a, b) =>
        comparePinnedFirst(a, b)
        || cmpStr(a.position ?? '', b.position ?? '')
        || cmpStr(a.id, b.id),
      )
    }
    return grouped
  })

  const byKey = createMemo<Map<string, Tab>>(() => {
    const m = new Map<string, Tab>()
    for (const list of byWorkspace().values()) {
      for (const t of list)
        m.set(tabKey(t), t)
    }
    return m
  })

  /**
   * The detached terminals, assembled and keyed by id.
   *
   * Built through the SAME `assemble` the placed rows use, with an empty tile
   * and position, so a field added to `TerminalTab` cannot be served two
   * different ways -- the `satisfies Complete<TerminalTab>` guard in the
   * TERMINAL branch covers both kinds at once.
   *
   * Also through the SAME `mapArray` + per-item `createMemo` + `equals:
   * shallowEqual` shape as `assembled`, and for the reasons that memo's own
   * note gives. One computation over the whole family would re-assemble every
   * quake terminal whenever any ONE of them took a metadata patch -- an OSC title,
   * an OSC 9;4 progress frame, a status change -- and it would hand out a fresh
   * `TerminalTab` on each run, which falsifies for a quake terminal the identity
   * stability `TerminalView` relies on to stop propagating.
   */
  const detachedAssembled = createMemo(mapArray(
    () => opts.detachedTerminals?.() ?? [],
    ref => createMemo(
      () => assemble({
        workspaceId: ref.workspaceId,
        tabType: TabType.TERMINAL,
        tabId: ref.id,
        workerId: ref.workerId,
        tileId: '',
        position: '',
        pinned: false,
        createdRev: 0n,
        parentRev: 0n,
        attentionMode: TabAttentionMode.NORMAL,
      }),
      undefined,
      { equals: shallowEqual },
    ),
  ))

  const detachedById = createMemo<Map<string, TerminalTab>>(() => {
    const m = new Map<string, TerminalTab>()
    for (const tabMemo of detachedAssembled()) {
      const tab = tabMemo()
      if (tab.type === TabType.TERMINAL)
        m.set(tab.id, tab)
    }
    return m
  })

  /**
   * The detached terminals as a LIST, memoized so the consumers that sweep them
   * do not each rebuild it by mapping ids back through `getTerminalTab`.
   */
  const detachedList = createMemo<TerminalTab[]>(() => [
    ...detachedById().values(),
  ])

  // Keep one array for each current pair of placements and ordered keys.
  // The selection store uses its identity to share the MRU scan.
  const ordered = new WeakMap<Tab[], { keys: readonly string[], rows: Tab[] }>()
  const byTile = createMemo<Map<string, Tab[]>>(() => {
    const m = new Map<string, Tab[]>()
    for (const list of byWorkspace().values()) {
      for (const t of list) {
        if (!t.tileId)
          continue
        const arr = m.get(t.tileId)
        if (arr)
          arr.push(t)
        else
          m.set(t.tileId, [t])
      }
    }
    return m
  })

  return {
    /** Account that owns the current canonical projection. */
    ownerUserId: () => opts.state()?.userId,
    /** Tabs for one workspace: pinned tabs first, then by position. Empty for an unknown id. */
    forWorkspace(workspaceId: string): Tab[] {
      return byWorkspace().get(workspaceId) ?? []
    },
    /** Resolve the workspace tree's keys against the current metadata. */
    forTile(tileId: string): Tab[] {
      const tabs = byTile().get(tileId)
      const first = tabs?.[0]
      if (!tabs || !first)
        return []
      const keys = opts.orderedKeys?.(first.workspaceId, tileId)
      if (!keys)
        return tabs
      const previous = ordered.get(tabs)
      if (previous?.keys === keys)
        return previous.rows
      const current = byKey()
      const rows = keys.map(key => current.get(key)!)
      ordered.set(tabs, { keys, rows })
      return rows
    },
    get(key: string): Tab | undefined {
      return byKey().get(key)
    },
    getById(type: TabType, id: string): Tab | undefined {
      return byKey().get(tabKey({ type, id }))
    },
    /**
     * Narrowed lookups. Callers that only make sense for one tab kind — agent
     * status handlers, terminal screen writers — get the narrow type instead of
     * casting at each site.
     */
    getAgentTab(id: string): AgentTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.AGENT, id }))
      return t && t.type === TabType.AGENT
        ? t
        : undefined
    },
    /**
     * A terminal by id, placed or detached. See `detachedTerminals` for why
     * this lookup resolves a quake terminal and the placement-shaped ones do not.
     */
    getTerminalTab(id: string): TerminalTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.TERMINAL, id }))
      if (t && t.type === TabType.TERMINAL)
        return t
      return detachedById().get(id)
    },
    /**
     * Every quake terminal, assembled. See `detachedTerminals` for why this
     * family is reachable here and not through the placement-shaped lookups.
     */
    detachedTerminalTabs(): TerminalTab[] {
      return detachedList()
    },
    getFileTab(id: string): FileTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.FILE, id }))
      return t && t.type === TabType.FILE
        ? t
        : undefined
    },
    getImageTab(id: string): ImageTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.IMAGE, id }))
      return t && t.type === TabType.IMAGE
        ? t
        : undefined
    },
    getArtifactTab(id: string): ArtifactTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.ARTIFACT, id }))
      return t?.type === TabType.ARTIFACT
        ? t
        : undefined
    },
    getArtifactGroupTab(id: string): ArtifactGroupTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.ARTIFACT_GROUP, id }))
      return t?.type === TabType.ARTIFACT_GROUP
        ? t
        : undefined
    },
    getArtifactsTab(id: string): ArtifactsTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.ARTIFACTS, id }))
      return t?.type === TabType.ARTIFACTS
        ? t
        : undefined
    },
    getUsageTab(id: string): UsageTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.USAGE, id }))
      return t?.type === TabType.USAGE
        ? t
        : undefined
    },
    getSideChatsTab(id: string): SideChatsTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.SIDE_CHATS, id }))
      return t?.type === TabType.SIDE_CHATS
        ? t
        : undefined
    },
    getBrowserTab(id: string): BrowserTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.BROWSER, id }))
      return t && t.type === TabType.BROWSER
        ? t
        : undefined
    },
    getComputerTab(id: string): ComputerTab | undefined {
      const t = byKey().get(tabKey({ type: TabType.COMPUTER, id }))
      return t && t.type === TabType.COMPUTER
        ? t
        : undefined
    },
    /** Every tab across every workspace — for worker-scoped sweeps. */
    all(): Tab[] {
      return [
        ...byKey().values(),
      ]
    },
    /**
     * One PLACED tab that works in (workerId, workingDir), most recently
     * activated first, or undefined when none does.
     *
     * The quake store's whole view of the tab set. A quake terminal belongs to
     * a directory rather than to a tab, so three questions it must answer -- in
     * which workspace is a cold open refused, on which row does a background
     * shell's badge go, and does this directory still have any reason to hold a
     * shell -- all reduce to "name a tab that works here".
     *
     * A REACHABLE tab first, then MRU order: the badge needs ONE row and the
     * user should find it on the tab they last worked in, but only among the
     * tabs they can actually open. Ties fall back to the order of
     * `byKey`: one workspace after another, and inside each one pinned tabs first,
     * then by position. An archived tab still wins when it is
     * the only one -- see the ranking below for why that is the point.
     *
     * Derives from `placedTabs` like every other lookup on this side, so a
     * quake terminal can never be ITSELF the reference that keeps it
     * alive: the detached family is deliberately unreachable from here (see
     * `detachedTerminals`).
     */
    findTabInWorkingDir(workerId: string, workingDir: string): Tab | undefined {
      if (!workerId || !workingDir)
        return undefined
      const reachable = (tab: Tab): boolean =>
        opts.isWorkspaceMutatable === undefined || opts.isWorkspaceMutatable(tab.workspaceId)
      let best: Tab | undefined
      let bestReachable = false
      for (const tab of byKey().values()) {
        if (tab.workerId !== workerId || tab.workingDir !== workingDir)
          continue
        const tabReachable = reachable(tab)
        // Reachability outranks MRU, and MRU breaks the tie within each half.
        //
        // A PREFERENCE rather than a filter, which is why the archived tab
        // still wins when it is the only one: the cold open must resolve it so
        // the refusal happens in the workspace the user is actually in.
        //
        // Ranking by MRU alone put the badge of a background shell on a row
        // inside a collapsed archived section, and refused a cold open that a
        // live tab in the same directory allows. Both need a tab the user can
        // REACH, not merely the most recent one -- and archiving a workspace
        // rooted at a checkout makes its tab the MRU winner immediately.
        if (best === undefined || (tabReachable && !bestReachable)
          || (tabReachable === bestReachable && (opts.metadata.getMru(tab.id) ?? 0) > (opts.metadata.getMru(best.id) ?? 0))) {
          best = tab
          bestReachable = tabReachable
        }
      }
      return best
    },
    /** Most-recently-used first, within one workspace. */
    mruOrder(workspaceId: string): Tab[] {
      opts.metadata.mruVersion()
      return [
        ...this.forWorkspace(workspaceId),
      ].sort((a, b) => (opts.metadata.getMru(b.id) ?? 0) - (opts.metadata.getMru(a.id) ?? 0))
    },
    /** Monotonic MRU activation counter for `tabId`, or undefined when untouched. */
    getMru(tabId: string): number | undefined {
      return opts.metadata.getMru(tabId)
    },
    /** Reactive MRU version counter subscribed to only by recency-ordered views. */
    mruVersion(): number {
      return opts.metadata.mruVersion()
    },
    /** Effective surface attention policy for `tab`, reusing this view's fail-open and control-request predicates. */
    attentionPolicyFor(tab: Tab): TabAttentionSurfacePolicy {
      return evaluateAttentionPolicy(
        tab.id,
        tab.type,
        tab.nativeRootAgentId,
        tab.type === TabType.AGENT
          ? tab.parentAgentId
          : undefined,
        tab.attentionMode,
      )
    },
  }
}

export type TabView = ReturnType<typeof createTabView>
