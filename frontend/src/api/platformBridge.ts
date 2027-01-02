import type { DescMessage, MessageInitShape } from '@bufbuild/protobuf'
import type { WorkerTrustScope } from '~/context/AuthContext'
import type { RelayReadResponse, TunnelBindFailure } from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import type { BuildInfo } from '~/lib/buildEnv'
import type { TrailingDebounced } from '~/lib/debounce'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { adoptDesktopSessionBinding, currentDesktopSessionBinding, isRetiredDesktopSessionBinding, resetDesktopSessionBindingsForTests, retireDesktopSessionBinding } from '~/api/desktopSessionBinding'
import { decodeProxyResponse } from '~/api/proxyResponse'
import { showWarnToastWithLoggedCause } from '~/components/common/Toast'
import {
  LAUNCH_VISIBILITY_HIDDEN,
  LAUNCH_VISIBILITY_MINIMIZED,
  LAUNCH_VISIBILITY_NORMAL,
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
  TAURI_EVENT_APP_CONFIRM_QUIT,
  TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED,
  TAURI_EVENT_SIDECAR_LOG,
  TAURI_EVENT_SSH_AUTH_PROMPT,
  TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED,
  TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
  TAURI_IPC_HEADER_HEADERS,
  TAURI_IPC_HEADER_METHOD,
  TAURI_IPC_HEADER_PATH,
  TAURI_IPC_HEADER_RELAY_ID,
  TAURI_IPC_HEADER_REQUEST_ID,
  TAURI_IPC_HEADER_SESSION_BINDING,
  TAURI_MENU_ID_GO_BACK,
  TAURI_MENU_ID_GO_FORWARD,
  WINDOW_MODE_FULLSCREEN,
  WINDOW_MODE_MAXIMIZED,
  WINDOW_MODE_NORMAL,
} from '~/generated/contracts/desktop'
import {
  EndDesktopSessionRequestSchema,
  EndDesktopSessionResponseSchema,
  BrowserAuthKind as ProtoBrowserAuthKind,
  RelayReadBatchResponseSchema,
  RelayReadResponseSchema,
  TunnelBindFailureReason,
} from '~/generated/proto/leapmux/desktop/v1/frame_pb'
import * as setup from '~/generated/proto/leapmux/v1/setup_pb'
import { arrayBufferToBase64 } from '~/lib/base64'
import { trailingDebounce } from '~/lib/debounce'
import { promptForElevation } from '~/lib/elevationPrompt'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { currentWorkerTrustScope, setWorkerTrustScopeReader } from '~/lib/workerTrustScope'
import { createNotificationClickRouter } from './desktopNotificationClicks'

export type PlatformMode = 'web' | 'tauri-desktop-solo' | 'tauri-desktop-distributed' | 'tauri-mobile-distributed'

export interface PlatformCapabilities {
  mode: PlatformMode
  tunnels: boolean
  localWorker: boolean
  appControl: boolean
  windowControl: boolean
  systemPermissions: boolean
  localSolo: boolean
  sshInteractiveAuth: boolean
  /** Whether the window shows what is behind it where the page paints nothing. */
  seeThroughWindow: boolean
}

/**
 * Mutually-exclusive top-level window display state. `window_width`/`height`
 * always hold the last *windowed* geometry, so exiting maximized/fullscreen
 * returns to a sensible size.
 *
 * DERIVED from the generated tokens. All three languages spell this one: the Go
 * sidecar persists the token, the Rust shell matches it at launch, and this
 * module reads and writes it through `save_window_geometry`. It was three
 * hand-written mirrors before, and the Rust copy's own comment admitted it.
 */
export type WindowMode
  = | typeof WINDOW_MODE_NORMAL
    | typeof WINDOW_MODE_MAXIMIZED
    | typeof WINDOW_MODE_FULLSCREEN

export interface DesktopConfig {
  mode: '' | 'solo' | 'distributed'
  hub_url: string
  window_width: number
  window_height: number
  window_mode: WindowMode
}

/**
 * The state the main window starts in, decided by the Rust shell.
 *
 * The shell owns the decision because it is the only side that knows both the
 * launch arguments (a login launch carries `--autostart`) and the cached tray
 * setting, and it knows them before the webview exists. It reports the value
 * ONCE; a later `getStartupInfo` -- the one a mode switch triggers when the
 * launcher remounts -- answers `normal`.
 *
 * DERIVED from the generated tokens rather than retyped, for the reason the
 * Desktop preference types are: the emitted constants carry `as const`, so a
 * token renamed in contracts/desktop.json fails the type check here instead of
 * quietly narrowing to a value the shell no longer sends.
 */
export type LaunchVisibility
  = | typeof LAUNCH_VISIBILITY_NORMAL
    | typeof LAUNCH_VISIBILITY_MINIMIZED
    | typeof LAUNCH_VISIBILITY_HIDDEN

export interface StartupInfo {
  config: DesktopConfig
  buildInfo: BuildInfo
  launchVisibility: LaunchVisibility
}

/** Wire format from sidecar (snake_case JSON). */
interface StartupInfoWire {
  config: DesktopConfig
  build_info: {
    version: string
    commit_hash: string
    commit_time: string
    build_time: string
    branch: string
  }
  launch_visibility: string
}

/**
 * The five resolved Desktop preferences, as the Rust shell receives them.
 *
 * ONE payload rather than five commands: the shell decides a close, a minimize
 * and a login launch from the whole set together (a minimize goes to the tray
 * only while a tray exists), so five commands would let it act on a
 * half-applied set.
 *
 * The three enum members carry the tokens from contracts/desktop.json, and the
 * shell matches them against the same generated constants — no boolean is
 * derived at this boundary, because `hideOnClose = onClose === 'tray'` is
 * exactly the line that gets inverted.
 */
export interface DesktopBehavior {
  trayEnabled: boolean
  trayOnClose: string
  trayOnMinimize: string
  startOnLogin: boolean
  startMinimized: string
}

/**
 * Something the operating system refused, and which choice it belongs to.
 *
 * Two of the five can fail outside the app: a Linux desktop with no
 * status-icon library cannot show a tray, and an operating system can refuse a
 * login item. `setting` is the FIELD NAME of the choice that failed, from the
 * payload above -- the shell reuses that vocabulary rather than inventing a
 * second one for the same five things, so the caller can place the message on
 * the row that owns the field.
 */
export interface DesktopBehaviorRefusal {
  /**
   * `Extract`, not a bare union: only these two choices can be refused, and
   * the intersection with `keyof DesktopBehavior` is what keeps the name tied
   * to the payload. Renaming the field there narrows this to `never`, and
   * every consumer stops compiling rather than addressing a row that is gone.
   */
  setting: Extract<keyof DesktopBehavior, 'trayEnabled' | 'startOnLogin'>
  message: string
}

/**
 * Narrow a `setDesktopBehavior` rejection into the refusals it carries.
 *
 * A LIST, because the two refusable choices fail independently: a Linux desktop
 * with no status-icon library can also be one whose operating system declines a
 * login item, and each message belongs on its own row.
 *
 * Empty for a rejection that carries no recognizable shape (the IPC layer
 * itself failing, say). Such a rejection belongs to no row, and printing a
 * transport error beside a toggle explains nothing. An entry the shape check
 * refuses is dropped rather than failing the whole list, so one unknown
 * `setting` cannot hide a refusal beside it.
 */
export function parseDesktopBehaviorRefusals(err: unknown): DesktopBehaviorRefusal[] {
  if (!Array.isArray(err))
    return []
  return err.flatMap((entry) => {
    if (typeof entry !== 'object' || entry === null)
      return []
    const { setting, message } = entry as { setting?: unknown, message?: unknown }
    if (typeof message !== 'string' || message === '')
      return []
    if (setting !== 'trayEnabled' && setting !== 'startOnLogin')
      return []
    return [
      { setting, message },
    ]
  })
}

export interface DesktopRuntimeState {
  shellMode: 'launcher' | 'solo' | 'distributed'
  connected: boolean
  hubUrl: string
  localWorkerRunning: boolean
  localWorkerId: string
  capabilities: PlatformCapabilities
}

export type ConnectSoloResult
  = | { status: 'connected' }
    | { status: 'already_running', stopCommand: string }

/** Current relay ID high-water marks held by the Desktop Rust shell. */
export interface RelaySeqFloors {
  channel: number
  media: number
  userEvents: number
}

/** The ceremony that the system browser runs for the desktop's session. */
export type BrowserAuthKind = 'sign-in' | 'step-up'

export interface BrowserAuthStart {
  ceremonyId: string
  authorizeUrl: string
}

/**
 * The Worker keys the Hub announced differ from the expectation the caller
 * pinned. Carry both complete public key bundles for display.
 * Mirrors TunnelWorkerKeyMismatch in
 * proto/leapmux/desktop/v1/frame.proto.
 */
export interface TunnelKeyMismatch {
  expectedPublicKeyHex: string
  presentedPublicKeyHex: string
}

interface TunnelFields {
  workerId: string
  type: 'port_forward' | 'socks5'
  targetAddr: string
  targetPort: number
  bindAddr: string
  bindPort: number
}

/** Editable fields for a new tunnel. The bridge supplies trust and the native epoch. */
export interface TunnelConfig extends TunnelFields {
  /** A stopped mismatch row removed atomically after successful recreation. */
  replacesTunnelId?: string
}

export interface TunnelInfo extends TunnelFields {
  id: string
  /** Set only on a stopped row: the Worker key mismatch that stopped the tunnel. */
  keyMismatch?: TunnelKeyMismatch
}

/**
 * Mirrors the CreateTunnelResponse oneof. Worker key mismatches carry both
 * complete key bundles. Classified bind failures carry a reason and display text.
 */
export type CreateTunnelResult
  = | { kind: 'created', info: TunnelInfo }
    | { kind: 'workerKeyMismatch', keyMismatch: TunnelKeyMismatch }
    | { kind: 'bindFailure', bindFailure: Pick<TunnelBindFailure, 'reason' | 'message'> }

/** One tunnel listing: the rows and the channel epoch they were read under. */
export interface ListTunnelsResult {
  tunnels: TunnelInfo[]
  channelEpoch: string
}

/** Lifecycle state of Desktop Distributed mode's opt-in local Worker. */
export type LocalWorkerState
  = | 'disabled'
    | 'starting'
    | 'connected'
    | 'reconnecting'
    | 'stopping'
    | 'error'

/** Snapshot of Desktop Distributed mode's opt-in local Worker and its native reset epoch. */
export interface LocalWorkerStatus {
  instanceId: string
  enabled: boolean
  state: LocalWorkerState
  workerId: string
  errorMessage: string
  resetEpoch: number
  /**
   * Whether the local Worker refuses the agents and terminals on the user's other
   * Workers: the rule that a running local Worker applies, or else the stored choice.
   */
  refuseWorkerCalls: boolean
}

const SSH_SIGN_IN_ACTION_VALUES = [
  SSH_SIGN_IN_ACTION_CONNECT,
  SSH_SIGN_IN_ACTION_TEST,
  SSH_SIGN_IN_ACTION_ADOPT_TEST,
] as const

export type SshSignInAction = (typeof SSH_SIGN_IN_ACTION_VALUES)[number]

const SSH_AUTH_PROMPT_KIND_VALUES = [
  SSH_AUTH_PROMPT_KIND_KEY_PASSPHRASE,
  SSH_AUTH_PROMPT_KIND_SERVER_PASSWORD,
  SSH_AUTH_PROMPT_KIND_KEYBOARD_INTERACTIVE,
  SSH_AUTH_PROMPT_KIND_SECURITY_KEY_TOUCH,
  SSH_AUTH_PROMPT_KIND_HARDWARE_PIN,
] as const

export type SshAuthPromptKind = (typeof SSH_AUTH_PROMPT_KIND_VALUES)[number]

const SSH_CREDENTIAL_PERSISTENCE_VALUES = [
  SSH_CREDENTIAL_PERSISTENCE_ONCE,
  SSH_CREDENTIAL_PERSISTENCE_SESSION,
  SSH_CREDENTIAL_PERSISTENCE_OS_KEYRING,
] as const

export type SshCredentialPersistence = (typeof SSH_CREDENTIAL_PERSISTENCE_VALUES)[number]

const SSH_KEY_IDLE_TIMEOUT_VALUES = [
  SSH_KEY_IDLE_TIMEOUT_15M,
  SSH_KEY_IDLE_TIMEOUT_1H,
  SSH_KEY_IDLE_TIMEOUT_4H,
  SSH_KEY_IDLE_TIMEOUT_UNTIL_QUIT,
] as const

export type SshKeyIdleTimeout = (typeof SSH_KEY_IDLE_TIMEOUT_VALUES)[number]

const SSH_KEY_MAX_LIFETIME_VALUES = [
  SSH_KEY_MAX_LIFETIME_4H,
  SSH_KEY_MAX_LIFETIME_8H,
  SSH_KEY_MAX_LIFETIME_12H,
  SSH_KEY_MAX_LIFETIME_UNTIL_QUIT,
] as const

export type SshKeyMaxLifetime = (typeof SSH_KEY_MAX_LIFETIME_VALUES)[number]

const SSH_AGENT_SOURCE_VALUES = [
  SSH_AGENT_SOURCE_NONE,
  SSH_AGENT_SOURCE_SSH_CONFIG,
  SSH_AGENT_SOURCE_LOGIN_SHELL,
  SSH_AGENT_SOURCE_PROCESS_ENV,
  SSH_AGENT_SOURCE_OS_DEFAULT,
] as const

export type SshAgentSource = (typeof SSH_AGENT_SOURCE_VALUES)[number]

