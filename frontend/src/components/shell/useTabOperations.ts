import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { FileOpenObserver } from './ChildTabDialogs'
import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabBusyProbe, TabBusyReason } from './tabBusyProbe'
import type { TabContext } from './tabContext'
import type { useAgentOperations } from './useAgentOperations'
import type { PayloadTabCreation, TabCreationCoordinator } from './useTabCreation'
import type { useTerminalOperations } from './useTerminalOperations'
import type { LastTabCloseChoice, LastTabConfirmState } from '~/components/shell/LastTabCloseDialog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { InspectLastTabCloseResponse, TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { TabRecord, UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { CrdtOp } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { CloseTabResponse } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { OpBuilderCtx } from '~/lib/crdt/bridge'
import type { TabCloseTopology } from '~/lib/crdt/tabHierarchy'
import type { FileNavigationRequest, FileNavigationTarget } from '~/lib/linkFragments'
import type { createChatStore } from '~/stores/chat.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { ArtifactViewMode, FileOpenSource, FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create, toJsonString } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createSignal } from 'solid-js'
import { userCRDTClient, workerClient } from '~/api/clients'
import { isWorkerUnreachable } from '~/api/workerErrors'
import { workerAgent, workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { summarizeWorktreeCloses, warnWorktreeUnreachable, worktreeRemovalToast } from '~/components/shell/closeResultToast'
import { closeTabOnWorker } from '~/components/shell/closeTabOnWorker'
import { getTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedPushOutcome, ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { HLCSchema, UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { BatchRejectionReason, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { hlcIsZero } from '~/lib/crdt/hlc'
import { newBatch, setTabParent, tombstoneTab } from '~/lib/crdt/ops'
import { isPlacedTile } from '~/lib/crdt/project'
import { directOrdinaryChildren, guardedTabCloseBatch, ordinaryTabRecord, planTabClose, tabWorkspaces } from '~/lib/crdt/tabHierarchy'
import { formatErrorMessage } from '~/lib/errors'
import { cleanPath, detectFlavor, isAbsolute } from '~/lib/paths'
import { artifactTabPayload, fileTabPayload, imageTabPayload } from '~/lib/tabPayload'
import { MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { agentDescendants, descendantAgentTabs, isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isPayloadBackedTabType } from '~/stores/tab.types'
import { emitRemoveTab, hasLiveTabRecord, removeArtifactTabConfirmed } from '~/stores/tabOps'
import { encodeFileViewMode } from '~/stores/tabPresentation'
import { closeCheckoutKey } from './CloseTabTreeDialog'
import { readFileCheckoutRoot } from './fileTabCheckout'
import { focusTile, removeEmptyFloatingWindow } from './tileLifecycle'
import { rejectionLabel } from './useOpsSubmitter'
import { isDefinitiveTabCreationError } from './useTabCreation'

export interface StructuralClosePlan {
  target: { case: 'nodeId' | 'floatingWindowId', value: string }
  ops: CrdtOp[]
  onCommitted?: (() => void) | undefined
}

export interface StructuralClose {
  workspaceId: string
  build: (context: OpBuilderCtx, state: UserCrdtState) => StructuralClosePlan | undefined
  onMove?: (() => void) | undefined
}

export interface WorktreeTabReview {
  topology: TabCloseTopology
  tabs: Tab[]
  directTabIds: readonly string[]
}

/** A member on a tile that no live node chain places in an existing workspace. No review and no Worker teardown can reach it. */
const unplacedGroupMemberMessage = 'One tab in this group has no workspace, so it cannot be reviewed. Nothing was closed.'
const unplacedCheckoutTabMessage = 'One tab in this checkout has no workspace, so its tabs cannot be reviewed or closed.'

function closeCheckoutFingerprint(row: CloseCheckout): string {
  const { review } = row
  const checkout = toJsonString(TabCloseCheckoutReviewSchema, {
    ...review,
    removalSelectionId: '',
    reviewedPush: undefined,
    reviewedPushUnavailableReason: '',
    tabs: [...review.tabs].sort((a, b) => a.tabId.localeCompare(b.tabId)),
  })
  return JSON.stringify([row.workerId, checkout])
}

function sameCheckoutReview(previous: CloseTabTreeReview, next: CloseTabTreeReview): boolean {
  const fingerprint = (review: CloseTabTreeReview) => JSON.stringify([
    review.checkouts.map(closeCheckoutFingerprint).sort(),
    [...review.hints].sort(),
    review.busy.map(tab => JSON.stringify([tab.tab.id, tab.reason])).sort(),
  ])
  return fingerprint(previous) === fingerprint(next)
}

function closeTopologyFingerprint(topology: TabCloseTopology): string {
  return JSON.stringify([
    topology.native.map(tab => [tab.tabId, tab.tileId?.value, tab.workerId?.value]).sort(),
    topology.plans.map(plan => toJsonString(TabClosePlanSchema, {
      ...plan,
      descendants: [...plan.descendants].sort((a, b) => (a.tab?.tabId ?? '').localeCompare(b.tab?.tabId ?? '')),
    })).sort(),
  ])
}

interface UseTabOperationsOpts {
  creation: TabCreationCoordinator
  view: TabView
  metadata: TabMetadataStore
  selection: TabSelectionStore
  chatStore: ReturnType<typeof createChatStore>
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore>
  agentOps: ReturnType<typeof useAgentOperations>
  termOps: ReturnType<typeof useTerminalOperations>
  activeTab: () => Tab | undefined
  getCurrentTabContext: () => TabContext
  focusEditor: () => void
  getScrollState: () => SavedViewportScroll | undefined
  /**
   * Active workspace for layout reads and the destination captured by creation.
   */
  getActiveWorkspaceId: () => string | undefined
  /**
   * The hub's last-known liveness for a worker: `false` only when the worker
   * list positively reports it offline, `undefined` when the list has not
   * mentioned the id.
   *
   * Feeds [isWorkerUnreachable]'s transport arm, which decides whether to skip
   * the uncommitted-work dialog and retire a tab. That is a destructive
   * decision, so an unknown reading must NOT count as offline -- see the note
   * on that function.
   */
  /**
   * Tri-state liveness for the DESTRUCTIVE close path: `false` only when the
   * worker list positively reports the worker offline, `undefined` when it has
   * not mentioned it. Named for the state, not as an `is*` predicate, because the
   * sidebar carries a same-shaped but fail-OPEN `isWorkerKnownOnline` and the two
   * are structurally assignable -- so the names are what keep a fail-open boolean
   * from reaching the path that retires a tab.
   */
  workerOnlineState: (workerId: string) => boolean | undefined
  /** Answers "would closing this tab interrupt running work". */
  busyProbe: Pick<TabBusyProbe, 'probe' | 'checkMany'>
}

export function useTabOperations(opts: UseTabOperationsOpts) {
  const {
    view,
    selection,
    chatStore,
    layoutStore,
    floatingWindowStore,
    agentOps,
    termOps,
    activeTab,
    getCurrentTabContext,
    focusEditor,
    getScrollState,
    getActiveWorkspaceId,
  } = opts

  const [closingTabKeys, setClosingTabKeys] = createSignal<Set<string>>(new Set())

  const lastTabConfirmDialog = createUpdatableDialogState<LastTabConfirmState>()
  // Keyed <Show>, unlike lastTabConfirm: this payload is never patched in place.
  const busyTabConfirmDialog = createDialogState<BusyTabConfirmState>()

  /**
   * "A tab rename is open", per tile.
   *
   * A MAP, not one accessor. Every tile renders its own `TabBar`, and each one
   * registers on mount, so a single ref answered for whichever tile mounted
   * LAST -- and a rename in any other tile then read as "not editing", which is
   * the state every guard below is trying to detect.
   *
   * A REGISTRATION HANDS BACK ITS OWN DEREGISTER, and that deregister removes
   * the entry only while it is still the installed one. Deleting by tile id
   * alone is correct today only because Solid disposes the outgoing computation
   * before it runs the replacement -- an ordering guarantee stated in neither
   * file. A registration that outlived its deregister would drop the LIVE
   * accessor and leave every automatic focus unguarded, which is the exact state
   * the map exists to detect.
   */
  const tabEditingByTile = new Map<string, () => boolean>()

  /** Whether a tab rename is open in ANY tile. */
  const isTabEditing = (): boolean => {
    for (const isEditing of tabEditingByTile.values()) {
      if (isEditing())
        return true
    }
    return false
  }

  const addClosingTabKey = (key: string) =>
    setClosingTabKeys(prev => new Set([...prev, key]))
  const removeClosingTabKey = (key: string) =>
    setClosingTabKeys((prev) => {
      const next = new Set(prev)
      next.delete(key)
      return next
    })

  const handleTabSelect = (tab: Tab) => {
    // Read scroll state before any store updates so the DOM measurement
    // happens while the previous tab is still visible. "Active agent"
    // is now derived: if the previously-active tab was an AGENT, use
    // its id.
    const prevTab = activeTab()
    const prevAgentId = prevTab?.type === TabType.AGENT
      ? prevTab.id
      : null
    const scrollState = prevAgentId
      ? getScrollState()
      : undefined

    // Batch the scroll-save and tab-switch store updates so that
    // SolidJS defers effects until both are applied.  Without this,
    // the savedViewportScroll effect fires while the old tab is still
    // visible, schedules a rAF that clears the saved state, and by the
    // time the user switches back the saved state is gone.
    batch(() => {
      if (prevAgentId) {
        // The previous tab is still visible here, so getScrollState() returning
        // undefined means there is genuinely nothing to restore (the list ref is
        // gone or the pane has zero height). An all-hidden window scrolled away
        // from the bottom returns a raw-scrollTop fallback instead, which we save.
        // Clear any stale save from a prior visit rather than leaving it to
        // restore the wrong position -- viewportScroll.set only writes, never clears.
        if (scrollState !== undefined)
          chatStore.viewportScroll.set(prevAgentId, scrollState)
        else
          chatStore.viewportScroll.clear(prevAgentId)
      }
      selection.setActive(tab)
      // Focus follows the selection, and must: `AppShell.activeTab` reads
      // `activeTabForTile(focusedTileId())`, so selecting a tab WITHOUT
      // focusing its tile leaves the editor pane, `getCurrentTabContext`, the
      // git-status gate and every tab shortcut operating on a different tab
      // than the one the user just clicked — while that tab renders as active
      // in its own strip. The sidebar's cross-workspace click is the sharpest
      // case: it selects a tab in a workspace that is not on screen yet, where
      // nothing else would ever set focus.
      //
      // The workspace is passed explicitly because the tile may belong to a
      // workspace the user is not looking at yet.
      if (tab.tileId)
        focusTile(layoutStore, floatingWindowStore, tab.tileId, tab.workspaceId)
    })

    // When switching tabs within the same tile, the previous agent becomes
    // hidden immediately. Trim it now instead of waiting for future messages
    // or for the visible ChatView's bottom-sticky path to run.
    if (
      prevAgentId
      && prevTab?.type === TabType.AGENT
      && prevTab.id !== tab.id
      && prevTab.tileId
      && prevTab.tileId === tab.tileId
      && chatStore.getMessages(prevAgentId).length > MAX_BACKGROUND_CHAT_MESSAGES
    ) {
      chatStore.trimOldestEnd(prevAgentId, MAX_BACKGROUND_CHAT_MESSAGES)
    }

    if (tab.type === TabType.AGENT) {
      requestAnimationFrame(() => {
        if (isTabEditing())
          return
        focusEditor()
      })
    }
    else if (tab.type === TabType.TERMINAL) {
      requestAnimationFrame(() => {
        if (isTabEditing())
          return
        const instance = getTerminalInstance(tab.id)
        instance?.terminal.focus()
      })
    }
  }

  const askLastTabConfirmation = (
    workerId: string,
    tabType: TabType,
    tabId: string,
    status: InspectLastTabCloseResponse,
    busyReason: TabBusyReason | null,
  ): Promise<LastTabCloseChoice> => {
    return new Promise((resolve) => {
      lastTabConfirmDialog.open({
        ...status,
        workerId,
        tabId,
        tabType,
        busyReason,
        resolve,
      })
    })
  }

  const askBusyTabConfirmation = (tab: Tab, reason: TabBusyReason): Promise<boolean> => {
    return new Promise((resolve) => {
      busyTabConfirmDialog.open({
        tabTitle: tabDisplayLabel(tab),
        reason,
        resolve,
      })
    })
  }

  const removeEmptyFloatingWindowForTile = (tileId: string | undefined) =>
    removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tileId)

  // After a tab close empties the focused tile, follow the surviving
  // active tab to its tile. Leaving focus on the now-empty tile would
  // leave the user looking at an EmptyTilePlaceholder while the work
  // they were doing lives on another tile. Mirrors the cross-tile drag
  // focus-follows-tab UX.
  //
  // Nothing promotes a successor at CLOSE time — a close is a tombstone, not
  // a store call. `activeTabForWorkspace` below is what does the work: the
  // pointer it reads is healed on READ against the projection, falling through
  // to the MRU head once the closed tab stops resolving.
  const migrateFocusAfterTabClose = (sourceTileId: string | undefined) => {
    if (!sourceTileId)
      return
    if (layoutStore.focusedTileId() !== sourceTileId)
      return
    if (view.forTile(sourceTileId).length > 0)
      return
    const active = selection.activeTabForWorkspace(getActiveWorkspaceId() ?? '')
    if (active?.tileId && active.tileId !== sourceTileId)
      layoutStore.setFocusedTile(active.tileId)
  }

  /**
   * Identify the workspace that owns `tab` for a cross-workspace
   * close (sidebar middle-click on a tab in workspace B while the
   * UI is on workspace A). Returns null when the tab belongs to the
   * active workspace.
   *
   * The tab carries the workspace the projection resolved it to, so this is a
   * field read. It used to be a search through registry snapshots, because a
   * tab in a non-active workspace existed only there and the active workspace's
   * store could not answer for it.
   */
  const ownerWorkspaceFor = (tab: Tab): string | null => {
    return tab.workspaceId && tab.workspaceId !== getActiveWorkspaceId()
      ? tab.workspaceId
      : null
  }

  const closeArtifactViewerById = async (workerId: string, tabId: string): Promise<void> => {
    await userCRDTClient.closeArtifactViewer({ workerId, tabId })
  }

  const closeArtifactTab = async (tab: Tab): Promise<void> => {
    if (!tab.workerId)
      throw new Error('The artifact viewer has no hosting Worker.')
    const committed = hasLiveTabRecord(tab.id)
      ? await removeArtifactTabConfirmed(tab.id)
      : undefined
    if (!committed) {
      // A sibling client can close the viewer before this client sees its
      // tombstone. Confirm the exact close against the durable viewer record.
      await closeArtifactViewerById(tab.workerId, tab.id)
      return
    }
    const placement = committed.closedArtifactPlacements[tab.id]
    if (!placement)
      return
    try {
      if (placement.workspaceId === getActiveWorkspaceId())
        migrateFocusAfterTabClose(placement.tileId)
      removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, placement.tileId, placement.workspaceId)
    }
    catch (error) {
      showWarnToastWithLoggedCause('The viewer closed, but its layout could not be updated.', error)
    }
  }

  /**
   * Close an agent / terminal / file tab with a pre-determined worktree
   * action, skipping the inspect+confirm prompt that handleTabClose
   * runs. Used by the delete-branch flow where the user has already
   * chosen the worktree fate for the whole branch group, so re-prompting
   * per tab would be wrong UX. Also runs the focus migration +
   * floating-window cleanup that an ad-hoc dispatch from the dialog
   * would otherwise miss.
   *
   * Intentionally does NOT add to `closingTabKeys`: handleTabClose
   * removes the key in its `finally{}` right before calling this for
   * its commit phase, so adding here would leave the key set forever
   * for the normal close flow. The sidebar X button concurrent-click
   * window is limited by the per-tab dedup of the worker's CloseTab
   * (idempotent close).
   */
  const closeTabWithAction = (tab: Tab, worktreeAction: WorktreeAction, layoutCommitted = false): Promise<CloseTabResponse | undefined> => {
    if (tab.type === TabType.ARTIFACT)
      return closeArtifactTab(tab).then(() => undefined)
    // A tab in a workspace that is not the one on screen (DeleteBranchDialog
    // opened on another workspace's branch row) closes through the SAME ladder
    // as any other. Only the two trailing layout steps are skipped, because
    // migrateFocusAfterTabClose / removeEmptyFloatingWindowForTile operate on
    // the ACTIVE layout and this tab's tileId belongs to an inactive workspace.
    //
    // It used to take a separate branch that fired the worker RPC itself. That
    // existed only to pass the tab's own `workspaceId` into the call, which the
    // request no longer carries -- and the duplicate had already drifted into a
    // leak: it skipped the agent-side `clearAgent` / `clearAttachments` /
    // `chatStore.forgetAgent`, so closing an agent tab in an inactive workspace
    // stranded its loaded window, live tail, and span index,
    // and it skipped `disposeTerminalInstance`, which is the last chance to
    // reclaim a terminal's pooled WebGL slot after a cross-workspace move.
    // The shared handlers resolve a cross-workspace tab fine on their own:
    // getAgentTab / getTerminalTab read `byKey()`, which spans every workspace.
    const closesInactiveWorkspace = ownerWorkspaceFor(tab) !== null

    let closeResult: Promise<CloseTabResponse | undefined>
    if (tab.type === TabType.AGENT) {
      closeResult = layoutCommitted
        ? agentOps.handleAgentClose(tab.id, worktreeAction, tab.workerId ?? '')
        : agentOps.handleAgentClose(tab.id, worktreeAction)
    }
    else if (tab.type === TabType.TERMINAL) {
      closeResult = layoutCommitted
        ? termOps.handleTerminalClose(tab.id, worktreeAction, tab.workerId ?? '')
        : termOps.handleTerminalClose(tab.id, worktreeAction)
    }
    else if (isPayloadBackedTabType(tab.type)) {
      // Mirrors handleAgentClose / handleTerminalClose: sync local
      // cleanup first so the tab disappears immediately, then the
      // fire-and-forget worker RPC. The worker drives closeTabCommon
      // server-side, so worktreeAction REMOVE actually removes the
      // worktree from disk once no other tabs reference it — matching
      // the AGENT / TERMINAL last-close behavior.
      if (!layoutCommitted)
        emitRemoveTab(tab.type, tab.id)
      closeResult = closeTabOnWorker(tab.workerId ?? '', tab, worktreeAction, 'Failed to close tab')
    }
    else {
      return Promise.resolve(undefined)
    }
    if (!closesInactiveWorkspace) {
      migrateFocusAfterTabClose(tab.tileId)
      removeEmptyFloatingWindowForTile(tab.tileId)
    }
    return closeResult
  }

  const closeSubagentTabsUnder = (tab: Tab) => {
    if (tab.type !== TabType.AGENT)
      return
    for (const child of descendantAgentTabs(view.all(), tab.id)) {
      // One failed store or layout update must let the requested tab close proceed.
      try {
        agentOps.retireAgentTabLocally(child.id)
        emitRemoveTab(TabType.AGENT, child.id)
        migrateFocusAfterTabClose(child.tileId)
        removeEmptyFloatingWindowForTile(child.tileId)
      }
      catch (err) {
        showWarnToast('Failed to close subagent tab', err)
      }
    }
  }

  /**
   * Close a tab. Returns true on success, false if the user cancelled the
   * last-tab/worktree confirmation prompt or an error aborted the close.
   * Auto-removes the parent floating window if this close empties it.
   *
   * The same flow applies to AGENT, TERMINAL, and FILE tabs: ask the
   * worker via inspectLastTabClose whether closing this tab would
   * empty its worktree (or its non-worktree branch with pending git
   * state), surface the confirmation dialog when needed, and dispatch
   * to closeTabWithAction with the user-chosen WorktreeAction. The
   * worker mirrors the symmetry server-side via closeTabCommon, so a
   * FILE-only worktree close goes through the same `git worktree
   * remove` pipeline as an AGENT- or TERMINAL-only one.
   */
  interface ActiveCloseTree {
    review: CloseTabTreeReview
    confirm: (selected: ReadonlySet<string>) => Promise<string | undefined>
    push: (row: CloseCheckout, selected: TabCloseReviewedPush) => Promise<string>
    cancel: () => void
    move?: (() => void) | undefined
  }

  const [closeTree, setCloseTree] = createSignal<ActiveCloseTree | null>(null)
  let closeTreeInFlight = false

  function closeState() {
    const bridge = getCRDTBridge()
    return bridge?.confirmedState?.() ?? bridge?.speculativeState()
  }

  async function refreshCloseState(workspaceIds: readonly string[]) {
    try {
      const currentUser = closeState()?.userId
      const { state } = await userCRDTClient.getMaterialized({
        workspaceIds: [...workspaceIds],
      })
      if (!state || state.userId !== currentUser || closeState()?.userId !== currentUser)
        return undefined
      const { userId, tabs, nodes, workspaces, floatingWindows } = state
      return create(UserCrdtStateSchema, {
        userId,
        tabs,
        nodes,
        workspaces,
        floatingWindows,
      })
    }
    catch {
      return undefined
    }
  }

  function topologyTabs(topology: TabCloseTopology, state: UserCrdtState): Tab[] {
    const workspaceOf = tabWorkspaces(state)
    return [
      ...topology.ordinary,
      ...topology.native,
    ].flatMap((record) => {
      const type = record.tabType
      const tileId = record.tileId?.value
      const workspaceId = workspaceOf(tileId ?? '')
      if (!workspaceId || type === TabType.UNSPECIFIED)
        return []
      const local = view.getById(type, record.tabId)
      return [
        {
          ...local,
          type,
          id: record.tabId,
          workspaceId,
          tileId,
          workerId: record.workerId?.value,
          parentTabId: record.parentTabId?.value,
          nativeRootAgentId: record.nativeRootAgentId?.value,
        },
      ]
    })
  }

  /** True when an ordinary member has no row. `topologyTabs` gives that record no review, but `guardedTabCloseBatch` still tombstones it. */
  function hasUnreviewableMember(topology: TabCloseTopology, tabs: readonly Tab[]) {
    return topology.ordinary.some(record => !tabs.some(tab => tab.id === record.tabId))
  }

  function captureWorktreeTabReview(seeds: readonly Tab[], state = closeState()): WorktreeTabReview | undefined {
    if (!state)
      return undefined
    const directTabIds = seeds.map(tab => tab.id).sort()
    const topology = planTabClose(state, directTabIds, true)
    const tabs = topologyTabs(topology, state)
    if (hasUnreviewableMember(topology, tabs)) {
      showWarnToast(unplacedCheckoutTabMessage)
      return undefined
    }
    return {
      topology,
      tabs,
      directTabIds,
    }
  }

  async function inspectCheckoutSet(tabs: readonly Tab[], prepareCheckoutActions: boolean) {
    const byWorker = new Map<string, Tab[]>()
    const hints: string[] = []
    for (const tab of tabs) {
      if (!tab.workerId) {
        hints.push(`The Worker for ${tabDisplayLabel(tab)} could not be reached.`)
        continue
      }
      const members = byWorker.get(tab.workerId)
      if (members)
        members.push(tab)
      else
        byWorker.set(tab.workerId, [tab])
    }
    const results = await Promise.all([...byWorker].map(async ([workerId, members]) => {
      try {
        const reply = await workerGit.inspectTabsClose(workerId, {
          tabs: members.map(tab => ({ tabType: tab.type, tabId: tab.id })),
          prepareCheckoutActions,
        })
        for (const item of reply.items) {
          if (!item.errorHint)
            continue
          // The Worker copies the error of an unverified checkout onto each of
          // its tabs. The row shows that error beside the checkout choices, so
          // the item repeats it. An item error with no such row stands alone.
          const echoed = reply.checkouts.some(review =>
            review.disposition === TabCloseCheckoutDisposition.UNVERIFIED
            && review.errorHint === item.errorHint
            && review.tabs.some(tab => tab.tabType === item.tab?.tabType && tab.tabId === item.tab?.tabId))
          if (!echoed)
            hints.push(item.errorHint)
        }
        return reply.checkouts.map(review => ({ workerId, review }))
      }
      catch {
        hints.push(`The Worker could not inspect the checkouts for ${members.map(tabDisplayLabel).join(', ')}.`)
        return []
      }
    }))
    return {
      checkouts: results.flat(),
      hints: hints.sort(),
    }
  }

  async function commitTabTopology(
    topology: TabCloseTopology,
    tabs: readonly Tab[],
    structure?: StructuralClosePlan,
    action: WorktreeAction = WorktreeAction.KEEP,
  ) {
    const bridge = getCRDTBridge()
    if (!bridge?.commit)
      return { status: 'unavailable' as const, error: 'The workspace is not ready to close these tabs.' }
    const batch = guardedTabCloseBatch(ctxFromBridge(bridge), topology, structure?.ops ?? [], structure
      ? [
          {
            target: structure.target,
            physicalTabs: structure.ops.flatMap(op => op.body.case === 'tombstoneTab' && op.body.value.tab
              ? [op.body.value.tab]
              : []),
          },
        ]
      : [])
    if (!batch.ops.length) {
      return {
        status: 'committed' as const,
        results: new Map<string, Promise<CloseTabResponse | undefined>>(),
        isCurrent: () => getCRDTBridge() === bridge,
      }
    }
    const topologyAccount = closeState()?.userId
    const response = await bridge.commit(batch)
    if (response.kind !== 'committed') {
      const stale = response.kind === 'rejected' && (
        response.rejection.reason === BatchRejectionReason.BATCH_REJECTION_TAB_SUBTREE_CHANGED
        || response.rejection.reason === BatchRejectionReason.BATCH_REJECTION_TOMBSTONED_TARGET
      )
      return {
        status: stale ? 'stale' as const : response.kind,
        error: response.kind === 'rejected'
          ? `The Hub refused to close these tabs. ${rejectionLabel(response.rejection.reason)}`
          : 'The Hub could not confirm this close. Check the current workspace tabs.',
      }
    }
    if (getCRDTBridge() !== bridge || closeState()?.userId !== topologyAccount)
      return { status: 'unknown' as const, error: 'The account changed before the close result arrived.' }
    structure?.onCommitted?.()
    const ordinary = new Set(topology.ordinary.map(tab => tab.tabId))
    const results = new Map(tabs.map(tab => [
      tab.id,
      (async () => {
        if (!ordinary.has(tab.id)) {
          if (tab.type === TabType.AGENT) {
            agentOps.retireAgentTabLocally(tab.id)
            if (!ownerWorkspaceFor(tab))
              migrateFocusAfterTabClose(tab.tileId)
            removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
          }
          return undefined
        }
        try {
          return await closeTabWithAction(tab, action, true)
        }
        catch {
          return undefined
        }
      })(),
    ] as const))
    return {
      status: 'committed' as const,
      results,
      isCurrent: () => getCRDTBridge() === bridge && closeState()?.userId === topologyAccount,
    }
  }

  async function removeReviewedWorktree(row: CloseCheckout, results: ReadonlyMap<string, Promise<CloseTabResponse | undefined>>, isCurrent: () => boolean) {
    const path = row.review.checkoutPath
    const dependencies = await Promise.all(row.review.tabs.map(tab => results.get(tab.tabId)))
    if (!isCurrent())
      return
    const failures = dependencies.map(reply => reply?.teardownState)
    if (!dependencies.length || failures.some(state => state !== TabTeardownState.CONFIRMED)) {
      const reason = failures.includes(TabTeardownState.FAILED)
        ? 'Worker cleanup failed.'
        : !dependencies.length || failures.some(state => state === undefined || state === TabTeardownState.UNSPECIFIED)
            ? 'Worker cleanup could not be confirmed.'
            : 'Worker cleanup is pending.'
      showWarnToast(`${path} was kept on disk. ${reason}`)
      return
    }
    await removeCheckout(row.workerId, path, row.review.removalSelectionId)
  }

  async function removeCheckout(workerId: string, path: string, removalSelectionId: string) {
    try {
      const result = await workerGit.removeGitWorktree(workerId, {
        path,
        removalSelectionId,
        force: false,
        deleteBranch: false,
      })
      if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.CONFIRMED)
        showInfoToast(`Deleted worktree ${path}. The branch is available.`)
      else if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.REFUSED)
        showWarnToast(`The Worker refused to remove ${path}. ${result.reviewedErrorHint}`.trim())
      else
        showWarnToast(`The Worker could not confirm removal of ${path}. ${result.reviewedErrorHint}`.trim())
      if (result.cleanupWarning)
        showWarnToast(result.cleanupWarning)
    }
    catch {
      showWarnToast(`The Worker could not confirm removal of ${path}.`)
    }
  }

  async function closeTabTree(seeds: readonly Tab[], structure?: StructuralClose, forceReview = false, state = closeState()): Promise<boolean> {
    if (closeTreeInFlight)
      return false
    closeTreeInFlight = true
    try {
      return await reviewTabTreeClose(seeds, structure, forceReview, state)
    }
    finally {
      closeTreeInFlight = false
    }
  }

  async function reviewTabTreeClose(seeds: readonly Tab[], structure: StructuralClose | undefined, forceReview: boolean, state: UserCrdtState | null | undefined): Promise<boolean> {
    const bridge = getCRDTBridge()
    if (!state || !bridge) {
      if (structure)
        showWarnToast('The layout is unavailable. Reopen the close action to try again.')
      return false
    }
    const affectedWorkspaces = [
      ...new Set(structure
        ? [structure.workspaceId]
        : seeds.map(tab => tab.workspaceId)),
    ]
    const isCurrent = () => getCRDTBridge() === bridge && closeState()?.userId === state.userId
    // Every ordinary member needs a review before the batch tombstones it.
    let unreviewableMember = false
    const capture = (state: UserCrdtState) => {
      unreviewableMember = false
      const plan = structure?.build(ctxFromBridge(bridge), state)
      if (structure && !plan)
        return undefined
      const selectedIds = plan
        ? plan.ops.flatMap(op => op.body.case === 'tombstoneTab' && op.body.value.tab
            ? [op.body.value.tab.tabId]
            : [])
        : seeds.map(tab => tab.id)
      const topology = planTabClose(state, selectedIds, !structure)
      const tabs = topologyTabs(topology, state)
      if (hasUnreviewableMember(topology, tabs)) {
        unreviewableMember = true
        return undefined
      }
      if (!structure && !tabs.length)
        return undefined
      return {
        plan,
        topology,
        tabs,
        ordinary: tabs.filter(tab => tab.parentTabId !== undefined),
      }
    }
    const buildReview = async ({ tabs, ordinary }: NonNullable<ReturnType<typeof capture>>, prepareCheckoutActions: boolean) => {
      const [{ busyTabs, errors }, checkoutSet] = await Promise.all([
        opts.busyProbe.checkMany(ordinary),
        inspectCheckoutSet(ordinary, prepareCheckoutActions),
      ])
      return {
        tabs,
        busy: busyTabs,
        checkouts: checkoutSet.checkouts,
        hints: [
          ...checkoutSet.hints,
          ...errors.map(error => formatErrorMessage(error, 'The Worker could not check tab activity.')),
        ],
      }
    }
    let captured = capture(state)
    if (!captured) {
      if (unreviewableMember)
        showWarnToast(unplacedGroupMemberMessage)
      else if (structure)
        showWarnToast('The layout changed. Reopen the close action to review its current contents.')
      return false
    }
    if (!forceReview && captured.tabs.length === 0) {
      const result = await commitTabTopology(captured.topology, captured.tabs, captured.plan)
      if (result.status !== 'stale') {
        if (result.error)
          showWarnToast(result.error)
        return result.error === undefined
      }
      const fresh = await refreshCloseState(affectedWorkspaces)
      captured = fresh && capture(fresh)
      if (!captured) {
        // An empty target holds no member that can lose its workspace, so a
        // capture that fails on a fresh state means that the target changed.
        showWarnToast(fresh
          ? 'The layout changed. Reopen the close action to review its current contents.'
          : 'The Hub could not check the current layout. Try the close again.')
        return false
      }
    }
    let current = captured
    let refreshRequired = false
    const initialReview = await buildReview(current, true)
    if (!isCurrent())
      return false
    return await new Promise<boolean>((resolve) => {
      const finish = (closed: boolean) => {
        setCloseTree(null)
        resolve(closed)
      }
      const updateReview = (review: CloseTabTreeReview) => setCloseTree(previous => previous && ({ ...previous, review }))
      const refreshReview = async () => {
        refreshRequired = true
        const fresh = await refreshCloseState(affectedWorkspaces)
        if (!fresh)
          return 'The Hub could not check the current tab set. Try again to refresh the review.'
        const replacement = capture(fresh)
        if (!replacement) {
          finish(false)
          showWarnToast(unreviewableMember
            ? unplacedGroupMemberMessage
            : 'The original close target is no longer available.')
          return undefined
        }
        current = replacement
        updateReview(await buildReview(current, true))
        refreshRequired = false
        return 'The tabs or layout changed. Confirm the new review.'
      }
      setCloseTree({
        review: initialReview,
        cancel: () => finish(false),
        ...(structure?.onMove
          ? {
              move: () => {
                finish(false)
                structure.onMove?.()
              },
            }
          : {}),
        push: async (row, selection) => {
          if (!selection.selectionId)
            return 'The reviewed push selection is unavailable.'
          let message: string
          try {
            const result = await workerGit.pushBranch(row.workerId, {
              workingDir: selection.workingDir,
              reviewedPushSelectionId: selection.selectionId,
            })
            switch (result.reviewedOutcome) {
              case ReviewedPushOutcome.CONFIRMED:
                message = 'Pushed the reviewed commit.'
                break
              case ReviewedPushOutcome.REFUSED:
                message = `The Worker refused the reviewed push. ${result.reviewedErrorHint}`.trim()
                break
              default:
                message = `The remote update could not be confirmed. ${result.reviewedErrorHint}`.trim()
            }
          }
          catch {
            message = 'The remote update could not be confirmed. Review it before retrying.'
          }
          const refreshed = await buildReview(current, true)
          const previous = closeTree()?.review.checkouts ?? []
          const checkouts = await Promise.all(refreshed.checkouts.map(async (next) => {
            const matching = previous.find(prior => prior !== row && closeCheckoutFingerprint(prior) === closeCheckoutFingerprint(next))
            if (!matching?.review.removalSelectionId)
              return next
            try {
              const proof = await workerGit.inspectWorktreeRemoval(matching.workerId, {
                path: matching.review.checkoutPath,
                removalSelectionId: matching.review.removalSelectionId,
              })
              return proof.blockedReason ? next : matching
            }
            catch {
              return next
            }
          }))
          updateReview({ ...refreshed, checkouts })
          return message
        },
        confirm: async (selected) => {
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          if (refreshRequired)
            return refreshReview()
          const review = closeTree()?.review
          if (!review)
            return 'The close confirmation is no longer available.'
          const refreshed = await buildReview(current, false)
          if (!sameCheckoutReview(review, refreshed)) {
            updateReview(await buildReview(current, true))
            return 'The checkout review changed. Confirm the new checkout choices.'
          }
          const removals = review.checkouts.filter(row => selected.has(closeCheckoutKey(row)))
          const proofs = await Promise.all(removals.map(async (row) => {
            try {
              const result = await workerGit.inspectWorktreeRemoval(row.workerId, {
                path: row.review.checkoutPath,
                removalSelectionId: row.review.removalSelectionId,
              })
              return result.blockedReason
            }
            catch {
              return `The Worker could not verify ${row.review.checkoutPath}. Review it again or keep it on disk.`
            }
          }))
          const blocked = proofs.find(Boolean)
          if (blocked) {
            updateReview(await buildReview(current, true))
            return blocked
          }
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          const outcome = await commitTabTopology(current.topology, current.tabs, current.plan)
          if (outcome.status === 'stale')
            return refreshReview()
          if (outcome.status !== 'committed') {
            finish(false)
            showWarnToast(outcome.error)
            return undefined
          }
          setCloseTree(null)
          if (removals.length) {
            showInfoToast(`Closed ${current.tabs.length} ${current.tabs.length === 1
              ? 'tab'
              : 'tabs'}.`)
            await Promise.all(removals.map(row => removeReviewedWorktree(row, outcome.results, outcome.isCurrent)))
          }
          resolve(true)
          return undefined
        },
      })
    })
  }

  type RefreshWorktreeReview = (review: WorktreeTabReview) => void

  async function readWorktreeReview(workerId: string, path: string): Promise<WorktreeTabReview | undefined> {
    const bridge = getCRDTBridge()
    const account = closeState()?.userId
    let liveTabs
    try {
      const response = await workerGit.inspectWorktreeRemoval(workerId, { path, includeLiveTabs: true })
      liveTabs = response.liveTabs
    }
    catch {
      showWarnToast('The Worker could not check the tabs for this checkout.')
      return undefined
    }
    if (!bridge || getCRDTBridge() !== bridge || closeState()?.userId !== account)
      return undefined
    const fresh = await refreshCloseState([])
    if (!fresh || getCRDTBridge() !== bridge || closeState()?.userId !== account) {
      showWarnToast('The Hub could not check the tabs for this checkout.')
      return undefined
    }
    const directTabIds: string[] = []
    for (const tab of liveTabs) {
      const record = fresh.tabs[tab.tabId]
      if (!ordinaryTabRecord(record) || record.tabType !== tab.tabType || record.workerId?.value !== workerId
        || !isPlacedTile(fresh, record.tileId?.value ?? '')) {
        showWarnToast('The Hub could not match all Worker tabs for this checkout.')
        return undefined
      }
      directTabIds.push(record.tabId)
    }
    directTabIds.sort()
    const topology = planTabClose(fresh, directTabIds, true)
    const tabs = topologyTabs(topology, fresh)
    if (hasUnreviewableMember(topology, tabs)) {
      showWarnToast(unplacedCheckoutTabMessage)
      return undefined
    }
    return {
      topology,
      tabs,
      directTabIds,
    }
  }

  async function refreshWorktreeReview(workerId: string, path: string, onRefresh?: RefreshWorktreeReview, previous?: WorktreeTabReview) {
    const replacement = await readWorktreeReview(workerId, path) ?? previous
    if (replacement)
      onRefresh?.(replacement)
  }

  async function checkedWorktreeReview(workerId: string, path: string, reviewed: WorktreeTabReview | undefined, onRefresh?: RefreshWorktreeReview) {
    if (!reviewed) {
      showWarnToast('The tabs for this checkout were not reviewed. Open this dialog again to review them.')
      return undefined
    }
    const current = await readWorktreeReview(workerId, path)
    if (!current)
      return undefined
    if (closeTopologyFingerprint(reviewed.topology) !== closeTopologyFingerprint(current.topology)
      || JSON.stringify(reviewed.directTabIds) !== JSON.stringify(current.directTabIds)) {
      onRefresh?.(current)
      showWarnToast('The tabs affected by this checkout changed. Confirm the new review.')
      return undefined
    }
    return current
  }

  const closeWorktreeTabsKeeping = async (workerId: string, path: string, reviewed?: WorktreeTabReview, onRefresh?: RefreshWorktreeReview): Promise<boolean> => {
    const plan = await checkedWorktreeReview(workerId, path, reviewed, onRefresh)
    if (!plan)
      return false
    const outcome = await commitTabTopology(plan.topology, plan.tabs)
    if (outcome.status === 'committed') {
      showInfoToast('Tabs closed. Worktree kept on disk.')
      return true
    }
    if (outcome.status === 'stale')
      await refreshWorktreeReview(workerId, path, onRefresh)
    else
      showWarnToast(outcome.error)
    return false
  }

  const closeReviewedWorktree = async (workerId: string, path: string, selectionId: string, reviewed?: WorktreeTabReview, onRefresh?: RefreshWorktreeReview): Promise<boolean> => {
    const bridge = getCRDTBridge()
    const account = closeState()?.userId
    const plan = await checkedWorktreeReview(workerId, path, reviewed, onRefresh)
    if (!plan)
      return false
    const ordinaryIds = new Set(plan.topology.ordinary.map(tab => tab.tabId))
    const checkoutSet = await inspectCheckoutSet(plan.tabs.filter(tab => ordinaryIds.has(tab.id)), false)
    const checkout = checkoutSet.checkouts.find(row => row.workerId === workerId && row.review.checkoutPath === path)
    if (checkout?.review.disposition === TabCloseCheckoutDisposition.STILL_IN_USE) {
      await refreshWorktreeReview(workerId, path, onRefresh)
      showWarnToast('The tabs affected by this checkout changed. Confirm the new review.')
      return false
    }
    if (checkout?.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED
      || (!checkout && plan.directTabIds.length > 0)) {
      showWarnToast('The Worker could not confirm the checkout and all of its tabs.')
      return false
    }
    let blockedReason
    try {
      const proof = await workerGit.inspectWorktreeRemoval(workerId, { path, removalSelectionId: selectionId })
      blockedReason = proof.blockedReason
    }
    catch {
      showWarnToast('The Worker could not verify the reviewed checkout.')
      return false
    }
    if (blockedReason) {
      await refreshWorktreeReview(workerId, path, onRefresh, plan)
      showWarnToast(blockedReason)
      return false
    }
    if (getCRDTBridge() !== bridge || closeState()?.userId !== account)
      return false
    const outcome = await commitTabTopology(plan.topology, plan.tabs)
    if (outcome.status === 'stale') {
      await refreshWorktreeReview(workerId, path, onRefresh)
      return false
    }
    if (outcome.status !== 'committed') {
      showWarnToast(outcome.error)
      return false
    }
    if (plan.tabs.length) {
      showInfoToast(`Closed ${plan.tabs.length} ${plan.tabs.length === 1
        ? 'tab'
        : 'tabs'}.`)
    }
    if (checkout) {
      await removeReviewedWorktree({
        ...checkout,
        review: { ...checkout.review, removalSelectionId: selectionId },
      }, outcome.results, outcome.isCurrent)
    }
    else if (outcome.isCurrent()) {
      await removeCheckout(workerId, path, selectionId)
    }
    return true
  }

  async function workerMissing(workerId: string): Promise<boolean> {
    try {
      await workerClient.getWorker({ workerId })
      return false
    }
    catch (error) {
      return error instanceof ConnectError && error.code === Code.NotFound
    }
  }

  function staleTabRecovery(state: UserCrdtState, tab: Tab) {
    const record = state.tabs[tab.id]
    if (!ordinaryTabRecord(record) || record.workerId?.value !== tab.workerId
      || tabWorkspaces(state)(record.tileId?.value ?? '') !== tab.workspaceId) {
      return undefined
    }
    return {
      record,
      children: directOrdinaryChildren(state, tab.id),
    }
  }

  async function reviewLostWorkerTab(tab: Tab): Promise<boolean> {
    if (closeTreeInFlight)
      return false
    closeTreeInFlight = true
    try {
      const initial = await refreshCloseState([tab.workspaceId])
      const first = initial && staleTabRecovery(initial, tab)
      if (!first || !initial)
        return false
      let reviewed = first
      const edgeSignature = (records: TabRecord[]) => records.map(record => JSON.stringify([
        record.tabId,
        record.tabType,
        record.parentTabId?.value,
        record.parentTabId?.hlc && toJsonString(HLCSchema, record.parentTabId.hlc),
      ])).sort().join('\n')
      const reviewOf = (state: UserCrdtState, recovery: typeof first): CloseTabTreeReview => ({
        tabs: [tab],
        busy: [],
        checkouts: [],
        isLostWorkerRecovery: true,
        hints: [
          'The tab’s Worker is unavailable. Remove this tab from the workspace layout.',
          ...topologyTabs({ ordinary: recovery.children, native: [], plans: [] }, state)
            .map(child => `${tabDisplayLabel(child)} will move to the top level.`),
        ],
      })
      return await new Promise<boolean>((resolve) => {
        const finish = (removed: boolean) => {
          setCloseTree(null)
          resolve(removed)
        }
        setCloseTree({
          review: reviewOf(initial, reviewed),
          cancel: () => finish(false),
          push: async () => 'This recovery has no checkout actions.',
          confirm: async () => {
            const bridge = getCRDTBridge()
            const state = await refreshCloseState([tab.workspaceId])
            const current = state && staleTabRecovery(state, tab)
            if (!bridge?.commit || !state || !current || getCRDTBridge() !== bridge)
              return 'The Hub could not confirm the stale tab and its direct children.'
            if (edgeSignature([reviewed.record, ...reviewed.children]) !== edgeSignature([current.record, ...current.children])) {
              reviewed = current
              setCloseTree(previous => previous && ({
                ...previous,
                review: reviewOf(state, current),
              }))
              return 'The tab or its direct children changed. Confirm the new review.'
            }
            const ctx = ctxFromBridge(bridge)
            const batch = newBatch([
              ...current.children.map(child => setTabParent(ctx, child.tabType, child.tabId, '')),
              tombstoneTab(ctx, current.record.tabType, current.record.tabId),
            ])
            const result = await bridge.commit(batch)
            if (getCRDTBridge() !== bridge || closeState()?.userId !== state.userId) {
              finish(false)
              return undefined
            }
            if (result.kind !== 'committed') {
              return result.kind === 'rejected'
                ? `The Hub refused this layout recovery. ${rejectionLabel(result.rejection.reason)}`
                : 'The Hub could not confirm the layout recovery. Check the current workspace tabs.'
            }
            if (tab.type === TabType.AGENT)
              agentOps.retireAgentTabLocally(tab.id)
            if (tab.tileId)
              removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
            finish(true)
            return undefined
          },
        })
      })
    }
    finally {
      closeTreeInFlight = false
    }
  }

  async function closeNativeView(tab: Tab, record: TabRecord, state: UserCrdtState) {
    const bridge = getCRDTBridge()
    const account = state.userId
    const key = tabKey(tab)
    const rootId = record.nativeRootAgentId?.value
    const workerId = record.workerId?.value
    const inSameLineage = (candidate: TabRecord | undefined) => candidate !== undefined
      && candidate.tabType === TabType.AGENT && hlcIsZero(candidate.tombstoneAt)
      && candidate.nativeRootAgentId?.value === rootId && candidate.workerId?.value === workerId
    addClosingTabKey(key)
    try {
      let descendants = descendantAgentTabs(view.all(), tab.id).map(child => child.id)
      if (workerId && Object.values(state.tabs).some(candidate => candidate.tabId !== tab.id && inSameLineage(candidate))) {
        try {
          const { agents } = await workerAgent.listAgents(workerId, {
            tabIds: [tab.id],
            includeDescendants: true,
            lineageOnly: true,
          })
          descendants = agentDescendants(agents, tab.id).map(child => child.id)
        }
        catch (error) {
          showWarnToast('Could not check the full transcript lineage. Closing known views.', error)
        }
      }
      const current = closeState()
      if (getCRDTBridge() !== bridge || !current || current.userId !== account || !inSameLineage(current.tabs[tab.id]))
        return false
      const seeds = [
        tab.id,
        ...descendants.filter(id => inSameLineage(current.tabs[id])),
      ]
      const topology = planTabClose(current, seeds, true)
      const outcome = await commitTabTopology(topology, topologyTabs(topology, current))
      if (outcome.status !== 'committed') {
        showWarnToast(outcome.error)
        return false
      }
      return true
    }
    finally {
      removeClosingTabKey(key)
    }
  }

  const handleTabClose = async (tab: Tab, closeOpts?: { skipBusyConfirm?: boolean }): Promise<boolean> => {
    const bridge = getCRDTBridge()
    const state = bridge?.commit
      ? bridge.speculativeState()
      : undefined
    const topology = state
      ? planTabClose(state, [tab.id], true)
      : undefined
    if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) !== true && await workerMissing(tab.workerId))
      return reviewLostWorkerTab(tab)
    if (topology && topology.ordinary.length > 1)
      return closeTabTree([tab])
    const key = tabKey(tab)
    if (closingTabKeys().has(key))
      return false
    if (tab.type === TabType.ARTIFACT) {
      addClosingTabKey(key)
      try {
        await closeArtifactTab(tab)
        return true
      }
      catch (error) {
        showWarnToast('Cannot close the artifact viewer', error)
        return false
      }
      finally {
        removeClosingTabKey(key)
      }
    }
    if (tab.type === TabType.IMAGE) {
      addClosingTabKey(key)
      try {
        await closeTabWithAction(tab, WorktreeAction.KEEP)
        return true
      }
      finally {
        removeClosingTabKey(key)
      }
    }
    const record = state?.tabs[tab.id]
    if (state && record?.nativeRootAgentId?.value)
      return closeNativeView(tab, record, state)
    if (!topology && isSubagentTab(tab)) {
      addClosingTabKey(key)
      try {
        // Its own subagents go with it, for the same reason a root's do.
        closeSubagentTabsUnder(tab)
        await closeTabWithAction(tab, WorktreeAction.KEEP)
        return true
      }
      finally {
        removeClosingTabKey(key)
      }
    }
    addClosingTabKey(key)

    // Decide phase: the tab stays visible (with a spinner) while we
    // await the worker's last-tab inspection and, if needed, the user's
    // dialog choice. This is the only phase that awaits; the commit
    // phase below mutates stores synchronously and fires the worker
    // close + hub unregister RPCs as fire-and-forget.
    //
    // Unreachable-worker fallback: when the worker referenced by the tab no
    // longer exists, isn't reachable, or is merely OFFLINE, the inspection RPC
    // fails -- with a NotFound-class connect error from the hub branch, or a
    // transport ChannelError once the hub tears down the channels an offline
    // worker was carrying. Without the carve-out below the user gets a "Failed
    // to prepare tab close" toast and the tab stays put — there's no way to
    // clean up a stale row, and no way to close a tab while the machine that
    // owns it is asleep.
    // The CLI's `tab close` does the same fallback (`isWorkerUnreachable` in
    // cmd/preflight.go); keep the CONNECT-CODE halves of these two predicates in
    // sync (the channel branch is browser-only). Note the CLI's half additionally
    // depends on controlipc.relayError preserving the upstream connect code --
    // this side always talks to the hub directly, so it sees the real code
    // either way, which is why the CLI's copy could silently stop matching
    // while this one kept working.
    let worktreeAction: WorktreeAction = WorktreeAction.KEEP
    // Hoisted out of the try because the outcome report below needs it after
    // the block, and `status` is scoped inside.
    let trackedAtInspect = false
    try {
      const workerId = tab.workerId ?? ''
      // Concurrent, because the two probes are independent reads and a serial
      // second round trip would double the click-to-dialog latency on every
      // terminal close. The busy probe fails open on its own, so it needs no
      // branch in the catch below.
      const [status, busyReason] = await Promise.all([
        workerGit.inspectLastTabClose(workerId, {
          tab: { tabType: tab.type, tabId: tab.id },
        }),
        closeOpts?.skipBusyConfirm
          ? Promise.resolve(null)
          : opts.busyProbe.probe(tab),
      ])
      trackedAtInspect = Boolean(status.worktreeId)
      // The two prompts are mutually exclusive, and the worktree one wins: a
      // single click must not answer two dialogs. But it wins by ABSORBING the
      // busy fact, not by dropping it -- the busy reason goes into that dialog,
      // which otherwise offers "Delete worktree" while saying nothing about the
      // process still writing into that directory.
      if (!status.shouldPrompt && busyReason && !await askBusyTabConfirmation(tab, busyReason))
        return false
      if (status.shouldPrompt) {
        const choice = await askLastTabConfirmation(workerId, tab.type, tab.id, status, busyReason)
        if (choice === 'cancel') {
          return false
        }
        if (choice === 'schedule-delete') {
          worktreeAction = WorktreeAction.REMOVE
        }
      }
      else if (status.errorHint) {
        // The worker let the close proceed without a prompt only because
        // git was unavailable (worktree dir gone, transient git failure,
        // corrupt repo) — see InspectLastTabCloseResponse.error_hint. The
        // close still wins (we fall through to commit), but warn the user
        // that the usual uncommitted/unpushed-work check was skipped, so a
        // broken repo doesn't silently swallow the safety dialog. The hint
        // IS the user-facing message (a complete sentence), so it goes in
        // the toast directly rather than as an error attachment.
        showWarnToast(status.errorHint)
      }
    }
    catch (err) {
      if (!isWorkerUnreachable(err, opts.workerOnlineState(tab.workerId ?? ''))) {
        showWarnToast('Failed to prepare tab close', err)
        return false
      }
      // The worker list positively reports this worker offline. We can't ask
      // it about worktree state, so skip the dialog and fall through to
      // commit. The downstream worker CloseTab RPC is already
      // fire-and-forget — it will fail the
      // same way, get caught, and just toast. The CRDT tombstone still runs
      // and removes the row; the worker's orphan reconciler stops the process
      // when it next learns the tab is gone.
      if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) === true && await workerMissing(tab.workerId))
        return reviewLostWorkerTab(tab)
      showInfoToast('Worker is unreachable; removing the tab without closing it.')
      // A REMOVE cannot be honoured with nothing to run `git worktree remove`,
      // so report the downgrade and pin KEEP. Both statements are guards: the
      // only route into this catch today is a rejected inspect, which is
      // reached before the prompt can raise the action above KEEP. Stating the
      // invariant here is what keeps that true if an await is ever added after
      // the prompt.
      //
      // Offline reconciliation also preserves Git artifacts. It closes the tab and removes its link.
      // Dead-link cleanup never deletes the worktree directory or branch.
      warnWorktreeUnreachable(worktreeAction)
      worktreeAction = WorktreeAction.KEEP
    }
    finally {
      removeClosingTabKey(key)
    }

    if (topology) {
      const accompanying = topology.native.flatMap((record) => {
        const viewTab = view.getById(record.tabType, record.tabId)
        return viewTab
          ? [viewTab]
          : []
      })
      const outcome = await commitTabTopology(topology, [tab, ...accompanying], undefined, worktreeAction)
      if (outcome.status === 'stale') {
        const fresh = await refreshCloseState([tab.workspaceId])
        if (!fresh) {
          showWarnToast('The Hub could not check the current tab set. Try closing the tab again.')
          return false
        }
        return closeTabTree([tab], undefined, true, fresh)
      }
      if (outcome.status !== 'committed') {
        showWarnToast(outcome.error)
        return false
      }
      if (worktreeAction === WorktreeAction.REMOVE) {
        const message = worktreeRemovalToast(summarizeWorktreeCloses([
          await outcome.results.get(tab.id),
        ]), trackedAtInspect)
        if (message)
          showInfoToast(message)
      }
      return true
    }

    // Commit phase: synchronous UI mutations first so the tab
    // disappears immediately, then fire-and-forget worker cleanup and
    // hub unregister. closeTabWithAction owns both halves for AGENT,
    // TERMINAL, and FILE (cross-workspace included), so handleTabClose
    // only has to forward the user's worktreeAction choice.
    //
    // The subagents go first so the parent's close is the LAST one, and
    // therefore the one that finds the tile empty: each close prunes an emptied
    // floating window, and a parent that went first would prune the window its
    // own children still sit in.
    closeSubagentTabsUnder(tab)
    // A REMOVE reports the worker's REAL verdict when the close lands, and not
    // an optimistic "Worktree will be removed" at click time. The removal is a
    // hand-off, so the promise the user's choice produced was the only place
    // that could ever say what happened to the worktree — and dropping it left
    // "still in use elsewhere" and a degrade-to-KEEP silently contradicting
    // what the user was told.
    //
    // Capture synchronous store failures as well as RPC rejection.
    const closing = Promise.resolve().then(() => closeTabWithAction(tab, worktreeAction))
    if (worktreeAction === WorktreeAction.REMOVE) {
      void closing
        .then((result) => {
          const message = worktreeRemovalToast(summarizeWorktreeCloses([result]), trackedAtInspect)
          if (message)
            showInfoToast(message)
        })
        .catch(err => showWarnToast('Failed to close tab', err))
    }
    return true
  }

  interface PendingPayloadAttempt {
    committedTabId?: string | undefined
    committedIsCurrent?: (() => boolean) | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
  }

  let fileNavNonce = 0
  const payloadOpenPatches = new Map<string, Partial<TabMetadata>>()
  const pendingPayloadOpens = new Map<string, { attempt: PendingPayloadAttempt, completion: Promise<boolean> }>()

  const fileTargetMetadataPatch = (
    target: FileNavigationTarget,
    currentViewMode?: FileTab['fileViewMode'],
  ): Partial<TabMetadata> => ({
    fileTarget: target,
    ...(currentViewMode && currentViewMode !== 'working'
      ? { fileViewMode: 'working' }
      : {}),
  })

  const applyPayloadPatch = (tabId: string, patch: Partial<TabMetadata> | undefined) => {
    if (patch && Object.keys(patch).length > 0)
      opts.metadata.patch(tabId, patch)
  }

  // Repeated pending clicks share one attempt. Unknown results remain retryable
  // in the AppShell coordinator with the original request and placement, while
  // `payloadOpenPatches` keeps the newest client-local metadata across retries and
  // post-`onCommitted` / pre-`completion` duplicates without mutating
  // `PreparedTabCreation`. A brand-new open when nothing is pending replaces any
  // retained entry so a stale target never leaks into a later targetless open.
  const persistPayloadTab = (open: {
    key: string
    workerId: string
    parentTabId?: string | undefined
    workspaceId?: string | undefined
    payload: ReturnType<typeof fileTabPayload>
    label: string
    metadataPatch?: Partial<TabMetadata> | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
    fileOpenSource?: FileOpenSource
    explicitFile?: PayloadTabCreation['explicitFile']
    observer?: FileOpenObserver | undefined
    presentation?: MessageInitShape<typeof TabPresentationSchema>
    origin?: { workspaceId: string, tileId: string }
  }) => {
    const workspaceId = open.origin?.workspaceId ?? open.workspaceId ?? getActiveWorkspaceId() ?? ''
    if (open.explicitFile) {
      return opts.creation.registerPayload({
        workspaceId,
        workerId: open.workerId,
        retryKey: 'payload-open',
        request: { payload: open.payload },
        ...(open.origin
          ? { tileId: open.origin.tileId }
          : {}),
        ...(open.fileOpenSource === undefined
          ? {}
          : { fileOpenSource: open.fileOpenSource }),
        ...(open.presentation === undefined
          ? {}
          : { presentation: open.presentation }),
        explicitFile: open.explicitFile,
        onError: error => showWarnToast(open.label, error),
        onCommitted: (publication, isCurrent) => {
          if (isCurrent() && publication.tab?.tabId)
            applyPayloadPatch(publication.tab.tabId, open.metadataPatch)
        },
        ...open.observer,
        parentTabId: open.parentTabId,
      })
    }

    const key = JSON.stringify([
      workspaceId,
      open.workerId,
      open.parentTabId,
      open.presentation?.fileViewMode,
      open.presentation?.fileDiffBase,
      open.payload.kind?.case,
      open.key,
    ])

    const pending = pendingPayloadOpens.get(key)
    if (pending) {
      if (open.metadataPatch && Object.keys(open.metadataPatch).length > 0) {
        const merged: Partial<TabMetadata> = {
          ...payloadOpenPatches.get(key),
          ...open.metadataPatch,
        }
        if (open.metadataPatch.fileTarget !== undefined && pending.attempt.initialViewMode && pending.attempt.initialViewMode !== 'working')
          merged.fileViewMode = 'working'
        payloadOpenPatches.set(key, merged)
        if (pending.attempt.committedTabId && pending.attempt.committedIsCurrent?.())
          applyPayloadPatch(pending.attempt.committedTabId, merged)
      }
      return pending.completion
    }

    if (open.metadataPatch && Object.keys(open.metadataPatch).length > 0)
      payloadOpenPatches.set(key, { ...open.metadataPatch })
    else
      payloadOpenPatches.delete(key)

    const attempt: PendingPayloadAttempt = { initialViewMode: open.initialViewMode }
    const entry = {
      attempt,
      completion: opts.creation.registerPayload({
        workspaceId,
        workerId: open.workerId,
        retryKey: 'payload-open',
        request: { payload: open.payload },
        ...(open.origin
          ? { tileId: open.origin.tileId }
          : {}),
        ...(open.fileOpenSource === undefined
          ? {}
          : { fileOpenSource: open.fileOpenSource }),
        ...(open.presentation === undefined
          ? {}
          : { presentation: open.presentation }),
        ...open.observer,
        parentTabId: open.parentTabId,
        onError: (error) => {
          if (isDefinitiveTabCreationError(error))
            payloadOpenPatches.delete(key)
          if (open.observer?.onError)
            open.observer.onError(error)
          else
            showWarnToast(open.label, error)
        },
        onCommitted: (publication, isCurrent) => {
          if (isCurrent() && publication.tab?.tabId) {
            attempt.committedTabId = publication.tab.tabId
            attempt.committedIsCurrent = isCurrent
            applyPayloadPatch(publication.tab.tabId, payloadOpenPatches.get(key))
          }
        },
      })
        .then((ok) => {
          if (ok)
            payloadOpenPatches.delete(key)
          return ok
        })
        .finally(() => {
          if (pendingPayloadOpens.get(key) === entry)
            pendingPayloadOpens.delete(key)
        }),
    }
    pendingPayloadOpens.set(key, entry)
    return entry.completion
  }

  const findArtifactViewer = (address: ArtifactAddress, workerId: string, workspaceId: string) => {
    const ref = address.ref
    if (!ref?.artifactId || !ref.revisionId)
      return undefined
    return view.forWorkspace(workspaceId).find(tab =>
      tab.type === TabType.ARTIFACT
      && tab.workerId === workerId
      && tab.artifactAddress?.ref?.artifactId === ref.artifactId
      && tab.artifactAddress.ref.revisionId === ref.revisionId)
  }

  const handleArtifactOpen = (address: ArtifactAddress, at: { workerId: string, tileId: string, workspaceId: string }, mode?: ArtifactViewMode): Promise<boolean> => {
    const revisionId = address.ref?.revisionId
    if (!revisionId || !at.workerId || !at.tileId || !at.workspaceId)
      return Promise.resolve(false)
    const matching = findArtifactViewer(address, at.workerId, at.workspaceId)
    if (matching !== undefined) {
      if (mode !== undefined)
        opts.metadata.patch(matching.id, { artifactViewMode: mode })
      selection.setActive(matching)
      if (matching.tileId)
        focusTile(layoutStore, floatingWindowStore, matching.tileId, matching.workspaceId)
      return Promise.resolve(true)
    }
    return persistPayloadTab({
      key: revisionId,
      workerId: at.workerId,
      payload: artifactTabPayload(address),
      label: 'Cannot open the artifact',
      ...(mode === undefined
        ? {}
        : {
            metadataPatch: { artifactViewMode: mode },
          }),
      origin: at,
    })
  }

  const normalizedFilePath = (path: string) => {
    const flavor = detectFlavor(path)
    const cleaned = cleanPath(path, flavor)
    return flavor === 'win32'
      ? cleaned.toLowerCase()
      : cleaned
  }
  function selectOpenFile(tab: FileTab, nextTarget?: FileNavigationTarget, observer?: FileOpenObserver) {
    batch(() => {
      selection.setActive(tab)
      // Focus its tile as well as selecting the tab so file navigation follows
      // the same route as a new File publication.
      if (tab.tileId)
        focusTile(layoutStore, floatingWindowStore, tab.tileId, tab.workspaceId)
      if (nextTarget !== undefined)
        opts.metadata.patch(tab.id, fileTargetMetadataPatch(nextTarget, tab.fileViewMode))
    })
    observer?.onObserved?.()
    return true
  }

  const handleFileOpen = (
    path: string,
    openSource?: FileOpenSource,
    /**
     * The Worker and checkout to open against. The file tree omits it and gets
     * the focused tile's context, which is what it means. A chat row supplies
     * the agent's own, because the file it names lives on that agent's machine.
     */
    at?: { workerId: string, workingDir: string, parentTabId?: string | undefined, workspaceId?: string | undefined },
    target?: FileNavigationRequest,
    observer?: FileOpenObserver,
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return Promise.resolve(false)

    const nextTarget: FileNavigationTarget | undefined = target
      ? { ...target, nonce: ++fileNavNonce }
      : undefined

    // Determine initial view mode based on open source.
    let fileViewMode: FileTab['fileViewMode'] = 'working'
    let fileDiffBase: FileTab['fileDiffBase']
    if (openSource === 'staged') {
      fileViewMode = 'unified-diff'
      fileDiffBase = 'head-vs-staged'
    }
    else if (openSource === 'changed' || openSource === 'unstaged') {
      fileViewMode = 'unified-diff'
      fileDiffBase = 'head-vs-working'
    }

    const workspaceId = at?.workspaceId ?? getActiveWorkspaceId() ?? ''
    const parentTabId = at?.parentTabId
    const open = {
      key: path,
      workerId: ctx.workerId,
      parentTabId,
      workspaceId,
      payload: fileTabPayload(path, ctx.workingDir),
      label: 'Cannot open the file',
      ...(nextTarget === undefined
        ? {}
        : {
            metadataPatch: fileTargetMetadataPatch(nextTarget, fileViewMode),
          }),
      initialViewMode: fileViewMode,
      ...(openSource === undefined
        ? {}
        : { fileOpenSource: openSource }),
      presentation: {
        fileViewMode: encodeFileViewMode(fileViewMode),
        ...(fileDiffBase === undefined
          ? {}
          : { fileDiffBase }),
      },
      observer,
    }

    if (parentTabId === undefined) {
      const existingTab = view.forWorkspace(workspaceId).find(
        (tab): tab is FileTab => tab.type === TabType.FILE && tab.filePath === path && tab.workerId === ctx.workerId,
      )
      return existingTab
        ? Promise.resolve(selectOpenFile(existingTab, nextTarget, observer))
        : persistPayloadTab(open)
    }

    const initialView = observer?.viewIdentity?.()
    const account = getCRDTBridge()?.speculativeState()?.userId
    const isCurrent = () => account === getCRDTBridge()?.speculativeState()?.userId
      && observer?.viewIdentity?.() === initialView
    const filePath = normalizedFilePath(path)
    const workingDir = normalizedFilePath(ctx.workingDir)
    const matchesFile = (tab: Tab): tab is FileTab => tab.type === TabType.FILE
      && tab.workerId === ctx.workerId && (tab.parentTabId ?? '') === (parentTabId ?? '')
      && (tab.initialFileViewMode ?? 'working') === fileViewMode
      && tab.initialFileDiffBase === fileDiffBase
      && Boolean(tab.filePath) && normalizedFilePath(tab.filePath ?? '') === filePath

    const openExplicitFile = async () => {
      try {
        const checkoutRoot = await readFileCheckoutRoot(ctx.workerId, ctx.workingDir)
        if (!isCurrent())
          return false
        const checkoutKey = normalizedFilePath(checkoutRoot || ctx.workingDir)
        const roots = new Map<string, string | undefined>([
          [workingDir, checkoutRoot],
        ])
        const checkCandidates = async () => {
          const pending = new Map<string, Promise<string | undefined>>()
          for (const tab of view.forWorkspace(workspaceId)) {
            if (!matchesFile(tab) || !tab.workingDir)
              continue
            const directory = normalizedFilePath(tab.workingDir)
            if (!roots.has(directory) && !pending.has(directory)) {
              // A failed lookup only disqualifies this existing File from reuse.
              pending.set(directory, readFileCheckoutRoot(ctx.workerId, tab.workingDir).catch(() => undefined))
            }
          }
          await Promise.all(Array.from(pending, async ([directory, result]) => {
            roots.set(directory, await result)
          }))
        }
        await checkCandidates()
        if (!isCurrent())
          return false
        // A concurrent publication can add another candidate while discovery waits.
        await checkCandidates()
        if (!isCurrent())
          return false
        return persistPayloadTab({
          ...open,
          explicitFile: {
            checkoutRoot,
            requestKey: JSON.stringify([checkoutKey, filePath]),
            reuseExisting: () => {
              const existingTab = view.forWorkspace(workspaceId).find((tab): tab is FileTab => {
                if (!matchesFile(tab) || !tab.workingDir)
                  return false
                const root = roots.get(normalizedFilePath(tab.workingDir))
                if (root === undefined)
                  return false
                return normalizedFilePath(root || tab.workingDir) === checkoutKey
              })
              return existingTab
                ? selectOpenFile(existingTab, nextTarget, observer)
                : false
            },
          },
        })
      }
      catch (error) {
        if (isCurrent()) {
          if (observer)
            observer.onError(error)
          else
            showWarnToast(open.label, error)
        }
        return false
      }
    }
    return openExplicitFile()
  }

  /**
   * Open one image an agent returned inside a chat message in its own tab.
   *
   * The counterpart to `handleFileOpen`: deduplicate, persist the payload,
   * and let the Worker publish its canonical tab.
   * What differs is only what is registered:
   * a message reference instead of a path -- because the two are the same class
   * of secret and take the same route to the worker.
   *
   * An image whose provider named a file goes through `handleFileOpen`
   * instead (see `ImageResultView`'s click handler): the file on disk is the
   * same picture at full resolution, and it costs no new tab.
   */
  const handleImageOpen = (
    image: { agentId: string, seq: bigint, imageIndex: number, title: string },
    /**
     * The Worker and checkout to open against. The caller supplies it because
     * the caller knows which transcript was clicked; falling back to the focused
     * tile would stamp the tab with a different tab's Worker (see
     * `handleChatImageOpen`).
     */
    at?: { workerId: string, workingDir: string },
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return

    const existingTab = view.forWorkspace(getActiveWorkspaceId() ?? '').find(
      t => t.type === TabType.IMAGE
        && t.imageAgentId === image.agentId
        && t.imageSeq === image.seq
        && t.imageIndex === image.imageIndex
        && t.workerId === ctx.workerId,
    )
    if (existingTab) {
      selection.setActive(existingTab)
      if (existingTab.tileId)
        focusTile(layoutStore, floatingWindowStore, existingTab.tileId, existingTab.workspaceId)
      return
    }

    void persistPayloadTab({
      key: JSON.stringify([
        image.agentId,
        String(image.seq),
        image.imageIndex,
      ]),
      workerId: ctx.workerId,
      payload: imageTabPayload(image),
      label: 'Cannot open the image',
    })
  }

  /**
   * Open an image a chat row was clicked on, in whichever tab kind can show it
   * best.
   *
   * The whole decision is whether the provider named a file. When it did --
   * Claude's `Read`, Pi's `read`, an ACP block with a `file://` uri, Codex's
   * saved generation -- that file on disk is the SAME picture at full
   * resolution, so it opens as an ordinary FILE tab and no image tab is created
   * at all. The transcript's copy is a downsample the agent sent to its model.
   * Only an image that exists nowhere but in the transcript (an MCP screenshot,
   * a `Bash` data URI) becomes an IMAGE tab.
   *
   * It lives here rather than at the click site because both destinations do,
   * and a caller that had to choose between them could route half the images to
   * a tab kind that shows a smaller picture than the one on disk.
   */
  const handleChatImageOpen = (image: {
    agentId: string
    seq: bigint
    index: number
    filePath?: string
    title: string
    /**
     * The agent's own Worker and checkout. Both destinations need it: the file
     * lives on the machine the agent runs on, and the image tab resolves its
     * reference through that same Worker.
     */
    workerId: string
    workingDir: string
  }) => {
    const at = { workerId: image.workerId, workingDir: image.workingDir }
    // Only an ABSOLUTE path reaches the file viewer. The worker refuses a
    // relative one, because `git -C` would resolve it against the worker
    // process's cwd and answer for the wrong repository. A provider states this
    // path from its own tool input (`rawInput.path`, `args.filePath`,
    // `savedPath`) and nothing upstream promises it is absolute, so a relative
    // one added the tab, failed the registration and rolled back -- a tab that
    // flashed and vanished with no message. The transcript's own copy is the
    // better answer there: a smaller picture beats no picture.
    if (image.filePath && isAbsolute(image.filePath)) {
      void handleFileOpen(image.filePath, undefined, at)
      return
    }
    handleImageOpen({
      agentId: image.agentId,
      seq: image.seq,
      imageIndex: image.index,
      title: image.title,
    }, at)
  }

  return {
    closingTabKeys,
    busyTabConfirmDialog,
    lastTabConfirmDialog,
    closeTree,
    closeTabTree,
    closeReviewedWorktree,
    captureWorktreeTabReview,
    handleTabSelect,
    handleTabClose,
    closeTabWithAction,
    closeWorktreeTabsKeeping,
    handleFileOpen,
    findArtifactViewer,
    handleArtifactOpen,
    closeArtifactViewerById,
    // `handleImageOpen` is deliberately NOT exported. `handleChatImageOpen` is
    // the entry point, and the file-vs-image decision it makes is the reason
    // this module owns the pair -- a caller that reached the image opener
    // directly would route an image the agent read from disk to a tab that
    // shows the downsample it sent its model.
    handleChatImageOpen,
    setIsTabEditing: (tileId: string, fn: () => boolean): (() => void) => {
      tabEditingByTile.set(tileId, fn)
      return () => {
        // Only if this registration is still the installed one. A tile that
        // remounts registers before the outgoing bar cleans up, and an
        // unconditional delete would then remove the new bar's accessor.
        if (tabEditingByTile.get(tileId) === fn)
          tabEditingByTile.delete(tileId)
      }
    },
    /**
     * Exposed because a rename must survive every automatic focus, not only the
     * two in this module. `TerminalView` consults it before it focuses an xterm:
     * stealing the keyboard there blurs the rename input, which commits and
     * unmounts it, and the user's keystrokes land in the terminal instead.
     */
    isTabEditing,
  }
}
