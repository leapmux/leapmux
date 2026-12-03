import type { SshSignInAction } from './platformBridge'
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
  SshHostState,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import {
  mintRegistrationKey,
  revokeRegistrationKeyBestEffort,
  sshKeyLifecycle,
} from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerClient } from './clients'
import { getCapabilities, platformBridge } from './platformBridge'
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
  nonInteractiveOnly?: boolean
}

export interface DiscoverSshConfigHostsResult {
  hosts: SshConfigHost[]
  sshAvailable: boolean
  sshVersion: string
}

export interface TestSshHostResult {
  result: SshTestResult
  desktopAuthGrantId?: string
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
    nonInteractiveOnly: input.nonInteractiveOnly ?? false,
  })
}

async function mintDesktopAuthGrantIfEligible(params: {
  isLocalGateway?: boolean | undefined
  gatewayWorkerId: string
  hostId: string
  target?: string | undefined
  user?: string | undefined
  port?: number | undefined
  action: SshSignInAction
  linkedTestGrantId?: string | undefined
}): Promise<string> {
  if (!params.isLocalGateway || !getCapabilities().sshInteractiveAuth)
    return ''
  const target = params.target?.trim() ?? ''
  if (!target)
    return ''
  const resp = await platformBridge.beginSshSignIn({
    gatewayWorkerId: params.gatewayWorkerId,
    hostId: params.hostId,
    target,
    action: params.action,
    ...(params.linkedTestGrantId
      ? { linkedTestGrantId: params.linkedTestGrantId }
      : {}),
    ...(params.user?.trim()
      ? {
          user: params.user.trim(),
        }
      : {}),
    ...(params.port && params.port > 0
      ? { port: params.port }
      : {}),
  })
  return resp.grantId
}

async function cancelDesktopAuthGrantBestEffort(grantId: string | undefined, closeParkedTest: boolean): Promise<void> {
  if (!grantId)
    return
  try {
    await platformBridge.cancelSshSignIn(grantId, closeParkedTest)
  }
  catch {
    // Best-effort cleanup; never mask the caller's error.
  }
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
  isLocalGateway?: boolean
  linkedTestGrantId?: string
}): Promise<SshHost> {
  const { gatewayWorkerId } = params
  const connectNow = params.connectNow ?? false
  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
  const linkedTestGrantId = params.linkedTestGrantId?.trim() || undefined

  let keyLease = normalizeKeyLease(params.registrationKey)
  let mintedFreshKey = false
  let desktopAuthGrantId = ''
  if (connectNow && !keyLease) {
    keyLease = await mintRegistrationKey()
    mintedFreshKey = true
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen) {
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
      throw new Error('Gateway Worker disconnected before SSH host was created.')
    }
  }

  try {
    if (connectNow) {
      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: params.isLocalGateway,
        gatewayWorkerId,
        hostId: '',
        target: params.config.target,
        user: params.config.user,
        port: params.config.port,
        action: linkedTestGrantId ? 'adopt_test' : 'connect',
        linkedTestGrantId,
      })
      if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen)
        throw new Error('Gateway Worker disconnected before SSH host was created.')
    }
    const connectOptions = connectNow
      ? create(SshConnectOptionsSchema, {
          trustHostKey,
          expectedHostKeyFingerprint,
          registrationKey: keyLease?.registrationKey ?? '',
          desktopAuthGrantId,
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
      const handle = sshKeyLifecycle.trackAttempt(
        gatewayWorkerId,
        host.id,
        keyLease,
        retryConnectSshHost,
        params.isLocalGateway !== undefined
          ? { isLocalGateway: params.isLocalGateway }
          : undefined,
      )
      handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, host.id))
    }
    return host
  }
  catch (err) {
    if (mintedFreshKey && keyLease)
      await revokeRegistrationKeyBestEffort(keyLease.registrationKey)
    throw err
  }
  finally {
    await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, Boolean(linkedTestGrantId))
  }
}

export async function updateSshHost(params: {
  gatewayWorkerId: string
  id: string
  config: SshHostConfigInput
  skipReconnect?: boolean
}): Promise<SshHost> {
  const hostGen = sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id)
  const resp = await workerSshHost.updateSshHost(params.gatewayWorkerId, {
    id: params.id,
    config: toProtoConfig(params.config),
    skipReconnect: params.skipReconnect ?? false,
  })
  const host = requireHost(resp.host, 'UpdateSshHost')
  const sameHostGen = sshKeyLifecycle.hostGenerationOf(params.gatewayWorkerId, params.id) === hostGen
  const isGenerationReset = Boolean(
    params.skipReconnect
    && host.status?.state === SshHostState.DISCONNECTED
    && (host.status?.generation ?? 0n) === 0n,
  )
  if (isGenerationReset)
    sshKeyLifecycle.cancelHost(params.gatewayWorkerId, params.id)
  if (sameHostGen) {
    sshHostsStore.upsertHost(params.gatewayWorkerId, host, isGenerationReset
      ? { allowGenerationReset: true }
      : undefined)
  }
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
  isLocalGateway?: boolean
  linkedTestGrantId?: string
}