const SSH_AUTH_PROMPT_CLOSE_REASON_VALUES = [
  SSH_AUTH_PROMPT_CLOSE_REASON_CANCELLED,
  SSH_AUTH_PROMPT_CLOSE_REASON_EXPIRED,
  SSH_AUTH_PROMPT_CLOSE_REASON_COMPLETED,
  SSH_AUTH_PROMPT_CLOSE_REASON_SUPERSEDED,
] as const

export type SshAuthPromptCloseReason = (typeof SSH_AUTH_PROMPT_CLOSE_REASON_VALUES)[number]

export interface BeginSshSignInRequest {
  gatewayWorkerId: string
  hostId?: string
  target: string
  action: SshSignInAction
  linkedTestGrantId?: string
  user?: string
  port?: number
}

export interface BeginSshSignInResult {
  grantId: string
  expiresAtMs: number
}

export interface RespondSshAuthPromptRequest {
  promptId: string
  cancelled: boolean
  secret?: string
  persistence?: SshCredentialPersistence
}

export interface SshAuthPromptEvent {
  promptId: string
  grantId: string
  hostLabel: string
  hopLabel: string
  kind: SshAuthPromptKind
  promptText: string
  remoteNotice: string
  keyPath: string
  keyFingerprint: string
  defaultPersistence: SshCredentialPersistence
  allowSessionPersistence: boolean
  allowKeyringPersistence: boolean
  keyringLabel: string
  inlineError: string
}

export interface SshAuthPromptClosedEvent {
  promptId: string
  reason: SshAuthPromptCloseReason
}

export interface SshAuthSettings {
  interactiveAuthEnabled: boolean
  idleTimeout: SshKeyIdleTimeout
  maxLifetime: SshKeyMaxLifetime
  lockOnSleepOrScreenLock: boolean
}

export interface SshAuthDiagnostics {
  sshAvailable: boolean
  sshVersion: string
  interactiveSupported: boolean
  agentSource: SshAgentSource
  agentDetail: string
  keyringAvailable: boolean
  keyringLabel: string
  keyringUnavailableReason: string
  unlockedKeyCount: number
  sessionPasswordCount: number
}

export interface SshAuthSettingsState {
  settings: SshAuthSettings
  diagnostics: SshAuthDiagnostics
}

/**
 * One application the desktop machine can open a directory in.
 *
 * The id and the name are all the sidecar sends. What the application IS is a
 * compile-time fact of `contracts/external-apps.json`, which the browser reads
 * from its own generated table -- ask it through `~/lib/externalApps`'s
 * `isFileManager`, never by comparing an id here.
 */
export interface ExternalApp {
  id: string
  displayName: string
}

export interface BusyAgentWork {
  tabId: string
  title: string
  activeBackgroundTasks: string[]
  activeChildAgents: string[]
}

export interface BusyTerminalProcessWork {
  pid: number
  name: string
}

export interface BusyTerminalWork {
  tabId: string
  title: string
  processes: BusyTerminalProcessWork[]
  totalCount: number
}

/** A side chat that still answers. Its title is the first question of the chat. */
export interface BusySideChatWork {
  chatId: string
  title: string
}

export interface BusyComputerWork {
  tabId: string
  title: string
  recording: boolean
  applications: boolean
}

export interface LocalBusyWork {
  computers: BusyComputerWork[]
  agents: BusyAgentWork[]
  terminals: BusyTerminalWork[]
  sideChats: BusySideChatWork[]
}

function noBusyWork(): LocalBusyWork {
  return { agents: [], terminals: [], computers: [], sideChats: [] }
}

export function isLocalBusyWorkEmpty(busy: LocalBusyWork): boolean {
  return busy.agents.length === 0 && busy.terminals.length === 0 && busy.sideChats.length === 0 && busy.computers.length === 0
}

export interface QuitConfirmEvent {
  promptId: number
  busyWork: LocalBusyWork
}

export type SwitchModeStartResult
  = | { kind: 'proceed', switchId: number }
    | { kind: 'confirm', promptId: number, busyWork: LocalBusyWork }
    | { kind: 'blocked' }

function asRecord(raw: unknown): Record<string, unknown> | null {
  return typeof raw === 'object' && raw !== null && !Array.isArray(raw)
    ? raw as Record<string, unknown>
    : null
}

function asString(value: unknown, fallback = ''): string {
  return typeof value === 'string'
    ? value
    : fallback
}

function asFiniteNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value)
    ? value
    : fallback
}

function normalizePositiveId(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value > 0
    ? value
    : null
}

function normalizeStringArray(value: unknown): string[] {
  if (!Array.isArray(value))
    return []
  return value.filter((item): item is string => typeof item === 'string')
}

function normalizeLocalBusyWork(raw: unknown): LocalBusyWork {
  const record = asRecord(raw)
  if (!record)
    return noBusyWork()
  const agents: BusyAgentWork[] = Array.isArray(record.agents)
    ? record.agents.flatMap((entry) => {
        const agent = asRecord(entry)
        if (!agent)
          return []
        return [
          {
            tabId: asString(agent.tabId),
            title: asString(agent.title),
            activeBackgroundTasks: normalizeStringArray(agent.activeBackgroundTasks),
            activeChildAgents: normalizeStringArray(agent.activeChildAgents),
          },
        ]
      })
    : []
  const terminals: BusyTerminalWork[] = Array.isArray(record.terminals)
    ? record.terminals.flatMap((entry) => {
        const term = asRecord(entry)
        if (!term)
          return []
        const processes: BusyTerminalProcessWork[] = Array.isArray(term.processes)
          ? term.processes.flatMap((procEntry) => {
              const proc = asRecord(procEntry)
              if (!proc)
                return []
              return [
                {
                  pid: asFiniteNumber(proc.pid),
                  name: asString(proc.name),
                },
              ]
            })
          : []
        const totalCount = asFiniteNumber(term.totalCount, processes.length)
        return [
          {
            tabId: asString(term.tabId),
            title: asString(term.title),
            processes,
            totalCount,
          },
        ]
      })
    : []
  const sideChats: BusySideChatWork[] = Array.isArray(record.sideChats)
    ? record.sideChats.flatMap((entry) => {
        const chat = asRecord(entry)
        if (!chat)
          return []
        return [
          {
            chatId: asString(chat.chatId),
            title: asString(chat.title),
          },
        ]
      })
    : []
  const computers: BusyComputerWork[] = Array.isArray(record.computers)
    ? record.computers.flatMap((entry) => {
        const tab = asRecord(entry)
        if (!tab || (tab.recording !== true && tab.applications !== true))
          return []
        return [{
          tabId: asString(tab.tabId),
          title: asString(tab.title),
          recording: tab.recording === true,
          applications: tab.applications === true,
        }]
      })
    : []
  return { agents, terminals, sideChats, computers }
}

/**
 * Validates and normalizes a raw `app:confirm-quit` event payload.
 * Returns null for malformed payloads or empty busy-work snapshots so the UI
 * never renders a broken or "0 tabs" confirmation dialog.
 */
export function parseQuitConfirmEvent(raw: unknown): QuitConfirmEvent | null {
  const record = asRecord(raw)
  if (!record)
    return null
  const promptId = normalizePositiveId(record.promptId)
  if (promptId === null)
    return null
  const rawBusy = asRecord(record.busyWork)
  if (!rawBusy)
    return null
  if (!Array.isArray(rawBusy.agents) || !Array.isArray(rawBusy.terminals) || !Array.isArray(rawBusy.sideChats) || !Array.isArray(rawBusy.computers))
    return null
  const busyWork = normalizeLocalBusyWork(rawBusy)
  if (isLocalBusyWorkEmpty(busyWork))
    return null
  return {
    promptId,
    busyWork,
  }
}

/**
 * Validates and normalizes a raw `begin_switch_mode` response from Rust.
 * Malformed responses resolve to `{ kind: 'blocked' }` so the UI never renders
 * a broken dialog or calls `switch_mode` with an invalid token.
 */
export function parseSwitchModeStartResult(raw: unknown): SwitchModeStartResult {
  const record = asRecord(raw)
  if (!record)
    return { kind: 'blocked' }
  if (record.kind === 'proceed') {
    const switchId = normalizePositiveId(record.switchId)
    return switchId !== null
      ? { kind: 'proceed', switchId }
      : { kind: 'blocked' }
  }
  if (record.kind === 'confirm') {
    const parsed = parseQuitConfirmEvent(record)
    return parsed
      ? { kind: 'confirm', promptId: parsed.promptId, busyWork: parsed.busyWork }
      : { kind: 'blocked' }
  }
  return { kind: 'blocked' }
}

// Only desktopFetch sets this private header, from the sidecar envelope.
export const DESKTOP_SESSION_HEADER = 'x-leapmux-desktop-session-binding'

function binaryCommand<I extends DescMessage, O extends DescMessage>(command: string, input: I, output: O, tracking?: 'cancellable') {
  return async (request: MessageInitShape<I>, binding: string, options?: { signal?: AbortSignal }) => {
    options?.signal?.throwIfAborted()
    const bytes = toBinary(input, create(input, request))
    const send = (id?: string) => tauriInvoke<unknown>(command, bytes, {
      headers: {
        [TAURI_IPC_HEADER_SESSION_BINDING]: binding,
        ...(id && { [TAURI_IPC_HEADER_REQUEST_ID]: id }),
      },
    })
    const raw = tracking === 'cancellable'
      ? await cancellableNativeRequest(send, options?.signal)
      : await send()
    const response = ipcBytes(raw)
    if (!response)
      throw new Error(`Native command ${command} returned no protobuf response`)
    options?.signal?.throwIfAborted()
    return fromBinary(output, new Uint8Array(response))
  }
}

function setupCommand<I extends DescMessage, O extends DescMessage>(command: string, input: I, output: O, tracking?: 'cancellable') {
  const invoke = binaryCommand(command, input, output, tracking)
  return async (request: MessageInitShape<I>, options?: { signal?: AbortSignal }) => {
    const binding = currentDesktopSessionBinding()
    if (!binding || isRetiredDesktopSessionBinding(binding))
      throw new Error('Sign in again to use developer tools')
    const response = await invoke(request, binding, options)
    if (binding !== currentDesktopSessionBinding() || isRetiredDesktopSessionBinding(binding))
      throw new DOMException('The Desktop session changed', 'AbortError')
    return response
  }
}

export const desktopSetup = {
  getDevtools: setupCommand('get_developer_tools', setup.GetDevtoolsRequestSchema, setup.GetDevtoolsResponseSchema, 'cancellable'),
  setDevtools: setupCommand('set_developer_tools', setup.SetDevtoolsRequestSchema, setup.SetDevtoolsResponseSchema),
  diffDeveloperSkills: setupCommand('diff_developer_skills', setup.DiffWorkerSkillsRequestSchema, setup.DiffWorkerSkillsResponseSchema, 'cancellable'),
}

const endNativeSession = binaryCommand('end_desktop_session', EndDesktopSessionRequestSchema, EndDesktopSessionResponseSchema)

declare global {
  interface Window {
    __TAURI_INTERNALS__?: unknown
    __leapmux_disconnectDesktop?: () => void
  }
}

let runtimeStateCache: DesktopRuntimeState | null = null

/**
 * Returns the connected Hub's identity, or null outside Tauri and before the
 * shell answers. The remote Hub's URL is what `hubOrigin()` and
 * `ceremoniesRunInBrowser()` read.
 */
export function desktopHub(): { kind: 'solo' } | { kind: 'remote', url: string } | null {
  if (!isTauriApp() || !runtimeStateCache)
    return null
  if (runtimeStateCache.shellMode === 'solo')
    return { kind: 'solo' }
  if (runtimeStateCache.shellMode === 'distributed' && runtimeStateCache.hubUrl)
    return { kind: 'remote', url: runtimeStateCache.hubUrl }
  return null
}
let runtimeStateFetch: Promise<DesktopRuntimeState> | null = null
let runtimeStateGen = 0
let sidecarLogListening = false
let sidecarLogListenerGen = 0
let localWorkerStatusListening = false
let localWorkerListenerGen = 0
let localWorkerStatusVersion = 0
let latestLocalWorkerResetEpoch = 0
let localWorkerRunningState = false
const [localWorkerIdSignal, setLocalWorkerIdSignal] = createSignal('')
const [localWorkerStatusSignal, setLocalWorkerStatusSignal] = createSignal<LocalWorkerStatus | null>(null)
const mobileUserAgentRegex = /android|iphone|ipad|ipod/i
const log = createLogger('platformBridge')
const sidecarLog = createLogger('sidecar')

const LOCAL_WORKER_STATES = new Set<LocalWorkerState>([
  'disabled',
  'starting',
  'connected',
  'reconnecting',
  'stopping',
  'error',
])

function isLocalWorkerState(value: unknown): value is LocalWorkerState {
  return typeof value === 'string' && LOCAL_WORKER_STATES.has(value as LocalWorkerState)
}

function isActiveLocalWorkerState(state: LocalWorkerState): boolean {
  return state === 'starting' || state === 'connected' || state === 'reconnecting' || state === 'stopping'
}

function parseLocalWorkerResetEpoch(epoch: unknown): number {
  if (typeof epoch !== 'number' || !Number.isSafeInteger(epoch) || epoch < 1)
    throw new Error('Could not read the desktop local Worker session. Try again.')
  return epoch
}

function parseLocalWorkerStatus(raw: unknown): LocalWorkerStatus | null {
  const record = asRecord(raw)
  if (!record)
    return null
  if (typeof record.enabled !== 'boolean' || typeof record.instanceId !== 'string' || !isLocalWorkerState(record.state))
    return null
  if (typeof record.refuseWorkerCalls !== 'boolean')
    return null
  if (typeof record.resetEpoch !== 'number' || !Number.isSafeInteger(record.resetEpoch) || record.resetEpoch < 1)
    return null
  return {
    enabled: record.enabled,
    state: record.state,
    workerId: asString(record.workerId),
    errorMessage: asString(record.errorMessage),
    resetEpoch: record.resetEpoch,
    instanceId: record.instanceId,
    refuseWorkerCalls: record.refuseWorkerCalls,
  }
}

