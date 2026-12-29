import type { DefaultPermission } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentProvider, DefaultPermission as DefaultPerm } from '~/generated/proto/leapmux/v1/agent_pb'
import { normalizeDefaultPermission } from '~/stores/accountStore.store'

export type LaunchDefaultContext = 'newTabs' | 'openedByAgents' | 'newAutomations'

export const LAUNCH_DEFAULT_CONTEXTS: readonly LaunchDefaultContext[] = [
  'newTabs',
  'openedByAgents',
  'newAutomations',
]

export const DEFAULT_PERMISSION_OPTIONS = [
  { key: DefaultPerm.AGENT_DEFAULT, label: 'Agent’s Default' },
  { key: DefaultPerm.SMART, label: 'Smart' },
  { key: DefaultPerm.BYPASS, label: 'Bypass' },
] as const

export const LAUNCH_DEFAULT_ROW_TITLES: Record<LaunchDefaultContext, string> = {
  newTabs: 'New agent tabs',
  openedByAgents: 'Agents that an agent opens',
  newAutomations: 'New automations',
}

export function defaultPermissionLabel(value: DefaultPermission | undefined): string {
  const effective = normalizeDefaultPermission(value)
  return DEFAULT_PERMISSION_OPTIONS.find(option => option.key === effective)?.label ?? 'Smart'
}

/** Return `provider` when it is specified and installed in `available`, or `undefined`. */
export function resolveInstalledDefaultProvider(
  provider: AgentProvider | undefined,
  available: readonly AgentProvider[],
): AgentProvider | undefined {
  return provider !== undefined && provider !== AgentProvider.UNSPECIFIED && available.includes(provider)
    ? provider
    : undefined
}
