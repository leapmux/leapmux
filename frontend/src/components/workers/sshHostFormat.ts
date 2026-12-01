import type { ManagedSshHost } from '~/api/sshHosts'
import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import { workerClient } from '~/api/clients'
import { SshErrorCode, SshHostStage, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { isLocalWorker } from '~/lib/workerLocality'

const SSH_SCHEME_RE = /^ssh:\/\//i
const HOST_PORT_RE = /^(?:\[([^\]]+)\]|([^:]+)):(\d+)$/
const BRACKETED_HOST_RE = /^\[([^\]]+)\]$/
const SAFE_HOST_TOKEN_RE = /^[\w.:\-[\]]+$/

export const SSH_CONNECT_PREFIX = '__ssh_connect__:'
export const HUB_WORKER_ONLINE_TIMEOUT_MS = 30_000
export const HUB_WORKER_ONLINE_POLL_MS = 500

export interface SshEndpointFields {
  target?: string
  user?: string
  port?: number
}

/** An online Worker with SSH host management enabled (`sshHostsEnabled === true`). */
export interface SshGatewayWorker {
  id: string
  name: string
  isLocal?: boolean
}

/**
 * Bundled SSH host lifecycle callbacks threaded from `useWorkerSection`
 * through the sidebar shell down to `WorkerSectionContent` and
 * `WorkerContextMenu`.
 */
export interface SshHostActions {
  onOpenConnect: () => void
  onConnect: (entry: ManagedSshHost) => void
  onDisconnect: (entry: ManagedSshHost) => void
  onEdit: (entry: ManagedSshHost) => void
  onRemove: (entry: ManagedSshHost) => void
  onVerifyKey: (entry: ManagedSshHost) => void
}

/** Resolves a display name for a gateway Worker from `workerInfoStore`, falling back to its ID. */
export function resolveGatewayName(
  gatewayWorkerId: string,
  workerInfo: (id: string) => WorkerInfo | null,
): string {
  return workerInfo(gatewayWorkerId)?.name || gatewayWorkerId
}

