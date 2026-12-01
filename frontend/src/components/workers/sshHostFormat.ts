import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import { SshErrorCode, SshHostStage, SshHostState } from '~/generated/proto/leapmux/v1/ssh_types_pb'

const SSH_SCHEME_RE = /^ssh:\/\//i
const HOST_PORT_RE = /^(?:\[([^\]]+)\]|([^:]+)):(\d+)$/
const BRACKETED_HOST_RE = /^\[([^\]]+)\]$/
const SAFE_HOST_TOKEN_RE = /^[\w.:\-[\]]+$/

export interface SshEndpointFields {
  target?: string
  user?: string
  port?: number
}

/**
 * Bundled SSH host lifecycle callbacks threaded from `useWorkerSection`
 * through the sidebar shell down to `WorkerSectionContent` and
 * `WorkerContextMenu`.
 */
export interface SshHostActions {
  onOpenConnect: () => void
  onConnect: (host: SshHost) => void
  onDisconnect: (host: SshHost) => void
  onEdit: (host: SshHost) => void
  onRemove: (host: SshHost) => void
  onVerifyKey: (host: SshHost) => void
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

export function buildSshHostByWorkerId(hosts: readonly SshHost[]): Map<string, SshHost> {
  const byWorker = new Map<string, SshHost>()
  for (const host of hosts) {
    if (host.workerId)
      byWorker.set(host.workerId, host)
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
