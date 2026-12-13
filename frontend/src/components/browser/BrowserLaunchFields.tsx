import type { Accessor, Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { LaunchBinding } from '~/components/shell/useLauncher'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, createUniqueId, onMount, Show, untrack } from 'solid-js'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import * as launcherStyles from '~/components/shell/TabLauncher.css'
import { DialogFormFooter } from '~/components/shell/WorkerDialogShell'
import { shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './BrowserLaunchFields.css'
import { browserUrlFromInput } from './browserUrl'

/** The host, network and URL selected in the Browser launcher. */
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

export function browserEndpointIssue(workers: readonly Worker[], hostId: string, networkId: string) {
  if (!workers.some(worker => worker.id === hostId))
    return 'The Browser host is offline.'
  if (networkId && !workers.some(worker => worker.id === networkId))
    return 'The Browser network Worker is offline.'
  return undefined
}

export interface BrowserLaunchFieldsProps {
  /** The Worker that the Browser item targeted: the first host and network. */
  launch: LaunchBinding
  blocked?: boolean | undefined
  /** The online Workers of the account, which the two menus offer. */
  workers: Accessor<readonly Worker[]>
  /** Open the tab. The dialog closes after it returns. */
  onOpen: (choice: NewBrowserTabChoice) => void
  onClose: () => void
}

/**
 * The Browser fields: the Worker that runs the browser, the Worker
 * whose network its connections leave from, and the URL to open.
 *
 * The network follows the host until the user chooses one, so a user who only
 * moves the browser also moves its network, as a tab with no route does. When
 * the two differ, the URL resolves on the network Worker: `localhost` is that
 * Worker's machine.
 */
export const BrowserLaunchFields: Component<BrowserLaunchFieldsProps> = (props) => {
  // The keyed launcher binds each instance to one local draft.
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const urlErrorId = `new-browser-tab-url-error-${launch.draft.id}`
  const initial = form.workerId
  const [hostWorkerId, setHostWorkerId] = createSignal(initial)
  createEffect(() => {
    const online = props.workers()
    const first = online[0]
    if (!hostWorkerId() && online.length === 1 && first) {
      setHostWorkerId(first.id)
      edit({ workerId: first.id }, false)
    }
  })
  const [chosenNetwork, setChosenNetwork] = createSignal<string | null>(form.networkWorkerId || null)
  const networkWorkerId = () => chosenNetwork() ?? hostWorkerId()
  const networkNoteId = createUniqueId()
  const [networkDetailsOpen, setNetworkDetailsOpen] = createSignal(false)
  const [urlText, setUrlText] = createSignal(form.url)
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
  const submitDisabled = () => props.blocked || !!browserEndpointIssue(props.workers(), hostWorkerId(), networkWorkerId()) || url() === null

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
  }

  return (
    <form aria-label="Open browser" class={launcherStyles.form} onSubmit={handleSubmit}>
      <div data-testid="new-browser-tab-dialog" class={launcherStyles.card}>
        <LabeledField label="Run the browser on">
          <LoadingMenu
            ariaLabel="Run the browser on"
            value={hostWorkerId()}
            onChange={(id) => {
              const change = () => {
                setHostWorkerId(id)
                edit({ workerId: id, workingDir: '', checkoutPinId: '' })
              }
              if (id !== hostWorkerId() && form.workingDir)
                props.launch.confirm('Changing the host clears the previous Worker’s folder.', change)
              else if (id !== hostWorkerId())
                change()
            }}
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
            onChange={(id) => {
              setChosenNetwork(id)
              edit({ networkWorkerId: id })
            }}
            emptyLabel="No Workers online"
            placeholder="Select a Worker"
            options={options()}
            onOpen={prefetchNames}
            data-testid="new-browser-tab-network"
          />
        </LabeledField>
        <LabeledField label="URL" error={urlError()} errorId={urlErrorId}>
          <input
            type="text"
            aria-label="URL"
            aria-invalid={urlError() !== null}
            {...(urlError() !== null
              ? { 'aria-describedby': urlErrorId }
              : {})}
            placeholder="http://localhost:5173 (empty opens a blank page)"
            autocomplete="off"
            spellcheck={false}
            value={urlText()}
            onInput={(e) => {
              setUrlText(e.currentTarget.value)
              edit({ url: e.currentTarget.value })
            }}
            data-testid="new-browser-tab-url"
          />
        </LabeledField>
        <Show when={networkWorkerId() !== hostWorkerId() && known(networkWorkerId())}>
          <div class={styles.networkDetails} data-expanded={networkDetailsOpen()}>
            <button
              type="button"
              class={`outline ${styles.networkDetailsButton}`}
              aria-expanded={networkDetailsOpen()}
              aria-controls={networkNoteId}
              onClick={() => setNetworkDetailsOpen(open => !open)}
            >
              Details
            </button>
            <p id={networkNoteId} class={styles.networkNote} data-testid="new-browser-tab-network-note">
              {`The URL resolves on ${workerName(networkWorkerId())}: localhost is that Worker's machine.`}
            </p>
          </div>
        </Show>
      </div>
      <footer class={launcherStyles.actions}>
        <DialogFormFooter submitLabel="Open" submitting={false} submitDisabled={submitDisabled()} onClose={props.onClose} />
      </footer>
    </form>
  )
}
