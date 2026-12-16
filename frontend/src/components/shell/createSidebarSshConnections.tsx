import type { Component } from 'solid-js'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
import { Code, ConnectError } from '@connectrpc/connect'
import { createEffect, createMemo, createRoot, createSignal, onCleanup, Show, untrack } from 'solid-js'
import { workerClient } from '~/api/clients'
import { sshConnectionFieldsChanged } from '~/api/sshHosts'
import { ConfirmDialog } from '~/components/common/ConfirmDialog'
import { showWarnToast } from '~/components/common/Toast'
import { createSshConnectController } from '~/components/workers/createSshConnectController'
import { formatSshTargetSummary, sshHostDisplayName } from '~/components/workers/sshHostFormat'
import { SshConnectKeyDialog } from '~/components/workers/SshHostKeyDialog'
import { SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { managedSshHostKey, resolveGatewayName } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerInfoStore } from '~/stores/workerInfo.store'

interface SidebarSshOptions {
  workers: () => readonly Worker[]
  sshGatewayWorkers: () => readonly SshGatewayWorker[]
  workerTrustScope: () => WorkerTrustScope
  isScopeLive: (scope: WorkerTrustScope) => boolean
  canConnect: (entry: ManagedSshHost) => boolean
  wakeWorkerStreams: (id: string) => void
  refetchWorkers: () => Promise<void>
}

