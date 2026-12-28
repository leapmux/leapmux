import type { AgentProvider, AgentProviderDiagnostic } from '~/generated/proto/leapmux/v1/agent_pb'
import { OPTION_ID_MODEL } from '~/components/chat/settingsGroups'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import { AgentProviderReadiness, AgentSignInState } from '~/generated/proto/leapmux/v1/agent_pb'
import { detectFlavor, flavorFromOs } from '~/lib/paths'
import { pluralize } from '~/lib/plural'

export const AGENTS_DIAGNOSTICS_HELP = 'Check whether each agent can start on each of your Workers, and see what stops one. A check starts the program of each agent and stops it again. The gateway of Hermes can stay running. A check sends no message to a model.'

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

export interface AgentModelsSummary {
  countText: string
  defaultModel: string
}

export function isNotInstalledAgent(diagnostic: AgentProviderDiagnostic): boolean {
  return diagnostic.readiness === AgentProviderReadiness.NOT_FOUND
    && diagnostic.executables.length === 0
    && !diagnostic.commandOverride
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

export function formatLaunchPath(entries: readonly string[], workerOs?: string, pathSeparator?: string): string {
  if (pathSeparator)
    return entries.join(pathSeparator)
  const isWindows = workerOs
    ? flavorFromOs(workerOs) === 'win32'
    : entries.some(entry => detectFlavor(entry) === 'win32' || entry.startsWith('~\\'))
  return entries.join(isWindows
    ? ';'
    : ':')
}

export function orderedDiagnosticProviders(
  diagnostics: ReadonlyMap<AgentProvider, AgentCheckEntry>,
): AgentProvider[] {
  const out: AgentProvider[] = []
  const seen = new Set<AgentProvider>()
  for (const p of PROVIDER_DISPLAY_ORDER) {
    if (diagnostics.has(p)) {
      out.push(p)
      seen.add(p)
    }
  }
  for (const p of diagnostics.keys()) {
    if (!seen.has(p))
      out.push(p)
  }
  return out
}

export function describeAgentModels(diagnostic: AgentProviderDiagnostic): AgentModelsSummary | null {
  const modelGroup = diagnostic.available?.optionGroups.find(g => g.id === OPTION_ID_MODEL)
  if (!modelGroup || modelGroup.options.length === 0)
    return null
  return {
    countText: pluralize(modelGroup.options.length, 'model'),
    defaultModel: modelGroup.defaultValue || modelGroup.currentValue || '',
  }
}

export function summarizeAgentModels(diagnostic: AgentProviderDiagnostic): string | null {
  const summary = describeAgentModels(diagnostic)
  if (!summary)
    return null
  return summary.defaultModel
    ? `${summary.countText}. Default: ${summary.defaultModel}`
    : summary.countText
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