function applyLocalWorkerStatus(status: LocalWorkerStatus): boolean {
  if (status.resetEpoch < latestLocalWorkerResetEpoch)
    return false
  latestLocalWorkerResetEpoch = status.resetEpoch
  const active = isActiveLocalWorkerState(status.state)
  const nextId = active ? status.workerId : ''
  localWorkerRunningState = active
  localWorkerStatusVersion++
  setLocalWorkerIdSignal(nextId)
  setLocalWorkerStatusSignal(status)
  if (runtimeStateCache) {
    runtimeStateCache = {
      ...runtimeStateCache,
      localWorkerRunning: active,
      localWorkerId: nextId,
    }
  }
  return true
}

function clearLocalWorkerRuntimeState(nextEpoch?: number): void {
  if (nextEpoch !== undefined && nextEpoch > latestLocalWorkerResetEpoch)
    latestLocalWorkerResetEpoch = nextEpoch
  localWorkerRunningState = false
  localWorkerStatusVersion++
  setLocalWorkerIdSignal('')
  setLocalWorkerStatusSignal(null)
  if (runtimeStateCache) {
    runtimeStateCache = {
      ...runtimeStateCache,
      localWorkerRunning: false,
      localWorkerId: '',
    }
  }
}

/**
 * Reactive ID of Desktop Distributed mode's running local Worker, or empty when
 * disabled, stopped, or running outside Desktop Distributed mode. Updated on
 * `getRuntimeState()` and every `EVENT_LOCAL_WORKER_STATUS_CHANGED` event.
 */
export function localWorkerId(
  caps: Pick<PlatformCapabilities, 'localWorker'> | undefined = getCapabilities(),
): string {
  return caps?.localWorker
    ? localWorkerIdSignal()
    : ''
}

/**
 * Reactive status of Desktop Distributed mode's local Worker, or `null` before
 * the first status read or event arrives (and after a reset). Updated on
 * `getLocalWorkerStatus`, `setLocalWorkerEnabled`, `setLocalWorkerRefuseCalls`, `reconcileLocalWorker`,
 * `wakeLocalWorkerReconnect`, and every `EVENT_LOCAL_WORKER_STATUS_CHANGED` event.
 */
export function localWorkerStatus(): LocalWorkerStatus | null {
  return localWorkerStatusSignal()
}

function caps(mode: PlatformMode, overrides: Partial<Omit<PlatformCapabilities, 'mode'>> = {}): PlatformCapabilities {
  return {
    mode,
    tunnels: false,
    localWorker: false,
    appControl: false,
    windowControl: false,
    systemPermissions: false,
    localSolo: false,
    sshInteractiveAuth: false,
    seeThroughWindow: false,
    ...overrides,
  }
}

const WEB_CAPABILITIES = caps('web')

const MOBILE_CAPABILITIES = caps('tauri-mobile-distributed', {
  appControl: true,
})

const DESKTOP_PENDING_CAPABILITIES = caps('tauri-desktop-distributed')

export function isTauriApp(): boolean {
  return typeof window !== 'undefined' && typeof window.__TAURI_INTERNALS__ !== 'undefined'
}

export function isTunnelAvailable(): boolean {
  return getCapabilities().tunnels
}

function isMobileViewport(): boolean {
  return mobileUserAgentRegex.test(navigator.userAgent)
}

let cachedTauriCore: Promise<typeof import('@tauri-apps/api/core')> | null = null
let cachedTauriEvents: Promise<typeof import('@tauri-apps/api/event')> | null = null
let cachedTauriDpi: Promise<typeof import('@tauri-apps/api/dpi')> | null = null
let cachedTauriWindow: Promise<typeof import('@tauri-apps/api/window')> | null = null
let cachedTauriClipboard: Promise<typeof import('@tauri-apps/plugin-clipboard-manager')> | null = null
let cachedTauriOpener: Promise<typeof import('@tauri-apps/plugin-opener')> | null = null
let cachedTauriNotification: Promise<typeof import('@tauri-apps/plugin-notification')> | null = null

function loadTauriCore() {
  return (cachedTauriCore ??= import('@tauri-apps/api/core'))
}

function loadTauriEvents() {
  return (cachedTauriEvents ??= import('@tauri-apps/api/event'))
}

function loadTauriDpi() {
  return (cachedTauriDpi ??= import('@tauri-apps/api/dpi'))
}

function loadTauriWindow() {
  return (cachedTauriWindow ??= import('@tauri-apps/api/window'))
}

function loadTauriClipboard() {
  return (cachedTauriClipboard ??= import('@tauri-apps/plugin-clipboard-manager'))
}

function loadTauriOpener() {
  return (cachedTauriOpener ??= import('@tauri-apps/plugin-opener'))
}

function loadTauriNotification() {
  return (cachedTauriNotification ??= import('@tauri-apps/plugin-notification'))
}

/** A positive 32-bit notification id, which is the range that the plugin takes. */
function randomNotificationId(): number {
  const buf = new Uint32Array(1)
  let id = 0
  while (id === 0) {
    crypto.getRandomValues(buf)
    id = buf[0]! & 0x7FFFFFFF
  }
  return id
}

function newNotificationClickRouter() {
  return createNotificationClickRouter({
    listen: async (handler) => {
      const { onAction } = await loadTauriNotification()
      return onAction(handler)
    },
    nextId: randomNotificationId,
  })
}

/** What a click on each desktop notification of this page opens. */
let notificationClicks = newNotificationClickRouter()

/** A notification that the desktop app shows, and what a click on it opens. */
export interface DesktopAppNotification {
  title: string
  body: string
  /**
   * Open what the notification is about. A click on the notification runs it
   * after the shell brought the main window forward, which it does for every
   * click (`notification_click.rs`).
   */
  open?: (() => void) | undefined
}

async function tauriInvoke<T>(
  cmd: string,
  args?: import('@tauri-apps/api/core').InvokeArgs,
  options?: import('@tauri-apps/api/core').InvokeOptions,
): Promise<T> {
  const { invoke } = await loadTauriCore()
  return invoke<T>(cmd, args, options)
}

export function getCapabilities(): PlatformCapabilities {
  if (runtimeStateCache)
    return runtimeStateCache.capabilities
  if (isTauriApp() && isMobileViewport())
    return MOBILE_CAPABILITIES
  if (isTauriApp())
    return DESKTOP_PENDING_CAPABILITIES
  return WEB_CAPABILITIES
}

interface SidecarLogPayload {
  level: 'debug' | 'info' | 'warn' | 'error'
  time: string
  message: string
  attrs?: string[]
}

const SIDECAR_LOG_LEVELS = new Set<SidecarLogPayload['level']>(['debug', 'info', 'warn', 'error'])

const SSH_SIGN_IN_ACTIONS = new Set<SshSignInAction>(SSH_SIGN_IN_ACTION_VALUES)
const SSH_AUTH_PROMPT_KINDS = new Set<SshAuthPromptKind>(SSH_AUTH_PROMPT_KIND_VALUES)
const SSH_CREDENTIAL_PERSISTENCES = new Set<SshCredentialPersistence>(SSH_CREDENTIAL_PERSISTENCE_VALUES)
const SSH_KEY_IDLE_TIMEOUTS = new Set<SshKeyIdleTimeout>(SSH_KEY_IDLE_TIMEOUT_VALUES)
const SSH_KEY_MAX_LIFETIMES = new Set<SshKeyMaxLifetime>(SSH_KEY_MAX_LIFETIME_VALUES)
const SSH_AGENT_SOURCES = new Set<SshAgentSource>(SSH_AGENT_SOURCE_VALUES)
const SSH_AUTH_PROMPT_CLOSE_REASONS = new Set<SshAuthPromptCloseReason>(SSH_AUTH_PROMPT_CLOSE_REASON_VALUES)

function isSshSignInAction(value: unknown): value is SshSignInAction {
  return typeof value === 'string' && SSH_SIGN_IN_ACTIONS.has(value as SshSignInAction)
}

function isSshAuthPromptKind(value: unknown): value is SshAuthPromptKind {
  return typeof value === 'string' && SSH_AUTH_PROMPT_KINDS.has(value as SshAuthPromptKind)
}

function isSshCredentialPersistence(value: unknown): value is SshCredentialPersistence {
  return typeof value === 'string' && SSH_CREDENTIAL_PERSISTENCES.has(value as SshCredentialPersistence)
}

function isSshKeyIdleTimeout(value: unknown): value is SshKeyIdleTimeout {
  return typeof value === 'string' && SSH_KEY_IDLE_TIMEOUTS.has(value as SshKeyIdleTimeout)
}

function isSshKeyMaxLifetime(value: unknown): value is SshKeyMaxLifetime {
  return typeof value === 'string' && SSH_KEY_MAX_LIFETIMES.has(value as SshKeyMaxLifetime)
}

function isSshAgentSource(value: unknown): value is SshAgentSource {
  return typeof value === 'string' && SSH_AGENT_SOURCES.has(value as SshAgentSource)
}

function isSshAuthPromptCloseReason(value: unknown): value is SshAuthPromptCloseReason {
  return typeof value === 'string' && SSH_AUTH_PROMPT_CLOSE_REASONS.has(value as SshAuthPromptCloseReason)
}

function parseSshAuthPromptEvent(raw: unknown): SshAuthPromptEvent | null {
  const record = asRecord(raw)
  if (!record)
    return null
  const promptId = asString(record.promptId)
  if (!promptId || !isSshAuthPromptKind(record.kind))
    return null
  return {
    promptId,
    grantId: asString(record.grantId),
    hostLabel: asString(record.hostLabel),
    hopLabel: asString(record.hopLabel),
    kind: record.kind,
    promptText: asString(record.promptText),
    remoteNotice: asString(record.remoteNotice),
    keyPath: asString(record.keyPath),
    keyFingerprint: asString(record.keyFingerprint),
    defaultPersistence: isSshCredentialPersistence(record.defaultPersistence)
      ? record.defaultPersistence
      : SSH_CREDENTIAL_PERSISTENCE_ONCE,
    allowSessionPersistence: record.allowSessionPersistence === true,
    allowKeyringPersistence: record.allowKeyringPersistence === true,
    keyringLabel: asString(record.keyringLabel),
    inlineError: asString(record.inlineError),
  }
}

function parseSshAuthPromptClosedEvent(raw: unknown): SshAuthPromptClosedEvent | null {
  const record = asRecord(raw)
  if (!record)
    return null
  const promptId = asString(record.promptId)
  if (!promptId || !isSshAuthPromptCloseReason(record.reason))
    return null
  return {
    promptId,
    reason: record.reason,
  }
}

function parseSshAuthSettings(raw: unknown): SshAuthSettings | null {
  const record = asRecord(raw)
  if (!record)
    return null
  return {
    interactiveAuthEnabled: record.interactiveAuthEnabled !== false,
    idleTimeout: isSshKeyIdleTimeout(record.idleTimeout)
      ? record.idleTimeout
      : SSH_KEY_IDLE_TIMEOUT_4H,
    maxLifetime: isSshKeyMaxLifetime(record.maxLifetime)
      ? record.maxLifetime
      : SSH_KEY_MAX_LIFETIME_12H,
    lockOnSleepOrScreenLock: record.lockOnSleepOrScreenLock === true,
  }
}

function parseSshAuthDiagnostics(raw: unknown): SshAuthDiagnostics | null {
  const record = asRecord(raw)
  if (!record)
    return null
  return {
    sshAvailable: record.sshAvailable === true,
    sshVersion: asString(record.sshVersion),
    interactiveSupported: record.interactiveSupported === true,
    agentSource: isSshAgentSource(record.agentSource)
      ? record.agentSource
      : SSH_AGENT_SOURCE_NONE,
    agentDetail: asString(record.agentDetail),
    keyringAvailable: record.keyringAvailable === true,
    keyringLabel: asString(record.keyringLabel),
    keyringUnavailableReason: asString(record.keyringUnavailableReason),
    unlockedKeyCount: asFiniteNumber(record.unlockedKeyCount),
    sessionPasswordCount: asFiniteNumber(record.sessionPasswordCount),
  }
}

function parseSshAuthSettingsState(raw: unknown): SshAuthSettingsState {
  const record = asRecord(raw)
  const settings = parseSshAuthSettings(record?.settings)
  const diagnostics = parseSshAuthDiagnostics(record?.diagnostics)
  if (!settings || !diagnostics)
    throw new Error('Could not read desktop SSH authentication settings.')
  return { settings, diagnostics }
}

function requireSshAuthDiagnostics(raw: unknown): SshAuthDiagnostics {
  const diagnostics = parseSshAuthDiagnostics(raw)
  if (!diagnostics)
    throw new Error('Could not read desktop SSH authentication diagnostics.')
  return diagnostics
}

function subscribeParsedEvent<T>(
  onEvent: typeof platformBridge.onEvent,
  event: string,
  parse: (raw: unknown) => T | null,
  callback: (parsed: T) => void,
): Promise<() => void> {
  return onEvent(event, (raw) => {
    const parsed = parse(raw)
    if (parsed !== null)
      callback(parsed)
  })
}