// Keep the controllers under the section owner. The active prompt can
// unmount while its connection still needs to observe the gateway.
export function createSidebarSshConnections(opts: SidebarSshOptions) {
  const { workers, sshGatewayWorkers, isScopeLive, canConnect, refetchWorkers } = opts
  type SshController = ReturnType<typeof createSshConnectController>
  interface SidebarSshKeyPrompt {
    kind: 'key'
    controller: SshController
  }
  interface SidebarSshResetPrompt {
    kind: 'reset'
    target: ManagedSshHost
    busy: () => boolean
    confirm: () => void
    dismiss: () => void
  }
  type SidebarSshPrompt = SidebarSshKeyPrompt | SidebarSshResetPrompt
  interface SidebarSshController {
    controller: SshController
    dispose: () => void
    dismissReset: () => void
    keyPrompt: () => SidebarSshKeyPrompt | undefined
    resetPrompt: () => SidebarSshResetPrompt | undefined
  }
  const [sshControllers, setSshControllers] = createSignal(new Map<string, SidebarSshController>())
  const controllerKey = (entry: ManagedSshHost) => managedSshHostKey(entry.gatewayWorkerId, entry.host.id)

  function disposeSshControllers(): void {
    const current = untrack(sshControllers)
    setSshControllers(new Map())
    for (const item of current.values())
      item.dispose()
  }
  onCleanup(disposeSshControllers)

  function sshControllerFor(entry: ManagedSshHost): SshController {
    const key = controllerKey(entry)
    const current = untrack(sshControllers).get(key)
    if (current)
      return current.controller
    const scope = opts.workerTrustScope()
    return createRoot((dispose) => {
      const [registrationResetTarget, setRegistrationResetTarget] = createSignal<ManagedSshHost>()
      const [resetBusy, setResetBusy] = createSignal(false)
      const dismissReset = () => setRegistrationResetTarget(undefined)
      const available = (target: ManagedSshHost) => isScopeLive(scope) && canConnect(target)
      const controller = createSshConnectController({
        workers,
        observeDispatchedAttempt: true,
        canConnect: available,
        registrationRecovery: { mode: 'confirm', onMissing: setRegistrationResetTarget },
        onConnected: (_, workerId) => {
          if (!isScopeLive(scope))
            return
          opts.wakeWorkerStreams(workerId)
          void workerInfoStore.fetchWorkerInfo(workerId)
          void refetchWorkers()
        },
        onConnectError: (target, message) => {
          if (isScopeLive(scope))
            showWarnToast(`Failed to connect SSH host "${sshHostDisplayName(target.host)}": ${message}`)
        },
        onRequestError: (err) => {
          if (isScopeLive(scope))
            showWarnToast('Failed to connect SSH host', err)
        },
      })
      function sameConnection(target: ManagedSshHost): boolean {
        const { gatewayWorkerId, host } = target
        const live = sshHostsStore.hostById(gatewayWorkerId, host.id)
        return available(target) && !!host.workerId.trim() && !!host.status?.runtimeId
          && host.status.generation > 0n && live?.workerId === host.workerId
          && live.status?.state === SshHostState.CONNECTED
          && live.status.generation === host.status.generation && live.status.runtimeId === host.status.runtimeId
          && !!host.config && !sshConnectionFieldsChanged(live.config, host.config)
      }
      function currentPrompt(target: ManagedSshHost): boolean {
        return registrationResetTarget() === target && sameConnection(target)
          && !sshKeyLifecycle.activeAttemptOf(target.gatewayWorkerId, target.host.id)
      }
      createEffect(() => {
        const prompt = registrationResetTarget()
        if (prompt) {
          sshKeyLifecycle.stateOf(prompt.gatewayWorkerId, prompt.host.id)
          if (!currentPrompt(prompt))
            dismissReset()
        }
        const keyHost = controller.keyDialogHost()
        if (keyHost && !available(keyHost))
          controller.closeKeyDialog()
      })
      async function confirmRegistrationReset(target: ManagedSshHost): Promise<void> {
        if (resetBusy() || !currentPrompt(target))
          return
        setResetBusy(true)
        try {
          try {
            await workerClient.getWorker({ workerId: target.host.workerId }, { signal: scope.signal })
            if (currentPrompt(target))
              void refetchWorkers()
            return
          }
          catch (err) {
            if (!currentPrompt(target))
              return
            if (!(err instanceof ConnectError && err.code === Code.NotFound)) {
              showWarnToast('Could not check the SSH Worker registration. No reset was sent.', err)
              return
            }
          }
          dismissReset()
          await controller.resetRegistration(target, () => untrack(() => sameConnection(target)))
        }
        finally {
          if (registrationResetTarget() === target)
            dismissReset()
          setResetBusy(false)
        }
      }
      const keyPrompt = createMemo<SidebarSshKeyPrompt | undefined>(() => {
        if (!controller.keyDialogHost())
          return undefined
        return { kind: 'key', controller }
      })
      const resetPrompt = createMemo<SidebarSshResetPrompt | undefined>(() => {
        const initialTarget = registrationResetTarget()
        if (!initialTarget)
          return undefined
        return {
          kind: 'reset',
          target: initialTarget,
          busy: resetBusy,
          confirm: () => void confirmRegistrationReset(initialTarget),
          dismiss: dismissReset,
        }
      })
      setSshControllers(prev => new Map(prev).set(key, {
        controller,
        dispose,
        dismissReset,
        keyPrompt,
        resetPrompt,
      }))
      const busy = () => controller.startingHost() || controller.connectingHost() || controller.waitingHubOnline()
        || controller.keyDialogHost() || controller.keyDialogBusy() || registrationResetTarget() || resetBusy()
      createEffect(() => {
        if (busy())
          return
        // Dispatch and transitions between observation and a prompt are synchronous.
        queueMicrotask(() => {
          if (sshControllers().get(key)?.controller !== controller || busy())
            return
          const next = new Map(sshControllers())
          next.delete(key)
          setSshControllers(next)
          dispose()
        })
      })
      return controller
    })
  }
  const pendingDialogs = createMemo<SidebarSshPrompt[]>((previous) => {
    const pending = new Set<SidebarSshPrompt>()
    for (const item of sshControllers().values()) {
      const keyPrompt = item.keyPrompt()
      const resetPrompt = item.resetPrompt()
      if (keyPrompt)
        pending.add(keyPrompt)
      if (resetPrompt)
        pending.add(resetPrompt)
    }
    // Keep the current dialog mounted when another host's lookup finishes.
    return [
      ...previous.filter(prompt => pending.delete(prompt)),
      ...pending,
    ]
  }, [])

  function cancelHostAttempt(entry: ManagedSshHost) {
    const item = sshControllers().get(controllerKey(entry))
    item?.dismissReset()
    item?.controller.reset()
  }

  const Dialogs: Component = () => (
    <Show when={pendingDialogs()[0]} keyed>
      {prompt => (prompt.kind === 'key'
        ? (
            <SshConnectKeyDialog
              controller={prompt.controller}
              gatewayNameOf={id => sshGatewayWorkers().find(gw => gw.id === id)?.name}
            />
          )
        : (
            <ConfirmDialog
              title="Reset SSH Worker registration?"
              danger
              busy={prompt.busy()}
              confirmLabel="Reset registration"
              data-testid="reset-ssh-registration-dialog"
              confirmTestId="confirm-ssh-registration-reset"
              cancelTestId="cancel-ssh-registration-reset"
              onConfirm={prompt.confirm}
              onCancel={prompt.dismiss}
            >
              <p>
                <strong>{sshHostDisplayName(prompt.target.host)}</strong>
                {' '}
                <code>{`(${formatSshTargetSummary(prompt.target.host)})`}</code>
                {' via '}
                <strong>{resolveGatewayName(prompt.target.gatewayWorkerId, workerInfoStore.workerInfo)}</strong>
              </p>
              <p>The Hub cannot find this Worker’s registration.</p>
              <p role="alert" data-variant="danger">
                <span>
                  <strong>Reset stops the remote Worker and ends its running agents and shells.</strong>
                  {' It clears the old Worker registration and its credentials. If the new registration fails, the Worker may stay stopped.'}
                </span>
              </p>
              <p>A fresh SSH connection can prompt for SSH credentials and interrupt the existing bridge before registration starts.</p>
            </ConfirmDialog>
          ))}
    </Show>
  )

  return {
    connect: (entry: ManagedSshHost) => void sshControllerFor(entry).connect(entry),
    reconnect: (entry: ManagedSshHost) => sshControllerFor(entry).reconnect(entry),
    updateAndRestart: (entry: ManagedSshHost, updateOpts?: { refreshBinary?: boolean }) =>
      sshControllerFor(entry).updateAndRestart(entry, updateOpts),
    verifyKey(entry: ManagedSshHost) {
      if (isScopeLive(opts.workerTrustScope()) && canConnect(entry))
        sshControllerFor(entry).openKeyDialog(entry)
    },
    cancelHostAttempt,
    dispose: disposeSshControllers,
    Dialogs,
  }
}
