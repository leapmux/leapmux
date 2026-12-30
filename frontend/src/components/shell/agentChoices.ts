/** Four optional choices for the start of an agent: the agent, the model, the effort, and the permissions. An empty text means "Not set". */

import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AvailableAgentProvider, AvailableOption, AvailableOptionGroup, RoleAgent } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { pluginFor } from '~/components/chat/providers/registry'
import { PERMISSION_PRESET_SPECS, permissionPresetAvailable, permissionPresetsFromProto } from '~/components/chat/providerSettings'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE, optionGroup } from '~/components/chat/settingsGroups'
import { AgentProvider, RoleAgentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { projectOptionGroups } from '~/stores/tab.helpers'

export interface AgentChoices {
  provider: AgentProvider
  model: string
  effort: string
  /** "preset:<kind>" for Smart and Bypass, or "mode:<id>" for a mode of the agent. */
  permissions: string
}

/** One row in the **Starts with** list of the Role dialog. */
export interface RoleAgentDraft extends AgentChoices {
  /** Stable client-only identity so moving a row keeps its open menu and focus. */
  key: string
  options: Record<string, string>
  workers: string[]
  systems: string[]
}

/** The supported operating system labels in a role agent's `systems` list. */
export const SYSTEM_OPTIONS = [
  { value: 'macos', label: 'macOS' },
  { value: 'linux', label: 'Linux' },
  { value: 'windows', label: 'Windows' },
] as const

export type SystemValue = (typeof SYSTEM_OPTIONS)[number]['value']

export function systemLabel(value: string): string {
  return SYSTEM_OPTIONS.find(option => option.value === value)?.label ?? value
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
export function choicesOf(saved: Pick<RoleAgent, 'provider' | 'model' | 'effort' | 'permissions'> | undefined): AgentChoices {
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

/** Build an editable row draft from a saved `RoleAgent` (or an empty row when `saved` is undefined). */
export function roleAgentDraftOf(saved: RoleAgent | undefined, key: string): RoleAgentDraft {
  return {
    key,
    ...choicesOf(saved),
    options: saved ? { ...saved.options } : {},
    workers: saved ? [...saved.workers] : [],
    systems: saved ? [...saved.systems] : [],
  }
}

/** Whether a row draft holds no choice at all. A save drops such a row. */
export function isRoleAgentDraftEmpty(draft: Omit<RoleAgentDraft, 'key'>): boolean {
  return draft.provider === AgentProvider.UNSPECIFIED
    && draft.model === ''
    && draft.effort === ''
    && draft.permissions === ''
    && Object.keys(draft.options).length === 0
    && draft.workers.length === 0
    && draft.systems.length === 0
}

/** Convert an editable row draft back into a protobuf `RoleAgent`. */
export function roleAgentFromDraft(draft: Omit<RoleAgentDraft, 'key'>): RoleAgent {
  const options: Record<string, string> = {}
  for (const [k, v] of Object.entries(draft.options)) {
    if (v !== '')
      options[k] = v
  }
  return create(RoleAgentSchema, {
    provider: draft.provider,
    model: draft.model,
    effort: draft.effort,
    permissions: permissionsOf(draft.permissions),
    options,
    workers: [...draft.workers],
    systems: [...draft.systems],
  })
}

/** The permissions for a request. */
export function permissionsOf(choice: string): RoleAgent['permissions'] {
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

/** Projected option groups for a role agent given its chosen model. */
function projectedCatalogGroups(catalog: AvailableAgentProvider | undefined, model: string): AvailableOptionGroup[] {
  const base = catalog?.optionGroups ?? []
  if (model === '')
    return base
  const models = optionGroup(base, OPTION_ID_MODEL)?.options ?? []
  return projectOptionGroups(base, { [OPTION_ID_MODEL]: offeredModel(models, model)?.id ?? model })
}

/** The levels of the effort. The Worker sets the option "effort", so an agent with another option has none. */
export function effortOptions(catalog: AvailableAgentProvider | undefined, { provider, model, effort }: AgentChoices): SelectMenuOption[] {
  const groups = effortGroup(provider) === OPTION_ID_EFFORT
    ? projectedCatalogGroups(catalog, model)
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

export interface ExtraOptionGroupSpec {
  id: string
  label: string
  options: SelectMenuOption[]
}

/**
 * The extra option groups of a program that have no inline chip in a role agent row
 * (everything except model, effort, and permissionMode), plus any saved option not in this machine's catalog.
 */
export function extraOptionGroups(
  catalog: AvailableAgentProvider | undefined,
  choices: AgentChoices,
  savedOptions: Readonly<Record<string, string>> = {},
): ExtraOptionGroupSpec[] {
  if (choices.provider === AgentProvider.UNSPECIFIED)
    return []
  const inline = new Set<string>([OPTION_ID_MODEL, OPTION_ID_EFFORT, OPTION_ID_PERMISSION_MODE])
  const groups = projectedCatalogGroups(catalog, choices.model)
  const result: ExtraOptionGroupSpec[] = []
  const seen = new Set<string>()
  for (const group of [...groups].sort((a, b) => a.order - b.order)) {
    if (inline.has(group.id) || group.options.length === 0)
      continue
    seen.add(group.id)
    const value = savedOptions[group.id] ?? ''
    result.push({
      id: group.id,
      label: group.label || group.id,
      options: [notSetOption, ...optionsOf(groups, group.id, value)],
    })
  }
  for (const [id, value] of Object.entries(savedOptions).sort(([a], [b]) => a.localeCompare(b))) {
    if (!value || seen.has(id) || inline.has(id))
      continue
    result.push({
      id,
      label: id,
      options: [notSetOption, { value, label: value, ...(groups.length > 0 && { tag: UNAVAILABLE }) }],
    })
  }
  return result
}

/**
 * The second line of a role agent row in the Role dialog and Role view, e.g.
 * `"Only on gpu-*, Linux · Fast Mode: On"`. Empty when the agent has no limits and no extra options.
 */
export function agentLimitAndOptionsSummary(
  agent: Pick<RoleAgent, 'provider' | 'model' | 'options' | 'workers' | 'systems'>,
  catalog: AvailableAgentProvider | undefined,
): string {
  const segments: string[] = []
  const places = [...agent.workers, ...agent.systems.map(systemLabel)]
  if (places.length > 0)
    segments.push(`Only on ${places.join(', ')}`)
  const groups = projectedCatalogGroups(catalog, agent.model)
  const byId = new Map(groups.map(group => [group.id, group]))
  const entries = Object.entries(agent.options).filter(([, value]) => value !== '')
  entries.sort(([a], [b]) => {
    const orderA = byId.get(a)?.order ?? Number.MAX_SAFE_INTEGER
    const orderB = byId.get(b)?.order ?? Number.MAX_SAFE_INTEGER
    return orderA - orderB || a.localeCompare(b)
  })
  for (const [id, value] of entries) {
    const group = byId.get(id)
    const groupLabel = group?.label || id
    const valueLabel = group?.options.find(opt => opt.id === value)?.name || value
    segments.push(`${groupLabel}: ${valueLabel}`)
  }
  return segments.join(' · ')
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

/** Offer a different installed provider for the replacement attempt. */
export function replacementChoices(
  current: AgentProvider | undefined,
  catalog: readonly AvailableAgentProvider[] | undefined,
  installed: readonly AgentProvider[] | undefined,
  roles: readonly RoleAgent[],
) {
  const providers = installed?.filter(provider => provider !== current)
  const records = catalog?.filter(record => record.provider !== current)
  const index = roles.findIndex(entry => entry.provider === current)
  const ordered = [...roles.slice(index + 1), ...roles.slice(0, index + 1)]
  const preferred = ordered.find(entry => providers?.includes(entry.provider))
  return {
    records,
    providers,
    preferred,
    target: (selection: AgentChoices) => providers?.find(provider => provider === selection.provider),
  }
}

export function changedAgentProvider(current: AgentChoices, next: AgentChoices): boolean {
  return current.provider !== next.provider
}
