import type { AgentProviderDiagnostic } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentProviderReadiness, AgentSignInState } from '~/generated/proto/leapmux/v1/agent_pb'

export type AgentBadgeVariant = 'success' | 'warning' | 'danger' | 'secondary'

export interface AgentReadinessBadge {
  label: string
  variant: AgentBadgeVariant
}

export type AgentCheckEntry
  = | { status: 'checking' }
    | { status: 'done', diagnostic: AgentProviderDiagnostic }
    | { status: 'error', error: string }

export interface HintSegment {
  text: string
  code: boolean
}

export function isNotInstalledAgent(diagnostic: AgentProviderDiagnostic): boolean {
  return diagnostic.readiness === AgentProviderReadiness.NOT_FOUND && diagnostic.executables.length === 0
}

export function agentReadinessBadge(diagnostic: AgentProviderDiagnostic): AgentReadinessBadge {
  switch (diagnostic.readiness) {
    case AgentProviderReadiness.READY:
      return { label: 'Ready', variant: 'success' }
    case AgentProviderReadiness.SIGNED_OUT:
      return { label: 'Signed out', variant: 'warning' }
    case AgentProviderReadiness.NEEDS_APPROVAL:
      return { label: 'Needs approval', variant: 'warning' }
    case AgentProviderReadiness.NOT_FOUND:
      return { label: 'Not found', variant: 'warning' }
    case AgentProviderReadiness.TIMED_OUT:
      return { label: 'Timed out', variant: 'danger' }
    case AgentProviderReadiness.START_FAILED:
      return { label: 'Cannot start', variant: 'danger' }
    case AgentProviderReadiness.UNDETERMINED:
    case AgentProviderReadiness.UNSPECIFIED:
    default:
      return { label: 'Unknown', variant: 'secondary' }
  }
}

export function checkFailedBadge(): AgentReadinessBadge {
  return { label: 'Check failed', variant: 'danger' }
}

export function isAgentFault(entry: AgentCheckEntry): boolean {
  if (entry.status === 'error')
    return true
  if (entry.status === 'done')
    return !isNotInstalledAgent(entry.diagnostic) && entry.diagnostic.readiness !== AgentProviderReadiness.READY
  return false
}

export function agentAlertVariant(entry: AgentCheckEntry): 'warning' | 'danger' {
  if (entry.status === 'error')
    return 'danger'
  if (entry.status === 'done') {
    const badge = agentReadinessBadge(entry.diagnostic)
    return badge.variant === 'danger'
      ? 'danger'
      : 'warning'
  }
  return 'warning'
}

export function agentSignInLabel(state: AgentSignInState): string {
  switch (state) {
    case AgentSignInState.SIGNED_IN:
      return 'Signed in'
    case AgentSignInState.SIGNED_OUT:
      return 'Signed out'
    case AgentSignInState.UNSPECIFIED:
    default:
      return 'Unknown'
  }
}

export function selectedExecutablePath(diagnostic: AgentProviderDiagnostic): string {
  return diagnostic.executables.find(e => e.selected)?.path ?? ''
}

export function summarizeAgentModels(diagnostic: AgentProviderDiagnostic): string | null {
  const modelGroup = diagnostic.available?.optionGroups.find(g => g.id === 'model')
  if (!modelGroup || modelGroup.options.length === 0)
    return null
  const count = modelGroup.options.length
  const countText = `${count} ${count === 1
    ? 'model'
    : 'models'}`
  const def = modelGroup.defaultValue || modelGroup.currentValue
  return def
    ? `${countText}. Default: ${def}`
    : countText
}

/**
 * Splits a diagnostic hint into plain text and inline backtick-quoted code spans
 * without changing any other characters.
 */
export function parseBacktickSegments(text: string): HintSegment[] {
  if (!text)
    return []
  const segments: HintSegment[] = []
  let index = 0
  while (index < text.length) {
    const open = text.indexOf('`', index)
    if (open === -1) {
      segments.push({ text: text.slice(index), code: false })
      break
    }
    const close = text.indexOf('`', open + 1)
    if (close === -1) {
      segments.push({ text: text.slice(index), code: false })
      break
    }
    if (open > index)
      segments.push({ text: text.slice(index, open), code: false })
    segments.push({ text: text.slice(open + 1, close), code: true })
    index = close + 1
  }
  return segments
}
