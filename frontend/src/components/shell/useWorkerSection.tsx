import type { Component } from 'solid-js'
import type { KeyPinConfirmState } from './AppShellDialogs'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { AddTunnelTarget } from '~/components/workers/AddTunnelDialog'
import type { SshHostActions } from '~/components/workers/sshHostActions'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { OpenRegisterWorkerOptions, WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { DialogState } from '~/hooks/createDialogState'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { equals } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, on, onCleanup, Show, untrack } from 'solid-js'
import { getCapabilities, isTunnelAvailable, platformBridge } from '~/api/platformBridge'
import {
  deleteSshHost,
  disconnectSshHost,
} from '~/api/sshHosts'
import { channelManager, setConfirmKeyPin } from '~/api/workerRpc'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { AddTunnelDialog } from '~/components/workers/AddTunnelDialog'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { RegisterWorkerDialog } from '~/components/workers/RegisterWorkerDialog'
import { SshHostDialog } from '~/components/workers/SshHostDialog'
import {
  formatSshTargetSummary,
  sshHostDisplayName,
} from '~/components/workers/sshHostFormat'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import * as workerStyles from '~/components/workers/workerSection.css'
import { WorkerSettingsDialog } from '~/components/workers/WorkerSettingsDialog'
import { TAURI_EVENT_TUNNELS_CHANGED } from '~/generated/contracts/desktop'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { createLogger } from '~/lib/logger'
import { deriveCurrentSshGatewayWorkers } from '~/lib/sshGateways'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { createTunnelStore } from '~/stores/tunnel.store'
import { createWorkerChannelStatusStore } from '~/stores/workerChannelStatus.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'

const log = createLogger('workerSection')

// Recover a missed native hint while a visible sidebar shows an active tunnel.
const TUNNEL_REFRESH_INTERVAL_MS = 30_000

type SshDialogMode = { kind: 'create' } | { kind: 'edit', host: ManagedSshHost }

/**
 * The worker registry: the list, its refresh triggers, SSH host management,
 * and the dialogs that mutate them.
 *
 * Lifted out of `AppShell` because it shares nothing with the rest of that
 * component — no tabs, no layout, no projection, no CRDT. It receives one trust
 * scope for Worker registry and tunnel operations. Leaving it inline
 * meant a change to how workers are
 * listed landed in the same 1300-line file that owns the CRDT bootstrap, the
 * tab join, git-status orchestration and routing policy.
 *
 * Returns the sidebar wiring plus a `Dialogs` component, because the dialogs
 * are the other half of this state: `WorkerSettingsDialog`'s `onDeregistered`
 * has to splice the list, so separating them would hand the caller a setter it
 * has no other use for.
 */
export interface UseWorkerSectionOpts {
  workerTrustScope: () => WorkerTrustScope
  /**
   * Where a TOFU key-pin mismatch is surfaced. Owned by the caller because it
   * lives in the shared `dialogs` record every AppShell dialog is threaded
   * through, and `setConfirmKeyPin` is a module-level singleton in `workerRpc`
   * that must be registered exactly once.
   */
  keyPinConfirmDialog: DialogState<KeyPinConfirmState>
  // No `clearRepoGitForWorker`. See `onDeregistered` below for why the
  // repo-keyed git store outlives a deregistration.
}

export interface WorkerSection {
  workers: () => Worker[]
  workersLoaded: () => boolean
  sshHosts: () => ManagedSshHost[]
  sshGatewayWorkers: () => SshGatewayWorker[]
  /**
   * Re-fetches the worker list. Coalescing: at most one fetch runs, and any
   * number of calls during it share one trailing fetch after it.
   */
  refetchWorkers: () => Promise<void>
  registry: WorkerRegistry
  workerInfoFn: typeof workerInfoStore.workerInfo
  channelStatusFn: ReturnType<typeof createWorkerChannelStatusStore>['getStatus']
  tunnelStore: ReturnType<typeof createTunnelStore>
  openAddTunnel: (target: AddTunnelTarget) => void
  openWorkerSettings: (worker: Worker) => void
  openRegisterWorker: (opts?: OpenRegisterWorkerOptions) => void
  sshHostActions: SshHostActions
  Dialogs: Component
}

