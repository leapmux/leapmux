import type { Accessor, Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createMemo, createSignal, onMount, Show } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { DialogFormFooter, WorkerDialogShell } from '~/components/shell/WorkerDialogShell'
import { shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'
import { browserUrlFromInput } from './browserUrl'
import * as styles from './NewBrowserTabDialog.css'

/** What the New browser tab dialog opens. */
export interface NewBrowserTabChoice {
  /** The Worker that runs the browser. */
  hostWorkerId: string
  /**
   * The Worker whose network carries the tab's connections; empty when it is
   * the host's own network.
   */
  networkWorkerId: string
  /** The URL that the tab opens; empty opens about:blank. */
  url: string
}

export interface NewBrowserTabDialogProps {
  /** The Worker that the Browser item targeted: the first host and network. */
  initialWorkerId: string
  /** The online Workers of the account, which the two menus offer. */
  workers: Accessor<readonly Worker[]>
  /** Open the tab. The dialog closes after it returns. */
  onOpen: (choice: NewBrowserTabChoice) => void
  onClose: () => void
}

const URL_ERROR_ID = 'new-browser-tab-url-error'

/**
 * The **New browser tab** dialog: the Worker that runs the browser, the Worker
 * whose network its connections leave from, and the URL to open.
 *
 * The network follows the host until the user chooses one, so a user who only
 * moves the browser also moves its network, as a tab with no route does. When
 * the two differ, the URL resolves on the network Worker: `localhost` is that
 * Worker's machine.
 */
export const NewBrowserTabDialog: Component<NewBrowserTabDialogProps> = (props) => {
  // Read once: the caller's `<Show>` is keyed, so another target remounts the
  // dialog instead of moving the choice under the user.
  const initial = props.initialWorkerId
  const [hostWorkerId, setHostWorkerId] = createSignal(initial)
  const [chosenNetwork, setChosenNetwork] = createSignal<string | null>(null)
  const networkWorkerId = () => chosenNetwork() ?? hostWorkerId()
  const [urlText, setUrlText] = createSignal('')
  onMount(() => {
    if (initial)
      void workerInfoStore.fetchWorkerInfo(initial)
  })

  const workerName = (id: string) => workerInfoStore.getName(id) || id

  const options = createMemo((): LoadingMenuOption[] =>
    props.workers().map(w => ({
      value: w.id,
      label: workerName(w.id),
    })))

  // The names of the other Workers arrive when a menu opens, as
  // `WorkerSelector` fetches them: one E2EE call per Worker, once a session.
  const prefetchNames = () => {
    for (const w of props.workers()) {
      if (shouldPrefetchOnline(w.id))
        void workerInfoStore.fetchWorkerInfo(w.id)
    }
  }

  /** The URL that the field asks for: empty for about:blank, or null when it specifies none. */
  const url = (): string | null => {
    const text = urlText().trim()
    if (!text)
      return ''
    return browserUrlFromInput(text)
  }
  const urlError = () => (url() === null
    ? 'Enter a URL, a host name, or a port, such as 5173.'
    : null)

  const known = (id: string) => props.workers().some(w => w.id === id)
  const submitDisabled = () => !known(hostWorkerId()) || !known(networkWorkerId()) || url() === null

  const handleSubmit = (e: Event) => {
    e.preventDefault()
    const target = url()
    if (submitDisabled() || target === null)
      return
    const host = hostWorkerId()
    const network = networkWorkerId()
    props.onOpen({
      hostWorkerId: host,
      networkWorkerId: network === host
        ? ''
        : network,
      url: target,
    })
    props.onClose()
  }

  return (
    <WorkerDialogShell
      title="New browser tab"
      compact
      submitting={false}
      error={null}
      onClose={() => props.onClose()}
      onSubmit={handleSubmit}
      footer={(
        <DialogFormFooter
          submitLabel="Open"
          submitting={false}
          submitDisabled={submitDisabled()}
          onClose={() => props.onClose()}
        />
      )}
    >
      <div data-testid="new-browser-tab-dialog" class="vstack gap-4">
        <LabeledField label="Run the browser on">
          <LoadingMenu
            ariaLabel="Run the browser on"
            value={hostWorkerId()}
            onChange={setHostWorkerId}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            data-testid="new-browser-tab-host"
          />
        </LabeledField>
        <LabeledField label="Reach the network of">
          <LoadingMenu
            ariaLabel="Reach the network of"
            value={networkWorkerId()}
            onChange={setChosenNetwork}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            data-testid="new-browser-tab-network"
          />
        </LabeledField>
        <LabeledField label="URL" error={urlError()} errorId={URL_ERROR_ID}>
          <input
            type="text"
            aria-label="URL"
            aria-invalid={urlError() !== null}
            {...(urlError() !== null
              ? { 'aria-describedby': URL_ERROR_ID }
              : {})}
            placeholder="http://localhost:5173 (empty opens a blank page)"
            autocomplete="off"
            spellcheck={false}
            value={urlText()}
            onInput={e => setUrlText(e.currentTarget.value)}
            data-testid="new-browser-tab-url"
          />
        </LabeledField>
        <Show when={networkWorkerId() !== hostWorkerId() && known(networkWorkerId())}>
          <p class={styles.networkNote} data-testid="new-browser-tab-network-note">
            {`The URL resolves on ${workerName(networkWorkerId())}: localhost is that Worker's machine.`}
          </p>
        </Show>
      </div>
    </WorkerDialogShell>
  )
}