function installSidecarLogListener(): void {
  if (sidecarLogListening || !isTauriApp())
    return
  sidecarLogListening = true
  const gen = sidecarLogListenerGen

  void loadTauriEvents().then(({ listen }) => {
    if (gen !== sidecarLogListenerGen)
      return undefined
    return listen<unknown>(TAURI_EVENT_SIDECAR_LOG, (event) => {
      if (gen !== sidecarLogListenerGen)
        return
      if (typeof event.payload !== 'object' || event.payload === null || Array.isArray(event.payload))
        return
      const { level, time, message, attrs } = event.payload as Partial<SidecarLogPayload>
      if (typeof level !== 'string' || !SIDECAR_LOG_LEVELS.has(level as SidecarLogPayload['level']))
        return
      const args: unknown[] = [time ?? '', message ?? '']
      if (Array.isArray(attrs))
        args.push(...attrs)
      sidecarLog[level as SidecarLogPayload['level']](...args)
    })
  }).catch(() => {
    if (gen === sidecarLogListenerGen)
      sidecarLogListening = false
  })
}

function installLocalWorkerStatusListener(): void {
  if (localWorkerStatusListening || !isTauriApp())
    return
  localWorkerStatusListening = true
  const gen = localWorkerListenerGen

  void loadTauriEvents().then(({ listen }) => {
    if (gen !== localWorkerListenerGen)
      return undefined
    return listen<unknown>(TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED, (event) => {
      if (gen !== localWorkerListenerGen)
        return
      const status = parseLocalWorkerStatus(event.payload)
      if (!status)
        return
      applyLocalWorkerStatus(status)
    })
  }).catch(() => {
    if (gen === localWorkerListenerGen)
      localWorkerStatusListening = false
  })
}

export async function getRuntimeState(): Promise<DesktopRuntimeState> {
  if (!isTauriApp()) {
    return {
      shellMode: 'distributed',
      connected: true,
      hubUrl: window.location.origin,
      localWorkerRunning: false,
      localWorkerId: '',
      capabilities: WEB_CAPABILITIES,
    }
  }

  installSidecarLogListener()
  installLocalWorkerStatusListener()

  if (runtimeStateCache)
    return runtimeStateCache
  if (!runtimeStateFetch) {
    const fetchGen = runtimeStateGen
    const fetchVersion = localWorkerStatusVersion
    const pending = tauriInvoke<DesktopRuntimeState>('get_runtime_state')
      .then((raw) => {
        const rawId = typeof raw.localWorkerId === 'string'
          ? raw.localWorkerId
          : ''
        const rawRunning = raw.localWorkerRunning ?? Boolean(rawId)
        const state: DesktopRuntimeState = {
          ...raw,
          localWorkerRunning: rawRunning,
          localWorkerId: rawRunning ? rawId : '',
        }
        if (fetchGen !== runtimeStateGen)
          return state
        if (localWorkerStatusVersion === fetchVersion) {
          localWorkerRunningState = state.localWorkerRunning
          setLocalWorkerIdSignal(state.localWorkerId)
        }
        else {
          state.localWorkerRunning = localWorkerRunningState
          state.localWorkerId = localWorkerIdSignal()
        }
        runtimeStateCache = state
        return state
      })
      .finally(() => {
        if (runtimeStateFetch === pending)
          runtimeStateFetch = null
      })
    runtimeStateFetch = pending
  }
  return runtimeStateFetch
}

/** Minimal shape of the Tauri window needed to derive the display mode. */
interface WindowModeQueryable {
  isFullscreen: () => Promise<boolean>
  isMaximized: () => Promise<boolean>
}

/**
 * Derive the current mutually-exclusive window mode. Fullscreen takes
 * precedence over maximized (a native-fullscreen window may also report
 * zoomed, but fullscreen is the state that matters for save/restore).
 */
async function readWindowMode(win: WindowModeQueryable): Promise<WindowMode> {
  const [fullscreen, maximized] = await Promise.all([
    win.isFullscreen(),
    win.isMaximized(),
  ])
  return fullscreen
    ? WINDOW_MODE_FULLSCREEN
    : maximized ? WINDOW_MODE_MAXIMIZED : WINDOW_MODE_NORMAL
}

// Disposes the resize saver installed by the most recent restoreWindowGeometry
// call. The saver must outlive the launcher (geometry keeps saving after the
// user connects), so it can't be tied to a component's lifecycle — but the
// launcher can remount (switching connection mode returns to it), which re-runs
// restoreWindowGeometry. Tracking it here lets each restore replace the prior
// saver instead of stacking another resize listener + debounce timer.
let removeGeometrySaver: (() => void) | null = null

/**
 * Narrow the shell's launch decision, failing towards a visible window.
 *
 * The tokens come from the generated contract, not from literals here. This
 * parse answers `normal` for anything it does not recognize, so a token renamed
 * on the Rust side alone would show a window on every login launch that asked
 * to start in the tray -- and no test on either side would notice.
 */
export function parseLaunchVisibility(raw: unknown): LaunchVisibility {
  return raw === LAUNCH_VISIBILITY_HIDDEN || raw === LAUNCH_VISIBILITY_MINIMIZED
    ? raw
    : LAUNCH_VISIBILITY_NORMAL
}

/**
 * Restore the window to the saved geometry + mode on startup and install a
 * resize listener that debounces and saves via the Rust sidecar.
 *
 * Uses `window.innerWidth/Height` (CSS viewport) which matches what
 * Tauri's `setSize()` expects — this avoids the GTK CSD offset issue
 * where `appWindow.innerSize()` includes shadow + header bar.
 */
export async function restoreWindowGeometry(
  width: number,
  height: number,
  mode: WindowMode,
  launch: LaunchVisibility = LAUNCH_VISIBILITY_NORMAL,
): Promise<void> {
  if (!isTauriApp())
    return

  try {
    const { LogicalSize } = await loadTauriDpi()
    const { getCurrentWindow } = await loadTauriWindow()
    const appWindow = getCurrentWindow()

    // Establish the windowed size first so exiting maximized/fullscreen
    // returns to the saved geometry. This runs for a HIDDEN launch too, so the
    // first "Show LeapMux" from the tray produces a correctly sized window.
    if (width > 0 && height > 0)
      await appWindow.setSize(new LogicalSize(width, height))

    // Every launch restores maximized, a HIDDEN one included. `maximize()`
    // sets a window-state flag that an unmapped window keeps, so the first
    // "Show LeapMux" from the tray produces the maximized window the user left
    // behind rather than a small one.
    if (mode === WINDOW_MODE_MAXIMIZED)
      await appWindow.maximize()

    // Show the window now that it's at the correct size. The window starts
    // hidden (visible: false in tauri.conf.json) so the Wayland compositor
    // sees the final size at first map. macOS only performs the fullscreen
    // transition on a visible window, so show before entering fullscreen.
    //
    // A login launch the user asked to start out of the way skips this: with
    // a tray icon the shell decided `hidden`, without one it decided
    // `minimized`, and either way the window must not be raised in front of
    // whatever else they opened.
    if (launch !== 'hidden')
      await appWindow.show()

    if (launch === 'minimized')
      await appWindow.minimize()

    // Fullscreen is the one mode a launch that starts out of the way cannot
    // restore. macOS performs the transition on a VISIBLE window only, and a
    // window that goes straight to the tray or the taskbar is not one.
    let fullscreenDeferred = mode === WINDOW_MODE_FULLSCREEN && launch !== LAUNCH_VISIBILITY_NORMAL
    if (mode === WINDOW_MODE_FULLSCREEN && !fullscreenDeferred)
      await appWindow.setFullscreen(true)

    // Save window geometry + mode on resize / maximize / fullscreen, debounced.
    const saveGeometry = trailingDebounce(async () => {
      try {
        // Hiding to the tray needs no guard here, although it looks like it
        // should. This saver reads the DOM viewport, which an unmapped window
        // does not change, and the one platform that does report a size on the
        // way out (Windows sends 0x0 for a minimize) is already covered:
        // `App.SetWindowSize` ignores a non-positive dimension, so the last
        // windowed geometry survives. A visibility check here would instead
        // add a way to stop saving geometry for good, because a failed or
        // unexpected `isVisible` reads as "not visible".
        const observed = await readWindowMode(appWindow)
        // A launch that could not restore fullscreen must not let the first
        // resize DESTROY it. The window is windowed only because the launch
        // left it that way, so the saved mode is still what the user chose,
        // and reporting the observed `normal` would overwrite it for good.
        // Any other observation means the user took control of the mode, and
        // from then on the observation is the truth.
        if (fullscreenDeferred && observed !== WINDOW_MODE_NORMAL)
          fullscreenDeferred = false
        const nextMode = fullscreenDeferred ? mode : observed
        // innerWidth/Height report the screen size while maximized/fullscreen;
        // send 0 so the sidecar preserves the last windowed dimensions.
        const windowed = observed === WINDOW_MODE_NORMAL
        tauriInvoke('save_window_geometry', {
          width: windowed ? window.innerWidth : 0,
          height: windowed ? window.innerHeight : 0,
          mode: nextMode,
        }).catch((err: unknown) => log.warn('save_window_geometry failed', err))
      }
      catch (err) {
        log.warn('save_window_geometry failed', err)
      }
    }, 500)
    // Replace the saver from any previous restore so remounts don't leak a
    // resize listener + debounce timer (each closure also pins `appWindow`).
    removeGeometrySaver?.()
    window.addEventListener('resize', saveGeometry)
    removeGeometrySaver = () => {
      window.removeEventListener('resize', saveGeometry)
      saveGeometry.cancel()
    }
  }
  catch (err) {
    log.warn('restoreWindowGeometry failed', err)
  }
}

function tauriFireAndForget(cmd: string, args?: Record<string, unknown>): void {
  if (!isTauriApp())
    return
  tauriInvoke(cmd, args).catch((err: unknown) => log.warn(`${cmd} failed`, { args, err }))
}

export function quitApp(): void {
  tauriFireAndForget('quit_app')
}

export function zoomInWebview(): void {
  tauriFireAndForget('zoom_in_webview')
}

export function zoomOutWebview(): void {
  tauriFireAndForget('zoom_out_webview')
}

export function resetWebviewZoom(): void {
  tauriFireAndForget('reset_webview_zoom')
}

export function openWebInspector(): void {
  tauriFireAndForget('open_web_inspector')
}

export const GO_BACK_MENU_ID = TAURI_MENU_ID_GO_BACK
export const GO_FORWARD_MENU_ID = TAURI_MENU_ID_GO_FORWARD

export function setMenuItemAccelerator(itemId: string, accelerator?: string): void {
  tauriFireAndForget('set_menu_item_accelerator', {
    itemId,
    accelerator: accelerator ?? null,
  })
}

export function setMenuItemEnabled(itemId: string, enabled: boolean): void {
  tauriFireAndForget('set_menu_item_enabled', {
    itemId,
    enabled,
  })
}

async function tauriWindowOp(fn: (win: import('@tauri-apps/api/window').Window) => Promise<void>): Promise<void> {
  if (!isTauriApp())
    return
  const { getCurrentWindow } = await loadTauriWindow()
  await fn(getCurrentWindow())
}

/**
 * Reads a PNG image from the OS clipboard via the Tauri clipboard-manager
 * plugin. Returns null when not running in Tauri, when the clipboard holds
 * no image, or when encoding fails.
 *
 * Needed because WebKitGTK (Tauri's webview on Linux) delivers an empty
 * `DataTransfer` for image pastes, so the standard `paste` event can't
 * recover the bytes from the web layer alone.
 *
 * The plugin's `Image.rgba()` returns raw RGBA pixels; we encode to PNG
 * via a canvas so callers get a directly-uploadable `File`.
 */
export async function readClipboardImage(): Promise<File | null> {
  if (!isTauriApp())
    return null
  const { readImage } = await loadTauriClipboard()
  // Image extends Resource — the Rust-side handle must be released
  // explicitly or it stays alive in the resources_table until app exit.
  const image = await readImage().catch(() => null)
  if (!image)
    return null
  try {
    const [rgba, size] = await Promise.all([
      image.rgba(),
      image.size(),
    ])
    if (size.width === 0 || size.height === 0)
      return null
    const canvas = document.createElement('canvas')
    canvas.width = size.width
    canvas.height = size.height
    const ctx = canvas.getContext('2d')
    if (!ctx)
      return null
    // Alias the plugin's Uint8Array as Uint8ClampedArray (zero-copy). The
    // cast is needed because the plugin's buffer is typed ArrayBufferLike,
    // not narrowed to ArrayBuffer as ImageData expects.
    const clamped = new Uint8ClampedArray(rgba.buffer, rgba.byteOffset, rgba.byteLength) as Uint8ClampedArray<ArrayBuffer>
    const imageData = new ImageData(clamped, size.width, size.height)
    ctx.putImageData(imageData, 0, 0)
    const blob = await new Promise<Blob | null>((resolve) => {
      canvas.toBlob(resolve, 'image/png')
    })
    if (!blob)
      return null
    // Filename is overwritten downstream by useChatAttachments.addFiles via
    // nextPastedImageName; only the MIME survives.
    return new File([blob], 'pasted-image.png', { type: 'image/png' })
  }
  catch (err) {
    log.warn('readClipboardImage failed', err)
    return null
  }
  finally {
    await image.close().catch((err: unknown) => log.warn('clipboard image close failed', err))
  }
}

/**
 * Streaming save handle returned by `fileSaveOpen` / `fileSaveOpenDialog`.
 * `id` is the Rust-side registry id (a monotonic u64); `path` is the
 * absolute path that was opened so callers can pass it to
 * `revealInFileManager` after a successful close.
 */
export interface SaveStreamHandle {
  id: number
  path: string
}

/**
 * Open a destination file under the OS Downloads directory and return
 * a streaming handle. The Rust side keeps the `File` open between
 * calls; the caller streams bytes through `fileSaveWrite` and finalizes
 * with `fileSaveCommit` (or `fileSaveAbort` on failure).
 *
 * The Rust command sanitizes `filename` to its basename so callers can't
 * escape the Downloads dir. The filename rides through a header,
 * base64-encoded so non-ASCII names survive the HTTP-style header
 * value restrictions.
 */
