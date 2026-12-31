import type { AvailableOption, AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { equals } from '@bufbuild/protobuf'
import { AvailableOptionGroupSchema } from '~/generated/proto/leapmux/v1/agent_pb'

// Pure, render-free helpers over the generic option-group catalog. Kept in a `.ts`
// module (not the `.tsx` component file) so non-rendering consumers -- tab.helpers,
// useAgentOperations, useWorkspaceConnection, registerACPProvider -- can import them
// without transitively pulling in Solid components and lucide icons. The UI popover
// lives in ./composer/OptionGroupPopover.

/** Well-known option-group ids shared with the backend. */
export const OPTION_ID_MODEL = 'model' as const
export const OPTION_ID_EFFORT = 'effort' as const
export const OPTION_ID_PERMISSION_MODE = 'permissionMode' as const

/*
 * The worker-vocab sentinel ACCOUNT_DEFAULT_MODEL (the only model value a relaunch
 * resolves to a DIFFERENT concrete model) is imported where it is used, from
 * ~/generated/contracts/worker-vocab. Its Go twin is agent.DefaultModelSentinel in
 * the same contract. EFFORT_AUTO is an ordinary option here: a user chooses it, and
 * nothing in this module selects it on the user's behalf.
 */

/**
 * The label of an effort that nobody chose. The agent's own configuration then
 * decides the level, and no option of the effort group is selected.
 */
export const UNSET_EFFORT_LABEL = 'Configured'

/**
 * The trigger label of an effort that nobody chose. The agent reports the level that
 * its configuration runs as the group's `observedValue`, which reads "Low (configured)".
 * Without one, the label is {@link UNSET_EFFORT_LABEL}.
 */
export function unsetEffortLabel(group: AvailableOptionGroup | undefined): string {
  const observed = group?.observedValue ?? ''
  if (observed === '')
    return UNSET_EFFORT_LABEL
  const name = group?.options.find(o => o.id === observed)?.name || observed
  return `${name} (${UNSET_EFFORT_LABEL.toLowerCase()})`
}

/** Shared item type used by the option-group menu items and settings helpers. */
export interface SettingsItem {
  label: string
  value: string
  /** Hover text shown by the menu items. */
  tooltip?: string
}

/** Find an option group by id. */
export function optionGroup(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string) {
  return optionGroups?.find(g => g.id === id)
}

/**
 * Whether a group offers anything to pick.
 *
 * The worker reports a group before its option list resolves, so a surface that
 * renders on the group's mere presence gets a chip that opens onto nothing, or
 * a submenu that is a dead end. Both composer settings surfaces apply this one
 * test -- the `[+]` menu when it lists submenus, the status bar when it decides
 * which chips to show -- so they cannot disagree about which groups are worth
 * showing.
 */
export function hasOptions(group: AvailableOptionGroup | undefined): boolean {
  return !!group && group.options.length > 0
}

/**
 * The sentence describing what selecting `option` ALSO changes, or undefined when it
 * changes nothing else.
 *
 * The worker declares the consequence on the option itself (AvailableOption.clears), so
 * the picker can say it before the click instead of leaving the user to notice that a
 * second axis moved. Labels come from the live catalog, so the sentence names what the
 * user sees rather than the wire ids.
 */
export function optionSideEffectText(
  optionGroups: readonly AvailableOptionGroup[] | undefined,
  option: AvailableOption,
): string | undefined {
  // `?? []` because a catalog object does not always come from a decoded proto: the tab
  // store and the tests build option literals by hand, and a missing repeated field must
  // read as "settles nothing" rather than throw while a picker is rendering.
  const parts = (option.clears ?? []).map((effect) => {
    const target = optionGroup(optionGroups, effect.groupId)
    if (!target)
      return undefined
    const value = target.options.find(o => o.id === effect.value)
    return `${target.label || effect.groupId} to ${value?.name || effect.value}`
  }).filter((part): part is string => !!part)
  return parts.length > 0
    ? `Also sets ${parts.join(' and ')}.`
    : undefined
}

/** Whether the catalog holds `id` AND that group offers at least one option. */
export function groupHasOptions(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string): boolean {
  return hasOptions(optionGroup(optionGroups, id))
}

/**
 * The effective current value for an option group: the optimistically-updated value from
 * `optionValues` (keyed by group id) if set, else the catalog group's confirmed
 * `currentValue`. The two are equivalent only because `optionValues` never stores an empty
 * string (setOptionValue deletes the key on empty), so `||` is never fooled by a stored "".
 * Centralizing the precedence keeps the panel's read (currentForGroup) and the store's
 * overlay projection (agentTabOptionGroups) from drifting.
 */
export function effectiveCurrent(optionValues: Record<string, string> | undefined, group: AvailableOptionGroup | undefined): string {
  const id = group?.id ?? ''
  const stored = optionValues?.[id]
  if (stored === '') {
    // Invariant violation: optionValues must never store an empty string (setOptionValue
    // deletes the key on empty). An empty stored value means a raw write bypassed
    // setOptionValue, and the `||` below would silently fall through to the catalog current as
    // if the override didn't exist -- masking a deliberate clear. Warn so the bug surfaces.
    console.warn(`effectiveCurrent: option "${id}" has an empty stored value (should be deleted, not stored as "")`)
  }
  return stored || group?.currentValue || ''
}

/**
 * Build a plan-mode `currentMode` reader: `agent => agent.optionValues?.[groupKey] ||
 * defaultValue`. Every provider's plan-mode config derives its current value the same way
 * from its own group key + non-plan default, so this keeps the three definitions (Claude,
 * Codex, ACP) from re-implementing -- and drifting on -- the same expression.
 */
export function currentModeFor(groupKey: string, defaultValue: string): (agent: { optionValues?: Record<string, string> }) => string {
  return agent => agent.optionValues?.[groupKey] || defaultValue
}

/**
 * Build a provider's `planMode` config from its group key, plan value, and non-plan default.
 * Every provider (Claude, Codex, ACP) stores the plan toggle as a value in `optionValues`
 * under a group key, differing only in which key/value -- so this assembles the whole 4-field
 * shape in one place. Threading `groupKey`/`defaultValue` through `currentModeFor` here makes
 * it mechanically impossible for the `currentMode` reader's key/default to drift from the
 * sibling fields, which an inline literal spelled each of them twice and could.
 */
export function buildPlanMode(groupKey: string, planValue: string, defaultValue: string) {
  return {
    groupKey,
    currentMode: currentModeFor(groupKey, defaultValue),
    planValue,
    defaultValue,
  }
}

/**
 * Reuse each previous group's object reference for any group in `next` whose
 * content is unchanged (matched by id), returning `prev` outright when nothing
 * changed. The worker re-decodes and re-broadcasts the whole catalog on every
 * status push, so a single changed group (e.g. effort after picking a tier)
 * would otherwise hand every other group a fresh reference too -- recreating
 * their `<For>`/`<Index>` rows and racing a click on, say, the unchanged model
 * radio. Per-group reference stability keeps the untouched groups' DOM intact
 * while still surfacing the one that changed.
 */
export function mergeStableOptionGroupRefs(next: AvailableOptionGroup[], prev: AvailableOptionGroup[]): AvailableOptionGroup[] {
  if (next === prev)
    return next
  const prevById = new Map(prev.map(g => [g.id, g]))
  const out = next.map((g) => {
    const old = prevById.get(g.id)
    return old && equals(AvailableOptionGroupSchema, g, old)
      ? old
      : g
  })
  // Whole-array reuse when every group (and the ordering) is unchanged.
  if (out.length === prev.length && out.every((g, i) => g === prev[i]))
    return prev
  return out
}

/** Resolve the display label for an option-group id. */
export function optionGroupLabel(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string): string {
  const group = optionGroup(optionGroups, id)
  return group?.label || id
}

/** Resolve the provider-default option id for a group (its backend `defaultValue`). */
export function optionGroupDefaultValue(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string): string {
  const group = optionGroup(optionGroups, id)
  if (!group || group.options.length === 0)
    return ''
  // Only the backend-declared defaultValue is a trustworthy default. Do NOT fall back to
  // options[0]: effort / thought_level groups are sorted strongest-first, so the first
  // option is the MOST aggressive tier -- guessing it would silently preselect e.g.
  // "xhigh" for a group whose default the server hasn't reported (a transient empty
  // current on first handshake). An empty result lets the select render unselected
  // rather than wrong.
  return group.defaultValue || ''
}

/** Whether `value` is one of the options the group currently offers. */
export function valueValidForGroup(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string, value: string): boolean {
  return optionGroup(optionGroups, id)?.options.some(o => o.id === value) ?? false
}

/**
 * The current value if the group still offers it, else the group's default.
 *
 * The EFFORT group never falls back: an effort that is empty, or that the group no
 * longer offers, resolves to "" (no selection). An empty effort is one that nobody
 * chose, and the agent's own configuration decides its level, so neither Auto nor the
 * group's default may look selected -- Auto would then look already chosen, and the
 * user could not choose it. An effort the group no longer offers is a tier left over
 * from an optimistic model switch (e.g. "ultracode" from Opus after a switch to a
 * model that lacks it). The backend clears such a tier, so no selection also matches
 * the settled value until the agent reports the level that it runs.
 *
 * The MODEL group falls back to its first option:
 * a provider with a dynamic catalog can report a model list before
 * any current/default model resolves, and unlike effort/thought tiers (sorted
 * strongest-first, where guessing options[0] would preselect the most aggressive tier)
 * the model list has no dangerous first entry -- it is the catalog's most-preferred model,
 * so showing it beats rendering the picker blank. Other groups keep the blank-over-wrong
 * behavior, since their first option may be a meaningful non-default selection.
 */
export function currentValueOrDefault(optionGroups: readonly AvailableOptionGroup[] | undefined, id: string, value: string): string {
  if (valueValidForGroup(optionGroups, id, value))
    return value
  if (id === OPTION_ID_EFFORT)
    return ''
  const def = optionGroupDefaultValue(optionGroups, id)
  if (def)
    return def
  if (id === OPTION_ID_MODEL)
    return optionGroup(optionGroups, id)?.options[0]?.id ?? ''
  return ''
}

/**
 * The value a group's UI should show as selected: the effective current value
 * (optimistic override, else the catalog's confirmed value), clamped to an
 * option the group still offers.
 *
 * Every reader of a group's selection must use this one expression. The chip
 * label, the radio that renders checked, and a provider action's "already
 * applied" test all compare against the selection, so a site that clamped
 * differently would disable an action the picker shows as unselected — or the
 * reverse.
 */
export function resolvedCurrent(optionGroups: readonly AvailableOptionGroup[] | undefined, optionValues: Record<string, string> | undefined, groupId: string): string {
  const raw = effectiveCurrent(optionValues, optionGroup(optionGroups, groupId))
  return currentValueOrDefault(optionGroups, groupId, raw)
}

/** The context window of a model in tokens. */
export interface ModelContextWindow {
  tokens: number
  /** The model catalog of the Worker supplies the window, because the agent states none. */
  estimated: boolean
}

/** Context window of the currently-selected model, or undefined if unknown. */
export function selectedModelContextWindow(optionGroups: readonly AvailableOptionGroup[] | undefined, modelId: string): ModelContextWindow | undefined {
  const opt = optionGroup(optionGroups, OPTION_ID_MODEL)?.options.find(o => o.id === modelId)
  return opt && opt.contextWindow > 0n
    ? {
        tokens: Number(opt.contextWindow),
        estimated: opt.contextWindowEstimated,
      }
    : undefined
}
