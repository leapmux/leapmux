import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { TabBusyProbe, TabBusyReason } from './tabBusyProbe'
import type { TabContext } from './tabContext'
import type { useAgentOperations } from './useAgentOperations'
import type { TabCreationCoordinator } from './useTabCreation'
import type { useTerminalOperations } from './useTerminalOperations'
import type { WorktreeCloseSummary } from '~/components/shell/closeResultToast'
import type { LastTabCloseChoice, LastTabConfirmState } from '~/components/shell/LastTabCloseDialog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { TabPresentationSchema } from '~/generated/proto/leapmux/v1/tab_creation_pb'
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
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { isAbsolute } from '~/lib/paths'
import { artifactTabPayload, fileTabPayload, imageTabPayload } from '~/lib/tabPayload'
import { MAX_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { descendantAgentTabs, isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isPayloadBackedTabType } from '~/stores/tab.types'
import { emitRemoveTab, hasLiveTabRecord, removeArtifactTabConfirmed } from '~/stores/tabOps'
import { encodeFileViewMode } from '~/stores/tabPresentation'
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
  const closeTabWithAction = (tab: Tab, worktreeAction: WorktreeAction): Promise<CloseTabResponse | undefined> => {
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
      closeResult = agentOps.handleAgentClose(tab.id, worktreeAction)
    }
    else if (tab.type === TabType.TERMINAL) {
      closeResult = termOps.handleTerminalClose(tab.id, worktreeAction)
    }
    else if (isPayloadBackedTabType(tab.type)) {
      // Mirrors handleAgentClose / handleTerminalClose: sync local
      // cleanup first so the tab disappears immediately, then the
      // fire-and-forget worker RPC. The worker drives closeTabCommon
      // server-side, so worktreeAction REMOVE actually removes the
      // worktree from disk once no other tabs reference it — matching
      // the AGENT / TERMINAL last-close behavior.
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

  /**
   * Close every tab in a worktree branch group with WorktreeAction.REMOVE
   * and report what actually happened to the worktree. Drives the
   * DeleteBranchDialog worktree path: it fires all the per-tab closes
   * (sync local cleanup happens immediately), awaits their results, and
   * folds the per-close WorktreeRemovalOutcome into one summary so the
   * dialog can toast the truth instead of optimistically assuming
   * removal.
   *
   * Per-tab close failures already surface their own warn toast via
   * `toastCloseFailure` inside the close helpers (that's the worktree
   * path + stderr the user needs for manual cleanup); this returns the
   * aggregate so the caller only adds the POSITIVE outcome message.
   */
  const closeWorktreeTabs = async (tabs: readonly Tab[], action: WorktreeAction): Promise<WorktreeCloseSummary> => {
    const results = await Promise.all(
      // Isolate each per-tab close. closeTabWithAction runs synchronous
      // store mutations (removeTab, focus migration, floating-window prune)
      // before returning its promise, so a throw there — not just an RPC
      // rejection, which the close helpers already swallow — would reject
      // the whole Promise.all and discard the other tabs' (and the
      // worktree-removal) outcomes, surfacing a misleading "Delete failed".
      // Guard each so one tab's failure can't abort the group.
      tabs.map(tab =>
        Promise.resolve()
          .then(() => closeTabWithAction(tab, action))
          .catch((err) => {
            showWarnToast('Failed to close tab', err)
            return undefined
          }),
      ),
    )
    return summarizeWorktreeCloses(results)
  }

  /**
   * Close a whole branch group and report what happened to its worktree, as a
   * hand-off: it returns at once and the report lands when the closes settle.
   *
   * This lives here, and not in the dialog that asks for it, because the work
   * outlives that dialog. Each agent close stops a subprocess, which takes a
   * 3-second grace before the kill, and `git worktree remove` then deletes the
   * whole directory — seconds on a tree that holds node_modules. The dialog
   * dismisses immediately, so a promise chain rooted in its closure would
   * report against an owner that is already disposed.
   *
   * `trackedAtInspect` is the caller's inspect-time snapshot of whether
   * LeapMux tracked the worktree. worktreeRemovalToast ranks it BELOW every
   * definitive worker outcome, because it can go stale between inspect and
   * confirm.
   */
  const closeWorktreeTabsAndReport = (tabs: readonly Tab[], action: WorktreeAction, trackedAtInspect: boolean): void => {
    void closeWorktreeTabs(tabs, action)
      .then((summary) => {
        // A KEEP close asked for no removal, so there is no removal outcome to
        // report. Say what the user actually chose.
        if (action !== WorktreeAction.REMOVE) {
          showInfoToast('Tabs closed; worktree kept on disk')
          return
        }
        // Toast the REAL outcome. worktreeRemovalToast owns the precedence
        // (ground truth over the stale inspect-time snapshot); null means stay
        // silent because a FAILED close already warned.
        const message = worktreeRemovalToast(summary, trackedAtInspect)
        if (message)
          showInfoToast(message)
      })
      // closeWorktreeTabs guards each per-tab close and folds every failure
      // into its summary, so it should never reject. Keep the handler anyway:
      // a rejection here would otherwise be an unhandled rejection nobody sees.
      .catch(err => showWarnToast('Failed to close the branch group', err))
  }

  /**
   * Close every subagent tab below `tab`, deepest first.
   *
   * A child agent tab is a transcript its parent's provider feeds, and it owns
   * no process of its own -- so once the parent tab is gone there is nothing
   * that can add to it, and the sidebar promotes it to a top-level row claiming
   * a lineage the user can no longer see.
   *
   * LOCAL ONLY: no per-child CloseTab RPC. A child close is UI-only on the
   * worker (`closeAgentTabCommon` returns before any teardown for a row with a
   * parent), and the ONE RPC the clicked tab fires already stamps `closed_at`
   * over the whole subtree, so a call per child would cost one round trip each
   * to do nothing. Each child still gets the full local ladder -- the store
   * reclamation `retireAgentTabLocally` owns, the tombstone, and the two layout
   * steps -- which is what an `emitRemoveTab` on its own would skip.
   *
   * Deepest first, so each tab goes before the one that placed it and the
   * parent's own close is the one that finds the tile empty.
   *
   * Called from the COMMIT phase only, so a cancelled worktree prompt leaves
   * the whole subtree open.
   */
  const closeSubagentTabsUnder = (tab: Tab) => {
    if (tab.type !== TabType.AGENT)
      return
    for (const child of descendantAgentTabs(view.all(), tab.id)) {
      // Isolated per child, for the same reason `closeWorktreeTabs` isolates
      // its own closes: these are synchronous store and layout mutations, and
      // this runs one statement before the CLICKED tab's close. An unguarded
      // throw here would skip that close entirely, leaving the tab the user
      // asked to close on screen with nothing to say why.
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
  const handleTabClose = async (tab: Tab, closeOpts?: { skipBusyConfirm?: boolean }): Promise<boolean> => {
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
    // what the user was told. The Delete branch dialog reports the identical
    // verdict through the identical mapper.
    //
    // Wrapped in Promise.resolve() for the same reason closeWorktreeTabs
    // wraps its own calls: closeTabWithAction runs synchronous store mutations
    // before it returns, so a throw there is not a rejection to catch. The
    // wrapper turns both shapes into one.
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

  interface PayloadOpenIntent {
    artifactViewMode?: ArtifactViewMode | undefined
    fileTarget?: FileNavigationTarget | undefined
    forceWorkingMode?: boolean | undefined
  }
  interface PendingPayloadAttempt {
    committedTabId?: string | undefined
    committedIsCurrent?: (() => boolean) | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
  }

  let fileNavNonce = 0
  const payloadOpenIntents = new Map<string, PayloadOpenIntent>()
  const pendingPayloadOpens = new Map<string, { attempt: PendingPayloadAttempt, completion: Promise<boolean> }>()

  const applyPayloadIntent = (tabId: string, intent: PayloadOpenIntent | undefined) => {
    if (!intent)
      return
    const patch: Partial<TabMetadata> = {}
    if (intent.artifactViewMode !== undefined)
      patch.artifactViewMode = intent.artifactViewMode
    if (intent.fileTarget !== undefined)
      patch.fileTarget = intent.fileTarget
    if (intent.forceWorkingMode)
      patch.fileViewMode = 'working'
    if (Object.keys(patch).length > 0)
      opts.metadata.patch(tabId, patch)
  }

  // Repeated pending clicks share one attempt. Unknown results remain retryable
  // in the AppShell coordinator with the original request and placement, while
  // `payloadOpenIntents` keeps the newest client-local target across retries and
  // post-`onCommitted` / pre-`completion` duplicates without mutating
  // `PreparedTabCreation`.
  const persistPayloadTab = (open: {
    key: string
    workerId: string
    payload: ReturnType<typeof fileTabPayload>
    label: string
    artifactViewMode?: ArtifactViewMode | undefined
    fileTarget?: FileNavigationTarget | undefined
    initialViewMode?: FileTab['fileViewMode'] | undefined
    fileOpenSource?: FileOpenSource
    presentation?: MessageInitShape<typeof TabPresentationSchema>
    origin?: { workspaceId: string, tileId: string }
  }) => {
    const workspaceId = open.origin?.workspaceId ?? getActiveWorkspaceId() ?? ''
    const key = JSON.stringify([
      workspaceId,
      open.workerId,
      open.payload.kind?.case,
      open.key,
    ])
    const intent = payloadOpenIntents.get(key) ?? {}
    if (open.artifactViewMode !== undefined)
      intent.artifactViewMode = open.artifactViewMode
    if (open.fileTarget !== undefined) {
      intent.fileTarget = open.fileTarget
      if (open.initialViewMode && open.initialViewMode !== 'working')
        intent.forceWorkingMode = true
    }
    payloadOpenIntents.set(key, intent)

    const pending = pendingPayloadOpens.get(key)
    if (pending) {
      if (open.fileTarget !== undefined && pending.attempt.initialViewMode && pending.attempt.initialViewMode !== 'working')
        intent.forceWorkingMode = true
      if (pending.attempt.committedTabId && pending.attempt.committedIsCurrent?.())
        applyPayloadIntent(pending.attempt.committedTabId, intent)
      return pending.completion
    }
    const attempt: PendingPayloadAttempt = { initialViewMode: open.initialViewMode }
    const completion = opts.creation.registerPayload({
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
      onError: (error) => {
        if (isDefinitiveTabCreationError(error))
          payloadOpenIntents.delete(key)
        showWarnToast(open.label, error)
      },
      onCommitted: (publication, isCurrent) => {
        if (isCurrent() && publication.tab?.tabId) {
          attempt.committedTabId = publication.tab.tabId
          attempt.committedIsCurrent = isCurrent
          applyPayloadIntent(publication.tab.tabId, payloadOpenIntents.get(key))
        }
      },
    })
      .then((ok) => {
        if (ok)
          payloadOpenIntents.delete(key)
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
      artifactViewMode: mode,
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
    at?: { workerId: string, workingDir: string },
    target?: FileNavigationRequest,
  ) => {
    const ctx = at ?? getCurrentTabContext()
    if (!ctx.workerId)
      return

    const nextTarget: FileNavigationTarget | undefined = target
      ? { ...target, nonce: ++fileNavNonce }
      : undefined

    const existingTab = view.forWorkspace(getActiveWorkspaceId() ?? '').find(
      (t): t is FileTab => t.type === TabType.FILE && t.filePath === path && t.workerId === ctx.workerId,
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
        if (nextTarget !== undefined) {
          opts.metadata.patch(existingTab.id, {
            fileTarget: nextTarget,
            ...(existingTab.fileViewMode && existingTab.fileViewMode !== 'working'
              ? { fileViewMode: 'working' }
              : {}),
          })
        }
      })
      return
    }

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

    persistPayloadTab({
      key: path,
      workerId: ctx.workerId,
      payload: fileTabPayload(path, ctx.workingDir),
      label: 'Cannot open the file',
      ...(nextTarget === undefined
        ? {}
        : { fileTarget: nextTarget }),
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
    handleTabSelect,
    handleTabClose,
    closeTabWithAction,
    closeWorktreeTabsAndReport,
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
