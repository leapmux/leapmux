import type { MessageInitShape } from '@bufbuild/protobuf'
import type { NewTabTarget } from './AppShellDialogs'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { TabBusyProbe, TabBusyReason } from './tabBusyProbe'
import type { CommitTabTopologyDeps } from './tabCloseTopology'
import type { TabContext } from './tabContext'
import type { useAgentOperations } from './useAgentOperations'
import type { PayloadOpenOrigin, TabCreationCoordinator } from './useTabCreation'
import type { useTerminalOperations } from './useTerminalOperations'
import type { NewBrowserTabChoice } from '~/components/browser/NewBrowserTabDialog'
import type { WorktreeCloseChoice } from '~/components/shell/closeTabOnWorker'
import type { LastTabCloseChoice, LastTabConfirmState } from '~/components/shell/LastTabCloseDialog'
import type { InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { BrowserArtifactDocumentSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { createChatStore } from '~/stores/chat.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch, createSignal } from 'solid-js'
import { userCRDTClient } from '~/api/clients'
import { isWorkerUnreachable } from '~/api/workerErrors'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { reportWorktreeRemoval, warnWorktreeUnreachable } from '~/components/shell/closeResultToast'
import { closeTabOnWorker, KEEP_WORKTREE } from '~/components/shell/closeTabOnWorker'
import { getTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { getCRDTBridge } from '~/lib/crdt/bridge'
import { planTabClose } from '~/lib/crdt/tabHierarchy'
import { claimSoftKeyboardTransfer, isCoarsePointerDevice, isSoftKeyboardVisible, primeSoftKeyboardForFocusTransfer } from '~/lib/softKeyboard'
import { browserTabPayload } from '~/lib/tabPayload'
import { MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { descendantAgentTabs, isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isPayloadBackedTabType } from '~/stores/tab.types'
import { emitRemoveTab, hasLiveTabRecord, removeArtifactTabConfirmed } from '~/stores/tabOps'
import { commitTabTopology, refreshCloseState } from './tabCloseTopology'
import { focusTile, removeEmptyFloatingWindow } from './tileLifecycle'
import { usePayloadTabOpen } from './usePayloadTabOpen'
import { useTabTreeClose } from './useTabTreeClose'
import { useWorktreeCloseReview } from './useWorktreeCloseReview'

export type { ActiveCloseTree, StructuralClose, StructuralClosePlan, WorktreeTabReview } from './tabCloseTopology'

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
   * Tri-state liveness for the DESTRUCTIVE close path: `false` only when the
   * worker list positively reports the worker offline, `undefined` when it has
   * not mentioned it. Named for the state, not as an `is*` predicate, because the
   * sidebar carries a same-shaped but fail-OPEN `isWorkerKnownOnline` and the two
   * are structurally assignable -- so the names are what keep a fail-open boolean
   * from reaching the path that retires a tab.
   */
  workerOnlineState: (workerId: string) => boolean | undefined
  /**
   * The Workers of the account that the hub reports online. With more than one,
   * a new Browser tab asks where it runs (see `requestBrowserOpen`).
   */
  onlineWorkerIds: () => readonly string[]
  /** Answers "would closing this tab interrupt running work". */
  busyProbe: Pick<TabBusyProbe, 'probe' | 'checkMany'>
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  onArchivedPreview?: ((preview: ArchivedPreviewState) => void) | undefined
  onFocusExistingTab?: (() => void) | undefined
}

/** A Browser tab to open: where its browser runs, and what it opens. */
export type BrowserOpen
  = | {
    /** The Worker that runs the browser. */
    hostWorkerId: string
    /**
     * The working directory of the tab on the host Worker, which places the tab
     * in the sidebar and decides the worktree that its close inspects. Empty when
     * none applies, as for a host other than the target's Worker.
     */
    workingDir: string
    /** Standard online browser tab (default). */
    offline?: false
    /**
     * The Worker whose network carries the tab's connections. Empty, absent, or
     * the host itself means the host's own network.
     */
    networkWorkerId?: string
    /** The URL that the tab opens; empty or absent opens about:blank. */
    url?: string
    initialDocument?: never
  }
  | {
    /** The Worker that runs the browser. */
    hostWorkerId: string
    /**
     * The working directory of the tab on the host Worker, which places the tab
     * in the sidebar and decides the worktree that its close inspects. Empty when
     * none applies, as for a host other than the target's Worker.
     */
    workingDir: string
    /** Hermetic offline mode (no external/LAN/loopback network access). */
    offline: true
    /** Initial HTML/SVG artifact document staged on tab creation. */
    initialDocument?: MessageInitShape<typeof BrowserArtifactDocumentSchema>
    url?: never
    networkWorkerId?: never
  }

/** Where the New browser tab dialog starts: the target of the Browser item. */
export interface NewBrowserTabDialogState {
  hostWorkerId: string
  /** The target's working directory, which applies on `hostWorkerId` only. */
  workingDir: string
  origin: PayloadOpenOrigin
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
  // Keyed as well: another target remounts the dialog.
  const newBrowserTabDialog = createDialogState<NewBrowserTabDialogState>()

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
      // Focus synchronously inside the tap or click gesture so mobile browsers
      // raise the soft keyboard immediately when opening a terminal tab. When
      // the terminal is not mounted yet (for example, a cross-workspace switch),
      // prime a focus bridge so TerminalContainer can transfer focus once mounted.
      let focusedSynchronously = false
      let cancelSoftKeyboard: (() => void) | undefined
      if (!isTabEditing()) {
        const instance = getTerminalInstance(tab.id)
        const sameWorkspace = !tab.workspaceId || tab.workspaceId === getActiveWorkspaceId()
        if (sameWorkspace && instance && instance.terminal.element?.isConnected) {
          if (
            isCoarsePointerDevice()
            && !isSoftKeyboardVisible()
            && instance.terminal.textarea
            && document.activeElement === instance.terminal.textarea
          ) {
            instance.terminal.textarea.blur()
          }
          instance.terminal.focus()
          focusedSynchronously = true
        }
        else {
          cancelSoftKeyboard = primeSoftKeyboardForFocusTransfer()
        }
      }
      requestAnimationFrame(() => {
        if (isTabEditing()) {
          cancelSoftKeyboard?.()
          return
        }
        if (!focusedSynchronously) {
          const instance = getTerminalInstance(tab.id)
          if (instance && !claimSoftKeyboardTransfer(() => instance.terminal.focus()))
            instance.terminal.focus()
        }
        cancelSoftKeyboard?.()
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

  const closeArtifactTab = async (tab: Tab, layoutCommitted = false): Promise<void> => {
    if (layoutCommitted && tab.tileId) {
      try {
        if (tab.workspaceId === getActiveWorkspaceId())
          migrateFocusAfterTabClose(tab.tileId)
        removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
      }
      catch (error) {
        showWarnToastWithLoggedCause('The viewer closed, but its layout could not be updated.', error)
      }
    }
    if (!tab.workerId)
      throw new Error('The artifact viewer has no hosting Worker.')
    const committed = !layoutCommitted && hasLiveTabRecord(tab.id)
      ? await removeArtifactTabConfirmed(tab.id)
      : undefined
    if (!committed) {
      // A sibling client or a parent close batch can tombstone the viewer before
      // this helper runs. Confirm the exact close against the durable viewer record.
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
  const closeTabWithAction = (tab: Tab, worktree: WorktreeCloseChoice, layoutCommitted = false): Promise<TabCloseOutcome | undefined> => {
    if (tab.type === TabType.ARTIFACT)
      return closeArtifactTab(tab, layoutCommitted).then(() => undefined)
    // A tab in a workspace that is not the one on screen (DeleteBranchDialog
    // opened on another workspace's branch row) closes through the SAME ladder
    // as any other. Only the two trailing layout steps are skipped, because
    // migrateFocusAfterTabClose / removeEmptyFloatingWindowForTile operate on
    // the ACTIVE layout and this tab's tileId belongs to an inactive workspace.
    const closesInactiveWorkspace = ownerWorkspaceFor(tab) !== null

    let closeResult: Promise<TabCloseOutcome | undefined>
    if (tab.type === TabType.AGENT) {
      closeResult = layoutCommitted
        ? agentOps.handleAgentClose(tab.id, worktree, tab.workerId ?? '')
        : agentOps.handleAgentClose(tab.id, worktree)
    }
    else if (tab.type === TabType.TERMINAL) {
      closeResult = layoutCommitted
        ? termOps.handleTerminalClose(tab.id, worktree, tab.workerId ?? '')
        : termOps.handleTerminalClose(tab.id, worktree)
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
      closeResult = closeTabOnWorker(tab.workerId ?? '', tab, worktree, 'Failed to close tab')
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

  const topologyDeps: CommitTabTopologyDeps = {
    view,
    layoutStore,
    floatingWindowStore,
    retireAgentTabLocally: agentId => agentOps.retireAgentTabLocally(agentId),
    ownerWorkspaceFor,
    migrateFocusAfterTabClose,
    closeTabWithAction,
  }

  const treeClose = useTabTreeClose({
    ...topologyDeps,
    busyProbe: opts.busyProbe,
    addClosingTabKey,
    removeClosingTabKey,
  })

  const worktreeClose = useWorktreeCloseReview(topologyDeps)

  const payloadOpen = usePayloadTabOpen({
    creation: opts.creation,
    view,
    metadata: opts.metadata,
    selection,
    layoutStore,
    floatingWindowStore,
    getCurrentTabContext,
    getActiveWorkspaceId,
    isWorkspaceArchived: opts.isWorkspaceArchived,
    onArchivedPreview: opts.onArchivedPreview,
    onFocusExistingTab: opts.onFocusExistingTab,
  })

  /**
   * Close a tab. Returns true on success, false if the user cancelled the
   * last-tab/worktree confirmation prompt or an error aborted the close.
   * Auto-removes the parent floating window if this close empties it.
   *
   * The same flow applies to AGENT, TERMINAL, and FILE tabs: ask the
   * worker via inspectLastTabClose whether closing this tab would
   * empty its worktree (or its non-worktree branch with pending git
   * state), surface the confirmation dialog when needed, and dispatch
   * to closeTabWithAction with the user-chosen WorktreeCloseChoice. The
   * worker mirrors the symmetry server-side via closeTabCommon, so a
   * FILE-only worktree close goes through the same `git worktree
   * remove` pipeline as an AGENT- or TERMINAL-only one.
   */
  const handleTabClose = async (tab: Tab, closeOpts?: { skipBusyConfirm?: boolean }): Promise<boolean> => {
    const bridge = getCRDTBridge()
    const state = bridge?.commit
      ? bridge.speculativeState()
      : undefined
    const topology = state
      ? planTabClose(state, [tab.id], true)
      : undefined
    if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) !== true && await treeClose.workerMissing(tab.workerId))
      return treeClose.reviewLostWorkerTab(tab)
    if (topology && topology.ordinary.length > 1)
      return treeClose.closeTabTree([tab])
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
    if (tab.type === TabType.IMAGE || tab.type === TabType.ARTIFACTS) {
      addClosingTabKey(key)
      try {
        await closeTabWithAction(tab, KEEP_WORKTREE)
        return true
      }
      finally {
        removeClosingTabKey(key)
      }
    }
    const record = state?.tabs[tab.id]
    if (state && record?.nativeRootAgentId?.value)
      return treeClose.closeNativeView(tab, record, state)
    if (!topology && isSubagentTab(tab)) {
      addClosingTabKey(key)
      try {
        // Its own subagents go with it, for the same reason a root's do.
        closeSubagentTabsUnder(tab)
        await closeTabWithAction(tab, KEEP_WORKTREE)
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
    let worktree: WorktreeCloseChoice = KEEP_WORKTREE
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
        if (choice.kind === 'cancel') {
          return false
        }
        if (choice.kind === 'schedule-delete') {
          worktree = {
            action: WorktreeAction.REMOVE,
            expectedHeadCommit: choice.expectedHeadCommit,
            force: choice.force,
            reviewedForceReasons: choice.reviewedForceReasons,
          }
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
      if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) === true && await treeClose.workerMissing(tab.workerId))
        return treeClose.reviewLostWorkerTab(tab)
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
      warnWorktreeUnreachable(worktree.action)
      worktree = KEEP_WORKTREE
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
      const outcome = await commitTabTopology(topologyDeps, topology, [tab, ...accompanying], undefined, worktree)
      if (outcome.status === 'stale') {
        const fresh = await refreshCloseState([tab.workspaceId])
        if (!fresh) {
          showWarnToast('The Hub could not check the current tab set. Try closing the tab again.')
          return false
        }
        return treeClose.closeTabTree([tab], undefined, true, fresh)
      }
      if (outcome.status !== 'committed') {
        showWarnToast(outcome.error)
        return false
      }
      if (worktree.action === WorktreeAction.REMOVE)
        reportWorktreeRemoval(await outcome.results.get(tab.id), trackedAtInspect)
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
    const closing = Promise.resolve().then(() => closeTabWithAction(tab, worktree))
    if (worktree.action === WorktreeAction.REMOVE) {
      void closing
        .then(result => reportWorktreeRemoval(result, trackedAtInspect))
        .catch(err => showWarnToast('Failed to close tab', err))
    }
    return true
  }

  /** Where `requestBrowserOpen` runs the browser; see that function. */
  const browserOpenContext = (target: NewTabTarget | undefined): { workerId: string, workingDir: string } => {
    if (target?.workerId)
      return { workerId: target.workerId, workingDir: target.workingDir ?? '' }
    const current = getCurrentTabContext()
    if (current.workerId)
      return { workerId: current.workerId, workingDir: current.workingDir }
    const recent = view.mruOrder(getActiveWorkspaceId() ?? '').find(tab => tab.workerId)
    return {
      workerId: recent?.workerId ?? '',
      workingDir: recent?.workingDir ?? '',
    }
  }

  /**
   * Open a Browser tab on `open.hostWorkerId`, after the selected tab of the
   * focused tile.
   *
   * The payload states no owner: the Worker records the caller's tab as the
   * owner, and a user's open has none, so the tab starts under the user's
   * control. A network Worker that is the host itself states no route, which
   * the Worker requires. Repeated clicks while the open is pending share one
   * attempt, as they do for a file.
   */
  const handleBrowserOpen = (open: BrowserOpen, origin?: PayloadOpenOrigin) => {
    if (!open.hostWorkerId) {
      showWarnToast('Cannot open a browser tab: no Worker was chosen to run it.')
      return
    }
    const isOffline = open.offline === true
    const url = isOffline
      ? ''
      : (open.url || 'about:blank')
    const networkWorkerId = isOffline || open.networkWorkerId === open.hostWorkerId
      ? ''
      : open.networkWorkerId ?? ''
    const initialDocument = isOffline
      ? open.initialDocument
      : undefined
    const docSource = initialDocument?.source
    const inlineMediaType = docSource?.case === 'inline'
      ? docSource.value.mediaType ?? ''
      : ''
    const docKey = initialDocument
      ? (docSource?.case === 'address' && docSource.value.ref
          ? `${docSource.value.ref.artifactId ?? ''}:${docSource.value.ref.revisionId ?? ''}`
          : `${inlineMediaType}:${initialDocument.title ?? ''}`)
      : undefined
    const key = isOffline
      ? JSON.stringify([
          url,
          networkWorkerId,
          true,
          docKey ?? '',
        ])
      : JSON.stringify([url, networkWorkerId])
    payloadOpen.persistPayloadTab({
      key,
      workerId: open.hostWorkerId,
      payload: browserTabPayload({
        url,
        boundAgentId: '',
        workingDir: open.workingDir,
        networkWorkerId,
        ...(isOffline
          ? { offline: true }
          : {}),
        ...(initialDocument !== undefined
          ? { initialDocument }
          : {}),
      }),
      label: 'Cannot open a browser tab',
      origin,
    })
  }

  /**
   * Open the Browser tab that the New browser tab dialog chose. The target's
   * working directory is a path on its own Worker, so a tab that runs on
   * another Worker gets none.
   */
  const openBrowserFromDialog = (state: NewBrowserTabDialogState, choice: NewBrowserTabChoice) => {
    handleBrowserOpen({
      ...choice,
      workingDir: choice.hostWorkerId === state.hostWorkerId
        ? state.workingDir
        : '',
    }, state.origin)
  }

  /**
   * The Browser item of a new-tab menu: open a Browser tab at once, or the New
   * browser tab dialog when there is a choice to make. The dialog shows when
   * the account has more than one online Worker, so the user chooses where the
   * browser runs and whose network it reaches.
   *
   * `target` says WHERE the browser runs by default, as it does for a new agent
   * or terminal: the branch and repository menus pass their checkout, and the
   * tab bar and the empty tile omit it. Without one the tab follows the current
   * tab context, then the most recently used tab of the active workspace. In
   * an empty workspace it uses the first online Worker.
   */
  const requestBrowserOpen = (target?: NewTabTarget) => {
    const ctx = browserOpenContext(target)
    const onlineWorkerIds = opts.onlineWorkerIds()
    const hostWorkerId = ctx.workerId || onlineWorkerIds[0]
    if (!hostWorkerId) {
      showWarnToast('Cannot open a browser tab: no Worker is online.')
      return
    }
    let origin: PayloadOpenOrigin | undefined
    try {
      origin = opts.creation.capturePayloadOpenOrigin(getActiveWorkspaceId() ?? '')
    }
    catch (error) {
      showWarnToast('Cannot open a browser tab', error)
      return
    }
    if (!origin)
      return
    const dialog: NewBrowserTabDialogState = { hostWorkerId, workingDir: ctx.workingDir, origin }
    if (onlineWorkerIds.length > 1) {
      newBrowserTabDialog.open(dialog)
      return
    }
    handleBrowserOpen({ hostWorkerId, workingDir: ctx.workingDir }, origin)
  }

  return {
    closingTabKeys,
    busyTabConfirmDialog,
    lastTabConfirmDialog,
    closeTree: treeClose.closeTree,
    closeTabTree: treeClose.closeTabTree,
    closeReviewedWorktree: worktreeClose.closeReviewedWorktree,
    captureWorktreeTabReview: worktreeClose.captureWorktreeTabReview,
    newBrowserTabDialog,
    handleTabSelect,
    handleTabClose,
    closeTabWithAction,
    closeWorktreeTabsKeeping: worktreeClose.closeWorktreeTabsKeeping,
    handleFileOpen: payloadOpen.handleFileOpen,
    findArtifactViewer: payloadOpen.findArtifactViewer,
    handleArtifactOpen: payloadOpen.handleArtifactOpen,
    handleOpenArtifactsLibrary: payloadOpen.handleOpenArtifactsLibrary,
    closeArtifactViewerById,
    // `handleImageOpen` is deliberately NOT exported. `handleChatImageOpen` is
    // the entry point, and the file-vs-image decision it makes is the reason
    // this module owns the pair -- a caller that reached the image opener
    // directly would route an image the agent read from disk to a tab that
    // shows the downsample it sent its model.
    handleChatImageOpen: payloadOpen.handleChatImageOpen,
    requestBrowserOpen,
    handleBrowserOpen,
    openBrowserFromDialog,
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