export function useWorkerSection(opts: UseWorkerSectionOpts): WorkerSection {
  let sectionDisposed = false
  onCleanup(() => {
    sectionDisposed = true
  })
  const isScopeLive = (scope: WorkerTrustScope): boolean =>
    !sectionDisposed && opts.workerTrustScope() === scope && !scope.signal.aborted

  const workerChannelStatusStore = createWorkerChannelStatusStore(channelManager)
  const [workers, setWorkers] = createSignal<Worker[]>([])
  const [workersLoaded, setWorkersLoaded] = createSignal(false)
  const [workersError, setWorkersError] = createSignal<string | null>(null)
  const [deregisterTarget, setDeregisterTarget] = createSignal<Worker | null>(null)
  const [addTunnelTarget, setAddTunnelTarget] = createSignal<AddTunnelTarget | null>(null)
  const [showRegisterWorker, setShowRegisterWorker] = createSignal(false)
  const [registerReturnToSsh, setRegisterReturnToSsh] = createSignal(false)
  const [sshDialogMode, setSshDialogMode] = createSignal<SshDialogMode | null>(null)
  const [removeSshTarget, setRemoveSshTarget] = createSignal<ManagedSshHost | null>(null)
  const [removeDeregisterWorker, setRemoveDeregisterWorker] = createSignal(true)
  const [removeStopRemoteWorker, setRemoveStopRemoteWorker] = createSignal(false)
  const [removeBusy, setRemoveBusy] = createSignal(false)
  const [removeError, setRemoveError] = createSignal<string | null>(null)
  const tunnelStore = createTunnelStore(opts.workerTrustScope)

  const sshGatewayWorkers = createMemo<SshGatewayWorker[]>(() => deriveCurrentSshGatewayWorkers(workers()))

  // listAllWorkers() returns freshly-deserialized objects on every call.
  // Stabilize identity by id so the sidebar's <For> doesn't unmount and
  // remount every worker row on each refetch, which a `workersChanged` user
  // event or a user-events bootstrap starts. By value: `createdAt` and
  // `lastSeenAt` are nested Timestamp messages that every reply decodes afresh,
  // so the default shallow comparison never matched.
  const workerIdentity = createIdentityCache<Worker>({
    keyOf: w => w.id,
    equals: (cached, fresh) => equals(WorkerSchema, cached, fresh),
  })

  async function fetchWorkers(): Promise<void> {
    const capturedScope = opts.workerTrustScope()
    if (!capturedScope.userId || !isScopeLive(capturedScope))
      return
    try {
      const fetched = await listAllWorkers()
      if (!isScopeLive(capturedScope))
        return
      const stable = workerIdentity.stabilize(fetched)
      setWorkers(stable)
      setWorkersError(null)
      setWorkersLoaded(true)
      for (const w of stable) {
        if (w.online)
          workerInfoStore.fetchWorkerInfo(w.id)
      }
    }
    catch (err) {
      if (!isScopeLive(capturedScope))
        return
      // Best effort: a failed read keeps the last successful list, which is
      // empty before the first one. The next `workersChanged` event or
      // user-events bootstrap fetches again.
      setWorkersError(formatErrorMessage(err, 'Failed to load workers'))
      setWorkersLoaded(true)
      log.warn('Failed to list the workers; keeping the last list', err)
    }
  }

  // One fetch in flight plus at most one queued behind it. Callers awaiting
  // `refetchWorkers()` during an active fetch resolve after the trailing fetch
  // completes so newly online Workers are visible to the awaiter.
  let activeFetch: Promise<void> | null = null
  let queuedFetch: Promise<void> | null = null
  let resolveQueued: (() => void) | null = null
  function refetchWorkers(): Promise<void> {
    if (activeFetch) {
      if (!queuedFetch) {
        queuedFetch = new Promise<void>((resolve) => {
          resolveQueued = resolve
        })
      }
      return queuedFetch
    }
    const run = (async () => {
      try {
        while (true) {
          const done = resolveQueued
          queuedFetch = null
          resolveQueued = null
          await fetchWorkers()
          done?.()
          if (!queuedFetch)
            break
        }
      }
      finally {
        activeFetch = null
        if (resolveQueued) {
          const done = resolveQueued
          queuedFetch = null
          resolveQueued = null
          done()
        }
      }
    })()
    activeFetch = run
    return run
  }

  // Track scope changes even when a fetch queues behind an active request.
  createEffect(on(opts.workerTrustScope, () => {
    void refetchWorkers()
  }))

  // Belt-and-suspenders alongside Hub `workersChanged`: when Desktop's local
  // Worker reports connected before the Worker list reflects it, refresh once
  // and eagerly hydrate its workerInfo so SSH capability becomes visible.
  let lastConnectedLocalWorkerId = ''
  createEffect(() => {
    const st = platformBridge.localWorkerStatus()
    if (st?.state === 'connected' && st.workerId) {
      const id = st.workerId
      const alreadyOnline = untrack(workers).some(w => w.id === id && w.online)
      if (!alreadyOnline || lastConnectedLocalWorkerId !== id) {
        lastConnectedLocalWorkerId = id
        void refetchWorkers()
        workerInfoStore.fetchWorkerInfo(id)
      }
    }
    else {
      lastConnectedLocalWorkerId = ''
    }
  })

  const sshConnect = createSshConnectController({
    workers,
    onConnected: () => {
      void refetchWorkers()
    },
    onConnectError: (entry, message) => {
      showWarnToast(`Failed to connect SSH host "${sshHostDisplayName(entry.host)}": ${message}`)
    },
    onRequestError: (err) => {
      showWarnToast('Failed to connect SSH host', err)
    },
  })

  if (isTunnelAvailable()) {
    const [registered, setRegistered] = createSignal(false)
    const [visible, setVisible] = createSignal(document.visibilityState === 'visible')
    let disposed = false
    let unlisten: (() => void) | undefined

    function refreshTunnels(scope: WorkerTrustScope, mode: 'coalesce' | 'invalidate' = 'coalesce'): void {
      if (disposed || !scope.userId || scope.signal.aborted)
        return
      void tunnelStore.refresh(scope, mode).catch((err: unknown) => {
        if (!disposed && !scope.signal.aborted)
          log.warn('Failed to list the tunnels', err)
      })
    }

    // The hint carries no rows. Wait until its listener is attached before
    // reading the initial snapshot, then invalidate a list already in flight.
    void platformBridge.onEvent(TAURI_EVENT_TUNNELS_CHANGED, () => {
      untrack(() => {
        if (registered())
          refreshTunnels(opts.workerTrustScope(), 'invalidate')
      })
    }).then((disposeListener) => {
      if (disposed)
        disposeListener()
      else
        unlisten = disposeListener
    }).catch((err: unknown) => {
      if (!disposed)
        log.warn('Failed to listen for tunnel changes', err)
    }).finally(() => {
      if (!disposed)
        setRegistered(true)
    })

    createEffect(() => {
      const scope = opts.workerTrustScope()
      if (registered())
        refreshTunnels(scope)
    })

    const onVisibilityChange = () => {
      setVisible(document.visibilityState === 'visible')
      if (registered() && visible())
        refreshTunnels(opts.workerTrustScope(), 'invalidate')
    }
    document.addEventListener('visibilitychange', onVisibilityChange)
    createEffect(() => {
      if (!registered() || !visible() || !tunnelStore.tunnels().some(tunnel => !tunnel.keyMismatch))
        return
      const timer = window.setInterval(() => {
        refreshTunnels(opts.workerTrustScope())
      }, TUNNEL_REFRESH_INTERVAL_MS)
      onCleanup(() => window.clearInterval(timer))
    })

    onCleanup(() => {
      disposed = true
      unlisten?.()
      document.removeEventListener('visibilitychange', onVisibilityChange)
    })
  }

  let lastTrustScope: WorkerTrustScope | undefined
  createEffect(() => {
    const scope = opts.workerTrustScope()
    const target = addTunnelTarget()
    if (target && (target.scope !== scope || target.scope.signal.aborted))
      setAddTunnelTarget(null)
    if (lastTrustScope !== undefined && lastTrustScope !== scope) {
      setWorkers([])
      setWorkersLoaded(false)
      setWorkersError(null)
      setShowRegisterWorker(false)
      setRegisterReturnToSsh(false)
      setSshDialogMode(null)
      sshConnect.reset()
      setRemoveSshTarget(null)
      setRemoveError(null)
      setRemoveBusy(false)
    }
    lastTrustScope = scope
  })

  const closeAddTunnel = (target: AddTunnelTarget): void => {
    if (addTunnelTarget() === target)
      setAddTunnelTarget(null)
  }

  function handleDisconnectSshHost(entry: ManagedSshHost): void {
    const capturedScope = opts.workerTrustScope()
    sshConnect.cancelPending({ gatewayWorkerId: entry.gatewayWorkerId, hostId: entry.host.id })
    void disconnectSshHost({ gatewayWorkerId: entry.gatewayWorkerId, id: entry.host.id })
      .then(() => {
        if (isScopeLive(capturedScope))
          void refetchWorkers()
      })
      .catch((err: unknown) => {
        if (isScopeLive(capturedScope))
          log.warn('Failed to disconnect SSH host', err)
      })
  }

  function handleForgetSshHostPassword(entry: ManagedSshHost): void {
    const capturedScope = opts.workerTrustScope()
    void platformBridge.forgetSshHostCredentials(entry.host.id)
      .then(() => {
        if (isScopeLive(capturedScope))
          showInfoToast(`Cleared saved SSH passwords for "${sshHostDisplayName(entry.host)}".`)
      })
      .catch((err: unknown) => {
        if (isScopeLive(capturedScope))
          showWarnToast(`Failed to clear saved SSH passwords for "${sshHostDisplayName(entry.host)}": ${formatErrorMessage(err)}`)
      })
  }

  function openRemoveSshHost(entry: ManagedSshHost): void {
    setRemoveDeregisterWorker(true)
    setRemoveStopRemoteWorker(false)
    setRemoveError(null)
    setRemoveSshTarget(entry)
  }

  async function confirmRemoveSshHost(entry: ManagedSshHost): Promise<void> {
    if (removeBusy())
      return
    const capturedScope = opts.workerTrustScope()
    if (!isScopeLive(capturedScope))
      return
    setRemoveBusy(true)
    setRemoveError(null)
    const deregister = removeDeregisterWorker()
    const stopRemote = removeStopRemoteWorker()
    try {
      await deleteSshHost({
        gatewayWorkerId: entry.gatewayWorkerId,
        id: entry.host.id,
        workerId: entry.host.workerId,
        deregisterWorker: deregister,
        stopRemoteWorker: stopRemote,
      })
      if (!isScopeLive(capturedScope))
        return
      sshHostsStore.removeHostLocal(entry.gatewayWorkerId, entry.host.id)
      if (deregister && entry.host.workerId)
        setWorkers(prev => prev.filter(w => w.id !== entry.host.workerId))
      if (removeSshTarget() === entry)
        setRemoveSshTarget(null)
      void refetchWorkers()
    }
    catch (err) {
      if (!isScopeLive(capturedScope))
        return
      setRemoveError(formatErrorMessage(err, 'Could not remove SSH host. Try again.'))
    }
    finally {
      if (isScopeLive(capturedScope))
        setRemoveBusy(false)
    }
  }

  // The singleton registration retires with this owner and aborts its prompt.
  onCleanup(setConfirmKeyPin((workerId, expectedFingerprint, actualFingerprint, signal) =>
    new Promise((resolve, reject) => {
      signal.throwIfAborted()
      const dialog = opts.keyPinConfirmDialog
      let state: KeyPinConfirmState
      const close = () => {
        if (dialog.value() === state)
          dialog.close()
      }
      const abort = () => {
        close()
        reject(signal.reason)
      }
      state = {
        workerId,
        expectedFingerprint,
        actualFingerprint,
        resolve: (decision) => {
          if (signal.aborted || dialog.value() !== state)
            return
          signal.removeEventListener('abort', abort)
          close()
          resolve(decision)
        },
      }
      signal.addEventListener('abort', abort, { once: true })
      dialog.open(state)
    }),
  ))

  function openRegisterWorker(openOpts?: OpenRegisterWorkerOptions): void {
    setSshDialogMode(null)
    setRegisterReturnToSsh(openOpts?.returnToSsh === true)
    setShowRegisterWorker(true)
  }

  function openConnectSsh(): void {
    setShowRegisterWorker(false)
    setRegisterReturnToSsh(false)
    setSshDialogMode({ kind: 'create' })
  }

  const registry: WorkerRegistry = {
    workers,
    sshGatewayWorkers,
    loaded: workersLoaded,
    error: workersError,
    refetch: refetchWorkers,
    openRegisterWorker,
    openConnectSsh,
  }

  const Dialogs: Component = () => (
    <>
      <Show when={deregisterTarget()}>
        {target => (
          <WorkerSettingsDialog
            worker={target()}
            onClose={() => setDeregisterTarget(null)}
            // The repo-keyed git store is NOT cleared here. Deregistration
            // removes the worker from this list, and nothing removes that
            // worker's tab rows: they keep `gitToplevel`, and the sidebar groups
            // a tab by that field while it reads the branch label from the
            // store. Clearing therefore left every tab of the worker under its
            // repo with no branch name, for the life of the page, with no way
            // back -- the same defect the worker-offline sweep used to cause.
            //
            // An entry is last-known working-tree state. The rows it labels
            // outlive the deregistration, so it should too.
            onDeregistered={() => {
              const id = target().id
              setWorkers(prev => prev.filter(w => w.id !== id))
              setDeregisterTarget(null)
            }}
          />
        )}
      </Show>

      <Show when={addTunnelTarget()} keyed>
        {target => (
          <AddTunnelDialog
            target={target}
            onClose={() => closeAddTunnel(target)}
            onCreated={() => closeAddTunnel(target)}
          />
        )}
      </Show>

      <Show when={showRegisterWorker()}>
        <RegisterWorkerDialog
          workers={workers()}
          sshGatewayWorkers={sshGatewayWorkers()}
          returnToSsh={registerReturnToSsh()}
          onContinueToSsh={openConnectSsh}
          onClose={() => {
            setShowRegisterWorker(false)
            setRegisterReturnToSsh(false)
          }}
          {...(!registerReturnToSsh() && (sshGatewayWorkers().length > 0 || getCapabilities().localWorker)
            ? {
                onConnectSsh: openConnectSsh,
              }
            : {})}
        />
      </Show>

      <Show when={sshDialogMode()} keyed>
        {mode => (
          <SshHostDialog
            gatewayWorkers={sshGatewayWorkers()}
            workers={workers()}
            workersLoaded={workersLoaded()}
            {...(mode.kind === 'edit'
              ? { existingHost: mode.host }
              : {})}
            onConnected={() => {
              void refetchWorkers()
            }}
            onRefreshWorkers={refetchWorkers}
            onRegisterWorker={() => openRegisterWorker({ returnToSsh: true })}
            onClose={() => setSshDialogMode(null)}
          />
        )}
      </Show>

      <SshConnectKeyDialog
        controller={sshConnect}
        gatewayNameOf={id => sshGatewayWorkers().find(gw => gw.id === id)?.name}
      />

      <Show when={removeSshTarget()} keyed>
        {entry => (
          <ConfirmDialog
            title="Remove SSH host"
            danger
            busy={removeBusy()}
            confirmLabel="Remove host"
            data-testid="remove-ssh-host-dialog"
            confirmTestId="confirm-remove-ssh-host"
            onConfirm={() => void confirmRemoveSshHost(entry)}
            onCancel={() => {
              setRemoveSshTarget(null)
              setRemoveError(null)
            }}
          >
            <p>
              {`Remove "${sshHostDisplayName(entry.host)}" (${formatSshTargetSummary(entry.host)}) from LeapMux?`}
            </p>
            <div class={workerStyles.sshRemoveOptions}>
              <label class={workerStyles.sshRemoveCheckbox}>
                <input
                  type="checkbox"
                  data-testid="remove-ssh-deregister-worker"
                  checked={removeDeregisterWorker()}
                  disabled={removeBusy()}
                  onChange={e => setRemoveDeregisterWorker(e.currentTarget.checked)}
                />
                <span>Deregister linked LeapMux Worker (ends active remote agents/shells while connected)</span>
              </label>
              <label class={workerStyles.sshRemoveCheckbox}>
                <input
                  type="checkbox"
                  data-testid="remove-ssh-stop-remote-worker"
                  checked={removeStopRemoteWorker()}
                  disabled={removeBusy()}
                  onChange={e => setRemoveStopRemoteWorker(e.currentTarget.checked)}
                />
                <span>Stop remote Worker daemon (ends remote agents/shells)</span>
              </label>
            </div>
            <Show when={removeError()}>
              <p class={errorText} role="alert" data-testid="remove-ssh-host-error">{removeError()}</p>
            </Show>
          </ConfirmDialog>
        )}
      </Show>
    </>
  )

  return {
    workers,
    workersLoaded,
    sshHosts: sshHostsStore.hosts,
    sshGatewayWorkers,
    refetchWorkers,
    registry,
    workerInfoFn: workerInfoStore.workerInfo,
    channelStatusFn: workerChannelStatusStore.getStatus,
    tunnelStore,
    openAddTunnel: (target) => {
      if (target.scope === opts.workerTrustScope() && !target.scope.signal.aborted)
        setAddTunnelTarget(target)
    },
    openWorkerSettings: setDeregisterTarget,
    openRegisterWorker,
    sshHostActions: {
      onOpenConnect: openConnectSsh,
      onConnect: entry => void sshConnect.connect(entry),
      onDisconnect: handleDisconnectSshHost,
      onEdit: entry => setSshDialogMode({ kind: 'edit', host: entry }),
      onRemove: openRemoveSshHost,
      onVerifyKey: sshConnect.openKeyDialog,
      onForgetPassword: handleForgetSshHostPassword,
    },
    Dialogs,
  }
}
