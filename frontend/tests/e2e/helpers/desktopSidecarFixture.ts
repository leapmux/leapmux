import type { Page } from '@playwright/test'
import type { ChildProcess } from 'node:child_process'
import type {
  BeginSshSignInRequest,
  BeginSshSignInResult,
  RespondSshAuthPromptRequest,
  SshAgentSource as SshAgentSourceToken,
  SshAuthDiagnostics as SshAuthDiagnosticsPayload,
  SshAuthPromptClosedEvent as SshAuthPromptClosedPayload,
  SshAuthPromptCloseReason as SshAuthPromptCloseReasonToken,
  SshAuthPromptKind as SshAuthPromptKindToken,
  SshAuthPromptEvent as SshAuthPromptPayload,
  SshAuthSettings as SshAuthSettingsPayload,
  SshAuthSettingsState,
  SshCredentialPersistence as SshCredentialPersistenceToken,
  SshKeyIdleTimeout as SshKeyIdleTimeoutToken,
  SshKeyMaxLifetime as SshKeyMaxLifetimeToken,
  SshSignInAction as SshSignInActionToken,
} from '../../../src/api/platformBridge'
import type {
  Event as DesktopEvent,
  Request as DesktopRequest,
  Response as DesktopResponse,
  SshAuthDiagnostics as ProtoSshAuthDiagnostics,
  SshAuthPromptEvent as ProtoSshAuthPromptEvent,
  SshAuthSettings as ProtoSshAuthSettings,
  LocalWorkerStatus as ProtoWorkerStatus,
} from '../../../src/generated/proto/leapmux/desktop/v1/frame_pb'
import type { DesktopRelayDelivery, DesktopRelayItem } from './desktopProxyMock'
import type { SshTestDaemonHandle, SshTestDaemonOptions } from './sshFixture'
import { Buffer } from 'node:buffer'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import {
  SSH_AGENT_SOURCE_LOGIN_SHELL,
  SSH_AGENT_SOURCE_NONE,
  SSH_AGENT_SOURCE_OS_DEFAULT,
  SSH_AGENT_SOURCE_PROCESS_ENV,
  SSH_AGENT_SOURCE_SSH_CONFIG,
  SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED,
  SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED,
  SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED,
  SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED,
  SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
  SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
  SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
  SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
  SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
  SSH_CREDENTIAL_PERSISTENCE_ONCE,
  SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
  SSH_CREDENTIAL_PERSISTENCE_SESSION,
  SSH_KEY_IDLE_TIMEOUT_1H,
  SSH_KEY_IDLE_TIMEOUT_4H,
  SSH_KEY_IDLE_TIMEOUT_15M,
  SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT,
  SSH_KEY_MAX_LIFETIME_4H,
  SSH_KEY_MAX_LIFETIME_8H,
  SSH_KEY_MAX_LIFETIME_12H,
  SSH_KEY_MAX_LIFETIME_UNTIL_QUIT,
  SSH_SIGN_IN_ACTION_ADOPT_TEST,
  SSH_SIGN_IN_ACTION_CONNECT,
  SSH_SIGN_IN_ACTION_TEST,
  TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED,
  TAURI_EVENT_SSH_AUTH_PROMPT,
  TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED,
  TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
  TAURI_IPC_HEADER_HEADERS,
  TAURI_IPC_HEADER_METHOD,
  TAURI_IPC_HEADER_PATH,
  TAURI_IPC_HEADER_RELAY_ID,
  TAURI_IPC_HEADER_REQUEST_ID,
} from '../../../src/generated/contracts/desktop'
import {
  BeginSshSignInRequestSchema,
  CancelRequestSchema,
  CancelSshSignInRequestSchema,
  CloseChannelRelayRequestSchema,
  CloseMediaRelayRequestSchema,
  CloseUserEventsRelayRequestSchema,
  ConnectDistributedRequestSchema,
  ConnectSoloRequestSchema,
  ForgetSshHostCredentialsRequestSchema,
  FrameSchema,
  GetLocalWorkerStatusRequestSchema,
  GetSshAuthSettingsRequestSchema,
  LocalWorkerState,
  LockSshCredentialsRequestSchema,
  OpenChannelRelayRequestSchema,
  OpenMediaRelayRequestSchema,
  OpenUserEventsRelayRequestSchema,
  ProxyHttpRequestSchema,
  ProxyHttpResponseSchema,
  ReconcileLocalWorkerRequestSchema,
  RequestSchema,
  ResetLocalWorkerRequestSchema,
  RespondSshAuthPromptRequestSchema,
  SendChannelMessageRequestSchema,
  SendMediaMessageRequestSchema,
  SetLocalWorkerEnabledRequestSchema,
  SetLocalWorkerRefuseCallsRequestSchema,
  ShutdownRequestSchema,
  SshAgentSource,
  SshAuthPromptCloseReason,
  SshAuthPromptKind,
  SshAuthSettingsSchema,
  SshCredentialPersistence,
  SshKeyIdleTimeout,
  SshKeyMaxLifetime,
  SshSignInAction,
  UpdateSshAuthSettingsRequestSchema,
  WakeLocalWorkerReconnectRequestSchema,
} from '../../../src/generated/proto/leapmux/desktop/v1/frame_pb'
import { isObject, pickObject } from '../../../src/lib/jsonPick'
import { solveCaptchaViaAPI } from './altcha'
import { TEST_ADMIN_PASSWORD, TEST_ADMIN_USERNAME } from './api'
import { cleanupOnFailure, finishCleanup, finishCleanupInOrder } from './cleanup'
import { encodeDesktopRelayRead, encodeDesktopRelayReadBatch, installDesktopBridgeMock } from './desktopProxyMock'
import { xdgBaseDirectories } from './mockAgentEnvironment'
import { stopProcess } from './process'
import { spawnTestProcess } from './processRegistry'
import { getGlobalState, hubSpawnEnv } from './server'
import { startSshTestDaemon } from './sshFixture'

const HELPERS_DIR = dirname(fileURLToPath(import.meta.url))
const REPO_ROOT = resolve(HELPERS_DIR, '..', '..', '..', '..')
const DESKTOP_SIDECAR_NAME = process.platform === 'win32'
  ? 'leapmux-desktop-e2e.exe'
  : 'leapmux-desktop-e2e'

