import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabBusyProbe, TabBusyReason } from './tabBusyProbe'
import type { TabContext } from './tabContext'
import type { useAgentOperations } from './useAgentOperations'
import type { TabCreationCoordinator } from './useTabCreation'
import type { useTerminalOperations } from './useTerminalOperations'
import type { LastTabCloseChoice, LastTabConfirmState } from '~/components/shell/LastTabCloseDialog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { InspectLastTabCloseResponse, TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import type { CrdtOp } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { CloseTabResponse } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { FileNavigationRequest, FileNavigationTarget } from '~/lib/linkFragments'
import type { createChatStore } from '~/stores/chat.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { ArtifactViewMode, FileOpenSource, FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadata, TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch, createSignal } from 'solid-js'
import { userCRDTClient } from '~/api/clients'
import { isWorkerUnreachable } from '~/api/workerErrors'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { summarizeWorktreeCloses, warnWorktreeUnreachable, worktreeRemovalToast } from '~/components/shell/closeResultToast'
import { closeTabOnWorker } from '~/components/shell/closeTabOnWorker'
import { getTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedPushOutcome, ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition } from '~/generated/proto/leapmux/v1/git_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { guardedTabCloseBatch, planTabClose } from '~/lib/crdt/tabHierarchy'
import { isAbsolute } from '~/lib/paths'
import { artifactTabPayload, fileTabPayload, imageTabPayload } from '~/lib/tabPayload'
import { MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { descendantAgentTabs, isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isPayloadBackedTabType } from '~/stores/tab.types'
import { emitRemoveTab, hasLiveTabRecord, removeArtifactTabConfirmed } from '~/stores/tabOps'
import { encodeFileViewMode } from '~/stores/tabPresentation'
import { closeCheckoutKey } from './CloseTabTreeDialog'
import { focusTile, removeEmptyFloatingWindow } from './tileLifecycle'
import { isDefinitiveTabCreationError } from './useTabCreation'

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
  busyProbe: Pick<TabBusyProbe, 'probe' | 'probeMany'>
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
  interface StructuralClose {
    target: { case: 'nodeId' | 'floatingWindowId', value: string }
    ops: CrdtOp[]
    onMove?: (() => void) | undefined
  }

  interface ActiveCloseTree {
    review: CloseTabTreeReview
    confirm: (selected: ReadonlySet<string>) => Promise<string | undefined>
    push: (row: CloseCheckout, selected: TabCloseReviewedPush) => Promise<string>
    cancel: () => void
    move?: (() => void) | undefined
  }

  const [closeTree, setCloseTree] = createSignal<ActiveCloseTree | null>(null)
  let closeTreeInFlight = false

  function topologyTabs(topology: ReturnType<typeof planTabClose>) {
    return [
      ...topology.ordinary,
      ...topology.native,
    ].flatMap((record) => {
      const tab = view.getById(record.tabType, record.tabId)
      return tab
        ? [tab]
        : []
    })
  }

  function affectedWorktreeTabs(seeds: readonly Tab[]): Tab[] {
    const state = getCRDTBridge()?.confirmedState?.()
    return state
      ? topologyTabs(planTabClose(state, seeds.map(tab => tab.id), true))
      : [...seeds]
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
          if (item.errorHint)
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
      hints,
    }
  }

  async function commitTabTopology(
    topology: ReturnType<typeof planTabClose>,
    tabs: readonly Tab[],
    structure?: StructuralClose,
    action: WorktreeAction = WorktreeAction.KEEP,
    physical: readonly Tab[] = tabs,
  ) {
    const bridge = getCRDTBridge()
    if (!bridge?.commit)
      return { status: 'unavailable' as const, error: 'The workspace is not ready to close these tabs.' }
    const batch = guardedTabCloseBatch(
      ctxFromBridge(bridge),
      topology,
      structure?.ops ?? [],
      structure
        ? [
            {
              target: structure.target,
              physicalTabs: physical.map(tab => ({ tabType: tab.type, tabId: tab.id })),
            },
          ]
        : [],
    )
    const response = await bridge.commit(batch)
    if (response.kind !== 'committed') {
      return {
        status: response.kind,
        error: response.kind === 'rejected'
          ? 'The tab set or layout changed. Review the tabs again.'
          : 'The Hub could not confirm this close. Check the current workspace tabs.',
      }
    }
    const ordinary = new Set(topology.ordinary.map(tab => tab.tabId))
    const results = await Promise.all(tabs.map(async (tab) => {
      if (!ordinary.has(tab.id)) {
        if (tab.type === TabType.AGENT)
          agentOps.retireAgentTabLocally(tab.id)
        return [tab.id, undefined] as const
      }
      try {
        return [tab.id, await closeTabWithAction(tab, action, true)] as const
      }
      catch {
        return [tab.id, undefined] as const
      }
    }))
    return {
      status: 'committed' as const,
      results: new Map(results),
    }
  }

  async function closeTabTree(seeds: readonly Tab[], structure?: StructuralClose, forceReview = false): Promise<boolean> {
    if (closeTreeInFlight)
      return false
    closeTreeInFlight = true
    try {
      return await reviewTabTreeClose(seeds, structure, forceReview)
    }
    finally {
      closeTreeInFlight = false
    }
  }

  async function reviewTabTreeClose(seeds: readonly Tab[], structure: StructuralClose | undefined, forceReview: boolean): Promise<boolean> {
    const state = getCRDTBridge()?.confirmedState?.() ?? getCRDTBridge()?.speculativeState()
    if (!state)
      return false
    const seedIDs = seeds.map(tab => tab.id)
    let topology = planTabClose(state, seedIDs, !structure)
    let tabs = topologyTabs(topology)
    let ordinary = tabs.filter(tab => tab.parentTabId !== undefined)
    if (!forceReview && tabs.length === 0 && structure) {
      const result = await commitTabTopology(topology, tabs, structure, WorktreeAction.KEEP, seeds)
      if (result.error)
        showWarnToast(result.error)
      return result.error === undefined
    }
    const buildReview = async () => {
      const [busy, checkoutSet] = await Promise.all([
        opts.busyProbe.probeMany(ordinary),
        inspectCheckoutSet(ordinary, true),
      ])
      return { tabs, busy, ...checkoutSet }
    }
    const initialReview = await buildReview()
    const fingerprint = (row: CloseCheckout) => JSON.stringify([
      closeCheckoutKey(row),
      row.review.worktreeId,
      row.review.branchName,
      row.review.gitState,
      row.review.disposition,
      row.review.tabs.map(tab => tab.tabId).sort(),
    ])
    return await new Promise<boolean>((resolve) => {
      const updateReview = (next: Awaited<ReturnType<typeof inspectCheckoutSet>>) => {
        setCloseTree(current => current && ({
          ...current,
          review: {
            ...current.review,
            ...next,
          },
        }))
      }
      setCloseTree({
        review: initialReview,
        cancel: () => {
          setCloseTree(null)
          resolve(false)
        },
        ...(structure?.onMove
          ? {
              move: () => {
                setCloseTree(null)
                structure.onMove?.()
                resolve(false)
              },
            }
          : {}),
        push: async (row, selection) => {
          let message: string
          try {
            const result = await workerGit.pushBranch(row.workerId, {
              workingDir: selection.workingDir,
              reviewedPushSelectionId: selection.selectionId,
            })
            message = result.reviewedOutcome === ReviewedPushOutcome.CONFIRMED
              ? 'Pushed the reviewed commit.'
              : result.reviewedErrorHint || 'The remote update could not be confirmed. Review it before retrying.'
          }
          catch {
            message = 'The remote update could not be confirmed. Review it before retrying.'
          }
          const refreshed = await inspectCheckoutSet(ordinary, true)
          const replacement = refreshed.checkouts.find(candidate => closeCheckoutKey(candidate) === closeCheckoutKey(row))
          setCloseTree(current => current && ({
            ...current,
            review: {
              ...current.review,
              checkouts: current.review.checkouts.flatMap((candidate) => {
                if (candidate !== row)
                  return [candidate]
                return replacement
                  ? [replacement]
                  : []
              }),
              hints: refreshed.hints,
            },
          }))
          return message
        },
        confirm: async (selected) => {
          const review = closeTree()?.review
          if (!review)
            return 'The close confirmation is no longer available.'
          const removals = review.checkouts.filter(row => selected.has(closeCheckoutKey(row)))
          const current = await inspectCheckoutSet(ordinary, false)
          if (removals.some(row => !current.checkouts.some(next => fingerprint(next) === fingerprint(row)))) {
            updateReview(await inspectCheckoutSet(ordinary, true))
            return 'The checkout review changed. Confirm the new checkout choices.'
          }
          for (const row of removals) {
            try {
              const result = await workerGit.inspectWorktreeRemoval(row.workerId, {
                path: row.review.checkoutPath,
                removalSelectionId: row.review.removalSelectionId,
              })
              if (result.blockedReason) {
                updateReview(await inspectCheckoutSet(ordinary, true))
                return result.blockedReason
              }
            }
            catch {
              return `The Worker could not verify ${row.review.checkoutPath}. Review it again or keep it on disk.`
            }
          }
          const outcome = await commitTabTopology(topology, tabs, structure, WorktreeAction.KEEP, seeds)
          if (outcome.status === 'rejected' && !structure) {
            const fresh = getCRDTBridge()?.confirmedState?.()
            if (fresh) {
              topology = planTabClose(fresh, seedIDs, true)
              tabs = topologyTabs(topology)
              ordinary = tabs.filter(tab => tab.parentTabId !== undefined)
              if (tabs.length === 0) {
                setCloseTree(null)
                showWarnToast(outcome.error)
                resolve(false)
                return undefined
              }
              const updatedReview = await buildReview()
              setCloseTree(current => current && ({ ...current, review: updatedReview }))
            }
            return outcome.error
          }
          if (outcome.error) {
            setCloseTree(null)
            showWarnToast(outcome.error)
            resolve(false)
            return undefined
          }
          setCloseTree(null)
          for (const row of removals) {
            if (!row.review.tabs.length || row.review.tabs.some(tab =>
              outcome.results?.get(tab.tabId)?.teardownState !== TabTeardownState.CONFIRMED,
            )) {
              showWarnToast(`Tabs closed. Worker cleanup is pending for ${row.review.checkoutPath}.`)
              continue
            }
            try {
              const result = await workerGit.removeGitWorktree(row.workerId, {
                path: row.review.checkoutPath,
                removalSelectionId: row.review.removalSelectionId,
                force: false,
                deleteBranch: false,
              })
              if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.CONFIRMED)
                showInfoToast(`Deleted worktree ${row.review.checkoutPath}. The branch is available.`)
              else
                showWarnToast(`${row.review.checkoutPath} · ${result.reviewedErrorHint || 'Worktree removal could not be confirmed.'}`)
              if (result.cleanupWarning)
                showWarnToast(result.cleanupWarning)
            }
            catch {
              showWarnToast(`Tabs closed. Worktree removal could not be confirmed for ${row.review.checkoutPath}.`)
            }
          }
          resolve(true)
          return undefined
        },
      })
    })
  }

  function reviewedWorktreeTabs(seeds: readonly Tab[], reviewed?: readonly Tab[]) {
    const state = getCRDTBridge()?.confirmedState?.() ?? getCRDTBridge()?.speculativeState()
    if (!state)
      return undefined
    const topology = planTabClose(state, seeds.map(tab => tab.id), true)
    const closing = topologyTabs(topology)
    if (reviewed) {
      const reviewedKeys = new Set(reviewed.map(tabKey))
      if (closing.length !== reviewedKeys.size || closing.some(tab => !reviewedKeys.has(tabKey(tab)))) {
        showWarnToast('The tabs affected by this checkout changed. Reopen the dialog to review them.')
        return undefined
      }
    }
    return { topology, closing }
  }

  const closeWorktreeTabsKeeping = async (seeds: readonly Tab[], reviewed?: readonly Tab[]): Promise<boolean> => {
    const plan = reviewedWorktreeTabs(seeds, reviewed)
    if (!plan)
      return false
    const outcome = await commitTabTopology(plan.topology, plan.closing)
    if (outcome.error) {
      showWarnToast(outcome.error)
      return false
    }
    showInfoToast('Tabs closed. Worktree kept on disk.')
    return true
  }

  const closeReviewedWorktree = async (tabs: readonly Tab[], workerId: string, path: string, selectionId: string, reviewedTabs?: readonly Tab[]): Promise<boolean> => {
    const plan = reviewedWorktreeTabs(tabs, reviewedTabs)
    if (!plan)
      return false
    const { topology, closing } = plan
    if (topology.ordinary.length > 0) {
      const review = await inspectCheckoutSet(closing.filter(tab => tab.parentTabId !== undefined), false)
      const checkout = review.checkouts.find(row => row.workerId === workerId && row.review.checkoutPath === path)
      if (!checkout || checkout.review.disposition === TabCloseCheckoutDisposition.STILL_IN_USE
        || checkout.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED) {
        showWarnToast('The Worker could not confirm the checkout and all of its tabs.')
        return false
      }
      const outcome = await commitTabTopology(topology, closing)
      if (outcome.error) {
        showWarnToast(outcome.error)
        return false
      }
      if (!checkout.review.tabs.length || checkout.review.tabs.some(tab =>
        outcome.results?.get(tab.tabId)?.teardownState !== TabTeardownState.CONFIRMED,
      )) {
        showWarnToast(`Tabs closed. Worker cleanup is pending for ${path}.`)
        return true
      }
    }
    if (topology.ordinary.length === 0 && closing.length > 0) {
      const outcome = await commitTabTopology(topology, closing)
      if (outcome.error) {
        showWarnToast(outcome.error)
        return false
      }
    }
    try {
      const result = await workerGit.removeGitWorktree(workerId, { path, removalSelectionId: selectionId })
      if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.CONFIRMED)
        showInfoToast(`Deleted worktree ${path}. The branch is available.`)
      else
        showWarnToast(`${path} · ${result.reviewedErrorHint || 'Worktree removal could not be confirmed.'}`)
      if (result.cleanupWarning)
        showWarnToast(result.cleanupWarning)
    }
    catch {
      showWarnToast(`Worktree removal could not be confirmed for ${path}.`)
    }
    return true
  }

  const handleTabClose = async (tab: Tab, closeOpts?: { skipBusyConfirm?: boolean }): Promise<boolean> => {
    const bridge = getCRDTBridge()
    const state = bridge?.commit
      ? bridge.speculativeState()
      : undefined
    const topology = state
      ? planTabClose(state, [tab.id], true)
      : undefined
    if (topology && topology.ordinary.length > 1)
      return await closeTabTree([tab])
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
    // A subagent (child) tab close is UI-only: the worker treats CloseTab of
    // a child agent as tab-close-only (no teardown, no closed_at), so skip the
    // inspect/worktree prompt entirely and commit KEEP. Transcript + registry
    // survive; the tab can be revived (Part 5b).
    if (topology && isSubagentTab(tab)) {
      const result = await commitTabTopology(topology, [tab])
      if (result.error)
        showWarnToast(result.error)
      return result.error === undefined
    }
    if (isSubagentTab(tab)) {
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
      if (outcome.error) {
        showWarnToast(outcome.error)
      }
      else if (worktreeAction === WorktreeAction.REMOVE) {
        const message = worktreeRemovalToast(summarizeWorktreeCloses([
          outcome.results?.get(tab.id),
        ]), trackedAtInspect)
        if (message)
          showInfoToast(message)
      }
      return outcome.error === undefined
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
    presentation?: MessageInitShape<typeof TabPresentationSchema>
    origin?: { workspaceId: string, tileId: string }
  }) => {
    const workspaceId = open.origin?.workspaceId ?? open.workspaceId ?? getActiveWorkspaceId() ?? ''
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
    const completion = opts.creation.registerPayload({
      workspaceId,
      workerId: open.workerId,
      parentTabId: open.parentTabId,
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
      onError: (error) => {
        if (isDefinitiveTabCreationError(error))
          payloadOpenPatches.delete(key)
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
      .finally(() => pendingPayloadOpens.delete(key))
    pendingPayloadOpens.set(key, { attempt, completion })
    return completion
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
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return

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

    const existingTab = view.forWorkspace(at?.workspaceId ?? getActiveWorkspaceId() ?? '').find(
      (t): t is FileTab => t.type === TabType.FILE && t.filePath === path && t.workerId === ctx.workerId
        && (!at?.parentTabId || (t.parentTabId === at.parentTabId && t.workingDir === ctx.workingDir
          && t.fileViewMode === fileViewMode && t.fileDiffBase === fileDiffBase)),
    )
    if (existingTab) {
      batch(() => {
        selection.setActive(existingTab)
        // Focus follows, for the same reason `handleTabSelect` does it: without
        // it, the editor pane, `getCurrentTabContext` and the git-status gate all
        // keep answering for the FOCUSED tile's tab while the file the user just
        // clicked merely fronts in some other tile's strip. It also makes the two
        // branches of this function agree. Creation completion also selects the
        // canonical tab and focuses its tile.
        if (existingTab.tileId)
          focusTile(layoutStore, floatingWindowStore, existingTab.tileId, existingTab.workspaceId)
        if (nextTarget !== undefined)
          opts.metadata.patch(existingTab.id, fileTargetMetadataPatch(nextTarget, existingTab.fileViewMode))
      })
      return
    }

    persistPayloadTab({
      key: path,
      workerId: ctx.workerId,
      parentTabId: at?.parentTabId,
      workspaceId: at?.workspaceId,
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
    })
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

    persistPayloadTab({
      key: JSON.stringify([
        image.agentId,
        String(image.seq),
        image.imageIndex,
      ]),
      workerId: ctx.workerId,
      payload: imageTabPayload({ ...image, workingDir: ctx.workingDir }),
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
      handleFileOpen(image.filePath, undefined, at)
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
    affectedWorktreeTabs,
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
