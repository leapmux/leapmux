import type { WorkerSection } from './useWorkerSection'
import type { PlatformCapabilities } from '~/api/platformBridge'
import type { ManagedSshHost } from '~/api/sshHosts'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { platformBridge } from '~/api/platformBridge'
import { sshConnectionFieldsChanged } from '~/api/sshHosts'
import { channelManager } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { isSshAuthRequired, isSshHostKeyError } from '~/components/workers/sshHostFormat'
import { SshErrorCode, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { storageAccountId } from '~/lib/browserStorage'
import { formatErrorMessage } from '~/lib/errors'
import { buildSshHostByWorkerId, managedSshHostKey, resolveGatewayName } from '~/lib/sshGateways'
import { sshKeyLifecycle } from '~/lib/sshKeyLifecycle'
import { workerInfoStore } from '~/stores/workerInfo.store'

interface StreamRetries {
  isWaiting: (id: string) => boolean
  reconnectNow: (id: string) => void
}

interface WorkerReconnectOptions {
  section: Pick<WorkerSection, 'workers' | 'sshHosts' | 'sshGatewayWorkers' | 'relayRefused' | 'refreshWorkerList' | 'offlineGatewayFor' | 'workerInfoFn'> & {
    sshHostActions: Pick<WorkerSection['sshHostActions'], 'onReconnect'>
  }
  desktopCapabilities: () => Pick<PlatformCapabilities, 'localWorker'> | undefined
  workerTrustScope: () => WorkerTrustScope
  workspaceConnection: StreamRetries
  privateStreams: StreamRetries
  wakeWorkerStreams: (id: string) => void
}

export interface WorkerRetryAction {
  kind: 'ssh' | 'wake' | 'start' | 'refresh' | 'streams'
  inlineLabel?: string
  menuLabel: string
  statusText?: string
  busy: boolean
  run: () => Promise<void>
}

export type GatewayUnavailableReason = 'refused' | 'offline' | 'unavailable'

export interface WorkerReconnect {
  workerAction: (id: string) => WorkerRetryAction | undefined
  sshAction: (entry: ManagedSshHost) => WorkerRetryAction | undefined
  inlineAction: (id: string) => WorkerRetryAction | undefined
  localAction: () => WorkerRetryAction | undefined
  linkedHost: (id: string) => ManagedSshHost | undefined
  gatewayAvailable: (id: string) => boolean
  gatewayUnavailableReason: (id: string) => GatewayUnavailableReason | undefined
  reconnectWorker: (id: string) => Promise<void>
}

const retryableErrors = new Set([
  SshErrorCode.UNSPECIFIED,
  SshErrorCode.UNREACHABLE,
  SshErrorCode.TIMEOUT,
  SshErrorCode.BRIDGE_DISCONNECTED,
  SshErrorCode.REGISTRATION_REQUIRED,
  SshErrorCode.REGISTRATION_FAILED,
])

type Decision = Omit<WorkerRetryAction, 'busy' | 'run' | 'kind'> & {
  key: string
  workerId: string
} & (
  | { kind: 'ssh', entry: ManagedSshHost }
  | { kind: 'wake', epoch: number, instanceId: string }
  | { kind: 'start', epoch: number }
  | { kind: 'streams' | 'refresh' }
)

interface PendingRetry {
  kind: Decision['kind']
  scope: WorkerTrustScope
  result: Promise<void>
}

function hostKey(entry: ManagedSshHost): string {
  return managedSshHostKey(entry.gatewayWorkerId, entry.host.id)
}

function sameTarget(a: Decision, b: Decision): boolean {
  if (a.kind !== b.kind || a.key !== b.key || a.workerId !== b.workerId)
    return false
  if ('epoch' in a)
    return 'epoch' in b && a.epoch === b.epoch
  if (a.kind !== 'ssh' || b.kind !== 'ssh')
    return true
  const old = a.entry.host
  const current = b.entry.host
  return old.status?.runtimeId === current.status?.runtimeId && old.status?.generation === current.status?.generation
    && (old.config === current.config || (!!current.config && !sshConnectionFieldsChanged(old.config, current.config)))
}

export function createWorkerReconnect(opts: WorkerReconnectOptions): WorkerReconnect {
  const { section } = opts
  const presence = createMemo(() => new Map(section.workers().map(w => [w.id, w.online])))
  const gateways = createMemo(() => new Set(section.sshGatewayWorkers().map(g => g.id)))
  const hosts = createMemo(() => new Map(section.sshHosts().map(entry => [
    hostKey(entry),
    entry,
  ])))
  const onlineGateway = (id: string) => presence().get(id) === true && gateways().has(id)
  const liveHostsByWorker = createMemo(() => buildSshHostByWorkerId(
    section.sshHosts().filter(entry => onlineGateway(entry.gatewayWorkerId)),
  ))
  const savedHostsByWorker = createMemo(() => buildSshHostByWorkerId(section.sshHosts()))
  const linkedHost = (id: string) => liveHostsByWorker().get(id) ?? savedHostsByWorker().get(id)

  // A client can see a saved host before it ever reaches the SSH Worker.
  // The gateway's host list disappears when the gateway goes offline.
  createEffect(() => {
    const scope = opts.workerTrustScope()
    if (!scope.storageAccount || scope.storageAccount !== storageAccountId() || scope.signal.aborted)
      return
    const names = new Map<string, string>()
    for (const [id, { host }] of liveHostsByWorker()) {
      const name = host.config?.displayName.trim() || host.config?.target
      if (name && presence().has(id))
        names.set(id, name)
    }
    if (names.size)
      workerInfoStore.cacheMissingNames(names)
  })

  const refused = () => section.relayRefused() || !!channelManager.fatalCloseInfo()
  const [pendingRetries, setPendingRetries] = createSignal(new Map<string, PendingRetry>())
  let disposed = false
  createEffect(on(opts.workerTrustScope, () => setPendingRetries(new Map()), { defer: true }))
  onCleanup(() => {
    disposed = true
    setPendingRetries(new Map())
  })

  function gatewayUnavailableReason(id: string): GatewayUnavailableReason | undefined {
    if (refused())
      return 'refused'
    if (presence().get(id) === false)
      return 'offline'
    if (!onlineGateway(id))
      return 'unavailable'
    return undefined
  }

  function pendingRetry(key: string, scope: WorkerTrustScope): PendingRetry | undefined {
    const pending = pendingRetries().get(key)
    return pending?.scope === scope
      ? pending
      : undefined
  }

  function sshDecision(key: string): Decision | undefined {
    const entry = hosts().get(key)
    if (!entry || !entry.host.id || gatewayUnavailableReason(entry.gatewayWorkerId))
      return
    const { host } = entry
    const state = host.status?.state
    if (!state || isSshHostKeyError(host) || isSshAuthRequired(host))
      return
    const menu: Decision = {
      kind: 'ssh',
      menuLabel: 'Reconnect SSH',
      key: `ssh:${key}`,
      workerId: host.workerId,
      entry,
    }
    if (state === SshHostState.CONNECTED && presence().get(host.workerId) === false)
      return { ...menu, inlineLabel: 'Reconnect', statusText: 'Worker offline' }
    if (state === SshHostState.DISCONNECTED)
      return { ...menu, inlineLabel: 'Reconnect', statusText: 'SSH disconnected' }
    if (state === SshHostState.RECONNECTING || (state === SshHostState.ERROR && retryableErrors.has(host.status!.errorCode)))
      return { ...menu, inlineLabel: 'Retry Now' }
    return menu
  }

  function deviceDecision(): Decision | undefined {
    if (!opts.desktopCapabilities()?.localWorker)
      return
    const st = platformBridge.localWorkerStatus()
    if (!st?.enabled || st.resetEpoch <= 0 || !Number.isSafeInteger(st.resetEpoch))
      return
    if (st.state === 'error') {
      return {
        kind: 'start',
        workerId: '',
        key: 'device:error',
        epoch: st.resetEpoch,
        inlineLabel: 'Retry Local Worker',
        menuLabel: 'Retry Local Worker',
        statusText: 'Local Worker failed',
      }
    }
    if (st.state === 'reconnecting' && st.instanceId.trim() && st.workerId.trim()) {
      return {
        kind: 'wake',
        workerId: st.workerId,
        key: `device:wake:${st.instanceId}`,
        instanceId: st.instanceId,
        epoch: st.resetEpoch,
        inlineLabel: 'Reconnect',
        menuLabel: 'Reconnect',
        statusText: 'Reconnecting…',
      }
    }
    return undefined
  }

  function workerDecision(workerId: string): Decision | undefined {
    if (!workerId || !presence().has(workerId))
      return
    const device = deviceDecision()
    if (device?.workerId === workerId)
      return device
    const key = `worker:${workerId}`
    if (!presence().get(workerId)) {
      const linked = linkedHost(workerId)
      if (linked && sshDecision(hostKey(linked))?.inlineLabel)
        return
      const gateway = linked
        ? (presence().get(linked.gatewayWorkerId) === false
            ? linked.gatewayWorkerId
            : undefined)
        : section.offlineGatewayFor(workerId)
      const statusText = gateway
        ? `Gateway ${resolveGatewayName(gateway, section.workerInfoFn)} is offline`
        : 'Worker offline'
      return {
        kind: 'refresh',
        workerId,
        key,
        statusText,
        menuLabel: 'Refresh Status',
        inlineLabel: 'Refresh Status',
      }
    }
    if (!refused() && (
      pendingRetry(key, opts.workerTrustScope())?.kind === 'streams'
      || opts.workspaceConnection.isWaiting(workerId)
      || opts.privateStreams.isWaiting(workerId)
    )) {
      return {
        kind: 'streams',
        workerId,
        key,
        statusText: 'Connection interrupted',
        menuLabel: 'Retry Connection',
        inlineLabel: 'Retry Connection',
      }
    }
    return undefined
  }

  function live(scope: WorkerTrustScope): boolean {
    return !disposed && !!scope.userId && !scope.signal.aborted && opts.workerTrustScope() === scope
  }

  async function dispatch(target: Decision, scope: WorkerTrustScope): Promise<void> {
    const { workerId, kind } = target
    try {
      if (!refused() && workerId)
        opts.wakeWorkerStreams(workerId)
      if (kind === 'ssh') {
        if (!refused() && target.entry.gatewayWorkerId !== workerId)
          opts.wakeWorkerStreams(target.entry.gatewayWorkerId)
        // The connection controller refreshes presence after Hub verification.
        await section.sshHostActions.onReconnect(target.entry)
        return
      }
      const refresh = section.refreshWorkerList()
      if (kind === 'wake') {
        await platformBridge.wakeLocalWorkerReconnect(scope, workerId, target.instanceId)
      }
      else if (kind === 'start') {
        // Not `reconcileLocalWorker`: a click is a request of the user, so it can open the
        // step-up prompt that the Hub demands before it registers this computer.
        await platformBridge.setLocalWorkerEnabled(scope, true)
      }
      else {
        const error = await refresh
        if (error && live(scope))
          showWarnToast(error)
      }
    }
    catch (err) {
      if (live(scope))
        showWarnToast(formatErrorMessage(err, 'Could not retry the Worker connection.'))
    }
  }

  function runRetry(target: Decision, scope: WorkerTrustScope): Promise<void> {
    const pending = untrack(() => pendingRetry(target.key, scope))
    if (pending)
      return pending.result
    let settle!: (result: Promise<void>) => void
    const result = new Promise<void>((resolve) => {
      settle = resolve
    }).finally(() => {
      setPendingRetries((current) => {
        if (current.get(target.key)?.result !== result)
          return current
        const next = new Map(current)
        next.delete(target.key)
        return next
      })
    })
    // A wake can clear the stream wait synchronously. Publish the pending
    // operation first so the focused retry survives until the list read ends.
    setPendingRetries(current => new Map(current).set(target.key, { kind: target.kind, scope, result }))
    settle(dispatch(target, scope))
    return result
  }

  function resetInProgress(target: Decision): boolean {
    if (target.kind !== 'ssh')
      return false
    const { gatewayWorkerId, host } = target.entry
    const state = sshKeyLifecycle.stateOf(gatewayWorkerId, host.id)
    return typeof state === 'string' && state !== 'idle'
      && sshKeyLifecycle.attemptIdentityOf(gatewayWorkerId, host.id)?.registrationRecovery === 'confirmed'
  }

  function action(resolve: () => Decision | undefined): WorkerRetryAction | undefined {
    const scope = opts.workerTrustScope()
    const target = resolve()
    if (!target || !live(scope))
      return
    return {
      kind: target.kind,
      menuLabel: target.menuLabel,
      ...(target.inlineLabel
        ? { inlineLabel: target.inlineLabel }
        : {}),
      ...(target.statusText
        ? { statusText: target.statusText }
        : {}),
      busy: !!pendingRetry(target.key, scope) || resetInProgress(target),
      run: () => {
        const current = untrack(resolve)
        if (!current || !live(scope) || !sameTarget(target, current) || untrack(() => resetInProgress(current)))
          return Promise.resolve()
        return runRetry(current, scope)
      },
    }
  }

  const inlineAction = (id: string) => action(() => {
    const linked = linkedHost(id)
    const client = workerDecision(id)
    if (!linked || gatewayUnavailableReason(linked.gatewayWorkerId))
      return client
    const ssh = sshDecision(hostKey(linked))
    if (ssh?.inlineLabel)
      return ssh
    if (linked.host.status?.state === SshHostState.CONNECTED)
      return client
    return undefined
  })
  return {
    linkedHost,
    gatewayUnavailableReason,
    gatewayAvailable: id => !gatewayUnavailableReason(id),
    workerAction: id => action(() => workerDecision(id)),
    sshAction: (entry) => {
      const key = hostKey(entry)
      return action(() => sshDecision(key))
    },
    inlineAction,
    localAction: () => action(() => {
      const device = deviceDecision()
      return device && !presence().has(device.workerId)
        ? device
        : undefined
    }),
    async reconnectWorker(id) {
      await inlineAction(id)?.run()
    },
  }
}