export async function fileSaveOpen(filename: string): Promise<SaveStreamHandle> {
  return tauriInvoke<SaveStreamHandle>('file_save_open', undefined, {
    headers: {
      'filename-b64': arrayBufferToBase64(filename),
    },
  })
}

/**
 * Show a native save-as dialog, open the chosen path, and return a
 * streaming handle. Returns `null` if the user cancelled the dialog —
 * callers should short-circuit before any worker fetch so a cancelled
 * save doesn't pay the full read cost. Tauri-only.
 */
export async function fileSaveOpenDialog(defaultName: string): Promise<SaveStreamHandle | null> {
  return tauriInvoke<SaveStreamHandle | null>('file_save_open_dialog', undefined, {
    headers: {
      'default-name-b64': arrayBufferToBase64(defaultName),
    },
  })
}

/**
 * Append `chunk` to the file identified by `id`. Bytes ride the Tauri
 * IPC as a raw request body (no JSON / base64 conversion). Per-chunk,
 * so the transient memory peak is bounded to the chunk size across the
 * entire JS-webview-Rust copy chain.
 */
export async function fileSaveWrite(id: number, chunk: Uint8Array): Promise<void> {
  await tauriInvoke<void>('file_save_write', chunk, {
    headers: {
      'handle-id': String(id),
    },
  })
}

/**
 * Finalize the handle identified by `id` by atomic-renaming the temp
 * partial onto the final path. Errors on rename remove the partial so a
 * half-save doesn't land under the user's chosen name.
 */
export async function fileSaveCommit(id: number): Promise<void> {
  await tauriInvoke<void>('file_save_commit', undefined, {
    headers: {
      'handle-id': String(id),
    },
  })
}

/**
 * Discard the handle identified by `id` and remove its partial file.
 * Idempotent against an already-removed handle, so the JS pump's
 * failure path can call this without checking whether the Rust side
 * already cleaned up.
 */
export async function fileSaveAbort(id: number): Promise<void> {
  await tauriInvoke<void>('file_save_abort', undefined, {
    headers: {
      'handle-id': String(id),
    },
  })
}

/**
 * Open the OS file manager (Finder / Explorer / Files) with the given
 * path selected. Best-effort: failures are swallowed since this is a
 * post-save nicety, not a load-bearing operation.
 */
export async function revealInFileManager(path: string): Promise<void> {
  if (!isTauriApp())
    return
  try {
    const { revealItemInDir } = await loadTauriOpener()
    await revealItemInDir(path)
  }
  catch (err) {
    log.warn('revealInFileManager failed', err)
  }
}

/**
 * The schemes `openExternalUrl` will hand to the operating system.
 *
 * The same four the opener plugin's own `allow-default-urls` scope permits, so
 * this gateway refuses in the webview what the Rust side would refuse anyway --
 * with a log line that names the URL, instead of a rejected command.
 */
const EXTERNAL_URL_PROTOCOLS: readonly string[] = ['http:', 'https:', 'mailto:', 'tel:']

/**
 * Open a URL outside the app: the OS default browser under the desktop shell,
 * a new tab in the browser build.
 *
 * The desktop branch invokes the opener plugin, which is the same
 * `plugin:opener|open_url` command that plugin's injected click listener runs
 * for an `<a target="_blank">`. That listener is why a link in the chat
 * transcript reaches the browser, and it keys on a real anchor element in the
 * click's composed path -- so a caller that HAS no anchor (xterm draws a link
 * in its own link layer and dispatches from JavaScript) can only take this
 * route.
 *
 * It reports rather than rejects. A caller fires this from an event handler
 * with no error sink, and a rejection there reaches the global sink as
 * "Something went wrong", which tells the user nothing.
 */
export async function openExternalUrl(url: string): Promise<void> {
  let parsed: URL
  try {
    parsed = new URL(url)
  }
  catch {
    log.warn('refused to open a URL that does not parse', { url })
    return
  }
  if (!EXTERNAL_URL_PROTOCOLS.includes(parsed.protocol)) {
    log.warn('refused to open a URL outside the allowed schemes', { url })
    return
  }

  if (!isTauriApp()) {
    // `noopener` also makes the opened tab's `window.opener` null, so the
    // destination cannot navigate this page. It is why the return value is
    // ignored: `window.open` returns null WHENEVER `noopener` is set, so null
    // says nothing about whether the tab opened and cannot report a refusal.
    window.open(url, '_blank', 'noopener,noreferrer')
    return
  }
  try {
    const { openUrl } = await loadTauriOpener()
    await openUrl(url)
  }
  catch (err) {
    showWarnToastWithLoggedCause('Could not open the link', err)
  }
}

/**
 * Push the resolved Desktop preferences into the shell.
 *
 * It REJECTS rather than swallowing, unlike `tauriFireAndForget`, because two
 * of the things it asks for can fail outside the app: an operating system may
 * refuse a login-item registration, and a Linux desktop may have no
 * status-icon library. Both look like "LeapMux ignores my settings" when they
 * stay silent, so the caller surfaces them.
 */
export async function setDesktopBehavior(behavior: DesktopBehavior): Promise<void> {
  if (!isTauriApp())
    return
  await tauriInvoke<void>('set_desktop_behavior', { behavior })
}

export const windowMinimize = () => tauriWindowOp(w => w.minimize())
export const windowClose = () => tauriWindowOp(w => w.close())
export const windowToggleMaximize = () => tauriWindowOp(w => w.toggleMaximize())
// Leave native fullscreen. The custom titlebar (Linux/Windows) offers no other
// exit affordance once a window is restored into fullscreen, so this backs the
// "Exit Full Screen" control.
export const windowExitFullscreen = () => tauriWindowOp(w => w.setFullscreen(false))

let desiredWindowTitle: string | undefined
let appliedWindowTitle: string | undefined
let windowTitleSyncing = false
let windowTitleGen = 0

function nextPendingWindowTitle(gen: number): string | undefined {
  if (gen !== windowTitleGen || !isTauriApp())
    return undefined
  if (desiredWindowTitle === undefined || desiredWindowTitle === appliedWindowTitle)
    return undefined
  return desiredWindowTitle
}

/**
 * Sync the native desktop window frame title with the frontend page title.
 * Coalesces rapid changes into latest-wins order so out-of-order IPC replies
 * cannot leave a stale title on the OS window, and skips redundant IPC when
 * the title has not changed.
 */
export async function windowSetTitle(title: string): Promise<void> {
  if (!isTauriApp())
    return
  desiredWindowTitle = title
  if (windowTitleSyncing || desiredWindowTitle === appliedWindowTitle)
    return
  const gen = windowTitleGen
  windowTitleSyncing = true
  try {
    const { getCurrentWindow } = await loadTauriWindow()
    if (gen !== windowTitleGen || !isTauriApp())
      return
    const win = getCurrentWindow()
    for (
      let next = nextPendingWindowTitle(gen);
      next !== undefined;
      next = nextPendingWindowTitle(gen)
    ) {
      await win.setTitle(next)
      if (gen !== windowTitleGen)
        return
      appliedWindowTitle = next
    }
  }
  catch (err) {
    if (gen === windowTitleGen)
      log.warn('windowSetTitle failed', err)
  }
  finally {
    if (gen === windowTitleGen)
      windowTitleSyncing = false
  }
}

/**
 * Subscribe to window display-mode changes (normal / maximized / fullscreen).
 * Invokes `onChange` with the current mode on attach and whenever Tauri reports
 * a resize — but only when the mode actually changes, so drag-resize doesn't
 * fire an IPC storm. Native fullscreen enter/exit also surfaces as a resize.
 * Returns an unlisten function.
 */
export function observeWindowMode(onChange: (mode: WindowMode) => void): () => void {
  if (!isTauriApp())
    return () => {}

  let disposed = false
  let unlisten: (() => void) | undefined
  let last: WindowMode | undefined
  let refresh: TrailingDebounced | undefined

  const push = (next: WindowMode) => {
    if (disposed || next === last)
      return
    last = next
    onChange(next)
  }

  ;(async () => {
    const { getCurrentWindow } = await loadTauriWindow()
    if (disposed)
      return
    const win = getCurrentWindow()
    try {
      push(await readWindowMode(win))
    }
    catch { /* best-effort */ }
    if (disposed)
      return
    try {
      refresh = trailingDebounce(async () => {
        try {
          push(await readWindowMode(win))
        }
        catch { /* best-effort */ }
      }, 150)
      unlisten = await win.onResized(refresh)
    }
    catch { /* best-effort */ }
    if (disposed) {
      refresh?.cancel()
      unlisten?.()
    }
  })().catch((err: unknown) => log.warn('Failed to watch the window mode', err))

  return () => {
    disposed = true
    refresh?.cancel()
    unlisten?.()
  }
}

type TauriInvoke = typeof import('@tauri-apps/api/core')['invoke']

interface PendingSidecarReset<TEpoch> {
  outgoingUserId: string
  epoch: TEpoch | undefined
  attempt: Promise<void>
  failed: boolean
}

interface ScopedSidecarReads<TList, TEpoch> {
  scope: WorkerTrustScope
  inFlight: Promise<TList> | undefined
  epoch: TEpoch | undefined
}

/** The caught value of the last failed reset of a desktop session, or null when none failed. */
type DesktopResetFailure = unknown

interface ScopedSidecarSessionConfig<TList, TEpoch> {
  isAvailable: () => boolean
  resolveAvailable?: () => Promise<boolean>
  unavailableMessage: string
  accountChangedMessage: string
  resetRetryMessage: string
  emptyListing: () => TList
  readNative: (invoke: TauriInvoke, expectedUserId: string) => Promise<TList>
  epochOf: (listing: TList) => TEpoch
  invokeReset: (invoke: TauriInvoke, epoch: TEpoch) => Promise<void>
  onResetStatusChange?: (failure: DesktopResetFailure) => void
}

async function invokeSidecar<T>(invoke: TauriInvoke, command: string, args: Record<string, unknown>): Promise<T> {
  try {
    return await invoke<T>(command, args)
  }
  catch (cause) {
    if (typeof cause === 'string' && cause)
      throw new Error(cause, { cause })
    throw cause
  }
}

function createScopedSidecarSession<TList, TEpoch>(cfg: ScopedSidecarSessionConfig<TList, TEpoch>) {
  let scopedReads: ScopedSidecarReads<TList, TEpoch> | undefined
  let pendingReset: PendingSidecarReset<TEpoch> | undefined

  function requireAccount(scope: WorkerTrustScope): string {
    scope.signal.throwIfAborted()
    if (!scope.userId || scope !== currentWorkerTrustScope())
      throw new Error(cfg.accountChangedMessage)
    return scope.userId
  }

  async function readScoped(invoke: TauriInvoke, scope: WorkerTrustScope): Promise<TList> {
    const expectedUserId = requireAccount(scope)
    const reads = scopedReads?.scope === scope
      ? scopedReads
      : (scopedReads = { scope, inFlight: undefined, epoch: undefined })
    const precedingRead = reads.inFlight
    // Native epochs are opaque and native handlers can run in a different order
    // from dispatch. Finish the preceding native read before taking this snapshot.
    const read = (async () => {
      if (precedingRead) {
        await precedingRead.catch(() => undefined)
        requireAccount(scope)
      }
      reads.epoch = undefined
      return cfg.readNative(invoke, expectedUserId)
    })()
    reads.inFlight = read

    let result: TList
    try {
      result = await read
    }
    finally {
      if (reads.inFlight === read)
        reads.inFlight = undefined
      requireAccount(scope)
    }
    reads.epoch = cfg.epochOf(result)
    return result
  }

  async function performReset(reset: PendingSidecarReset<TEpoch>): Promise<void> {
    try {
      if (cfg.resolveAvailable && !(await cfg.resolveAvailable())) {
        if (pendingReset === reset) {
          pendingReset = undefined
          cfg.onResetStatusChange?.(null)
        }
        return
      }
      if (pendingReset !== reset)
        return
      const { invoke } = await loadTauriCore()
      // This read belongs to the retired account. It bypasses the barrier and
      // contributes only the epoch to the reset. A retry reuses that epoch.
      reset.epoch ??= cfg.epochOf(await cfg.readNative(invoke, reset.outgoingUserId))
      if (pendingReset !== reset)
        return
      await cfg.invokeReset(invoke, reset.epoch)
      if (pendingReset === reset) {
        pendingReset = undefined
        cfg.onResetStatusChange?.(null)
      }
    }
    catch (cause) {
      if (pendingReset !== reset)
        return
      reset.failed = true
      const failure = new Error(cfg.resetRetryMessage, { cause })
      cfg.onResetStatusChange?.(failure)
      throw failure
    }
  }

  async function waitForReset(explicit: boolean): Promise<void> {
    const reset = pendingReset
    if (!reset)
      return
    if (reset.failed && explicit) {
      reset.failed = false
      reset.attempt = performReset(reset)
    }
    await reset.attempt
  }

  async function reset(outgoing: WorkerTrustScope): Promise<void> {
    if (!cfg.isAvailable() || !outgoing.userId)
      return
    // While a reset blocks admission, an intervening identity cannot own a
    // resource in the successor epoch. Every transition during that wait shares
    // the original reset and its captured epoch.
    if (pendingReset) {
      await waitForReset(false)
      return
    }
    const nextReset: PendingSidecarReset<TEpoch> = {
      outgoingUserId: outgoing.userId,
      // An outstanding read can have observed a newer epoch. Take a private
      // snapshot without waiting for a retired account's list queue.
      epoch: scopedReads?.scope === outgoing && !scopedReads.inFlight
        ? scopedReads.epoch
        : undefined,
      failed: false,
      attempt: Promise.resolve(),
    }
    scopedReads = undefined
    pendingReset = nextReset
    nextReset.attempt = performReset(nextReset)
    await nextReset.attempt
  }

  async function list(scope: WorkerTrustScope): Promise<TList> {
    if (!cfg.isAvailable())
      return cfg.emptyListing()
    requireAccount(scope)
    try {
      await waitForReset(false)
      if (cfg.resolveAvailable && !(await cfg.resolveAvailable()))
        return cfg.emptyListing()
      requireAccount(scope)
      const { invoke } = await loadTauriCore()
      return await readScoped(invoke, scope)
    }
    finally {
      requireAccount(scope)
    }
  }

  async function withScopedListing<T>(
    scope: WorkerTrustScope,
    action: (invoke: TauriInvoke, listing: TList, expectedUserId: string) => Promise<T>,
    { retryFailedReset = true } = {},
  ): Promise<T> {
    if (!cfg.isAvailable())
      throw new Error(cfg.unavailableMessage)
    requireAccount(scope)
    try {
      await waitForReset(retryFailedReset)
      if (cfg.resolveAvailable && !(await cfg.resolveAvailable()))
        throw new Error(cfg.unavailableMessage)
      requireAccount(scope)
      const { invoke } = await loadTauriCore()
      const listing = await readScoped(invoke, scope)
      const expectedUserId = requireAccount(scope)
      return await action(invoke, listing, expectedUserId)
    }
    finally {
      requireAccount(scope)
    }
  }

  function clearState(): void {
    scopedReads = undefined
    pendingReset = undefined
  }

  return {
    requireAccount,
    reset,
    retryReset: () => waitForReset(true),
    list,
    withScopedListing,
    clearReads: () => {
      scopedReads = undefined
    },
    clearState,
    resetForTests: clearState,
  }
}

