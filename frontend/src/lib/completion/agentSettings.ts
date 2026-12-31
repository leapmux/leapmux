import type { ProviderPermissionPresets, ProviderSettingChange } from '~/components/chat/providerSettings'
import type { AgentProvider, AvailableOption, AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { planRestoreMode, rememberNonPlanMode } from '~/components/chat/planModeToggle'
import { pluginFor } from '~/components/chat/providers/registry'
import { activePermissionPreset, PERMISSION_PRESET_SPECS, permissionPresetActive, permissionPresetAvailable, samePermissionPreset, usablePresets } from '~/components/chat/providerSettings'
import { effectiveCurrent, groupHasOptions, OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE, optionGroup, optionSideEffectText, resolvedCurrent, unsetEffortLabel, valueValidForGroup } from '~/components/chat/settingsGroups'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { fuzzyRank } from './fuzzyRank'

/** The settings that one agent or draft offers now, and the way to change them. */
export interface AgentSettingsSnapshot {
  /** `agent:<id>` or `draft:<id>`. It is also the key of the mode that Exit Plan Mode restores. */
  targetId: string
  provider?: AgentProvider | undefined
  optionGroups?: readonly AvailableOptionGroup[] | undefined
  optionValues: Record<string, string>
  permissionPresets?: ProviderPermissionPresets | undefined
  disabledReason?: string | undefined
  applySetting: (change: ProviderSettingChange) => void | Promise<void>
  onFeedback?: ((message: string) => void) | undefined
}

export type GetAgentSettings = () => AgentSettingsSnapshot | undefined

interface Axis {
  slug: string
  label: string
  group?: AvailableOptionGroup | undefined
  presets?: ProviderPermissionPresets
  readOnly?: string | undefined
}

interface Choice {
  key: string
  label: string
  keywords?: string[]
  option?: AvailableOption | undefined
  detail?: string | undefined
  change: ProviderSettingChange
  current: boolean
}

/** How well the query matches a setting. `text` covers a part of the name or the ID, and `description` only the explanation. */
export type SettingMatch = 'exact' | 'text' | 'description'

export interface SettingEntry {
  id: string
  /** The command without its slash, such as `model`. */
  command: string
  label: string
  /** The complete explanation of the row. */
  detail: string
  /** The present value of the setting. Only the row of a command has it. */
  currentLabel?: string | undefined
  /** The option ID, when the query found it and the label does not show it. */
  matchedId?: string | undefined
  score: number
  /** Unset for an empty query. */
  match?: SettingMatch | undefined
  disabledReason?: string | undefined
  isCurrent?: boolean | undefined
  /** Without it, the row opens the list of its options. */
  apply?: (() => void) | undefined
}

export interface SettingSearch {
  /** List only the options of this command. */
  command?: string | undefined
  /** The largest number of single options in a search of every setting. */
  maxOptions?: number | undefined
  /** Whether a search of every setting also reads the descriptions of the options. */
  descriptions?: boolean | undefined
}

const READ_ONLY_REASON = 'This setting is controlled by the agent'

function groupSlug(id: string) {
  return id.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'setting'
}

function axes(snapshot: AgentSettingsSnapshot): Axis[] {
  const groups = snapshot.optionGroups ?? []
  const config = pluginFor(snapshot.provider)?.configuration
  const result: Axis[] = []
  const mapped = new Set<string>()
  const add = (slug: string, label: string, id: string, presets?: ProviderPermissionPresets) => {
    const group = optionGroup(groups, id)
    const hasPresets = presets && Object.keys(presets).length > 0
    if (!hasPresets && !groupHasOptions(groups, id))
      return
    result.push({
      slug,
      label,
      group,
      ...(presets && { presets }),
      readOnly: !hasPresets && !group?.mutable ? group?.readOnlyReason || READ_ONLY_REASON : undefined,
    })
    if (slug !== 'plan')
      mapped.add(id)
  }
  add('model', 'Model', OPTION_ID_MODEL)
  add('effort', 'Effort', config?.effortGroupKey ?? OPTION_ID_EFFORT)
  const pm = config?.planMode
  if (pm && valueValidForGroup(groups, pm.groupKey, pm.planValue))
    add('plan', 'Plan Mode', pm.groupKey)
  add('permissions', 'Permissions', OPTION_ID_PERMISSION_MODE, usablePresets(snapshot.permissionPresets, groups))
  const mode = config?.triggerModeGroupKey
  if (mode && !mapped.has(mode))
    add('mode', 'Mode', mode)

  const reserved = new Set(['model', 'effort', 'permissions', 'plan', 'mode', 'emoji', 'unicode', 'btw'])
  for (const group of groups.toSorted((a, b) => a.order - b.order || a.id.localeCompare(b.id))) {
    if (mapped.has(group.id) || !group.options.length)
      continue
    const base = groupSlug(group.id)
    let slug = base
    for (let suffix = 2; reserved.has(slug); suffix++)
      slug = `${base}-${suffix}`
    reserved.add(slug)
    add(slug, group.label || group.id, group.id)
  }
  return result
}

export function getSettingCommandNames(snapshot: AgentSettingsSnapshot | undefined): string[] {
  return snapshot ? axes(snapshot).filter(axis => !axis.readOnly).map(axis => axis.slug) : []
}

/** The label of a setting command, or undefined when the target does not offer it. */
export function settingCommandLabel(snapshot: AgentSettingsSnapshot | undefined, command: string): string | undefined {
  return snapshot && axes(snapshot).find(axis => axis.slug === command)?.label
}

function currentValue(snapshot: AgentSettingsSnapshot, axis: Axis): string {
  if (!axis.group)
    return ''
  const id = axis.group.id
  if (axis.slug === 'effort') {
    const value = effectiveCurrent(snapshot.optionValues, axis.group)
    return valueValidForGroup(snapshot.optionGroups, id, value) ? value : ''
  }
  return resolvedCurrent(snapshot.optionGroups, snapshot.optionValues, id)
}

function currentLabel(snapshot: AgentSettingsSnapshot, axis: Axis): string {
  if (axis.presets) {
    const active = activePermissionPreset(axis.presets, snapshot.optionGroups, snapshot.optionValues)
    const spec = PERMISSION_PRESET_SPECS.find(s => s.kind === active)
    if (spec)
      return spec.fullLabel
  }
  const id = currentValue(snapshot, axis)
  if (!id)
    return axis.slug === 'effort' ? unsetEffortLabel(axis.group) : 'Not set'
  return axis.group?.options.find(o => o.id === id)?.name || id
}

function planChoices(snapshot: AgentSettingsSnapshot, group: AvailableOptionGroup) {
  const pm = pluginFor(snapshot.provider)!.configuration!.planMode!
  const current = effectiveCurrent(snapshot.optionValues, group) || pm.defaultValue
  const active = current === pm.planValue
  const previous = planRestoreMode(snapshot.targetId, pm.defaultValue)
  const restore = valueValidForGroup(snapshot.optionGroups, group.id, previous) && previous !== pm.planValue
    ? previous
    : pm.defaultValue
  const restoredLabel = group.options.find(o => o.id === restore)?.name || restore
  const choices: Choice[] = [
    { key: 'on', label: 'Enter Plan Mode', current: active, change: { sets: { [group.id]: pm.planValue } } },
    { key: 'off', label: 'Exit Plan Mode', current: !active, detail: `Restore ${restoredLabel}`, change: { sets: { [group.id]: restore } } },
  ]
  return { choices, toggle: choices[active ? 1 : 0]! }
}

function choices(snapshot: AgentSettingsSnapshot, axis: Axis): Choice[] {
  if (axis.slug === 'plan')
    return planChoices(snapshot, axis.group!).choices
  const current = currentValue(snapshot, axis)
  const result: Choice[] = []
  const represented = new Set<string>()
  for (const spec of PERMISSION_PRESET_SPECS) {
    const preset = axis.presets?.[spec.kind]
    if (!preset)
      continue
    const mode = preset.sets[OPTION_ID_PERMISSION_MODE]
    const single = mode !== undefined && Object.keys(preset.sets).length === 1
    if (single)
      represented.add(mode)
    result.push({
      key: spec.kind,
      label: spec.fullLabel,
      keywords: [spec.shortLabel, ...Object.values(preset.sets)],
      option: single ? axis.group?.options.find(o => o.id === mode) : undefined,
      current: permissionPresetActive(preset, snapshot.optionGroups, snapshot.optionValues),
      change: { sets: preset.sets, permissionPreset: spec.kind },
    })
  }
  const group = axis.group
  if (group) {
    for (const option of group.options) {
      if (!represented.has(option.id)) {
        result.push({
          key: option.id,
          label: option.name || option.id,
          option,
          current: current === option.id,
          change: { sets: { [group.id]: option.id } },
        })
      }
    }
  }
  return result
}

// A menu can outlive its catalog, its target, or the model that supplied an effort group.
function applyChoice(getSettings: GetAgentSettings, snapshot: AgentSettingsSnapshot, axis: Axis, choice: Choice) {
  const live = getSettings()
  const unavailable = () => snapshot.onFeedback?.('This setting is no longer available.')
  if (!live || live.targetId !== snapshot.targetId || live.provider !== snapshot.provider)
    return unavailable()
  if (live.disabledReason)
    return live.onFeedback?.(live.disabledReason)
  const fresh = axes(live).find(a => a.slug === axis.slug && a.group?.id === axis.group?.id)
  if (!fresh || fresh.readOnly)
    return unavailable()
  const { permissionPreset } = choice.change
  let change = choice.change
  if (permissionPreset) {
    const preset = live.permissionPresets?.[permissionPreset]
    if (!permissionPresetAvailable(preset, live.optionGroups) || !samePermissionPreset(preset, change))
      return unavailable()
    if (permissionPresetActive(preset, live.optionGroups, live.optionValues))
      return
  }
  else {
    const group = fresh.group
    if (!group?.mutable)
      return unavailable()
    if (fresh.slug === 'plan') {
      const { toggle } = planChoices(live, group)
      if (toggle.key !== choice.key)
        return
      change = toggle.change
    }
    else if (currentValue(live, fresh) === choice.key) {
      return
    }
    if (!valueValidForGroup(live.optionGroups, group.id, change.sets[group.id]!))
      return unavailable()
  }
  // The Permissions and Mode lists can also enter Plan Mode, so each path remembers the mode to restore.
  const pm = pluginFor(live.provider)?.configuration?.planMode
  if (pm && change.sets[pm.groupKey] === pm.planValue) {
    const current = effectiveCurrent(live.optionValues, optionGroup(live.optionGroups, pm.groupKey)) || pm.defaultValue
    if (current !== pm.planValue)
      rememberNonPlanMode(live.targetId, current)
  }
  return live.applySetting(change)
}

/**
 * Score the best field, or return undefined when no field has the words of the query.
 *
 * It rejects a sparse match, which {@link fuzzyRank} accepts: Enter applies a setting at once, so a
 * mistyped skill such as `/dply` must not select a model that only has these letters in this order.
 */
function bestMatch(query: string, fields: readonly (string | undefined)[]): number | undefined {
  const words = searchWords(query)
  let best: number | undefined
  for (const field of fields) {
    if (!field || !matchesWords(words, field))
      continue
    const score = field.toLowerCase().includes(query) ? fuzzyRank(query, field)?.score : 1500 - field.length
    if (score !== undefined && (best === undefined || score > best))
      best = score
  }
  return best
}

const EXACT_SCORE = 9000
const matchOf = (score: number): SettingMatch => score >= EXACT_SCORE ? 'exact' : 'text'

/** Remove the words that only specify the setting, so `model opus` searches the models for `opus`. */
function withoutAxisWords(query: string, axis: Axis): string | undefined {
  const own = new Set(searchWords(`${axis.slug} ${axis.label} ${axis.group?.label ?? ''}`))
  const words = searchWords(query)
  const rest = words.filter(word => !own.has(word.replace(/:$/, '')))
  return rest.length > 0 && rest.length < words.length ? rest.join(' ') : undefined
}

/** Build only the requested list. An empty top-level query never expands the model catalog. */
export function searchAgentSettings(getSettings: GetAgentSettings, query: string, search: SettingSearch = {}): SettingEntry[] {
  const snapshot = getSettings()
  if (!snapshot)
    return []
  const { command } = search
  const q = query.trim().toLowerCase()
  const entries: SettingEntry[] = []
  const options: SettingEntry[] = []
  for (const axis of axes(snapshot)) {
    const { slug, label, group } = axis
    if (command && command !== slug)
      continue
    const reason = snapshot.disabledReason || axis.readOnly
    const action = (choice: Choice) => () => {
      if (reason)
        return
      const result = applyChoice(getSettings, snapshot, axis, choice)
      if (result instanceof Promise)
        void result.catch(() => snapshot.onFeedback?.('Could not apply this setting.'))
    }
    if (!command) {
      const plan = slug === 'plan' ? planChoices(snapshot, group!).toggle : undefined
      const title = plan?.label ?? `Switch ${label}…`
      const score = q ? bestMatch(q, [slug, label, group?.label, title]) : 0
      if (score !== undefined) {
        const current = currentLabel(snapshot, axis)
        entries.push({
          id: `setting:${slug}`,
          command: slug,
          label: title,
          detail: plan
            ? `${plan.label}${plan.detail ? ` (${plan.detail.replace(/^R/, 'r')})` : ''}`
            : `Switch ${label.toLowerCase()} · Current: ${current}`,
          currentLabel: plan ? undefined : current,
          score: q ? score + 800 : 0,
          match: q ? matchOf(score) : undefined,
          disabledReason: reason,
          apply: plan && action(plan),
        })
      }
      if (!q || plan)
        continue
    }
    const rest = q && !command ? withoutAxisWords(q, axis) : undefined
    for (const choice of choices(snapshot, axis)) {
      const { option, label: name } = choice
      const id = option?.id ?? choice.key
      let score: number | undefined = 0
      let match: SettingMatch | undefined
      if (q) {
        const fields = [name, choice.key, id, option?.name, ...choice.keywords ?? []]
        score = bestMatch(q, fields) ?? (rest === undefined ? undefined : bestMatch(rest, fields))
        if (score !== undefined) {
          match = matchOf(score)
        }
        else if (command || search.descriptions) {
          score = bestMatch(q, [option?.description, choice.detail])
          if (score !== undefined)
            score = Math.min(1000, score)
          match = 'description'
        }
      }
      if (score === undefined)
        continue
      const lowerId = id.toLowerCase()
      const matchedId = q && !name.toLowerCase().includes(lowerId) && matchesWords(searchWords(rest ?? q), lowerId)
        ? id
        : undefined
      options.push({
        id: `setting:${slug}:${choice.change.permissionPreset ? 'preset' : 'option'}:${choice.key}`,
        command: slug,
        label: command ? name : `${label}: ${name}`,
        detail: [matchedId, choice.detail, option?.description, option && optionSideEffectText(snapshot.optionGroups, option)].filter(Boolean).join(' · '),
        matchedId,
        // A present value ranks below an equal match, because to select it changes nothing.
        score: q ? score + 500 - (choice.current ? 0.5 : 0) : 0,
        match,
        isCurrent: choice.current,
        disabledReason: reason || (!choice.change.permissionPreset && !group?.mutable ? group?.readOnlyReason || READ_ONLY_REASON : undefined),
        apply: action(choice),
      })
    }
  }
  options.sort((a, b) => b.score - a.score)
  return [...entries, ...options.slice(0, search.maxOptions)].sort((a, b) => b.score - a.score)
}