/**
 * Returns true when `versionText` (from `ssh -V`) reports OpenSSH 8.5 or newer.
 * OpenSSH 8.4 added `SSH_ASKPASS_REQUIRE=force`, and OpenSSH 8.5 added the
 * client-enforced `(<user>@<host>) ` prefix required for origin-verified prompt
 * classification.
 */
export function parseOpenSshInteractiveSupport(versionText: string): boolean {
  const match = /OpenSSH_(?:for_Windows_)?(\d+)\.(\d+)/.exec(versionText)
  if (!match)
    return false
  const major = Number(match[1])
  const minor = Number(match[2])
  return major > 8 || (major === 8 && minor >= 5)
}

/**
 * Returns true when the host machine's `ssh` binary reports OpenSSH 8.5 or newer.
 * OpenSSH 8.4 added `SSH_ASKPASS_REQUIRE=force`, and OpenSSH 8.5 added the
 * client-enforced `(<user>@<host>) ` prefix required for origin-verified prompt
 * classification.
 */
export function systemOpenSshSupportsInteractiveAuth(): boolean {
  const res = spawnSync('ssh', ['-V'], { encoding: 'utf8' })
  if (res.error)
    return false
  return parseOpenSshInteractiveSupport(`${res.stderr ?? ''}\n${res.stdout ?? ''}`)
}

/**
 * Creates the isolated home directory of the sidecar, short enough for its local Hub socket within macOS's 103-byte
 * sockaddr_un.sun_path limit. On Unix the directory sits in /tmp, as the run root of the suite does (runRootParent in
 * frontend/scripts/run-e2e.ts), because macOS puts $TMPDIR in a /var/folders path that alone takes about half of the
 * limit.
 */
export function createShortWorkDir(): string {
  return mkdtempSync(process.platform === 'win32'
    ? join(tmpdir(), 'lm-')
    : '/tmp/lm-')
}

/**
 * Build the sidecar with the version and the commit of `workerBinary`, the binary that a remote host runs. The app
 * shows a version mismatch, and not a connected Worker, when the two differ.
 */
function buildDesktopSidecarBinary(workDir: string, workerBinary: string): string {
  const outPath = join(workDir, DESKTOP_SIDECAR_NAME)
  // An empty home and no LeapMux variables, so that the command states the binary itself and asks no instance.
  const report: unknown = JSON.parse(execFileSync(workerBinary, ['version', '--json'], {
    encoding: 'utf8',
    env: { HOME: workDir, USERPROFILE: workDir },
  }))
  const build = isObject(report)
    ? pickObject(pickObject(report, 'data'), 'cli')
    : null
  if (typeof build?.version !== 'string')
    throw new TypeError('The test binary states no version.')
  const versionPackage = 'github.com/leapmux/leapmux/util/version'
  const commit = typeof build.commit === 'string'
    ? build.commit
    : ''
  execFileSync('go', [
    'build',
    '-ldflags',
    `-X ${versionPackage}.Value=${build.version} -X ${versionPackage}.CommitHash=${commit}`,
    '-o',
    outPath,
    '.',
  ], {
    cwd: join(REPO_ROOT, 'desktop', 'go'),
    stdio: 'pipe',
  })
  return outPath
}

function encodeVarint(len: number): Uint8Array {
  const out: number[] = []
  let value = len >>> 0
  while (value >= 0x80) {
    out.push((value & 0x7F) | 0x80)
    value >>>= 7
  }
  out.push(value)
  return Uint8Array.from(out)
}

function decodeVarint(buf: Buffer): { length: number, headerBytes: number } | null {
  let result = 0
  let shift = 0
  for (let i = 0; i < buf.length && i < 5; i++) {
    const byte = buf[i]!
    result |= (byte & 0x7F) << shift
    if ((byte & 0x80) === 0)
      return { length: result >>> 0, headerBytes: i + 1 }
    shift += 7
  }
  if (buf.length >= 5)
    throw new Error('invalid varint length prefix in desktop sidecar frame stream')
  return null
}

function actionToProto(action: SshSignInActionToken): SshSignInAction {
  switch (action) {
    case SSH_SIGN_IN_ACTION_CONNECT: return SshSignInAction.CONNECT
    case SSH_SIGN_IN_ACTION_TEST: return SshSignInAction.TEST
    case SSH_SIGN_IN_ACTION_ADOPT_TEST: return SshSignInAction.ADOPT_TEST
  }
}

function persistenceToProto(persistence?: SshCredentialPersistenceToken): SshCredentialPersistence {
  switch (persistence) {
    case SSH_CREDENTIAL_PERSISTENCE_ONCE: return SshCredentialPersistence.ONCE
    case SSH_CREDENTIAL_PERSISTENCE_SESSION: return SshCredentialPersistence.SESSION
    case SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING: return SshCredentialPersistence.OS_KEYRING
    default: return SshCredentialPersistence.UNSPECIFIED
  }
}

function persistenceFromProto(value: SshCredentialPersistence): SshCredentialPersistenceToken {
  switch (value) {
    case SshCredentialPersistence.SESSION: return SSH_CREDENTIAL_PERSISTENCE_SESSION
    case SshCredentialPersistence.OS_KEYRING: return SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING
    default: return SSH_CREDENTIAL_PERSISTENCE_ONCE
  }
}

function promptKindFromProto(value: SshAuthPromptKind): SshAuthPromptKindToken {
  switch (value) {
    case SshAuthPromptKind.KEY_PASSPHRASE: return SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE
    case SshAuthPromptKind.SERVER_PASSWORD: return SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD
    case SshAuthPromptKind.KEYBOARD_INTERACTIVE: return SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE
    case SshAuthPromptKind.SECURITY_KEY_TOUCH: return SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH
    case SshAuthPromptKind.HARDWARE_PIN: return SSH_AUTH_PROMPT_KIND_HARDWARE_PIN
    default: return SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD
  }
}

function promptCloseReasonFromProto(value: SshAuthPromptCloseReason): SshAuthPromptCloseReasonToken {
  switch (value) {
    case SshAuthPromptCloseReason.EXPIRED: return SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED
    case SshAuthPromptCloseReason.COMPLETED: return SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED
    case SshAuthPromptCloseReason.SUPERSEDED: return SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED
    default: return SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED
  }
}

function idleTimeoutToProto(value: SshKeyIdleTimeoutToken): SshKeyIdleTimeout {
  switch (value) {
    case SSH_KEY_IDLE_TIMEOUT_15M: return SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_15M
    case SSH_KEY_IDLE_TIMEOUT_1H: return SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_1H
    case SSH_KEY_IDLE_TIMEOUT_4H: return SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_4H
    case SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT: return SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT
  }
}

