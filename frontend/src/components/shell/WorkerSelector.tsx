import type { Accessor, Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import Monitor from 'lucide-solid/icons/monitor'
import { createMemo, createSignal, createUniqueId, onCleanup, Show } from 'solid-js'
import { Portal } from 'solid-js/web'
import { LabeledField } from '~/components/common/LabeledField'
import { RefreshButton } from '~/components/common/RefreshButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Spinner } from '~/components/common/Spinner'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import {
  formatSshProgress,
  isSshInProgress,
  sshHostDisplayName,
} from '~/components/workers/sshHostFormat'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import {
  buildSshHostByWorkerId,
  deriveCurrentSshGatewayWorkers,
  hasMultipleSshGateways,
  managedSshHostKey,
  resolveGatewayName,
} from '~/lib/sshGateways'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import * as contextCss from './LauncherContextBar.css'

const SSH_CONNECT_NEW = '__ssh_connect_new__'
export const SSH_CONNECT_PREFIX = '__ssh_connect__:'

export function encodeManagedSshHostMenuValue(gatewayWorkerId: string, hostId: string): string {
  return `${SSH_CONNECT_PREFIX}${managedSshHostKey(gatewayWorkerId, hostId)}`
}

export function decodeManagedSshHostMenuValue(value: string): { gatewayWorkerId: string, hostId: string } | null {
  if (!value.startsWith(SSH_CONNECT_PREFIX))
    return null
  const rest = value.slice(SSH_CONNECT_PREFIX.length)
  const sep = rest.indexOf(':')
  if (sep <= 0 || sep === rest.length - 1)
    return null
  try {
    return {
      gatewayWorkerId: decodeURIComponent(rest.slice(0, sep)),
      hostId: decodeURIComponent(rest.slice(sep + 1)),
    }
  }
  catch {
    return null
  }
}

/**
 * Narrow slice of `WorkerDialogContext` that `WorkerSelector` actually
 * reads. Defined here so adding a field to the parent state doesn't
 * silently reach into this component, and so unit tests can pass a
 * stub matching just this shape. Worker metadata is read from the
 * module-scope {@link workerInfoStore} singleton rather than threaded
 * via this slice — see workerInfo.store.ts for the rationale.
 *
 * All SSH-specific fields are optional with safe defaults so minimal
 * unit-test stubs stay compatible without modification.
 */
export interface WorkerSelectorState {
  workerId: Accessor<string>
  setWorkerId: (id: string) => void
  workers: Accessor<Worker[]>
  /** All known Hub Workers (online and offline) for SSH warm-reconnect detection. */
  allWorkers?: Accessor<Worker[]>
  workersLoaded?: Accessor<boolean>
  workersRefreshing: Accessor<boolean>
  refreshWorkers: () => Promise<void> | void
  prefetchOnlineWorkerInfos: () => void
  sshHosts?: Accessor<ManagedSshHost[]>
  sshGatewayWorkers?: Accessor<SshGatewayWorker[]>
  sshAvailable?: Accessor<boolean>
  onSshWorkerConnected?: (workerId: string) => Promise<void> | void
}

interface WorkerSelectorProps {
  state: WorkerSelectorState
  variant?: 'field' | 'chip'
  /** Why the user cannot select another Worker. The chip then only shows the present one. */
  lockedReason?: string | undefined
  onClose?: () => void
}

