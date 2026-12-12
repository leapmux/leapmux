import type { NewTabTarget } from './AppShellDialogs'
import type { AgentCreationSubmission, TabCreationCoordinator, TabCreationOrigin, TerminalCreationSubmission } from './useTabCreation'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { DraftForm, DraftSeed, DraftTab, DraftTabStore, LaunchMode } from '~/stores/draftTabs.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createSignal } from 'solid-js'
import { showWarnToast } from '~/components/common/Toast'
import { readStickyGitMode, rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { initialIntentForMode } from '~/hooks/useGitModeState'
import { localStorageLoad, localStorageStore, PREFIX_LAUNCH_DIRECTORY } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { canParentTab } from '~/stores/tab.types'
import { isDefinitiveTabCreationError } from './useTabCreation'

export interface LaunchBinding {
  draft: DraftTab
  form: DraftForm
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

export function resolveLaunchSeed(target: NewTabTarget, active: Pick<Tab, 'workerId' | 'workingDir'> | undefined) {
  return {
    ...target,
    workerId: target.workerId || active?.workerId || '',
    workingDir: target.workingDir ?? (target.workerId && target.workerId !== active?.workerId
      ? ''
      : active?.workingDir ?? ''),
    exact: !!target.workingDir || !!target.workerId,
  }
}

interface LauncherOptions {
  drafts: DraftTabStore
  view: TabView
  selection: TabSelectionStore
  layout: ReturnType<typeof createLayoutStore>
  activeWorkspace: () => string | null | undefined
  writable: (workspace: string) => boolean
  ready: () => boolean
  retry: () => void
  creation: TabCreationCoordinator
  pins: CheckoutPinsStore
  selectWorkspace: (id: string) => void
  selectTab: (tab: Tab) => void
  openChildFile: (tab: Tab) => void
  browser: (draft: DraftTab, origin: TabCreationOrigin) => Promise<boolean>
}

export function useLauncher(opts: LauncherOptions) {
  const { drafts, view, selection, layout } = opts
  const [confirmation, setConfirmation] = createSignal<{ message: string, action: () => void, generation: number }>()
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
  function changeMode(draft: DraftTab, mode: LaunchMode) {
    if (draft.phase !== 'editing')
      return
    drafts.promote(draft.id)
    if (mode === 'file') {
      const parent = view.forWorkspace(draft.workspaceId).find(t => t.id === draft.origin.parentTabId)
      if (parent && canParentTab(parent) && parent.workerId && opts.writable(draft.workspaceId))
        opts.openChildFile(parent)
      else
        drafts.update(draft.id, { review: 'The original parent is unavailable. Choose another tab.' })
      return
    }
    drafts.update(draft.id, { mode })
  }
  function open(mode: LaunchMode = 'agent', target: NewTabTarget & Pick<DraftSeed, 'forkId' | 'stickyKey' | 'showInventory'> = {}, tile?: string) {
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
    const current = drafts.selected(tileId)
    const tab = current
      ? undefined
      : selection.activeTabForTile(tileId)
    const seed = {
      ...target,
      ...resolveLaunchSeed(target, tab),
      workspaceId,
      tileId,
      mode,
    }
    const d = drafts.openDraft(seed, view.forTile(tileId), tab?.id)
    const sticky = readStickyGitMode(target.stickyKey)
    if (sticky !== undefined) {
      drafts.edit(d.id, {
        git: initialIntentForMode(sticky),
      }, false)
    }
    return d
  }
  function close(d: DraftTab) {
    const remove = () => drafts.closeDraft(d.id, view.forTile(d.tileId), opts.selectTab)
    if (d.phase === 'editing' && d.dirty)
      confirm('Discard the edits in this draft?', remove)
    else
      remove()
  }
  function workspaceBlock(d: DraftTab) {
    if (!opts.ready())
      return 'Workspace access is being checked. Refresh to try again.'
    return newTabBlockedReason(d.workspaceId, opts.writable(d.workspaceId), id => layout.hasProjectedTreeFor(id))
  }
  function blocked(d: DraftTab) {
    const reason = workspaceBlock(d)
    if (reason || d.review)
      return reason || d.review
    const id = d.forms[d.mode].checkoutPinId
    if (id && !opts.pins.ready(id))
      return 'This pinned location is unavailable. Choose a folder again.'
    if (d.phase !== 'editing')
      return 'Waiting for confirmation of this launch.'
    return undefined
  }
  function bind(d: DraftTab, mode: LaunchMode): LaunchBinding {
    const form = d.forms[mode]
    return {
      draft: d,
      form,
      confirm,
      edit: (patch, user) => {
        if (d.mode === mode)
          drafts.edit(d.id, patch, user)
      },
      get pins() { return opts.pins.forWorkspace(d.workspaceId).filter(p => p.workerId === form.workerId && p.state === 'ready') },
      get recent() {
        return [
          ...new Set(view.mruOrder(d.workspaceId).flatMap(t => t.workerId === form.workerId && t.workingDir
            ? [t.workingDir]
            : [])),
        ].slice(0, 5)
      },
    }
  }
  function submit(d: DraftTab, input?: AgentCreationSubmission | TerminalCreationSubmission): Promise<boolean> {
    if (blocked(d) || drafts.get(d.id) !== d)
      return Promise.resolve(false)
    drafts.promote(d.id)
    const form = d.forms[d.mode]
    const workerId = input?.workerId ?? form.workerId
    const generation = d.generation
    const origin: TabCreationOrigin = {
      workspaceId: d.workspaceId,
      workerId,
      retryKey: 'launcher',
      draftOrigin: drafts.originFor(d),
      parentTabId: input?.parentTabId ?? (form.parentTabId || undefined),
      onParentInvalid: (id) => {
        input?.onParentInvalid?.(id)
        drafts.fail(d.id, 'The selected parent is unavailable. Choose another tab.', true)
        drafts.edit(d.id, { parentTabId: '' }, false)
      },
      onError: (error) => {
        if (drafts.generation() !== generation)
          return
        drafts.fail(d.id, formatErrorMessage(error, 'The Worker could not confirm the launch.'), !d.preparedTabId || isDefinitiveTabCreationError(error))
      },
      onCommitted: (receipt, current, primaryDirectory) => {
        if (generation !== drafts.generation() || !current() || !drafts.get(d.id))
          return
        drafts.update(d.id, { phase: 'published' })
        input?.onCommitted?.(receipt, current, primaryDirectory)
        if (primaryDirectory)
          void localStorageStore(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`, primaryDirectory)
        if (form.git && form.workingDir === d.origin.workingDir && form.workerId === d.origin.workerId)
          rememberStickyGitMode(d.origin.stickyKey, form.git.mode)
      },
      onObserved: () => drafts.remove(d.id),
    }
    const run = () => {
      if (blocked(d) || !drafts.get(d.id))
        return Promise.resolve(false)
      if (d.mode === 'browser')
        return opts.browser(d, origin)
      if (!input)
        return Promise.resolve(false)
      return d.mode === 'terminal'
        ? opts.creation.openTerminal({
            ...input as TerminalCreationSubmission,
            ...origin,
          })
        : opts.creation.openAgent({
            ...input as AgentCreationSubmission,
            ...origin,
          })
    }
    if (Object.values(d.forms).some(f => f !== form && f.edited)) {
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
    bind,
    changeMode,
    close,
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

export async function loadLaunchDirectory(binding: LaunchBinding, workerId: string) {
  const { form } = binding
  if (!workerId || form.workingDir || form.edited || form.scratch || binding.draft.origin.exact)
    return
  const path = await localStorageLoad<string>(`${PREFIX_LAUNCH_DIRECTORY}${workerId}`)
  if (typeof path === 'string' && path && form.workerId === workerId && !form.edited && !form.workingDir && !form.scratch)
    binding.edit({ workingDir: path }, false)
}
