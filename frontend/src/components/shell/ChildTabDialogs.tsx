import type { Component } from 'solid-js'
import type { FileOpenSource, Tab } from '~/stores/tab.types'
import { createSignal, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Dialog } from '~/components/common/Dialog'
import { PillGroup } from '~/components/common/PillGroup'
import { isAbsolute, resolvePath } from '~/lib/paths'
import { tabDisplayLabel } from '~/stores/tab.helpers'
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
        <button type="button" onClick={() => props.onCancel()} disabled={pending()}>Cancel</button>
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
  onOpen: (kind: NewChildKind, path: string, fileView: FileOpenSource) => void
  onCancel: () => void
}> = (props) => {
  const [kind, setKind] = createSignal<NewChildKind>('agent')
  const [path, setPath] = createSignal('')
  const [fileView, setFileView] = createSignal<(typeof fileViews)[number]['key']>('all')
  const absolutePath = () => {
    const entered = path().trim()
    return entered
      ? resolvePath(props.parent.workingDir ?? '', entered)
      : ''
  }
  const fileReady = () => isAbsolute(absolutePath())
  return (
    <Dialog title="New child tab" onClose={props.onCancel}>
      <p>
        Parent tab ·
        {tabDisplayLabel(props.parent)}
      </p>
      <PillGroup label="Tab type" options={kinds} selectedKey={kind()} onSelect={setKind} />
      <Show when={kind() === 'file'}>
        <label>
          File path
          <input value={path()} onInput={event => setPath(event.currentTarget.value)} />
        </label>
        <Show when={path().trim() && !fileReady()}>
          <p role="status">Enter an absolute path or wait for the parent tab’s working directory.</p>
        </Show>
        <PillGroup label="File view" options={fileViews} selectedKey={fileView()} onSelect={setFileView} />
      </Show>
      <footer class={actionsFooter}>
        <button type="button" onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" disabled={kind() === 'file' && !fileReady()} onClick={() => props.onOpen(kind(), absolutePath(), fileView())}>Continue</button>
      </footer>
    </Dialog>
  )
}

export const OpenChildFileDialog: Component<{
  path: string
  tabs: () => readonly Tab[]
  defaultParentId?: string | undefined
  onOpen: (parentId: string) => void
  onCancel: () => void
}> = (props) => {
  const draft = createTabParentDraft(() => ({
    initialPlacement: 'child',
    defaultParentId: props.defaultParentId,
    tabs: props.tabs,
  }))
  return (
    <Dialog title="Open file as child" onClose={props.onCancel}>
      <p>{props.path}</p>
      <TabParentPicker draft={draft} hidePlacement />
      <footer class={actionsFooter}>
        <button type="button" onClick={() => props.onCancel()}>Cancel</button>
        <button type="button" disabled={Boolean(draft.issue())} onClick={() => props.onOpen(draft.selected())}>Open file</button>
      </footer>
    </Dialog>
  )
}
