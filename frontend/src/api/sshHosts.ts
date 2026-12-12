import type { SshSignInAction } from './platformBridge'
import type { SshConnectOptions } from '~/generated/proto/leapmux/v1/ssh_pb'
import type {
  SshConfigHost,
  SshHost,
  SshHostConfig,
  SshTestResult,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type {
  InternalConnectRetryRequest,
  RegistrationKeyLease,
  RegistrationRecovery,
} from '~/lib/sshKeyLifecycle'
import { create, equals } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import {
  SSH_SIGN_IN_ACTION_ADOPT_TEST,
  SSH_SIGN_IN_ACTION_CONNECT,
  SSH_SIGN_IN_ACTION_TEST,
} from '~/generated/contracts/desktop'
import { SshConnectOptionsSchema } from '~/generated/proto/leapmux/v1/ssh_pb'
import {
  SshBinarySource,
  SshErrorCode,
  SshHostConfigSchema,
  SshHostState,
  SshTransportMode,
} from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { ChannelError } from '~/lib/channelError'
import { fatalCloseError } from '~/lib/fatalCloseMessage'
import {
  mintRegistrationKey,
  revokeRegistrationKeyBestEffort,
  sshKeyLifecycle,
} from '~/lib/sshKeyLifecycle'
import { sshHostsStore } from '~/stores/sshHosts.store'
import { workerClient } from './clients'
import { getCapabilities, platformBridge } from './platformBridge'
import { channelManager, workerSshHost } from './workerRpc'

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

export function toSshHostConfig(input: SshHostConfigInput): SshHostConfig {
  return create(SshHostConfigSchema, {
    target: input.target.trim(),
    displayName: (input.displayName ?? '').trim(),
    user: (input.user ?? '').trim(),
    port: input.port ?? 0,
    identityFile: (input.identityFile ?? '').trim(),
    proxyJump: (input.proxyJump ?? '').trim(),
    remoteDataDir: (input.remoteDataDir ?? '').trim(),
    binarySource: input.binarySource || SshBinarySource.AUTO,
    transportMode: input.transportMode || SshTransportMode.AUTO,
    autoConnect: input.autoConnect ?? false,
    forwardAgent: input.forwardAgent ?? false,
    extraSshOptions: input.extraSshOptions
      ? [...input.extraSshOptions]
      : [],
    nonInteractiveOnly: input.nonInteractiveOnly ?? false,
  })
}

/**
 * Matches backend `sshworker.ParkedTestConfigHash` by comparing the canonical
 * protobuf `SshHostConfig` with display-only metadata (`displayName` and
 * `autoConnect`) cleared.
 */
export function sshConnectionFieldsChanged(
  prev: SshHostConfig | undefined,
  next: SshHostConfigInput,
): boolean {
  if (!prev)
    return true
  return !equals(
    SshHostConfigSchema,
    toSshHostConfig({ ...prev, displayName: '', autoConnect: false }),
    toSshHostConfig({ ...next, displayName: '', autoConnect: false }),
  )
}

async function mintDesktopAuthGrantIfEligible(params: {
  isLocalGateway: boolean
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

async function cleanupDesktopAuthGrant(
  desktopAuthGrantId: string,
  linkedTestGrantId: string | undefined,
): Promise<void> {
  if (desktopAuthGrantId)
    await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, Boolean(linkedTestGrantId))
  else if (linkedTestGrantId)
    await cancelDesktopAuthGrantBestEffort(linkedTestGrantId, true)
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
  isLocalGateway: boolean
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

  try {
    if (connectNow && !keyLease) {
      keyLease = await mintRegistrationKey()
      mintedFreshKey = true
      if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen)
        throw new Error('Gateway Worker disconnected before SSH host was created.')
    }
    if (connectNow) {
      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: params.isLocalGateway,
        gatewayWorkerId,
        hostId: '',
        target: params.config.target,
        user: params.config.user,
        port: params.config.port,
        action: linkedTestGrantId
          ? SSH_SIGN_IN_ACTION_ADOPT_TEST
          : SSH_SIGN_IN_ACTION_CONNECT,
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
    const snapshotRevision = sshHostsStore.snapshotRevision(gatewayWorkerId)
    const resp = await workerSshHost.createSshHost(
      gatewayWorkerId,
      {
        config: toSshHostConfig(params.config),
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
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) === gwGen) {
      if (connectNow)
        mergeHostReply(gatewayWorkerId, host, snapshotRevision)
      else
        sshHostsStore.upsertHost(gatewayWorkerId, host)
    }
    if (connectNow) {
      const handle = sshKeyLifecycle.trackAttempt(
        gatewayWorkerId,
        host.id,
        keyLease,
        retryConnectSshHost,
        { isLocalGateway: params.isLocalGateway },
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
    await cleanupDesktopAuthGrant(desktopAuthGrantId, linkedTestGrantId)
  }
}

export interface UpdateSshHostParams {
  gatewayWorkerId: string
  id: string
  config: SshHostConfigInput
  connectNow?: boolean
  host?: SshHost
  knownHubWorkerIds?: ReadonlySet<string>
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
  registrationKey?: string | RegistrationKeyLease
  isLocalGateway: boolean
  linkedTestGrantId?: string
}

export async function updateSshHost(params: UpdateSshHostParams): Promise<SshHost> {
  const { gatewayWorkerId, id } = params
  const connectNow = params.connectNow ?? false
  const linkedTestGrantId = params.linkedTestGrantId?.trim() || undefined

  if (!connectNow) {
    try {
      const hostGen = sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id)
      const before = sshHostsStore.hostById(gatewayWorkerId, id)
      const snapshotRevision = sshHostsStore.snapshotRevision(gatewayWorkerId)
      const resp = await workerSshHost.updateSshHost(gatewayWorkerId, {
        id,
        config: toSshHostConfig(params.config),
        connectNow: false,
      })
      const host = requireHost(resp.host, 'UpdateSshHost')
      if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) === hostGen)
        mergeHostReply(gatewayWorkerId, host, snapshotRevision, before)
      return host
    }
    finally {
      if (linkedTestGrantId)
        await cancelDesktopAuthGrantBestEffort(linkedTestGrantId, true)
    }
  }

  const trustHostKey = params.trustHostKey ?? false
  const expectedHostKeyFingerprint = params.expectedHostKeyFingerprint ?? ''
  const suppliedKey = normalizeKeyLease(params.registrationKey)
  const currentHost = params.host ?? sshHostsStore.hostById(gatewayWorkerId, id)
  const shouldAutoMint = !suppliedKey && (
    !currentHost?.workerId
    || sshConnectionFieldsChanged(currentHost.config, params.config)
    || (params.knownHubWorkerIds !== undefined && !params.knownHubWorkerIds.has(currentHost.workerId))
    || currentHost.status?.errorCode === SshErrorCode.REGISTRATION_REQUIRED
  )

  return await dispatchTrackedHostConnect({
    op: 'UpdateSshHost',
    gatewayWorkerId,
    id,
    isLocalGateway: params.isLocalGateway,
    suppliedKey,
    shouldAutoMint,
    authConfig: params.config,
    linkedTestGrantId,
    trustHostKey,
    expectedHostKeyFingerprint,
    resetStaleRegistration: false,
    disconnectErrorMessage: 'Gateway Worker disconnected before SSH host was updated.',
    sendRpc: (options, callOpts) =>
      workerSshHost.updateSshHost(
        gatewayWorkerId,
        {
          id,
          config: toSshHostConfig(params.config),
          connectNow: true,
          options,
        },
        callOpts,
      ),
  })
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

function mergeHostReply(
  gatewayWorkerId: string,
  host: SshHost,
  snapshotRevision: symbol | undefined,
  before?: SshHost,
): void {
  const current = sshHostsStore.hostById(gatewayWorkerId, host.id)
  if (!current) {
    sshHostsStore.upsertHost(gatewayWorkerId, host)
    return
  }
  if (current.status?.runtimeId && current.status.runtimeId !== host.status?.runtimeId)
    return
  if ((current.status?.generation ?? 0n) > (host.status?.generation ?? 0n))
    return

  // A connect can return edits from another client before the private
  // stream delivers them. For equal timestamps prefer an intervening edit.
  const configChanged = current.config !== before?.config
    && (!current.config || !before?.config || !equals(SshHostConfigSchema, current.config, before.config))
  const keepSavedConfig = current.updatedAtMs > host.updatedAtMs
    || (current.updatedAtMs === host.updatedAtMs && configChanged)
  const keepLiveStatus = current.status && current.status.generation === host.status?.generation
    && (host.status.state === SshHostState.CONNECTING || sshHostsStore.snapshotRevision(gatewayWorkerId) !== snapshotRevision)
  sshHostsStore.upsertHost(gatewayWorkerId, {
    ...host,
    ...(keepSavedConfig
      ? { config: current.config, updatedAtMs: current.updatedAtMs }
      : {}),
    ...(keepLiveStatus
      ? { status: current.status, workerId: current.workerId, lastConnectedAtMs: current.lastConnectedAtMs }
      : {}),
  })
}

type ResetPermission
  = | { registrationRecovery?: 'automatic' | 'confirm', linkedTestGrantId?: string }
    | {
      registrationRecovery: 'confirmed'
      validateResetTarget: () => boolean
      host: SshHost
      forceReconnect: true
      resetStaleRegistration: true
      registrationKey?: never
      trustHostKey?: never
      expectedHostKeyFingerprint?: never
      linkedTestGrantId?: never
    }

export type ConnectSshHostParams = ResetPermission & {
  forceReconnect?: boolean
  onAttempt?: (attemptId: number) => void
  gatewayWorkerId: string
  id: string
  host?: SshHost
  knownHubWorkerIds?: ReadonlySet<string>
  trustHostKey?: boolean
  expectedHostKeyFingerprint?: string
  registrationKey?: string | RegistrationKeyLease
  forceMintKey?: boolean
  resetStaleRegistration?: boolean
  isLocalGateway: boolean
}

function assertSshRelayAvailable(): void {
  const refusal = channelManager.fatalCloseInfo()
  if (refusal)
    throw fatalCloseError(refusal)
}

async function retryConnectSshHost(req: InternalConnectRetryRequest): Promise<SshHost> {
  const { gatewayWorkerId, id, expectedAttemptId } = req
  const forceMintKey = req.forceMintKey ?? false
  const resetStaleRegistration = req.resetStaleRegistration ?? false
  const suppliedKey = normalizeKeyLease(req.registrationKey)

  assertSshRelayAvailable()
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
      assertSshRelayAvailable()
      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: req.isLocalGateway,
        gatewayWorkerId,
        hostId: id,
        target: currentHost?.config?.target,
        user: currentHost?.config?.user,
        port: currentHost?.config?.port,
        action: SSH_SIGN_IN_ACTION_CONNECT,
      })
      assertSshRelayAvailable()
      if (!sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, expectedAttemptId))
        throw new Error('SSH connect retry was canceled or superseded.')
      const snapshotRevision = sshHostsStore.snapshotRevision(gatewayWorkerId)
      const before = sshHostsStore.hostById(gatewayWorkerId, id)
      // Always use waitBootstrapped: false so slow remote uploads/downloads report
      // live status through WatchWorkerPrivateEvents instead of hitting RPC timeouts.
      const resp = await workerSshHost.connectSshHost(
        gatewayWorkerId,
        {
          id,
          options: create(SshConnectOptionsSchema, {
            trustHostKey: false,
            waitBootstrapped: false,
            expectedHostKeyFingerprint: '',
            registrationKey: keyLease?.registrationKey ?? '',
            resetStaleRegistration,
            requireResetConfirmation: (req.registrationRecovery ?? 'automatic') !== 'automatic',
            desktopAuthGrantId,
          }),
        },
        undefined,
      )
      const host = requireHost(resp.host, 'ConnectSshHost')
      if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) === hostGen)
        mergeHostReply(gatewayWorkerId, host, snapshotRevision, before)
      handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, id))
      return host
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

