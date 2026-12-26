/** What a role gives to a new agent, as the launcher shows it. The Worker fills the same choices for a request that leaves them open. */

import type { AgentProvider, AvailableOptionGroup, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRole } from '~/generated/proto/leapmux/v1/memory_pb'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { offeredModel } from './agentChoices'

/** What a machine offers for one program. */
export interface RoleCatalog {
  optionGroups: AvailableOptionGroup[]
  permissionPresets: PermissionPreset[]
}

/** Whether the choices of a role count for a program. The model, the effort, and the mode of a role belong to its own one. */
function isForProvider(role: MemoryRole, provider: AgentProvider): boolean {
  return !role.provider || role.provider === provider
}

/** The options that a role sets for an agent of `provider`. A preset needs the catalog, because only the program knows its options. */
export function roleOptions(role: MemoryRole | undefined, provider: AgentProvider, catalog: RoleCatalog | undefined): Record<string, string> {
  if (!role || !isForProvider(role, provider))
    return {}
  const { model, effort, permissions } = role
  const preset = permissions.case === 'permissionPreset'
    ? catalog?.permissionPresets.find(({ kind }) => kind === permissions.value)
    : undefined
  return {
    ...(model && { [OPTION_ID_MODEL]: model }),
    ...(effort && { [OPTION_ID_EFFORT]: effort }),
    ...(permissions.case === 'permissionMode' && permissions.value && { [OPTION_ID_PERMISSION_MODE]: permissions.value }),
    ...preset?.options,
  }
}

/** The model of a role when the program does not offer it on this machine. Before the machine listed its models, nobody knows. */
export function missingModel(role: MemoryRole | undefined, provider: AgentProvider | undefined, catalog: RoleCatalog | undefined, selected: string | undefined): string | undefined {
  const models = optionGroup(catalog?.optionGroups, OPTION_ID_MODEL)?.options ?? []
  const wanted = role?.model
  if (!wanted || provider === undefined || !isForProvider(role, provider) || selected !== wanted || models.length === 0)
    return undefined
  return offeredModel(models, wanted)
    ? undefined
    : wanted
}

/** What stands beside a role in a menu: "Opus, High", or only the agent. */
export function roleDetail(role: MemoryRole, catalog: RoleCatalog | undefined): string {
  const nameOf = (groupId: string, value: string) => value && (optionGroup(catalog?.optionGroups, groupId)?.options.find(({ id }) => id === value)?.name || value)
  const choices = [nameOf(OPTION_ID_MODEL, role.model), nameOf(OPTION_ID_EFFORT, role.effort)].filter(Boolean)
  return choices.join(', ') || (role.provider ? agentProviderLabel(role.provider) : '')
}