/** Formats a gateway option label for the picker (`Name (local)` for the local Worker). */
export function formatGatewayOptionLabel(gw: SshGatewayWorker): string {
  return gw.isLocal
    ? `${gw.name} (local)`
    : gw.name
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
  const localWorkerId = locality?.localWorkerId ?? ''
  const local: SshGatewayWorker[] = []
  const remote: SshGatewayWorker[] = []
  for (const w of workers) {
    if (!w.online)
      continue
    const info = workerInfo(w.id)
    if (info?.sshHostsEnabled !== true)
      continue
    const isLocal = isLocalWorker(workers, w.id, localSolo, localWorkerId)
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

export function encodeManagedSshHostMenuValue(gatewayWorkerId: string, hostId: string): string {
  return `${SSH_CONNECT_PREFIX}${encodeURIComponent(gatewayWorkerId)}:${encodeURIComponent(hostId)}`
}

export function decodeManagedSshHostMenuValue(value: string): { gatewayWorkerId: string, hostId: string } | null {
  if (!value.startsWith(SSH_CONNECT_PREFIX))
    return null
  const rest = value.slice(SSH_CONNECT_PREFIX.length)
  const sep = rest.indexOf(':')
  if (sep <= 0 || sep === rest.length - 1)
    return null
  try {
    return {
      gatewayWorkerId: decodeURIComponent(rest.slice(0, sep)),
      hostId: decodeURIComponent(rest.slice(sep + 1)),
    }
  }
  catch {
    return null
  }
}

export interface WaitForHubWorkerOnlineOptions {
  signal?: AbortSignal
  isKnownOnline?: (workerId: string) => boolean
  getWorker?: (workerId: string) => Promise<{ worker?: { online?: boolean } }>
  registerWake?: (wake: () => void) => (() => void) | void
  timeoutMs?: number
  pollIntervalMs?: number
}

function waitAbortable(ms: number, signal?: AbortSignal, registerWake?: (wake: () => void) => (() => void) | void): Promise<void> {
  if (ms <= 0 || signal?.aborted)
    return Promise.resolve()
  return new Promise((resolve) => {
    let settled = false
    let unwake: (() => void) | void
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = () => {
      if (settled)
        return
      settled = true
      if (timer !== undefined)
        clearTimeout(timer)
      signal?.removeEventListener('abort', finish)
      if (typeof unwake === 'function')
        unwake()
      resolve()
    }
    timer = setTimeout(finish, ms)
    signal?.addEventListener('abort', finish, { once: true })
    if (registerWake)
      unwake = registerWake(finish)
  })
}

/**
 * Waits up to `timeoutMs` (default 30s) for `workerId` to report `online: true`
 * on the Hub, checking `isKnownOnline` first and polling `workerClient.getWorker`.
 * Returns `true` once online, or `false` on abort or timeout.
 */
export async function waitForHubWorkerOnline(
  workerId: string,
  opts: WaitForHubWorkerOnlineOptions = {},
): Promise<boolean> {
  if (!workerId || opts.signal?.aborted)
    return false
  if (opts.isKnownOnline?.(workerId))
    return true

  const getWorker = opts.getWorker ?? ((id: string) => workerClient.getWorker({ workerId: id }))
  const timeoutMs = opts.timeoutMs ?? HUB_WORKER_ONLINE_TIMEOUT_MS
  const pollIntervalMs = opts.pollIntervalMs ?? HUB_WORKER_ONLINE_POLL_MS
  const deadline = Date.now() + timeoutMs

  while (!opts.signal?.aborted) {
    if (opts.isKnownOnline?.(workerId))
      return true
    try {
      const resp = await getWorker(workerId)
      if (opts.signal?.aborted)
        return false
      if (resp.worker?.online)
        return true
    }
    catch {
      // Transient lookup error; keep polling until the deadline expires.
      if (opts.signal?.aborted)
        return false
    }
    const remaining = deadline - Date.now()
    if (remaining <= 0)
      return false
    await waitAbortable(Math.min(pollIntervalMs, remaining), opts.signal, opts.registerWake)
  }
  return false
}

/**
 * Formats an SSH target together with optional override user and port into a
 * single human-readable `[user@]host[:port]` summary. Handles `ssh://` URLs,
 * bracketed or bare IPv6 literals, and explicit ports without dropping them.
 */
export function formatSshEndpoint(fields: SshEndpointFields | undefined, fallback = ''): string {
  let raw = fields?.target?.trim() ?? ''
  if (!raw)
    return fallback

  const hasScheme = SSH_SCHEME_RE.test(raw)
  if (hasScheme) {
    raw = raw.replace(SSH_SCHEME_RE, '')
    const slashIdx = raw.indexOf('/')
    if (slashIdx >= 0)
      raw = raw.slice(0, slashIdx)
  }

  let targetUser = ''
  let hostPort = raw
  const atIdx = raw.lastIndexOf('@')
  if (atIdx >= 0) {
    targetUser = raw.slice(0, atIdx)
    hostPort = raw.slice(atIdx + 1)
  }

  let host = hostPort
  let targetPort = ''
  let isIPv6 = false

  const hpMatch = HOST_PORT_RE.exec(hostPort)
  if (hpMatch) {
    if (hpMatch[1] !== undefined) {
      host = `[${hpMatch[1]}]`
      isIPv6 = true
    }
    else {
      host = hpMatch[2]!
    }
    targetPort = hpMatch[3]!
  }
  else {
    const bracketMatch = BRACKETED_HOST_RE.exec(hostPort)
    if (bracketMatch) {
      host = `[${bracketMatch[1]!}]`
      isIPv6 = true
    }
    else {
      isIPv6 = hostPort.includes(':')
    }
  }

  const effectiveUser = targetUser || fields?.user?.trim() || ''
  const overridePort = fields?.port && fields.port > 0
    ? String(fields.port)
    : ''
  const effectivePort = targetPort || overridePort
  const formattedHost = effectivePort && isIPv6 && !host.startsWith('[')
    ? `[${host}]`
    : host

  return `${effectiveUser
    ? `${effectiveUser}@`
    : ''}${formattedHost}${effectivePort
    ? `:${effectivePort}`
    : ''}`
}

export function formatSshTargetSummary(host: SshHost): string {
  const cfg = host.config
  if (!cfg)
    return host.id
  return formatSshEndpoint({
    target: cfg.target,
    user: cfg.user,
    port: cfg.port,
  }, host.id)
}

export function sshHostDisplayName(host: SshHost): string {
  return host.config?.displayName || host.config?.target || host.id
}

export function isSshHostKeyError(host: SshHost): boolean {
  const code = host.status?.errorCode
  return code === SshErrorCode.HOST_KEY_UNKNOWN || code === SshErrorCode.HOST_KEY_CHANGED
}

export function isSshInProgress(host: SshHost): boolean {
  const state = host.status?.state
  return state === SshHostState.CONNECTING || state === SshHostState.RECONNECTING
}

const SSH_HOST_STAGE_LABELS: Record<SshHostStage, string> = {
  [SshHostStage.UNSPECIFIED]: '',
  [SshHostStage.PROBING]: 'Probing remote host...',
  [SshHostStage.CHECKING_BINARY]: 'Checking remote LeapMux binary...',
  [SshHostStage.UPLOADING_BINARY]: 'Uploading LeapMux...',
  [SshHostStage.DOWNLOADING_BINARY]: 'Downloading LeapMux...',
  [SshHostStage.REGISTERING]: 'Registering remote worker...',
  [SshHostStage.STARTING_WORKER]: 'Starting remote worker...',
  [SshHostStage.CONNECTING_CHANNEL]: 'Connecting to remote worker...',
  [SshHostStage.READY]: 'Ready',
  [SshHostStage.RECONNECTING]: 'Reconnecting...',
  [SshHostStage.WORKER_DELETED]: 'Worker removed',
}

export function sshHostStageLabel(stage: SshHostStage | undefined): string {
  if (stage === undefined)
    return ''
  return SSH_HOST_STAGE_LABELS[stage] ?? ''
}

export function formatSshProgress(host: SshHost | undefined, fallback = 'Connecting...'): string {
  const status = host?.status
  if (!status)
    return fallback
  const base = status.stageDetail || sshHostStageLabel(status.stage) || (status.state === SshHostState.RECONNECTING
    ? 'Reconnecting...'
    : fallback)
  if (status.progressPercent > 0 && status.progressPercent < 100 && !base.includes('%'))
    return `${base} (${status.progressPercent}%)`
  return base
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

function formatKeygenArg(entry: string): string {
  const trimmed = entry.trim()
  if (!trimmed)
    return 'ssh-keygen -R <host>'
  const needsQuoting = trimmed.includes('[') || !SAFE_HOST_TOKEN_RE.test(trimmed)
  if (!needsQuoting)
    return `ssh-keygen -R ${trimmed}`
  return `ssh-keygen -R '${trimmed.replaceAll('\'', '\'\\\'\'')}'`
}

/**
 * Formats an `ssh-keygen -R <entry>` command for a backend-resolved OpenSSH
 * `known_hosts` host token verbatim (e.g. `[10.0.0.42]:2222` or `HostKeyAlias`),
 * preserving brackets and shell-quoting when needed.
 */
export function formatKeygenRemoveEntry(entry: string): string {
  return formatKeygenArg(entry)
}

/**
 * Formats an `ssh-keygen -R <entry>` command for a host endpoint, stripping any
 * `ssh://` scheme (case-insensitively) or `user@` prefix, unwrapping portless
 * bracketed IPv6 literals, and bracketing non-22 ports the way OpenSSH stores
 * them in `known_hosts`.
 */
export function formatKeygenRemoveCommand(hostEndpoint: string): string {
  let raw = hostEndpoint.trim().replace(SSH_SCHEME_RE, '')
  const slashIdx = raw.indexOf('/')
  if (slashIdx >= 0)
    raw = raw.slice(0, slashIdx)
  const atIdx = raw.lastIndexOf('@')
  if (atIdx >= 0)
    raw = raw.slice(atIdx + 1)

  let entry = raw
  const hpMatch = HOST_PORT_RE.exec(raw)
  if (hpMatch) {
    const host = hpMatch[1] ?? hpMatch[2]!
    const port = Number.parseInt(hpMatch[3]!, 10)
    entry = port === 22
      ? host
      : `[${host}]:${port}`
  }
  else {
    const bracketMatch = BRACKETED_HOST_RE.exec(raw)
    if (bracketMatch)
      entry = bracketMatch[1]!
  }

  return formatKeygenArg(entry)
}