function idleTimeoutFromProto(value: SshKeyIdleTimeout): SshKeyIdleTimeoutToken {
  switch (value) {
    case SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_15M: return SSH_KEY_IDLE_TIMEOUT_15M
    case SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_1H: return SSH_KEY_IDLE_TIMEOUT_1H
    case SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT: return SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT
    default: return SSH_KEY_IDLE_TIMEOUT_4H
  }
}

function maxLifetimeToProto(value: SshKeyMaxLifetimeToken): SshKeyMaxLifetime {
  switch (value) {
    case SSH_KEY_MAX_LIFETIME_4H: return SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_4H
    case SSH_KEY_MAX_LIFETIME_8H: return SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_8H
    case SSH_KEY_MAX_LIFETIME_12H: return SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_12H
    case SSH_KEY_MAX_LIFETIME_UNTIL_QUIT: return SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_UNTIL_QUIT
  }
}

function maxLifetimeFromProto(value: SshKeyMaxLifetime): SshKeyMaxLifetimeToken {
  switch (value) {
    case SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_4H: return SSH_KEY_MAX_LIFETIME_4H
    case SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_8H: return SSH_KEY_MAX_LIFETIME_8H
    case SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_UNTIL_QUIT: return SSH_KEY_MAX_LIFETIME_UNTIL_QUIT
    default: return SSH_KEY_MAX_LIFETIME_12H
  }
}

function agentSourceFromProto(value: SshAgentSource): SshAgentSourceToken {
  switch (value) {
    case SshAgentSource.SSH_CONFIG: return SSH_AGENT_SOURCE_SSH_CONFIG
    case SshAgentSource.LOGIN_SHELL: return SSH_AGENT_SOURCE_LOGIN_SHELL
    case SshAgentSource.PROCESS_ENV: return SSH_AGENT_SOURCE_PROCESS_ENV
    case SshAgentSource.OS_DEFAULT: return SSH_AGENT_SOURCE_OS_DEFAULT
    default: return SSH_AGENT_SOURCE_NONE
  }
}

function settingsFromProto(pb: ProtoSshAuthSettings | undefined): SshAuthSettingsPayload {
  return {
    interactiveAuthEnabled: pb?.interactiveAuthEnabled ?? true,
    idleTimeout: idleTimeoutFromProto(pb?.idleTimeout ?? SshKeyIdleTimeout.SSH_KEY_IDLE_TIMEOUT_4H),
    maxLifetime: maxLifetimeFromProto(pb?.maxLifetime ?? SshKeyMaxLifetime.SSH_KEY_MAX_LIFETIME_12H),
    lockOnSleepOrScreenLock: pb?.lockOnSleepOrScreenLock ?? false,
  }
}

function diagnosticsFromProto(pb: ProtoSshAuthDiagnostics | undefined): SshAuthDiagnosticsPayload {
  return {
    sshAvailable: pb?.sshAvailable ?? false,
    sshVersion: pb?.sshVersion ?? '',
    interactiveSupported: pb?.interactiveSupported ?? false,
    agentSource: agentSourceFromProto(pb?.agentSource ?? SshAgentSource.NONE),
    agentDetail: pb?.agentDetail ?? '',
    keyringAvailable: pb?.keyringAvailable ?? false,
    keyringLabel: pb?.keyringLabel ?? '',
    keyringUnavailableReason: pb?.keyringUnavailableReason ?? '',
    unlockedKeyCount: pb?.unlockedKeyCount ?? 0,
    sessionPasswordCount: pb?.sessionPasswordCount ?? 0,
  }
}

function promptEventFromProto(pb: ProtoSshAuthPromptEvent): SshAuthPromptPayload {
  return {
    promptId: pb.promptId,
    grantId: pb.grantId,
    hostLabel: pb.hostLabel,
    hopLabel: pb.hopLabel,
    kind: promptKindFromProto(pb.kind),
    promptText: pb.promptText,
    remoteNotice: pb.remoteNotice,
    keyPath: pb.keyPath,
    keyFingerprint: pb.keyFingerprint,
    defaultPersistence: persistenceFromProto(pb.defaultPersistence),
    allowSessionPersistence: pb.allowSessionPersistence,
    allowKeyringPersistence: pb.allowKeyringPersistence,
    keyringLabel: pb.keyringLabel,
    inlineError: pb.inlineError,
  }
}

interface RelayQueue {
  nextCursor: bigint
  deliveries: DesktopRelayDelivery[]
  waiters: Set<() => void>
  closed: boolean
}

function makeRelayQueue(): RelayQueue {
  return {
    nextCursor: 1n,
    deliveries: [],
    waiters: new Set(),
    closed: false,
  }
}

function pushRelayQueue(queue: RelayQueue, item: DesktopRelayItem): void {
  queue.deliveries.push({ cursor: queue.nextCursor++, item })
  for (const wake of queue.waiters)
    wake()
  queue.waiters.clear()
}

function closeRelayQueue(queue: RelayQueue | undefined): void {
  if (!queue)
    return
  queue.closed = true
  for (const wake of queue.waiters)
    wake()
  queue.waiters.clear()
}

function pushRelayData(relays: Map<bigint, RelayQueue>, relayId: bigint, data: Uint8Array): void {
  const queue = relays.get(relayId)
  if (queue)
    pushRelayQueue(queue, { data })
}

function pushRelayClose(
  relays: Map<bigint, RelayQueue>,
  relayId: bigint,
  close: { code: number, reason: string, wasClean: boolean },
): void {
  const queue = relays.get(relayId)
  if (queue) {
    pushRelayQueue(queue, {
      close: {
        code: close.code,
        reason: close.reason,
        wasClean: close.wasClean,
      },
    })
  }
}

function replaceRelay(relays: Map<bigint, RelayQueue>, relayId: bigint): void {
  for (const [id, existing] of relays.entries()) {
    if (id !== relayId) {
      closeRelayQueue(existing)
      relays.delete(id)
    }
  }
  relays.set(relayId, makeRelayQueue())
}

function deleteRelay(relays: Map<bigint, RelayQueue>, relayId: bigint): void {
  closeRelayQueue(relays.get(relayId))
  relays.delete(relayId)
}

function clearRelayMap(relays: Map<bigint, RelayQueue>): void {
  for (const queue of relays.values())
    closeRelayQueue(queue)
  relays.clear()
}