let tunnelResetFailure: DesktopResetFailure = null
let localWorkerResetFailure: DesktopResetFailure = null
const desktopResetListeners = new Set<(failure: DesktopResetFailure) => void>()

function currentDesktopResetFailure(): DesktopResetFailure {
  if (tunnelResetFailure !== null && localWorkerResetFailure !== null) {
    return new Error(
      `${formatErrorMessage(tunnelResetFailure, 'Desktop tunnel cleanup did not finish.')} ${formatErrorMessage(localWorkerResetFailure, 'Desktop local Worker cleanup did not finish.')}`,
    )
  }
  return tunnelResetFailure ?? localWorkerResetFailure
}

function deliverDesktopResetStatus(listener: (failure: DesktopResetFailure) => void, failure: DesktopResetFailure): void {
  try {
    listener(failure)
  }
  catch (err) {
    log.warn('desktop reset status listener failed', err)
  }
}

function broadcastDesktopResetStatus(): void {
  const failure = currentDesktopResetFailure()
  for (const listener of desktopResetListeners)
    deliverDesktopResetStatus(listener, failure)
}

function publishTunnelResetFailure(failure: DesktopResetFailure): void {
  if (tunnelResetFailure === failure)
    return
  tunnelResetFailure = failure
  broadcastDesktopResetStatus()
}

function publishLocalWorkerResetFailure(failure: DesktopResetFailure): void {
  if (localWorkerResetFailure === failure)
    return
  localWorkerResetFailure = failure
  broadcastDesktopResetStatus()
}

function onDesktopResetStatusChange(listener: (failure: DesktopResetFailure) => void): () => void {
  desktopResetListeners.add(listener)
  deliverDesktopResetStatus(listener, currentDesktopResetFailure())
  return () => desktopResetListeners.delete(listener)
}

const DISABLED_LOCAL_WORKER_STATUS: LocalWorkerStatus = {
  instanceId: '',
  enabled: false,
  state: 'disabled',
  workerId: '',
  errorMessage: '',
  resetEpoch: 0,
  refuseWorkerCalls: false,
}

const tunnelSession = createScopedSidecarSession<ListTunnelsResult, string>({
  isAvailable: () => isTauriApp(),
  unavailableMessage: 'Desktop tunnels are available only in LeapMux Desktop.',
  accountChangedMessage: 'The account changed. Open the tunnel action again.',
  resetRetryMessage: 'Retry the tunnel action to finish the desktop tunnel reset.',
  emptyListing: () => ({ tunnels: [], channelEpoch: '' }),
  readNative: async (invoke, expectedUserId) => {
    const result = await invokeSidecar<ListTunnelsResult>(invoke, 'list_tunnels', { expectedUserId })
    if (!result?.channelEpoch || !Array.isArray(result.tunnels))
      throw new Error('Could not read the desktop tunnel session. Try again.')
    return result
  },
  epochOf: listing => listing.channelEpoch,
  invokeReset: async (invoke, channelEpoch) => {
    await invokeSidecar<void>(invoke, 'reset_tunnels', { channelEpoch })
  },
  onResetStatusChange: publishTunnelResetFailure,
})

const localWorkerSession = createScopedSidecarSession<LocalWorkerStatus, number>({
  isAvailable: () => isTauriApp() && !isMobileViewport() && (runtimeStateCache === null || runtimeStateCache.capabilities.localWorker),
  resolveAvailable: async () => {
    if (!isTauriApp() || isMobileViewport())
      return false
    const state = runtimeStateCache ?? await getRuntimeState()
    return state.capabilities.localWorker
  },
  unavailableMessage: 'The local Worker is available only in LeapMux Desktop.',
  accountChangedMessage: 'The account changed. Open the local Worker action again.',
  resetRetryMessage: 'Retry desktop cleanup to finish stopping the local Worker.',
  emptyListing: () => ({ ...DISABLED_LOCAL_WORKER_STATUS }),
  readNative: async (invoke, expectedUserId) => {
    const raw = await invokeSidecar<unknown>(invoke, 'get_local_worker_status', { expectedUserId })
    const status = parseLocalWorkerStatus(raw)
    if (!status)
      throw new Error('Could not read the desktop local Worker session. Try again.')
    return status
  },
  epochOf: status => status.resetEpoch,
  invokeReset: async (invoke, resetEpoch) => {
    const raw = await invokeSidecar<unknown>(invoke, 'reset_local_worker', {
      resetEpoch,
    })
    const record = typeof raw === 'object' && raw !== null
      ? raw as Record<string, unknown>
      : null
    const nextEpoch = parseLocalWorkerResetEpoch(record?.resetEpoch)
    clearLocalWorkerRuntimeState(nextEpoch)
  },
  onResetStatusChange: publishLocalWorkerResetFailure,
})

export interface ReviewedLocalWorkerStop {
  resetEpoch: number
  stopReview: { workerId: string, instanceId: string, reviewId: string }
}

/** The Hub registers this computer as a Worker only after the user proves a factor. */
class LocalWorkerElevationRequiredError extends Error {
  override readonly name = 'LocalWorkerElevationRequiredError'

  constructor() {
    super('Verify your identity to use this computer as a Worker.')
  }
}

type LocalWorkerMutation
  = | { command: 'set_local_worker_enabled', enabled: boolean, target?: never }
    | { command: 'set_local_worker_enabled', target: ReviewedLocalWorkerStop, enabled?: never }
    | { command: 'set_local_worker_refuse_calls', refuseWorkerCalls: boolean }
    | { command: 'reconcile_local_worker' }
    | { command: 'wake_local_worker_reconnect', workerId: string, instanceId: string }

async function mutateLocalWorker(
  scope: WorkerTrustScope,
  mutation: LocalWorkerMutation,
): Promise<LocalWorkerStatus> {
  installLocalWorkerStatusListener()
  const versionBefore = localWorkerStatusVersion
  const target = mutation.command === 'set_local_worker_enabled'
    ? mutation.target
    : undefined
  const changed = 'The local Worker instance changed. Check its status and try again.'
  function requireDisabled(value: LocalWorkerStatus | null) {
    if (!value || value.resetEpoch !== target?.resetEpoch || value.enabled || value.state !== 'disabled' || value.workerId || value.instanceId)
      throw new Error(changed)
  }
  const status = await localWorkerSession.withScopedListing(scope, async (invoke, listing, expectedUserId) => {
    const { command, ...args } = mutation
    if (target) {
      const { workerId, instanceId, reviewId } = target.stopReview
      const capabilities = getCapabilities()
      if (!capabilities.localWorker || capabilities.mode !== 'tauri-desktop-distributed'
        || runtimeStateCache?.shellMode !== 'distributed' || !runtimeStateCache.connected
        || !reviewId.trim() || !workerId.trim() || !instanceId.trim()
        || !Number.isSafeInteger(target.resetEpoch) || target.resetEpoch <= 0) {
        throw new Error(changed)
      }
      function matches(candidate: LocalWorkerStatus | null) {
        return candidate?.enabled && candidate.state === 'connected' && candidate.resetEpoch === target?.resetEpoch
          && candidate.workerId === workerId && candidate.instanceId === instanceId
      }
      if (!matches(listing) || ((localWorkerStatusVersion !== versionBefore || localWorkerStatus()) && !matches(localWorkerStatus())))
        throw new Error(changed)
    }
    function checkIdentity(candidate: LocalWorkerStatus | null): void {
      if (mutation.command !== 'wake_local_worker_reconnect')
        return
      if (!candidate?.enabled || !mutation.workerId.trim() || !mutation.instanceId.trim()
        || candidate.workerId !== mutation.workerId || candidate.instanceId !== mutation.instanceId
        || candidate.resetEpoch !== listing.resetEpoch
        || (candidate.state !== 'reconnecting' && candidate.state !== 'connected')) {
        throw new Error('The local Worker instance changed. Check its status and try again.')
      }
    }
    if (command === 'wake_local_worker_reconnect') {
      checkIdentity(listing)
      const current = localWorkerStatus()
      if (current || versionBefore !== localWorkerStatusVersion)
        checkIdentity(current)
      // A status event can overtake the listing even within one instance.
      const latest = versionBefore === localWorkerStatusVersion
        ? listing
        : current
      if (latest?.state === 'connected')
        return latest
    }
    const raw = await invokeSidecar<unknown>(invoke, command, {
      expectedUserId,
      resetEpoch: listing.resetEpoch,
      ...(target
        ? { enabled: false, stopReview: target.stopReview }
        : args),
    })
    if (command === 'set_local_worker_enabled' && asRecord(raw)?.elevationRequired === true)
      throw new LocalWorkerElevationRequiredError()
    const parsed = parseLocalWorkerStatus(raw)
    if (!parsed)
      throw new Error('Could not read the desktop local Worker session. Try again.')
    checkIdentity(parsed)
    if (target)
      requireDisabled(parsed)
    return parsed
  }, { retryFailedReset: !target && mutation.command !== 'wake_local_worker_reconnect' })
  if (target && localWorkerStatusVersion !== versionBefore) {
    // The final Disabled event can arrive after the joined command reply.
    // Leave the event stream in charge of displayed state.
    const latest = localWorkerStatus()
    if (latest?.state !== 'stopping' || latest.resetEpoch !== target.resetEpoch
      || latest.workerId !== target.stopReview.workerId || latest.instanceId !== target.stopReview.instanceId) {
      requireDisabled(latest)
    }
  }
  if (localWorkerStatusVersion === versionBefore)
    applyLocalWorkerStatus(status)
  return status
}

async function retryDesktopReset(): Promise<void> {
  const results = await Promise.allSettled([
    tunnelSession.retryReset(),
    localWorkerSession.retryReset(),
  ])
  for (const result of results) {
    if (result.status === 'rejected')
      throw result.reason
  }
}

function setWorkerTrustScope(readScope: () => WorkerTrustScope): () => void {
  const dispose = setWorkerTrustScopeReader(readScope)
  return () => {
    dispose()
    tunnelSession.clearReads()
    localWorkerSession.clearReads()
  }
}

export function resetPlatformRuntimeState(): void {
  runtimeStateGen++
  runtimeStateCache = null
  runtimeStateFetch = null
  latestLocalWorkerResetEpoch = 0
  localWorkerRunningState = false
  localWorkerStatusVersion++
  setLocalWorkerIdSignal('')
  setLocalWorkerStatusSignal(null)
  localWorkerSession.clearState()
  publishLocalWorkerResetFailure(null)
}

export async function refreshRuntimeState(): Promise<DesktopRuntimeState> {
  resetPlatformRuntimeState()
  return getRuntimeState()
}

export function resetDesktopBridgeStateForTests(): void {
  resetDesktopSessionBindingsForTests()
  windowTitleGen++
  desiredWindowTitle = undefined
  appliedWindowTitle = undefined
  windowTitleSyncing = false
  notificationClicks = newNotificationClickRouter()
  tunnelSession.resetForTests()
  localWorkerSession.resetForTests()
  sidecarLogListenerGen++
  sidecarLogListening = false
  localWorkerListenerGen++
  localWorkerStatusListening = false
  latestLocalWorkerResetEpoch = 0
  localWorkerRunningState = false
  setLocalWorkerIdSignal('')
  setLocalWorkerStatusSignal(null)
  const hadFailure = tunnelResetFailure !== null || localWorkerResetFailure !== null
  tunnelResetFailure = null
  localWorkerResetFailure = null
  if (hadFailure)
    broadcastDesktopResetStatus()
}

