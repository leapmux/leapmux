import type { SshHost } from '~/generated/proto/leapmux/v1/ssh_types_pb'
import type { SshGatewayWorker } from '~/lib/sshGateways'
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

/** Formats a gateway option label for the picker (`Name (local)` for the local Worker). */
export function formatGatewayOptionLabel(gw: SshGatewayWorker): string {
  return gw.isLocal
    ? `${gw.name} (local)`
    : gw.name
}

export interface ParsedSshTarget {
  user: string
  host: string
  port: string
  bracketed: boolean
  isIPv6: boolean
}

export function parseSshTarget(input: string): ParsedSshTarget {
  let raw = input.trim().replace(SSH_SCHEME_RE, '')
  const slashIdx = raw.indexOf('/')
  if (slashIdx >= 0)
    raw = raw.slice(0, slashIdx)

  let user = ''
  let hostPort = raw
  const atIdx = raw.lastIndexOf('@')
  if (atIdx >= 0) {
    user = raw.slice(0, atIdx)
    hostPort = raw.slice(atIdx + 1)
  }

  const hpMatch = HOST_PORT_RE.exec(hostPort)
  if (hpMatch) {
    if (hpMatch[1] !== undefined) {
      return {
        user,
        host: hpMatch[1],
        port: hpMatch[3]!,
        bracketed: true,
        isIPv6: true,
      }
    }
    return {
      user,
      host: hpMatch[2]!,
      port: hpMatch[3]!,
      bracketed: false,
      isIPv6: false,
    }
  }

  const bracketMatch = BRACKETED_HOST_RE.exec(hostPort)
  if (bracketMatch) {
    return {
      user,
      host: bracketMatch[1]!,
      port: '',
      bracketed: true,
      isIPv6: true,
    }
  }

  return {
    user,
    host: hostPort,
    port: '',
    bracketed: false,
    isIPv6: hostPort.includes(':'),
  }
}

/**
 * Formats an SSH target together with optional override user and port into a
 * single human-readable `[user@]host[:port]` summary. Handles `ssh://` URLs,
 * bracketed or bare IPv6 literals, and explicit overrides matching OpenSSH
 * argument precedence (`BuildSSHArgs`).
 */
export function formatSshEndpoint(fields: SshEndpointFields | undefined, fallback = ''): string {
  const raw = fields?.target?.trim() ?? ''
  if (!raw)
    return fallback

  const parsed = parseSshTarget(raw)
  const effectiveUser = fields?.user?.trim() || parsed.user
  const overridePort = fields?.port && fields.port > 0
    ? String(fields.port)
    : ''
  const effectivePort = overridePort || parsed.port
  const formattedHost = parsed.bracketed || (effectivePort && parsed.isIPv6)
    ? `[${parsed.host}]`
    : parsed.host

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

export function isSshAuthRequired(host: SshHost): boolean {
  return host.status?.errorCode === SshErrorCode.AUTH_REQUIRED
    || host.status?.stage === SshHostStage.AWAITING_AUTH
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
  [SshHostStage.AWAITING_AUTH]: 'Sign-in required',
  [SshHostStage.RESTARTING_WORKER]: 'Restarting remote worker...',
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

/**
 * Formats an `ssh-keygen -R <entry>` command for a backend-resolved OpenSSH
 * `known_hosts` host token verbatim (e.g. `[10.0.0.42]:2222` or `HostKeyAlias`),
 * preserving brackets and shell-quoting when needed.
 */
export function formatKeygenRemoveEntry(entry: string): string {
  const trimmed = entry.trim()
  if (!trimmed)
    return 'ssh-keygen -R <host>'
  const needsQuoting = trimmed.includes('[') || !SAFE_HOST_TOKEN_RE.test(trimmed)
  if (!needsQuoting)
    return `ssh-keygen -R ${trimmed}`
  return `ssh-keygen -R '${trimmed.replaceAll('\'', '\'\\\'\'')}'`
}

/**
 * Formats an `ssh-keygen -R <entry>` command for a host endpoint, stripping any
 * `ssh://` scheme (case-insensitively) or `user@` prefix, unwrapping portless
 * bracketed IPv6 literals, and bracketing non-22 ports the way OpenSSH stores
 * them in `known_hosts`.
 */
export function formatKeygenRemoveCommand(hostEndpoint: string): string {
  const parsed = parseSshTarget(hostEndpoint)
  if (!parsed.host)
    return formatKeygenRemoveEntry('')

  let entry = parsed.host
  if (parsed.port) {
    const port = Number.parseInt(parsed.port, 10)
    entry = port === 22
      ? parsed.host
      : `[${parsed.host}]:${port}`
  }

  return formatKeygenRemoveEntry(entry)
}