function nativeEpoch(epoch: number) {
  if (!Number.isSafeInteger(epoch) || epoch < 1)
    throw new Error('Invalid local Worker epoch')
  return BigInt(epoch)
}

export function localWorkerStatusFromProto(status: ProtoWorkerStatus | undefined) {
  if (!status || !LocalWorkerState[status.state] || status.state === LocalWorkerState.UNSPECIFIED)
    throw new Error('Invalid local Worker status')
  const resetEpoch = Number(status.resetEpoch)
  nativeEpoch(resetEpoch)
  return {
    workerId: status.workerId,
    instanceId: status.instanceId,
    resetEpoch,
    refuseWorkerCalls: status.refuseWorkerCalls,
    enabled: status.enabled,
    state: LocalWorkerState[status.state]!.toLowerCase(),
    errorMessage: status.errorMessage,
  }
}

export function localWorkerMutation(args: {
  expectedUserId: string
  enabled: boolean
  resetEpoch: number
  stopReview?: { workerId: string, instanceId: string, reviewId: string }
}) {
  const guard = args.stopReview
  if (guard && (args.enabled || !guard.workerId?.trim() || !guard.instanceId?.trim() || !guard.reviewId?.trim()))
    throw new Error('Invalid local Worker review')
  return create(SetLocalWorkerEnabledRequestSchema, {
    ...args,
    resetEpoch: nativeEpoch(args.resetEpoch),
  })
}

export interface DesktopSidecarFixtureOptions {
  distributedHubUrl?: string
  /** Options forwarded to `startSshTestDaemon` (minus workDir/binaryPath/trackDir). */
  ssh?: Omit<SshTestDaemonOptions, 'workDir' | 'binaryPath' | 'trackDir'>
  /** Optional explicit `SSH_AUTH_SOCK` injected into the sidecar environment (omitted by default). */
  sshAuthSock?: string
  /** Optional extra environment variables passed to the spawned `desktop/go` sidecar. */
  extraEnv?: Record<string, string>
}

export interface DesktopSidecarFixtureHandle {
  /** Short isolated temp directory used as HOME and USERPROFILE for the sidecar. */
  workDir: string
  /** Primary SSH alias configured in the disposable ssh_config. */
  alias: string
  /** Secondary SSH alias configured in the disposable ssh_config. */
  secondaryAlias: string
  /** Backing in-process OpenSSH test daemon (`sshtestd`). */
  sshtestd: SshTestDaemonHandle
  /** HTTP URL of the suite's static frontend server (used by `page.goto` to load the SPA). */
  frontendUrl: string
  /** Number of times the page invoked `open_ssh_config`. */
  openSshConfigCalls: () => number
  reviewedStops: () => number
  /** Install the Tauri bridge and connect this Playwright page to the real `desktop/go` sidecar. */
  attachPage: (page: Page) => Promise<void>
  /** Wipe all in-memory unlocked SSH credentials in the running sidecar without touching OS keyring. */
  lockSshCredentials: () => Promise<SshAuthDiagnosticsPayload>
  /** Fetch current SSH auth settings and diagnostics directly from the sidecar. */
  getSshAuthSettings: (refreshDiagnostics?: boolean) => Promise<SshAuthSettingsState>
  /** Shut down the real `desktop/go` sidecar, stop `sshtestd` and detached remote Workers, and remove `workDir`. */
  stop: () => Promise<void>
}

/**
 * Starts a real `desktop/go` sidecar in Solo or Distributed mode over stdio (speaking
 * varint-length-delimited `desktop.v1.Frame` protobuf messages) paired with an
 * in-process `sshtestd` OpenSSH fixture, isolated `HOME`/`USERPROFILE`, and
 * stripped `SSH_AUTH_SOCK`.
 */
