import type {
  DesktopSshConfigHost,
  DesktopSshHost,
  DesktopSshHostConfig,
  DesktopSshTestResult,
} from './platformBridge'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type {
  SshConfigHost,
  SshErrorCode,
  SshHost,
  SshHostConfig,
  SshHostState,
  SshTestResult,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import {
  SshBinarySource,
  SshConfigHostSchema,
  SshHostConfigSchema,
  SshHostSchema,
  SshHostStatusSchema,
  SshTestResultSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { isSoloMode, isSshHostsEnabled } from '~/lib/systemInfo'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { sshHostClient } from './clients'
import { getCapabilities, isTauriApp, platformBridge } from './platformBridge'

export type SshHostsBackend = 'hub' | 'desktop' | 'unavailable'

const SSH_TEST_TIMEOUT_MS = 90_000
// Stopping a remote Worker drains active agents/shells for up to 35s plus SSH overhead.
const SSH_STOP_WORKER_TIMEOUT_MS = 60_000

const [sshUserIsAdmin, setSshUserIsAdminSignal] = createSignal(false)

/**
 * Mirrors the authenticated user's admin role from `AuthContext` so
 * `sshHostsBackend` knows whether Hub-side SSH management is authorized on a
 * multi-user Hub with `--ssh-enabled`.
 */
export function setSshUserIsAdmin(isAdmin: boolean): void {
  setSshUserIsAdminSignal(isAdmin)
}

const UNAVAILABLE_MESSAGE
  = 'SSH host management is disabled on this Hub. Connect through LeapMux Desktop or run "leapmux ssh connect <host>" from the CLI.'

export interface SshHostConfigInput {
  target: string
  displayName?: string
  user?: string
  port?: number
  identityFile?: string
  proxyJump?: string
  remoteDataDir?: string
  binarySource?: SshBinarySource
  transportMode?: SshTransportMode
  autoConnect?: boolean
  forwardAgent?: boolean
  extraSshOptions?: string[]
}

export interface DiscoverSshConfigHostsResult {
  hosts: SshConfigHost[]
  sshAvailable: boolean
  sshVersion: string
}

/**
 * Selects the active SSH supervision backend for the current runtime:
 * - 'hub': Solo, Dev, or an admin user on a multi-user Hub with --ssh-enabled.
 * - 'desktop': LeapMux Desktop in Distributed mode when Hub-side SSH is disabled
 *   or unavailable to the current user (such as a non-admin on a multi-user Hub).
 * - 'unavailable': Web or mobile browser when Hub-side SSH is unavailable.
 */
export function sshHostsBackend(): SshHostsBackend {
  if (isSshHostsEnabled() && (isSoloMode() || sshUserIsAdmin()))
    return 'hub'
  if (isTauriApp() && getCapabilities().sshHosts)
    return 'desktop'
  return 'unavailable'
}

function toBigIntMs(value: number | undefined): bigint {
  if (typeof value !== 'number' || !Number.isFinite(value))
    return 0n
  return BigInt(Math.trunc(value))
}

function normalizeConfig(input: SshHostConfigInput): DesktopSshHostConfig {
  return {
    target: input.target.trim(),
    displayName: (input.displayName ?? '').trim(),
    user: (input.user ?? '').trim(),
    port: input.port ?? 0,
    identityFile: (input.identityFile ?? '').trim(),
    proxyJump: (input.proxyJump ?? '').trim(),
    remoteDataDir: (input.remoteDataDir ?? '').trim(),
    binarySource: input.binarySource ?? SshBinarySource.AUTO,
    transportMode: input.transportMode ?? SshTransportMode.AUTO,
    autoConnect: input.autoConnect ?? false,
    forwardAgent: input.forwardAgent ?? false,
    extraSshOptions: input.extraSshOptions
      ? [...input.extraSshOptions]
      : [],
  }
}

function toProtoConfig(input: SshHostConfigInput): SshHostConfig {
  const cfg = normalizeConfig(input)
  return create(SshHostConfigSchema, {
    target: cfg.target,
    displayName: cfg.displayName,
    user: cfg.user,
    port: cfg.port,
    identityFile: cfg.identityFile,
    proxyJump: cfg.proxyJump,
    remoteDataDir: cfg.remoteDataDir,
    binarySource: cfg.binarySource as SshBinarySource,
    transportMode: cfg.transportMode as SshTransportMode,
    autoConnect: cfg.autoConnect,
    forwardAgent: cfg.forwardAgent,
    extraSshOptions: cfg.extraSshOptions,
  })
}

function desktopHostToProto(host: DesktopSshHost): SshHost {
  return create(SshHostSchema, {
    id: host.id,
    workerId: host.workerId,
    config: create(SshHostConfigSchema, {
      target: host.config.target,
      displayName: host.config.displayName,
      user: host.config.user,
      port: host.config.port,
      identityFile: host.config.identityFile,
      proxyJump: host.config.proxyJump,
      remoteDataDir: host.config.remoteDataDir,
      binarySource: host.config.binarySource as SshBinarySource,
      transportMode: host.config.transportMode as SshTransportMode,
      autoConnect: host.config.autoConnect,
      forwardAgent: host.config.forwardAgent,
      extraSshOptions: [...host.config.extraSshOptions],
    }),
    status: create(SshHostStatusSchema, {
      state: host.status.state as SshHostState,
      stage: host.status.stage,
      stageDetail: host.status.stageDetail,
      progressPercent: host.status.progressPercent,
      errorCode: host.status.errorCode as SshErrorCode,
      errorMessage: host.status.errorMessage,
      hostKeyType: host.status.hostKeyType,
      hostKeyFingerprint: host.status.hostKeyFingerprint,
      hostKeyKnownHostsEntry: host.status.hostKeyKnownHostsEntry ?? '',
      remoteOs: host.status.remoteOs,
      remoteArch: host.status.remoteArch,
      remoteHostname: host.status.remoteHostname,
      remoteWorkerVersion: host.status.remoteWorkerVersion,
      reconnectAttempt: host.status.reconnectAttempt,
      nextRetryAtMs: toBigIntMs(host.status.nextRetryAtMs),
    }),
    createdAtMs: toBigIntMs(host.createdAtMs),
    updatedAtMs: toBigIntMs(host.updatedAtMs),
    lastConnectedAtMs: toBigIntMs(host.lastConnectedAtMs),
  })
}

function desktopConfigHostToProto(host: DesktopSshConfigHost): SshConfigHost {
  return create(SshConfigHostSchema, {
    alias: host.alias,
    hostname: host.hostname,
    user: host.user,
    port: host.port,
    proxyJump: host.proxyJump,
    identityFile: host.identityFile,
    alreadySaved: host.alreadySaved,
    savedHostId: host.savedHostId,
  })
}

function desktopTestResultToProto(res: DesktopSshTestResult): SshTestResult {
  return create(SshTestResultSchema, {
    reachable: res.reachable,
    errorCode: res.errorCode as SshErrorCode,
    errorMessage: res.errorMessage,
    hostKeyType: res.hostKeyType,
    hostKeyFingerprint: res.hostKeyFingerprint,
    hostKeyKnownHostsEntry: res.hostKeyKnownHostsEntry ?? '',
    remoteOs: res.remoteOs,
    remoteArch: res.remoteArch,
    remoteHostname: res.remoteHostname,
    existingWorkerVersion: res.existingWorkerVersion,
    existingWorkerPath: res.existingWorkerPath,
    detectedAgents: [...res.detectedAgents],
    latencyMs: toBigIntMs(res.latencyMs),
  })
}

function requireDesktopScope(): WorkerTrustScope {
  const scope = currentWorkerTrustScope()
  if (!scope?.userId)
    throw new Error('Sign in before managing Desktop SSH hosts.')
  return scope
}

function requireHost(host: SshHost | undefined, op: string): SshHost {
  if (!host)
    throw new Error(`${op} returned an empty SSH host response.`)
  return host
}

export async function listSshHosts(): Promise<SshHost[]> {
  const backend = sshHostsBackend()
  if (backend === 'hub') {
    const resp = await sshHostClient.listSshHosts({})
    return resp.hosts
  }
  if (backend === 'desktop') {
    const scope = currentWorkerTrustScope()
    if (!scope?.userId)
      return []
    const resp = await platformBridge.listSshHosts(scope)
    return resp.hosts.map(desktopHostToProto)
  }
  return []
}

export async function createSshHost(params: {
  config: SshHostConfigInput
  connectNow?: boolean
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
}): Promise<SshHost> {
  const backend = sshHostsBackend()
  const connectNow = params.connectNow ?? false
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  if (backend === 'hub') {
    const resp = await sshHostClient.createSshHost({
      config: toProtoConfig(params.config),
      connectNow,
      trustHostKey,
      expectedHostKeyFingerprint,
    })
    return requireHost(resp.host, 'CreateSshHost')
  }
  if (backend === 'desktop') {
    const host = await platformBridge.createSshHost(requireDesktopScope(), {
      config: normalizeConfig(params.config),
      connectNow,
      trustHostKey,
      expectedHostKeyFingerprint,
    })
    return desktopHostToProto(host)
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function updateSshHost(params: {
  id: string
  config: SshHostConfigInput
}): Promise<SshHost> {
  const backend = sshHostsBackend()
  if (backend === 'hub') {
    const resp = await sshHostClient.updateSshHost({
      id: params.id,
      config: toProtoConfig(params.config),
    })
    return requireHost(resp.host, 'UpdateSshHost')
  }
  if (backend === 'desktop') {
    const host = await platformBridge.updateSshHost(requireDesktopScope(), {
      id: params.id,
      config: normalizeConfig(params.config),
    })
    return desktopHostToProto(host)
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function deleteSshHost(params: {
  id: string
  deregisterWorker?: boolean
  stopRemoteWorker?: boolean
}): Promise<void> {
  const backend = sshHostsBackend()
  const deregisterWorker = params.deregisterWorker ?? true
  const stopRemoteWorker = params.stopRemoteWorker ?? false
  if (backend === 'hub') {
    await sshHostClient.deleteSshHost(
      {
        id: params.id,
        deregisterWorker,
        stopRemoteWorker,
      },
      stopRemoteWorker
        ? { timeoutMs: SSH_STOP_WORKER_TIMEOUT_MS }
        : undefined,
    )
    return
  }
  if (backend === 'desktop') {
    await platformBridge.deleteSshHost(requireDesktopScope(), {
      id: params.id,
      deregisterWorker,
      stopRemoteWorker,
    })
    return
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function connectSshHost(params: {
  id: string
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
}): Promise<SshHost> {
  const backend = sshHostsBackend()
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  // Always use waitOnline: false so slow remote uploads/downloads report live
  // status through SshHostsChanged events instead of hitting the 30s RPC timeout.
  if (backend === 'hub') {
    const resp = await sshHostClient.connectSshHost({
      id: params.id,
      trustHostKey,
      waitOnline: false,
      expectedHostKeyFingerprint,
    })
    return requireHost(resp.host, 'ConnectSshHost')
  }
  if (backend === 'desktop') {
    const host = await platformBridge.connectSshHost(requireDesktopScope(), {
      id: params.id,
      trustHostKey,
      waitOnline: false,
      expectedHostKeyFingerprint,
    })
    return desktopHostToProto(host)
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function disconnectSshHost(params: {
  id: string
  stopRemoteWorker?: boolean
}): Promise<SshHost> {
  const backend = sshHostsBackend()
  const stopRemoteWorker = params.stopRemoteWorker ?? false
  if (backend === 'hub') {
    const resp = await sshHostClient.disconnectSshHost(
      {
        id: params.id,
        stopRemoteWorker,
      },
      stopRemoteWorker
        ? { timeoutMs: SSH_STOP_WORKER_TIMEOUT_MS }
        : undefined,
    )
    return requireHost(resp.host, 'DisconnectSshHost')
  }
  if (backend === 'desktop') {
    const host = await platformBridge.disconnectSshHost(requireDesktopScope(), {
      id: params.id,
      stopRemoteWorker,
    })
    return desktopHostToProto(host)
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function testSshHost(params: {
  config: SshHostConfigInput
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
}): Promise<SshTestResult> {
  const backend = sshHostsBackend()
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  if (backend === 'hub') {
    const resp = await sshHostClient.testSshHost(
      {
        config: toProtoConfig(params.config),
        trustHostKey,
        expectedHostKeyFingerprint,
      },
      { timeoutMs: SSH_TEST_TIMEOUT_MS },
    )
    if (!resp.result)
      throw new Error('TestSshHost returned an empty result.')
    return resp.result
  }
  if (backend === 'desktop') {
    const res = await platformBridge.testSshHost(requireDesktopScope(), {
      config: normalizeConfig(params.config),
      trustHostKey,
      expectedHostKeyFingerprint,
    })
    return desktopTestResultToProto(res)
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}

export async function discoverSshConfigHosts(): Promise<DiscoverSshConfigHostsResult> {
  const backend = sshHostsBackend()
  if (backend === 'hub') {
    const resp = await sshHostClient.discoverSshConfigHosts({})
    return {
      hosts: resp.hosts,
      sshAvailable: resp.sshAvailable,
      sshVersion: resp.sshVersion,
    }
  }
  if (backend === 'desktop') {
    const resp = await platformBridge.discoverSshConfigHosts(requireDesktopScope())
    return {
      hosts: resp.hosts.map(desktopConfigHostToProto),
      sshAvailable: resp.sshAvailable,
      sshVersion: resp.sshVersion,
    }
  }
  throw new Error(UNAVAILABLE_MESSAGE)
}