async function sendConnectSshHostRpc(params: {
  gatewayWorkerId: string
  id: string
  hostGen: string
  trustHostKey: boolean
  expectedHostKeyFingerprint: string
  keyLease: RegistrationKeyLease | undefined
  resetStaleRegistration: boolean
  desktopAuthGrantId: string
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
        desktopAuthGrantId: params.desktopAuthGrantId,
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
    let desktopAuthGrantId = ''
    try {
      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: req.isLocalGateway,
        gatewayWorkerId,
        hostId: id,
        target: currentHost?.config?.target,
        user: currentHost?.config?.user,
        port: currentHost?.config?.port,
        action: 'connect',
      })
      if (!sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, expectedAttemptId))
        throw new Error('SSH connect retry was canceled or superseded.')
      return await sendConnectSshHostRpc({
        gatewayWorkerId,
        id,
        hostGen,
        trustHostKey: false,
        expectedHostKeyFingerprint: '',
        keyLease,
        resetStaleRegistration,
        desktopAuthGrantId,
        handle,
      })
    }
    catch (err) {
      handle.rollback()
      throw err
    }
    finally {
      await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, false)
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
  const linkedTestGrantId = params.linkedTestGrantId?.trim() || undefined

  if (!suppliedKey && !forceMintKey && !resetStaleRegistration && !trustHostKey && !linkedTestGrantId) {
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
  const handle = sshKeyLifecycle.trackAttempt(
    gatewayWorkerId,
    id,
    suppliedKey,
    retryConnectSshHost,
    params.isLocalGateway !== undefined
      ? { isLocalGateway: params.isLocalGateway }
      : undefined,
  )
  const rpcPromise = (async (): Promise<SshHost> => {
    let keyLease = suppliedKey
    let unattachedMintedKey: string | undefined
    let desktopAuthGrantId = ''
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

      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: params.isLocalGateway,
        gatewayWorkerId,
        hostId: id,
        target: currentHost?.config?.target,
        user: currentHost?.config?.user,
        port: currentHost?.config?.port,
        action: linkedTestGrantId ? 'adopt_test' : 'connect',
        linkedTestGrantId,
      })
      if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen)
        throw new Error('Gateway Worker disconnected before SSH host connected.')
      if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) !== hostGen)
        throw new Error('SSH connect attempt was canceled or superseded.')

      return await sendConnectSshHostRpc({
        gatewayWorkerId,
        id,
        hostGen,
        trustHostKey,
        expectedHostKeyFingerprint,
        keyLease,
        resetStaleRegistration,
        desktopAuthGrantId,
        handle,
      })
    }
    catch (err) {
      if (unattachedMintedKey)
        await revokeRegistrationKeyBestEffort(unattachedMintedKey)
      handle.rollback()
      throw err
    }
    finally {
      await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, Boolean(linkedTestGrantId))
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
  isLocalGateway?: boolean
}): Promise<TestSshHostResult> {
  const desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
    isLocalGateway: params.isLocalGateway,
    gatewayWorkerId: params.gatewayWorkerId,
    hostId: '',
    target: params.config.target,
    user: params.config.user,
    port: params.config.port,
    action: 'test',
  })

  try {
    const resp = await workerSshHost.testSshHost(
      params.gatewayWorkerId,
      {
        config: toProtoConfig(params.config),
        trustHostKey: params.trustHostKey ?? false,
        expectedHostKeyFingerprint: params.expectedHostKeyFingerprint ?? '',
        desktopAuthGrantId,
      },
      { timeoutMs: SSH_TEST_TIMEOUT_MS },
    )
    if (!resp.result)
      throw new Error('TestSshHost returned an empty result.')
    if (!resp.result.parkedSessionReady)
      await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, false)
    return {
      result: resp.result,
      ...(desktopAuthGrantId && resp.result.parkedSessionReady
        ? { desktopAuthGrantId }
        : {}),
    }
  }
  catch (err) {
    await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, false)
    throw err
  }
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