function conflictsWithActivePolicy(gateway: string, id: string, policy: RegistrationRecovery): boolean {
  const active = sshKeyLifecycle.activeAttemptOf(gateway, id)
  return !!active && active.registrationRecovery !== policy
}

async function refuseMixedPolicy(grant: string | undefined): Promise<never> {
  if (grant)
    await cancelDesktopAuthGrantBestEffort(grant, true)
  throw new Error('Another SSH connection is in progress with different registration permissions.')
}

async function dispatchTrackedHostConnect(params: {
  registrationRecovery?: RegistrationRecovery
  forceReconnect?: boolean
  validateResetTarget?: () => boolean
  onAttempt?: ConnectSshHostParams['onAttempt']
  op: 'ConnectSshHost' | 'UpdateSshHost'
  gatewayWorkerId: string
  id: string
  isLocalGateway: boolean
  suppliedKey: RegistrationKeyLease | undefined
  shouldAutoMint: boolean
  authConfig: { target?: string | undefined, user?: string | undefined, port?: number | undefined } | undefined
  linkedTestGrantId: string | undefined
  trustHostKey: boolean
  expectedHostKeyFingerprint: string
  resetStaleRegistration: boolean
  disconnectErrorMessage: string
  sendRpc: (
    options: SshConnectOptions,
    callOpts: { timeoutMs?: number, assertBeforeSend?: () => void } | undefined,
  ) => Promise<{ host?: SshHost | undefined }>
}): Promise<SshHost> {
  const { gatewayWorkerId, id } = params
  const gwGen = sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId)
  const hostGen = sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id)

  const registrationRecovery = params.registrationRecovery ?? 'automatic'
  if (!params.forceReconnect && conflictsWithActivePolicy(gatewayWorkerId, id, registrationRecovery))
    return refuseMixedPolicy(params.linkedTestGrantId)

  // Claim the dispatching slot synchronously before awaiting key minting so
  // concurrent non-superseding callers coalesce onto one key and one RPC.
  const handle = sshKeyLifecycle.trackAttempt(
    gatewayWorkerId,
    id,
    params.suppliedKey,
    retryConnectSshHost,
    { isLocalGateway: params.isLocalGateway, onAttempt: params.onAttempt, registrationRecovery },
  )
  function assertDispatchEligible(): void {
    assertSshRelayAvailable()
    if (sshKeyLifecycle.gatewayGenerationOf(gatewayWorkerId) !== gwGen)
      throw new Error(params.disconnectErrorMessage)
    if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) !== hostGen
      || !sshKeyLifecycle.isAttemptActive(gatewayWorkerId, id, handle.attemptId)) {
      throw new Error('SSH connect attempt was canceled or superseded.')
    }
    if (registrationRecovery === 'confirmed' && !params.validateResetTarget?.())
      throw new Error('The SSH connection changed. Reconnect and review the current host.')
  }

  const rpcPromise = (async (): Promise<SshHost> => {
    let keyLease = params.suppliedKey
    let unattachedMintedKey: string | undefined
    let submittedResetKey: string | undefined
    let desktopAuthGrantId = ''
    try {
      assertDispatchEligible()
      if (params.shouldAutoMint) {
        keyLease = await mintRegistrationKey()
        unattachedMintedKey = keyLease.registrationKey
        assertDispatchEligible()
        if (!handle.attachKeyLease(keyLease))
          throw new Error('SSH connect attempt was canceled or superseded.')
        unattachedMintedKey = undefined
      }

      desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
        isLocalGateway: params.isLocalGateway,
        gatewayWorkerId,
        hostId: id,
        target: params.authConfig?.target,
        user: params.authConfig?.user,
        port: params.authConfig?.port,
        action: params.linkedTestGrantId
          ? SSH_SIGN_IN_ACTION_ADOPT_TEST
          : SSH_SIGN_IN_ACTION_CONNECT,
        linkedTestGrantId: params.linkedTestGrantId,
      })
      assertDispatchEligible()

      // Always use waitBootstrapped: false so slow remote uploads/downloads report
      // live status through WatchWorkerPrivateEvents instead of hitting RPC timeouts.
      const options = create(SshConnectOptionsSchema, {
        trustHostKey: params.trustHostKey,
        waitBootstrapped: false,
        expectedHostKeyFingerprint: params.expectedHostKeyFingerprint,
        registrationKey: keyLease?.registrationKey ?? '',
        resetStaleRegistration: params.resetStaleRegistration,
        requireResetConfirmation: registrationRecovery !== 'automatic',
        desktopAuthGrantId,
      })
      let callOpts
      if (registrationRecovery === 'confirmed') {
        callOpts = {
          assertBeforeSend() {
            assertDispatchEligible()
            handle.markResetSubmitted()
            submittedResetKey = options.registrationKey
          },
        }
      }
      else if (params.trustHostKey) {
        callOpts = { timeoutMs: SSH_TEST_TIMEOUT_MS }
      }
      const snapshotRevision = sshHostsStore.snapshotRevision(gatewayWorkerId)
      const before = sshHostsStore.hostById(gatewayWorkerId, id)
      const resp = await params.sendRpc(options, callOpts)
      const host = requireHost(resp.host, params.op)
      if (sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) === hostGen && handle.acceptsReply(host))
        mergeHostReply(gatewayWorkerId, host, snapshotRevision, before)
      handle.commit(host, sshHostsStore.hostById(gatewayWorkerId, id))
      return host
    }
    catch (err) {
      if (unattachedMintedKey)
        await revokeRegistrationKeyBestEffort(unattachedMintedKey)
      handle.rollback(sshKeyLifecycle.hostGenerationOf(gatewayWorkerId, id) === hostGen
        ? sshHostsStore.hostById(gatewayWorkerId, id)
        : undefined)
      // These encrypted Worker refusals precede supervisor admission. A
      // transport failure cannot establish that the reset never started.
      if (submittedResetKey && err instanceof ChannelError && err.source === 'rpc'
        && [
          Code.FailedPrecondition,
          Code.InvalidArgument,
          Code.NotFound,
          Code.PermissionDenied,
        ].includes(err.code)) {
        await revokeRegistrationKeyBestEffort(submittedResetKey)
      }
      throw err
    }
    finally {
      await cleanupDesktopAuthGrant(desktopAuthGrantId, params.linkedTestGrantId)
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
  const linkedTestGrantId = params.registrationRecovery === 'confirmed'
    ? undefined
    : params.linkedTestGrantId?.trim() || undefined

  const registrationRecovery = params.registrationRecovery ?? 'automatic'
  if (!params.forceReconnect && conflictsWithActivePolicy(gatewayWorkerId, id, registrationRecovery))
    return refuseMixedPolicy(linkedTestGrantId)
  if (params.registrationRecovery === 'confirmed' && (!params.validateResetTarget()
    || !params.host.config || !params.host.workerId.trim() || !params.host.status?.runtimeId
    || params.host.status.generation <= 0n || params.host.status.state !== SshHostState.CONNECTED)) {
    throw new Error('The SSH connection changed. Reconnect and review the current host.')
  }

  if (!params.forceReconnect && !suppliedKey && !forceMintKey && !resetStaleRegistration && !trustHostKey && !linkedTestGrantId) {
    const active = sshKeyLifecycle.activeAttemptOf(gatewayWorkerId, id)
    if (active) {
      if (active.phase === 'dispatching' && active.dispatchPromise) {
        params.onAttempt?.(active.attemptId)
        return await active.dispatchPromise
      }
      const current = sshHostsStore.hostById(gatewayWorkerId, id) ?? active.lastHost
      if (current) {
        params.onAttempt?.(active.attemptId)
        return current
      }
    }
  }

  const currentHost = params.host ?? sshHostsStore.hostById(gatewayWorkerId, id)
  const shouldAutoMint = !suppliedKey && (
    forceMintKey
    || resetStaleRegistration
    || !currentHost?.workerId
    || (params.knownHubWorkerIds !== undefined && !params.knownHubWorkerIds.has(currentHost.workerId))
    || currentHost?.status?.errorCode === SshErrorCode.REGISTRATION_REQUIRED
  )

  return await dispatchTrackedHostConnect({
    op: 'ConnectSshHost',
    onAttempt: params.onAttempt,
    registrationRecovery,
    forceReconnect: params.forceReconnect ?? false,
    ...(params.registrationRecovery === 'confirmed'
      ? { validateResetTarget: params.validateResetTarget }
      : {}),
    gatewayWorkerId,
    id,
    isLocalGateway: params.isLocalGateway,
    suppliedKey,
    shouldAutoMint,
    authConfig: currentHost?.config,
    linkedTestGrantId,
    trustHostKey,
    expectedHostKeyFingerprint,
    resetStaleRegistration,
    disconnectErrorMessage: 'Gateway Worker disconnected before SSH host connected.',
    sendRpc: (options, callOpts) =>
      workerSshHost.connectSshHost(
        gatewayWorkerId,
        {
          id,
          options,
          ...(params.forceReconnect
            ? { forceReconnect: true }
            : {}),
          ...(params.registrationRecovery === 'confirmed'
            ? {
                expectedResetTarget: {
                  config: params.host.config!,
                  workerId: params.host.workerId,
                  generation: params.host.status!.generation,
                  runtimeId: params.host.status!.runtimeId,
                },
              }
            : {}),
        },
        params.forceReconnect
          ? { ...callOpts, retryUnavailable: false }
          : callOpts,
      ),
  })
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
  isLocalGateway: boolean
}): Promise<TestSshHostResult> {
  const desktopAuthGrantId = await mintDesktopAuthGrantIfEligible({
    isLocalGateway: params.isLocalGateway,
    gatewayWorkerId: params.gatewayWorkerId,
    hostId: '',
    target: params.config.target,
    user: params.config.user,
    port: params.config.port,
    action: SSH_SIGN_IN_ACTION_TEST,
  })

  try {
    const resp = await workerSshHost.testSshHost(
      params.gatewayWorkerId,
      {
        config: toSshHostConfig(params.config),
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
    await cancelDesktopAuthGrantBestEffort(desktopAuthGrantId, true)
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
