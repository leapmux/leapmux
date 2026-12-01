import type {
  SshConfigHost,
  SshHost,
  SshHostConfig,
  SshTestResult,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { RegistrationKeyLease } from '~/lib/sshKeyLifecycle'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostConfigSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import {
  extendRegistrationKey,
  mintRegistrationKey,
  revokeRegistrationKeyBestEffort,
  sshKeyLifecycle,
} from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerClient } from './clients'
import { workerSshHost } from './workerRpc'

export { extendRegistrationKey, mintRegistrationKey, revokeRegistrationKeyBestEffort }
export type { RegistrationKeyLease }

const SSH_TEST_TIMEOUT_MS = 90_000
// Stopping a remote Worker drains active agents/shells for up to 35s plus SSH overhead.
const SSH_STOP_WORKER_TIMEOUT_MS = 60_000

/** An SSH host record paired with the gateway Worker that supervises it. */
export interface ManagedSshHost {
  gatewayWorkerId: string
  host: SshHost
}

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

function requireHost(host: SshHost | undefined, op: string): SshHost {
  if (!host)
    throw new Error(`${op} returned an empty SSH host response.`)
  return host
}

function normalizeKeyLease(key: string | RegistrationKeyLease | undefined): RegistrationKeyLease | undefined {
  if (!key)
    return undefined
  if (typeof key === 'string') {
    return key
      ? { registrationKey: key, expiresAt: 0 }
      : undefined
  }
  return key.registrationKey
    ? { registrationKey: key.registrationKey, expiresAt: key.expiresAt }
    : undefined
}

export async function createSshHost(params: {
  gatewayWorkerId: string
  config: SshHostConfigInput
  connectNow?: boolean
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
  registrationKey?: string | RegistrationKeyLease
}): Promise<SshHost> {
  const { gatewayWorkerId } = params
  const connectNow = params.connectNow ?? false
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)

  let keyLease = normalizeKeyLease(params.registrationKey)
  let mintedFreshKey = false
  if (connectNow && !keyLease) {
    keyLease = await mintRegistrationKey()
    mintedFreshKey = true
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('Gateway Worker disconnected before SSH host was created.')
    }
  }

  try {
    const resp = await workerSshHost.createSshHost(
      gatewayWorkerId,
      {
        config: toProtoConfig(params.config),
        connectNow,
        trustHostKey,
        expectedHostKeyFingerprint,
        registrationKey: keyLease?.registrationKey ?? '',
      },
      trustHostKey
        ? { timeoutMs: SSH_TEST_TIMEOUT_MS }
        : undefined,
    )
    const host = requireHost(resp.host, 'CreateSshHost')
    if (connectNow && sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen) {
      if (mintedFreshKey && keyLease)
        await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      return host
    }
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) === gwGen)
      sshHostsStore.upsertHost(gatewayWorkerId, host)
    if (connectNow) {
      const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id, keyLease)
      handle?.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
    }
    return host
  }
  catch (err) {
    if (mintedFreshKey && keyLease)
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
    throw err
  }
}

export async function updateSshHost(params: {
  gatewayWorkerId: string
  id: string
  config: SshHostConfigInput
}): Promise<SshHost> {
  const gwGen = sshKeyLifecycle.gatewayGenerationOf(params.gatewayWorkerId)
  const resp = await workerSshHost.updateSshHost(params.gatewayWorkerId, {
    id: params.id,
    config: toProtoConfig(params.config),
  })
  const host = requireHost(resp.host, 'UpdateSshHost')
  if (sshKeyLifecycle.gatewayGenerationOf(params.gatewayWorkerId) === gwGen)
    sshHostsStore.upsertHost(params.gatewayWorkerId, host)
  return host
}

export async function deleteSshHost(params: {
  gatewayWorkerId: string
  id: string
  workerId?: string
  deregisterWorker?: boolean
  stopRemoteWorker?: boolean
}): Promise<void> {
  sshKeyLifecycle.cancelHost(params.gatewayWorkerId, params.id)
  const deregisterWorker = params.deregisterWorker ?? true
  const stopRemoteWorker = params.stopRemoteWorker ?? false
  if (deregisterWorker && params.workerId) {
    try {
      await workerClient.deregisterWorker({ workerId: params.workerId })
    }
    catch (err) {
      if (!(err instanceof ConnectError && err.code === Code.NotFound))
        throw err
    }
  }
  await workerSshHost.deleteSshHost(
    params.gatewayWorkerId,
    {
      id: params.id,
      stopRemoteWorker,
    },
    stopRemoteWorker
      ? { timeoutMs: SSH_STOP_WORKER_TIMEOUT_MS }
      : undefined,
  )
}

export interface ConnectSshHostParams {
  gatewayWorkerId: string
  id: string
  host?: SshHost
  knownHubWorkerIds?: ReadonlySet<string>
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
  registrationKey?: string | RegistrationKeyLease
  forceMintKey?: boolean
  resetStaleRegistration?: boolean
  internalRetry?: boolean
  expectedAttemptId?: number
}

