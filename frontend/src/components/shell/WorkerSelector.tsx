import type { Accessor, Component } from 'solid-js'
import type { LoadingMenuOption } from '~/components/common/LoadingMenu'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { connectSshHost, sshHostsBackend } from '~/api/sshHosts'
import { LabeledField } from '~/components/common/LabeledField'
import { LoadingMenu } from '~/components/common/LoadingMenu'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Spinner } from '~/components/common/Spinner'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import { SshHostKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { formatSshTargetSummary } from '~/components/workers/WorkerContextMenu'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { formatErrorMessage } from '~/lib/errors'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'

const SSH_CONNECT_PREFIX = '__ssh_connect__:'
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
  sshHosts?: Accessor<SshHost[]>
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
  const [connectingHostId, setConnectingHostId] = createSignal<string | null>(null)
  const [sshError, setSshError] = createSignal<string | null>(null)
  const [keyDialogHost, setKeyDialogHost] = createSignal<SshHost | null>(null)
  const [keyDialogBusy, setKeyDialogBusy] = createSignal(false)
  const [keyDialogError, setKeyDialogError] = createSignal<string | null>(null)

  const sshHosts = () => (props.state.sshHosts
    ? props.state.sshHosts()
    : sshHostsStore.hosts())

  const sshAvailable = () => (props.state.sshAvailable
    ? props.state.sshAvailable()
    : sshHostsBackend() !== 'unavailable')

  const sshHostByWorkerId = createMemo(() => {
    const byWorker = new Map<string, SshHost>()
    for (const host of sshHosts()) {
      if (host.workerId)
        byWorker.set(host.workerId, host)
    }
    return byWorker
  })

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

  // Watch the SSH host currently being connected from the selector dropdown.
  createEffect(() => {
    const hostId = connectingHostId()
    if (!hostId)
      return
    const host = sshHosts().find(h => h.id === hostId) ?? sshHostsStore.hostById(hostId)
    if (!host)
      return
    const state = host.status?.state
    if (state === SshHostState.CONNECTED && host.workerId) {
      setConnectingHostId(null)
      setSshError(null)
      void selectConnectedWorker(host.workerId)
      return
    }
    if (state === SshHostState.ERROR) {
      setConnectingHostId(null)
      const code = host.status?.errorCode
      if (code === SshErrorCode.HOST_KEY_UNKNOWN || code === SshErrorCode.HOST_KEY_CHANGED) {
        setKeyDialogError(null)
        setKeyDialogHost(host)
      }
      else {
        setSshError(host.status?.errorMessage || 'Failed to connect SSH host.')
      }
    }
  })

  async function connectSavedHost(hostId: string, opts?: { trustHostKey?: boolean, expectedHostKeyFingerprint?: string }): Promise<void> {
    setSshError(null)
    setConnectingHostId(hostId)
    try {
      const updated = await connectSshHost({
        id: hostId,
        ...(opts?.trustHostKey !== undefined
          ? { trustHostKey: opts.trustHostKey }
          : {}),
        ...(opts?.expectedHostKeyFingerprint !== undefined
          ? { expectedHostKeyFingerprint: opts.expectedHostKeyFingerprint }
          : {}),
      })
      if (disposed)
        return
      sshHostsStore.upsertHost(updated)
      const state = updated.status?.state
      if (state === SshHostState.CONNECTED && updated.workerId) {
        setConnectingHostId(null)
        await selectConnectedWorker(updated.workerId)
        return
      }
      if (state === SshHostState.ERROR) {
        setConnectingHostId(null)
        const code = updated.status?.errorCode
        if (code === SshErrorCode.HOST_KEY_UNKNOWN || code === SshErrorCode.HOST_KEY_CHANGED) {
          setKeyDialogError(null)
          setKeyDialogHost(updated)
        }
        else {
          setSshError(updated.status?.errorMessage || 'Failed to connect SSH host.')
        }
        return
      }
      void sshHostsStore.refetch()
    }
    catch (err) {
      if (!disposed) {
        setConnectingHostId(null)
        setSshError(formatErrorMessage(err, 'Failed to connect SSH host.'))
      }
    }
  }

  async function handleTrustHostKey(host: SshHost, fingerprint: string): Promise<void> {
    setKeyDialogBusy(true)
    setKeyDialogError(null)
    try {
      setKeyDialogHost(null)
      await connectSavedHost(host.id, {
        trustHostKey: true,
        expectedHostKeyFingerprint: fingerprint,
      })
    }
    catch (err) {
      if (!disposed)
        setKeyDialogError(formatErrorMessage(err, 'Failed to trust SSH host key.'))
    }
    finally {
      if (!disposed)
        setKeyDialogBusy(false)
    }
  }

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
      const sshHost = byWorker.get(b.id)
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

    const savedOffline = sshHosts().filter(host => !host.workerId || !onlineIds.has(host.workerId))
    for (const host of savedOffline) {
      const hostLabel = host.config?.displayName || host.config?.target || host.id
      const isBusy = () => host.id === connectingHostId()
        || host.status?.state === SshHostState.CONNECTING
        || host.status?.state === SshHostState.RECONNECTING
      list.push({
        value: `${SSH_CONNECT_PREFIX}${host.id}`,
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

  const connectingHost = createMemo(() => {
    const id = connectingHostId()
    if (!id)
      return undefined
    return sshHosts().find(h => h.id === id) ?? sshHostsStore.hostById(id)
  })

  function handleChange(value: string) {
    if (value === SSH_CONNECT_NEW) {
      setShowSshDialog(true)
      return
    }
    if (value.startsWith(SSH_CONNECT_PREFIX)) {
      const hostId = value.slice(SSH_CONNECT_PREFIX.length)
      void connectSavedHost(hostId)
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
        <Show when={connectingHost()}>
          {host => (
            <div data-testid="worker-selector-ssh-connecting">
              <Spinner size="xs" />
              {' '}
              {host().status?.stageDetail || host().status?.stage || `Connecting to ${host().config?.displayName || host().config?.target || host().id}...`}
            </div>
          )}
        </Show>
      </LabeledField>

      <Show when={showSshDialog()}>
        <SshHostDialog
          onConnected={(_host, workerId) => {
            void selectConnectedWorker(workerId)
          }}
          onClose={() => setShowSshDialog(false)}
        />
      </Show>

      <Show when={keyDialogHost()} keyed>
        {host => (
          <SshHostKeyDialog
            mode={host.status?.errorCode === SshErrorCode.HOST_KEY_CHANGED
              ? 'changed'
              : 'unknown'}
            hostLabel={host.config?.displayName || host.config?.target || host.id}
            hostEndpoint={formatSshTargetSummary(host)}
            keyType={host.status?.hostKeyType ?? ''}
            fingerprint={host.status?.hostKeyFingerprint ?? ''}
            busy={keyDialogBusy()}
            error={keyDialogError()}
            onTrust={fp => void handleTrustHostKey(host, fp)}
            onClose={() => {
              setKeyDialogHost(null)
              setKeyDialogError(null)
            }}
          />
        )}
      </Show>
    </>
  )
}
