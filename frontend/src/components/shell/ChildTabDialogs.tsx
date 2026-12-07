import type { Component } from 'solid-js'
import type { TabCreationOrigin } from './useTabCreation'
import type { FileOpenSource, Tab } from '~/stores/tab.types'
import { createMemo, createSignal, Show, untrack } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { LabeledField } from '~/components/common/LabeledField'
import { PillGroup } from '~/components/common/PillGroup'
import { WorkerSelector } from '~/components/shell/WorkerSelector'
import { createWorkerDialogContext } from '~/hooks/createWorkerDialogContext'
import { formatErrorMessage } from '~/lib/errors'
import { flavorFromOs, isAbsolute, parentDirectory, resolvePath } from '~/lib/paths'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createTabParentDraft, TabParentPicker } from './TabParentPicker'

export const SetTabParentDialog: Component<{
  tab: Tab
  tabs: () => readonly Tab[]
  onSet: (id: string) => Promise<boolean>
  onCancel: () => void
}> = (props) => {
  const draft = createTabParentDraft(() => ({
    initialPlacement: 'child',
    defaultParentId: props.tab.parentTabId,
    tabs: () => props.tabs().filter(tab => tab.id !== props.tab.id),
  }))
  const [pending, setPending] = createSignal(false)
  const [error, setError] = createSignal('')
  return (
    <Dialog title={props.tab.parentTabId ? 'Change tab parent' : 'Make child tab'} onClose={props.onCancel} busy={pending()}>
      <TabParentPicker draft={draft} hidePlacement disabled={pending()} />
      <Show when={error()}>{message => <p role="alert">{message()}</p>}</Show>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={() => props.onCancel()} disabled={pending()}>Cancel</button>
        <button
          type="button"
          disabled={pending() || Boolean(draft.issue())}
          onClick={async () => {
            setPending(true)
            try {
              if (await props.onSet(draft.selected()))
                props.onCancel()
              else
                setError('The parent could not be set. Choose an eligible tab in this workspace.')
            }
            catch (err) {
              setError(formatErrorMessage(err, 'The parent could not be set.'))
            }
            finally {
              setPending(false)
            }
          }}
        >
          Set parent
        </button>
      </footer>
    </Dialog>
  )
}

const kinds = [
  { key: 'agent', label: 'Agent' },
  { key: 'terminal', label: 'Terminal' },
  { key: 'file', label: 'File' },
] as const

type NewChildKind = (typeof kinds)[number]['key']

const fileViews = [
  { key: 'all', label: 'File contents' },
  { key: 'changed', label: 'Working-tree diff' },
  { key: 'staged', label: 'Staged diff' },
] as const satisfies readonly { key: FileOpenSource, label: string }[]

export const NewChildTabDialog: Component<{
  parent: Tab
  onOpen: (kind: NewChildKind) => void
  onCancel: () => void
}> = (props) => {
  const [kind, setKind] = createSignal<NewChildKind>('agent')
  return (
    <Dialog title="New child tab" onClose={props.onCancel}>
      <p>
        Parent tab ·
        {tabDisplayLabel(props.parent)}
      </p>
      <PillGroup label="Tab type" options={kinds} selectedKey={kind()} onSelect={setKind} />
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" onClick={() => props.onOpen(kind())}>Continue</button>
      </footer>
    </Dialog>
  )
}

type FileView = (typeof fileViews)[number]['key']
export type FileOpenObserver = Pick<TabCreationOrigin, 'onParentInvalid' | 'onError' | 'onObserved' | 'viewIdentity' | 'parentTabId'>

