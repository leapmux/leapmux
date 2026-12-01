import type { Accessor, Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { SshGatewayWorker } from '~/components/workers/sshHostFormat'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { Portal } from 'solid-js/web'
import { getCapabilities, localWorkerId } from '~/api/platformBridge'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import {
  buildSshHostByWorkerId,
  decodeManagedSshHostMenuValue,
  deriveSshGatewayWorkers,
  encodeManagedSshHostMenuValue,
  formatSshProgress,
  formatSshTargetSummary,
  isSshInProgress,
  resolveGatewayName,
  sshHostDisplayName,
} from '~/components/workers/sshHostFormat'
import { SshHostKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { SshErrorCode } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'

const SSH_CONNECT_NEW = '__ssh_connect_new__'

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
}

export const WorkerSelector: Component<WorkerSelectorProps> = (props) => {
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const [showSshDialog, setShowSshDialog] = createSignal(false)
  const [sshError, setSshError] = createSignal<string | null>(null)

  const sshHosts = () => (props.state.sshHosts
    ? props.state.sshHosts()
    : sshHostsStore.hosts())

  const gatewayWorkers = createMemo<SshGatewayWorker[]>(() => {
    if (props.state.sshGatewayWorkers)
      return props.state.sshGatewayWorkers()
    const caps = getCapabilities()
    return deriveSshGatewayWorkers(props.state.workers(), workerInfoStore.workerInfo, {
      localSolo: caps.localSolo,
      localWorkerId: caps.localWorker
        ? localWorkerId()
        : '',
    })
  })

  const sshAvailable = () => (props.state.sshAvailable
    ? props.state.sshAvailable()
    : gatewayWorkers().length > 0)

  const showGatewayLabel = createMemo(() => {
    const gatewayIds = new Set<string>()
    for (const gw of gatewayWorkers())
      gatewayIds.add(gw.id)
    for (const entry of sshHosts())
      gatewayIds.add(entry.gatewayWorkerId)
    return gatewayIds.size > 1
  })

  const sshHostByWorkerId = createMemo(() => buildSshHostByWorkerId(sshHosts()))

  async function selectConnectedWorker(workerId: string): Promise<void> {
    if (disposed || !workerId)
      return
    if (props.state.onSshWorkerConnected) {
      await props.state.onSshWorkerConnected(workerId)
      return
    }
    await props.state.refreshWorkers()
    if (!disposed)
      props.state.setWorkerId(workerId)
  }

  const sshConnect = createSshConnectController({
    resolveHost: (gatewayWorkerId, hostId) =>
      sshHosts().find(e => e.gatewayWorkerId === gatewayWorkerId && e.host.id === hostId)?.host
      ?? sshHostsStore.hostById(gatewayWorkerId, hostId),
    workers: () => props.state.workers(),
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
  const options = createMemo((): LoadingMenuOption[] => {
    const online = props.state.workers()
    const onlineIds = new Set(online.map(w => w.id))
    const byWorker = sshHostByWorkerId()

    const list: LoadingMenuOption[] = online.map((b) => {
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
        label = sshHost?.config?.displayName || sshHost?.config?.target || b.id
      }
      return {
        value: b.id,
        label,
        ...(sshHost
          ? {
              detail: {
                text: () => 'SSH',
              },
            }
          : {}),
      }
    })

    const savedOffline = sshHosts().filter(entry => !entry.host.workerId || !onlineIds.has(entry.host.workerId))
    const disambiguateGateway = showGatewayLabel()
    for (const entry of savedOffline) {
      const baseLabel = sshHostDisplayName(entry.host)
      const hostLabel = disambiguateGateway
        ? `${baseLabel} \u00B7 via ${resolveGatewayName(entry.gatewayWorkerId, workerInfoStore.workerInfo)}`
        : baseLabel
      const isBusy = () => {
        const starting = sshConnect.startingHost()
        const connecting = sshConnect.connectingHost()
        return (starting?.gatewayWorkerId === entry.gatewayWorkerId && starting.hostId === entry.host.id)
          || (connecting?.gatewayWorkerId === entry.gatewayWorkerId && connecting.hostId === entry.host.id)
          || isSshInProgress(entry.host)
      }
      list.push({
        value: encodeManagedSshHostMenuValue(entry.gatewayWorkerId, entry.host.id),
        label: hostLabel,
        group: 'SAVED SSH HOSTS',
        detail: {
          text: () => (isBusy()
            ? 'Connecting...'
            : 'Connect'),
        },
      })
    }

    if (sshAvailable()) {
      list.push({
        value: SSH_CONNECT_NEW,
        label: '+ Connect SSH host...',
        group: 'SSH',
        pinned: true,
      })
    }

    return list
  })

  const connectingEntry = createMemo(() => {
    const target = sshConnect.connectingHost() ?? sshConnect.startingHost()
    if (!target)
      return undefined
    return sshHosts().find(
      e => e.gatewayWorkerId === target.gatewayWorkerId && e.host.id === target.hostId,
    ) ?? (() => {
      const host = sshHostsStore.hostById(target.gatewayWorkerId, target.hostId)
      return host
        ? { gatewayWorkerId: target.gatewayWorkerId, host }
        : undefined
    })()
  })

  function handleChange(value: string) {
    if (value === SSH_CONNECT_NEW) {
      setShowSshDialog(true)
      return
    }
    const decoded = decodeManagedSshHostMenuValue(value)
    if (decoded) {
      const entry = sshHosts().find(
        e => e.gatewayWorkerId === decoded.gatewayWorkerId && e.host.id === decoded.hostId,
      ) ?? (() => {
        const host = sshHostsStore.hostById(decoded.gatewayWorkerId, decoded.hostId)
        return host
          ? { gatewayWorkerId: decoded.gatewayWorkerId, host }
          : undefined
      })()
      if (entry) {
        setSshError(null)
        void sshConnect.connect(entry)
      }
      return
    }
    props.state.setWorkerId(value)
  }

  return (
    <>
      <LabeledField
        label="Worker"
        actions={<RefreshButton onClick={props.state.refreshWorkers} disabled={props.state.workersRefreshing()} title="Refresh workers" />}
        error={sshError()}
        errorId="worker-selector-ssh-error"
      >
        <LoadingMenu
          ariaLabel="Worker"
          value={props.state.workerId()}
          onChange={handleChange}
          emptyLabel="No workers online"
          placeholder="Select a worker"
          options={options()}
          onOpen={() => props.state.prefetchOnlineWorkerInfos()}
          data-testid="worker-select-menu"
        />
        <Show when={connectingEntry()}>
          {entry => (
            <div data-testid="worker-selector-ssh-connecting">
              <Spinner size="xs" />
              {' '}
              {sshConnect.waitingHubOnline()
                ? 'Waiting for remote Worker to come online...'
                : formatSshProgress(entry().host, `Connecting to ${sshHostDisplayName(entry().host)}...`)}
            </div>
          )}
        </Show>
      </LabeledField>

      {/* Portal both dialogs out of WorkerDialogShell's <form>/<dialog> so
          submitting SshHostDialog never bubbles into or nests inside the outer form. */}
      <Show when={showSshDialog()}>
        <Portal>
          <SshHostDialog
            gatewayWorkers={gatewayWorkers()}
            workers={props.state.workers()}
            onConnected={(_entry, workerId) => {
              void selectConnectedWorker(workerId)
            }}
            onClose={() => setShowSshDialog(false)}
          />
        </Portal>
      </Show>

      <Show when={sshConnect.keyDialogHost()} keyed>
        {entry => (
          <Portal>
            <SshHostKeyDialog
              mode={entry.host.status?.errorCode === SshErrorCode.HOST_KEY_CHANGED
                ? 'changed'
                : 'unknown'}
              hostLabel={sshHostDisplayName(entry.host)}
              hostEndpoint={formatSshTargetSummary(entry.host)}
              knownHostsEntry={entry.host.status?.hostKeyKnownHostsEntry ?? ''}
              keyType={entry.host.status?.hostKeyType ?? ''}
              fingerprint={entry.host.status?.hostKeyFingerprint ?? ''}
              busy={sshConnect.keyDialogBusy()}
              error={sshConnect.keyDialogError()}
              onTrust={fp => void sshConnect.trustHostKey(entry, fp)}
              onClose={sshConnect.closeKeyDialog}
            />
          </Portal>
        )}
      </Show>
    </>
  )
}
