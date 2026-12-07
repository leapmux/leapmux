import type { Accessor, Component, JSX, Setter } from 'solid-js'
import type { TabParentDraft } from './TabParentPicker'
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
export type PayloadOpenObserver = Pick<TabCreationOrigin, 'onParentInvalid' | 'onError' | 'onObserved' | 'viewIdentity' | 'parentTabId'>

function createChildOpenDialog(options: {
  tabs: Accessor<readonly Tab[]>
  defaultParentId: Accessor<string | undefined>
  unresolved: Accessor<boolean>
  canOpen?: Accessor<boolean>
  errorState?: readonly [Accessor<string>, Setter<string>]
  fallbackError: string
  onOpen: (draft: TabParentDraft, observer: PayloadOpenObserver) => Promise<boolean>
  onRetry?: ((observer: PayloadOpenObserver) => Promise<boolean> | undefined) | undefined
}) {
  const draft = createTabParentDraft(() => ({
    initialPlacement: 'child',
    defaultParentId: options.defaultParentId(),
    tabs: options.tabs,
  }))
  const [error, setError] = options.errorState ?? createSignal('')
  const [pending, setPending] = createSignal(false)
  const canSubmit = () => !pending() && (options.unresolved() || (!draft.issue() && (options.canOpen?.() ?? true)))
  const locked = () => pending() || options.unresolved()
  const submit = async () => {
    if (!canSubmit())
      return
    setPending(true)
    setError('')
    const observer: PayloadOpenObserver = {
      onParentInvalid: draft.invalidate,
      onError: cause => setError(formatErrorMessage(cause, options.fallbackError)),
    }
    try {
      const retryPromise = options.unresolved()
        ? options.onRetry?.(observer)
        : undefined
      if (retryPromise !== undefined)
        await retryPromise
      else
        await options.onOpen(draft, observer)
    }
    catch (err) {
      setError(formatErrorMessage(err, options.fallbackError))
    }
    finally {
      setPending(false)
    }
  }
  return {
    draft,
    error,
    setError,
    pending,
    canSubmit,
    locked,
    submit,
  }
}

const ChildOpenDialogShell: Component<{
  title: string
  submitLabel: string
  pending: boolean
  unresolved: boolean
  canSubmit: boolean
  error: string
  onSubmit: () => void
  onCancel: () => void
  children: JSX.Element
}> = props => (
  <Dialog title={props.title} onClose={props.onCancel} busy={props.pending}>
    {props.children}
    <Show when={props.error}>{message => <p role="alert">{message()}</p>}</Show>
    <footer class={actionsFooter}>
      <button type="button" class="outline" disabled={props.pending} onClick={() => props.onCancel()}>Cancel</button>
      <button type="button" disabled={!props.canSubmit} onClick={() => props.onSubmit()}>
        {props.unresolved
          ? 'Check original request'
          : props.submitLabel}
      </button>
    </footer>
  </Dialog>
)

export const OpenChildFileDialog: Component<{
  path: string
  openSource?: FileOpenSource | undefined
  workerId: string
  workingDir: string
  tabs: () => readonly Tab[]
  defaultParentId?: string | undefined
  unresolved: () => boolean
  onOpen: (path: string, mode: FileOpenSource, workerId: string, workingDir: string, observer: PayloadOpenObserver) => Promise<boolean>
  onRetry: (observer: PayloadOpenObserver) => Promise<boolean>
  onCancel: () => void
}> = (props) => {
  const errorState = createSignal('')
  const worker = createWorkerDialogContext({
    preselectedWorkerId: untrack(() => props.workerId),
    onError: errorState[1],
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
  const dialog = createChildOpenDialog({
    tabs: () => props.tabs(),
    defaultParentId: () => props.defaultParentId,
    unresolved: () => props.unresolved(),
    canOpen: () => Boolean(worker.workerId() && path().trim() && isAbsolute(file(), flavor())),
    errorState,
    fallbackError: 'Cannot open the file.',
    onRetry: observer => props.onRetry(observer),
    onOpen: (draft, observer) => props.onOpen(
      file(),
      mode(),
      worker.workerId(),
      base() || parentDirectory(file(), flavor()),
      {
        ...observer,
        parentTabId: draft.parentTabId(),
      },
    ),
  })
  return (
    <ChildOpenDialogShell
      title="Open file"
      submitLabel="Open file"
      pending={dialog.pending()}
      unresolved={props.unresolved()}
      canSubmit={dialog.canSubmit()}
      error={dialog.error()}
      onSubmit={() => void dialog.submit()}
      onCancel={props.onCancel}
    >
      <TabParentPicker draft={dialog.draft} disabled={dialog.locked()} />
      <fieldset disabled={dialog.locked()}>
        <WorkerSelector state={worker} />
      </fieldset>
      <LabeledField label="File">
        <input aria-label="File" value={path()} disabled={dialog.locked()} onInput={event => setPath(event.currentTarget.value)} />
      </LabeledField>
      <PillGroup label="View" options={fileViews} selectedKey={mode()} disabled={dialog.locked()} onSelect={setMode} />
    </ChildOpenDialogShell>
  )
}

export const OpenChildArtifactDialog: Component<{
  title?: string | undefined
  tabs: () => readonly Tab[]
  defaultParentId?: string | undefined
  unresolved?: (() => boolean) | undefined
  onOpen: (parentTabId: string, observer: PayloadOpenObserver) => Promise<boolean>
  onRetry?: ((observer: PayloadOpenObserver) => Promise<boolean>) | undefined
  onCancel: () => void
}> = (props) => {
  const isUnresolved = () => props.unresolved?.() === true
  const dialog = createChildOpenDialog({
    tabs: () => props.tabs(),
    defaultParentId: () => props.defaultParentId,
    unresolved: isUnresolved,
    fallbackError: 'Cannot open the artifact.',
    onRetry: observer => props.onRetry?.(observer),
    onOpen: (draft, observer) => props.onOpen(draft.parentTabId() ?? '', observer),
  })
  return (
    <ChildOpenDialogShell
      title="Open artifact as child tab"
      submitLabel="Open artifact"
      pending={dialog.pending()}
      unresolved={isUnresolved()}
      canSubmit={dialog.canSubmit()}
      error={dialog.error()}
      onSubmit={() => void dialog.submit()}
      onCancel={props.onCancel}
    >
      <Show when={props.title}>
        {label => <p>{label()}</p>}
      </Show>
      <TabParentPicker draft={dialog.draft} hidePlacement disabled={dialog.locked()} />
    </ChildOpenDialogShell>
  )
}
