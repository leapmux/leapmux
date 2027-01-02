import type { MessageInitShape } from '@bufbuild/protobuf'
import type { NewTabTarget } from './AppShellDialogs'
import type { ArchivedPreviewState } from './ArchivedPreviewDialog'
import type { BusyTabConfirmState } from './BusyTabCloseDialog'
import type { TabBusyProbe, TabBusyReason } from './tabBusyProbe'
import type { CommitTabTopologyDeps } from './tabCloseTopology'
import type { TabContext } from './tabContext'
import type { useAgentOperations } from './useAgentOperations'
import type { PayloadOpenOrigin, TabCreationCoordinator, TabCreationOrigin } from './useTabCreation'
import type { useTerminalOperations } from './useTerminalOperations'
import type { WorktreeCloseChoice } from '~/components/shell/closeTabOnWorker'
import type { LastTabCloseChoice, LastTabConfirmState } from '~/components/shell/LastTabCloseDialog'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { BrowserArtifactDocumentSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { FileNavigationRequest } from '~/lib/linkFragments'
import type { createChatStore } from '~/stores/chat.store'
import type { SavedViewportScroll } from '~/stores/chatTypes'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { ClosedTabItem } from '~/stores/closedTabs.store'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { NavigationCause } from '~/stores/navigationHistory.types'
import type { ArtifactGroupTab, ArtifactTab, FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { equals } from '@bufbuild/protobuf'
import { batch, createComputed, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { layoutClient } from '~/api/clients'
import { isWorkerUnreachable } from '~/api/workerErrors'
import { workerAgent, workerGit, workerTerminal } from '~/api/workerRpc'
import { browserUrlFromInput } from '~/components/browser/browserUrl'
import { showInfoToast, showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { reportWorktreeRemoval, warnWorktreeUnreachable } from '~/components/shell/closeResultToast'
import { closeTabOnWorker, KEEP_WORKTREE, NO_WORKTREE_CHOICE } from '~/components/shell/closeTabOnWorker'
import { getTerminalInstance } from '~/components/terminal/TerminalView'
import { TabType, WorktreeAction, WorktreeRemovalOutcome } from '~/generated/proto/leapmux/v1/common_pb'
import { InspectLastTabCloseResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { createDialogState, createUpdatableDialogState } from '~/hooks/createDialogState'
import { isTabOnScreen } from '~/hooks/watchPlan'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { cancelIdle, requestIdle } from '~/lib/idleCallback'
import { getLayoutBridge, planTabClose } from '~/lib/layout'
import { pinnedCloseBlockers } from '~/lib/layout/reducer'
import { createLogger } from '~/lib/logger'
import { sameKeys } from '~/lib/sameKeys'
import { claimSoftKeyboardTransfer, isCoarsePointerDevice, isSoftKeyboardVisible, primeSoftKeyboardForFocusTransfer } from '~/lib/softKeyboard'
import { browserTabPayload, computerTabPayload } from '~/lib/tabPayload'
import { beginTabSwitchTrace, finishTabSwitchPaint, markTabSwitchStage } from '~/lib/tabSwitchPerf'
import { MAX_BACKGROUND_CHAT_MESSAGES, MAX_TOTAL_BACKGROUND_CHAT_MESSAGES } from '~/stores/chat.store'
import { closedTabItemFromTab } from '~/stores/closedTabs.store'
import { contentYieldsFocus, endFocusRequest, keepFocusElsewhere, requestPromptFocus } from '~/stores/focusRequest.store'
import { descendantAgentTabs, isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isArtifactViewerTab, isPayloadBackedTabType, tabScratchId } from '~/stores/tab.types'
import { emitRemoveTab, emitSetTabPinned, hasLiveTabRecord, removeArtifactTabConfirmed } from '~/stores/tabOps'
import { computerSessionMode } from './computerLaunch'
import { lastTabStatus } from './lastTabStatus'
import { closeState, commitTabTopology, refreshCloseState, refusePinnedClose, tabParticipatesInCheckoutClose } from './tabCloseTopology'
import { focusTile, removeEmptyFloatingWindow } from './tileLifecycle'
import { usePayloadTabOpen } from './usePayloadTabOpen'
import { useTabTreeClose } from './useTabTreeClose'
import { useWorktreeCloseReview } from './useWorktreeCloseReview'

export type { ActiveCloseTree, StructuralClose, StructuralClosePlan, WorktreeTabReview } from './tabCloseTopology'

interface UseTabOperationsOpts {
  closeGuard?: CommitTabTopologyDeps['closeGuard']
  onCheckoutRemoved?: ((workerId: string, path: string) => void) | undefined
  pins?: Pick<CheckoutPinsStore, 'forWorkspace' | 'preparePin' | 'retryPinEdit' | 'hasPin'> | undefined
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
  visibleKeyForTile: (tileId: string) => string | null
  /** The preferred layout of a diff, which a new file tab starts with. */
  diffView: () => DiffViewPreference
  /** See `usePayloadTabOpen`. */
  reviewBaseRef?: ((folder: { workerId: string, workingDir: string }) => string) | undefined
  /**
   * Tri-state liveness for the DESTRUCTIVE close path: `false` only when the
   * worker list positively reports the worker offline, `undefined` when it has
   * not mentioned it. Named for the state, not as an `is*` predicate, because the
   * sidebar carries a same-shaped but fail-OPEN `isWorkerKnownOnline` and the two
   * are structurally assignable -- so the names are what keep a fail-open boolean
   * from reaching the path that retires a tab.
   */
  workerOnlineState: (workerId: string) => boolean | undefined
  onlineWorkerIds?: (() => ReadonlySet<string>) | undefined
  openBrowserDraft: (target: NewTabTarget) => void
  openComputerDraft: (target: NewTabTarget) => void
  onScratchClosed?: (workspaceId: string, workerId: string, path: string) => void
  /** Answers "would closing this tab interrupt running work". */
  busyProbe: Pick<TabBusyProbe, 'probe' | 'checkMany'>
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  onArchivedPreview?: ((preview: ArchivedPreviewState) => void) | undefined
  onFocusExistingTab?: (() => void) | undefined
  onTabsClosed?: ((workspaceId: string, items: readonly ClosedTabItem[], opts: { showUndoToast: boolean }) => void) | undefined
  withNavigationCause?: (<T>(cause: NavigationCause, fn: () => T) => T) | undefined
  onFileNavigationTarget?: ((tab: FileTab, target: FileNavigationRequest, runReveal?: () => void) => void) | undefined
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
    /** Initial HTML or SVG document staged on tab creation. */
    initialDocument?: MessageInitShape<typeof BrowserArtifactDocumentSchema>
    url?: never
    networkWorkerId?: never
  }

const log = createLogger('useTabOperations')

/**
 * Grace period (ms) before trimming an outgoing agent tab's chat window in the
 * background. Keeps rapid A -> B -> A bounces warm without synchronous
 * virtualizer or span-index churn during the switch.
 */
export const BACKGROUND_CHAT_TRIM_GRACE_MS = 30_000
const BACKGROUND_CHAT_TRIM_IDLE_TIMEOUT_MS = 2_000

// A close can precede the hydration of its tab after a reload. The extra read
// supplies only the retained path and must never affect permission to close.
async function retainedScratchPath(tab: Tab) {
  if ((tab.type !== TabType.AGENT && tab.type !== TabType.TERMINAL) || !tab.workerId || tab.scratchId !== undefined)
    return undefined
  try {
    const row = tab.type === TabType.AGENT
      ? (await workerAgent.listAgents(tab.workerId, { tabIds: [tab.id] })).agents.find(agent => agent.id === tab.id && agent.workerId === tab.workerId)
      : (await workerTerminal.listTerminals(tab.workerId, { tabIds: [tab.id] })).terminals.find(terminal => terminal.terminalId === tab.id)
    return row?.scratchId ? row.workingDir : undefined
  }
  catch (error) {
    log.warn('Cannot read the retained Scratch path before closing the tab', error)
    return undefined
  }
}

export interface TabSelectOptions {
  /**
   * Focus the open prompt of the agent and not its composer, where `Enter` answers a permission
   * prompt. For a selection that the user makes with `Enter`.
   */
  focusPrompt?: boolean
  /**
   * The caller gives the focus to a place outside the tab. The composer or the terminal of the tab must not
   * take it, also when it appears later, until the user selects a tab or a workspace.
   */
  focusElsewhere?: boolean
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
   * A REGISTRATION HANDS BACK ITS OWN DEREGISTER, keyed by an opaque token
   * object in a Set. Each registration removes only itself, so overlapping
   * remounts or multiple sidebar trees can never interfere with each other.
   */
  const tabEditingRegistrations = new Set<{ isEditing: () => boolean }>()

  /** Whether a tab rename is open in ANY tab surface (tile bar or sidebar). */
  const isTabEditing = (): boolean => {
    for (const registration of tabEditingRegistrations) {
      if (registration.isEditing())
        return true
    }
    return false
  }

  // Two closes can hold one tab: its own, and the close of its parent. The tab
  // stays marked until the last one releases it.
  const closingHolds = new Map<string, number>()
  const addClosingTabKey = (key: string) => {
    closingHolds.set(key, (closingHolds.get(key) ?? 0) + 1)
    setClosingTabKeys(prev => new Set([...prev, key]))
  }
  const removeClosingTabKey = (key: string) => {
    const holds = (closingHolds.get(key) ?? 0) - 1
    if (holds > 0) {
      closingHolds.set(key, holds)
      return
    }
    closingHolds.delete(key)
    setClosingTabKeys((prev) => {
      const next = new Set(prev)
      next.delete(key)
      return next
    })
  }

  const visibleAgentIds = createMemo<ReadonlySet<string>>(() => {
    const activeWs = getActiveWorkspaceId() ?? null
    const ids = new Set<string>()
    if (!activeWs)
      return ids
    for (const tab of view.forWorkspace(activeWs)) {
      if (tab.type === TabType.AGENT && isTabOnScreen(tab, activeWs, opts.visibleKeyForTile))
        ids.add(tab.id)
    }
    return ids
  }, new Set(), { equals: sameKeys })

  interface PendingBackgroundTrim {
    timer: ReturnType<typeof setTimeout> | null
    idleHandle: number | null
  }
  const createBackgroundChatTrimmer = () => {
    const pendingTrims = new Map<string, PendingBackgroundTrim>()
    const backgroundLru = new Set<string>()
    let budgetIdleHandle: number | null = null
    let prevVisibleAgentIds = new Set<string>()

    const clearTrimEntry = (entry: PendingBackgroundTrim) => {
      if (entry.timer !== null) {
        clearTimeout(entry.timer)
        entry.timer = null
      }
      if (entry.idleHandle !== null) {
        cancelIdle(entry.idleHandle)
        entry.idleHandle = null
      }
    }

    const cancelBudgetIdle = () => {
      if (budgetIdleHandle !== null) {
        cancelIdle(budgetIdleHandle)
        budgetIdleHandle = null
      }
    }

    const cancelPendingTrim = (agentId: string) => {
      const entry = pendingTrims.get(agentId)
      if (!entry)
        return
      clearTrimEntry(entry)
      pendingTrims.delete(agentId)
    }

    const cancelAllPendingTrims = () => {
      for (const entry of pendingTrims.values())
        clearTrimEntry(entry)
      pendingTrims.clear()
      cancelBudgetIdle()
      backgroundLru.clear()
      prevVisibleAgentIds = new Set()
    }

    const pruneClosedFromLru = () => {
      for (const id of [...backgroundLru]) {
        if (!untrack(() => view.getAgentTab(id)))
          backgroundLru.delete(id)
      }
    }

    const enforceGlobalBudget = () => {
      const currentVisible = untrack(visibleAgentIds)
      pruneClosedFromLru()
      chatStore.trimBackgroundAgentsToBudget(currentVisible, MAX_TOTAL_BACKGROUND_CHAT_MESSAGES, [...backgroundLru])
    }

    const scheduleGlobalBudgetCheck = () => {
      if (budgetIdleHandle !== null)
        return
      budgetIdleHandle = requestIdle(() => {
        budgetIdleHandle = null
        enforceGlobalBudget()
      }, { timeout: BACKGROUND_CHAT_TRIM_IDLE_TIMEOUT_MS })
    }

    const executeBackgroundTrim = (agentId: string, entry: PendingBackgroundTrim) => {
      if (pendingTrims.get(agentId) !== entry)
        return
      pendingTrims.delete(agentId)
      const currentVisible = untrack(visibleAgentIds)
      if (currentVisible.has(agentId))
        return
      if (!untrack(() => view.getAgentTab(agentId))) {
        backgroundLru.delete(agentId)
        return
      }
      if (chatStore.getMessages(agentId).length > MAX_BACKGROUND_CHAT_MESSAGES)
        chatStore.trimOldestEnd(agentId, MAX_BACKGROUND_CHAT_MESSAGES)
      enforceGlobalBudget()
    }

    const scheduleBackgroundTrim = (agentId: string) => {
      cancelPendingTrim(agentId)
      backgroundLru.delete(agentId)
      backgroundLru.add(agentId)
      const entry: PendingBackgroundTrim = {
        timer: null,
        idleHandle: null,
      }
      entry.timer = setTimeout(() => {
        entry.timer = null
        if (pendingTrims.get(agentId) !== entry)
          return
        entry.idleHandle = requestIdle(() => {
          entry.idleHandle = null
          executeBackgroundTrim(agentId, entry)
        }, { timeout: BACKGROUND_CHAT_TRIM_IDLE_TIMEOUT_MS })
      }, BACKGROUND_CHAT_TRIM_GRACE_MS)
      pendingTrims.set(agentId, entry)
      // Enforce the global 2,400-message ceiling on idle without waiting the
      // full 30 s per-agent grace window when background buffers exceed it.
      scheduleGlobalBudgetCheck()
    }

    createComputed(() => {
      const current = visibleAgentIds()
      for (const id of current) {
        if (pendingTrims.has(id))
          cancelPendingTrim(id)
        backgroundLru.delete(id)
      }
      for (const id of prevVisibleAgentIds) {
        if (!current.has(id) && untrack(() => view.getAgentTab(id)))
          scheduleBackgroundTrim(id)
      }
      prevVisibleAgentIds = new Set(current)
    })
    onCleanup(cancelAllPendingTrims)
    onCleanup(onStorageAccountChange(cancelAllPendingTrims))
  }
  createBackgroundChatTrimmer()

  const handleTabSelect = (tab: Tab, options: TabSelectOptions = {}) => {
    const trace = beginTabSwitchTrace('tab', tab.id)
    if (tab.type === TabType.AGENT && options.focusPrompt)
      requestPromptFocus(tab.id)
    else if (options.focusElsewhere)
      keepFocusElsewhere(tab.id)
    else
      endFocusRequest()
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
    markTabSwitchStage(trace, 'scrollCaptureEnd')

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
    markTabSwitchStage(trace, 'batchEnd')
    finishTabSwitchPaint(trace)

    const isStillSelectedTab = () => {
      const current = activeTab()
      if (!current || current.type !== tab.type || current.id !== tab.id)
        return false
      return !tab.workspaceId || tab.workspaceId === getActiveWorkspaceId()
    }
    const focusMovedToInputOrDialog = (terminalTextarea: HTMLElement | undefined) => {
      const activeEl = document.activeElement
      if (!(activeEl instanceof HTMLElement) || activeEl === document.body || activeEl === terminalTextarea)
        return false
      return activeEl.closest('input, textarea, select, [contenteditable="true"], [role="dialog"], dialog') !== null
    }

    if (options.focusElsewhere)
      return
    if (tab.type === TabType.AGENT) {
      requestAnimationFrame(() => {
        if (isTabEditing() || !isStillSelectedTab() || contentYieldsFocus(tab.id))
          return
        focusEditor()
        markTabSwitchStage(trace, 'focusReady')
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
          markTabSwitchStage(trace, 'focusReady')
        }
        else {
          cancelSoftKeyboard = primeSoftKeyboardForFocusTransfer()
        }
      }
      requestAnimationFrame(() => {
        if (isTabEditing() || !isStillSelectedTab()) {
          cancelSoftKeyboard?.()
          return
        }
        const instance = getTerminalInstance(tab.id)
        if (!focusedSynchronously) {
          if (instance && !focusMovedToInputOrDialog(instance.terminal.textarea) && !claimSoftKeyboardTransfer(() => instance.terminal.focus()))
            instance.terminal.focus()
          markTabSwitchStage(trace, 'focusReady')
        }
        else if (
          instance
          && instance.terminal.textarea
          && document.activeElement !== instance.terminal.textarea
          && !focusMovedToInputOrDialog(instance.terminal.textarea)
        ) {
          instance.terminal.focus()
        }
        cancelSoftKeyboard?.()
      })
    }
    else {
      markTabSwitchStage(trace, 'focusReady')
    }
  }

  const askLastTabConfirmation = (
    workerId: string,
    tabType: TabType,
    tabId: string,
    status: InspectLastTabCloseResponse,
    busyReason: TabBusyReason | null,
  ): Promise<LastTabCloseChoice> => {
    const tab = view.getById(tabType, tabId)
    const pins = opts.pins
    const path = status.worktreePath || status.repoRoot
    const id = tab?.workspaceId
    const existing = id && pins?.forWorkspace(id).find(p => p.state === 'ready' && p.workerId === workerId && p.path === path)
    return new Promise((finish) => {
      let pending = false
      let ended = false
      let batchId: string | undefined
      let pinId = existing ? existing.pinId : undefined
      const resolve = (choice: LastTabCloseChoice) => {
        if (ended || (choice.kind !== 'cancel' && (pending || batchId)))
          return
        ended = true
        finish(choice)
      }
      const current = () => !ended && lastTabConfirmDialog.value()?.resolve === resolve
      const keep = async (pin: boolean) => {
        if (!current() || pending || !id || !pins)
          return
        if (!pin && !batchId && !pinId) {
          resolve({ kind: 'close-anyway' })
          lastTabConfirmDialog.close()
          return
        }
        pending = true
        lastTabConfirmDialog.update({ pinPending: true, pinError: undefined })
        try {
          if (batchId) {
            const result = await pins.retryPinEdit(batchId)
            if (!current())
              return
            if (result.kind === 'unknown')
              throw new Error('The Hub has not confirmed the pin change.')
            batchId = undefined
            lastTabConfirmDialog.update({ retryBatchId: undefined })
            if (result.kind === 'rejected') {
              pinId = undefined
              throw new Error('The Hub refused the pin.')
            }
          }
          if (!pinId) {
            const result = await pins.preparePin(id, workerId, path, current)
            if (!current() || result.kind === 'cancelled')
              return
            pinId = result.pinId
            if (result.kind === 'unknown') {
              batchId = result.batchId
              lastTabConfirmDialog.update({ retryBatchId: batchId })
              throw new Error('The Hub has not confirmed the pin change.')
            }
          }
          const reviewed = lastTabConfirmDialog.value()!
          const fresh = await workerGit.inspectLastTabClose(workerId, {
            tab: { tabId, tabType },
          })
          if (!current())
            return
          if (!pins.hasPin(id, pinId)) {
            pinId = undefined
            lastTabConfirmDialog.update({ alreadyPinned: false })
            throw new Error('The checkout is no longer pinned. Review your choice.')
          }
          lastTabConfirmDialog.update({ alreadyPinned: true })
          const live = view.getById(tabType, tabId)
          if (live?.workspaceId !== id || live.workerId !== workerId || !fresh.shouldPrompt || (fresh.worktreePath || fresh.repoRoot) !== path)
            throw new Error('The tab or checkout changed. Cancel and review the close again.')
          if (!equals(InspectLastTabCloseResponseSchema, reviewed, fresh)) {
            lastTabConfirmDialog.update(lastTabStatus(fresh))
            throw new Error('The checkout changed. Review the new status before closing.')
          }
          pending = false
          resolve({ kind: 'close-anyway' })
          lastTabConfirmDialog.close()
        }
        catch (error) {
          if (current()) {
            lastTabConfirmDialog.update({
              pinError: formatErrorMessage(error, 'Could not pin this checkout'),
            })
          }
        }
        finally {
          pending = false
          if (current())
            lastTabConfirmDialog.update({ pinPending: false })
        }
      }
      lastTabConfirmDialog.value()?.resolve({ kind: 'cancel' })
      lastTabConfirmDialog.open({
        ...status,
        workerId,
        tabId,
        tabType,
        busyReason,
        resolve,
        ...(pins && path && id
          ? { keep, alreadyPinned: !!existing }
          : {}),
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

  const removeEmptyFloatingWindowForTile = (tileId: string | undefined, workspaceId: string) =>
    removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tileId, workspaceId)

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
    const tabs = view.forTile(sourceTileId)
    if (tabs.length > 0 || layoutStore.drafts?.displayedItem(sourceTileId, undefined, tabs))
      return
    const active = selection.activeTabForWorkspace(getActiveWorkspaceId() ?? '')
    const nextTileId = active?.tileId
    if (nextTileId && nextTileId !== sourceTileId) {
      if (opts.withNavigationCause)
        opts.withNavigationCause('repair', () => layoutStore.setFocusedTile(nextTileId))
      else
        layoutStore.setFocusedTile(nextTileId)
    }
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
    await layoutClient.closeArtifactViewer({ workerId, tabId })
  }

  const closeArtifactTab = async (tab: ArtifactTab | ArtifactGroupTab, layoutCommitted = false): Promise<void> => {
    if (layoutCommitted && tab.tileId) {
      try {
        if (tab.workspaceId === getActiveWorkspaceId())
          migrateFocusAfterTabClose(tab.tileId)
        await removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
      }
      catch (error) {
        showWarnToastWithLoggedCause('The viewer closed, but its layout could not be updated.', error)
      }
    }
    if (!tab.workerId)
      throw new Error('The artifact viewer has no hosting Worker.')
    const committed = !layoutCommitted && hasLiveTabRecord(tab.id)
      ? await removeArtifactTabConfirmed(tab.type, tab.id)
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
      await removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, placement.tileId, placement.workspaceId)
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
    if (isArtifactViewerTab(tab))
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
      void removeEmptyFloatingWindowForTile(tab.tileId, tab.workspaceId)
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
        void removeEmptyFloatingWindowForTile(child.tileId, child.workspaceId)
      }
      catch (err) {
        showWarnToast('Failed to close subagent tab', err)
      }
    }
  }

  const topologyDeps: CommitTabTopologyDeps = {
    closeGuard: opts.closeGuard,
    onCheckoutRemoved: opts.onCheckoutRemoved,
    metadata: opts.metadata,
    onTabsClosed: opts.onTabsClosed,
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
    diffView: opts.diffView,
    reviewBaseRef: opts.reviewBaseRef,
    isWorkspaceArchived: opts.isWorkspaceArchived,
    workerOnlineState: opts.workerOnlineState,
    onlineWorkerIds: opts.onlineWorkerIds,
    onArchivedPreview: opts.onArchivedPreview,
    onFocusExistingTab: opts.onFocusExistingTab,
    onFileNavigationTarget: opts.onFileNavigationTarget,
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
    const bridge = getLayoutBridge()
    const state = bridge?.speculativeState() ?? undefined
    if (state && refusePinnedClose(tab.id, pinnedCloseBlockers(state, new Set([tab.id]))))
      return false
    const initialAccount = closeState()?.userId
    const isStillCurrentAccount = () => getLayoutBridge() === bridge && (!bridge || closeState()?.userId === initialAccount)
    const closedItem = closedTabItemFromTab(tab, opts.metadata.get(tab.id))
    let hadDialog = false
    let workerWasUnreachable = false
    const topology = state
      ? planTabClose(state, [tab.id], true)
      : undefined
    if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) !== true && await treeClose.workerMissing(tab.workerId))
      return treeClose.reviewLostWorkerTab(tab)
    // The recovery above only detaches a pinned child, so this check follows it.
    if (topology && refusePinnedClose(tab.id, [...topology.ordinary, ...topology.native].filter(t => t.pinned)))
      return false
    if (topology && topology.ordinary.length > 1)
      return treeClose.closeTabTree([tab])
    const key = tabKey(tab)
    if (closingTabKeys().has(key))
      return false
    if (isArtifactViewerTab(tab)) {
      addClosingTabKey(key)
      try {
        await closeArtifactTab(tab)
        if (closedItem && isStillCurrentAccount())
          opts.onTabsClosed?.(tab.workspaceId, [closedItem], { showUndoToast: true })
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
    const record = state?.tabs[tab.id]
    if (state && record?.nativeRootAgentId)
      return treeClose.closeNativeView(tab, record, state)
    if (!topology && isSubagentTab(tab)) {
      addClosingTabKey(key)
      try {
        // Its own subagents go with it, for the same reason a root's do.
        closeSubagentTabsUnder(tab)
        await closeTabWithAction(tab, NO_WORKTREE_CHOICE)
        if (closedItem && isStillCurrentAccount())
          opts.onTabsClosed?.(tab.workspaceId, [closedItem], { showUndoToast: true })
        return true
      }
      finally {
        removeClosingTabKey(key)
      }
    }

    // Decide phase (checkout-backed tabs only): the tab stays visible (with a
    // spinner) while we await the worker's last-tab inspection and, if needed,
    // the user's dialog choice. A tab without a checkout (`tabParticipatesInCheckoutClose`)
    // skips this phase and flows straight into the shared Hub-retirement + Worker-close
    // commit tail below. Of those, only a Computer tab asks here, when its close
    // ends work. A utility tab with unsaved edits asks later, through `closeGuard`.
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
    let worktree: WorktreeCloseChoice = NO_WORKTREE_CHOICE
    // Hoisted out of the try because the outcome report below needs it after
    // the block, and `status` is scoped inside.
    const reportScratch = opts.onScratchClosed && topology
    let scratchPath = reportScratch && tabScratchId(tab)
      ? tab.workingDir
      : undefined
    let removalPath: string | undefined
    let trackedAtInspect = false
    const workerId = tab.workerId ?? ''
    if (tabParticipatesInCheckoutClose(tab.type)) {
      addClosingTabKey(key)
      const scratchLookup = reportScratch && opts.workerOnlineState(workerId) === true
        ? retainedScratchPath(tab)
        : undefined
      try {
        // Concurrent, because the two probes are independent reads and a serial
        // second round trip would double the click-to-dialog latency on every
        // terminal close. The busy probe fails open on its own, so it needs no
        // branch in the catch below.
        const [status, busyReason, retained] = await Promise.all([
          workerGit.inspectLastTabClose(workerId, {
            tab: { tabType: tab.type, tabId: tab.id },
          }),
          closeOpts?.skipBusyConfirm
            ? Promise.resolve(null)
            : opts.busyProbe.probe(tab),
          scratchLookup,
        ])
        scratchPath ??= retained
        trackedAtInspect = Boolean(status.worktreeId)
        // The two prompts are mutually exclusive, and the worktree one wins: a
        // single click must not answer two dialogs. But it wins by ABSORBING the
        // busy fact, not by dropping it -- the busy reason goes into that dialog,
        // which otherwise offers "Delete Worktree" while saying nothing about the
        // process still writing into that directory.
        if (!status.shouldPrompt && busyReason) {
          hadDialog = true
          if (!await askBusyTabConfirmation(tab, busyReason))
            return false
        }
        if (status.shouldPrompt) {
          hadDialog = true
          const choice = await askLastTabConfirmation(workerId, tab.type, tab.id, status, busyReason)
          if (choice.kind === 'cancel') {
            return false
          }
          worktree = KEEP_WORKTREE
          if (choice.kind === 'schedule-delete') {
            removalPath = status.worktreePath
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
        // same way, get caught, and just toast. The CloseTabs command still
        // reaches the Hub and removes the row; the worker's orphan reconciler
        // stops the process when it next learns the tab is gone.
        if (topology?.ordinary.length && tab.workerId && opts.workerOnlineState(tab.workerId) === true && await treeClose.workerMissing(tab.workerId))
          return await treeClose.reviewLostWorkerTab(tab)
        workerWasUnreachable = true
        showInfoToast('Worker is unreachable; removing the tab without closing it.')
        // A REMOVE cannot be honoured with nothing to run `git worktree remove`,
        // so report the downgrade and drop the answer. Both statements are guards:
        // the only route into this catch today is a rejected inspect, which is
        // reached before the prompt can give an answer. Stating the invariant here
        // is what keeps that true if an await is ever added after the prompt.
        //
        // Offline reconciliation also preserves Git artifacts. It closes the tab and removes its link.
        // Dead-link cleanup never deletes the worktree directory or branch.
        warnWorktreeUnreachable(worktree.action)
        worktree = NO_WORKTREE_CHOICE
      }
      finally {
        removeClosingTabKey(key)
      }
    }
    else if (tab.type === TabType.COMPUTER && !closeOpts?.skipBusyConfirm) {
      addClosingTabKey(key)
      try {
        const busyReason = await opts.busyProbe.probe(tab)
        if (busyReason) {
          hadDialog = true
          if (!await askBusyTabConfirmation(tab, busyReason))
            return false
        }
      }
      finally {
        removeClosingTabKey(key)
      }
    }

    function reportRemoval(result: TabCloseOutcome | undefined) {
      if (getLayoutBridge() !== bridge)
        return
      reportWorktreeRemoval(result, trackedAtInspect)
      if (result?.worktreeRemoval === WorktreeRemovalOutcome.REMOVED && removalPath)
        opts.onCheckoutRemoved?.(workerId, removalPath)
    }

    if (topology) {
      const deepestOrder = new Map(
        tab.type === TabType.AGENT
          ? descendantAgentTabs(view.all(), tab.id).map((child, idx) => [child.id, idx])
          : [],
      )
      const accompanying = topology.native.flatMap((record) => {
        const viewTab = view.getById(record.tabType, record.tabId)
        return viewTab
          ? [viewTab]
          : []
      }).sort((a, b) => (deepestOrder.get(a.id) ?? Number.MAX_SAFE_INTEGER) - (deepestOrder.get(b.id) ?? Number.MAX_SAFE_INTEGER))
      addClosingTabKey(key)
      let outcome: Awaited<ReturnType<typeof commitTabTopology>>
      let retryFresh: Awaited<ReturnType<typeof refreshCloseState>>
      try {
        outcome = await commitTabTopology(topologyDeps, topology, [tab, ...accompanying], undefined, () => worktree, {
          showUndoToast: !hadDialog && !workerWasUnreachable,
          isCurrent: isStillCurrentAccount,
        })
        if (outcome.status === 'stale') {
          retryFresh = await refreshCloseState()
          if (!retryFresh) {
            showWarnToast('The Hub could not check the current tab set. Try closing the tab again.')
            return false
          }
        }
      }
      finally {
        removeClosingTabKey(key)
      }
      if (outcome.status === 'stale')
        return treeClose.closeTabTree([tab], undefined, true, retryFresh)
      if (outcome.status !== 'committed') {
        if (outcome.error)
          showWarnToast(outcome.error)
        return false
      }
      if (outcome.isCurrent() && scratchPath && tab.workerId)
        opts.onScratchClosed?.(tab.workspaceId, tab.workerId, scratchPath)
      if (worktree.action === WorktreeAction.REMOVE) {
        const result = await outcome.results.get(tab.id)
        if (outcome.isCurrent())
          reportRemoval(result)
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
    let closing: Promise<TabCloseOutcome | undefined>
    try {
      closing = closeTabWithAction(tab, worktree)
    }
    catch (err) {
      showWarnToast('Failed to close tab', err)
      return false
    }
    if (closedItem && isStillCurrentAccount() && worktree.action !== WorktreeAction.REMOVE)
      opts.onTabsClosed?.(tab.workspaceId, [closedItem], { showUndoToast: !hadDialog && !workerWasUnreachable })
    if (worktree.action === WorktreeAction.REMOVE) {
      void Promise.resolve(closing)
        .then(reportRemoval)
        .catch((err: unknown) => showWarnToast('Failed to close tab', err))
    }
    else {
      void Promise.resolve(closing).catch((err: unknown) => showWarnToast('Failed to close tab', err))
    }
    return true
  }

  const handleTogglePin = (tab: Tab) => {
    if (opts.isWorkspaceArchived?.(tab.workspaceId))
      return
    emitSetTabPinned(tab.type, tab.id, !tab.pinned)
    // The tab moves to the other end of its strip. TabBar ignores this request
    // when the tab is not the selected one.
    if (tab.tileId)
      layoutStore.drafts?.revealSelectedTab(tab.tileId, tabKey(tab))
  }

  // Repeated clicks share the same byte array. A reload or a different Git
  // version supplies a new array even when the file name stays the same.
  const inlineDocumentIds = new WeakMap<Uint8Array, number>()
  let nextInlineDocumentId = 0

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
    let docKey: (string | number | undefined)[] | undefined
    if (docSource?.case === 'address') {
      const ref = docSource.value.ref
      docKey = ['address', ref?.artifactId, ref?.revisionId]
    }
    else if (docSource?.case === 'inline') {
      const { content, mediaType } = docSource.value
      if (content && !inlineDocumentIds.has(content))
        inlineDocumentIds.set(content, ++nextInlineDocumentId)
      docKey = [
        'inline',
        mediaType,
        initialDocument?.title,
        content && inlineDocumentIds.get(content),
      ]
    }
    const key = isOffline
      ? JSON.stringify([
          url,
          networkWorkerId,
          true,
          docKey ?? '',
        ])
      : JSON.stringify([url, networkWorkerId])
    void payloadOpen.persistPayloadTab({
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

  const requestBrowserOpen = (target: NewTabTarget = {}) => opts.openBrowserDraft(target)
  const requestComputerOpen = (target: NewTabTarget = {}) => opts.openComputerDraft(target)

  const submitComputerDraft = (draft: DraftTab, origin: TabCreationOrigin) => {
    const form = draft.forms.computer
    return opts.creation.registerPayload({
      ...origin,
      request: {
        payload: computerTabPayload({
          workerId: form.workerId,
          mode: computerSessionMode(form),
        }),
      },
    })
  }

  const submitBrowserDraft = (draft: DraftTab, origin: TabCreationOrigin) => {
    const form = draft.forms.browser
    const url = form.url.trim()
      ? browserUrlFromInput(form.url)
      : 'about:blank'
    if (url === null) {
      origin.onError(new Error('Enter a URL, a host name, or a port, such as 5173.'))
      return Promise.resolve(false)
    }
    return opts.creation.registerPayload({
      ...origin,
      request: {
        checkoutPinId: form.checkoutPinId,
        payload: browserTabPayload({
          url,
          workingDir: form.workingDir,
          boundAgentId: '',
          networkWorkerId: form.networkWorkerId === form.workerId
            ? ''
            : form.networkWorkerId,
          ...(form.profileId ? { profileId: form.profileId } : {}),
        }),
      },
    })
  }

  return {
    closingTabKeys,
    busyTabConfirmDialog,
    lastTabConfirmDialog,
    closeTree: treeClose.closeTree,
    closeTabTree: treeClose.closeTabTree,
    closeReviewedWorktree: worktreeClose.closeReviewedWorktree,
    captureWorktreeTabReview: worktreeClose.captureWorktreeTabReview,
    handleTabSelect,
    handleTabClose,
    handleTogglePin,
    closeTabWithAction,
    closeWorktreeTabsKeeping: worktreeClose.closeWorktreeTabsKeeping,
    handleFileOpen: payloadOpen.handleFileOpen,
    findArtifactTab: payloadOpen.findArtifactTab,
    handleArtifactOpen: payloadOpen.handleArtifactOpen,
    handleArtifactGroupOpen: payloadOpen.handleArtifactGroupOpen,
    findArtifactGroupTab: payloadOpen.findArtifactGroupTab,
    handleOpenArtifactsLibrary: payloadOpen.handleOpenArtifactsLibrary,
    handleOpenUsageTab: payloadOpen.handleOpenUsageTab,
    handleOpenSideChatsTab: payloadOpen.handleOpenSideChatsTab,
    openAutomationTab: payloadOpen.openAutomationTab,
    openMemoryTab: payloadOpen.openMemoryTab,
    openOverviewTab: payloadOpen.openOverviewTab,
    openPreviousAttempt: payloadOpen.openPreviousAttempt,
    openSearchTab: payloadOpen.openSearchTab,
    closeArtifactViewerById,
    // `handleImageOpen` is deliberately NOT exported. `handleChatImageOpen` is
    // the entry point, and the file-vs-image decision it makes is the reason
    // this module owns the pair -- a caller that reached the image opener
    // directly would route an image the agent read from disk to a tab that
    // shows the downsample it sent its model.
    handleChatImageOpen: payloadOpen.handleChatImageOpen,
    requestBrowserOpen,
    handleBrowserOpen,
    submitBrowserDraft,
    requestComputerOpen,
    submitComputerDraft,
    setIsTabEditing: (fn: () => boolean): (() => void) => {
      const registration = { isEditing: fn }
      tabEditingRegistrations.add(registration)
      return () => {
        tabEditingRegistrations.delete(registration)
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
