import type { NewTabTarget } from './AppShellDialogs'
import type { AgentCreationSubmission, TabCreationCoordinator, TabCreationOrigin, TerminalCreationSubmission } from './useTabCreation'
import type { FileAttachment } from '~/components/chat/attachments'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { DraftForms, DraftSeed, DraftTab, DraftTabStore, FormLaunchMode, LaunchMode, ParentChoice } from '~/stores/draftTabs.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { FileTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createEffect, createSignal, on, onCleanup, untrack } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { draftAttachmentKey, getAttachments, setAttachments } from '~/components/chat/attachments'
import { showInfoToast, showWarningNotificationToast, showWarnToast } from '~/components/common/Toast'
import { readStickyGitMode, rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { GitMode, initialIntentForMode } from '~/hooks/useGitModeState'
import { formatErrorMessage } from '~/lib/errors'
import { parentDirectory } from '~/lib/paths'
import { rememberLastWorkerDirectory, resolveDefaultWorkerDirectory } from '~/lib/workerLaunchDirectory'
import {
  draftCheckoutPinId,
  FORM_LAUNCH_MODES,
  hasMeaningfulFormContent,
  isDraftDirty,
  NO_WORKSPACE_TILE_ID,
  parentChoiceTabId,
} from '~/stores/draftTabs.store'
import { canParentTab } from '~/stores/tab.types'
import { focusTabBarAfterClose } from './tileLifecycle'
import { isDefinitiveTabCreationError } from './useTabCreation'

export type LaunchEligibilityCheck = () => string | undefined

export interface LaunchBinding<M extends FormLaunchMode = FormLaunchMode> {
  mode: M
  draft: DraftTab
  form: DraftForms[M]
  isEditing: () => boolean
  shortcutsActive: () => boolean
  edit: (patch: Partial<DraftForms[M]>, user?: boolean) => void
  pins: readonly import('~/stores/checkoutPins.store').ResolvedPin[]
  recent: string[]
  confirm: (message: string, action: () => void) => void
  isPinReady?: (pinId: string) => boolean
}

export type CheckoutLaunchBinding = LaunchBinding<'agent'> | LaunchBinding<'terminal'>

export function newTabBlockedReason(id: string, writable: boolean, projected: (id: string) => boolean) {
  if (!id)
    return 'Create a workspace first. A tab lives inside a workspace.'
  if (!writable)
    return 'This workspace is archived. Unarchive it to create tabs.'
  if (!projected(id))
    return 'The workspace view is not ready yet. Try again in a moment.'
  return undefined
}

export function resolveLaunchSeed(
  target: NewTabTarget,
  active: (Pick<Tab, 'workerId' | 'workingDir'> & Pick<FileTab, 'filePath'>) | undefined,
  opts?: { inheritWorkingDir?: boolean },
) {
  const inheritWorkingDir = opts?.inheritWorkingDir ?? true
  const directory = inheritWorkingDir
    ? (active?.workingDir || (active?.filePath
        ? parentDirectory(active.filePath)
        : ''))
    : ''
  return {
    ...target,
    workerId: target.workerId || active?.workerId || '',
    workingDir: target.workingDir ?? (target.workerId && target.workerId !== active?.workerId
      ? ''
      : directory),
    exact: !!target.workingDir || !!target.workerId,
  }
}

export const launchModeChoices = {
  agent: { key: 'agent', label: 'Agent' },
  terminal: { key: 'terminal', label: 'Terminal' },
  browser: { key: 'browser', label: 'Browser' },
  file: { key: 'file', label: 'File' },
} as const

export function launcherModes(origin: Pick<DraftSeed, 'forkId' | 'parentTabId'>) {
  if (origin.forkId)
    return [launchModeChoices.agent] as const
  return origin.parentTabId
    ? [launchModeChoices.agent, launchModeChoices.terminal, launchModeChoices.file] as const
    : [launchModeChoices.agent, launchModeChoices.terminal, launchModeChoices.browser] as const
}

interface FileLaunchTarget {
  workspaceId: string
  workerId: string
  workingDir: string
  parentTabId: string | null
}

interface LauncherOptions {
  drafts: DraftTabStore
  view: TabView
  metadata: Pick<TabMetadataStore, 'get'>
  selection: TabSelectionStore
  layout: ReturnType<typeof createLayoutStore>
  focusTile?: (tileId: string, workspaceId?: string) => void
  activeWorkspace: () => string | null | undefined
  workspaceLabel?: (id: string) => string | undefined
  writable: (workspace: string) => boolean
  ready: () => boolean
  retry: () => void
  creation: TabCreationCoordinator
  pins: CheckoutPinsStore
  selectWorkspace: (id: string) => void
  selectTab: (tab: Tab) => void
  openChildFile: (target: FileLaunchTarget) => void
  browser: (draft: DraftTab, origin: TabCreationOrigin) => Promise<boolean>
  /**
   * Auto-create a workspace (and wait for its first projected tile) when
   * launching from the no-workspace welcome screen.
   */
  ensureWorkspace?: (draftId: string) => Promise<{ workspaceId: string, tileId: string } | undefined>
}

export function useLauncher(opts: LauncherOptions) {
  const { drafts, view, selection, layout } = opts
  const focusLauncherTile = (tileId: string, workspaceId?: string) => {
    if (opts.focusTile)
      opts.focusTile(tileId, workspaceId)
    else
      layout.setFocusedTile(tileId, workspaceId)
  }
  const [pendingDirectories, setPendingDirectories] = createSignal<{
    workerId: string
    terminalId: string
    draftId: string
    generation: number
    /** Selected directory to remember on confirmation when creating a worktree. */
    selectedDir?: string
  }[]>([])
  const [confirmation, setConfirmation] = createSignal<{ message: string, action: () => void, generation: number }>()
  interface UndoDiscardEntry {
    snapshot: DraftTab
    wasSelected: boolean
    attachments: FileAttachment[]
    timer: ReturnType<typeof setTimeout>
    dismissToast: () => void
  }
  const [undoSlot, setUndoSlot] = createSignal<UndoDiscardEntry | null>(null)
  const clearUndoSlot = () => {
    const entry = untrack(undoSlot)
    if (!entry)
      return
    setUndoSlot(null)
    clearTimeout(entry.timer)
    entry.dismissToast()
  }
  createEffect(on(() => drafts.generation(), () => {
    clearUndoSlot()
  }, { defer: true }))
  onCleanup(() => {
    clearUndoSlot()
  })
  const UNDO_DISCARD_MS = 5000
  function undoLastDiscard(): boolean {
    const entry = untrack(undoSlot)
    if (!entry)
      return false
    setUndoSlot(null)
    clearTimeout(entry.timer)
    entry.dismissToast()
    if (entry.attachments.length > 0)
      setAttachments(draftAttachmentKey(entry.snapshot.id), entry.attachments)
    drafts.restoreDraft(entry.snapshot, entry.wasSelected)
    return true
  }
  const [expandedDraftId, setExpandedDraftId] = createSignal<string | null>(null)
  const refreshHandlers = new Map<string, () => Promise<void> | void>()
  function registerRefresh(draftId: string, handler: () => Promise<void> | void): () => void {
    refreshHandlers.set(draftId, handler)
    return () => {
      if (refreshHandlers.get(draftId) === handler)
        refreshHandlers.delete(draftId)
    }
  }
  function refresh(draftId: string): Promise<void> | undefined {
    const handler = refreshHandlers.get(draftId)
    if (!handler)
      return undefined
    return Promise.resolve(handler())
  }
  function expandedDraft(): DraftTab | undefined {
    const id = expandedDraftId()
    return id
      ? drafts.get(id)
      : undefined
  }
  function isExpanded(id: string): boolean {
    return expandedDraftId() === id
  }
  function canExpand(d: DraftTab): boolean {
    if (!d.workspaceId)
      return false
    const tiles = layout.tileOrderFor(d.workspaceId)
    return tiles.length > 1 || !tiles.includes(d.tileId)
  }
  function expand(id: string) {
    if (drafts.get(id))
      setExpandedDraftId(id)
  }
  function collapse(id?: string) {
    setExpandedDraftId(current => (!id || current === id
      ? null
      : current))
  }
  // Auto-dismiss Full view whenever navigation moves away from the expanded
  // draft (workspace change, tile focus change, tab change, or draft removal).
  createEffect(() => {
    const id = expandedDraftId()
    if (!id)
      return
    const draft = drafts.get(id)
    if (!draft) {
      setExpandedDraftId(null)
      return
    }
    if (draft.workspaceId) {
      if (opts.activeWorkspace() !== draft.workspaceId || layout.focusedTileId() !== draft.tileId) {
        setExpandedDraftId(null)
        return
      }
      const tabs = view.forTile(draft.tileId)
      const activeTab = selection.activeTabForTile(draft.tileId)
      const displayed = drafts.displayedItem(draft.tileId, activeTab, tabs)
      const stillVisible = draft.implicit
        ? !displayed && tabs.length === 0
        : displayed?.kind === 'draft' && displayed.draft.id === draft.id
      if (!stillVisible)
        setExpandedDraftId(null)
    }
    else if (opts.activeWorkspace()) {
      setExpandedDraftId(null)
    }
  })
  function confirm(message: string, action: () => void) {
    setConfirmation({
      message,
      action,
      generation: drafts.generation(),
    })
  }
  function answer(accept: boolean) {
    const request = confirmation()
    setConfirmation(undefined)
    if (accept && request?.generation === drafts.generation())
      request.action()
  }
  function selectedParent(draft: DraftTab) {
    const id = parentChoiceTabId(draft.sharedParent)
    if (!id)
      return undefined
    return view.forWorkspace(draft.workspaceId).find(tab =>
      tab.id === id && canParentTab(tab) && !!tab.workerId)
  }
  function setSharedParent(draft: DraftTab, choice: ParentChoice, user = true) {
    if (draft.phase !== 'editing')
      return
    if (user)
      drafts.promote(draft.id)
    drafts.update(draft.id, { sharedParent: choice })
  }
  function openFile(draft: DraftTab) {
    if (workspaceBlock(draft) || draft.review || draft.phase !== 'editing' || !draft.sharedParent)
      return false
    const parent = selectedParent(draft)
    if (draft.sharedParent.placement === 'child' && !parent?.workerId)
      return false
    opts.openChildFile({
      workspaceId: draft.workspaceId,
      workerId: parent?.workerId ?? draft.origin.workerId ?? '',
      workingDir: parent
        ? parent.workingDir ?? ''
        : draft.origin.workingDir ?? '',
      parentTabId: parent?.id ?? null,
    })
    return true
  }
  function changeMode(draft: DraftTab, mode: LaunchMode): boolean {
    if (draft.phase !== 'editing' || draft.mode === mode || !launcherModes(draft.origin).some(choice => choice.key === mode))
      return false
    drafts.promote(draft.id)
    if (mode === 'file' && openFile(draft))
      return false
    drafts.update(draft.id, { mode })
    return true
  }
  function open(mode: LaunchMode = 'agent', target: NewTabTarget & Pick<DraftSeed, 'forkId' | 'stickyKey' | 'pathInfoSeed' | 'showInventory'> = {}, tile?: string) {
    if (!launcherModes(target).some(choice => choice.key === mode))
      return
    const workspaceId = target.workspaceId ?? opts.activeWorkspace()
    if (!workspaceId)
      return
    if (workspaceId !== opts.activeWorkspace())
      opts.selectWorkspace(workspaceId)
    // The active workspace's focus invariant also covers floating windows.
    // focusedLeafIdFor deliberately searches only the main tree.
    const tileId = tile ?? (workspaceId === opts.activeWorkspace()
      ? layout.focusedTileId()
      : layout.focusedLeafIdFor(workspaceId) ?? layout.firstLeafIdFor(workspaceId))
    if (!tileId || !layout.hasProjectedTreeFor(workspaceId)) {
      showWarnToast('The workspace view is not ready yet. Try again in a moment.')
      return
    }
    focusLauncherTile(tileId, workspaceId)
    const tabs = view.forTile(tileId)
    const active = selection.activeTabForTile(tileId)
    const displayed = drafts.displayedItem(tileId, active, tabs)
    const tab = displayed?.kind === 'crdt'
      ? displayed.tab
      : undefined
    // Untargeted Agent/Terminal launcher opens do not inherit the active tab's
    // working directory (they use the Worker's remembered directory or homeDir).
    // Browser drafts have no folder picker, so they keep the active checkout's
    // workingDir for WorkspaceTabTree grouping and openAgentOnBranch.
    const seed = {
      ...target,
      ...resolveLaunchSeed(target, tab, { inheritWorkingDir: mode === 'browser' }),
      ...(tab?.id && !target.parentTabId
        ? { focusedTabId: tab.id }
        : {}),
      workspaceId,
      tileId,
      mode,
    }
    const d = drafts.openDraft(seed, tabs, active?.id)
    if (mode !== 'browser' && !target.workingDir) {
      const browserWorkingDir = resolveLaunchSeed(target, tab).workingDir
      if (browserWorkingDir)
        drafts.editForm(d.id, 'browser', { workingDir: browserWorkingDir }, false)
    }
    const sticky = readStickyGitMode(target.stickyKey)
    if (sticky !== undefined && (d.mode === 'agent' || d.mode === 'terminal')) {
      drafts.editForm(d.id, d.mode, {
        git: initialIntentForMode(sticky),
        initialGitMode: sticky,
      }, false)
    }
    return d
  }
  function close(d: DraftTab, onClosed?: () => void) {
    if (drafts.get(d.id) !== d)
      return
    const active = document.activeElement
    const closingView = active?.closest('[data-draft-id]')
    const restore = onClosed ?? (closingView?.getAttribute('data-draft-id') === d.id
      ? () => {
          const focused = document.activeElement
          if (focused === document.body || !focused?.isConnected)
            focusTabBarAfterClose(d.tileId)
        }
      : undefined)
    const shouldOfferUndo = d.phase === 'editing' && isDraftDirty(d)
    const snapshot = shouldOfferUndo
      ? structuredClone(unwrap(d))
      : undefined
    const savedAttachments = shouldOfferUndo
      ? [
          ...getAttachments(draftAttachmentKey(d.id)),
        ]
      : []
    const wasSelected = shouldOfferUndo
      ? drafts.selected(d.tileId)?.id === d.id
      : false
    drafts.closeDraft(d.id, view.forTile(d.tileId), opts.selectTab)
    if (d.phase !== 'editing')
      opts.creation.retireDraft?.(d.id)
    if (restore)
      queueMicrotask(restore)
    if (snapshot) {
      clearUndoSlot()
      const entry: UndoDiscardEntry = {
        snapshot,
        wasSelected,
        attachments: savedAttachments,
        timer: setTimeout(() => {
          if (untrack(undoSlot) === entry)
            clearUndoSlot()
        }, UNDO_DISCARD_MS),
        dismissToast: () => {},
      }
      entry.dismissToast = showInfoToast(
        'Draft discarded',
        {
          label: 'Undo',
          run: () => { undoLastDiscard() },
        },
        {
          durationMs: UNDO_DISCARD_MS,
          onDismiss: () => {
            if (untrack(undoSlot) === entry)
              clearUndoSlot()
          },
        },
      )
      setUndoSlot(entry)
    }
  }
  function welcomeDraft(): DraftTab {
    return drafts.selected(NO_WORKSPACE_TILE_ID)
      ?? untrack(() => drafts.empty({ workspaceId: '', tileId: NO_WORKSPACE_TILE_ID }))
  }
  function workspaceBlock(d: DraftTab) {
    if (!opts.ready())
      return 'Workspace access is being checked. Refresh to try again.'
    if (!d.workspaceId && d.tileId === NO_WORKSPACE_TILE_ID && opts.ensureWorkspace)
      return undefined
    return newTabBlockedReason(d.workspaceId, opts.writable(d.workspaceId), id => layout.hasProjectedTreeFor(id))
  }
  function blocked(d: DraftTab) {
    const reason = workspaceBlock(d)
    if (reason || d.review)
      return reason || d.review
    const id = draftCheckoutPinId(d)
    if (id && !opts.pins.ready(id))
      return 'This pinned location is unavailable. Choose a folder again.'
    if (d.sharedParent?.placement === 'child' && !selectedParent(d))
      return 'The selected parent is unavailable. Choose another tab or use a top-level tab.'
    if (d.phase !== 'editing')
      return 'Waiting for confirmation of this launch.'
    return undefined
  }
  function bind<M extends FormLaunchMode>(d: DraftTab, mode: M): LaunchBinding<M> {
    const form = d.forms[mode]
    const isEditing = () => d.mode === mode && d.phase === 'editing' && drafts.get(d.id) === d
    return {
      mode,
      draft: d,
      form,
      isEditing,
      shortcutsActive: () => isEditing() && (d.workspaceId
        ? opts.activeWorkspace() === d.workspaceId && layout.focusedTileId() === d.tileId
        : !opts.activeWorkspace()),
      confirm,
      isPinReady: (id: string) => opts.pins.ready(id),
      edit: (patch, user) => {
        if (drafts.get(d.id) === d)
          drafts.editForm(d.id, mode, patch, user)
      },
      get pins() {
        return d.workspaceId
          ? opts.pins.forWorkspace(d.workspaceId).filter(p => p.workerId === form.workerId && p.state === 'ready')
          : []
      },
      get recent() {
        return d.workspaceId
          ? [
              ...new Set(view.mruOrder(d.workspaceId).flatMap(t => t.workerId === form.workerId && t.workingDir
                ? [t.workingDir]
                : [])),
            ].slice(0, 5)
          : []
      },
    }
  }
  // Publication can precede Git setup and PTY startup. Wait for the
  // hydrated checkout and the live status, in either arrival order.
  createEffect(() => {
    const pending = pendingDirectories()
    const waiting = pending.filter(({ workerId, terminalId, draftId, generation, selectedDir }) => {
      if (generation !== drafts.generation())
        return false
      const tab = view.getTerminalTab(terminalId)
      if (!tab)
        return !!drafts.get(draftId)
      if (tab.workerId !== workerId || tab.status === TerminalStatus.STARTUP_FAILED || tab.status === TerminalStatus.EXITED)
        return false
      const meta = opts.metadata.get(terminalId)
      if (!meta?.hydrated || tab.status !== TerminalStatus.READY)
        return true
      const rememberedDir = selectedDir || meta.workingDir
      if (rememberedDir)
        rememberLastWorkerDirectory(workerId, rememberedDir)
      return false
    })
    if (waiting.length !== pending.length)
      setPendingDirectories(waiting)
  })
  function submit(
    d: DraftTab,
    input?: AgentCreationSubmission | TerminalCreationSubmission,
    validate?: LaunchEligibilityCheck,
    submitOpts?: { background?: boolean, stickyGitKey?: string },
  ): Promise<boolean> {
    if (blocked(d) || drafts.get(d.id) !== d)
      return Promise.resolve(false)
    const mode = d.mode
    if (mode === 'file')
      return Promise.resolve(false)
    const form = d.forms[mode]
    const sharedParent = Boolean(d.sharedParent)
    const workerId = input?.workerId ?? form.workerId
    const generation = d.generation
    const background = Boolean(submitOpts?.background && d.workspaceId && !d.origin.forkId && (mode === 'agent' || mode === 'terminal'))

    const notifyDetachedFailure = (targetDraft: DraftTab, message: string, error?: unknown) => {
      if (drafts.get(targetDraft.id) && !targetDraft.hidden) {
        showWarningNotificationToast({
          title: 'Background launch failed',
          body: message,
          sourceTabTitle: undefined,
          destination: {
            label: 'Open draft',
            run: () => {
              opts.selectWorkspace(targetDraft.workspaceId)
              focusLauncherTile(targetDraft.tileId, targetDraft.workspaceId)
              drafts.selectDraft(targetDraft.id)
            },
          },
        }, error)
      }
      else {
        showWarnToast(message, error)
      }
    }

    const invalidateParentOnDraft = (targetDraft: DraftTab, invalidId: string) => {
      if (sharedParent) {
        drafts.update(targetDraft.id, {
          sharedParent: { placement: 'child', status: 'unavailable' },
        })
        return
      }
      if (mode !== 'agent' && mode !== 'terminal')
        return
      const targetParent = targetDraft.forms[mode].parent
      if (targetParent.placement === 'child'
        && (targetParent.status === 'unset' || (targetParent.status === 'selected' && targetParent.tabId === invalidId))) {
        drafts.editForm(targetDraft.id, mode, {
          parent: { placement: 'child', status: 'unavailable' },
        }, false)
      }
    }

    const buildOrigin = (
      targetDraft: DraftTab,
      overrides: Pick<TabCreationOrigin, 'retryKey' | 'select' | 'onParentInvalid' | 'onError'>,
    ): TabCreationOrigin => {
      return {
        workspaceId: targetDraft.workspaceId,
        workerId,
        draftOrigin: drafts.originFor(targetDraft),
        parentTabId: sharedParent
          ? parentChoiceTabId(targetDraft.sharedParent)
          : input?.parentTabId,
        ...overrides,
        onCommitted: (receipt, current, primaryDirectory) => {
          if (generation !== drafts.generation() || !current() || !drafts.get(targetDraft.id))
            return
          drafts.update(targetDraft.id, { phase: 'published' })
          input?.onCommitted?.(receipt, current, primaryDirectory)
          const checkoutForm = mode === 'agent' || mode === 'terminal'
            ? targetDraft.forms[mode]
            : undefined
          // When creating a new worktree, remember the folder the user selected
          // in the picker rather than the newly created worktree path.
          const worktreeBaseDir = checkoutForm?.git?.mode === GitMode.CreateWorktree && checkoutForm.workingDir
            ? checkoutForm.workingDir
            : undefined
          if (primaryDirectory) {
            setPendingDirectories(rows => rows.filter(row => row.workerId !== workerId))
            rememberLastWorkerDirectory(workerId, worktreeBaseDir ?? primaryDirectory)
          }
          else if (mode === 'terminal' && receipt.tab) {
            const terminalId = receipt.tab.tabId
            setPendingDirectories(rows => [
              ...rows.filter(row => row.workerId !== workerId),
              {
                workerId,
                terminalId,
                draftId: targetDraft.id,
                generation,
                ...(worktreeBaseDir !== undefined
                  ? { selectedDir: worktreeBaseDir }
                  : {}),
              },
            ])
          }
          if (checkoutForm) {
            if (checkoutForm.git) {
              const stickyKey = submitOpts?.stickyGitKey
                ?? (checkoutForm.workingDir === targetDraft.origin.workingDir && checkoutForm.workerId === targetDraft.origin.workerId
                  ? targetDraft.origin.stickyKey
                  : undefined)
              rememberStickyGitMode(stickyKey, checkoutForm.git.mode)
            }
          }
        },
        onObserved: () => drafts.remove(targetDraft.id),
      }
    }
    const run = async (): Promise<boolean> => {
      if (d.mode !== mode || blocked(d) || drafts.get(d.id) !== d)
        return false
      const issue = validate?.()
      if (issue) {
        drafts.edit(d.id, { error: issue }, false)
        return false
      }
      if (mode !== 'browser' && !input)
        return false
      if (background) {
        drafts.edit(d.id, { error: '' }, false)
        const detached = drafts.spawnDetachedAttempt(d.id)
        if (!detached)
          return false
        const sourceAttachments = getAttachments(draftAttachmentKey(d.id))
        if (sourceAttachments.length > 0)
          setAttachments(draftAttachmentKey(detached.id), [...sourceAttachments])
        let syncFailure: { error: unknown } | undefined
        let parentInvalidated = false
        const origin = buildOrigin(detached, {
          retryKey: `launcher-bg:${detached.id}`,
          select: false,
          onParentInvalid: (id) => {
            const message = 'The selected parent is unavailable. Choose another tab.'
            parentInvalidated = true
            drafts.fail(detached.id, message, true)
            if (drafts.get(detached.id))
              invalidateParentOnDraft(detached, id)
            notifyDetachedFailure(detached, message)
          },
          onError: (error) => {
            if (drafts.generation() !== generation)
              return
            if (!detached.preparedTabId) {
              syncFailure = { error }
              return
            }
            if (parentInvalidated)
              return
            const message = formatErrorMessage(error, 'The Worker could not confirm the launch.')
            const definitive = !detached.preparedTabId || isDefinitiveTabCreationError(error)
            drafts.fail(detached.id, message, definitive)
            notifyDetachedFailure(detached, message, error)
          },
        })
        const launchPromise = mode === 'terminal'
          ? opts.creation.openTerminal({
              ...input as TerminalCreationSubmission,
              ...origin,
            })
          : opts.creation.openAgent({
              ...input as AgentCreationSubmission,
              ...origin,
            })
        void launchPromise.catch(() => {})
        if (!detached.preparedTabId) {
          drafts.remove(detached.id)
          if (syncFailure) {
            input?.onError?.(syncFailure.error)
            drafts.edit(d.id, {
              error: formatErrorMessage(syncFailure.error, 'The Worker could not confirm the launch.'),
            }, false)
          }
          return false
        }
        drafts.resetAfterBackgroundLaunch(d.id)
        showInfoToast('Launching tab in background')
        return true
      }
      drafts.promote(d.id)
      drafts.edit(d.id, { error: '' }, false)
      if (!d.workspaceId) {
        if (!opts.ensureWorkspace)
          return false
        drafts.update(d.id, { phase: 'sending' })
        let target: { workspaceId: string, tileId: string } | undefined
        try {
          target = await opts.ensureWorkspace(d.id)
        }
        catch (error) {
          if (drafts.generation() === generation && drafts.get(d.id) === d)
            drafts.fail(d.id, formatErrorMessage(error, 'Failed to create workspace.'), true)
          return false
        }
        if (drafts.generation() !== generation || drafts.get(d.id) !== d)
          return false
        if (!target) {
          drafts.fail(d.id, 'Failed to create workspace.', true)
          return false
        }
        drafts.adoptWorkspace(d.id, target.workspaceId, target.tileId)
      }
      const origin = buildOrigin(d, {
        retryKey: 'launcher',
        onParentInvalid: (id) => {
          const message = 'The selected parent is unavailable. Choose another tab.'
          input?.onParentInvalid?.(id)
          drafts.fail(d.id, message, true)
          invalidateParentOnDraft(d, id)
        },
        onError: (error) => {
          if (drafts.generation() !== generation)
            return
          input?.onError?.(error)
          drafts.fail(d.id, formatErrorMessage(error, 'The Worker could not confirm the launch.'), !d.preparedTabId || isDefinitiveTabCreationError(error))
        },
      })
      if (mode === 'browser')
        return opts.browser(d, origin)
      return mode === 'terminal'
        ? opts.creation.openTerminal({
            ...input as TerminalCreationSubmission,
            ...origin,
          })
        : opts.creation.openAgent({
            ...input as AgentCreationSubmission,
            ...origin,
          })
    }
    if (!background && FORM_LAUNCH_MODES.some(m => m !== mode && hasMeaningfulFormContent(d.forms, d.origin, m))) {
      confirm('Opening this tab discards the edits in the other modes. Continue?', () => {
        void run()
      })
      return Promise.resolve(false)
    }
    return run()
  }
  return {
    drafts,
    blocked,
    workspaceBlock,
    workspaceLabel: (id: string) => (id
      ? opts.workspaceLabel?.(id) || id
      : 'New workspace'),
    welcomeDraft,
    expandedDraft,
    isExpanded,
    canExpand,
    expand,
    collapse,
    registerRefresh,
    refresh,
    bind,
    changeMode,
    setSharedParent,
    openFile,
    close,
    undoLastDiscard,
    hasUndoableDiscard: () => undoSlot() !== null,
    open,
    submit,
    retry: opts.retry,
    answer,
    confirmation: () => confirmation()?.generation === drafts.generation()
      ? confirmation()
      : undefined,
  }
}

export type Launcher = ReturnType<typeof useLauncher>

/** Whether `binding` is eligible to auto-suggest a default launch directory. */
export function canSuggestLaunchDirectory(binding: CheckoutLaunchBinding): boolean {
  return binding.form.directoryChoice === 'suggested'
    && !(binding.mode === 'agent' && binding.form.scratch)
    && !binding.draft.origin.showInventory
}

/**
 * Populate a suggested working directory on `binding` for `workerId`: prefer
 * the Worker's remembered last launch directory in IndexedDB, falling back to
 * the Worker user's `homeDir` when none is stored.
 */
export function loadLaunchDirectory(
  binding: CheckoutLaunchBinding,
  workerId: string,
  homeDir = '',
): void {
  if (!workerId || binding.form.workerId !== workerId || binding.form.workingDir || !canSuggestLaunchDirectory(binding))
    return
  const path = resolveDefaultWorkerDirectory(workerId, homeDir)
  if (path)
    binding.edit({ workingDir: path }, false)
}