export const platformBridge = {
  getCapabilities,
  getRuntimeState,
  localWorkerId,
  localWorkerStatus,
  fileSaveOpen,
  fileSaveOpenDialog,
  fileSaveWrite,
  fileSaveCommit,
  fileSaveAbort,
  revealInFileManager,
  openExternalUrl,
  async connectSolo(): Promise<ConnectSoloResult> {
    const result = await tauriInvoke<ConnectSoloResult | undefined>('connect_solo')
    if (result?.status === 'already_running')
      return result
    await refreshRuntimeState()
    return { status: 'connected' }
  },
  async connectDistributed(hubUrl: string): Promise<void> {
    await tauriInvoke('connect_distributed', { hubUrl })
    await refreshRuntimeState()
  },
  async startBrowserAuth(kind: BrowserAuthKind): Promise<BrowserAuthStart> {
    // The kind crosses as the proto ordinal the sidecar forwards in
    // StartBrowserAuthRequest.kind. The map is exhaustive over the token
    // union, so a new token is a compile error instead of a wrong kind.
    const protoKind: Record<BrowserAuthKind, ProtoBrowserAuthKind> = {
      'sign-in': ProtoBrowserAuthKind.SIGN_IN,
      'step-up': ProtoBrowserAuthKind.STEP_UP,
    }
    return tauriInvoke<BrowserAuthStart>('start_browser_auth', { kind: protoKind[kind] })
  },
  async cancelBrowserAuth(ceremonyId: string): Promise<void> {
    await tauriInvoke('cancel_browser_auth', { ceremonyId })
  },
  /**
   * One proxied HTTP round trip through the desktop sidecar. The request body
   * crosses the Tauri IPC as the raw invoke body (the `fileSaveWrite`
   * pattern); the method, the path and the proxied headers ride InvokeOptions
   * headers (the `fileSaveOpen` pattern), because the invoke-args slot holds
   * the raw body. The proxied headers are arbitrary Unicode pairs and an
   * invoke header value must stay visible ASCII, so the map rides
   * base64-encoded JSON -- the `filename-b64` pattern.
   *
   * Resolves with raw ProxyHttpResponse protobuf bytes, never a JSON body.
   */
  async proxyHttp(requestId: string, method: string, path: string, headers: Record<string, string>, body: ArrayBuffer | Uint8Array | string | null | undefined): Promise<ArrayBuffer> {
    const bytes = body === null || body === undefined
      ? new Uint8Array(0)
      : typeof body === 'string'
        ? new TextEncoder().encode(body)
        : body
    const response = await tauriInvoke<unknown>('proxy_http', bytes, {
      headers: {
        [TAURI_IPC_HEADER_METHOD]: method,
        [TAURI_IPC_HEADER_PATH]: path,
        [TAURI_IPC_HEADER_HEADERS]: arrayBufferToBase64(JSON.stringify(headers)),
        [TAURI_IPC_HEADER_REQUEST_ID]: requestId,
      },
    })
    const responseBytes = ipcBytes(response)
    if (responseBytes === null)
      throw new Error('native HTTP proxy returned no byte response')
    return responseBytes
  },
  async cancelRequest(requestId: string): Promise<void> {
    await tauriInvoke('cancel_request', { requestId })
  },
  adoptSetupSession: adoptDesktopSessionBinding,
  async endDesktopSession(expectedSessionBinding: string) {
    if (currentDesktopSessionBinding() === expectedSessionBinding)
      retireDesktopSessionBinding(expectedSessionBinding)
    if (!expectedSessionBinding)
      throw new Error('The native session could not be identified')
    return endNativeSession({ expectedSessionBinding }, expectedSessionBinding)
  },
  // The sidecar checks the id before acting on a close. It runs open and
  // close requests on separate goroutines, so a stale close can arrive late.
  async openChannelRelay(relayId: number, receiver: ChannelRelayReceiver): Promise<boolean> {
    return openRelay({ kind: 'channel', receiver }, relayId)
  },
  async sendChannelMessage(relayId: number, data: ArrayBuffer | Uint8Array): Promise<void> {
    await sendRelayMessage('send_channel_message', relayId, data)
  },
  async closeChannelRelay(relayId: number): Promise<void> {
    await tauriInvoke('close_channel_relay', { relayId })
  },
  async openMediaRelay(relayId: number, receiver: ChannelRelayReceiver): Promise<boolean> {
    return openRelay({ kind: 'media', receiver }, relayId)
  },
  async sendMediaMessage(relayId: number, data: ArrayBuffer | Uint8Array): Promise<void> {
    await sendRelayMessage('send_media_message', relayId, data)
  },
  async closeMediaRelay(relayId: number): Promise<void> {
    await tauriInvoke('close_media_relay', { relayId })
  },
  // The Go sidecar opens the user-events WebSocket on behalf of the
  // webview. Each attempt replaces the prior subscription so the Hub sends
  // a fresh bootstrap. The sidecar uses relayId to reject superseded opens.
  async openUserEventsRelay(
    relayId: number,
    receiver: RelayReceiver,
    workspaceIds: string[] = [],
    opts?: { clientId?: string | null, layoutSync?: string } | null,
  ): Promise<boolean> {
    return openRelay({ kind: 'userEvents', receiver }, relayId, {
      workspaceIds,
      clientId: opts?.clientId || null,
      layoutSync: opts?.layoutSync ?? null,
    })
  },
  async closeUserEventsRelay(relayId: number): Promise<void> {
    await tauriInvoke('close_userevents_relay', { relayId })
  },
  async getStartupInfo(): Promise<StartupInfo> {
    const wire = await tauriInvoke<StartupInfoWire>('get_startup_info')
    return {
      config: wire.config,
      buildInfo: {
        version: wire.build_info.version,
        commitHash: wire.build_info.commit_hash,
        commitTime: wire.build_info.commit_time,
        buildTime: wire.build_info.build_time,
        branch: wire.build_info.branch,
      },
      // A value this build does not know narrows to `normal`, which shows the
      // window. Failing towards a VISIBLE window is the only safe direction:
      // the alternative leaves an app the user cannot reach.
      launchVisibility: parseLaunchVisibility(wire.launch_visibility),
    }
  },
  async launcherPermissions(request: { enabled?: boolean, openPane?: 'recording' | 'control', connectAfterRestart?: boolean, verifyScreen?: boolean } = {}) {
    return tauriInvoke<{
      enabled: boolean
      recording: boolean
      control: boolean
      file_steps: string[]
      recording_steps: string[]
      control_steps: string[]
      password: string
      file_password: string
      direct_access: string
      problem: string
    }>('launcher_permissions', request)
  },
  async checkFullDiskAccess(): Promise<boolean> {
    if (!isTauriApp() || !getCapabilities().systemPermissions)
      return true
    return tauriInvoke('check_full_disk_access')
  },
  async openNoticeWindow(): Promise<void> {
    await tauriInvoke('open_notice_window')
  },
  /** The path of the log file of this start of the app, or null when it could not write one. */
  async getDesktopLogFile(): Promise<string | null> {
    return tauriInvoke<string | null>('get_desktop_log_file')
  },
  /** Opens the folder of the log files in the file manager. */
  async openDesktopLogFolder(): Promise<void> {
    await tauriInvoke('open_desktop_log_folder')
  },
  /** Highest relay IDs currently held by the Desktop shell's relay fences, or null outside Desktop. */
  async getRelaySeqFloors(): Promise<RelaySeqFloors | null> {
    if (!isTauriApp())
      return null
    const raw = await tauriInvoke<unknown>('get_relay_seq_floors')
    const record = asRecord(raw)
    if (!record)
      return null
    const channel = typeof record.channel === 'number' && Number.isSafeInteger(record.channel) && record.channel >= 0
      ? record.channel
      : 0
    const media = typeof record.media === 'number' && Number.isSafeInteger(record.media) && record.media >= 0
      ? record.media
      : 0
    const userEvents = typeof record.userEvents === 'number' && Number.isSafeInteger(record.userEvents) && record.userEvents >= 0
      ? record.userEvents
      : 0
    return { channel, media, userEvents }
  },
  async openFullDiskAccessSettings(): Promise<void> {
    await tauriInvoke('open_full_disk_access_settings')
  },
  async restart(): Promise<void> {
    await tauriInvoke('restart_app')
  },
  async switchMode(switchId?: number): Promise<void> {
    await tauriInvoke('switch_mode', switchId !== undefined && switchId > 0
      ? { switchId }
      : undefined)
    await refreshRuntimeState()
  },
  async beginSwitchMode(): Promise<SwitchModeStartResult> {
    if (!isTauriApp())
      return { kind: 'proceed', switchId: 0 }
    try {
      const raw = await tauriInvoke<unknown>('begin_switch_mode')
      return parseSwitchModeStartResult(raw)
    }
    catch (err) {
      log.warn('begin_switch_mode failed', err)
      return { kind: 'blocked' }
    }
  },
  async resolveSwitchModeConfirmation(promptId: number, confirm: boolean): Promise<number | null> {
    if (!isTauriApp()) {
      return confirm
        ? 0
        : null
    }
    try {
      const raw = await tauriInvoke<unknown>('resolve_switch_mode_confirmation', { promptId, confirm })
      return normalizePositiveId(raw)
    }
    catch (err) {
      log.warn('resolve_switch_mode_confirmation failed', err)
      return null
    }
  },
  async cancelSwitchMode(switchId: number): Promise<void> {
    if (!isTauriApp() || switchId <= 0)
      return
    try {
      await tauriInvoke('cancel_switch_mode', { switchId })
    }
    catch (err) {
      log.warn('cancel_switch_mode failed', err)
    }
  },
  async ackQuitConfirmation(promptId: number): Promise<boolean> {
    if (!isTauriApp())
      return false
    try {
      const result = await tauriInvoke<unknown>('ack_quit_confirmation', { promptId })
      return result === true
    }
    catch (err) {
      log.warn('ack_quit_confirmation failed', err)
      return false
    }
  },
  async resolveQuitConfirmation(promptId: number, confirm: boolean): Promise<void> {
    if (!isTauriApp())
      return
    try {
      await tauriInvoke('resolve_quit_confirmation', { promptId, confirm })
    }
    catch (err) {
      log.warn('resolve_quit_confirmation failed', err)
    }
  },
  onQuitConfirmation(callback: (event: QuitConfirmEvent) => void): Promise<() => void> {
    return subscribeParsedEvent(this.onEvent.bind(this), TAURI_EVENT_APP_CONFIRM_QUIT, parseQuitConfirmEvent, callback)
  },
  setWorkerTrustScope,
  onDesktopResetStatusChange,
  resetTunnels: (outgoing: WorkerTrustScope) => tunnelSession.reset(outgoing),
  retryDesktopReset,
  createTunnel(config: TunnelConfig, scope: WorkerTrustScope, resolveTrust: () => Promise<string>): Promise<CreateTunnelResult> {
    return tunnelSession.withScopedListing(scope, async (invoke, { channelEpoch }) => {
      const expectedWorkerKeysHex = await resolveTrust()
      const expectedUserId = tunnelSession.requireAccount(scope)
      if (!expectedWorkerKeysHex)
        throw new Error('Could not read a verified Worker key. Try again.')
      const result = await invokeSidecar<CreateTunnelResult>(invoke, 'create_tunnel', {
        config: {
          ...config,
          expectedWorkerKeysHex,
          expectedUserId,
          channelEpoch,
        },
      })
      if (result.kind === 'bindFailure'
        && result.bindFailure.reason !== TunnelBindFailureReason.ADDRESS_IN_USE
        && result.bindFailure.reason !== TunnelBindFailureReason.ADDRESS_UNAVAILABLE) {
        throw new Error('The desktop returned an unknown tunnel bind failure.')
      }
      return result
    })
  },
  deleteTunnel(tunnelId: string, scope: WorkerTrustScope): Promise<void> {
    return tunnelSession.withScopedListing(scope, async (invoke, { channelEpoch }) => {
      await invokeSidecar<void>(invoke, 'delete_tunnel', {
        tunnelId,
        channelEpoch,
        expectedUserId: tunnelSession.requireAccount(scope),
      })
    })
  },
  deleteTunnels(workerId: string, scope: WorkerTrustScope): Promise<PromiseSettledResult<void>[]> {
    return tunnelSession.withScopedListing(scope, (invoke, { tunnels, channelEpoch }) => {
      const expectedUserId = tunnelSession.requireAccount(scope)
      return Promise.allSettled(tunnels
        .filter(tunnel => tunnel.workerId === workerId)
        .map(tunnel => invokeSidecar<void>(invoke, 'delete_tunnel', {
          tunnelId: tunnel.id,
          channelEpoch,
          expectedUserId,
        })))
    })
  },
  listTunnels(scope: WorkerTrustScope): Promise<ListTunnelsResult> {
    return tunnelSession.list(scope)
  },
  resetLocalWorker: (outgoing: WorkerTrustScope) => localWorkerSession.reset(outgoing),
  async getLocalWorkerStatus(scope: WorkerTrustScope): Promise<LocalWorkerStatus> {
    installLocalWorkerStatusListener()
    const versionBefore = localWorkerStatusVersion
    const status = await localWorkerSession.list(scope)
    if (status.resetEpoch > 0 && localWorkerStatusVersion === versionBefore)
      applyLocalWorkerStatus(status)
    return status
  },
  stopReviewedLocalWorker(scope: WorkerTrustScope, target: ReviewedLocalWorkerStop): Promise<LocalWorkerStatus> {
    return mutateLocalWorker(scope, { command: 'set_local_worker_enabled', target })
  },
  /**
   * Turn the local Worker on or off.
   *
   * The app outside the webview registers the Worker, so `elevationInterceptor` never sees
   * the refusal of the Hub. This applies its rule: open the step-up prompt, then send the
   * refused request again, once.
   */
  async setLocalWorkerEnabled(scope: WorkerTrustScope, enabled: boolean): Promise<LocalWorkerStatus> {
    const request = () => mutateLocalWorker(scope, { command: 'set_local_worker_enabled', enabled })
    try {
      return await request()
    }
    catch (err) {
      if (!(err instanceof LocalWorkerElevationRequiredError) || !await promptForElevation())
        throw err
      return request()
    }
  },
  /**
   * Store whether the local Worker refuses the agents and terminals on the user's other
   * Workers. A running local Worker applies the change without a restart, and the Hub
   * takes no part in it, so this needs neither a confirmation nor a step-up.
   */
  setLocalWorkerRefuseCalls(scope: WorkerTrustScope, refuseWorkerCalls: boolean): Promise<LocalWorkerStatus> {
    return mutateLocalWorker(scope, { command: 'set_local_worker_refuse_calls', refuseWorkerCalls })
  },
  reconcileLocalWorker(scope: WorkerTrustScope): Promise<LocalWorkerStatus> {
    return mutateLocalWorker(scope, { command: 'reconcile_local_worker' })
  },
  wakeLocalWorkerReconnect(scope: WorkerTrustScope, workerId: string, instanceId: string): Promise<LocalWorkerStatus> {
    return mutateLocalWorker(scope, { command: 'wake_local_worker_reconnect', workerId, instanceId })
  },
  async inspectLocalBusyWork(): Promise<LocalBusyWork> {
    if (!isTauriApp())
      return noBusyWork()
    try {
      const raw = await tauriInvoke<unknown>('inspect_local_busy_work')
      return normalizeLocalBusyWork(raw)
    }
    catch (err) {
      log.warn('inspect_local_busy_work failed', err)
      return noBusyWork()
    }
  },
  async listExternalApps(refresh = false): Promise<ExternalApp[]> {
    if (!isTauriApp())
      return []
    return (await tauriInvoke<ExternalApp[]>('list_external_apps', { refresh })) ?? []
  },
  async openInExternalApp(appId: string, path: string): Promise<void> {
    await tauriInvoke('open_in_external_app', { appId, path })
  },
  async beginSshSignIn(request: BeginSshSignInRequest): Promise<BeginSshSignInResult> {
    if (!isSshSignInAction(request.action))
      throw new Error(`Invalid SSH sign-in action: ${String(request.action)}`)
    return tauriInvoke<BeginSshSignInResult>('begin_ssh_sign_in', { request })
  },
  async cancelSshSignIn(grantId: string, closeParkedTest = false): Promise<void> {
    await tauriInvoke('cancel_ssh_sign_in', { grantId, closeParkedTest })
  },
  async respondSshAuthPrompt(request: RespondSshAuthPromptRequest): Promise<void> {
    await tauriInvoke('respond_ssh_auth_prompt', { request })
  },
  async getSshAuthSettings(refreshDiagnostics = false): Promise<SshAuthSettingsState> {
    return parseSshAuthSettingsState(await tauriInvoke<unknown>('get_ssh_auth_settings', { refreshDiagnostics }))
  },
  async updateSshAuthSettings(settings: SshAuthSettings): Promise<SshAuthSettingsState> {
    return parseSshAuthSettingsState(await tauriInvoke<unknown>('update_ssh_auth_settings', { settings }))
  },
  async lockSshCredentials(): Promise<SshAuthDiagnostics> {
    return requireSshAuthDiagnostics(await tauriInvoke<unknown>('lock_ssh_credentials'))
  },
  async forgetSshHostCredentials(hostId: string): Promise<SshAuthDiagnostics> {
    return requireSshAuthDiagnostics(await tauriInvoke<unknown>('forget_ssh_host_credentials', { hostId }))
  },
  async openSshConfig(): Promise<void> {
    await tauriInvoke('open_ssh_config')
  },
  onSshAuthPrompt(callback: (event: SshAuthPromptEvent) => void): Promise<() => void> {
    return subscribeParsedEvent(this.onEvent.bind(this), TAURI_EVENT_SSH_AUTH_PROMPT, parseSshAuthPromptEvent, callback)
  },
  onSshAuthPromptClosed(callback: (event: SshAuthPromptClosedEvent) => void): Promise<() => void> {
    return subscribeParsedEvent(this.onEvent.bind(this), TAURI_EVENT_SSH_AUTH_PROMPT_CLOSED, parseSshAuthPromptClosedEvent, callback)
  },
  onSshAuthStateChanged(callback: (diagnostics: SshAuthDiagnostics) => void): Promise<() => void> {
    return subscribeParsedEvent(this.onEvent.bind(this), TAURI_EVENT_SSH_AUTH_STATE_CHANGED, parseSshAuthDiagnostics, callback)
  },
  async onEvent(event: string, callback: (...args: unknown[]) => void): Promise<() => void> {
    if (!isTauriApp())
      return () => {}
    const { listen } = await loadTauriEvents()
    return listen(event, payload => callback(payload.payload))
  },
  async requestNotificationPermission(): Promise<boolean> {
    if (!isTauriApp())
      return false
    const { isPermissionGranted, requestPermission } = await loadTauriNotification()
    if (await isPermissionGranted())
      return true
    const result = await requestPermission()
    return result === 'granted'
  },
  async showNotification(notification: DesktopAppNotification): Promise<void> {
    if (!isTauriApp())
      return
    const { isPermissionGranted, sendNotification } = await loadTauriNotification()
    if (!(await isPermissionGranted()))
      throw new Error('notification permission denied')
    const id = notification.open
      ? await notificationClicks.register(notification.open)
      : undefined
    sendNotification({
      title: notification.title,
      body: notification.body,
      ...(id === undefined
        ? {}
        : { id }),
    })
  },
}

