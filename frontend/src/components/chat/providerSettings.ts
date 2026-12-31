import type { AgentInfo, AvailableOptionGroup, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
// The proto enum shares its name with this module's string kind, `PermissionPresetKind` below.
import { PermissionPresetKind as ProtoPermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { shallowEqual } from '~/lib/shallowEqual'
import { effectiveCurrent, optionGroup, valueValidForGroup } from './settingsGroups'

/** One atomic change to one or more provider settings. */
export interface ProviderSettingChange {
  sets: Record<string, string>
  permissionPreset?: PermissionPresetKind
}

export type ProviderSettingChangeHandler = (change: ProviderSettingChange) => void | Promise<void>

/**
 * One provider-native permission preset: the complete settings change that selects it.
 *
 * A preset sets the axes that ITS provider needs, and nothing more:
 * - Claude switches one permission mode.
 * - Codex switches the approval policy and the permission profile together.
 *
 * So no key is guaranteed, and a consumer that needs a specific one must check for
 * it. See `./controls/permissionPresets`, which reads a preset's permission mode only
 * when the preset carries one.
 *
 * The Worker states each provider's presets (`agent.Registration.PermissionPresets`)
 * and publishes them with every agent (`AgentInfo.permissionPresets`), so the browser
 * and `leapmux agent open|fork|set --permissions` read one table.
 * {@link permissionPresetsFromProto} reads them.
 */
export type ProviderPermissionPreset = Pick<ProviderSettingChange, 'sets'>

/**
 * The standard permission presets, from narrower to broader access.
 *
 * The order controls presentation and active-state precedence. A provider can
 * keep two preset axes on together. The broader preset then represents the
 * effective behavior and must win the single selected state.
 *
 * Each label has two forms. A control group already states `Permissions`, so
 * its short label omits that noun. The composer menu states no subject, so its
 * full label includes it.
 */
export const PERMISSION_PRESET_SPECS = [
  {
    kind: 'smart',
    protoKind: ProtoPermissionPresetKind.SMART,
    shortLabel: 'Smart',
    fullLabel: 'Smart permissions',
  },
  {
    kind: 'bypass',
    protoKind: ProtoPermissionPresetKind.BYPASS,
    shortLabel: 'Bypass',
    fullLabel: 'Bypass permissions',
  },
] as const

export type PermissionPresetKind = typeof PERMISSION_PRESET_SPECS[number]['kind']

/** The standard permission presets that a provider can offer. */
export type ProviderPermissionPresets = Partial<Record<PermissionPresetKind, ProviderPermissionPreset>>

/**
 * The presets that the Worker publishes for an agent, keyed by kind. A kind that no
 * spec lists is left out, because the browser has no label to draw it with.
 */
export function permissionPresetsFromProto(presets: readonly PermissionPreset[] | undefined): ProviderPermissionPresets {
  const byKind: ProviderPermissionPresets = {}
  for (const spec of PERMISSION_PRESET_SPECS) {
    const preset = presets?.find(candidate => candidate.kind === spec.protoKind)
    if (preset) {
      byKind[spec.kind] = {
        sets: { ...preset.options },
      }
    }
  }
  return byKind
}

/**
 * Whether two presets set the same values. A preset is plain data that each
 * `AgentInfo` brings anew, so a reader compares its content, never its identity.
 */
export function samePermissionPreset(a: ProviderPermissionPreset | undefined, b: ProviderPermissionPreset | undefined): boolean {
  if (a === undefined || b === undefined)
    return a === b
  return shallowEqual(a.sets, b.sets)
}

/**
 * The usable permission presets for one control request.
 *
 * `apply` is present when an ordinary request can change settings. A plan
 * approval carries its mode in the response and needs only the preset data.
 */
export type PermissionPresetController = ProviderPermissionPresets & {
  /** Applies a preset outside a plan-approval response. */
  apply?: ProviderSettingChangeHandler
  /**
   * The preset the session already has on, or `undefined` when neither is on.
   *
   * A control request's pill group opens on this, so an Allow keeps the session
   * where the user put it instead of changing it. The caller computes it from
   * the live catalog and confirmed values (both the composer and the Needs
   * Attention queue), because a control request's props carry neither.
   */
  active?: PermissionPresetKind
}

/** Returns the non-empty settings entries of a preset. */
function nonEmptyPresetEntries(preset: ProviderPermissionPreset | undefined): [string, string][] | undefined {
  if (!preset)
    return undefined
  const entries = Object.entries(preset.sets)
  return entries.length > 0
    ? entries
    : undefined
}

/**
 * Reports whether the session already has `preset` on: every axis it would set
 * already holds the value it would write.
 *
 * The one implementation of the rule. The composer `[+]` menu disables an item
 * that would change nothing, and a control request's pill group opens on the
 * preset this reports, so a drift between the two would show a menu item as
 * available while the pill says it is already on.
 */
export function permissionPresetActive(
  preset: ProviderPermissionPreset | undefined,
  groups: readonly AvailableOptionGroup[] | undefined,
  values: Record<string, string> | undefined,
): boolean {
  const entries = nonEmptyPresetEntries(preset)
  if (!entries)
    return false
  return entries.every(([groupId, value]) => effectiveCurrent(values, optionGroup(groups, groupId)) === value)
}

/**
 * Which standard preset represents the session's effective permission behavior.
 *
 * The last matching spec wins because the specs run from narrower to broader
 * access. If more than one preset matches, Bypass describes the effective
 * permission behavior.
 */
export function activePermissionPreset(
  presets: ProviderPermissionPresets,
  groups: readonly AvailableOptionGroup[] | undefined,
  values: Record<string, string> | undefined,
): PermissionPresetKind | undefined {
  for (let index = PERMISSION_PRESET_SPECS.length - 1; index >= 0; index--) {
    const { kind } = PERMISSION_PRESET_SPECS[index]!
    if (permissionPresetActive(presets[kind], groups, values))
      return kind
  }
  return undefined
}

/** Reports whether the catalog offers every group and value in a preset. */
export function permissionPresetAvailable(
  preset: ProviderPermissionPreset | undefined,
  groups: readonly AvailableOptionGroup[] | undefined,
): preset is ProviderPermissionPreset {
  const entries = nonEmptyPresetEntries(preset)
  if (!entries)
    return false
  return entries.every(([groupId, value]) =>
    !!optionGroup(groups, groupId)?.mutable && valueValidForGroup(groups, groupId, value),
  )
}

/**
 * The presets the live catalog currently offers: a preset is usable only when the
 * catalog carries every axis it sets. The ONE implementation of the rule the
 * composer `[+]` menu's permission items and a control request's permission pill
 * group both follow, so the two surfaces cannot offer different preset sets.
 */
export function usablePresets(
  presets: ProviderPermissionPresets | undefined,
  groups: readonly AvailableOptionGroup[] | undefined,
): ProviderPermissionPresets {
  const usable: ProviderPermissionPresets = {}
  for (const { kind } of PERMISSION_PRESET_SPECS) {
    const preset = presets?.[kind]
    if (permissionPresetAvailable(preset, groups))
      usable[kind] = preset
  }
  return usable
}

/**
 * The presets that an answer to a prompt of `agent` can select, or `undefined` without one.
 *
 * The composer and the sidebar both build their controller here, so an approval offers the same
 * presets in both places. The Worker publishes the presets of the provider with the agent. A preset
 * counts only when the live catalog has every option that it sets, as {@link usablePresets} says,
 * so an agent whose catalog has not arrived yet has none.
 *
 * A subagent has no `apply`, because the Worker refuses each change of its settings. An approval of
 * its plan still offers the presets, because that answer carries the mode itself.
 */
export function permissionPresetController(
  agent: Pick<AgentInfo, 'optionGroups' | 'parentAgentId' | 'permissionPresets'> | undefined,
  apply: ProviderSettingChangeHandler | undefined,
): PermissionPresetController | undefined {
  if (!agent)
    return undefined
  const usable = usablePresets(permissionPresetsFromProto(agent.permissionPresets), agent.optionGroups)
  if (Object.keys(usable).length === 0)
    return undefined
  // The groups of an agent hold the confirmed values, with the changes on their way on top.
  const active = activePermissionPreset(usable, agent.optionGroups, undefined)
  return {
    ...usable,
    ...(apply !== undefined && !agent.parentAgentId
      ? { apply }
      : {}),
    ...(active !== undefined
      ? { active }
      : {}),
  }
}
