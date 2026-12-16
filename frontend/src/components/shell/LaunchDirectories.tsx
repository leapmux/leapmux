import type { Component } from 'solid-js'
import type { CheckoutLaunchBinding } from './useLauncher'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { ScratchFolder } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { DirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import type { WorkerDialog } from '~/hooks/useWorkerDialog'
import type { CheckoutDraftBase } from '~/stores/draftTabs.store'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Box from 'lucide-solid/icons/box'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Clock from 'lucide-solid/icons/clock'
import Folder from 'lucide-solid/icons/folder'
import Pin from 'lucide-solid/icons/pin'
import Plus from 'lucide-solid/icons/plus'
import { batch, createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { Dialog } from '~/components/common/Dialog'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { PathTail } from '~/components/common/PathTail'
import { PillGroup } from '~/components/common/PillGroup'
import { Tooltip } from '~/components/common/Tooltip'
import { GitMode } from '~/hooks/useGitModeState'
import { useViewportBelow } from '~/hooks/useViewportBelow'
import { storageAccountId } from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { splitQuickFolderLabel } from '~/lib/paths'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { resolveDefaultWorkerDirectory } from '~/lib/workerLaunchDirectory'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { breakpoints } from '~/styles/tokens'
import { DirectorySelector } from './DirectorySelector'
import * as contextCss from './LauncherContextBar.css'
import { useActionRef } from './launcherHelpers'
import * as css from './TabLauncher.css'
import { loadLaunchDirectory } from './useLauncher'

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

export function useLaunchLocation(binding: CheckoutLaunchBinding, dialog: WorkerDialog) {
  const { worker, gitMode } = dialog
  const { form } = binding
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  const reset = () => {
    gitMode.handleGitModeChange({ mode: GitMode.Current })
    binding.edit({
      git: undefined,
      checkoutPinId: '',
      initialGitMode: GitMode.Current,
    })
    if (binding.mode === 'agent')
      binding.edit({ resume: '' })
  }
  const applyWorkerSwitch = (previousId: string, nextId: string, user: boolean, updateWorkerId: boolean) => {
    batch(() => {
      const previousWorkingDir = updateWorkerId
        ? worker.workingDir()
        : form.workingDir
      const shouldCachePrevious = Boolean(previousId && (previousWorkingDir || form.directoryChoice !== 'suggested'))
      const directoriesByWorker = {
        ...form.directoriesByWorker,
        ...(shouldCachePrevious
          ? {
              [previousId]: {
                workingDir: previousWorkingDir,
                directoryChoice: form.directoryChoice,
              },
            }
          : {}),
      }
      const choice = directoriesByWorker[nextId]
      const suggestedDir = choice === undefined && !binding.draft.origin.showInventory
        ? resolveDefaultWorkerDirectory(nextId, workerInfoStore.getHomeDir(nextId))
        : ''
      const nextWorkingDir = choice !== undefined
        ? choice.workingDir
        : suggestedDir
      reset()
      binding.edit({
        workerId: nextId,
        workingDir: nextWorkingDir,
        directoryChoice: choice?.directoryChoice ?? 'suggested',
        directoriesByWorker,
      }, user)
      if (binding.mode === 'agent') {
        binding.edit({
          additionalDirs: [],
          scratch: false,
          options: {},
          startupOptions: {},
          provider: undefined,
          lastProvider: undefined,
        }, user)
      }
      else {
        binding.edit({
          shell: '',
          initialShell: undefined,
          shellStartDir: '',
        }, user)
      }
      if (updateWorkerId)
        worker.setWorkerId(nextId)
      if (choice !== undefined || nextWorkingDir !== worker.workingDir())
        worker.setWorkingDir(nextWorkingDir)
    })
  }
  function setWorkerId(id: string, canChange = () => !disposed && binding.isEditing()) {
    if (worker.workerId() === id)
      return
    const change = () => {
      if (!canChange())
        return
      applyWorkerSwitch(worker.workerId(), id, true, true)
    }
    const hasCustomGit = (form.git?.mode ?? form.initialGitMode) !== form.initialGitMode
    const hasAgentGrants = binding.mode === 'agent' && (binding.form.additionalDirs.length > 0 || binding.form.scratch)
    const hasExplicitPrimary = Boolean(form.workingDir && form.directoryChoice !== 'suggested')
    if (hasExplicitPrimary || hasAgentGrants || hasCustomGit)
      binding.confirm('Changing Workers clears the current directory grants and Git options.', change)
    else
      change()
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
  const captureValidation = () => {
    const workerId = worker.workerId()
    const workingDir = worker.workingDir()
    const { checkoutPinId } = form
    const scratch = binding.mode === 'agent'
      ? binding.form.scratch
      : false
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
      const agentFoldersChanged = binding.mode === 'agent'
        && (binding.form.scratch !== scratch || !shallowEqualArrays(binding.form.additionalDirs, additionalDirs))
      if (worker.workingDir() !== workingDir || form.checkoutPinId !== checkoutPinId || agentFoldersChanged)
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
        if (binding.mode === 'agent')
          binding.edit({ scratch: false })
        else
          binding.edit({ shellStartDir: '' })
        worker.setWorkingDir(workingDir)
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
  location: Pick<ReturnType<typeof useLaunchLocation>, 'workerId' | 'setLocation'>
  tree: DirectoryTreeState
  repoGitStore: ReturnType<typeof createRepoGitStore>
  agent?: boolean
  additionalDirectoryCapability?: AdditionalDirectoryCapability
  retryProviderDiscovery?: () => void
  refreshScratchRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  onClose?: () => void
}> = (props) => {
  const [picker, setPicker] = createSignal<'primary' | 'extra'>()
  const [mobileTab, setMobileTab] = createSignal<'quick' | 'browse'>('quick')
  const [path, setPath] = createSignal('')
  const [error, setError] = createSignal('')
  const [inventory, setInventory] = createSignal<ScratchFolder[]>()
  const [afterId, setAfterId] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [showAllPins, setShowAllPins] = createSignal(false)
  const [showAllRecent, setShowAllRecent] = createSignal(false)
  const isPhone = useViewportBelow(breakpoints.sm)
  let folderPopoverEl: HTMLElement | undefined
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  const form = () => props.binding.form
  const agentBinding = () => (props.binding.mode === 'agent'
    ? props.binding
    : undefined)
  const isScratch = () => agentBinding()?.form.scratch ?? false
  const additionalDirs = () => agentBinding()?.form.additionalDirs ?? []
  const hasConfirmedDirectories = () => Boolean(form().workingDir && form().directoryChoice !== 'suggested') || additionalDirs().length > 0
  const showAddFolder = () => props.agent && !!form().workingDir && form().directoryChoice !== 'retained'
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
    if (props.agent && props.binding.draft.origin.showInventory && id && id === props.binding.draft.origin.workerId)
      void list()
  }))
  const choose = (value: string, pin = '', retained = false) => {
    const extra = picker() === 'extra' && !retained
    if (additionalDirs().includes(value) || (extra && form().workingDir === value)) {
      setError('Choose each folder only once.')
      return
    }
    const { binding, location } = props
    const select = () => {
      if (disposed || !binding.isEditing())
        return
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
      }
      else if (value !== binding.form.workingDir || (pin && pin !== binding.form.checkoutPinId) || (!pin && stalePin)) {
        location.setLocation(value, { checkoutPinId: pin })
      }
      else if (form().directoryChoice === 'suggested') {
        binding.edit({ directoryChoice: 'selected' })
      }
      closePicker()
    }
    if (retained && hasConfirmedDirectories())
      binding.confirm('Use this Scratch folder and remove the selected folders from this launch?', select)
    else
      select()
  }
  const change = (action: 'remove' | 'promote', index: number) => {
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
    const select = () => {
      if (disposed || !props.binding.isEditing())
        return
      closePicker()
      batch(() => {
        props.location.setLocation('')
        agentBinding()?.edit({ scratch: true, additionalDirs: [] })
      })
    }
    if (hasConfirmedDirectories())
      props.binding.confirm('Use a new Scratch folder and remove the selected folders from this launch?', select)
    else
      select()
  }
  const reloadScratchInventory = (closeFirst: boolean): Promise<void> => {
    if (closeFirst)
      closePicker()
    setInventory(undefined)
    setAfterId('')
    return list()
  }
  useActionRef(() => props.refreshScratchRef, async () => {
    if (props.agent && (inventory() !== undefined || error() !== undefined) && props.location.workerId())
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
              ? 'Show fewer'
              : `Show all (${opts.items().length})`}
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
        <button type="button" disabled={!path().trim()} onClick={() => choose(normalizedPath())}>Use folder</button>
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
    const ab = agentBinding()
    return Boolean(props.agent && ab && !ab.form.scratch && !ab.form.resume && !(props.binding.draft.origin.forkId && ab.form.history))
  }
  const primaryChipLabel = () => {
    if (isScratch())
      return 'Scratch'
    const dir = form().workingDir
    if (!dir)
      return 'Choose folder'
    return splitQuickFolderLabel(dir).name || dir
  }
  const renderScratchTriggers = (closeFirst: boolean, variant: 'rail' | 'bar' | 'inline') => (
    <Show when={props.agent}>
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
                Use Scratch folder
              </button>
            </Show>
            <button
              type="button"
              class={css.subtleGhostAction}
              disabled={busy()}
              onClick={() => reloadScratchInventory(closeFirst)}
            >
              <Icon icon={Clock} size="xs" />
              Previous Scratch folders
            </button>
          </div>
        )}
      >
        <div class={css.quickRailScratch}>
          <Show when={canShowScratchButton()}>
            <button type="button" class={css.quickRailScratchAction} onClick={scratch}>
              <Icon icon={Box} size="xs" class={css.suggestionIcon} />
              Use Scratch folder
            </button>
          </Show>
          <button
            type="button"
            class={css.quickRailScratchAction}
            disabled={busy()}
            onClick={() => reloadScratchInventory(closeFirst)}
          >
            <Icon icon={Clock} size="xs" class={css.suggestionIcon} />
            Previous Scratch folders
          </button>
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
  const renderPrimaryChipButton = (triggerProps?: DropdownTriggerProps) => (
    <Tooltip text={isScratch()
      ? 'Scratch on this Worker'
      : form().workingDir}
    >
      <button
        type="button"
        class={showAddFolder()
          ? `${contextCss.chip} ${contextCss.chipJoinedStart}`
          : contextCss.chip}
        data-testid="choose-primary"
        data-full-path={form().workingDir || undefined}
        data-active={isScratch()
          ? 'true'
          : undefined}
        aria-label={isScratch()
          ? 'Scratch folder'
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
        <Icon
          icon={isScratch()
            ? Box
            : Folder}
          size="xs"
          class={contextCss.chipIcon}
        />
        <span
          class={contextCss.chipLabel}
          data-testid={form().workingDir
            ? 'primary-directory'
            : undefined}
          data-full-path={form().workingDir || undefined}
        >
          {primaryChipLabel()}
        </span>
        <Icon icon={ChevronDown} size="xs" class={contextCss.chipChevron} />
      </button>
    </Tooltip>
  )

  return (
    <div class={contextCss.chipSection}>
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
              <span class={contextCss.chipLabel}>Choose folder</span>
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
                    title="Choose folder"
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
        <Show when={showAddFolder()}>
          <Tooltip text="Add folder" ariaLabel>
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
                  <button type="button" class={contextCss.dirPillAction} onClick={() => change('promote', index())}>Make primary</button>
                  <button type="button" class={contextCss.dirPillRemove} aria-label={`Remove ${dir}`} onClick={() => change('remove', index())}>Remove</button>
                </span>
              </span>
            )}
          </For>
        </div>
      </Show>

      <Show when={(!form().workingDir && !isScratch()) || picker() === 'extra' || isScratch() || (props.agent && additionalDirs().length > 0 && (props.additionalDirectoryCapability === 'unsupported' || props.additionalDirectoryCapability === 'startup' || props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || (showAddFolder() && (props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || (props.agent && inventory()) || (error() && picker() !== 'primary')}>
        <div class={`${contextCss.attachedPanel} ${contextCss.attachedFolder}`}>
          <Show when={isScratch()}>
            <div class={css.scratchBanner}>
              <div class={css.scratchTitle}>
                <Icon icon={Box} size="sm" />
                Scratch on this Worker
              </div>
              <p class={css.subtleNote}>Start in a new folder on this Worker. Files remain after you close the tab.</p>
              <div class={css.folderActions}>
                <button
                  type="button"
                  class={`outline ${css.compactActionButton}`}
                  disabled={busy()}
                  onClick={() => reloadScratchInventory(false)}
                >
                  <Icon icon={Clock} size="xs" />
                  Previous Scratch folders
                </button>
              </div>
            </div>
          </Show>

          <Show when={(!form().workingDir && !isScratch()) || picker() === 'extra'}>
            <Show
              when={hasQuickFolders()}
              fallback={(
                <>
                  {renderDirectoryPicker({
                    showCancel: () => picker() === 'extra',
                    cancelLabel: 'Cancel selection',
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
                    cancelLabel: 'Cancel selection',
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
                <span>Change provider or use only the primary folder.</span>
                <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => agentBinding()?.edit({ additionalDirs: [] })}>Use primary only</button>
              </div>
            </Show>
            <Show when={props.additionalDirectoryCapability === 'startup'}>
              <p class={css.statusBanner} role="status">The provider checks additional folders at startup.</p>
            </Show>
          </Show>

          <Show when={showAddFolder() || (props.agent && additionalDirs().length > 0)}>
            <Show when={props.additionalDirectoryCapability === 'checking'}>
              <p class={css.statusBanner} role="status">Checking additional folder support…</p>
            </Show>
            <Show when={props.additionalDirectoryCapability === 'unknown'}>
              <div class={css.statusBanner} role="status">
                <span>Additional folder support is unknown.</span>
                <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => props.retryProviderDiscovery?.()}>Retry checking folder support</button>
              </div>
            </Show>
          </Show>

          <Show when={props.agent && inventory()}>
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
                      <button type="button" class={`outline ${css.compactActionButton}`} aria-label={`Copy path for ${folder.path}`} onClick={() => void copyTextToClipboard(folder.path)}>Copy path</button>
                    </div>
                  )}
                </For>
                <Show when={afterId()}>
                  <div>
                    <button type="button" class={`outline ${css.compactActionButton}`} disabled={busy()} onClick={() => void list()}>More folders</button>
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