interface RelayClosePayload {
  code: number
  reason: string
  wasClean: boolean
}

type RelayMessage = ArrayBuffer | RelayClosePayload

function ipcBytes(payload: unknown): ArrayBuffer | null {
  if (payload instanceof ArrayBuffer)
    return payload
  if (ArrayBuffer.isView(payload)) {
    if (payload.byteOffset === 0 && payload.byteLength === payload.buffer.byteLength && payload.buffer instanceof ArrayBuffer)
      return payload.buffer
    const view = new Uint8Array(payload.buffer, payload.byteOffset, payload.byteLength)
    return new Uint8Array(view).buffer
  }
  if (!Array.isArray(payload))
    return null
  const bytes = new Uint8Array(payload.length)
  for (let index = 0; index < payload.length; index++) {
    const value = payload[index]
    if (!Number.isInteger(value) || value < 0 || value > 255)
      throw new Error('native IPC byte array contains an invalid value')
    bytes[index] = value
  }
  return bytes.buffer
}

export interface RelayReceiver {
  isAbandoned: () => boolean
  onMessage: (message: RelayMessage) => void
}

/** The receiver of the control relay or the media relay, each of which carries many channels. */
export interface ChannelRelayReceiver extends RelayReceiver {
  /**
   * The native relay shed this channel because the renderer fell behind: it
   * dropped the channel's queued frames, and drops its later ones. The relay
   * itself stays open for every other channel.
   */
  onChannelOverflow: (channelId: string) => void
}

type NativeRelay
  = | { kind: 'channel', receiver: ChannelRelayReceiver }
    | { kind: 'media', receiver: ChannelRelayReceiver }
    | { kind: 'userEvents', receiver: RelayReceiver }

interface NativeRelayCommands {
  open: string
  read: string
  /** The items of one read, in cursor order. */
  decodeRead: (bytes: Uint8Array) => RelayReadResponse[]
}

const decodeSingleRead = (bytes: Uint8Array): RelayReadResponse[] => [fromBinary(RelayReadResponseSchema, bytes)]

const NATIVE_RELAY_COMMANDS: Record<NativeRelay['kind'], NativeRelayCommands> = {
  channel: { open: 'open_channel_relay', read: 'read_channel_relay', decodeRead: decodeSingleRead },
  media: {
    open: 'open_media_relay',
    read: 'read_media_relay_batch',
    decodeRead: bytes => fromBinary(RelayReadBatchResponseSchema, bytes).items,
  },
  userEvents: { open: 'open_userevents_relay', read: 'read_userevents_relay', decodeRead: decodeSingleRead },
}

async function openRelay(
  relay: NativeRelay,
  relayId: number,
  args?: Record<string, unknown>,
): Promise<boolean> {
  const { invoke } = await loadTauriCore()
  if (relay.receiver.isAbandoned())
    return false

  await invoke(NATIVE_RELAY_COMMANDS[relay.kind].open, { ...args, relayId })
  void pumpRelay(relay, relayId, invoke)
  return true
}

/** Send one frame as the raw body of a relay command, which needs no base64 copy. */
async function sendRelayMessage(command: string, relayId: number, data: ArrayBuffer | Uint8Array): Promise<void> {
  await tauriInvoke(command, data, {
    headers: {
      [TAURI_IPC_HEADER_RELAY_ID]: String(relayId),
      [TAURI_IPC_HEADER_REQUEST_ID]: crypto.randomUUID(),
    },
  })
}

function relayBytesToBuffer(data: Uint8Array): ArrayBuffer {
  return data.byteOffset === 0 && data.byteLength === data.buffer.byteLength && data.buffer instanceof ArrayBuffer
    ? data.buffer
    : data.buffer.slice(data.byteOffset, data.byteOffset + data.byteLength) as ArrayBuffer
}

/**
 * Read a native relay until it closes or its receiver abandons it, and hand each
 * item to the receiver in cursor order. A failed read, or a reply that breaks the
 * protocol, reaches the receiver as a close with 1006.
 */
async function pumpRelay(
  relay: NativeRelay,
  relayId: number,
  invoke: <T>(command: string, args?: Record<string, unknown>) => Promise<T>,
): Promise<void> {
  const { receiver } = relay
  const { read, decodeRead } = NATIVE_RELAY_COMMANDS[relay.kind]
  let cursor = 0n
  try {
    while (!receiver.isAbandoned()) {
      const payload = await invoke<unknown>(read, {
        relayId,
        afterCursor: cursor.toString(),
      })
      const bytes = ipcBytes(payload)
      if (bytes === null)
        throw new Error('native relay read returned no byte response')
      const deliveries = decodeRead(new Uint8Array(bytes))
      if (deliveries.length === 0)
        throw new Error('native relay read returned no items')
      for (const { cursor: next, item } of deliveries) {
        // An earlier item of the batch can make the receiver abandon the relay.
        if (receiver.isAbandoned())
          return
        if (next <= cursor)
          throw new Error('native relay cursor did not advance')
        cursor = next
        if (item.case === 'data') {
          receiver.onMessage(relayBytesToBuffer(item.value))
          continue
        }
        if (item.case === 'channelOverflow') {
          // Only the control and media relays carry channels. A shed on the
          // user-events relay is a protocol error, which closes it like any other.
          if (relay.kind === 'userEvents')
            throw new Error('native relay shed a channel on a relay that carries none')
          relay.receiver.onChannelOverflow(item.value)
          continue
        }
        if (item.case === 'close') {
          receiver.onMessage({
            code: item.value.code,
            reason: item.value.reason,
            wasClean: item.value.wasClean,
          })
          return
        }
        throw new Error('native relay read returned no item')
      }
    }
  }
  catch (err) {
    if (!receiver.isAbandoned()) {
      receiver.onMessage({
        code: 1006,
        reason: String(err),
        wasClean: false,
      })
    }
  }
}

export function parseRelayClosePayload(payload: unknown): RelayClosePayload {
  const close = payload as Partial<RelayClosePayload> | null
  return {
    code: typeof close?.code === 'number'
      ? close.code
      : 1006,
    reason: typeof close?.reason === 'string'
      ? close.reason
      : '',
    wasClean: close?.wasClean === true,
  }
}

async function cancellableNativeRequest<T>(start: (id: string) => Promise<T>, signal?: AbortSignal): Promise<T> {
  signal?.throwIfAborted()
  const requestId = crypto.randomUUID()
  let onAbort: (() => void) | undefined
  let pending = start(requestId)
  if (signal) {
    const aborted = new Promise<never>((_, reject) => {
      onAbort = () => {
        void platformBridge.cancelRequest(requestId).catch((err: unknown) => log.warn('native request cancellation failed', err))
        reject(new DOMException('The operation was aborted.', 'AbortError'))
      }
      signal.addEventListener('abort', onAbort)
    })
    pending = Promise.race([pending, aborted])
  }
  try {
    return await pending
  }
  finally {
    if (onAbort)
      signal?.removeEventListener('abort', onAbort)
  }
}

/**
 * desktopFetch is the unary-only ConnectRPC transport for the desktop
 * sidecar. The user-event subscription is not an RPC — it lives on the
 * `/ws/userevents` WebSocket endpoint (see
 * `frontend/src/components/shell/useUserEvents.ts`). WebSocket
 * negotiates Upgrade and bypasses HTTP/1.1 chunked-stream buffering
 * hazards (corporate proxies, Tauri's buffered fetch), which is why
 * the previous streaming RPC was retired.
 */
export const desktopFetch: typeof globalThis.fetch = async (input, init) => {
  const url = typeof input === 'string'
    ? input
    : (input as Request).url
  const method = init?.method ?? 'POST'
  const headers = Object.fromEntries(new Headers(init?.headers).entries())
  // The body crosses as the raw invoke body, not base64 (see proxyHttp).
  const body = (init?.body ?? null) as ArrayBuffer | Uint8Array | string | null
  const parsed = new URL(url)
  const path = parsed.pathname + parsed.search

  // The request id correlates cancellation across the renderer, Rust shell and
  // Go sidecar. The listener is removed as soon as either side settles, so a
  // late abort cannot cancel a call that already has its answer.
  const signal = init?.signal ?? undefined
  if (signal?.aborted)
    throw new DOMException('The operation was aborted.', 'AbortError')
  const envelope = await cancellableNativeRequest(id => platformBridge.proxyHttp(id, method, path, headers, body), signal)
  const resp = decodeProxyResponse(envelope)
  const responseHeaders = new Headers()
  for (const [name, values] of Object.entries(resp.headers)) {
    if (name.toLowerCase() !== DESKTOP_SESSION_HEADER) {
      for (const value of values)
        responseHeaders.append(name, value)
    }
  }
  if (resp.sessionBinding)
    responseHeaders.set(DESKTOP_SESSION_HEADER, resp.sessionBinding)
  const responseBody = resp.status === 204 || resp.status === 205 || resp.status === 304
    ? null
    : resp.body
  return new Response(responseBody, {
    status: resp.status,
    headers: responseHeaders,
  })
}
