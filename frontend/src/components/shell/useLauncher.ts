import type { NewTabTarget } from './AppShellDialogs'
import type { AgentCreationSubmission, TabCreationCoordinator, TabCreationOrigin, TerminalCreationSubmission } from './useTabCreation'
import type { FileAttachment } from '~/components/chat/attachments'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { DraftForm, DraftSeed, DraftTab, DraftTabStore, LaunchMode } from '~/stores/draftTabs.store'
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
import { initialIntentForMode } from '~/hooks/useGitModeState'
import { localStorageLoad, localStorageStore, PREFIX_LAUNCH_DIRECTORY, storageAccountId } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { parentDirectory } from '~/lib/paths'
import { NO_WORKSPACE_TILE_ID } from '~/stores/draftTabs.store'
import { canParentTab } from '~/stores/tab.types'
import { focusTabBarAfterClose } from './tileLifecycle'
import { isDefinitiveTabCreationError } from './useTabCreation'

export type LaunchEligibilityCheck = () => string | undefined

export interface LaunchBinding {
  draft: DraftTab
  form: DraftForm
  isEditing: () => boolean
  shortcutsActive: () => boolean
  edit: (patch: Partial<DraftForm>, user?: boolean) => void
  pins: readonly import('~/stores/checkoutPins.store').ResolvedPin[]
  recent: string[]
  confirm: (message: string, action: () => void) => void
}

export function newTabBlockedReason(id: string, writable: boolean, projected: (id: string) => boolean) {
  if (!id)
    return 'Create a workspace first. A tab lives inside a workspace.'
  if (!writable)
    return 'This workspace is archived. Unarchive it to create tabs.'
  if (!projected(id))
    return 'The workspace view is not ready yet. Try again in a moment.'
  return undefined
}

