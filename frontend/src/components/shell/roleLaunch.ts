/** What a role gives to a new agent, as the launcher shows it. The Worker fills the same choices for a request that leaves them open. */

import type { AvailableOptionGroup, PermissionPreset, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRole, MemoryRoleView } from '~/generated/proto/leapmux/v1/memory_pb'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE, optionGroup } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { choicesOf, labelOf, modelLabel, offeredModel, permissionOptions } from './agentChoices'

/** What a machine offers for one program. */
export interface RoleCatalog {
  optionGroups: AvailableOptionGroup[]
  permissionPresets: PermissionPreset[]
}

/** One resolved agent from a role's list, with its 1-based number and whether it can start on the target Worker. */
export interface PickedRoleAgent {
  /** 1-based position in `role.agents`. */
  number: number
  agent: RoleAgent
  canStart: boolean
  /** Why this agent cannot start here (`not_for_machine` takes precedence over `not_installed`). */
  reason?: 'not_for_machine' | 'not_installed' | undefined
}

/** The first configured agent of a role, if any. */
export function firstRoleAgent(role: MemoryRole | undefined): RoleAgent | undefined {
  return role?.agents[0]
}

function resolveRoleAgent(target: MemoryRole | RoleAgent | undefined): RoleAgent | undefined {
  if (!target)
    return undefined
  return 'agents' in target ? target.agents[0] : target
}

/** Whether the choices of a role agent count for a program. The model, the effort, and the mode of an agent belong to its own program. */
function isForProvider(agent: RoleAgent, provider: AgentProvider): boolean {
  return !agent.provider || agent.provider === provider
}

/** Whether `optionId` belongs to the permission settings of `catalog` (the permissionMode axis or any preset option such as Codex's permission_profile). */
export function belongsToPermissions(optionId: string, catalog: RoleCatalog | undefined): boolean {
  if (optionId === OPTION_ID_PERMISSION_MODE)
    return true
  return (catalog?.permissionPresets ?? []).some(preset => optionId in preset.options)
}

function canAgentStart(
  roleView: MemoryRoleView,
  agent: RoleAgent,
  index: number,
  programs: readonly AgentProvider[] | undefined,
): PickedRoleAgent {
  const allowed = roleView.allowedHere[index] !== false
  if (!allowed)
    return { number: index + 1, agent, canStart: false, reason: 'not_for_machine' }
  // While the list of installed programs has not arrived yet (`undefined`), every program counts as installed.
  const installed = agent.provider === AgentProvider.UNSPECIFIED
    || programs === undefined
    || programs.includes(agent.provider)
  if (!installed)
    return { number: index + 1, agent, canStart: false, reason: 'not_installed' }
  return { number: index + 1, agent, canStart: true }
}

/**
 * Select the agent of `roleView` that the launcher shows: the first with `allowedHere` whose program is installed,
 * narrowed to `selected` when the user selected a program. When matching agents exist but none can start on this
 * machine, returns the first matching agent with `canStart: false` and its reason so the launcher displays why.
 * When `selected` matches no agent in the role, returns `undefined` (only instructions and memory apply).
 */
export function firstThatStarts(
  roleView: MemoryRoleView | undefined,
  programs: readonly AgentProvider[] | undefined,
  selected?: AgentProvider,
): PickedRoleAgent | undefined {
  const agents = roleView?.role?.agents
  if (!roleView || !agents || agents.length === 0)
    return undefined
  let firstCandidate: PickedRoleAgent | undefined
  for (let i = 0; i < agents.length; i++) {
    const agent = agents[i]!
    if (selected !== undefined && !isForProvider(agent, selected))
      continue
    const candidate = canAgentStart(roleView, agent, i, programs)
    if (candidate.canStart)
      return candidate
    firstCandidate ??= candidate
  }
  return firstCandidate
}

/** Resolve one explicitly chosen agent by its 1-based number in `roleView`. */
export function agentAtNumber(
  roleView: MemoryRoleView | undefined,
  number: number | undefined,
  programs: readonly AgentProvider[] | undefined,
): PickedRoleAgent | undefined {
  if (!roleView?.role || !number || number < 1 || number > roleView.role.agents.length)
    return undefined
  const index = number - 1
  return canAgentStart(roleView, roleView.role.agents[index]!, index, programs)
}

/** Human-readable reason why an agent row cannot start on `machineLabel`. */
export function agentUnavailableReason(reason: PickedRoleAgent['reason'], machineLabel: string): string | undefined {
  if (reason === 'not_for_machine')
    return `Not for ${machineLabel}`
  if (reason === 'not_installed')
    return `Not installed on ${machineLabel}`
  return undefined
}