export const OpenChildFileDialog: Component<{
  path: string
  openSource?: FileOpenSource | undefined
  workerId: string
  workingDir: string
  tabs: () => readonly Tab[]
  defaultParentId?: string | undefined
  unresolved: () => boolean
  onOpen: (path: string, mode: FileOpenSource, workerId: string, workingDir: string, observer: FileOpenObserver) => Promise<boolean>
  onRetry: (observer: FileOpenObserver) => Promise<boolean>
  onCancel: () => void
}> = (props) => {
  const draft = createTabParentDraft(() => ({
    initialPlacement: 'child',
    defaultParentId: props.defaultParentId,
    tabs: props.tabs,
  }))
  const [error, setError] = createSignal('')
  const [pending, setPending] = createSignal(false)
  const worker = createWorkerDialogContext({
    preselectedWorkerId: untrack(() => props.workerId),
    onError: setError,
  })
  const [path, setPath] = createSignal(untrack(() => props.path))
  const [mode, setMode] = createSignal<FileView>(untrack(() => props.openSource === 'unstaged'
    ? 'changed'
    : props.openSource ?? 'all'))
  const flavor = createMemo(() => flavorFromOs(workerInfoStore.getOs(worker.workerId())))
  const base = () => worker.workerId() === props.workerId
    ? props.workingDir
    : worker.getHomeDir()
  const file = () => resolvePath(base(), path().trim(), flavor())
  const canSubmit = () => !pending() && (props.unresolved()
    || Boolean(worker.workerId() && path().trim() && isAbsolute(file(), flavor()) && !draft.issue()))
  const submit = async () => {
    if (!canSubmit())
      return
    setPending(true)
    setError('')
    const observer: FileOpenObserver = {
      onParentInvalid: draft.invalidate,
      onError: cause => setError(formatErrorMessage(cause, 'Cannot open the file.')),
    }
    try {
      if (props.unresolved()) {
        await props.onRetry(observer)
      }
      else {
        await props.onOpen(file(), mode(), worker.workerId(), base() || parentDirectory(file(), flavor()), {
          ...observer,
          parentTabId: draft.parentTabId(),
        })
      }
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Cannot open the file.'))
    }
    finally {
      setPending(false)
    }
  }
  const locked = () => pending() || props.unresolved()
  return (
    <Dialog title="Open file" onClose={props.onCancel} busy={pending()}>
      <TabParentPicker draft={draft} disabled={locked()} />
      <fieldset disabled={locked()}>
        <WorkerSelector state={worker} />
      </fieldset>
      <LabeledField label="File">
        <input aria-label="File" value={path()} disabled={locked()} onInput={event => setPath(event.currentTarget.value)} />
      </LabeledField>
      <PillGroup label="View" options={fileViews} selectedKey={mode()} disabled={locked()} onSelect={setMode} />
      <Show when={error()}>{message => <p role="alert">{message()}</p>}</Show>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" disabled={!canSubmit()} onClick={() => void submit()}>
          {props.unresolved()
            ? 'Check original request'
            : 'Open file'}
        </button>
      </footer>
    </Dialog>
  )
}

export const OpenChildArtifactDialog: Component<{
  title?: string | undefined
  tabs: () => readonly Tab[]
  defaultParentId?: string | undefined
  onOpen: (parentTabId: string, observer: FileOpenObserver) => Promise<boolean>
  onCancel: () => void
}> = (props) => {
  const draft = createTabParentDraft(() => ({
    initialPlacement: 'child',
    defaultParentId: props.defaultParentId,
    tabs: props.tabs,
  }))
  const [error, setError] = createSignal('')
  const [pending, setPending] = createSignal(false)
  const canSubmit = () => !pending() && !draft.issue()
  const submit = async () => {
    if (!canSubmit())
      return
    setPending(true)
    setError('')
    const observer: FileOpenObserver = {
      onParentInvalid: draft.invalidate,
      onError: cause => setError(formatErrorMessage(cause, 'Cannot open the artifact.')),
    }
    try {
      await props.onOpen(draft.parentTabId() ?? '', observer)
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Cannot open the artifact.'))
    }
    finally {
      setPending(false)
    }
  }
  return (
    <Dialog title="Open artifact as child tab" onClose={props.onCancel} busy={pending()}>
      <Show when={props.title}>
        {label => <p>{label()}</p>}
      </Show>
      <TabParentPicker draft={draft} hidePlacement disabled={pending()} />
      <Show when={error()}>{message => <p role="alert">{message()}</p>}</Show>
      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={pending()} onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" disabled={!canSubmit()} onClick={() => void submit()}>
          Open artifact
        </button>
      </footer>
    </Dialog>
  )
}
