import type { Component } from 'solid-js'
import type { CheckoutLaunchBinding } from './useLauncher'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { ScratchFolder } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { DirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { WorkerDialog } from '~/hooks/useWorkerDialog'
import type { AgentWorkerState, CheckoutDraftBase, TerminalWorkerState } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Box from 'lucide-solid/icons/box'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Clock from 'lucide-solid/icons/clock'
import Folder from 'lucide-solid/icons/folder'
import Pin from 'lucide-solid/icons/pin'
import Plus from 'lucide-solid/icons/plus'
import { batch, createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { unwrap } from 'solid-js/store'
import { workerPrivate } from '~/api/workerRpc'
import { RelativeTimeAgo } from '~/components/chat/RelativeTime'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { Dialog } from '~/components/common/Dialog'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { PathTail } from '~/components/common/PathTail'
import { PillGroup } from '~/components/common/PillGroup'
import { showInfoToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { GitMode } from '~/hooks/useGitModeState'
import { useViewportBelow } from '~/hooks/useViewportBelow'
import { storageAccountId } from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { splitQuickFolderLabel } from '~/lib/paths'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { resolveDefaultWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { scratchFormPatch } from '~/stores/draftTabs.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { breakpoints } from '~/styles/tokens'
import { DirectorySelector } from './DirectorySelector'
import * as contextCss from './LauncherContextBar.css'
import { useActionRef } from './launcherHelpers'
import { isLaunchFolderGone } from './launchFolder'
import * as css from './TabLauncher.css'
import { canSuggestLaunchDirectory, loadLaunchDirectory } from './useLauncher'

export const QUICK_FOLDER_PREVIEW_LIMIT = 4

export function changeDirectories(roots: { workingDir: string, additionalDirs: string[] }, action: 'remove' | 'promote', index: number) {
  const additionalDirs = [...roots.additionalDirs]
  let workingDir = roots.workingDir
  if (index < 0 && action === 'remove' && !additionalDirs.length)
    workingDir = ''
  if (additionalDirs[index] !== undefined) {
    if (action === 'remove')
      additionalDirs.splice(index, 1)
    else
      [workingDir, additionalDirs[index]] = [additionalDirs[index]!, workingDir]
  }
  return { workingDir, additionalDirs }
}

export interface LocationUndoSnapshot {
  workerId: string
  workingDir: string
  directoryChoice: CheckoutDraftBase['directoryChoice']
  checkoutPinId: string
  git?: GitModeIntent | undefined
  initialGitMode: GitMode
  scratch: boolean
  additionalDirs: string[]
  resume: string
}

export function useLaunchLocation(binding: CheckoutLaunchBinding, dialog: WorkerDialog) {
  const { worker, gitMode } = dialog
  const { form } = binding
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  const reset = (user = true) => {
    gitMode.handleGitModeChange({ mode: GitMode.Current })
    binding.edit({
      git: undefined,
      checkoutPinId: '',
      initialGitMode: GitMode.Current,
    }, user)
    if (binding.mode === 'agent')
      binding.edit({ resume: '' }, user)
  }
  const applyWorkerSwitch = (previousId: string, nextId: string, user: boolean, updateWorkerId: boolean) => {
    batch(() => {
      const previousWorkingDir = updateWorkerId
        ? worker.workingDir()
        : form.workingDir
      const previousGit = form.git
        ? structuredClone(unwrap(form.git))
        : undefined
      const hasCustomGit = Boolean(previousGit && previousGit.mode !== GitMode.Current)
      let restored = false
      let nextWorkingDir: string
      // A new Worker keeps the choice of a scratch folder, which has no path before the launch.
      const suggestedDir = () => binding.draft.origin.showInventory || binding.draft.scratch
        ? ''
        : resolveDefaultWorkerDirectory(nextId, workerInfoStore.getHomeDir(nextId))
      if (binding.mode === 'agent') {
        const agentForm = binding.form
        const shouldCachePrevious = Boolean(
          previousId && (
            previousWorkingDir
            || agentForm.directoryChoice !== 'suggested'
            || hasCustomGit
            || binding.draft.scratch
            || agentForm.additionalDirs.length > 0
            || agentForm.resume !== ''
            || Object.keys(agentForm.options).length > 0
            || Object.keys(agentForm.startupOptions).length > 0
            || agentForm.provider !== undefined
          ),
        )
        const stateByWorker: Record<string, AgentWorkerState | undefined> = {
          ...unwrap(agentForm.stateByWorker),
          ...(shouldCachePrevious
            ? {
                [previousId]: {
                  workingDir: previousWorkingDir,
                  directoryChoice: agentForm.directoryChoice,
                  checkoutPinId: agentForm.checkoutPinId,
                  git: previousGit,
                  initialGitMode: agentForm.initialGitMode,
                  scratch: binding.draft.scratch,
                  additionalDirs: [...agentForm.additionalDirs],
                  ...(agentForm.provider !== undefined
                    ? { provider: agentForm.provider }
                    : {}),
                  ...(agentForm.lastProvider !== undefined
                    ? { lastProvider: agentForm.lastProvider }
                    : {}),
                  options: {
                    ...unwrap(agentForm.options),
                  },
                  startupOptions: {
                    ...unwrap(agentForm.startupOptions),
                  },
                  resume: agentForm.resume,
                },
              }
            : {}),
        }
        const saved = stateByWorker[nextId]
        if (saved !== undefined) {
          restored = true
          nextWorkingDir = saved.workingDir
          const restoredGit = saved.git
            ? structuredClone(saved.git)
            : undefined
          gitMode.handleGitModeChange(restoredGit
            ? structuredClone(restoredGit)
            : { mode: GitMode.Current })
          binding.edit({
            workerId: nextId,
            workingDir: nextWorkingDir,
            directoryChoice: saved.directoryChoice,
            checkoutPinId: saved.checkoutPinId,
            git: restoredGit,
            initialGitMode: saved.initialGitMode,
            stateByWorker,
            additionalDirs: [...saved.additionalDirs],
            provider: saved.provider,
            lastProvider: saved.lastProvider,
            options: { ...saved.options },
            startupOptions: { ...saved.startupOptions },
            resume: saved.resume,
          }, user)
          binding.setScratch(saved.scratch, user)
        }
        else {
          nextWorkingDir = suggestedDir()
          reset(user)
          binding.edit({
            workerId: nextId,
            workingDir: nextWorkingDir,
            directoryChoice: 'suggested',
            stateByWorker,
            additionalDirs: [],
            options: {},
            startupOptions: {},
            provider: undefined,
            lastProvider: undefined,
          }, user)
        }
      }
      else {
        const termForm = binding.form
        const shouldCachePrevious = Boolean(
          previousId && (
            previousWorkingDir
            || termForm.directoryChoice !== 'suggested'
            || hasCustomGit
            || binding.draft.scratch
            || termForm.shell !== ''
            || termForm.shellStartDir !== ''
          ),
        )
        const stateByWorker: Record<string, TerminalWorkerState | undefined> = {
          ...unwrap(termForm.stateByWorker),
          ...(shouldCachePrevious
            ? {
                [previousId]: {
                  workingDir: previousWorkingDir,
                  directoryChoice: termForm.directoryChoice,
                  checkoutPinId: termForm.checkoutPinId,
                  git: previousGit,
                  initialGitMode: termForm.initialGitMode,
                  scratch: binding.draft.scratch,
                  shell: termForm.shell,
                  ...(termForm.initialShell !== undefined
                    ? { initialShell: termForm.initialShell }
                    : {}),
                  shellStartDir: termForm.shellStartDir,
                },
              }
            : {}),
        }
        const saved = stateByWorker[nextId]
        if (saved !== undefined) {
          restored = true
          nextWorkingDir = saved.workingDir
          const restoredGit = saved.git
            ? structuredClone(saved.git)
            : undefined
          gitMode.handleGitModeChange(restoredGit
            ? structuredClone(restoredGit)
            : { mode: GitMode.Current })
          binding.edit({
            workerId: nextId,
            workingDir: nextWorkingDir,
            directoryChoice: saved.directoryChoice,
            checkoutPinId: saved.checkoutPinId,
            git: restoredGit,
            initialGitMode: saved.initialGitMode,
            stateByWorker,
            shell: saved.shell,
            initialShell: saved.initialShell,
            shellStartDir: saved.shellStartDir,
          }, user)
          binding.setScratch(saved.scratch, user)
        }
        else {
          nextWorkingDir = suggestedDir()
          reset(user)
          binding.edit({
            workerId: nextId,
            workingDir: nextWorkingDir,
            directoryChoice: 'suggested',
            stateByWorker,
            shell: '',
            initialShell: undefined,
            shellStartDir: '',
          }, user)
        }
      }
      if (updateWorkerId)
        worker.setWorkerId(nextId)
      if (restored || nextWorkingDir !== worker.workingDir())
        worker.setWorkingDir(nextWorkingDir)
    })
  }
  function setWorkerId(id: string, canChange = () => !disposed && binding.isEditing()) {
    if (worker.workerId() === id || !canChange())
      return
    applyWorkerSwitch(worker.workerId(), id, true, true)
  }
  createEffect(on(
    () => [
      worker.workerId(),
      worker.getHomeDir(),
    ] as const,
    ([id, home], prev) => {
      if (!id)
        return
      const previousId = prev?.[0]
      if (previousId && previousId !== id && form.workerId !== id)
        applyWorkerSwitch(previousId, id, false, false)
      else if (form.workerId !== id)
        binding.edit({ workerId: id }, false)
      loadLaunchDirectory(binding, id, home)
    },
  ))
  createEffect(on(() => form.workingDir, (path) => {
    if (worker.workingDir() !== path)
      worker.setWorkingDir(path)
  }, { defer: true }))
  createEffect(on(worker.workingDir, (workingDir) => {
    if (workingDir !== form.workingDir)
      binding.edit({ workingDir }, false)
  }))
  createEffect(on(gitMode.currentIntent, git => binding.edit({ git }, false)))
  const isWorkerOnline = (id = worker.workerId()) => worker.workers().some(candidate => candidate.id === id)
  // The user did not choose a suggested folder, so a folder that is gone, such
  // as a deleted worktree, gives way to the next suggestion. The next one runs
  // through the same check.
  const folderCheck = createGuardedFetch<{ workerId: string, path: string }, boolean>({
    fetch: ({ workerId, path }, signal) => isLaunchFolderGone(workerId, path, signal),
    applySuccess: (gone, { workerId, path }) => {
      if (!gone || !binding.isEditing() || !canSuggestLaunchDirectory(binding)
        || worker.workerId() !== workerId || worker.workingDir() !== path) {
        return
      }
      const remembered = resolveDefaultWorkerDirectory(workerId)
      const next = remembered && remembered !== path
        ? remembered
        : worker.getHomeDir()
      if (next !== path)
        worker.setWorkingDir(next)
    },
  })
  const canCheckFolder = createMemo(() =>
    isWorkerOnline() && canSuggestLaunchDirectory(binding) && !binding.isFolderPending?.())
  createEffect(on([worker.workerId, worker.workingDir, canCheckFolder], ([workerId, path, canCheck]) => {
    void folderCheck.run(workerId && path && canCheck
      ? { workerId, path }
      : null)
  }))
  const captureValidation = () => {
    const workerId = worker.workerId()
    const workingDir = worker.workingDir()
    const { checkoutPinId } = form
    const { scratch } = binding.draft
    const additionalDirs = binding.mode === 'agent'
      ? [...binding.form.additionalDirs]
      : []
    return () => {
      if (disposed)
        return 'The launcher changed. Review the current draft before opening the tab.'
      if (!isWorkerOnline(workerId))
        return 'The selected Worker is offline.'
      if (worker.workerId() !== workerId)
        return 'The selected Worker changed. Review the draft before opening the tab.'
      const extraFoldersChanged = binding.mode === 'agent' && !shallowEqualArrays(binding.form.additionalDirs, additionalDirs)
      if (worker.workingDir() !== workingDir || form.checkoutPinId !== checkoutPinId || binding.draft.scratch !== scratch || extraFoldersChanged)
        return 'The selected folders changed. Review them before opening the tab.'
      return undefined
    }
  }
  return {
    ...worker,
    isWorkerOnline,
    captureValidation,
    setWorkerId,
    onSshWorkerConnected: async (id: string) => {
      const account = storageAccountId()
      const previousWorker = worker.workerId()
      const canChange = () => !disposed && binding.isEditing() && storageAccountId() === account && worker.workerId() === previousWorker
      if (!canChange())
        return
      await worker.refreshWorkers()
      if (canChange())
        setWorkerId(id, canChange)
    },
    setLocation: (workingDir: string, patch: Partial<CheckoutDraftBase> = {}) => {
      if (disposed || !binding.isEditing())
        return
      batch(() => {
        reset()
        binding.edit({
          workingDir,
          directoryChoice: 'selected',
          ...patch,
        })
        binding.setScratch(false)
        if (binding.mode === 'terminal')
          binding.edit({ shellStartDir: '' })
        worker.setWorkingDir(workingDir)
      })
    },
    restoreLocation: (snapshot: LocationUndoSnapshot) => {
      if (disposed || !binding.isEditing() || worker.workerId() !== snapshot.workerId)
        return
      batch(() => {
        const restoredGit = snapshot.git
          ? structuredClone(snapshot.git)
          : undefined
        gitMode.handleGitModeChange(restoredGit
          ? structuredClone(restoredGit)
          : { mode: GitMode.Current })
        binding.edit({
          workingDir: snapshot.workingDir,
          directoryChoice: snapshot.directoryChoice,
          checkoutPinId: snapshot.checkoutPinId,
          git: restoredGit,
          initialGitMode: snapshot.initialGitMode,
        })
        binding.setScratch(snapshot.scratch)
        if (binding.mode === 'agent') {
          binding.edit({
            additionalDirs: [...snapshot.additionalDirs],
            resume: snapshot.resume,
          })
        }
        worker.setWorkingDir(snapshot.workingDir)
      })
    },
  }
}

export type AdditionalDirectoryCapability = 'checking' | 'unknown' | 'startup' | 'unsupported' | 'supported'

export function canLaunchWithAdditionalDirs(capability: AdditionalDirectoryCapability | undefined) {
  return capability === 'supported' || capability === 'startup'
}

export const LaunchDirectories: Component<{
  binding: CheckoutLaunchBinding
  location: Pick<ReturnType<typeof useLaunchLocation>, 'workerId' | 'setLocation'> & Partial<Pick<ReturnType<typeof useLaunchLocation>, 'restoreLocation'>>
  tree: DirectoryTreeState
  repoGitStore: ReturnType<typeof createRepoGitStore>
  agent?: boolean
  additionalDirectoryCapability?: AdditionalDirectoryCapability
  retryProviderDiscovery?: () => void
  refreshScratchRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  /**
   * What happens with a scratch folder of this host, when it is not the one of a tab. Such a host does not offer the
   * previous folders, because LeapMux deletes them.
   */
  scratchNote?: string | undefined
  onClose?: () => void
}> = (props) => {
  const [picker, setPicker] = createSignal<'primary' | 'extra'>()
  const [mobileTab, setMobileTab] = createSignal<'quick' | 'browse'>('quick')
  const [path, setPath] = createSignal('')
  const [error, setError] = createSignal('')
  const [inventory, setInventory] = createSignal<ScratchFolder[]>()
  const [afterId, setAfterId] = createSignal('')
  /** The folder whose deletion waits for the confirmation. */
  const [deleting, setDeleting] = createSignal<ScratchFolder>()
  const [busy, setBusy] = createSignal(false)
  const [showAllPins, setShowAllPins] = createSignal(false)
  const [showAllRecent, setShowAllRecent] = createSignal(false)
  const isPhone = useViewportBelow(breakpoints.sm)
  let folderPopoverEl: HTMLElement | undefined
  let dismissScratchUndo: (() => void) | undefined
  const clearScratchUndo = () => {
    dismissScratchUndo?.()
    dismissScratchUndo = undefined
  }
  let disposed = false
  onCleanup(() => {
    disposed = true
    clearScratchUndo()
  })
  const form = () => props.binding.form
  const agentBinding = () => (props.binding.mode === 'agent'
    ? props.binding
    : undefined)
  const isScratch = () => props.binding.draft.scratch
  const additionalDirs = () => agentBinding()?.form.additionalDirs ?? []
  const showAddFolder = () => props.agent && !isScratch() && !!form().workingDir && form().directoryChoice !== 'retained'
  const pinnedPaths = createMemo(() => new Set(props.binding.pins.map(pin => pin.path)))
  const recentDirs = createMemo(() => props.binding.recent.filter(dir => !pinnedPaths().has(dir)))
  const hasQuickFolders = () => props.binding.pins.length > 0 || recentDirs().length > 0
  const normalizedPath = () => {
    const raw = path()
    // Preserve exact POSIX paths with trailing spaces picked from the directory
    // tree (e.g. `/.exact `), while trimming surrounding whitespace on inputs
    // pasted or typed with leading spaces (e.g. ` /repo `).
    return raw.trimStart() !== raw
      ? raw.trim()
      : raw
  }
  const closePicker = () => {
    const wasPrimaryDialog = isPhone() && picker() === 'primary'
    setPicker(undefined)
    setPath('')
    setError('')
    try {
      folderPopoverEl?.hidePopover()
    }
    catch {
      // Popover already closed or unmounted.
    }
    if (wasPrimaryDialog)
      props.onClose?.()
  }
  const openPhonePicker = () => {
    setMobileTab(hasQuickFolders()
      ? 'quick'
      : 'browse')
    setPicker('primary')
    setPath(form().workingDir)
    setError('')
  }
  const handlePhoneDialogClose = () => {
    if (picker() === 'primary')
      setPicker(undefined)
    setPath('')
    setError('')
    props.onClose?.()
  }
  createEffect(on(isPhone, () => {
    if (picker() === 'primary')
      closePicker()
  }, { defer: true }))
  let request: AbortController | undefined
  createEffect(on(() => props.location.workerId(), () => {
    request?.abort()
    clearScratchUndo()
    setInventory(undefined)
    setAfterId('')
    setBusy(false)
    setShowAllPins(false)
    setShowAllRecent(false)
    closePicker()
  }))
  onCleanup(() => request?.abort())
  const list = async () => {
    request?.abort()
    const current = new AbortController()
    request = current
    setBusy(true)
    setError('')
    try {
      const response = await workerPrivate.listScratchFolders(props.location.workerId(), {
        afterId: afterId(),
      }, { signal: current.signal })
      if (!current.signal.aborted) {
        setInventory(rows => [
          ...rows ?? [],
          ...response.folders,
        ])
        setAfterId(response.nextAfterId)
      }
    }
    catch (e) {
      if (!current.signal.aborted)
        setError(formatErrorMessage(e, 'Cannot list Scratch folders'))
    }
    finally {
      if (!current.signal.aborted)
        setBusy(false)
    }
  }
  createEffect(on(() => props.location.workerId(), (id) => {
    if (props.binding.draft.origin.showInventory && id && id === props.binding.draft.origin.workerId)
      void list()
  }))
  const captureUndoSnapshot = (): LocationUndoSnapshot => {
    const currentForm = form()
    return {
      workerId: props.location.workerId(),
      workingDir: currentForm.workingDir,
      directoryChoice: currentForm.directoryChoice,
      checkoutPinId: currentForm.checkoutPinId,
      git: currentForm.git
        ? structuredClone(unwrap(currentForm.git))
        : undefined,
      initialGitMode: currentForm.initialGitMode,
      scratch: isScratch(),
      additionalDirs: [
        ...additionalDirs(),
      ],
      resume: agentBinding()?.form.resume ?? '',
    }
  }
  const offerScratchUndo = (snapshot: LocationUndoSnapshot, retained: boolean) => {
    const hasCustomGit = (snapshot.git?.mode ?? snapshot.initialGitMode) !== snapshot.initialGitMode
    if ((snapshot.additionalDirs.length === 0 && !hasCustomGit) || !props.location.restoreLocation)
      return
    clearScratchUndo()
    dismissScratchUndo = showInfoToast(
      retained
        ? 'Switched to previous Scratch folder'
        : 'Switched to Scratch folder',
      {
        label: 'Undo',
        run: () => {
          dismissScratchUndo = undefined
          props.location.restoreLocation?.(snapshot)
        },
      },
    )
  }
  const choose = (value: string, pin = '', retained = false) => {
    const extra = picker() === 'extra' && !retained
    if (additionalDirs().includes(value) || (extra && form().workingDir === value)) {
      setError('Choose each folder only once.')
      return
    }
    const { binding, location } = props
    if (disposed || !binding.isEditing())
      return
    const snapshot = retained
      ? captureUndoSnapshot()
      : undefined
    clearScratchUndo()
    const stalePin = Boolean(binding.form.checkoutPinId && binding.isPinReady && !binding.isPinReady(binding.form.checkoutPinId))
    if (extra) {
      const ab = agentBinding()
      if (ab) {
        ab.edit({
          additionalDirs: [
            ...ab.form.additionalDirs,
            value,
          ],
        })
      }
    }
    else if (retained) {
      batch(() => {
        location.setLocation(value, { directoryChoice: 'retained' })
        agentBinding()?.edit({ additionalDirs: [] })
      })
      if (snapshot)
        offerScratchUndo(snapshot, true)
    }
    else if (value !== binding.form.workingDir || (pin && pin !== binding.form.checkoutPinId) || (!pin && stalePin)) {
      location.setLocation(value, { checkoutPinId: pin })
    }
    else if (form().directoryChoice === 'suggested') {
      binding.edit({ directoryChoice: 'selected' })
    }
    closePicker()
  }
  const change = (action: 'remove' | 'promote', index: number) => {
    clearScratchUndo()
    closePicker()
    const next = changeDirectories({
      workingDir: form().workingDir,
      additionalDirs: additionalDirs(),
    }, action, index)
    if (next.workingDir === form().workingDir) {
      agentBinding()?.edit({ additionalDirs: next.additionalDirs })
    }
    else {
      batch(() => {
        props.location.setLocation(next.workingDir)
        agentBinding()?.edit({ additionalDirs: next.additionalDirs })
      })
    }
  }
  function pick(kind: 'primary' | 'extra') {
    setPicker(kind)
    setError('')
    setPath(kind === 'primary'
      ? form().workingDir
      : '')
  }
  const scratch = () => {
    const { binding } = props
    if (disposed || !binding.isEditing())
      return
    const snapshot = captureUndoSnapshot()
    clearScratchUndo()
    closePicker()
    batch(() => {
      props.location.setLocation('')
      binding.setScratch(true)
      if (binding.mode === 'agent')
        binding.edit(scratchFormPatch('agent'))
      else
        binding.edit(scratchFormPatch('terminal'))
    })
    offerScratchUndo(snapshot, false)
  }
  // Without a scratch folder, the launcher suggests a folder again.
  const leaveScratch = () => {
    if (disposed || !props.binding.isEditing())
      return
    clearScratchUndo()
    batch(() => {
      props.binding.setScratch(false)
      props.binding.edit({ directoryChoice: 'suggested' })
    })
  }
  const deleteFolder = async (folder: ScratchFolder) => {
    const workerId = props.location.workerId()
    setBusy(true)
    setError('')
    try {
      await workerPrivate.deleteScratchFolder(workerId, { scratchId: folder.scratchId }, { waitWhileConnected: true, retryUnavailable: false })
      if (!disposed && props.location.workerId() === workerId) {
        setInventory(rows => rows?.filter(row => row.scratchId !== folder.scratchId))
        // A launch in the deleted folder fails, so the launcher suggests a folder again.
        if (props.binding.isEditing() && form().workingDir === folder.path)
          props.location.setLocation('', { directoryChoice: 'suggested' })
      }
    }
    catch (e) {
      if (!disposed && props.location.workerId() === workerId)
        setError(formatErrorMessage(e, 'Cannot delete the scratch folder'))
    }
    finally {
      if (!disposed && props.location.workerId() === workerId)
        setBusy(false)
    }
  }
  const reloadScratchInventory = (closeFirst: boolean): Promise<void> => {
    if (closeFirst)
      closePicker()
    setInventory(undefined)
    setAfterId('')
    return list()
  }
  useActionRef(() => props.refreshScratchRef, async () => {
    if ((inventory() !== undefined || error() !== undefined) && props.location.workerId())
      await reloadScratchInventory(false)
  })
  const isFolderSelected = (dir: string, pinId = '') => (
    (form().workingDir === dir && (!pinId || !form().checkoutPinId || form().checkoutPinId === pinId))
    || additionalDirs().includes(dir)
  )
  const renderQuickFolderColumn = (opts: {
    title: string
    testId: string
    icon: typeof Pin
    items: () => readonly { path: string, pinId?: string }[]
    showAll: () => boolean
    toggleShowAll: () => void
  }) => (
    <Show when={opts.items().length > 0}>
      <div class={css.suggestionColumn} data-testid={opts.testId}>
        <span class={css.quickSectionOverline}>{opts.title}</span>
        <For each={opts.showAll()
          ? opts.items()
          : opts.items().slice(0, QUICK_FOLDER_PREVIEW_LIMIT)}
        >
          {(item) => {
            const label = splitQuickFolderLabel(item.path)
            return (
              <Tooltip text={item.path} showWhen="clipped">
                <button
                  type="button"
                  class={css.quickRow}
                  data-active={isFolderSelected(item.path, item.pinId)
                    ? 'true'
                    : 'false'}
                  onClick={() => choose(item.path, item.pinId)}
                >
                  <span class={css.suggestionIconSlot}>
                    <Icon icon={opts.icon} size="xs" class={css.suggestionIcon} />
                  </span>
                  <span class={css.suggestionText}>
                    <span class={css.suggestionName}>{label.name}</span>
                    <Show when={label.parent}>
                      <PathTail path={label.parent} class={css.suggestionPath} />
                    </Show>
                  </span>
                </button>
              </Tooltip>
            )
          }}
        </For>
        <Show when={opts.items().length > QUICK_FOLDER_PREVIEW_LIMIT}>
          <button
            type="button"
            class={css.suggestionToggle}
            onClick={opts.toggleShowAll}
          >
            {opts.showAll()
              ? 'Show Fewer'
              : `Show All (${opts.items().length})`}
          </button>
        </Show>
      </div>
    </Show>
  )
  const renderQuickFolders = () => (
    <Show when={hasQuickFolders()}>
      <div class={css.quickFoldersList} data-testid="launcher-quick-folders">
        {renderQuickFolderColumn({
          title: 'Pinned',
          testId: 'launcher-pinned-folders',
          icon: Pin,
          items: () => props.binding.pins,
          showAll: showAllPins,
          toggleShowAll: () => setShowAllPins(open => !open),
        })}
        {renderQuickFolderColumn({
          title: 'Recent',
          testId: 'launcher-recent-folders',
          icon: Clock,
          items: () => recentDirs().map(dir => ({ path: dir })),
          showAll: showAllRecent,
          toggleShowAll: () => setShowAllRecent(open => !open),
        })}
      </div>
    </Show>
  )
  const renderDirectoryPicker = (opts: {
    showCancel: () => boolean
    cancelLabel: string
    markInlineCancel?: boolean
    layout: 'fill' | 'inline-split' | 'inline'
    inDialog?: boolean
  }) => {
    const selector = (
      <DirectorySelector
        fill={opts.layout !== 'inline'}
        shortcutActive={opts.inDialog
          ? undefined
          : props.binding.shortcutsActive}
        tree={props.tree}
        repoGitStore={props.repoGitStore}
        state={{
          workerId: props.location.workerId,
          workingDir: path,
          setWorkingDir: setPath,
        }}
      />
    )
    const actions = (
      <>
        <Show when={opts.showCancel()}>
          <button
            type="button"
            class="outline"
            {...(opts.markInlineCancel
              ? { 'data-cancel-folder-selection': '' }
              : {})}
            onClick={closePicker}
          >
            {opts.cancelLabel}
          </button>
        </Show>
        <button type="button" disabled={!path().trim()} onClick={() => choose(normalizedPath())}>Use Folder</button>
      </>
    )
    if (opts.layout === 'inline') {
      return (
        <div class={css.picker}>
          {selector}
          <div class={css.pickerFooter}>{actions}</div>
        </div>
      )
    }
    return (
      <>
        <div class={opts.layout === 'inline-split'
          ? css.inlineBrowseBody
          : css.browseBody}
        >
          {selector}
        </div>
        <div class={css.browseFooter}>{actions}</div>
      </>
    )
  }
  const canShowScratchButton = () => {
    if (isScratch())
      return false
    // An agent that resumes a session or forks with its history keeps the folder of that session.
    const ab = agentBinding()
    return !ab || (!ab.form.resume && !(props.binding.draft.origin.forkId && ab.form.history))
  }
  const primaryChipLabel = () => {
    const dir = form().workingDir
    if (!dir)
      return 'Choose Folder'
    return splitQuickFolderLabel(dir).name || dir
  }
  const offersPreviousFolders = () => props.scratchNote === undefined
  const renderScratchTriggers = (closeFirst: boolean, variant: 'rail' | 'bar' | 'inline') => (
    <Show when={canShowScratchButton() || offersPreviousFolders()}>
      <Show
        when={variant === 'rail'}
        fallback={(
          <div class={variant === 'bar'
            ? css.scratchInventoryTriggerBar
            : css.scratchInventoryTriggerRow}
          >
            <Show when={canShowScratchButton()} fallback={<span />}>
              <button type="button" class={css.subtleGhostAction} onClick={scratch}>
                <Icon icon={Box} size="xs" />
                Use Scratch Folder
              </button>
            </Show>
            <Show when={offersPreviousFolders()}>
              <button
                type="button"
                class={css.subtleGhostAction}
                disabled={busy()}
                onClick={() => reloadScratchInventory(closeFirst)}
              >
                <Icon icon={Clock} size="xs" />
                Previous Scratch Folders
              </button>
            </Show>
          </div>
        )}
      >
        <div class={css.quickRailScratch}>
          <Show when={canShowScratchButton()}>
            <button type="button" class={css.quickRailScratchAction} onClick={scratch}>
              <Icon icon={Box} size="xs" class={css.suggestionIcon} />
              Use Scratch Folder
            </button>
          </Show>
          <Show when={offersPreviousFolders()}>
            <button
              type="button"
              class={css.quickRailScratchAction}
              disabled={busy()}
              onClick={() => reloadScratchInventory(closeFirst)}
            >
              <Icon icon={Clock} size="xs" class={css.suggestionIcon} />
              Previous Scratch Folders
            </button>
          </Show>
        </div>
      </Show>
    </Show>
  )
  const renderCurrentFolderBar = (barClass: string) => (
    <Show when={form().workingDir}>
      <div class={barClass}>
        <div class={css.folderIdentity}>
          <Icon icon={Folder} size="sm" class={css.folderIcon} />
          <PathTail path={form().workingDir} class={css.path} mutedPrefix strongName tooltip />
        </div>
        <div class={css.folderActions}>
          <button type="button" class={`outline ${css.compactActionButton}`} disabled={!!additionalDirs().length} onClick={() => change('remove', -1)}>
            Remove
          </button>
        </div>
      </div>
    </Show>
  )
  // With Scratch, the button has only its arrow, and it belongs to the Scratch chip beside it. So the word stands there
  // once, one click on it returns to a folder, and the menu selects another one.
  const renderPrimaryChipButton = (triggerProps?: DropdownTriggerProps) => (
    <Tooltip text={isScratch()
      ? 'Choose Folder'
      : form().workingDir}
    >
      <button
        type="button"
        class={isScratch()
          ? contextCss.chipScratchMenu
          : showAddFolder()
            ? `${contextCss.chip} ${contextCss.chipJoinedStart}`
            : contextCss.chip}
        data-testid="choose-primary"
        data-full-path={form().workingDir || undefined}
        aria-label={isScratch()
          ? 'Choose Folder'
          : `Folder: ${form().workingDir}`}
        aria-expanded={triggerProps
          ? triggerProps['aria-expanded']
          : picker() === 'primary'}
        ref={triggerProps?.ref}
        onPointerDown={() => triggerProps?.onPointerDown()}
        onClick={() => (triggerProps
          ? triggerProps.onClick()
          : openPhonePicker())}
      >
        <Show when={!isScratch()}>
          <Icon icon={Folder} size="xs" class={contextCss.chipIcon} />
          <span
            class={contextCss.chipLabel}
            data-testid={form().workingDir
              ? 'primary-directory'
              : undefined}
            data-full-path={form().workingDir || undefined}
          >
            {primaryChipLabel()}
          </span>
        </Show>
        <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
      </button>
    </Tooltip>
  )

  return (
    <div class={contextCss.chipSection}>
      <Show when={deleting()} keyed>
        {folder => (
          <ConfirmDialog
            title="Delete Scratch Folder"
            confirmLabel="Delete"
            danger
            onConfirm={() => {
              setDeleting(undefined)
              void deleteFolder(folder)
            }}
            onCancel={() => setDeleting(undefined)}
          >
            <p>This deletes every file in the folder. You cannot undo it.</p>
            <PathTail path={folder.path} class={css.path} mutedPrefix strongName tooltip />
          </ConfirmDialog>
        )}
      </Show>
      <div class={contextCss.chipItem}>
        <Show
          when={form().workingDir || isScratch()}
          fallback={(
            <span
              class={contextCss.chip}
              data-active="true"
              data-testid="choose-primary"
            >
              <Icon icon={Folder} size="xs" class={contextCss.chipIcon} />
              <span class={contextCss.chipLabel}>Choose Folder</span>
            </span>
          )}
        >
          <Show
            when={!isPhone()}
            fallback={(
              <>
                {renderPrimaryChipButton()}
                <Show when={picker() === 'primary'}>
                  <Dialog
                    title="Choose Folder"
                    tall
                    class={contextCss.folderDialog}
                    data-testid="launcher-folder-dialog"
                    onClose={handlePhoneDialogClose}
                  >
                    {renderCurrentFolderBar(css.folderDialogCurrentStrip)}
                    <Show when={error()}>
                      {message => (
                        <div class={css.folderPickerErrorWrap}>
                          <p class={css.alertBanner} role="alert">{message()}</p>
                        </div>
                      )}
                    </Show>
                    <Show when={hasQuickFolders()}>
                      <div class={css.folderDialogTabs}>
                        <PillGroup<'quick' | 'browse'>
                          label="Folder picker view"
                          options={[
                            { key: 'quick', label: 'Quick' },
                            { key: 'browse', label: 'Browse' },
                          ]}
                          selectedKey={mobileTab()}
                          onSelect={setMobileTab}
                        />
                      </div>
                    </Show>
                    <Show
                      when={hasQuickFolders() && mobileTab() === 'quick'}
                      fallback={(
                        <div class={css.browsePane}>
                          {renderDirectoryPicker({
                            showCancel: () => true,
                            cancelLabel: 'Cancel',
                            layout: 'fill',
                            inDialog: true,
                          })}
                          <Show when={!hasQuickFolders()}>
                            {renderScratchTriggers(true, 'bar')}
                          </Show>
                        </div>
                      )}
                    >
                      <div class={css.mobileQuickPane}>
                        <div class={css.quickRailScroll}>
                          {renderQuickFolders()}
                        </div>
                        {renderScratchTriggers(true, 'rail')}
                      </div>
                    </Show>
                  </Dialog>
                </Show>
              </>
            )}
          >
            <DropdownMenu
              as="div"
              class={hasQuickFolders()
                ? `${contextCss.folderPopover} ${contextCss.folderPopoverWide}`
                : contextCss.folderPopover}
              data-testid="launcher-folder-popover"
              popoverRef={(el) => { folderPopoverEl = el }}
              onToggle={(open) => {
                if (open) {
                  setPicker('primary')
                  setPath(form().workingDir)
                }
                else {
                  if (picker() === 'primary')
                    setPicker(undefined)
                  setError('')
                  props.onClose?.()
                }
              }}
              trigger={triggerProps => renderPrimaryChipButton(triggerProps)}
            >
              {renderCurrentFolderBar(css.folderPopoverHeader)}
              <Show when={picker() === 'primary'
                ? error()
                : ''}
              >
                {message => (
                  <div class={css.folderPickerErrorWrap}>
                    <p class={css.alertBanner} role="alert">{message()}</p>
                  </div>
                )}
              </Show>
              <div class={css.folderPopoverBody}>
                <Show when={hasQuickFolders()}>
                  <aside class={css.quickRail}>
                    <div class={css.quickRailScroll}>
                      {renderQuickFolders()}
                    </div>
                    {renderScratchTriggers(true, 'rail')}
                  </aside>
                </Show>
                <div class={css.browsePane}>
                  <Show when={picker() === 'primary'}>
                    {renderDirectoryPicker({
                      showCancel: () => true,
                      cancelLabel: 'Cancel',
                      layout: 'fill',
                    })}
                  </Show>
                </div>
              </div>
              <Show when={!hasQuickFolders()}>
                {renderScratchTriggers(true, 'bar')}
              </Show>
            </DropdownMenu>
          </Show>
        </Show>
        <Show when={isScratch()}>
          <button
            type="button"
            class={`${contextCss.chip} ${contextCss.chipJoinedStart}`}
            data-testid="launcher-scratch"
            aria-pressed={true}
            data-active="true"
            onClick={leaveScratch}
          >
            <Icon icon={Box} size="xs" class={contextCss.chipIcon} />
            <span class={contextCss.chipLabel}>Scratch</span>
          </button>
        </Show>
        <Show when={showAddFolder()}>
          <Tooltip text="Add Folder" ariaLabel>
            <button
              type="button"
              class={contextCss.chipIconAddon}
              disabled={!canLaunchWithAdditionalDirs(props.additionalDirectoryCapability)}
              onClick={() => pick('extra')}
            >
              <Icon icon={Plus} size="xs" />
            </button>
          </Tooltip>
        </Show>
      </div>
      <Show when={canShowScratchButton()}>
        <div class={contextCss.chipItem}>
          <button
            type="button"
            class={contextCss.chip}
            data-testid="launcher-scratch"
            aria-pressed={false}
            onClick={scratch}
          >
            <Icon icon={Box} size="xs" class={contextCss.chipIcon} />
            <span class={contextCss.chipLabel}>Scratch</span>
          </button>
        </div>
      </Show>

      <Show when={additionalDirs().length > 0}>
        <div class={contextCss.secondaryRow}>
          <For each={additionalDirs()}>
            {(dir, index) => (
              <span class={contextCss.dirPill}>
                <Icon icon={Folder} size="xs" class={contextCss.chipIcon} />
                <PathTail
                  path={dir}
                  class={contextCss.dirPillPath}
                  mutedPrefix
                  strongName
                  tooltip
                  data-testid="additional-directory"
                  data-full-path={dir}
                />
                <span class={contextCss.dirPillActions}>
                  <button type="button" class={contextCss.dirPillAction} onClick={() => change('promote', index())}>Make Primary</button>
                  <button type="button" class={contextCss.dirPillRemove} aria-label={`Remove ${dir}`} onClick={() => change('remove', index())}>Remove</button>
                </span>
              </span>
            )}
          </For>
        </div>
      </Show>

      <Show when={(!form().workingDir && !isScratch()) || picker() === 'extra' || isScratch() || (props.agent && additionalDirs().length > 0 && (props.additionalDirectoryCapability === 'unsupported' || props.additionalDirectoryCapability === 'startup' || props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || (showAddFolder() && (props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || inventory() || (error() && picker() !== 'primary')}>
        <div class={`${contextCss.attachedPanel} ${contextCss.attachedFolder}`}>
          <Show when={isScratch()}>
            <div class={css.scratchBanner}>
              <div class={css.scratchTitle}>
                <Icon icon={Box} size="sm" />
                Scratch on this Worker
              </div>
              <p class={css.subtleNote}>{props.scratchNote ?? 'Start in a new folder on this Worker. Files remain after you close the tab.'}</p>
              <Show when={offersPreviousFolders()}>
                <div class={css.folderActions}>
                  <button
                    type="button"
                    class={`outline ${css.compactActionButton}`}
                    disabled={busy()}
                    onClick={() => reloadScratchInventory(false)}
                  >
                    <Icon icon={Clock} size="xs" />
                    Previous Scratch Folders
                  </button>
                </div>
              </Show>
            </div>
          </Show>

          <Show when={(!form().workingDir && !isScratch()) || picker() === 'extra'}>
            <Show
              when={hasQuickFolders()}
              fallback={(
                <>
                  {renderDirectoryPicker({
                    showCancel: () => picker() === 'extra',
                    cancelLabel: 'Cancel Selection',
                    markInlineCancel: true,
                    layout: 'inline',
                  })}
                  <Show when={!form().workingDir && !isScratch()}>
                    {renderScratchTriggers(false, 'inline')}
                  </Show>
                </>
              )}
            >
              <div class={css.inlineFolderSplit}>
                <aside class={css.quickRail}>
                  <div class={css.quickRailScroll}>
                    {renderQuickFolders()}
                  </div>
                  <Show when={!form().workingDir && !isScratch()}>
                    {renderScratchTriggers(false, 'rail')}
                  </Show>
                </aside>
                <div class={css.browsePane}>
                  {renderDirectoryPicker({
                    showCancel: () => picker() === 'extra',
                    cancelLabel: 'Cancel Selection',
                    markInlineCancel: true,
                    layout: 'inline-split',
                  })}
                </div>
              </div>
            </Show>
          </Show>

          <Show when={props.agent && additionalDirs().length > 0}>
            <Show when={props.additionalDirectoryCapability === 'unsupported'}>
              <div class={css.alertBanner} role="alert">
                <span>Choose another agent, or use only the primary folder.</span>
                <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => agentBinding()?.edit({ additionalDirs: [] })}>Use Primary Only</button>
              </div>
            </Show>
            <Show when={props.additionalDirectoryCapability === 'startup'}>
              <p class={css.statusBanner} role="status">The agent checks additional folders when it starts.</p>
            </Show>
          </Show>

          <Show when={showAddFolder() || (props.agent && additionalDirs().length > 0)}>
            <Show when={props.additionalDirectoryCapability === 'checking'}>
              <p class={css.statusBanner} role="status">Checking additional folder support…</p>
            </Show>
            <Show when={props.additionalDirectoryCapability === 'unknown'}>
              <div class={css.statusBanner} role="status">
                <span>Additional folder support is unknown.</span>
                <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => props.retryProviderDiscovery?.()}>Retry Checking Folder Support</button>
              </div>
            </Show>
          </Show>

          <Show when={inventory()}>
            {rows => (
              <div class={css.section}>
                <p class={css.subtleNote}>These folders stay on this Worker after close. Open a folder to view its files in Files.</p>
                <For each={rows()} fallback={<span class={css.subtleNote}>No retained folders found.</span>}>
                  {folder => (
                    <div class={css.inventoryRow}>
                      <button type="button" class={`outline ${css.inventoryPathButton}`} onClick={() => choose(folder.path, '', true)}>
                        <Icon icon={Folder} size="xs" class={css.suggestionIcon} />
                        <span>{folder.path}</span>
                      </button>
                      <span class={css.inventoryAge}><RelativeTimeAgo timestamp={folder.createdAt} /></span>
                      <button type="button" class={`outline ${css.compactActionButton}`} aria-label={`Copy Path for ${folder.path}`} onClick={() => void copyTextToClipboard(folder.path)}>Copy Path</button>
                      <button
                        type="button"
                        class={`outline ${css.compactActionButton}`}
                        data-variant="danger"
                        disabled={busy()}
                        aria-label={`Delete ${folder.path}`}
                        onClick={() => setDeleting(folder)}
                      >
                        Delete
                      </button>
                    </div>
                  )}
                </For>
                <Show when={afterId()}>
                  <div>
                    <button type="button" class={`outline ${css.compactActionButton}`} disabled={busy()} onClick={() => void list()}>More Folders</button>
                  </div>
                </Show>
              </div>
            )}
          </Show>

          <Show when={picker() !== 'primary'
            ? error()
            : ''}
          >
            {message => <p class={css.alertBanner} role="alert">{message()}</p>}
          </Show>
        </div>
      </Show>
    </div>
  )
}
