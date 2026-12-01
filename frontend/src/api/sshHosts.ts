import type { WorkerTrustScope } from '~/context/AuthContext'
import type {
  SshConfigHost,
  SshHost,
  SshHostConfig,
  SshTestResult,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import {
  SshBinarySource,
  SshHostConfigSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { currentWorkerTrustScope } from '~/lib/workerTrustScope'
import { sshHostClient } from './clients'
import { getCapabilities, isTauriApp, platformBridge } from './platformBridge'

export type SshHostsBackend = 'hub' | 'desktop' | 'unavailable'

const SSH_TEST_TIMEOUT_MS = 90_000
// Stopping a remote Worker drains active agents/shells for up to 35s plus SSH overhead.
const SSH_STOP_WORKER_TIMEOUT_MS = 60_000

const [hubCanManageSshHosts, setHubCanManageSshHostsSignal] = createSignal(false)

/**
 * Mirrors `SessionReport.canManageSshHosts` from `AuthContext` so
 * `sshHostsBackend` follows the Hub's single authorization decision.
 */
export function setHubCanManageSshHosts(allowed: boolean): void {
  setHubCanManageSshHostsSignal(allowed)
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
 * - 'hub': The Hub reported `SessionReport.can_manage_ssh_hosts = true`.
 * - 'desktop': LeapMux Desktop in Distributed mode when Hub-side SSH is disabled
 *   or unavailable to the current user (such as a non-admin on a multi-user Hub).
 * - 'unavailable': Web or mobile browser when Hub-side SSH is unavailable.
 */
export function sshHostsBackend(): SshHostsBackend {
  if (hubCanManageSshHosts())
    return 'hub'
  if (isTauriApp() && getCapabilities().sshHosts)
    return 'desktop'
  return 'unavailable'
}

function toProtoConfig(input: SshHostConfigInput): SshHostConfig {
  return create(SshHostConfigSchema, {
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
    return resp.hosts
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
    return platformBridge.createSshHost(requireDesktopScope(), {
      config: toProtoConfig(params.config),
      connectNow,
      trustHostKey,
      expectedHostKeyFingerprint,
    })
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
    return platformBridge.updateSshHost(requireDesktopScope(), {
      id: params.id,
      config: toProtoConfig(params.config),
    })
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
    return platformBridge.connectSshHost(requireDesktopScope(), {
      id: params.id,
      trustHostKey,
      waitOnline: false,
      expectedHostKeyFingerprint,
    })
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
    return platformBridge.disconnectSshHost(requireDesktopScope(), {
      id: params.id,
      stopRemoteWorker,
    })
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
    return platformBridge.testSshHost(requireDesktopScope(), {
      config: toProtoConfig(params.config),
      trustHostKey,
      expectedHostKeyFingerprint,
    })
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
  if (backend === 'desktop')
    return platformBridge.discoverSshConfigHosts(requireDesktopScope())
  throw new Error(UNAVAILABLE_MESSAGE)
}
