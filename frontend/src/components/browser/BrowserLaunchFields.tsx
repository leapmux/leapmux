import type { Accessor, Component } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { LaunchBinding } from '~/components/shell/useLauncher'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { Portal } from 'solid-js/web'
import { LabeledField } from '~/components/common/LabeledField'
import { SelectMenu } from '~/components/common/SelectMenu'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { useActionRef } from '~/components/shell/launcherHelpers'
import * as launcherStyles from '~/components/shell/TabLauncher.css'
import { WorkerSetupFallback } from '~/components/shell/WorkerLaunchPanel'
import * as setupStyles from '~/components/shell/WorkerLaunchPanel.css'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { browserProfilesStore } from '~/stores/browserProfiles.store'
import { resetOnlinePrefetch, shouldPrefetchOnline, workerInfoStore } from '~/stores/workerInfo.store'
import * as styles from './BrowserLaunchFields.css'
import { browserUrlFromInput } from './browserUrl'
import { ManageBrowserProfilesDialog } from './ManageBrowserProfilesDialog'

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
  profileId?: string | undefined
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
  launch: LaunchBinding<'browser'>
  blocked?: boolean | undefined
  /** The online Workers of the account, which the two menus offer. */
  workers: Accessor<readonly Worker[]>
  /** Optional overrides when rendered without `WorkerRegistryProvider`. */
  workersLoaded?: Accessor<boolean> | undefined
  allWorkers?: Accessor<readonly Worker[]> | undefined
  sshGatewayWorkers?: Accessor<readonly SshGatewayWorker[]> | undefined
  onRefreshWorkers?: (() => Promise<void> | void) | undefined
  submitRef?: ((submit: (() => void) | undefined) => void) | undefined
  refreshRef?: ((refresh: (() => Promise<void>) | undefined) => void) | undefined
  onPickerClose?: (() => void) | undefined
  /** Open the tab. The dialog closes after it returns. */
  onOpen: (choice: NewBrowserTabChoice) => void
}

/**
 * The Browser fields: URL + inline Open first, followed by compact Host and
 * Network pickers.
 *
 * The network follows the host until the user chooses one, so a user who only
 * moves the browser also moves its network, as a tab with no route does. When
 * the two differ, the URL resolves on the network Worker: `localhost` is that
 * Worker's machine.
 */
