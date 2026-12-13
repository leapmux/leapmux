import type { Component } from 'solid-js'
import type { LaunchBinding } from './useLauncher'
import type { ScratchFolder } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { DirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import type { WorkerDialog } from '~/hooks/useWorkerDialog'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import Box from 'lucide-solid/icons/box'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import Clock from 'lucide-solid/icons/clock'
import Folder from 'lucide-solid/icons/folder'
import Pin from 'lucide-solid/icons/pin'
import Plus from 'lucide-solid/icons/plus'
import { batch, createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { GitMode } from '~/hooks/useGitModeState'
import { storageAccountId } from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { splitQuickFolderLabel } from '~/lib/paths'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { DirectorySelector } from './DirectorySelector'
import * as contextCss from './LauncherContextBar.css'
import * as css from './TabLauncher.css'
import { loadLaunchDirectory } from './useLauncher'

export { splitQuickFolderLabel }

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

export function useLaunchLocation(binding: LaunchBinding, dialog: WorkerDialog) {
  const { worker, gitMode } = dialog
  const { form, edit } = binding
  let disposed = false
  onCleanup(() => {
    disposed = true
  })
  const reset = () => {
    gitMode.handleGitModeChange({ mode: GitMode.Current })
    edit({
      resume: '',
      git: undefined,
      checkoutPinId: '',
      initialGitMode: GitMode.Current,
    })
  }
  function setWorkerId(id: string, canChange = () => !disposed && binding.isEditing()) {
    if (worker.workerId() === id)
      return
    const change = () => {
      if (!canChange())
        return
      batch(() => {
        const directoriesByWorker = {
          ...form.directoriesByWorker,
          [worker.workerId()]: {
            workingDir: worker.workingDir(),
            directoryChoice: form.directoryChoice,
          },
        }
        const choice = directoriesByWorker[id]
        reset()
        edit({
          workerId: id,
          workingDir: choice?.workingDir ?? '',
          directoryChoice: choice?.directoryChoice ?? 'suggested',
          directoriesByWorker,
          additionalDirs: [],
          scratch: false,
          options: {},
          startupOptions: {},
          shell: '',
          initialShell: undefined,
          shellStartDir: '',
          provider: undefined,
          lastProvider: undefined,
        })
        worker.setWorkingDir(choice?.workingDir ?? '')
        worker.setWorkerId(id)
      })
    }
    const hasCustomGit = (form.git?.mode ?? form.initialGitMode) !== form.initialGitMode
    if (form.directoryChoice === 'selected' || form.additionalDirs.length > 0 || form.scratch || hasCustomGit)
      binding.confirm('Changing Workers clears the current directory grants and Git options.', change)
    else
      change()
  }
  createEffect(on(worker.workerId, (id) => {
    if (!id)
      return
    edit({ workerId: id }, false)
    const lookup = new AbortController()
    onCleanup(() => lookup.abort())
    void loadLaunchDirectory(binding, id, lookup.signal)
  }))
  createEffect(on(() => form.workingDir, (path) => {
    if (worker.workingDir() !== path)
      worker.setWorkingDir(path)
  }, { defer: true }))
  createEffect(on(worker.workingDir, (workingDir) => {
    if (workingDir !== form.workingDir)
      edit({ workingDir }, false)
  }))
  createEffect(on(gitMode.currentIntent, git => edit({ git }, false)))
  const isWorkerOnline = (id = worker.workerId()) => worker.workers().some(candidate => candidate.id === id)
  const captureValidation = () => {
    const workerId = worker.workerId()
    const workingDir = worker.workingDir()
    const { scratch, checkoutPinId } = form
    const additionalDirs = [...form.additionalDirs]
    return () => {
      if (disposed)
        return 'The launcher changed. Review the current draft before opening the tab.'
      if (!isWorkerOnline(workerId))
        return 'The selected Worker is offline.'
      if (worker.workerId() !== workerId)
        return 'The selected Worker changed. Review the draft before opening the tab.'
      if (worker.workingDir() !== workingDir || form.scratch !== scratch || form.checkoutPinId !== checkoutPinId
        || !shallowEqualArrays(form.additionalDirs, additionalDirs)) {
        return 'The selected folders changed. Review them before opening the tab.'
      }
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
    setLocation: (workingDir: string, patch: Partial<typeof form> = {}) => batch(() => {
      reset()
      edit({
        workingDir,
        scratch: false,
        directoryChoice: 'selected',
        ...patch,
      })
      worker.setWorkingDir(workingDir)
    }),
  }
}

export type AdditionalDirectoryCapability = 'checking' | 'unknown' | 'startup' | 'unsupported' | 'supported'

export function canLaunchWithAdditionalDirs(capability: AdditionalDirectoryCapability | undefined) {
  return capability === 'supported' || capability === 'startup'
}

export const LaunchDirectories: Component<{
  binding: LaunchBinding
  location: Pick<ReturnType<typeof useLaunchLocation>, 'workerId' | 'setLocation'>
  tree: DirectoryTreeState
  repoGitStore: ReturnType<typeof createRepoGitStore>
  agent?: boolean
  additionalDirectoryCapability?: AdditionalDirectoryCapability
  retryProviderDiscovery?: () => void
  layout?: 'card' | 'chip'
  onClose?: () => void
}> = (props) => {
  const [picker, setPicker] = createSignal<'primary' | 'extra'>()
  const [path, setPath] = createSignal('')
  const [error, setError] = createSignal('')
  const [inventory, setInventory] = createSignal<ScratchFolder[]>()
  const [afterId, setAfterId] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const [showAllPins, setShowAllPins] = createSignal(false)
  const [showAllRecent, setShowAllRecent] = createSignal(false)
  let folderPopoverEl: HTMLElement | undefined
  const form = () => props.binding.form
  const showAddFolder = () => props.agent && !!form().workingDir && form().directoryChoice !== 'retained'
  const showingPicker = () => Boolean(picker() || (!form().workingDir && !form().scratch))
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
    setPicker(undefined)
    setPath('')
    setError('')
    try {
      folderPopoverEl?.hidePopover()
    }
    catch {
      // Popover already closed or unmounted.
    }
  }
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
    if (form().additionalDirs.includes(value) || (extra && form().workingDir === value)) {
      setError('Choose each folder only once.')
      return
    }
    const { binding, location } = props
    const select = () => {
      if (extra) {
        binding.edit({
          additionalDirs: [
            ...binding.form.additionalDirs,
            value,
          ],
        })
      }
      else if (retained) {
        location.setLocation(value, { directoryChoice: 'retained', additionalDirs: [] })
      }
      else if (value !== binding.form.workingDir || (pin && pin !== binding.form.checkoutPinId)) {
        location.setLocation(value, { checkoutPinId: pin })
      }
      else if (form().directoryChoice === 'suggested') {
        binding.edit({ directoryChoice: 'selected' })
      }
      closePicker()
    }
    if (retained && (form().workingDir || form().additionalDirs.length))
      binding.confirm('Use this Scratch folder and remove the selected folders from this launch?', select)
    else
      select()
  }
  const change = (action: 'remove' | 'promote', index: number) => {
    closePicker()
    const next = changeDirectories(form(), action, index)
    if (next.workingDir === form().workingDir)
      props.binding.edit(next)
    else
      props.location.setLocation(next.workingDir, next)
  }
  function pick(kind: 'primary' | 'extra') {
    setPicker(kind)
    setPath(kind === 'primary'
      ? form().workingDir
      : '')
  }
  const scratch = () => {
    const select = () => {
      closePicker()
      props.location.setLocation('', { scratch: true, additionalDirs: [] })
    }
    if (form().workingDir || form().additionalDirs.length)
      props.binding.confirm('Use a new Scratch folder and remove the selected folders from this launch?', select)
    else
      select()
  }
  const isFolderSelected = (dir: string, pinId = '') => (
    (form().workingDir === dir && (!pinId || !form().checkoutPinId || form().checkoutPinId === pinId))
    || form().additionalDirs.includes(dir)
  )
  const renderQuickFolders = (inPicker: boolean) => (
    <Show when={hasQuickFolders()}>
      <div
        class={inPicker
          ? css.suggestionGridInPicker
          : css.suggestionGrid}
        data-testid="launcher-quick-folders"
      >
        <Show when={props.binding.pins.length > 0}>
          <div class={css.suggestionColumn} data-testid="launcher-pinned-folders">
            <span class={css.sectionOverline}>Pinned</span>
            <For each={showAllPins()
              ? props.binding.pins
              : props.binding.pins.slice(0, QUICK_FOLDER_PREVIEW_LIMIT)}
            >
              {(pin) => {
                const label = splitQuickFolderLabel(pin.path)
                return (
                  <Tooltip text={pin.path}>
                    <button
                      type="button"
                      class={`outline ${css.suggestionButton}`}
                      data-active={isFolderSelected(pin.path, pin.pinId)
                        ? 'true'
                        : 'false'}
                      onClick={() => choose(pin.path, pin.pinId)}
                    >
                      <span class={css.suggestionIconSlot}>
                        <Icon icon={Pin} size="xs" class={css.suggestionIcon} />
                      </span>
                      <span class={css.suggestionText}>
                        <span class={css.suggestionName}>{label.name}</span>
                        <Show when={label.parent}>
                          <span class={css.suggestionPath}>{label.parent}</span>
                        </Show>
                      </span>
                    </button>
                  </Tooltip>
                )
              }}
            </For>
            <Show when={props.binding.pins.length > QUICK_FOLDER_PREVIEW_LIMIT}>
              <button
                type="button"
                class={css.suggestionToggle}
                onClick={() => setShowAllPins(open => !open)}
              >
                {showAllPins()
                  ? 'Show fewer'
                  : `Show all (${props.binding.pins.length})`}
              </button>
            </Show>
          </div>
        </Show>
        <Show when={recentDirs().length > 0}>
          <div class={css.suggestionColumn} data-testid="launcher-recent-folders">
            <span class={css.sectionOverline}>Recent</span>
            <For each={showAllRecent()
              ? recentDirs()
              : recentDirs().slice(0, QUICK_FOLDER_PREVIEW_LIMIT)}
            >
              {(dir) => {
                const label = splitQuickFolderLabel(dir)
                return (
                  <Tooltip text={dir}>
                    <button
                      type="button"
                      class={`outline ${css.suggestionButton}`}
                      data-active={isFolderSelected(dir)
                        ? 'true'
                        : 'false'}
                      onClick={() => choose(dir)}
                    >
                      <span class={css.suggestionIconSlot}>
                        <Icon icon={Clock} size="xs" class={css.suggestionIcon} />
                      </span>
                      <span class={css.suggestionText}>
                        <span class={css.suggestionName}>{label.name}</span>
                        <Show when={label.parent}>
                          <span class={css.suggestionPath}>{label.parent}</span>
                        </Show>
                      </span>
                    </button>
                  </Tooltip>
                )
              }}
            </For>
            <Show when={recentDirs().length > QUICK_FOLDER_PREVIEW_LIMIT}>
              <button
                type="button"
                class={css.suggestionToggle}
                onClick={() => setShowAllRecent(open => !open)}
              >
                {showAllRecent()
                  ? 'Show fewer'
                  : `Show all (${recentDirs().length})`}
              </button>
            </Show>
          </div>
        </Show>
      </div>
    </Show>
  )
  const canShowScratchButton = () =>
    Boolean(props.agent && !form().scratch && !form().resume && !(props.binding.draft.origin.forkId && form().history))
  const primaryChipLabel = () => {
    if (form().scratch)
      return 'Scratch'
    const dir = form().workingDir
    if (!dir)
      return 'Choose folder'
    return splitQuickFolderLabel(dir).name || dir
  }
  const hasSecondaryDirectoryRow = () =>
    Boolean(
      form().additionalDirs.length > 0
      || showAddFolder()
      || canShowScratchButton(),
    )

  return (
    <Show
      when={props.layout === 'chip'}
      fallback={(
        <section class={css.section} aria-label="Working folders">
          <div class={css.sectionHeader}>
            <span class={css.sectionOverline}>Working folders</span>
            <div class={css.headerActions}>
              <Show when={!form().workingDir && !form().scratch && !showingPicker()}>
                <button data-testid="choose-primary" class={`outline ${css.compactActionButton}`} type="button" onClick={() => pick('primary')}>
                  <Icon icon={Folder} size="xs" />
                  Choose folder
                </button>
              </Show>
              <Show when={canShowScratchButton()}>
                <button type="button" class={`outline ${css.compactActionButton}`} onClick={scratch}>
                  <Icon icon={Box} size="xs" />
                  Scratch
                </button>
              </Show>
              <Show when={showAddFolder()}>
                <button type="button" class={`outline ${css.compactActionButton}`} disabled={!canLaunchWithAdditionalDirs(props.additionalDirectoryCapability)} onClick={() => pick('extra')}>
                  <Icon icon={Plus} size="xs" />
                  Add folder
                </button>
              </Show>
            </div>
          </div>

          <div class={css.card}>
            <Show when={form().scratch}>
              <div class={css.scratchBanner}>
                <div class={css.scratchTitle}>
                  <Icon icon={Box} size="sm" />
                  Scratch on this Worker
                </div>
                <p class={css.subtleNote}>Start in a new folder on this Worker. Files remain after you close the tab.</p>
                <div class={css.folderActions}>
                  <button data-testid="choose-primary" class={`outline ${css.compactActionButton}`} type="button" onClick={() => pick('primary')}>
                    <Icon icon={Folder} size="xs" />
                    Choose folder
                  </button>
                  <button
                    type="button"
                    class={`outline ${css.compactActionButton}`}
                    disabled={busy()}
                    onClick={() => {
                      setInventory(undefined)
                      setAfterId('')
                      void list()
                    }}
                  >
                    <Icon icon={Clock} size="xs" />
                    Previous Scratch folders
                  </button>
                </div>
              </div>
            </Show>

            <Show when={form().workingDir}>
              <div class={css.folderRow}>
                <div class={css.folderIdentity}>
                  <Icon icon={Folder} size="sm" class={css.folderIcon} />
                  <span data-testid="primary-directory" class={css.path}>{form().workingDir}</span>
                  <span class={css.roleBadge}>Primary</span>
                </div>
                <div class={css.folderActions}>
                  <button data-testid="choose-primary" class={`outline ${css.compactActionButton}`} type="button" onClick={() => pick('primary')}>
                    Change
                  </button>
                  <button type="button" class={`outline ${css.compactActionButton}`} disabled={!!form().additionalDirs.length} onClick={() => change('remove', -1)}>
                    Remove
                  </button>
                </div>
              </div>
            </Show>

            <For each={form().additionalDirs}>
              {(dir, index) => (
                <div class={css.folderRowDivided}>
                  <div class={css.folderIdentity}>
                    <Icon icon={Folder} size="sm" class={css.folderIcon} />
                    <span class={css.path}>{dir}</span>
                    <span class={css.roleBadge}>Additional</span>
                  </div>
                  <div class={css.folderActions}>
                    <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => change('promote', index())}>Make primary</button>
                    <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => change('remove', index())}>Remove</button>
                  </div>
                </div>
              )}
            </For>

            <Show when={props.agent && form().additionalDirs.length > 0}>
              <p class={css.subtleNote}>Agent permissions apply to every folder. Nested folders can overlap. Git and session discovery use the primary folder.</p>
              <Show when={props.additionalDirectoryCapability === 'unsupported'}>
                <div class={css.alertBanner} role="alert">
                  <span>Change provider or use only the primary folder.</span>
                  <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => props.binding.edit({ additionalDirs: [] })}>Use primary only</button>
                </div>
              </Show>
              <Show when={props.additionalDirectoryCapability === 'startup'}>
                <p class={css.statusBanner} role="status">The provider checks additional folders at startup.</p>
              </Show>
            </Show>

            <Show when={showAddFolder() || (props.agent && form().additionalDirs.length > 0)}>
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

            <Show when={showingPicker()}>
              {renderQuickFolders(true)}
              <div class={css.picker}>
                <DirectorySelector
                  shortcutActive={props.binding.shortcutsActive}
                  tree={props.tree}
                  repoGitStore={props.repoGitStore}
                  state={{
                    workerId: props.location.workerId,
                    workingDir: path,
                    setWorkingDir: setPath,
                  }}
                />
                <div class={css.pickerFooter}>
                  <Show when={picker()}>
                    <button type="button" class="outline" data-cancel-folder-selection="" onClick={closePicker}>Cancel selection</button>
                  </Show>
                  <button type="button" disabled={!path().trim()} onClick={() => choose(normalizedPath())}>Use folder</button>
                </div>
              </div>
            </Show>

            <Show when={props.agent && !form().scratch}>
              <div class={css.scratchInventoryTriggerRow}>
                <Show when={form().workingDir && form().additionalDirs.length === 0} fallback={<span />}>
                  <span class={css.subtleNote}>Git and session discovery use the primary folder.</span>
                </Show>
                <button
                  type="button"
                  class={css.subtleGhostAction}
                  disabled={busy()}
                  onClick={() => {
                    setInventory(undefined)
                    setAfterId('')
                    void list()
                  }}
                >
                  <Icon icon={Clock} size="xs" />
                  Previous Scratch folders
                </button>
              </div>
            </Show>
          </div>

          <Show when={props.agent && inventory()}>
            {rows => (
              <div class={css.card}>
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

          <Show when={!showingPicker()}>
            {renderQuickFolders(false)}
          </Show>
          <Show when={error()}>{message => <p class={css.alertBanner} role="alert">{message()}</p>}</Show>
        </section>
      )}
    >
      <div class={contextCss.chipSection}>
        <div class={contextCss.chipItem}>
          <Show
            when={form().workingDir || form().scratch}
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
            <DropdownMenu
              as="div"
              class={contextCss.folderPopover}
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
              trigger={triggerProps => (
                <Tooltip text={form().scratch
                  ? 'Scratch on this Worker'
                  : form().workingDir}
                >
                  <button
                    type="button"
                    class={contextCss.chip}
                    data-testid="choose-primary"
                    data-full-path={form().workingDir || undefined}
                    data-active={form().scratch
                      ? 'true'
                      : undefined}
                    aria-label={form().scratch
                      ? 'Scratch folder'
                      : `Folder: ${form().workingDir}`}
                    aria-expanded={triggerProps['aria-expanded']}
                    ref={triggerProps.ref}
                    onPointerDown={triggerProps.onPointerDown}
                    onClick={triggerProps.onClick}
                  >
                    <Icon
                      icon={form().scratch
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
              )}
            >
              <Show when={form().workingDir}>
                <div class={css.folderRow}>
                  <div class={css.folderIdentity}>
                    <Icon icon={Folder} size="sm" class={css.folderIcon} />
                    <span class={css.path}>{form().workingDir}</span>
                  </div>
                  <div class={css.folderActions}>
                    <button type="button" class={`outline ${css.compactActionButton}`} disabled={!!form().additionalDirs.length} onClick={() => change('remove', -1)}>
                      Remove
                    </button>
                  </div>
                </div>
              </Show>
              {renderQuickFolders(true)}
              <Show when={picker() === 'primary'}>
                <div class={css.picker}>
                  <DirectorySelector
                    shortcutActive={props.binding.shortcutsActive}
                    tree={props.tree}
                    repoGitStore={props.repoGitStore}
                    state={{
                      workerId: props.location.workerId,
                      workingDir: path,
                      setWorkingDir: setPath,
                    }}
                  />
                  <div class={css.pickerFooter}>
                    <button type="button" class="outline" onClick={closePicker}>Cancel</button>
                    <button type="button" disabled={!path().trim()} onClick={() => choose(normalizedPath())}>Use folder</button>
                  </div>
                </div>
              </Show>
              <Show when={props.agent}>
                <div class={css.scratchInventoryTriggerRow}>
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
                    onClick={() => {
                      closePicker()
                      setInventory(undefined)
                      setAfterId('')
                      void list()
                    }}
                  >
                    <Icon icon={Clock} size="xs" />
                    Previous Scratch folders
                  </button>
                </div>
              </Show>
            </DropdownMenu>
          </Show>
        </div>

        <Show when={hasSecondaryDirectoryRow()}>
          <div class={contextCss.secondaryRow}>
            <For each={form().additionalDirs}>
              {(dir, index) => (
                <span class={contextCss.dirPill}>
                  <Icon icon={Folder} size="xs" class={contextCss.chipIcon} />
                  <Tooltip text={dir}>
                    <span class={contextCss.dirPillPath}>{dir}</span>
                  </Tooltip>
                  <button type="button" class={contextCss.dirPillAction} onClick={() => change('promote', index())}>Make primary</button>
                  <button type="button" class={contextCss.dirPillAction} aria-label={`Remove ${dir}`} onClick={() => change('remove', index())}>Remove</button>
                </span>
              )}
            </For>
            <Show when={showAddFolder()}>
              <button
                type="button"
                class={contextCss.subtleActionChip}
                disabled={!canLaunchWithAdditionalDirs(props.additionalDirectoryCapability)}
                onClick={() => pick('extra')}
              >
                <Icon icon={Plus} size="xs" />
                Add folder
              </button>
            </Show>
            <Show when={canShowScratchButton()}>
              <button type="button" class={contextCss.subtleActionChip} onClick={scratch}>
                <Icon icon={Box} size="xs" />
                Scratch
              </button>
            </Show>
          </div>
        </Show>

        <Show when={(!form().workingDir && !form().scratch) || picker() === 'extra' || form().scratch || (props.agent && form().additionalDirs.length > 0 && (props.additionalDirectoryCapability === 'unsupported' || props.additionalDirectoryCapability === 'startup' || props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || (showAddFolder() && (props.additionalDirectoryCapability === 'checking' || props.additionalDirectoryCapability === 'unknown')) || (props.agent && inventory()) || error()}>
          <div class={`${contextCss.attachedPanel} ${contextCss.attachedFolder}`}>
            <Show when={form().scratch}>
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
                    onClick={() => {
                      setInventory(undefined)
                      setAfterId('')
                      void list()
                    }}
                  >
                    <Icon icon={Clock} size="xs" />
                    Previous Scratch folders
                  </button>
                </div>
              </div>
            </Show>

            <Show when={(!form().workingDir && !form().scratch) || picker() === 'extra'}>
              {renderQuickFolders(true)}
              <div class={css.picker}>
                <DirectorySelector
                  shortcutActive={props.binding.shortcutsActive}
                  tree={props.tree}
                  repoGitStore={props.repoGitStore}
                  state={{
                    workerId: props.location.workerId,
                    workingDir: path,
                    setWorkingDir: setPath,
                  }}
                />
                <div class={css.pickerFooter}>
                  <Show when={picker() === 'extra'}>
                    <button type="button" class="outline" data-cancel-folder-selection="" onClick={closePicker}>Cancel selection</button>
                  </Show>
                  <button type="button" disabled={!path().trim()} onClick={() => choose(normalizedPath())}>Use folder</button>
                </div>
              </div>
            </Show>

            <Show when={props.agent && form().additionalDirs.length > 0}>
              <Show when={props.additionalDirectoryCapability === 'unsupported'}>
                <div class={css.alertBanner} role="alert">
                  <span>Change provider or use only the primary folder.</span>
                  <button type="button" class={`outline ${css.compactActionButton}`} onClick={() => props.binding.edit({ additionalDirs: [] })}>Use primary only</button>
                </div>
              </Show>
              <Show when={props.additionalDirectoryCapability === 'startup'}>
                <p class={css.statusBanner} role="status">The provider checks additional folders at startup.</p>
              </Show>
            </Show>

            <Show when={showAddFolder() || (props.agent && form().additionalDirs.length > 0)}>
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

            <Show when={error()}>{message => <p class={css.alertBanner} role="alert">{message()}</p>}</Show>
          </div>
        </Show>
      </div>
    </Show>
  )
}