/**
 * What a role (or a specific role agent) says about the permissions of an agent of `provider`, or `undefined` when it
 * says nothing. Also counts an option of the agent that a permission preset of `catalog` sets (such as
 * `permission_profile` of Codex), so the launcher hides the user preference just as the Worker does.
 */
export function rolePermissions(
  target: MemoryRole | RoleAgent | undefined,
  provider: AgentProvider | undefined,
  catalog?: RoleCatalog,
): RoleAgent['permissions'] | undefined {
  const agent = resolveRoleAgent(target)
  if (!agent || provider === undefined || !isForProvider(agent, provider))
    return undefined
  if (agent.permissions.case !== undefined)
    return agent.permissions
  const setsPermissionOption = Object.entries(agent.options).some(([id, value]) => value !== '' && belongsToPermissions(id, catalog))
  return setsPermissionOption
    ? { case: undefined }
    : undefined
}

/** The options that a role (or a specific role agent) sets for an agent of `provider`. A preset needs the catalog, because only the program knows its options. */
export function roleOptions(
  target: MemoryRole | RoleAgent | undefined,
  provider: AgentProvider,
  catalog: RoleCatalog | undefined,
): Record<string, string> {
  const agent = resolveRoleAgent(target)
  if (!agent || !isForProvider(agent, provider))
    return {}
  const { model, effort, permissions, options } = agent
  const preset = permissions.case === 'permissionPreset'
    ? catalog?.permissionPresets.find(({ kind }) => kind === permissions.value)
    : undefined
  // Beside a preset, any permission option in `agent.options` does not count (Section 3.43).
  const baseOptions = permissions.case === 'permissionPreset'
    ? Object.fromEntries(Object.entries(options).filter(([id]) => !belongsToPermissions(id, catalog)))
    : options
  return {
    ...baseOptions,
    ...(model && { [OPTION_ID_MODEL]: model }),
    ...(effort && { [OPTION_ID_EFFORT]: effort }),
    ...(permissions.case === 'permissionMode' && permissions.value && { [OPTION_ID_PERMISSION_MODE]: permissions.value }),
    ...preset?.options,
  }
}

/** The model of a role (or role agent) when the program does not offer it on this machine. Before the machine listed its models, nobody knows. */
export function missingModel(
  target: MemoryRole | RoleAgent | undefined,
  provider: AgentProvider | undefined,
  catalog: RoleCatalog | undefined,
  selected: string | undefined,
): string | undefined {
  const models = optionGroup(catalog?.optionGroups, OPTION_ID_MODEL)?.options ?? []
  const agent = resolveRoleAgent(target)
  const wanted = agent?.model
  if (!wanted || provider === undefined || !isForProvider(agent, provider) || selected !== wanted || models.length === 0)
    return undefined
  return offeredModel(models, wanted)
    ? undefined
    : wanted
}

/** What stands beside a role in a menu: "Opus, High", only the agent, or "3 agents" for a multi-agent role. */
export function roleDetail(role: MemoryRole, catalog: RoleCatalog | undefined): string {
  if (role.agents.length >= 2)
    return `${role.agents.length} agents`
  const agent = firstRoleAgent(role)
  if (!agent)
    return ''
  const nameOf = (groupId: string, value: string) => value && (optionGroup(catalog?.optionGroups, groupId)?.options.find(({ id }) => id === value)?.name || value)
  const choices = [nameOf(OPTION_ID_MODEL, agent.model), nameOf(OPTION_ID_EFFORT, agent.effort)].filter(Boolean)
  return choices.join(', ') || (agent.provider ? agentProviderLabel(agent.provider) : '')
}

/** Label and right-hand detail for one entry in the **Agents of …** section of the launcher role menu. */
export function roleAgentMenuSummary(agent: RoleAgent, catalog: RoleCatalog | undefined): { label: string, detail: string } {
  const providerName = agent.provider ? agentProviderLabel(agent.provider) : 'Default agent'
  const modelName = agent.model ? modelLabel(catalog ? { provider: agent.provider, ...catalog } as never : undefined, agent.model) : ''
  const label = modelName ? `${providerName} · ${modelName}` : providerName
  const choices = choicesOf(agent)
  const effortName = agent.effort
    ? (optionGroup(catalog?.optionGroups, OPTION_ID_EFFORT)?.options.find(({ id }) => id === agent.effort)?.name || agent.effort)
    : ''
  const permissionName = choices.permissions
    ? labelOf(permissionOptions(catalog ? { provider: agent.provider, ...catalog } as never : undefined, choices), choices.permissions)
    : ''
  const detail = [effortName, permissionName].filter(Boolean).join(', ')
  return { label, detail }
}