export function resolveLaunchSeed(target: NewTabTarget, active: (Pick<Tab, 'workerId' | 'workingDir'> & Pick<FileTab, 'filePath'>) | undefined) {
  const directory = active?.workingDir || (active?.filePath
    ? parentDirectory(active.filePath)
    : '')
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
  const [pendingDirectories, setPendingDirectories] = createSignal<{
    workerId: string
    terminalId: string
    draftId: string
    generation: number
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
    return view.forWorkspace(draft.workspaceId).find(tab =>
      tab.id === draft.parentTabId && canParentTab(tab) && !!tab.workerId)
  }
  function setParent(draft: DraftTab, parentTabId: string | null | undefined) {
    if (draft.phase !== 'editing' || draft.parentTabId === parentTabId)
      return
    drafts.promote(draft.id)
    drafts.update(draft.id, { parentTabId })
  }
  function openFile(draft: DraftTab) {
    if (workspaceBlock(draft) || draft.review || draft.phase !== 'editing' || !draft.origin.parentTabId || draft.origin.forkId)
      return false
    const parent = selectedParent(draft)
    if (draft.parentTabId !== null && !parent?.workerId)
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
  function changeMode(draft: DraftTab, mode: LaunchMode) {
    if (draft.phase !== 'editing' || draft.mode === mode || !launcherModes(draft.origin).some(choice => choice.key === mode))
      return
    drafts.promote(draft.id)
    if (mode !== 'file' || !openFile(draft))
      drafts.update(draft.id, { mode })
  }
  function open(mode: LaunchMode = 'agent', target: NewTabTarget & Pick<DraftSeed, 'forkId' | 'stickyKey' | 'showInventory'> = {}, tile?: string) {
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
    layout.setFocusedTile(tileId, workspaceId)
    const tabs = view.forTile(tileId)
    const active = selection.activeTabForTile(tileId)
    const displayed = drafts.displayedItem(tileId, active, tabs)
    const tab = displayed?.kind === 'crdt'
      ? displayed.tab
      : undefined
    const seed = {
      ...target,
      ...resolveLaunchSeed(target, tab),
      workspaceId,
      tileId,
      mode,
    }
    const d = drafts.openDraft(seed, tabs, active?.id)
    const sticky = readStickyGitMode(target.stickyKey)
    if (sticky !== undefined) {
      drafts.edit(d.id, {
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
    const shouldOfferUndo = d.phase === 'editing' && d.dirty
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
    const id = d.forms[d.mode].checkoutPinId
    if (id && !opts.pins.ready(id))
      return 'This pinned location is unavailable. Choose a folder again.'
    if (d.origin.parentTabId && !d.origin.forkId && d.parentTabId !== null && !selectedParent(d))
      return 'The selected parent is unavailable. Choose another tab or use a top-level tab.'
    if (d.phase !== 'editing')
      return 'Waiting for confirmation of this launch.'
    return undefined
  }
  function bind(d: DraftTab, mode: LaunchMode): LaunchBinding {
    const form = d.forms[mode]
    const isEditing = () => d.mode === mode && d.phase === 'editing' && drafts.get(d.id) === d
    return {
      draft: d,
      form,
      isEditing,
      shortcutsActive: () => isEditing() && (d.workspaceId
        ? opts.activeWorkspace() === d.workspaceId && layout.focusedTileId() === d.tileId
        : !opts.activeWorkspace()),
      confirm,
      edit: (patch, user) => {
        if (d.mode === mode)
          drafts.edit(d.id, patch, user)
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
    const waiting = pending.filter(({ workerId, terminalId, draftId, generation }) => {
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
      if (meta.workingDir)
        void localStorageStore(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`, meta.workingDir)
      return false
    })
    if (waiting.length !== pending.length)
      setPendingDirectories(waiting)
  })
  function submit(
    d: DraftTab,
    input?: AgentCreationSubmission | TerminalCreationSubmission,
    validate?: LaunchEligibilityCheck,
    submitOpts?: { background?: boolean },
  ): Promise<boolean> {
    if (blocked(d) || drafts.get(d.id) !== d)
      return Promise.resolve(false)
    const mode = d.mode
    const form = d.forms[mode]
    const sharedParent = !!d.origin.parentTabId && !d.origin.forkId
    const workerId = input?.workerId ?? form.workerId
    const generation = d.generation
    const background = Boolean(submitOpts?.background && d.workspaceId && !d.origin.forkId && (mode === 'agent' || mode === 'terminal'))

    interface BackgroundSyncState {
      prepared: boolean
      syncError: unknown
      hasSyncError: boolean
      syncParentInvalidId: string | undefined
      parentInvalidated: boolean
    }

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
              layout.setFocusedTile(targetDraft.tileId, targetDraft.workspaceId)
              drafts.selectDraft(targetDraft.id)
            },
          },
        }, error)
      }
      else {
        showWarnToast(message, error)
      }
    }

    const buildOrigin = (targetDraft: DraftTab, isBackground: boolean, syncState?: BackgroundSyncState): TabCreationOrigin => {
      const baseOrigin = drafts.originFor(targetDraft)
      const draftOrigin = isBackground && syncState
        ? {
            ...baseOrigin,
            onPrepared: (preparedTabId: string, preparedType: import('~/generated/proto/leapmux/v1/common_pb').TabType, preparedWorker: string, retry: () => Promise<boolean>) => {
              syncState.prepared = true
              baseOrigin.onPrepared(preparedTabId, preparedType, preparedWorker, retry)
            },
          }
        : baseOrigin
      const targetForm = targetDraft.forms[mode]
      return {
        workspaceId: targetDraft.workspaceId,
        workerId,
        retryKey: isBackground
          ? `launcher-bg:${targetDraft.id}`
          : 'launcher',
        ...(isBackground
          ? { select: false }
          : {}),
        draftOrigin,
        parentTabId: sharedParent
          ? targetDraft.parentTabId ?? undefined
          : input?.parentTabId,
        onParentInvalid: (id) => {
          const message = 'The selected parent is unavailable. Choose another tab.'
          if (isBackground && syncState) {
            if (!syncState.prepared) {
              syncState.syncParentInvalidId = id
              syncState.hasSyncError = true
              syncState.syncError = new Error(message)
              return
            }
            syncState.parentInvalidated = true
            drafts.fail(targetDraft.id, message, true)
            if (drafts.get(targetDraft.id)) {
              if (sharedParent)
                drafts.update(targetDraft.id, { parentTabId: undefined })
              else if (targetForm.parentPlacement === 'child' && (targetForm.parentTabId === id || targetForm.parentTabId === ''))
                drafts.edit(targetDraft.id, { parentTabId: null }, false)
            }
            notifyDetachedFailure(targetDraft, message)
            return
          }
          input?.onParentInvalid?.(id)
          drafts.fail(targetDraft.id, message, true)
          if (sharedParent)
            drafts.update(targetDraft.id, { parentTabId: undefined })
          else if (targetForm.parentPlacement === 'child' && (targetForm.parentTabId === id || targetForm.parentTabId === ''))
            drafts.edit(targetDraft.id, { parentTabId: null }, false)
        },
        onError: (error) => {
          if (drafts.generation() !== generation)
            return
          if (isBackground && syncState) {
            if (!syncState.prepared) {
              syncState.hasSyncError = true
              syncState.syncError = error
              return
            }
            if (syncState.parentInvalidated)
              return
            const message = formatErrorMessage(error, 'The Worker could not confirm the launch.')
            const definitive = !targetDraft.preparedTabId || isDefinitiveTabCreationError(error)
            drafts.fail(targetDraft.id, message, definitive)
            notifyDetachedFailure(targetDraft, message, error)
            return
          }
          input?.onError?.(error)
          drafts.fail(targetDraft.id, formatErrorMessage(error, 'The Worker could not confirm the launch.'), !targetDraft.preparedTabId || isDefinitiveTabCreationError(error))
        },
        onCommitted: (receipt, current, primaryDirectory) => {
          if (generation !== drafts.generation() || !current() || !drafts.get(targetDraft.id))
            return
          drafts.update(targetDraft.id, { phase: 'published' })
          input?.onCommitted?.(receipt, current, primaryDirectory)
          if (primaryDirectory) {
            setPendingDirectories(rows => rows.filter(row => row.workerId !== workerId))
            void localStorageStore(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`, primaryDirectory)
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
              },
            ])
          }
          if (targetForm.git && targetForm.workingDir === targetDraft.origin.workingDir && targetForm.workerId === targetDraft.origin.workerId)
            rememberStickyGitMode(targetDraft.origin.stickyKey, targetForm.git.mode)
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
        const syncState: BackgroundSyncState = {
          prepared: false,
          syncError: undefined,
          hasSyncError: false,
          syncParentInvalidId: undefined,
          parentInvalidated: false,
        }
        const origin = buildOrigin(detached, true, syncState)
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
        if (!syncState.prepared) {
          drafts.remove(detached.id)
          if (syncState.syncParentInvalidId !== undefined) {
            input?.onParentInvalid?.(syncState.syncParentInvalidId)
            if (sharedParent)
              drafts.update(d.id, { parentTabId: undefined })
            else if (form.parentPlacement === 'child' && (form.parentTabId === syncState.syncParentInvalidId || form.parentTabId === ''))
              drafts.edit(d.id, { parentTabId: null }, false)
          }
          if (syncState.hasSyncError) {
            input?.onError?.(syncState.syncError)
            drafts.edit(d.id, {
              error: formatErrorMessage(syncState.syncError, 'The Worker could not confirm the launch.'),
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
      const origin = buildOrigin(d, false)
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
    if (!background && Object.values(d.forms).some(f => f !== form && f.edited)) {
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
    bind,
    changeMode,
    setParent,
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

export async function loadLaunchDirectory(binding: LaunchBinding, workerId: string, signal?: AbortSignal) {
  const { form } = binding
  const canSuggest = () => form.workerId === workerId && form.directoryChoice === 'suggested' && !form.workingDir && !form.scratch
  if (!workerId || !canSuggest())
    return
  const account = storageAccountId()
  const path = await localStorageLoad<string>(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`)
  if (typeof path === 'string' && path && !signal?.aborted && storageAccountId() === account && canSuggest())
    binding.edit({ workingDir: path }, false)
}