export const WorkerSelector: Component<WorkerSelectorProps> = (props) => {
  const registry = useWorkerRegistry()
  const sshErrorId = createUniqueId()
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const [showSshDialog, setShowSshDialog] = createSignal(false)
  const [sshError, setSshError] = createSignal<string | null>(null)
  const workersLoaded = () => (props.state.workersLoaded
    ? props.state.workersLoaded()
    : true)

  const sshHosts = () => (props.state.sshHosts
    ? props.state.sshHosts()
    : sshHostsStore.hosts())

  const gatewayWorkers = createMemo<SshGatewayWorker[]>(() => {
    if (props.state.sshGatewayWorkers)
      return props.state.sshGatewayWorkers()
    return deriveCurrentSshGatewayWorkers(props.state.workers())
  })

  const sshAvailable = () => (props.state.sshAvailable
    ? props.state.sshAvailable()
    : gatewayWorkers().length > 0)

  const showGatewayLabel = createMemo(() =>
    hasMultipleSshGateways(gatewayWorkers().map(gw => gw.id), sshHosts()),
  )

  const sshHostByWorkerId = createMemo(() => buildSshHostByWorkerId(sshHosts()))

  const knownHubWorkers = () => props.state.allWorkers?.() ?? props.state.workers()

  function findManagedSshHost(gatewayWorkerId: string, hostId: string): ManagedSshHost | undefined {
    const match = sshHosts().find(
      e => e.gatewayWorkerId === gatewayWorkerId && e.host.id === hostId,
    )
    if (match)
      return match
    const host = sshHostsStore.hostById(gatewayWorkerId, hostId)
    return host
      ? { gatewayWorkerId, host }
      : undefined
  }

  async function selectConnectedWorker(workerId: string): Promise<void> {
    if (disposed || !workerId)
      return
    try {
      if (props.state.onSshWorkerConnected) {
        await props.state.onSshWorkerConnected(workerId)
        return
      }
      await props.state.refreshWorkers()
      if (!disposed)
        props.state.setWorkerId(workerId)
    }
    catch (err) {
      if (!disposed)
        setSshError(formatErrorMessage(err, 'Failed to select connected SSH Worker.'))
    }
  }

  const sshConnect = createSshConnectController({
    resolveHost: (gatewayWorkerId, hostId) => findManagedSshHost(gatewayWorkerId, hostId)?.host,
    workers: knownHubWorkers,
    onConnected: (_entry, workerId) => {
      setSshError(null)
      return selectConnectedWorker(workerId)
    },
    onConnectError: (_entry, message) => {
      setSshError(message)
    },
    onRequestError: (err) => {
      setSshError(formatErrorMessage(err, 'Failed to connect SSH host.'))
    },
  })

  // Stabilize option object identity across `workerInfoStore` and `SshHostsChanged`
  // progress ticks so `SelectMenu`'s `<For>` does not tear down unchanged rows
  // or drop focus/hover while the menu is open.
  const optionIdentity = createIdentityCache<SelectMenuOption>({
    keyOf: o => o.value,
    equals: (cached, fresh) =>
      cached.label === fresh.label
      && cached.group === fresh.group
      && cached.pinned === fresh.pinned
      && Boolean(cached.detail) === Boolean(fresh.detail),
  })

  // Warm the per-worker metadata when the menu OPENS.
  //
  // The `<select>` this replaced prefetched on `focus` and `pointerDown`;
  // `onOpen` is the menu's equivalent, and it is deliberately not keyed on the
  // worker list arriving. The prefetch fans out one E2EE handshake per online
  // worker, so firing it whenever the list changes would turn a lazy warm-up
  // into a storm on every refresh.
  //
  // The TRIGGER's own label does not depend on this: `createWorkerDialogContext`
  // fetches the selected worker's info from its own effect, so only the other
  // rows wait for the fan-out.
  // MEMOIZED, for the reason `BranchSelect` states. `workerInfo` reads the
  // whole-map signal, so ONE worker's metadata arriving notifies every reader --
  // and `onOpen` fans out a prefetch per online worker, so replies land
  // continuously while the menu is open. A plain `.map` hands `<For>` a fresh
  // array of fresh objects each time, and `<For>` reconciles by reference, so
  // every row was torn down and rebuilt on each reply: the row under the pointer
  // moved, and a focused row lost focus with the node it sat on.
  const options = createMemo((): SelectMenuOption[] => {
    const online = props.state.workers()
    const onlineIds = new Set(online.map(w => w.id))
    const byWorker = sshHostByWorkerId()

    const list: SelectMenuOption[] = online.map((b) => {
      const info = workerInfoStore.workerInfo(b.id)
      const sshEntry = byWorker.get(b.id)
      const sshHost = sshEntry?.host
      let label: string
      if (info) {
        const displayName = sshHost?.config?.displayName || info.name
        const details = [info.version, info.os, info.arch].filter(Boolean).join(', ')
        label = details
          ? `${displayName} (${details})`
          : displayName
      }
      else {
        label = sshHost?.config?.displayName || workerInfoStore.getName(b.id) || sshHost?.config?.target || b.id
      }
      return {
        value: b.id,
        label,
        leading: () => <WorkerIcon workerId={b.id} size="xs" />,
        ...(sshHost
          ? {
              detail: {
                text: () => 'SSH',
                mono: true,
              },
            }
          : {}),
      }
    })

    const savedOffline = sshHosts().filter(entry => !entry.host.workerId || !onlineIds.has(entry.host.workerId))
    const disambiguateGateway = showGatewayLabel()
    for (const entry of savedOffline) {
      const { gatewayWorkerId } = entry
      const hostId = entry.host.id
      const baseLabel = sshHostDisplayName(entry.host)
      const hostLabel = disambiguateGateway
        ? `${baseLabel} \u00B7 via ${resolveGatewayName(gatewayWorkerId, workerInfoStore.workerInfo)}`
        : baseLabel
      const isBusy = () => {
        const starting = sshConnect.startingHost()
        const connecting = sshConnect.connectingHost()
        if (
          (starting?.gatewayWorkerId === gatewayWorkerId && starting.hostId === hostId)
          || (connecting?.gatewayWorkerId === gatewayWorkerId && connecting.hostId === hostId)
        ) {
          return true
        }
        const live = findManagedSshHost(gatewayWorkerId, hostId)
        return live !== undefined && isSshInProgress(live.host)
      }
      list.push({
        value: encodeManagedSshHostMenuValue(gatewayWorkerId, hostId),
        label: hostLabel,
        group: 'Saved SSH Hosts',
        leading: () => {
          const liveHost = findManagedSshHost(gatewayWorkerId, hostId)?.host ?? entry.host
          const linkedWorkerId = liveHost.workerId || undefined
          const remoteOs = liveHost.status?.remoteOs || undefined
          return (
            <WorkerIcon
              {...(linkedWorkerId
                ? { workerId: linkedWorkerId }
                : { color: WorkerColor.NEUTRAL })}
              {...(remoteOs
                ? { os: remoteOs }
                : {})}
              size="xs"
            />
          )
        },
        detail: {
          text: () => (isBusy()
            ? 'Connecting…'
            : 'Connect'),
        },
      })
    }

    if (sshAvailable()) {
      list.push({
        value: SSH_CONNECT_NEW,
        label: '+ Connect SSH Host…',
        group: 'SSH',
        pinned: true,
      })
    }

    return optionIdentity.stabilize(list)
  }, [], {
    equals: (prev, next) => prev.length === next.length && prev.every((opt, i) => opt === next[i]),
  })

  const connectingEntry = createMemo(() => {
    const target = sshConnect.connectingHost() ?? sshConnect.startingHost()
    if (!target)
      return undefined
    return findManagedSshHost(target.gatewayWorkerId, target.hostId)
  })

  function handleChange(value: string) {
    if (value === SSH_CONNECT_NEW) {
      setShowSshDialog(true)
      return
    }
    const decoded = decodeManagedSshHostMenuValue(value)
    if (decoded) {
      const entry = findManagedSshHost(decoded.gatewayWorkerId, decoded.hostId)
      if (entry) {
        setSshError(null)
        void sshConnect.connect(entry)
      }
      return
    }
    props.state.setWorkerId(value)
  }

  const chipLabel = createMemo(() => {
    if (!workersLoaded())
      return 'Loading Workers…'
    const id = props.state.workerId()
    if (!id) {
      return props.state.workers().length === 0
        ? 'No Workers online'
        : 'Select a Worker'
    }
    const sshHost = sshHostByWorkerId().get(id)?.host
    return sshHost?.config?.displayName || workerInfoStore.getName(id) || sshHost?.config?.target || id
  })

  const connectingMessage = (host: Parameters<typeof sshHostDisplayName>[0]) =>
    sshConnect.waitingHubOnline()
      ? 'Waiting for remote Worker to come online…'
      : formatSshProgress(host, `Connecting to ${sshHostDisplayName(host)}…`)

  // Only show the loading placeholder inside the menu when no options exist yet
  // (e.g. saved offline SSH hosts stay visible while hub worker discovery runs).
  const chipLoadingLabel = () => (!workersLoaded() && options().length === 0
    ? 'Loading Workers…'
    : undefined)
  const fieldLoadingLabel = () => (!workersLoaded()
    ? 'Loading Workers…'
    : undefined)

  const hasSelectedLeadingOption = createMemo(() => {
    const id = props.state.workerId()
    if (!id)
      return false
    return options().some(o => o.value === id && Boolean(o.leading))
  })

  return (
    <>
      <Show
        when={props.variant === 'chip'}
        fallback={(
          <LabeledField
            label="Worker"
            actions={<RefreshButton onClick={props.state.refreshWorkers} loading={props.state.workersRefreshing()} title="Refresh Workers" />}
            error={sshError()}
            errorId={sshErrorId}
          >
            <SelectMenu
              ariaLabel="Worker"
              value={props.state.workerId()}
              onChange={handleChange}
              loadingLabel={fieldLoadingLabel()}
              emptyLabel="No Workers online"
              placeholder="Select a Worker"
              options={options()}
              onOpen={() => props.state.prefetchOnlineWorkerInfos()}
              data-testid="worker-select-menu"
            />
            <Show when={connectingEntry()}>
              {entry => (
                <div data-testid="worker-selector-ssh-connecting">
                  <Spinner size="xs" />
                  {' '}
                  {connectingMessage(entry().host)}
                </div>
              )}
            </Show>
          </LabeledField>
        )}
      >
        <div class={contextCss.chipSection}>
          <div class={contextCss.chipItem}>
            <SelectMenu
              variant="chip"
              ariaLabel="Worker"
              headerTitle="Worker"
              {...(hasSelectedLeadingOption()
                ? {}
                : { icon: Monitor })}
              triggerLabel={chipLabel()}
              value={props.state.workerId()}
              options={options()}
              loadingLabel={chipLoadingLabel()}
              emptyLabel="No Workers online"
              onChange={handleChange}
              onRefresh={() => void props.state.refreshWorkers()}
              refreshing={props.state.workersRefreshing()}
              refreshTitle="Refresh Workers"
              data-testid="worker-select-menu"
              disabled={props.lockedReason !== undefined}
              disabledReason={props.lockedReason}
              onOpen={() => props.state.prefetchOnlineWorkerInfos()}
              ariaInvalid={Boolean(sshError())}
              ariaDescribedBy={sshError()
                ? sshErrorId
                : undefined}
              onClose={props.onClose}
            />
          </div>
          <Show when={connectingEntry()}>
            {entry => (
              <div class={contextCss.inlineStatusChip} data-testid="worker-selector-ssh-connecting">
                <Spinner size="xs" />
                <span>{connectingMessage(entry().host)}</span>
              </div>
            )}
          </Show>
          <Show when={sshError()}>
            {message => (
              <p id={sshErrorId} role="alert" class={contextCss.attachedBanner}>
                {message()}
              </p>
            )}
          </Show>
        </div>
      </Show>

      {/* Portal both dialogs outside the surrounding form so
          submitting SshHostDialog never bubbles into or nests inside the outer form. */}
      <Show when={showSshDialog()}>
        <Portal>
          <SshHostDialog
            gatewayWorkers={gatewayWorkers()}
            workers={knownHubWorkers()}
            workersLoaded={workersLoaded()}
            onRefreshWorkers={props.state.refreshWorkers}
            {...(registry
              ? {
                  onRegisterWorker: () => {
                    setShowSshDialog(false)
                    registry.openRegisterWorker({ returnToSsh: true })
                  },
                }
              : {})}
            onConnected={(_entry, workerId) => {
              setSshError(null)
              void selectConnectedWorker(workerId).catch((err: unknown) => {
                if (!disposed)
                  setSshError(formatErrorMessage(err, 'Failed to select connected SSH Worker.'))
              })
            }}
            onClose={() => setShowSshDialog(false)}
          />
        </Portal>
      </Show>

      <SshConnectKeyDialog
        controller={sshConnect}
        gatewayNameOf={id => props.state.sshGatewayWorkers?.().find(gw => gw.id === id)?.name}
        portal
      />
    </>
  )
}