export const BrowserLaunchFields: Component<BrowserLaunchFieldsProps> = (props) => {
  const registry = useWorkerRegistry()
  // The keyed launcher binds each instance to one local draft.
  const launch = untrack(() => props.launch)
  const { form, edit } = launch
  const urlErrorId = `new-browser-tab-url-error-${launch.draft.id}`
  const hostWorkerId = () => form.workerId
  const [manageProfilesOn, setManageProfilesOn] = createSignal('')
  const profiles = () => browserProfilesStore.get(hostWorkerId())
  const profileId = () => form.profileId || ''
  const profileOptions = createMemo((): SelectMenuOption[] => [
    {
      value: '',
      label: 'Temporary session',
    },
    ...profiles().map(profile => ({
      value: profile.id,
      label: profile.name,
      tag: profile.activeTabId ? 'In use' : 'Persistent',
      disabled: !!profile.activeTabId,
    })),
  ])
  createEffect(on(hostWorkerId, (workerId, previous) => {
    if (previous !== undefined && workerId !== previous) {
      edit({ profileId: '' }, false)
      setManageProfilesOn('')
    }
    if (workerId)
      void browserProfilesStore.refresh(workerId)
  }))
  const networkWorkerId = () => form.networkWorkerId || form.workerId
  const workersLoaded = () => props.workersLoaded?.() ?? registry?.loaded() ?? false
  // The first host can come from the tab on screen. When that Worker is
  // offline, start without a host, as the launcher of an empty tile does.
  let checkedInheritedHost = false
  createEffect(() => {
    if (checkedInheritedHost || !workersLoaded())
      return
    checkedInheritedHost = true
    const host = untrack(hostWorkerId)
    const inherited = !launch.draft.origin.exact && host === launch.draft.origin.workerId
    if (host && inherited && !untrack(props.workers).some(worker => worker.id === host))
      edit({ workerId: '', workingDir: '' }, false)
  })
  createEffect(() => {
    const online = props.workers()
    const first = online[0]
    if (!hostWorkerId() && online.length === 1 && first)
      edit({ workerId: first.id }, false)
  })
  const networkNoteId = createUniqueId()
  const [networkDetailsOpen, setNetworkDetailsOpen] = createSignal(false)
  onMount(() => {
    const initial = untrack(hostWorkerId)
    if (initial)
      void workerInfoStore.fetchWorkerInfo(initial)
  })

  const showSetup = createMemo(() => workersLoaded() && props.workers().length === 0)
  const allWorkers = () => [
    ...(props.allWorkers?.() ?? registry?.workers() ?? props.workers()),
  ]
  const gatewayWorkers = () => [
    ...(props.sshGatewayWorkers?.() ?? registry?.sshGatewayWorkers() ?? []),
  ]
  const refreshWorkers = () => props.onRefreshWorkers?.() ?? registry?.refetch()

  const workerName = (id: string) => workerInfoStore.getName(id) || id

  const options = createMemo((): SelectMenuOption[] =>
    props.workers().map(w => ({
      value: w.id,
      label: workerName(w.id),
      leading: () => <WorkerIcon workerId={w.id} size="xs" />,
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
    const text = form.url.trim()
    if (!text)
      return ''
    return browserUrlFromInput(text)
  }
  const urlError = () => (url() === null
    ? 'Enter a URL, a host name, or a port, such as 5173.'
    : null)

  const known = (id: string) => props.workers().some(w => w.id === id)
  const submitDisabled = () => props.blocked || !!browserEndpointIssue(props.workers(), hostWorkerId(), networkWorkerId()) || url() === null
    || (profileId() !== '' && !profiles().some(profile => profile.id === profileId() && !profile.activeTabId))

  const triggerSubmit = () => {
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
      ...(profileId() ? { profileId: profileId() } : {}),
    })
  }

  const handleSubmit = (e: Event) => {
    e.preventDefault()
    triggerSubmit()
  }

  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  useActionRef(() => props.submitRef, triggerSubmit)

  useActionRef(() => props.refreshRef, async () => {
    resetOnlinePrefetch()
    const initialIds = new Set<string>()
    const initialHost = untrack(hostWorkerId)
    const initialNetwork = untrack(networkWorkerId)
    if (initialHost)
      initialIds.add(initialHost)
    if (initialNetwork)
      initialIds.add(initialNetwork)

    const initialFetches: Promise<unknown>[] = [...initialIds].map(id => workerInfoStore.fetchWorkerInfo(id, { force: true }))
    if (initialHost)
      initialFetches.push(browserProfilesStore.refresh(initialHost))
    const workersRefresh = (async () => {
      try {
        await refreshWorkers()
      }
      catch {
        // Worker registry surfaces fleet errors through its own error state.
      }
    })()
    await Promise.allSettled([workersRefresh, ...initialFetches])
    if (disposed)
      return

    const followUpIds = new Set<string>()
    const nextHost = untrack(hostWorkerId)
    const nextNetwork = untrack(networkWorkerId)
    if (nextHost && !initialIds.has(nextHost))
      followUpIds.add(nextHost)
    if (nextNetwork && !initialIds.has(nextNetwork))
      followUpIds.add(nextNetwork)
    const followUpFetches: Promise<unknown>[] = [...followUpIds].map(id => workerInfoStore.fetchWorkerInfo(id, { force: true }))
    if (nextHost && nextHost !== initialHost)
      followUpFetches.push(browserProfilesStore.refresh(nextHost))
    if (followUpFetches.length > 0)
      await Promise.allSettled(followUpFetches)
  })

  return (
    <Show
      when={!showSetup()}
      fallback={(
        <section data-testid="worker-launch-panel" class={setupStyles.setupPanel}>
          <WorkerSetupFallback
            workers={allWorkers()}
            workersLoaded={workersLoaded()}
            gatewayWorkers={gatewayWorkers()}
            onRefreshWorkers={refreshWorkers}
          />
        </section>
      )}
    >
      <form aria-label="Open browser" class={launcherStyles.form} onSubmit={handleSubmit}>
        <div data-testid="new-browser-tab-dialog" class={launcherStyles.card}>
          <LabeledField label="URL" error={urlError()} errorId={urlErrorId}>
            <div class={styles.urlRow}>
              <input
                type="text"
                class={styles.urlInput}
                aria-label="URL"
                aria-invalid={urlError() !== null}
                {...(urlError() !== null
                  ? { 'aria-describedby': urlErrorId }
                  : {})}
                placeholder="http://localhost:5173 (empty opens a blank page)"
                autocomplete="off"
                spellcheck={false}
                value={form.url}
                onInput={e => edit({ url: e.currentTarget.value })}
                data-testid="new-browser-tab-url"
              />
              <button type="submit" class={styles.openButton} disabled={submitDisabled()}>Open</button>
            </div>
          </LabeledField>
          <div class={styles.endpointRow}>
            <LabeledField label="Run the browser on">
              <SelectMenu
                ariaLabel="Run the browser on"
                value={hostWorkerId()}
                onChange={(id) => {
                  if (id !== hostWorkerId())
                    edit({ workerId: id, workingDir: '', checkoutPinId: '' })
                }}
                emptyLabel="No Workers online"
                placeholder="Select a Worker"
                options={options()}
                onOpen={prefetchNames}
                {...(props.onPickerClose === undefined
                  ? {}
                  : { onClose: props.onPickerClose })}
                data-testid="new-browser-tab-host"
              />
            </LabeledField>
            <LabeledField label="Reach the network of">
              <SelectMenu
                ariaLabel="Reach the network of"
                value={networkWorkerId()}
                onChange={id => edit({ networkWorkerId: id })}
                emptyLabel="No Workers online"
                placeholder="Select a Worker"
                options={options()}
                onOpen={prefetchNames}
                {...(props.onPickerClose === undefined
                  ? {}
                  : { onClose: props.onPickerClose })}
                data-testid="new-browser-tab-network"
              />
            </LabeledField>
          </div>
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
          <div class={styles.profileField}>
            <LabeledField
              label="Browser profile"
              actions={(
                <button
                  type="button"
                  class={`ghost small ${styles.manageProfilesButton}`}
                  disabled={!known(hostWorkerId())}
                  onClick={() => setManageProfilesOn(hostWorkerId())}
                >
                  Manage Profiles…
                </button>
              )}
            >
              <SelectMenu
                ariaLabel="Browser profile"
                value={profileId()}
                onChange={id => edit({ profileId: id })}
                options={profileOptions()}
                emptyLabel="No profiles available"
                placeholder="Temporary session"
                {...(props.onPickerClose === undefined
                  ? {}
                  : { onClose: props.onPickerClose })}
                data-testid="new-browser-tab-profile"
              />
            </LabeledField>
            <p class={styles.profileHint}>Persistent profiles keep cookies and sign-ins between restarts. Open each profile in one tab at a time.</p>
          </div>
        </div>
      </form>
      <Show when={manageProfilesOn()} keyed>
        {workerId => (
          <Portal>
            <ManageBrowserProfilesDialog workerId={workerId} workerName={workerName(workerId)} onClose={() => setManageProfilesOn('')} />
          </Portal>
        )}
      </Show>
    </Show>
  )
}
