import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { getCapabilities, localWorkerId } from '~/api/platformBridge'
import { SshBinarySource, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { isLocalWorker } from '~/lib/workerLocality'
import { workerInfoStore } from '~/stores/workerInfo.store'

/** An online Worker with SSH host management enabled (`sshHostsEnabled === true`). */
export interface SshGatewayWorker {
  id: string
  name: string
  isLocal?: boolean
}

/** Resolves a display name for a gateway Worker from `workerInfo`, falling back to its ID. */
export function resolveGatewayName(
  gatewayWorkerId: string,
  workerInfo: (id: string) => WorkerInfo | null,
): string {
  const fromInfo = workerInfo(gatewayWorkerId)?.name
  if (fromInfo)
    return fromInfo
  if (workerInfo === workerInfoStore.workerInfo) {
    const cached = workerInfoStore.getName(gatewayWorkerId)
    if (cached)
      return cached
  }
  return gatewayWorkerId
}

/**
 * Derives the list of online SSH-capable gateway Workers, placing the local
 * Worker first when present and preserving relative order otherwise.
 */
export function deriveSshGatewayWorkers(
  workers: readonly Worker[],
  workerInfo: (id: string) => WorkerInfo | null,
  locality?: { localSolo?: boolean, localWorkerId?: string },
): SshGatewayWorker[] {
  const localSolo = locality?.localSolo ?? false
  const localId = locality?.localWorkerId ?? ''
  const local: SshGatewayWorker[] = []
  const remote: SshGatewayWorker[] = []
  for (const w of workers) {
    if (!w.online)
      continue
    const info = workerInfo(w.id)
    if (info?.sshHostsEnabled !== true)
      continue
    const isLocal = isLocalWorker(workers, w.id, localSolo, localId)
    const entry: SshGatewayWorker = {
      id: w.id,
      name: info.name || w.id,
      ...(isLocal
        ? { isLocal: true }
        : {}),
    }
    if (isLocal)
      local.push(entry)
    else
      remote.push(entry)
  }
  return [
    ...local,
    ...remote,
  ]
}

/**
 * Returns true when `workerId` identifies this device's local Desktop Worker
 * (bundled Solo Worker or connected Distributed local Worker) under the
 * current platform capabilities.
 */
export function isCurrentLocalWorker(
  workers: readonly Worker[],
  workerId: string,
): boolean {
  if (!workerId)
    return false
  const caps = getCapabilities()
  return isLocalWorker(workers, workerId, caps.localSolo, localWorkerId(caps))
}

/**
 * Derives online SSH-capable gateway Workers using the current platform
 * capabilities, reactive Distributed `localWorkerId`, and `workerInfoStore`.
 */
export function deriveCurrentSshGatewayWorkers(
  workers: readonly Worker[],
  workerInfo: (id: string) => WorkerInfo | null = workerInfoStore.workerInfo,
): SshGatewayWorker[] {
  const caps = getCapabilities()
  return deriveSshGatewayWorkers(workers, workerInfo, {
    localSolo: caps.localSolo,
    localWorkerId: localWorkerId(caps),
  })
}

/**
 * Returns true when more than one distinct SSH gateway Worker ID exists across
 * the online gateways and saved SSH host entries.
 */
export function hasMultipleSshGateways(
  gatewayWorkerIds: Iterable<string>,
  sshHosts: readonly ManagedSshHost[],
): boolean {
  const gatewayIds = new Set<string>()
  for (const id of gatewayWorkerIds) {
    if (id)
      gatewayIds.add(id)
    if (gatewayIds.size > 1)
      return true
  }
  for (const entry of sshHosts) {
    if (entry.gatewayWorkerId)
      gatewayIds.add(entry.gatewayWorkerId)
    if (gatewayIds.size > 1)
      return true
  }
  return false
}

export function managedSshHostKey(gatewayWorkerId: string, hostId: string): string {
  return `${encodeURIComponent(gatewayWorkerId)}:${encodeURIComponent(hostId)}`
}

function sshHostStateRank(host: SshHost): number {
  const state = host.status?.state
  if (state === SshHostState.CONNECTED)
    return 3
  if (state === SshHostState.CONNECTING || state === SshHostState.RECONNECTING)
    return 2
  if (state === SshHostState.ERROR)
    return 1
  return 0
}

function shouldReplaceWorkerHost(existing: ManagedSshHost, candidate: ManagedSshHost): boolean {
  const candidateRank = sshHostStateRank(candidate.host)
  const existingRank = sshHostStateRank(existing.host)
  if (candidateRank !== existingRank)
    return candidateRank > existingRank
  if (candidate.gatewayWorkerId !== existing.gatewayWorkerId)
    return candidate.gatewayWorkerId < existing.gatewayWorkerId
  return candidate.host.id < existing.host.id
}

export function buildSshHostByWorkerId(hosts: readonly ManagedSshHost[]): Map<string, ManagedSshHost> {
  const byWorker = new Map<string, ManagedSshHost>()
  for (const entry of hosts) {
    const workerId = entry.host.workerId
    if (!workerId)
      continue
    const existing = byWorker.get(workerId)
    if (!existing || shouldReplaceWorkerHost(existing, entry))
      byWorker.set(workerId, entry)
  }
  return byWorker
}

// A refresh changes a running Worker. A preferred link for display does
// not confer authority when several hosts point to the same Worker.
export function sshRefreshTargets(hosts: readonly ManagedSshHost[], workers: readonly Worker[], owner: string | null) {
  const targets = new Map<string, ManagedSshHost>()
  if (!owner)
    return targets
  const owned = new Set(workers.filter(w => w.online && w.registeredBy === owner).map(w => w.id))
  const seen = new Set<string>()
  for (const entry of hosts) {
    const { workerId, config, status } = entry.host
    if (!workerId || !owned.has(workerId))
      continue
    if (seen.has(workerId)) {
      targets.delete(workerId)
      continue
    }
    seen.add(workerId)
    if (workerId !== entry.gatewayWorkerId && owned.has(entry.gatewayWorkerId)
      && config && config.binarySource !== SshBinarySource.EXISTING
      && status?.state === SshHostState.CONNECTED && status.generation > 0n && status.runtimeId) {
      targets.set(workerId, entry)
    }
  }
  return targets
}

export type WorkerSetupPurpose = 'ssh' | 'workspace'

export type WorkerSetupRegisterVariant = 'no-workers' | 'all-offline' | 'ssh-disabled'

export type WorkerSetupState
  = | { kind: 'loading' }
    | { kind: 'ready' }
    | { kind: 'local-worker', variant: WorkerSetupRegisterVariant, offlineWorkerNames: string[] }
    | { kind: 'bundled-offline' }
    | { kind: 'register', variant: WorkerSetupRegisterVariant, offlineWorkerNames: string[] }

export interface DeriveWorkerSetupStateInput {
  purpose: WorkerSetupPurpose
  workers: readonly Worker[]
  workersLoaded: boolean
  gatewayWorkers: readonly SshGatewayWorker[]
  workerInfo: (id: string) => WorkerInfo | null
  /** True while an on-demand `fetchWorkerInfo` probe is still pending for an online Worker. */
  hydratingWorkerInfo?: boolean
  /** True while Desktop's local Worker was started from this dialog and has not come online yet. */
  awaitingLocalWorker?: boolean
  capabilities: { localWorker: boolean, localSolo: boolean }
  soloMode: boolean
}

/**
 * Pure zero-Worker / zero-gateway state derivation shared by `SshHostDialog`
 * and the New Workspace / agent / terminal dialogs.
 */
export function deriveWorkerSetupState(input: DeriveWorkerSetupStateInput): WorkerSetupState {
  if (input.awaitingLocalWorker && input.capabilities.localWorker)
    return { kind: 'local-worker', variant: 'no-workers', offlineWorkerNames: [] }

  const onlineWorkers = input.workers.filter(w => w.online)
  const ready = input.purpose === 'ssh'
    ? input.gatewayWorkers.length > 0
    : onlineWorkers.length > 0
  if (ready)
    return { kind: 'ready' }

  if (!input.workersLoaded)
    return { kind: 'loading' }

  // For SSH, an online Worker whose info has not settled yet may turn out to
  // be SSH-capable; stay in loading until the caller's info probes resolve.
  if (input.purpose === 'ssh' && onlineWorkers.length > 0) {
    if (input.hydratingWorkerInfo)
      return { kind: 'loading' }
  }

  let variant: WorkerSetupRegisterVariant
  if (onlineWorkers.length > 0)
    variant = 'ssh-disabled'
  else if (input.workers.length > 0)
    variant = 'all-offline'
  else
    variant = 'no-workers'

  const offlineWorkerNames: string[] = []
  if (variant === 'all-offline') {
    for (const w of input.workers) {
      const info = input.workerInfo(w.id)
      if (input.purpose === 'ssh' && info?.sshHostsEnabled === false)
        continue
      const name = info?.name?.trim()
        || (input.workerInfo === workerInfoStore.workerInfo
          ? workerInfoStore.getName(w.id).trim()
          : '')
      if (name)
        offlineWorkerNames.push(name)
    }
  }

  if (input.capabilities.localWorker)
    return { kind: 'local-worker', variant, offlineWorkerNames }
  if (input.soloMode || input.capabilities.localSolo)
    return { kind: 'bundled-offline' }
  return { kind: 'register', variant, offlineWorkerNames }
}
