import type {
  SshConfigHost,
  SshHost,
  SshHostConfig,
  SshTestResult,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type {
  InternalConnectRetryRequest,
  InternalRetryHandle,
  RegistrationKeyLease,
} from '~/lib/sshKeyLifecycle'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { SshConnectOptionsSchema } from '~/generated/proto/leapmux/v1/ssh_pb'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostConfigSchema,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import {
  mintRegistrationKey,
  revokeRegistrationKeyBestEffort,
  sshKeyLifecycle,
} from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerClient } from './clients'
import { workerSshHost } from './workerRpc'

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
    const connectOptions = connectNow
      ? create(SshConnectOptionsSchema, {
          trustHostKey,
          expectedHostKeyFingerprint,
          registrationKey: keyLease?.registrationKey ?? '',
        })
      : undefined
    const resp = await workerSshHost.createSshHost(
      gatewayWorkerId,
      {
        config: toProtoConfig(params.config),
        connectNow,
        ...(connectOptions !== undefined
          ? { options: connectOptions }
          : {}),
      },
      connectNow && trustHostKey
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
      const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, host.id, keyLease, retryConnectSshHost)
      handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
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
  const hostGen = sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id)
  const resp = await workerSshHost.updateSshHost(params.gatewayWorkerId, {
    id: params.id,
    config: toProtoConfig(params.config),
  })
  const host = requireHost(resp.host, 'UpdateSshHost')
  if (sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id) === hostGen)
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
}

async function sendConnectSshHostRpc(params: {
  gatewayWorkerId: string
  id: string
  hostGen: string
  trustHostKey: boolean
  expectedHostKeyFingerprint: string
  keyLease: RegistrationKeyLease | undefined
  resetStaleRegistration: boolean
  handle: InternalRetryHandle
}): Promise<SshHost> {
  // Always use waitBootstrapped: false so slow remote uploads/downloads report
  // live status through WatchWorkerPrivateEvents instead of hitting RPC timeouts.
  const resp = await workerSshHost.connectSshHost(
    params.gatewayWorkerId,
    {
      id: params.id,
      options: create(SshConnectOptionsSchema, {
        trustHostKey: params.trustHostKey,
        waitBootstrapped: false,
        expectedHostKeyFingerprint: params.expectedHostKeyFingerprint,
        registrationKey: params.keyLease?.registrationKey ?? '',
        resetStaleRegistration: params.resetStaleRegistration,
      }),
    },
    params.trustHostKey
      ? { timeoutMs: SSH_TEST_TIMEOUT_MS }
      : undefined,
  )
  const host = requireHost(resp.host, 'ConnectSshHost')
  if (sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id) === params.hostGen)
    sshHostsStore.upsertHost(params.gatewayWorkerId, host)
  params.handle.commit(host, sshHostsStore.hostById(params.gatewayWorkerId, params.id))
  return host
}

async function retryConnectSshHost(req: InternalConnectRetryRequest): Promise<SshHost> {
  const { gatewayWorkerId, id, expectedAttemptId } = req
  const forceMintKey = req.forceMintKey ?? false
  const resetStaleRegistration = req.resetStaleRegistration ?? false
  const suppliedKey = normalizeKeyLease(req.registrationKey)

  if (!sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, expectedAttemptId))
    throw new Error('SSH connect retry was canceled or superseded.')

  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
  const hostGen = sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id)
  const currentHost = sshHostsStore.hostById(gatewayWorkerId, id)
  const shouldAutoMint = !suppliedKey && (
    forceMintKey
    || resetStaleRegistration
    || !currentHost?.workerId
    || currentHost?.status?.errorCode === SshErrorCode.REGISTRATION_REQUIRED
  )

  let keyLease = suppliedKey
  let mintedFreshKey = false
  if (shouldAutoMint) {
    keyLease = await mintRegistrationKey()
    mintedFreshKey = true
    if (!sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, expectedAttemptId)) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('SSH connect retry was canceled or superseded.')
    }
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('Gateway Worker disconnected before SSH host connected.')
    }
  }

  const handle = sshKeyLifecycle.trackInternalRetry(
    gatewayWorkerId,
    id,
    expectedAttemptId,
    keyLease,
  )
  if (!handle) {
    if (mintedFreshKey && keyLease)
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
    throw new Error('SSH connect retry was canceled or superseded.')
  }

  const rpcPromise = (async (): Promise<SshHost> => {
    try {
      return await sendConnectSshHostRpc({
        gatewayWorkerId,
        id,
        hostGen,
        trustHostKey: false,
        expectedHostKeyFingerprint: '',
        keyLease,
        resetStaleRegistration,
        handle,
      })
    }
    catch (err) {
      handle.rollback()
      throw err
    }
  })()
  handle.setDispatchPromise(rpcPromise)
  return await rpcPromise
}

export async function connectSshHost(params: ConnectSshHostParams): Promise<SshHost> {
  const { gatewayWorkerId, id } = params
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  const forceMintKey = params.forceMintKey ?? false
  const resetStaleRegistration = params.resetStaleRegistration ?? false
  const suppliedKey = normalizeKeyLease(params.registrationKey)

  if (!suppliedKey && !forceMintKey && !resetStaleRegistration && !trustHostKey) {
    const active = sshKeyLifecycle.activeAttemptOf(gatewayWorkerId, id)
    if (active) {
      if (active.phase === 'dispatching' && active.dispatchPromise)
        return await active.dispatchPromise
      const current = sshHostsStore.hostById(gatewayWorkerId, id) ?? active.lastHost
      if (current)
        return current
    }
  }

  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
  const hostGen = sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id)
  const currentHost = params.host ?? sshHostsStore.hostById(gatewayWorkerId, id)
  const shouldAutoMint = !suppliedKey && (
    forceMintKey
    || resetStaleRegistration
    || !currentHost?.workerId
    || (params.knownHubWorkerIds !== undefined && !params.knownHubWorkerIds.has(currentHost.workerId))
    || currentHost?.status?.errorCode === SshErrorCode.REGISTRATION_REQUIRED
  )

  // Claim the dispatching slot synchronously before awaiting key minting so
  // concurrent non-superseding callers coalesce onto one key and one RPC.
  const handle = sshKeyLifecycle.trackAttempt(gatewayWorkerId, id, suppliedKey, retryConnectSshHost)
  const rpcPromise = (async (): Promise<SshHost> => {
    let keyLease = suppliedKey
    let unattachedMintedKey: string | undefined
    try {
      if (shouldAutoMint) {
        keyLease = await mintRegistrationKey()
        unattachedMintedKey = keyLease.registrationKey
        if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen)
          throw new Error('Gateway Worker disconnected before SSH host connected.')
        if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) !== hostGen || !handle.attachKeyLease(keyLease))
          throw new Error('SSH connect attempt was canceled or superseded.')
        unattachedMintedKey = undefined
      }

      return await sendConnectSshHostRpc({
        gatewayWorkerId,
        id,
        hostGen,
        trustHostKey,
        expectedHostKeyFingerprint,
        keyLease,
        resetStaleRegistration,
        handle,
      })
    }
    catch (err) {
      if (unattachedMintedKey)
        await revokeRegistrationKeyBestEffort(unattachedMintedKey)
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
  const hostGen = sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id)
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
  if (sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id) === hostGen)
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
