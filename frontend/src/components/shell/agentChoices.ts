/** Four optional choices for the start of an agent: the agent, the model, the effort, and the permissions. An empty text means "Not set". */

import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AvailableAgentProvider, AvailableOption, AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MemoryRole } from '~/generated/proto/leapmux/v1/memory_pb'
import { pluginFor } from '~/components/chat/providers/registry'
import { PERMISSION_PRESET_SPECS, permissionPresetAvailable, permissionPresetsFromProto } from '~/components/chat/providerSettings'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE, optionGroup } from '~/components/chat/settingsGroups'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { projectOptionGroups } from '~/stores/tab.helpers'

export interface AgentChoices {
  provider: AgentProvider
  model: string
  effort: string
  /** "preset:<kind>" for Smart and Bypass, or "mode:<id>" for a mode of the agent. */
  permissions: string
}

const PRESET = 'preset:'
const MODE = 'mode:'
export const BYPASS = `${PRESET}bypass`

/** The words for a choice without a value. */
export const NOT_SET = 'Not set'
/** The tag of a value that this machine does not offer. */
export const UNAVAILABLE = 'unavailable'

/** The first option of each choice. */
const notSetOption: SelectMenuOption = { value: '', label: NOT_SET, pinned: true }

/** The choices that a saved message holds. */
export function choicesOf(saved: Pick<MemoryRole, 'provider' | 'model' | 'effort' | 'permissions'> | undefined): AgentChoices {
  const { permissions } = saved ?? {}
  const preset = permissions?.case === 'permissionPreset'
    ? PERMISSION_PRESET_SPECS.find(({ protoKind }) => protoKind === permissions.value)
    : undefined
  return {
    provider: saved?.provider ?? AgentProvider.UNSPECIFIED,
    model: saved?.model ?? '',
    effort: saved?.effort ?? '',
    permissions: preset
      ? PRESET + preset.kind
      : permissions?.case === 'permissionMode' && permissions.value
        ? MODE + permissions.value
        : '',
  }
}

/** The permissions for a request. */
export function permissionsOf(choice: string): MemoryRole['permissions'] {
  if (choice.startsWith(MODE))
    return { case: 'permissionMode', value: choice.slice(MODE.length) }
  const preset = PERMISSION_PRESET_SPECS.find(({ kind }) => choice === PRESET + kind)
  return preset
    ? { case: 'permissionPreset', value: preset.protoKind }
    : { case: undefined }
}

/** The model with this ID. The command line can save the name of a model instead, in any case, and the Worker finds it. */
export function offeredModel(models: readonly AvailableOption[], wanted: string): AvailableOption | undefined {
  const same = (text: string) => text.toLowerCase() === wanted.toLowerCase()
  return models.find(({ id }) => id === wanted)
    ?? models.find(({ id, name }) => same(id) || same(name))
}

/** The options of a group, and the present value when the machine does not offer it. */
function optionsOf(groups: AvailableOptionGroup[] | undefined, groupId: string, value: string, prefix = ''): SelectMenuOption[] {
  const options: SelectMenuOption[] = optionGroup(groups, groupId)?.options.map(({ id, name }) => ({ value: prefix + id, label: name || id })) ?? []
  return value === '' || options.some(option => option.value === value)
    ? options
    // Before the machine listed its options, nobody knows whether it offers this one.
    : [...options, { value, label: value.slice(prefix.length), ...(options.length > 0 && { tag: UNAVAILABLE }) }]
}

/** The name of a model, or its saved text when the machine does not offer it. */
export function modelLabel(catalog: AvailableAgentProvider | undefined, model: string): string {
  return offeredModel(optionGroup(catalog?.optionGroups, OPTION_ID_MODEL)?.options ?? [], model)?.name || model
}

/** The group of an agent that holds its effort. */
function effortGroup(provider: AgentProvider): string {
  return pluginFor(provider)?.configuration?.effortGroupKey ?? OPTION_ID_EFFORT
}

/** The levels of the effort. The Worker sets the option "effort", so an agent with another option has none. */
export function effortOptions(catalog: AvailableAgentProvider | undefined, { provider, model, effort }: AgentChoices): SelectMenuOption[] {
  // A model can have levels of its own.
  const models = optionGroup(catalog?.optionGroups, OPTION_ID_MODEL)?.options ?? []
  const groups = effortGroup(provider) === OPTION_ID_EFFORT
    ? projectOptionGroups(catalog?.optionGroups ?? [], model === ''
        ? undefined
        : { [OPTION_ID_MODEL]: offeredModel(models, model)?.id ?? model })
    : []
  return [notSetOption, ...optionsOf(groups, OPTION_ID_EFFORT, effort)]
}

/** Smart and Bypass, and then the modes of the agent. Without an agent, only the two presets. */
export function permissionOptions(catalog: AvailableAgentProvider | undefined, { provider, permissions }: AgentChoices): SelectMenuOption[] {
  const presets = permissionPresetsFromProto(catalog?.permissionPresets)
  const anyAgent = provider === AgentProvider.UNSPECIFIED
  const offered = PERMISSION_PRESET_SPECS.flatMap(({ kind, shortLabel }): SelectMenuOption[] => {
    const available = anyAgent || !catalog || permissionPresetAvailable(presets[kind], catalog.optionGroups)
    const option = { value: PRESET + kind, label: shortLabel }
    if (available)
      return [option]
    return option.value === permissions
      ? [{ ...option, tag: UNAVAILABLE }]
      : []
  })
  const modes = anyAgent
    ? []
    : optionsOf(catalog?.optionGroups, OPTION_ID_PERMISSION_MODE, permissions.startsWith(MODE) ? permissions : '', MODE)
  return [
    notSetOption,
    ...offered,
    ...modes.map(option => ({ ...option, group: 'Modes' })),
  ]
}

/** The label of the selected option. */
export function labelOf(options: readonly SelectMenuOption[], value: string): string {
  return options.find(option => option.value === value)?.label ?? value
}

/**
 * The choices with another agent or another model. The model, the effort, and a mode belong to one agent, so another
 * agent clears them. Smart and Bypass count for each agent. Another model keeps the effort only when it offers that
 * effort. `catalog` is the one of the new agent.
 */
export function withAgentAndModel(choices: AgentChoices, catalog: AvailableAgentProvider | undefined, provider: AgentProvider, model: string): AgentChoices {
  if (provider === choices.provider && model === choices.model)
    return choices
  if (provider !== choices.provider) {
    const permissions = choices.permissions.startsWith(MODE)
      ? ''
      : choices.permissions
    return { provider, model, effort: '', permissions }
  }
  const next = { ...choices, model }
  return effortOptions(catalog, { ...next, effort: '' }).some(({ value }) => value === choices.effort)
    ? next
    : { ...next, effort: '' }
}