export async function startDesktopSidecarFixture(
  options: DesktopSidecarFixtureOptions = {},
): Promise<DesktopSidecarFixtureHandle> {
  const globalState = getGlobalState()
  const workDir = createShortWorkDir()
  const aliases = options.ssh?.aliases ?? ['gpu-box', 'staging-box']
  const alias = aliases[0] ?? 'gpu-box'
  const secondaryAlias = aliases[1] ?? 'staging-box'

  let sshtestd: SshTestDaemonHandle | undefined
  let sidecarProc: ChildProcess | undefined
  let stopping = false
  let stderrTail = ''
  let nextReqId = 1n
  let attachedPage: Page | undefined
  let openSshConfigCount = 0
  let stopCount = 0
  const distributed = options.distributedHubUrl
  let localStatus: ReturnType<typeof localWorkerStatusFromProto> | undefined
  let eventDispatchChain: Promise<void> = Promise.resolve()

  const pending = new Map<bigint, {
    resolve: (resp: DesktopResponse) => void
    reject: (err: Error) => void
  }>()
  const channelRelays = new Map<bigint, RelayQueue>()
  const mediaRelays = new Map<bigint, RelayQueue>()
  const userEventsRelays = new Map<bigint, RelayQueue>()

  function failAllPending(reason: Error): void {
    for (const waiter of pending.values())
      waiter.reject(reason)
    pending.clear()
    clearRelayMap(channelRelays)
    clearRelayMap(mediaRelays)
    clearRelayMap(userEventsRelays)
  }

  function sendRequest(method: DesktopRequest['method'], requestId = ''): Promise<DesktopResponse> {
    if (
      !sidecarProc?.stdin
      || sidecarProc.exitCode !== null
      || sidecarProc.stdin.destroyed
      || sidecarProc.stdin.writableEnded
      || (stopping && method.case !== 'shutdown')
    ) {
      return Promise.reject(new Error(`desktop sidecar is not running\nstderr:\n${stderrTail}`))
    }
    const id = nextReqId++
    const frame = create(FrameSchema, {
      message: {
        case: 'request',
        value: create(RequestSchema, { id, method, requestId }),
      },
    })
    const payload = toBinary(FrameSchema, frame)
    const lengthPrefix = encodeVarint(payload.byteLength)
    return new Promise<DesktopResponse>((resolveResp, rejectResp) => {
      pending.set(id, { resolve: resolveResp, reject: rejectResp })
      try {
        sidecarProc!.stdin!.write(Buffer.concat([lengthPrefix, payload]), (err) => {
          if (err) {
            const entry = pending.get(id)
            if (entry) {
              pending.delete(id)
              entry.reject(err)
            }
          }
        })
      }
      catch (err) {
        const entry = pending.get(id)
        if (entry) {
          pending.delete(id)
          entry.reject(err instanceof Error
            ? err
            : new Error(String(err)))
        }
      }
    })
  }

  function dispatchPageEvent(event: string, payload: unknown): void {
    const page = attachedPage
    if (!page || page.isClosed())
      return
    eventDispatchChain = eventDispatchChain
      .then(async () => {
        if (!page || page.isClosed())
          return
        await page.evaluate(({ ev, data }) => {
          const win = window as unknown as {
            __TAURI_INTERNALS__?: { emitEvent?: (name: string, payload: unknown) => void }
          }
          win.__TAURI_INTERNALS__?.emitEvent?.(ev, data)
        }, { ev: event, data: payload })
      })
      .catch(() => {
        // Ignore transient navigation/close races during teardown.
      })
  }

  function handleSidecarEvent(ev: DesktopEvent): void {
    const relayId = ev.relayId
    switch (ev.payload.case) {
      case 'localWorkerStatusChanged':
        localStatus = localWorkerStatusFromProto(ev.payload.value.status)
        dispatchPageEvent(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, localStatus)
        break
      case 'channelMessage':
        pushRelayData(channelRelays, relayId, ev.payload.value.data)
        break
      case 'channelClose':
        pushRelayClose(channelRelays, relayId, ev.payload.value)
        break
      case 'mediaMessage':
        pushRelayData(mediaRelays, relayId, ev.payload.value.data)
        break
      case 'mediaClose':
        pushRelayClose(mediaRelays, relayId, ev.payload.value)
        break
      case 'userEventsMessage':
        pushRelayData(userEventsRelays, relayId, ev.payload.value.data)
        break
      case 'userEventsClose':
        pushRelayClose(userEventsRelays, relayId, ev.payload.value)
        break
      case 'sshAuthPrompt':
        dispatchPageEvent(TAURI_EVENT_SSH_AUTH_PROMPT, promptEventFromProto(ev.payload.value))
        break
      case 'sshAuthPromptClosed': {
        const closedPayload: SshAuthPromptClosedPayload = {
          promptId: ev.payload.value.promptId,
          reason: promptCloseReasonFromProto(ev.payload.value.reason),
        }
        dispatchPageEvent(TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, closedPayload)
        break
      }
      case 'sshAuthStateChanged':
        dispatchPageEvent(
          TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
          diagnosticsFromProto(ev.payload.value.diagnostics),
        )
        break
      default:
        break
    }
  }

  async function requestSuccess(method: DesktopRequest['method']): Promise<void> {
    const resp = await sendRequest(method)
    if (resp.error)
      throw new Error(resp.error)
  }

  /** Open a relay of the sidecar. The queue exists before the request, so it holds a frame that overtakes the answer. */
  async function openRelay(relays: Map<bigint, RelayQueue>, relayId: bigint, method: DesktopRequest['method']): Promise<void> {
    replaceRelay(relays, relayId)
    try {
      await requestSuccess(method)
    }
    catch (err) {
      deleteRelay(relays, relayId)
      throw err
    }
  }

  async function closeRelay(relays: Map<bigint, RelayQueue>, relayId: bigint, method: DesktopRequest['method']): Promise<void> {
    deleteRelay(relays, relayId)
    await requestSuccess(method)
  }

  /** The relay ID and the frame of a send command, whose body is the frame. */
  function relayFrame(args: unknown, invokeOptions?: { headers?: Record<string, string> }): { relayId: bigint, data: Uint8Array } {
    return {
      relayId: BigInt(invokeOptions?.headers?.[TAURI_IPC_HEADER_RELAY_ID] ?? '0'),
      data: Array.isArray(args)
        ? Uint8Array.from(args as number[])
        : new Uint8Array(0),
    }
  }

  /** Drop the items up to the cursor of `args`, and wait until at least one item is left. */
  async function nextRelayDeliveries(
    relays: Map<bigint, RelayQueue>,
    args: { relayId: number, afterCursor?: string },
  ): Promise<DesktopRelayDelivery[]> {
    const relayId = BigInt(args.relayId)
    const acknowledged = BigInt(args.afterCursor ?? '0')
    while (true) {
      const queue = relays.get(relayId)
      if (!queue || queue.closed)
        throw new Error('relay receiver is closed or superseded')
      while (queue.deliveries.length > 0 && queue.deliveries[0]!.cursor <= acknowledged)
        queue.deliveries.shift()
      if (queue.deliveries.length > 0)
        return queue.deliveries
      await new Promise<void>(resolveWait => queue.waiters.add(resolveWait))
    }
  }

  async function readRelay(relays: Map<bigint, RelayQueue>, args: { relayId: number, afterCursor?: string }): Promise<number[]> {
    const { cursor, item } = (await nextRelayDeliveries(relays, args))[0]!
    return Array.from(new Uint8Array(encodeDesktopRelayRead(cursor, item)))
  }

  async function invokeSidecarCommand(
    cmd: string,
    args: any,
    invokeOptions?: { headers?: Record<string, string> },
  ): Promise<unknown> {
    if (
      stopping
      && (cmd === 'close_channel_relay'
        || cmd === 'close_media_relay'
        || cmd === 'close_userevents_relay'
        || cmd === 'cancel_request'
        || cmd === 'cancel_ssh_sign_in')
    ) {
      return
    }
    switch (cmd) {
      case 'get_runtime_state':
        return {
          shellMode: distributed ? 'distributed' : 'solo',
          connected: true,
          hubUrl: distributed ?? globalState.hubUrl,
          localWorkerRunning: !!localStatus?.instanceId,
          localWorkerId: localStatus?.workerId ?? '',
          capabilities: {
            mode: distributed ? 'tauri-desktop-distributed' : 'tauri-desktop-solo',
            tunnels: true,
            localWorker: !!distributed,
            appControl: true,
            windowControl: true,
            systemPermissions: true,
            localSolo: !distributed,
            sshInteractiveAuth: true,
            seeThroughWindow: false,
          },
        }
      case 'get_startup_info':
        return {
          config: {
            mode: distributed ? 'distributed' : 'solo',
            hub_url: distributed ?? '',
            window_width: 1280,
            window_height: 800,
            window_mode: 'normal',
          },
          build_info: {
            version: '0.0.0-e2e',
            commit_hash: 'e2e',
            commit_time: '2026-01-01T00:00:00Z',
            build_time: '2026-01-01T00:00:00Z',
            branch: 'main',
          },
          launch_visibility: 'normal',
        }
      case 'get_local_worker_status':
      case 'set_local_worker_enabled':
      case 'set_local_worker_refuse_calls':
      case 'reconcile_local_worker':
      case 'reset_local_worker':
      case 'wake_local_worker_reconnect': {
        const expectedUserId = String(args.expectedUserId ?? '')
        const resetEpoch = cmd === 'get_local_worker_status'
          ? 0n
          : nativeEpoch(args.resetEpoch)
        let request: DesktopRequest['method']
        switch (cmd) {
          case 'get_local_worker_status':
            request = {
              case: 'getLocalWorkerStatus',
              value: create(GetLocalWorkerStatusRequestSchema, { expectedUserId }),
            }
            break
          case 'set_local_worker_enabled':
            request = {
              case: 'setLocalWorkerEnabled',
              value: localWorkerMutation(args),
            }
            if (request.value.stopReview)
              stopCount++
            break
          case 'set_local_worker_refuse_calls':
            request = {
              case: 'setLocalWorkerRefuseCalls',
              value: create(SetLocalWorkerRefuseCallsRequestSchema, {
                expectedUserId,
                resetEpoch,
                refuseWorkerCalls: args.refuseWorkerCalls,
              }),
            }
            break
          case 'reconcile_local_worker':
            request = {
              case: 'reconcileLocalWorker',
              value: create(ReconcileLocalWorkerRequestSchema, { expectedUserId, resetEpoch }),
            }
            break
          case 'reset_local_worker':
            request = {
              case: 'resetLocalWorker',
              value: create(ResetLocalWorkerRequestSchema, { resetEpoch }),
            }
            break
          case 'wake_local_worker_reconnect':
            request = {
              case: 'wakeLocalWorkerReconnect',
              value: create(WakeLocalWorkerReconnectRequestSchema, {
                expectedUserId,
                resetEpoch,
                workerId: args.workerId,
                instanceId: args.instanceId,
              }),
            }
            break
        }
        const resp = await sendRequest(request)
        if (resp.error || resp.result.case !== request.case)
          throw new Error(resp.error || 'Unexpected local Worker response')
        if (resp.result.case === 'resetLocalWorker') {
          const epoch = Number(resp.result.value.resetEpoch)
          nativeEpoch(epoch)
          localStatus = undefined
          return { resetEpoch: epoch }
        }
        // The shell answers a refused request with this object; see SetLocalWorkerEnabledOutcome.
        if (resp.result.case === 'setLocalWorkerEnabled' && resp.result.value.elevationRequired)
          return { elevationRequired: true }
        return localWorkerStatusFromProto(resp.result.value.status)
      }
      case 'proxy_http': {
        const method = invokeOptions?.headers?.[TAURI_IPC_HEADER_METHOD] ?? 'POST'
        const path = invokeOptions?.headers?.[TAURI_IPC_HEADER_PATH] ?? '/'
        const headersB64 = invokeOptions?.headers?.[TAURI_IPC_HEADER_HEADERS] ?? ''
        const requestId = invokeOptions?.headers?.[TAURI_IPC_HEADER_REQUEST_ID] ?? crypto.randomUUID()
        const headers = headersB64
          ? JSON.parse(Buffer.from(headersB64, 'base64').toString('utf8')) as Record<string, string>
          : {}
        const body = Array.isArray(args)
          ? Uint8Array.from(args)
          : new Uint8Array(0)
        const resp = await sendRequest({
          case: 'proxyHttp',
          value: create(ProxyHttpRequestSchema, {
            method,
            path,
            headers,
            body,
          }),
        }, requestId)
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'proxyHttp')
          throw new Error(`unexpected proxy_http sidecar response: ${resp.result.case ?? 'empty'}`)
        return Array.from(toBinary(ProxyHttpResponseSchema, resp.result.value))
      }
      case 'cancel_request': {
        const resp = await sendRequest({
          case: 'cancelRequest',
          value: create(CancelRequestSchema, {
            requestId: String(args?.requestId ?? ''),
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        return
      }
      case 'open_channel_relay': {
        const relayId = BigInt(args.relayId)
        return openRelay(channelRelays, relayId, {
          case: 'openChannelRelay',
          value: create(OpenChannelRelayRequestSchema, { relayId }),
        })
      }
      case 'read_channel_relay':
        return readRelay(channelRelays, args)
      case 'send_channel_message':
        return requestSuccess({
          case: 'sendChannelMessage',
          value: create(SendChannelMessageRequestSchema, relayFrame(args, invokeOptions)),
        })
      case 'close_channel_relay': {
        const relayId = BigInt(args.relayId)
        return closeRelay(channelRelays, relayId, {
          case: 'closeChannelRelay',
          value: create(CloseChannelRelayRequestSchema, { relayId }),
        })
      }
      case 'open_media_relay': {
        const relayId = BigInt(args.relayId)
        return openRelay(mediaRelays, relayId, {
          case: 'openMediaRelay',
          value: create(OpenMediaRelayRequestSchema, { relayId }),
        })
      }
      case 'read_media_relay_batch':
        return Array.from(new Uint8Array(encodeDesktopRelayReadBatch(await nextRelayDeliveries(mediaRelays, args))))
      case 'send_media_message':
        return requestSuccess({
          case: 'sendMediaMessage',
          value: create(SendMediaMessageRequestSchema, relayFrame(args, invokeOptions)),
        })
      case 'close_media_relay': {
        const relayId = BigInt(args.relayId)
        return closeRelay(mediaRelays, relayId, {
          case: 'closeMediaRelay',
          value: create(CloseMediaRelayRequestSchema, { relayId }),
        })
      }
      case 'open_userevents_relay': {
        const relayId = BigInt(args.relayId)
        return openRelay(userEventsRelays, relayId, {
          case: 'openUserEventsRelay',
          value: create(OpenUserEventsRelayRequestSchema, {
            relayId,
            workspaceIds: Array.isArray(args.workspaceIds)
              ? args.workspaceIds
              : [],
            ...(typeof args.layoutSync === 'string' ? { layoutSync: args.layoutSync } : {}),
            ...(typeof args.clientId === 'string' && args.clientId
              ? { clientId: args.clientId }
              : {}),
          }),
        })
      }
      case 'read_userevents_relay':
        return readRelay(userEventsRelays, args)
      case 'close_userevents_relay': {
        const relayId = BigInt(args.relayId)
        return closeRelay(userEventsRelays, relayId, {
          case: 'closeUserEventsRelay',
          value: create(CloseUserEventsRelayRequestSchema, { relayId }),
        })
      }
      case 'begin_ssh_sign_in': {
        const req = args.request as BeginSshSignInRequest
        const resp = await sendRequest({
          case: 'beginSshSignIn',
          value: create(BeginSshSignInRequestSchema, {
            gatewayWorkerId: req.gatewayWorkerId,
            hostId: req.hostId ?? '',
            target: req.target,
            action: actionToProto(req.action),
            linkedTestGrantId: req.linkedTestGrantId ?? '',
            user: req.user ?? '',
            port: req.port ?? 0,
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'beginSshSignIn')
          throw new Error(`unexpected begin_ssh_sign_in response: ${resp.result.case ?? 'empty'}`)
        const out: BeginSshSignInResult = {
          grantId: resp.result.value.grantId,
          expiresAtMs: Number(resp.result.value.expiresAtMs),
        }
        return out
      }
      case 'cancel_ssh_sign_in': {
        const resp = await sendRequest({
          case: 'cancelSshSignIn',
          value: create(CancelSshSignInRequestSchema, {
            grantId: String(args.grantId ?? ''),
            closeParkedTest: args.closeParkedTest === true,
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        return
      }
      case 'respond_ssh_auth_prompt': {
        const req = args.request as RespondSshAuthPromptRequest
        const resp = await sendRequest({
          case: 'respondSshAuthPrompt',
          value: create(RespondSshAuthPromptRequestSchema, {
            promptId: req.promptId,
            cancelled: req.cancelled,
            secret: req.secret ?? '',
            persistence: persistenceToProto(req.persistence),
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        return
      }
      case 'get_ssh_auth_settings': {
        const resp = await sendRequest({
          case: 'getSshAuthSettings',
          value: create(GetSshAuthSettingsRequestSchema, {
            refreshDiagnostics: args?.refreshDiagnostics === true,
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'getSshAuthSettings')
          throw new Error(`unexpected get_ssh_auth_settings response: ${resp.result.case ?? 'empty'}`)
        return {
          settings: settingsFromProto(resp.result.value.settings),
          diagnostics: diagnosticsFromProto(resp.result.value.diagnostics),
        } satisfies SshAuthSettingsState
      }
      case 'update_ssh_auth_settings': {
        const next = args.settings as SshAuthSettingsPayload
        const resp = await sendRequest({
          case: 'updateSshAuthSettings',
          value: create(UpdateSshAuthSettingsRequestSchema, {
            settings: create(SshAuthSettingsSchema, {
              interactiveAuthEnabled: next.interactiveAuthEnabled,
              idleTimeout: idleTimeoutToProto(next.idleTimeout),
              maxLifetime: maxLifetimeToProto(next.maxLifetime),
              lockOnSleepOrScreenLock: next.lockOnSleepOrScreenLock,
            }),
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'updateSshAuthSettings')
          throw new Error(`unexpected update_ssh_auth_settings response: ${resp.result.case ?? 'empty'}`)
        return {
          settings: settingsFromProto(resp.result.value.settings),
          diagnostics: diagnosticsFromProto(resp.result.value.diagnostics),
        } satisfies SshAuthSettingsState
      }
      case 'lock_ssh_credentials': {
        const resp = await sendRequest({
          case: 'lockSshCredentials',
          value: create(LockSshCredentialsRequestSchema, {}),
        })
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'lockSshCredentials')
          throw new Error(`unexpected lock_ssh_credentials response: ${resp.result.case ?? 'empty'}`)
        return diagnosticsFromProto(resp.result.value.diagnostics)
      }
      case 'forget_ssh_host_credentials': {
        const resp = await sendRequest({
          case: 'forgetSshHostCredentials',
          value: create(ForgetSshHostCredentialsRequestSchema, {
            hostId: String(args?.hostId ?? ''),
          }),
        })
        if (resp.error)
          throw new Error(resp.error)
        if (resp.result.case !== 'forgetSshHostCredentials')
          throw new Error(`unexpected forget_ssh_host_credentials response: ${resp.result.case ?? 'empty'}`)
        return diagnosticsFromProto(resp.result.value.diagnostics)
      }
      case 'open_ssh_config':
        openSshConfigCount++
        return
      case 'get_desktop_log_file':
        // Only the desktop shell chooses a log file, and this fixture runs none.
        return null
      case 'list_tunnels':
        return { tunnels: [], channelEpoch: 'epoch-1' }
      case 'reset_tunnels':
      case 'set_desktop_behavior':
      case 'save_window_geometry':
        return
      case 'check_full_disk_access':
        return true
      case 'list_external_apps':
        return []
      case 'inspect_local_busy_work':
        return { agents: [], terminals: [], computers: [], sideChats: [] }
      default:
        throw new Error(`unhandled desktop sidecar Tauri invoke: ${cmd}`)
    }
  }

  const stop = async (): Promise<void> => {
    stopping = true
    attachedPage = undefined
    try {
      if (sidecarProc && sidecarProc.exitCode === null) {
        await Promise.race([
          sendRequest({
            case: 'shutdown',
            value: create(ShutdownRequestSchema, {}),
          }).catch(() => undefined),
          new Promise<void>(resolveTimeout => setTimeout(resolveTimeout, 10_000)),
        ])
      }
    }
    finally {
      failAllPending(new Error('desktop sidecar stopped'))
      // Stop the sidecar and sshtestd before the detached remote Workers, so neither can spawn a
      // replacement. A failed step does not skip the steps after it.
      await finishCleanupInOrder([
        () => finishCleanup([
          sidecarProc
            ? stopProcess(sidecarProc)
            : Promise.resolve(),
          sshtestd
            ? sshtestd.stopDaemon()
            : Promise.resolve(),
        ]),
        () => sshtestd?.stopDetachedWorkers(),
        () => rmSync(workDir, { recursive: true, force: true }),
      ])
    }
  }

  return cleanupOnFailure(async () => {
    sshtestd = await startSshTestDaemon({
      workDir: join(workDir, 's'),
      trackDir: globalState.tmpDir,
      binaryPath: globalState.binaryPath,
      agentEnv: globalState.agentEnv,
      aliases,
      interactiveConfig: true,
      ...options.ssh,
    })

    const sidecarBin = buildDesktopSidecarBinary(workDir, globalState.binaryPath)
    const rawEnv = hubSpawnEnv({
      ...globalState.agentEnv,
      HOME: workDir,
      // hubSpawnEnv supplies the shared suite's XDG paths. Each Solo sidecar
      // needs its own database and SSH inventory as well as its own HOME.
      ...xdgBaseDirectories(workDir),
      USERPROFILE: workDir,
      ZDOTDIR: workDir,
      // hubSpawnEnv supplies absolute XDG paths for the suite. HOME alone
      // leaves the Solo database and saved SSH hosts shared across tests.
      XDG_CONFIG_HOME: join(workDir, '.config'),
      XDG_DATA_HOME: join(workDir, '.local', 'share'),
      XDG_STATE_HOME: join(workDir, '.local', 'state'),
      XDG_CACHE_HOME: join(workDir, '.cache'),
      ...sshtestd.workerEnv,
      ...options.extraEnv,
      ...(options.sshAuthSock !== undefined
        ? { SSH_AUTH_SOCK: options.sshAuthSock }
        : { SSH_AUTH_SOCK: undefined }),
      LEAPMUX_SSH_ASKPASS_HELPER: undefined,
      LEAPMUX_DESKTOP_DEV_ENDPOINT: undefined,
      LEAPMUX_HUB_LISTEN: undefined,
    })
    const cleanEnv: NodeJS.ProcessEnv = {}
    for (const [key, value] of Object.entries(rawEnv)) {
      if (value !== undefined)
        cleanEnv[key] = value
    }

    sidecarProc = spawnTestProcess(sidecarBin, [], {
      stdio: ['pipe', 'pipe', 'pipe'],
      env: cleanEnv,
    }, globalState.tmpDir)

    let rxBuf = Buffer.alloc(0)
    sidecarProc.stdout?.on('data', (chunk: Buffer) => {
      rxBuf = Buffer.concat([rxBuf, chunk])
      while (rxBuf.length > 0) {
        let parsed: { length: number, headerBytes: number } | null
        try {
          parsed = decodeVarint(rxBuf)
        }
        catch (err) {
          failAllPending(err instanceof Error
            ? err
            : new Error(String(err)))
          return
        }
        if (!parsed || rxBuf.length < parsed.headerBytes + parsed.length)
          break
        const payload = rxBuf.subarray(parsed.headerBytes, parsed.headerBytes + parsed.length)
        rxBuf = rxBuf.subarray(parsed.headerBytes + parsed.length)
        const frame = fromBinary(FrameSchema, payload)
        if (frame.message.case === 'response') {
          const resp = frame.message.value
          const waiter = pending.get(resp.id)
          if (waiter) {
            pending.delete(resp.id)
            waiter.resolve(resp)
          }
        }
        else if (frame.message.case === 'event') {
          handleSidecarEvent(frame.message.value)
        }
      }
    })
    sidecarProc.stdin?.on('error', () => {
      // Ignore EPIPE races if the browser fires teardown commands during Shutdown.
    })
    sidecarProc.stderr?.setEncoding('utf8').on('data', (chunk: string) => {
      stderrTail = (stderrTail + chunk).slice(-8192)
    })
    sidecarProc.once('exit', (code, signal) => {
      failAllPending(new Error(`desktop sidecar exited (code=${code ?? 'none'}, signal=${signal ?? 'none'})\nstderr:\n${stderrTail}`))
    })
    sidecarProc.once('error', (err) => {
      failAllPending(err)
    })

    const connected = await sendRequest(distributed
      ? {
          case: 'connectDistributed',
          value: create(ConnectDistributedRequestSchema, { hubUrl: distributed }),
        }
      : {
          case: 'connectSolo',
          value: create(ConnectSoloRequestSchema, {}),
        })
    if (connected.error)
      throw new Error(`Desktop sidecar connection failed: ${connected.error}`)
    if (connected.result.case === 'connectSolo' && connected.result.value.result.case === 'alreadyRunning')
      throw new Error(`Desktop sidecar solo data directory is already in use (stop with ${connected.result.value.result.value.stopCommand})`)
    if (distributed) {
      // The Go proxy owns the cookie jar. No session secret crosses the page binding.
      const captcha = await solveCaptchaViaAPI(distributed)
      const signedIn = await sendRequest({
        case: 'proxyHttp',
        value: create(ProxyHttpRequestSchema, {
          method: 'POST',
          path: '/leapmux.v1.AuthService/Login',
          headers: { 'Content-Type': 'application/json' },
          body: new TextEncoder().encode(JSON.stringify({ username: TEST_ADMIN_USERNAME, password: TEST_ADMIN_PASSWORD, captcha })),
        }),
      }, crypto.randomUUID())
      if (signedIn.error || signedIn.result.case !== 'proxyHttp' || signedIn.result.value.status !== 200 || !signedIn.result.value.sessionBinding)
        throw new Error('The isolated Desktop proxy could not sign in.')
    }

    const attachPage = async (page: Page): Promise<void> => {
      attachedPage = page
      await installDesktopBridgeMock(page, { delegateSharedCommands: true })
      const invokeBinding = `__leapmuxSidecarInvoke${crypto.randomUUID().replaceAll('-', '')}`
      await page.exposeFunction(invokeBinding, async (
        cmd: string,
        args: unknown,
        invokeOptions?: { headers?: Record<string, string> },
      ) => invokeSidecarCommand(cmd, args, invokeOptions))
      await page.addInitScript(({ invokeBinding }) => {
        const win = window as any
        win.__TAURI_INVOKE__ = (cmd: string, args: unknown = {}, options?: { headers?: Record<string, string> }) => {
          let serializedArgs = args
          if (args instanceof Uint8Array)
            serializedArgs = Array.from(args)
          else if (args instanceof ArrayBuffer)
            serializedArgs = Array.from(new Uint8Array(args))
          return win[invokeBinding](cmd, serializedArgs, options)
        }
      }, { invokeBinding })
    }

    const lockSshCredentials = async (): Promise<SshAuthDiagnosticsPayload> => {
      return await invokeSidecarCommand('lock_ssh_credentials', {}) as SshAuthDiagnosticsPayload
    }

    const getSshAuthSettings = async (refreshDiagnostics = false): Promise<SshAuthSettingsState> => {
      return await invokeSidecarCommand('get_ssh_auth_settings', { refreshDiagnostics }) as SshAuthSettingsState
    }

    return {
      workDir,
      alias,
      secondaryAlias,
      sshtestd,
      frontendUrl: globalState.hubUrl,
      openSshConfigCalls: () => openSshConfigCount,
      reviewedStops: () => stopCount,
      attachPage,
      lockSshCredentials,
      getSshAuthSettings,
      stop,
    }
  }, stop)
}
