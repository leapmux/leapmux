import type { AgentLaunchEnvironment, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AgentCheckEntry } from '~/lib/agentReadiness'
import { PROVIDER_DISPLAY_NAME, PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import {
  agentReadinessBadge,
  agentSignInLabel,
  checkFailedBadge,
  isNotInstalledAgent,
  summarizeAgentModels,
} from '~/lib/agentReadiness'

export interface AgentReportWorker {
  version?: string | undefined
  os?: string | undefined
}

function providerName(provider: AgentProvider): string {
  return PROVIDER_DISPLAY_NAME[provider] ?? 'Unknown'
}

/**
 * Formats a sanitized diagnostic report for Copy Report. Intentionally omits
 * the Worker name and ID so the output can be pasted into a public issue.
 */
export function formatAgentReport(
  worker: AgentReportWorker,
  environment: AgentLaunchEnvironment | undefined,
  diagnostics: ReadonlyMap<AgentProvider, AgentCheckEntry>,
): string {
  const lines: string[] = [
    'LeapMux Agent Diagnostics',
    `LeapMux: ${worker.version || 'Unknown'}`,
    `OS: ${worker.os || 'Unknown'}`,
    '',
    'Environment',
  ]

  if (environment) {
    if (environment.shell) {
      lines.push(`  Shell: ${environment.shell}${environment.loginShell
        ? ' (login shell)'
        : ''}`)
    }
    if (environment.error) {
      lines.push(`  Error: ${environment.error}`)
    }
    else if (environment.path.length > 0) {
      lines.push(`  PATH: ${environment.path.join(':')}`)
    }
  }
  else {
    lines.push('  Not available')
  }

  const notInstalled: string[] = []
  const agentBlocks: string[][] = []

  const orderedProviders: AgentProvider[] = []
  const seen = new Set<AgentProvider>()
  for (const p of PROVIDER_DISPLAY_ORDER) {
    if (diagnostics.has(p)) {
      orderedProviders.push(p)
      seen.add(p)
    }
  }
  for (const p of diagnostics.keys()) {
    if (!seen.has(p))
      orderedProviders.push(p)
  }

  for (const provider of orderedProviders) {
    const entry = diagnostics.get(provider)
    if (!entry)
      continue
    const name = providerName(provider)
    if (entry.status === 'checking') {
      agentBlocks.push([`${name}: Checking…`])
      continue
    }
    if (entry.status === 'error') {
      agentBlocks.push([
        `${name}: ${checkFailedBadge().label}`,
        `  Error: ${entry.error}`,
      ])
      continue
    }
    const diag = entry.diagnostic
    if (isNotInstalledAgent(diag)) {
      notInstalled.push(name)
      continue
    }
    const badge = agentReadinessBadge(diag)
    const block: string[] = [`${name}: ${badge.label}`]
    if (diag.commands.length > 0)
      block.push(`  Commands: ${diag.commands.join(', ')}`)
    if (diag.commandOverride)
      block.push(`  Set on this Worker: ${diag.commandOverride}`)
    if (diag.shellFunction)
      block.push('  Runs through: An alias or a function of the shell')
    if (diag.executables.length > 0) {
      const execs = diag.executables.map(e => e.selected
        ? `${e.path} (Used)`
        : e.path)
      block.push(`  Programs: ${execs.join(', ')}`)
    }
    else {
      block.push('  Programs: None')
    }
    block.push(`  Version: ${diag.version || diag.versionError || 'Unknown'}`)
    block.push(`  Sign-in: ${agentSignInLabel(diag.signIn)}`)
    if (diag.variables.length > 0) {
      const vars = diag.variables.map(v => `${v.name} (${v.set
        ? 'Set'
        : 'Not set'})`)
      block.push(`  Variables: ${vars.join(', ')}`)
    }
    block.push(`  Models: ${summarizeAgentModels(diag) ?? 'Not available'}`)
    if (diag.error)
      block.push(`  Error: ${diag.error}`)
    if (diag.hint)
      block.push(`  Hint: ${diag.hint}`)
    agentBlocks.push(block)
  }

  if (agentBlocks.length > 0) {
    lines.push('', 'Installed agents')
    for (const block of agentBlocks)
      lines.push(...block.map(line => `  ${line}`))
  }

  if (notInstalled.length > 0) {
    notInstalled.sort((a, b) => a.localeCompare(b))
    lines.push('', `Not installed: ${notInstalled.join(', ')}`)
  }

  return lines.join('\n')
}