export async function connectSshHost(params: ConnectSshHostParams): Promise<SshHost> {
  const { gatewayWorkerId, id } = params
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  const forceMintKey = params.forceMintKey ?? false
  const resetStaleRegistration = params.resetStaleRegistration ?? false
  const internalRetry = params.internalRetry ?? false
  const suppliedKey = normalizeKeyLease(params.registrationKey)

  if (!internalRetry && !suppliedKey && !forceMintKey && !resetStaleRegistration && !trustHostKey) {
    const active = sshKeyLifecycle.activeAttemptOf(gatewayWorkerId, id)
    if (active) {
      if (active.phase === 'dispatching' && active.dispatchPromise)
        return await active.dispatchPromise
      const current = sshHostsStore.hostById(gatewayWorkerId, id) ?? active.lastHost
      if (current)
        return current
    }
  }

  if (internalRetry) {
    if (params.expectedAttemptId === undefined || !sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, params.expectedAttemptId))
      throw new Error('SSH connect retry was canceled or superseded.')
  }

  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
  const currentHost = params.host ?? sshHostsStore.hostById(gatewayWorkerId, id)
  let keyLease = suppliedKey
  let mintedFreshKey = false

  const shouldAutoMint = !keyLease && (
    forceMintKey
    || resetStaleRegistration
    || !currentHost?.workerId
    || (params.knownHubWorkerIds !== undefined && !params.knownHubWorkerIds.has(currentHost.workerId))
    || currentHost?.status?.errorCode === SshErrorCode.REGISTRATION_REQUIRED
  )

  if (shouldAutoMint) {
    keyLease = await mintRegistrationKey()
    mintedFreshKey = true
    if (internalRetry && !sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, params.expectedAttemptId!)) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('SSH connect retry was canceled or superseded.')
    }
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('Gateway Worker disconnected before SSH host connected.')
    }
  }

  const handle = sshKeyLifecycle.trackAttempt(
    gatewayWorkerId,
    id,
    keyLease,
    internalRetry
      ? { internalRetry: true, expectedAttemptId: params.expectedAttemptId! }
      : undefined,
  )
  if (!handle) {
    if (mintedFreshKey && keyLease)
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
    throw new Error('SSH connect retry was canceled or superseded.')
  }

  // Always use waitBootstrapped: false so slow remote uploads/downloads report
  // live status through WatchWorkerPrivateEvents instead of hitting RPC timeouts.
  const rpcPromise = (async (): Promise<SshHost> => {
    try {
      const resp = await workerSshHost.connectSshHost(
        gatewayWorkerId,
        {
          id,
          trustHostKey,
          waitBootstrapped: false,
          expectedHostKeyFingerprint,
          registrationKey: keyLease?.registrationKey ?? '',
          resetStaleRegistration,
        },
        trustHostKey
          ? { timeoutMs: SSH_TEST_TIMEOUT_MS }
          : undefined,
      )
      const host = requireHost(resp.host, 'ConnectSshHost')
      if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) === gwGen)
        sshHostsStore.upsertHost(gatewayWorkerId, host)
      handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, id))
      return host
    }
    catch (err) {
      handle.rollback()
      throw err
    }
  })()
  handle.setDispatchPromise(rpcPromise)
  return await rpcPromise
}

export async function disconnectSshHost(params: {
  gatewayWorkerId: string
  id: string
  stopRemoteWorker?: boolean
}): Promise<SshHost> {
  sshKeyLifecycle.cancelHost(params.gatewayWorkerId, params.id)
  const gwGen = sshKeyLifecycle.gatewayGenerationOf(params.gatewayWorkerId)
  const stopRemoteWorker = params.stopRemoteWorker ?? false
  const resp = await workerSshHost.disconnectSshHost(
    params.gatewayWorkerId,
    {
      id: params.id,
      stopRemoteWorker,
    },
    stopRemoteWorker
      ? { timeoutMs: SSH_STOP_WORKER_TIMEOUT_MS }
      : undefined,
  )
  const host = requireHost(resp.host, 'DisconnectSshHost')
  if (sshKeyLifecycle.gatewayGenerationOf(params.gatewayWorkerId) === gwGen)
    sshHostsStore.upsertHost(params.gatewayWorkerId, host)
  return host
}

export async function testSshHost(params: {
  gatewayWorkerId: string
  config: SshHostConfigInput
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
}): Promise<SshTestResult> {
  const resp = await workerSshHost.testSshHost(
    params.gatewayWorkerId,
    {
      config: toProtoConfig(params.config),
      trustHostKey: params.trustHostKey ?? false,
      expectedHostKeyFingerprint: params.expectedHostKeyFingerprint ?? '',
    },
    { timeoutMs: SSH_TEST_TIMEOUT_MS },
  )
  if (!resp.result)
    throw new Error('TestSshHost returned an empty result.')
  return resp.result
}

export async function discoverSshConfigHosts(
  gatewayWorkerId: string,
  opts?: { signal?: AbortSignal },
): Promise<DiscoverSshConfigHostsResult> {
  const resp = await workerSshHost.discoverSshConfigHosts(gatewayWorkerId, {}, opts)
  return {
    hosts: resp.hosts,
    sshAvailable: resp.sshAvailable,
    sshVersion: resp.sshVersion,
  }
}

sshKeyLifecycle.setConnectRunner(req => connectSshHost({
  gatewayWorkerId: req.gatewayWorkerId,
  id: req.id,
  internalRetry: true,
  expectedAttemptId: req.expectedAttemptId,
  ...(req.forceMintKey !== undefined
    ? { forceMintKey: req.forceMintKey }
    : {}),
  ...(req.resetStaleRegistration !== undefined
    ? { resetStaleRegistration: req.resetStaleRegistration }
    : {}),
  ...(req.registrationKey !== undefined
    ? { registrationKey: req.registrationKey }
    : {}),
}))
