import type { NewTabTarget } from './AppShellDialogs'
import type { AgentCreationSubmission, TabCreationCoordinator, TabCreationOrigin, TerminalCreationSubmission } from './useTabCreation'
import type { FileAttachment } from '~/components/chat/attachments'
import type { GetAgentSettings } from '~/lib/completion/agentSettings'
import type { PickerMode } from '~/lib/shortcuts/commands'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { ClosedTabEntry, ClosedTabItem, ClosedTabStore } from '~/stores/closedTabs.store'
import type { DraftForms, DraftSeed, DraftTab, DraftTabStore, FormLaunchMode, LaunchMode, ParentChoice } from '~/stores/draftTabs.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { batch, createEffect, createSignal } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { draftAttachmentKey, getAttachments, setAttachments } from '~/components/chat/attachments'
import { showInfoToast, showWarningNotificationToast, showWarnToast } from '~/components/common/Toast'
import { readStickyGitMode, rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { GitMode, initialIntentForMode } from '~/hooks/useGitModeState'
import { formatErrorMessage } from '~/lib/errors'
import { getLayoutBridge } from '~/lib/layout'
import { primeSoftKeyboardForFocusTransfer } from '~/lib/softKeyboard'
import { generateId } from '~/lib/sync/id'
import {
  readRecentWorkerDirectories,
  rememberLastWorkerDirectory,
  rememberRecentWorkerDirectory,
  resolveDefaultWorkerDirectory,
} from '~/lib/workerLaunchDirectory'
import {
  draftCheckoutPinId,
  draftTabLabel,
  FORM_LAUNCH_MODES,
  hasAuthoredFormContent,
  hasMeaningfulFormContent,
  isDraftDirty,
  newDraft,
  NO_WORKSPACE_TILE_ID,
  parentChoiceTabId,
  scratchFormPatch,
} from '~/stores/draftTabs.store'
import { prependEditorText } from '~/stores/editorRef.store'
import { withoutTaskText } from '~/stores/memoryTask'
import { agentTabToInfo, isTabReadyForGitStatus } from '~/stores/tab.helpers'
import { canParentTab } from '~/stores/tab.types'
import { resolveLaunchContext, shownLaunchLocation } from './launchContext'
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
  /** Start in a new scratch folder. The choice belongs to the draft, so it survives a switch of the mode. */
  setScratch: (scratch: boolean, user?: boolean) => void
  pins: readonly import('~/stores/checkoutPins.store').ResolvedPin[]
  recent: string[]
  isPinReady?: (pinId: string) => boolean
  /** True while a tab in this folder starts, because its startup can create the folder as a worktree. */
  isFolderPending?: () => boolean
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

export const launchModeChoices = {
  agent: { key: 'agent', label: 'Agent' },
  terminal: { key: 'terminal', label: 'Terminal' },
  browser: { key: 'browser', label: 'Browser' },
  computer: { key: 'computer', label: 'Computer' },
  file: { key: 'file', label: 'File' },
} as const

export function launcherModes(origin: Pick<DraftSeed, 'forkId' | 'parentTabId'>) {
  if (origin.forkId)
    return [launchModeChoices.agent] as const
  return origin.parentTabId
    ? [launchModeChoices.agent, launchModeChoices.terminal, launchModeChoices.file] as const
    : [launchModeChoices.agent, launchModeChoices.terminal, launchModeChoices.browser, launchModeChoices.computer] as const
}

interface FileLaunchTarget {
  tileId: string
  expectedLeafRev?: bigint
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
  computer: (draft: DraftTab, origin: TabCreationOrigin) => Promise<boolean>
  /**
   * Auto-create a workspace (and wait for its first projected tile) when
   * launching from the no-workspace welcome screen.
   */
  ensureWorkspace?: (draftId: string) => Promise<{ workspaceId: string, tileId: string } | undefined>
  /** Record a closed editing dirty draft and its in-memory attachments for unified reopen. */
  onDraftClosed?: ((
    draft: DraftTab,
    attachments: readonly FileAttachment[],
    opts?: { showUndoToast?: boolean, toastMessage?: string, toastActionLabel?: string },
  ) => void) | undefined
  /** Persisted closed-tab stack used to offer inline restore on empty drafts. */
  closedTabs?: Pick<ClosedTabStore, 'forWorkspace' | 'removeById'> | undefined
  /** Dismiss an active Undo toast when its closed-tab entry is restored or dismissed inline. */
  onDismissUndoToast?: ((entryId: string) => void) | undefined
  /** Called inside `onObserved` when a draft promotes to its canonical live tab. */
  onDraftPromoted?: ((draftId: string, tab: Tab) => void) | undefined
}

export interface RestorableDraftOffer {
  entryId: string
  label: string
}

type DraftClosedItem = Extract<ClosedTabItem, { kind: 'draft' }>

function findRestorableClosedDraft(
  entries: readonly ClosedTabEntry[],
  mode: FormLaunchMode,
): { entry: ClosedTabEntry, item: DraftClosedItem } | undefined {
  for (let i = entries.length - 1; i >= 0; i--) {
    const entry = entries[i]!
    if (entry.items.length !== 1)
      continue
    const item = entry.items[0]!
    if (item.kind !== 'draft' || item.draft.mode !== mode)
      continue
    if (!hasAuthoredFormContent(item.draft.forms, item.draft.origin, mode))
      continue
    return { entry, item }
  }
  return undefined
}

/** Whether the form of a mode has a folder, and so also the scratch choice. */
function hasFolderForm(mode: LaunchMode): mode is 'agent' | 'terminal' {
  return mode === 'agent' || mode === 'terminal'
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
    /** Whether to update the Worker's remembered default launch directory (not only Recent). */
    rememberLast: boolean
    /** Selected directory to remember on confirmation when creating a worktree. */
    selectedDir?: string
  }[]>([])
  const [expandedDraftId, setExpandedDraftId] = createSignal<string | null>(null)
  const refreshHandlers = new Map<string, () => Promise<void> | void>()
  interface PromptWriter {
    openCharacterPicker?: (mode: PickerMode) => void
    settings?: GetAgentSettings
    read: () => string | undefined
    write: (markdown: string) => boolean | void
    focus: () => void
  }
  const promptWriters = new Map<string, PromptWriter>()
  function registerRefresh(draftId: string, handler: () => Promise<void> | void): () => void {
    refreshHandlers.set(draftId, handler)
    return () => {
      if (refreshHandlers.get(draftId) === handler)
        refreshHandlers.delete(draftId)
    }
  }
  function registerPromptWriter(draftId: string, writer: PromptWriter): () => void {
    promptWriters.set(draftId, writer)
    return () => {
      if (promptWriters.get(draftId) === writer)
        promptWriters.delete(draftId)
    }
  }
  function prependDraftPrompt(draftId: string, prefix: string): boolean {
    const d = drafts.get(draftId)
    if (!d || d.mode !== 'agent' || d.phase !== 'editing')
      return false
    const writer = promptWriters.get(draftId)
    const next = prependEditorText(prefix, writer?.read() ?? d.forms.agent.prompt)
    if (writer?.write(next) === false)
      return false
    drafts.editForm(draftId, 'agent', { prompt: next })
    writer?.focus()
    return true
  }
  function refresh(draftId: string): Promise<void> | undefined {
    const handler = refreshHandlers.get(draftId)
    const draft = drafts.get(draftId)
    const pinId = draft
      ? draftCheckoutPinId(draft)
      : ''
    const pinRetry = pinId && !opts.pins.ready(pinId)
      ? opts.pins.retryPin?.(pinId)
      : undefined
    if (!handler && !pinRetry)
      return undefined
    return Promise.all([
      handler ? Promise.resolve(handler()) : undefined,
      pinRetry,
    ]).then(() => undefined)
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
    return tiles.length > 1 || !tiles.includes(drafts.effectiveTileId(d))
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
      if (opts.activeWorkspace() !== draft.workspaceId || layout.focusedTileId() !== drafts.effectiveTileId(draft)) {
        setExpandedDraftId(null)
        return
      }
      const tabs = view.forTile(drafts.effectiveTileId(draft))
      const activeTab = selection.activeTabForTile(drafts.effectiveTileId(draft))
      const displayed = drafts.displayedItem(drafts.effectiveTileId(draft), activeTab, tabs)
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
  function selectedParent(draft: DraftTab) {
    const id = parentChoiceTabId(draft.sharedParent)
    if (!id)
      return undefined
    return view.forWorkspace(draft.workspaceId).find(tab =>
      tab.id === id && canParentTab(tab) && !!tab.workerId)
  }
  function setSharedParent(draft: DraftTab, choice: ParentChoice, user = true) {
    if (drafts.get(draft.id) === draft)
      drafts.editSettings(draft.id, { sharedParent: choice }, user)
  }
  function openFile(draft: DraftTab) {
    if (workspaceBlock(draft) || draft.review || draft.phase !== 'editing' || !draft.sharedParent)
      return false
    const parent = selectedParent(draft)
    if (draft.sharedParent.placement === 'child' && !parent?.workerId)
      return false
    // Opening a child file supersedes an earlier launch choice on this draft.
    drafts.editSettings(draft.id, {})
    const tileId = drafts.effectiveTileId(draft)
    const open = (expectedLeafRev?: bigint) => opts.openChildFile({
      workspaceId: draft.workspaceId,
      tileId,
      ...(expectedLeafRev !== undefined && { expectedLeafRev }),
      workerId: parent?.workerId ?? draft.origin.workerId ?? '',
      workingDir: parent
        ? parent.workingDir ?? ''
        : draft.origin.workingDir ?? '',
      parentTabId: parent?.id ?? null,
    })
    const proof = getLayoutBridge()?.awaitPlacement(draft.workspaceId, tileId)
    if (!proof) {
      open()
      return true
    }
    const generation = drafts.generation()
    const version = drafts.editVersion(draft.id)
    const choice = drafts.selectionRevision()
    const isCurrent = () => generation === drafts.generation()
      && drafts.get(draft.id) === draft
      && version === drafts.editVersion(draft.id)
      && choice === drafts.selectionRevision()
    const reviewDestination = () => {
      if (isCurrent())
        drafts.update(draft.id, { review: 'The tile changed. Review the destination before launching.' })
    }
    void proof.then((rev) => {
      if (!isCurrent())
        return
      if (drafts.effectiveTileId(draft) !== tileId) {
        reviewDestination()
        return
      }
      if (!workspaceBlock(draft) && selectedParent(draft)?.id === parent?.id)
        open(rev)
    }, reviewDestination)
    return true
  }
  function changeMode(draft: DraftTab, mode: LaunchMode): boolean {
    if (drafts.get(draft.id) !== draft || draft.phase !== 'editing' || draft.mode === mode || !launcherModes(draft.origin).some(choice => choice.key === mode))
      return false
    if (mode === 'file' && openFile(draft))
      return false
    const previousMode = draft.mode
    batch(() => {
      drafts.editSettings(draft.id, { mode })
      if (!hasFolderForm(mode))
        return
      const source = hasFolderForm(previousMode)
        ? draft.forms[previousMode]
        : undefined
      if (draft.scratch) {
        // The scratch choice holds for every mode, so each switch clears what this form cannot carry,
        // also on the way through a mode without a folder.
        drafts.editForm(draft.id, mode, {
          ...scratchFormPatch(mode),
          ...(source
            ? { workerId: source.workerId }
            : {}),
          directoryChoice: 'suggested',
        }, false)
        return
      }
      if (!source)
        return
      const target = draft.forms[mode]
      const canCarryLocation = Boolean(
        source.workerId
        && source.workingDir
        && source.directoryChoice !== 'retained'
        && target.directoryChoice === 'suggested'
        && !hasMeaningfulFormContent(draft.forms, draft.origin, mode)
        && (
          target.workerId !== source.workerId
          || target.workingDir !== source.workingDir
          || target.checkoutPinId !== source.checkoutPinId
          || target.directoryChoice !== source.directoryChoice
        ),
      )
      if (canCarryLocation) {
        drafts.editForm(draft.id, mode, {
          workerId: source.workerId,
          workingDir: source.workingDir,
          checkoutPinId: source.checkoutPinId,
          directoryChoice: source.directoryChoice,
        }, false)
      }
    })
    const pinId = draftCheckoutPinId(draft)
    if (pinId)
      void opts.pins.ensureResolved?.(pinId)
    return true
  }
  function open(
    mode: LaunchMode = 'agent',
    target: NewTabTarget & Pick<DraftSeed, 'forkId' | 'stickyKey' | 'pathInfoSeed' | 'showInventory' | 'initialPrompt'> = {},
    tile?: string,
    openOpts?: { select?: boolean },
  ) {
    if (!launcherModes(target).some(choice => choice.key === mode))
      return
    const workspaceId = target.workspaceId ?? opts.activeWorkspace()
    if (!workspaceId)
      return
    const select = openOpts?.select ?? true
    if (select && workspaceId !== opts.activeWorkspace())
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
    if (select)
      focusLauncherTile(tileId, workspaceId)
    const tabs = view.forTile(tileId)
    const active = selection.activeTabForTile(tileId)
    const displayed = drafts.displayedItem(tileId, active, tabs)
    const tab = displayed?.kind === 'crdt'
      ? displayed.tab
      : undefined
    const seed = {
      ...target,
      ...resolveLaunchContext(target, shownLaunchLocation(displayed)),
      ...(tab?.id && !target.parentTabId
        ? { focusedTabId: tab.id }
        : {}),
      workspaceId,
      tileId,
      mode,
    }
    const d = drafts.openDraft(seed, tabs, active?.id, select)
    if (target.initialPrompt !== undefined && d.mode === 'agent') {
      const writer = promptWriters.get(d.id)
      writer?.write(d.forms.agent.prompt)
      writer?.focus()
    }
    const pinId = draftCheckoutPinId(d)
    if (pinId)
      void opts.pins.ensureResolved?.(pinId)
    const sticky = readStickyGitMode(target.stickyKey)
    if (sticky !== undefined && (d.mode === 'agent' || d.mode === 'terminal')) {
      drafts.editForm(d.id, d.mode, {
        git: initialIntentForMode(sticky),
        initialGitMode: sticky,
      }, false)
    }
    return d
  }
  function close(d: DraftTab, onClosed?: () => void, closeOpts?: { showUndoToast?: boolean, selectSibling?: boolean }) {
    if (drafts.get(d.id) !== d)
      return
    const active = document.activeElement
    const closingView = active?.closest('[data-draft-id]')
    const restore = onClosed ?? (closingView?.getAttribute('data-draft-id') === d.id
      ? () => {
          const focused = document.activeElement
          if (focused === document.body || !focused?.isConnected)
            focusTabBarAfterClose(drafts.effectiveTileId(d))
        }
      : undefined)
    const shouldRecord = d.phase === 'editing' && isDraftDirty(d) && Boolean(d.workspaceId)
    const snapshot = shouldRecord
      ? structuredClone(unwrap(d))
      : undefined
    const savedAttachments = shouldRecord
      ? [
          ...getAttachments(draftAttachmentKey(d.id)),
        ]
      : []
    const selectSibling = closeOpts?.selectSibling ?? true
    drafts.closeDraft(
      d.id,
      selectSibling
        ? view.forTile(drafts.effectiveTileId(d))
        : [],
      selectSibling ? opts.selectTab : undefined,
    )
    if (d.phase !== 'editing')
      opts.creation.retireDraft?.(d.id)
    if (restore)
      queueMicrotask(restore)
    if (snapshot) {
      opts.onDraftClosed?.(snapshot, savedAttachments, closeOpts?.showUndoToast !== undefined
        ? { showUndoToast: closeOpts.showUndoToast }
        : undefined)
    }
  }
  function workspaceBlock(d: DraftTab) {
    if (!opts.ready())
      return 'Workspace access is being checked. Refresh to try again.'
    if (!d.workspaceId && drafts.effectiveTileId(d) === NO_WORKSPACE_TILE_ID && opts.ensureWorkspace)
      return undefined
    return newTabBlockedReason(d.workspaceId, opts.writable(d.workspaceId), id => layout.hasProjectedTreeFor(id))
  }
  function blocked(d: DraftTab) {
    const reason = workspaceBlock(d)
    if (reason || d.review)
      return reason || d.review
    const id = draftCheckoutPinId(d)
    if (id && !opts.pins.ready(id)) {
      return opts.pins.isResolving?.(id)
        ? 'Checking this pinned location…'
        : 'This pinned location is unavailable. Choose a folder again.'
    }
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
        ? opts.activeWorkspace() === d.workspaceId && layout.focusedTileId() === drafts.effectiveTileId(d)
        : !opts.activeWorkspace()),
      isPinReady: (id: string) => opts.pins.ready(id),
      isFolderPending: () => !!d.workspaceId && 'workingDir' in form && view.forWorkspace(d.workspaceId).some(tab =>
        tab.workerId === form.workerId && tab.workingDir === form.workingDir
        && !isTabReadyForGitStatus(tab, agentTabToInfo(tab))),
      edit: (patch, user) => {
        if (drafts.get(d.id) === d)
          drafts.editForm(d.id, mode, patch, user)
      },
      setScratch: (scratch, user = true) => {
        if (drafts.get(d.id) !== d || d.phase !== 'editing' || d.scratch === scratch)
          return
        drafts.editSettings(d.id, { scratch }, user)
      },
      get pins() {
        return d.workspaceId
          ? opts.pins.forWorkspace(d.workspaceId).filter(p => p.workerId === form.workerId && p.state === 'ready')
          : []
      },
      get recent() {
        const recentLaunched = readRecentWorkerDirectories(form.workerId)
        const workspaceDirs = d.workspaceId
          ? view.mruOrder(d.workspaceId).flatMap(t => t.workerId === form.workerId && t.workingDir
              ? [t.workingDir]
              : [])
          : []
        return [
          ...new Set([
            ...recentLaunched,
            ...workspaceDirs,
          ]),
        ].slice(0, 8)
      },
    }
  }
  // Publication can precede Git setup and PTY startup. Wait for the
  // hydrated checkout and the live status, in either arrival order.
  createEffect(() => {
    const pending = pendingDirectories()
    const waiting = pending.filter(({ workerId, terminalId, draftId, generation, rememberLast, selectedDir }) => {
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
      if (rememberedDir) {
        if (rememberLast)
          rememberLastWorkerDirectory(workerId, rememberedDir)
        else
          rememberRecentWorkerDirectory(workerId, rememberedDir)
      }
      return false
    })
    if (waiting.length !== pending.length)
      setPendingDirectories(waiting)
  })
  const waiting = new WeakMap<DraftTab, { version: number, selected: number, tileId: string, pending: Promise<boolean> }>()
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
            label: 'Open Draft',
            run: () => {
              opts.selectWorkspace(targetDraft.workspaceId)
              focusLauncherTile(drafts.effectiveTileId(targetDraft), targetDraft.workspaceId)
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

    let salvagedUnusedModes = false
    const salvageUnusedModes = (targetDraft: DraftTab) => {
      if (salvagedUnusedModes || background || !targetDraft.workspaceId)
        return
      salvagedUnusedModes = true
      const unusedModes = FORM_LAUNCH_MODES.filter(m =>
        m !== mode && hasAuthoredFormContent(targetDraft.forms, targetDraft.origin, m),
      )
      if (unusedModes.length === 0)
        return
      const baseOrigin = structuredClone(unwrap(targetDraft.origin))
      const sourceAttachments = unusedModes.includes('agent')
        ? [
            ...getAttachments(draftAttachmentKey(targetDraft.id)),
          ]
        : []
      for (let i = 0; i < unusedModes.length; i++) {
        const unusedMode = unusedModes[i]!
        const freshForms = newDraft(baseOrigin, drafts.generation()).forms
        const clonedModeForm = structuredClone(unwrap(targetDraft.forms[unusedMode]))
        const snapshot: DraftTab = {
          id: generateId(),
          generation: drafts.generation(),
          workspaceId: targetDraft.workspaceId,
          tileId: drafts.effectiveTileId(targetDraft),
          ...(targetDraft.leftId !== undefined
            ? { leftId: targetDraft.leftId }
            : {}),
          ...(targetDraft.rightId !== undefined
            ? { rightId: targetDraft.rightId }
            : {}),
          origin: baseOrigin,
          mode: unusedMode,
          ...(targetDraft.sharedParent !== undefined
            ? {
                sharedParent: structuredClone(unwrap(targetDraft.sharedParent)),
              }
            : {}),
          forms: {
            ...freshForms,
            [unusedMode]: clonedModeForm,
          },
          phase: 'editing',
          scratch: targetDraft.scratch,
          hidden: false,
          implicit: false,
          review: '',
        }
        const label = draftTabLabel(snapshot)
        const modeLabel = launchModeChoices[unusedMode].label
        opts.onDraftClosed?.(
          snapshot,
          unusedMode === 'agent'
            ? sourceAttachments
            : [],
          {
            showUndoToast: i === unusedModes.length - 1,
            toastMessage: `Saved unused ${modeLabel} draft: ${label}`,
            toastActionLabel: 'Restore',
          },
        )
      }
    }

    let expectedLeafRev: bigint | undefined
    const buildOrigin = (
      targetDraft: DraftTab,
      overrides: Pick<TabCreationOrigin, 'retryKey' | 'select' | 'onParentInvalid' | 'onError'>,
    ): TabCreationOrigin => {
      return {
        workspaceId: targetDraft.workspaceId,
        workerId,
        draftOrigin: drafts.originFor(targetDraft),
        ...(expectedLeafRev && { expectedLeafRev }),
        parentTabId: sharedParent
          ? parentChoiceTabId(targetDraft.sharedParent)
          : input?.parentTabId,
        ...overrides,
        onCommitted: (receipt, current, primaryDirectory) => {
          if (generation !== drafts.generation() || !current() || !drafts.get(targetDraft.id))
            return
          salvageUnusedModes(targetDraft)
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
          // The remembered folder is the last one that the user chose in the
          // launcher. A folder that the launcher took over from a tab or a menu
          // does not replace it, and neither does a start without the launcher.
          const { origin: seed } = targetDraft
          const atSeedLocation = checkoutForm?.workingDir === seed.workingDir && checkoutForm?.workerId === seed.workerId
          // A scratch folder is new each time, so it is no folder to return to.
          const isOrdinaryFolder = !targetDraft.scratch && checkoutForm?.directoryChoice !== 'retained'
          const choseFolder = isOrdinaryFolder && (!seed.workingDir || !atSeedLocation)
          const rememberWorktreeBaseOnly = !choseFolder && isOrdinaryFolder && Boolean(worktreeBaseDir)
          if (primaryDirectory && choseFolder) {
            setPendingDirectories(rows => rows.filter(row => row.workerId !== workerId))
            rememberLastWorkerDirectory(workerId, worktreeBaseDir ?? primaryDirectory)
          }
          else if (primaryDirectory && rememberWorktreeBaseOnly && worktreeBaseDir) {
            rememberRecentWorkerDirectory(workerId, worktreeBaseDir)
          }
          else if (mode === 'terminal' && receipt.tab && (choseFolder || rememberWorktreeBaseOnly)) {
            const terminalId = receipt.tab.tabId
            setPendingDirectories(rows => [
              ...rows.filter(row => row.workerId !== workerId),
              {
                workerId,
                terminalId,
                draftId: targetDraft.id,
                generation,
                rememberLast: choseFolder,
                ...(worktreeBaseDir !== undefined
                  ? { selectedDir: worktreeBaseDir }
                  : {}),
              },
            ])
          }
          if (checkoutForm) {
            if (checkoutForm.git) {
              const stickyKey = submitOpts?.stickyGitKey
                ?? (atSeedLocation
                  ? seed.stickyKey
                  : undefined)
              rememberStickyGitMode(stickyKey, checkoutForm.git.mode)
            }
          }
        },
        onObserved: (tab) => {
          if (tab)
            opts.onDraftPromoted?.(targetDraft.id, tab)
          salvageUnusedModes(targetDraft)
          drafts.remove(targetDraft.id)
        },
      }
    }
    let cancelKeyboardTransfer: (() => void) | undefined
    const run = async (): Promise<boolean> => {
      if (d.mode !== mode || blocked(d) || drafts.get(d.id) !== d)
        return false
      const issue = validate?.()
      if (issue) {
        drafts.edit(d.id, { error: issue }, false)
        return false
      }
      if (mode !== 'browser' && mode !== 'computer' && !input)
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
      let select = true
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
        // The user can open another workspace while the launch creates this one. The tab still
        // starts in the new workspace, and the user stays where they are.
        select = opts.activeWorkspace() === target.workspaceId
      }
      const origin = buildOrigin(d, {
        retryKey: 'launcher',
        select,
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
      if (mode === 'computer')
        return opts.computer(d, origin)
      if (mode === 'terminal') {
        const result = opts.creation.openTerminal({
          ...input as TerminalCreationSubmission,
          ...origin,
          ...(cancelKeyboardTransfer && { cancelKeyboardTransfer }),
        })
        cancelKeyboardTransfer = undefined
        return result
      }
      return opts.creation.openAgent({
        ...input as AgentCreationSubmission,
        ...origin,
      })
    }
    const tileId = drafts.effectiveTileId(d)
    const version = drafts.editVersion(d.id)
    const selected = drafts.selectionRevision()
    const existing = waiting.get(d)
    if (existing?.version === version && existing.selected === selected && existing.tileId === tileId)
      return existing.pending
    const dependency = getLayoutBridge()?.awaitPlacement(d.workspaceId, tileId)
    if (!dependency)
      return run()
    if (mode === 'terminal' && !background)
      cancelKeyboardTransfer = primeSoftKeyboardForFocusTransfer()
    const pending: Promise<boolean> = dependency.then((rev) => {
      if (drafts.effectiveTileId(d) !== tileId)
        return reviewDestination()
      if (!current())
        return false
      expectedLeafRev = rev
      return run()
    }, reviewDestination).finally(() => {
      cancelKeyboardTransfer?.()
      if (waiting.get(d)?.pending === pending)
        waiting.delete(d)
    })
    function current() {
      return generation === drafts.generation() && drafts.get(d.id) === d
        && version === drafts.editVersion(d.id) && selected === drafts.selectionRevision() && waiting.get(d)?.pending === pending
    }
    function reviewDestination() {
      if (current())
        drafts.update(d.id, { review: 'The tile changed. Review the destination before launching.' })
      return false
    }
    waiting.set(d, { version, selected, tileId, pending })
    return pending
  }
  function restorableDraft(d: DraftTab): RestorableDraftOffer | undefined {
    if (!opts.closedTabs || d.phase !== 'editing' || !d.workspaceId || d.origin.forkId || d.mode === 'file')
      return undefined
    if (hasAuthoredFormContent(d.forms, d.origin, d.mode))
      return undefined
    const match = findRestorableClosedDraft(opts.closedTabs.forWorkspace(d.workspaceId), d.mode)
    if (!match)
      return undefined
    return {
      entryId: match.entry.id,
      label: draftTabLabel(match.item.draft),
    }
  }
  function restoreSavedDraft(d: DraftTab): boolean {
    if (!opts.closedTabs || d.phase !== 'editing' || !d.workspaceId || d.origin.forkId || d.mode === 'file')
      return false
    if (drafts.get(d.id) !== d)
      return false
    const mode = d.mode
    if (hasAuthoredFormContent(d.forms, d.origin, mode))
      return false
    const match = findRestorableClosedDraft(opts.closedTabs.forWorkspace(d.workspaceId), mode)
    if (!match)
      return false
    const removed = opts.closedTabs.removeById(d.workspaceId, match.entry.id)
    if (!removed)
      return false
    opts.onDismissUndoToast?.(match.entry.id)
    const { draft: savedDraft, attachments: savedAttachments } = match.item
    const canReplaceWholeDraft = !isDraftDirty(d) && !d.origin.exact
    if (canReplaceWholeDraft) {
      const snapshot = structuredClone(unwrap(savedDraft))
      if (drafts.get(snapshot.id))
        snapshot.id = generateId()
      const hasAttachments = Boolean(savedAttachments && savedAttachments.length > 0)
      if (hasAttachments) {
        setAttachments(draftAttachmentKey(snapshot.id), [...savedAttachments!])
      }
      else if (snapshot.forms.agent.attachments.length > 0) {
        snapshot.forms.agent.attachments = []
      }
      const wasExpanded = expandedDraftId() === d.id
      let restoredPinId = ''
      batch(() => {
        const restored = drafts.replaceDraft(d.id, snapshot, true)
        restoredPinId = draftCheckoutPinId(restored)
        if (wasExpanded)
          setExpandedDraftId(restored.id)
      })
      if (restoredPinId)
        void opts.pins.ensureResolved?.(restoredPinId)
      return true
    }
    if (mode === 'agent') {
      const hasAttachments = Boolean(savedAttachments && savedAttachments.length > 0)
      if (hasAttachments)
        setAttachments(draftAttachmentKey(d.id), [...savedAttachments!])
      // The task of the shared memory belongs to the machine and the folder of the saved draft, so this launcher asks for its own.
      const { prompt, memoryTask } = withoutTaskText(savedDraft.forms.agent)
      drafts.editForm(d.id, 'agent', {
        prompt,
        ...(memoryTask && { memoryTask }),
        ...(hasAttachments
          ? {
              attachments: structuredClone(unwrap(savedDraft.forms.agent.attachments)),
            }
          : {}),
      }, true)
      return true
    }
    if (mode === 'terminal') {
      drafts.editForm(d.id, 'terminal', {
        initialCommand: savedDraft.forms.terminal.initialCommand,
      }, true)
      return true
    }
    drafts.editForm(d.id, 'browser', {
      url: savedDraft.forms.browser.url,
      profileId: d.forms.browser.workerId === savedDraft.forms.browser.workerId ? savedDraft.forms.browser.profileId ?? '' : '',
    }, true)
    return true
  }
  function dismissSavedDraft(d: DraftTab): boolean {
    if (!opts.closedTabs || !d.workspaceId || d.mode === 'file')
      return false
    const offer = restorableDraft(d)
    if (!offer)
      return false
    const removed = opts.closedTabs.removeById(d.workspaceId, offer.entryId)
    if (!removed)
      return false
    opts.onDismissUndoToast?.(offer.entryId)
    return true
  }
  return {
    drafts,
    blocked,
    workspaceBlock,
    workspaceLabel: (id: string) => (id
      ? opts.workspaceLabel?.(id) || id
      : 'New Workspace'),
    welcomeDraft: drafts.welcome,
    expandedDraft,
    isExpanded,
    canExpand,
    expand,
    collapse,
    registerRefresh,
    registerPromptWriter,
    openCharacterPicker: (draftId: string, mode: PickerMode) => promptWriters.get(draftId)?.openCharacterPicker?.(mode),
    prependDraftPrompt,
    /** The settings of a draft agent that still accepts changes. */
    getDraftSettings: (draftId: string) => {
      const d = drafts.get(draftId)
      return d?.mode === 'agent' && d.phase === 'editing' ? promptWriters.get(draftId)?.settings?.() : undefined
    },
    refresh,
    bind,
    changeMode,
    setSharedParent,
    openFile,
    close,
    open,
    submit,
    restorableDraft,
    restoreSavedDraft,
    dismissSavedDraft,
    retry: opts.retry,
  }
}

export type Launcher = ReturnType<typeof useLauncher>

/** Whether `binding` is eligible to auto-suggest a default launch directory. */
export function canSuggestLaunchDirectory(binding: CheckoutLaunchBinding): boolean {
  return binding.form.directoryChoice === 'suggested'
    && !binding.draft.scratch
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
