import type { Component } from 'solid-js'
import type { LaunchBinding } from './useLauncher'
import type { ScratchFolder } from '~/generated/proto/leapmux/v1/worker_private_pb'
import type { DirectoryTreeState } from '~/hooks/createDirectoryTreeState'
import type { WorkerDialog } from '~/hooks/useWorkerDialog'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import { batch, createEffect, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { GitMode } from '~/hooks/useGitModeState'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { DirectorySelector } from './DirectorySelector'
import * as css from './TabLauncher.css'
import { loadLaunchDirectory } from './useLauncher'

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
  const reset = () => {
    gitMode.handleGitModeChange({ mode: GitMode.Current })
    edit({ resume: '', git: undefined, checkoutPinId: '' })
  }
  function setWorkerId(id: string) {
    if (worker.workerId() === id)
      return
    const change = () => batch(() => {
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
        shell: '',
        shellStartDir: '',
        provider: undefined,
      })
      worker.setWorkingDir(choice?.workingDir ?? '')
      worker.setWorkerId(id)
    })
    if (form.scratch || form.additionalDirs.length || worker.workingDir())
      binding.confirm('Changing Workers clears the current directory grants and Git options.', change)
    else
      change()
  }
  createEffect(on(worker.workerId, (id) => {
    if (!id)
      return
    edit({ workerId: id }, false)
    void loadLaunchDirectory(binding, id)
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
  return {
    ...worker,
    setWorkerId,
    onSshWorkerConnected: async (id: string) => {
      await worker.refreshWorkers()
      setWorkerId(id)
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

export const LaunchDirectories: Component<{
  binding: LaunchBinding
  location: ReturnType<typeof useLaunchLocation>
  tree: DirectoryTreeState
  repoGitStore: ReturnType<typeof createRepoGitStore>
  agent?: boolean
  allowsExtras?: boolean
  checkAtStart?: boolean
}> = (props) => {
  const [picker, setPicker] = createSignal<'primary' | 'extra'>()
  const [path, setPath] = createSignal('')
  const [error, setError] = createSignal('')
  const [inventory, setInventory] = createSignal<ScratchFolder[]>()
  const [afterId, setAfterId] = createSignal('')
  const [busy, setBusy] = createSignal(false)
  const form = () => props.binding.form
  const closePicker = () => {
    setPicker(undefined)
    setPath('')
    setError('')
  }
  let request: AbortController | undefined
  createEffect(on(() => props.location.workerId(), () => {
    request?.abort()
    setInventory(undefined)
    setAfterId('')
    setBusy(false)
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
    if (form().workingDir)
      props.binding.confirm('Use a new Scratch folder and remove the selected folders from this launch?', select)
    else
      select()
  }
  return (
    <section class={css.folders} aria-label="Working folders">
      <div class={css.line}>
        <strong>Working folders</strong>
        <Show when={props.agent && form().workingDir && form().directoryChoice !== 'retained'}>
          <button type="button" class="outline" disabled={!props.allowsExtras} onClick={() => pick('extra')}>Add folder</button>
        </Show>
        <Show when={props.agent && !form().scratch && !form().resume && !(props.binding.draft.origin.forkId && form().history)}>
          <button type="button" class="outline" onClick={scratch}>Scratch</button>
        </Show>
      </div>
      <Show when={form().scratch}><p>Start in a new folder on this Worker. Files remain after you close the tab.</p></Show>
      <div class={css.line}>
        <Show when={form().workingDir}>
          <span data-testid="primary-directory" class={css.path}>{form().workingDir}</span>
          <strong>Primary</strong>
        </Show>
        <button data-testid="choose-primary" class="outline" type="button" onClick={() => pick('primary')}>
          {form().workingDir
            ? 'Change'
            : 'Choose folder'}
        </button>
        <Show when={form().workingDir}>
          <button type="button" class="outline" disabled={!!form().additionalDirs.length} onClick={() => change('remove', -1)}>Remove</button>
        </Show>
      </div>
      <For each={form().additionalDirs}>
        {(dir, index) => (
          <div class={css.line}>
            <span class={css.path}>{dir}</span>
            {' '}
            Additional
            <button type="button" class="outline" onClick={() => change('promote', index())}>Make primary</button>
            <button type="button" class="outline" onClick={() => change('remove', index())}>Remove</button>
          </div>
        )}
      </For>
      <Show when={props.agent && form().additionalDirs.length > 0}>
        <p>Agent permissions apply to every folder. Nested folders can overlap. Git and session discovery use the primary folder.</p>
        <Show when={!props.allowsExtras}>
          <p role="alert">Change provider or use only the primary folder.</p>
          <button type="button" onClick={() => props.binding.edit({ additionalDirs: [] })}>Use primary only</button>
        </Show>
        <Show when={props.checkAtStart}><p>The provider checks additional folders at startup.</p></Show>
      </Show>
      <Show when={picker() || (!form().workingDir && !form().scratch)}>
        <div class={css.picker}>
          <DirectorySelector
            tree={props.tree}
            repoGitStore={props.repoGitStore}
            state={{
              workerId: props.location.workerId,
              workingDir: path,
              setWorkingDir: setPath,
            }}
          />
          <div class={css.line}>
            <Show when={picker()}>
              <button type="button" class="outline" data-cancel-folder-selection="" onClick={closePicker}>Cancel selection</button>
            </Show>
            <button type="button" disabled={!path().trim()} onClick={() => choose(path())}>Use folder</button>
          </div>
        </div>
      </Show>
      <Show when={props.binding.pins.length || props.binding.recent.length}>
        <details>
          <summary>Pinned and recent folders</summary>
          <For each={props.binding.pins}>{pin => <button type="button" class="outline" onClick={() => choose(pin.path, pin.pinId)}>{pin.path}</button>}</For>
          <For each={props.binding.recent}>{dir => <button type="button" class="outline" onClick={() => choose(dir)}>{dir}</button>}</For>
        </details>
      </Show>
      <Show when={props.agent}>
        <button
          type="button"
          class="outline"
          disabled={busy()}
          onClick={() => {
            setInventory(undefined)
            setAfterId('')
            void list()
          }}
        >
          Previous Scratch folders
        </button>
        <Show when={inventory()}>
          {rows => (
            <div>
              <p>These folders stay on this Worker after close. Open a folder to view its files in Files.</p>
              <For each={rows()} fallback={<span>No retained folders found.</span>}>
                {folder => (
                  <div class={css.line}>
                    <button type="button" class={css.path} onClick={() => choose(folder.path, '', true)}>{folder.path}</button>
                    <button type="button" class="outline" aria-label={`Copy path for ${folder.path}`} onClick={() => void copyTextToClipboard(folder.path)}>Copy path</button>
                  </div>
                )}
              </For>
              <Show when={afterId()}><button type="button" disabled={busy()} onClick={() => void list()}>More folders</button></Show>
            </div>
          )}
        </Show>
      </Show>
      <Show when={error()}>{message => <p role="alert">{message()}</p>}</Show>
    </section>
  )
}
