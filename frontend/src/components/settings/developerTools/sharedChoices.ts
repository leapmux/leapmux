import type { InspectSetupResponse, SetupKey, SetupOption, SetupPredecessor, SetupRepair } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { SetupDirectory, SetupIntentSchema, SetupMode, SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'

const KNOWN_SKILL_TARGETS = new Map<string, string>([
  ['agents', 'Shared agents'],
  ['claude', 'Claude Code'],
  ['codex', 'Codex'],
  ['cursor', 'Cursor'],
  ['gemini', 'Gemini'],
  ['antigravity', 'Antigravity'],
])

export function skillTargetMeta(target: string): { label: string } {
  const trimmed = target.trim()
  if (!trimmed)
    return { label: 'Unknown directory' }
  const known = KNOWN_SKILL_TARGETS.get(trimmed.toLowerCase())
  if (known)
    return { label: known }
  const formatted = trimmed.replaceAll(/[-_]+/g, ' ')
  return { label: formatted.charAt(0).toUpperCase() + formatted.slice(1) }
}

export const toolLabels: Record<SetupTool, string> = {
  [SetupTool.UNSPECIFIED]: 'Tools',
  [SetupTool.COMMANDS]: 'Command-line tools',
  [SetupTool.COMPLETION]: 'Shell completion',
  [SetupTool.SKILLS]: 'Agent Skills',
}
export const shellLabels: Record<SetupShell, string> = {
  [SetupShell.UNSPECIFIED]: 'Shell',
  [SetupShell.BASH]: 'Bash',
  [SetupShell.ZSH]: 'zsh',
  [SetupShell.FISH]: 'fish',
  [SetupShell.NUSHELL]: 'Nushell',
  [SetupShell.ELVISH]: 'Elvish',
  [SetupShell.POWERSHELL]: 'PowerShell',
}

export interface Field {
  id: string
  label: string
  group: SetupTool
  option: SetupOption
  shell?: SetupShell
  problem?: string
}
export type Overrides = Readonly<Record<string, boolean>>
export interface DirectOverrides {
  readonly values: Overrides
  /** Skill targets auto-selected when enabling a skill on a host with no active targets. */
  readonly autoSelected: ReadonlySet<string>
}
export const EMPTY_DIRECT_OVERRIDES: DirectOverrides = {
  values: {},
  autoSelected: new Set(),
}

export function fieldsFor(host: InspectSetupResponse): Field[] {
  const profiles = new Map(host.installedShells.map(p => [p.profileId, p]))
  const profileCounts = new Map<string, number>()
  const profileProblems = new Map<string, string>()
  for (const profile of profiles.values()) {
    const group = profileGroup(profile)
    profileCounts.set(group, (profileCounts.get(group) ?? 0) + 1)
  }
  for (const resource of host.resources) {
    if (resource.state !== SetupState.NEEDS_REVIEW && resource.state !== SetupState.UNAVAILABLE)
      continue
    // One inspected file may serve several profile IDs.
    for (const key of [resource.key, ...resource.qualifiers]) {
      if (key?.option.case === 'startupProfileId')
        profileProblems.set(key.option.value, resource.reason || 'This startup file is unavailable.')
    }
  }
  return host.options.flatMap((option) => {
    const key = option.key?.option
    if (!key?.case)
      return []
    const id = `${key.case}:${key.case === 'startupUpdates'
      ? ''
      : key.value}`
    switch (key.case) {
      case 'tool': return [
        {
          option,
          id,
          label: toolLabels[key.value],
          group: key.value,
        },
      ]
      case 'cliDirectory': return [
        {
          option,
          id,
          label: key.value === SetupDirectory.USER
            ? 'User CLI directory'
            : 'System CLI directory',
          group: SetupTool.COMMANDS,
        },
      ]
      case 'completion': return [
        {
          option,
          id,
          label: shellLabels[key.value],
          group: SetupTool.COMPLETION,
        },
      ]
      case 'startupProfileId': {
        const profile = profiles.get(key.value)
        if (!profile)
          return []
        const group = profileGroup(profile)
        const ambiguous = (profileCounts.get(group) ?? 0) > 1
        const label = [profile.edition, profile.profileScope, ambiguous && profile.executable].filter(Boolean).join(' · ')
        const problem = profileProblems.get(profile.profileId) ?? (!option.applicable
          ? option.reason || 'This startup file is unavailable.'
          : undefined)
        return [
          {
            option,
            id: ambiguous
              ? JSON.stringify([group, profile.executable])
              : group,
            label,
            group: SetupTool.COMPLETION,
            shell: profile.shell,
            ...(problem === undefined
              ? {}
              : { problem }),
          },
        ]
      }
      case 'skillName': return [
        {
          option,
          id,
          label: key.value,
          group: SetupTool.SKILLS,
        },
      ]
      case 'skillTarget': return [
        {
          option,
          id,
          label: skillTargetMeta(key.value).label,
          group: SetupTool.SKILLS,
        },
      ]
      case 'startupUpdates': return [
        {
          option,
          id,
          label: 'Keep skills updated when Worker starts',
          group: SetupTool.SKILLS,
        },
      ]
      default: return []
    }
  })
}

function profileGroup(profile: InspectSetupResponse['installedShells'][number]) {
  return JSON.stringify([
    'profile',
    profile.shell,
    profile.edition,
    profile.profileScope,
  ])
}

export function initialChoice(option: SetupOption): boolean {
  return option.savedChoice ?? option.selectedByDefault
}

export function effectiveChoice(field: Field, overrides: Overrides) {
  return overrides[field.id] ?? initialChoice(field.option)
}

function available(field: Field, fields: Field[], overrides: Overrides) {
  if (!field.option.applicable || field.problem)
    return false
  if (field.option.key?.option.case === 'tool' || field.option.key?.option.case === 'startupUpdates')
    return true
  const tool = fields.find(f => f.option.key?.option.case === 'tool' && f.group === field.group)
  if (!tool || !effectiveChoice(tool, overrides))
    return false
  if (!field.shell)
    return true
  const shell = fields.find(f => f.option.key?.option.case === 'completion' && f.option.key.option.value === field.shell)
  return !!shell && effectiveChoice(shell, overrides)
}

function physicalChoiceId(key: SetupKey['option']) {
  if (!key.case)
    return undefined
  return key.case === 'startupUpdates'
    ? 'startupUpdates:'
    : `${key.case}:${key.value}`
}

export function selectedResourceRevisions(host: InspectSetupResponse, overrides: Overrides) {
  const fields = fieldsFor(host)
  const selectedKeys = new Set(fields.flatMap((field) => {
    const key = field.option.key && physicalChoiceId(field.option.key.option)
    return key && available(field, fields, overrides) && effectiveChoice(field, overrides)
      ? [key]
      : []
  }))
  return matchResourceRevisions(host, selectedKeys)
}

function matchResourceRevisions(host: InspectSetupResponse, selectedKeys: ReadonlySet<string>) {
  return new Map(host.resources.flatMap((resource) => {
    const included = [resource.key, ...resource.qualifiers].every((key) => {
      const id = key && physicalChoiceId(key.option)
      return id !== undefined && selectedKeys.has(id)
    })
    return included
      ? [
          [resource.id, resource.revision] as const,
        ]
      : []
  }))
}

function fieldReason(host: InspectSetupResponse, field: Field): string | undefined {
  const reason = field.problem ?? (!field.option.applicable && field.option.reason)
  return reason
    ? `${host.account}@${host.hostname} · ${reason}`
    : undefined
}

export interface SharedField {
  field: Field
  eligible: Field[]
  entries: { host: InspectSetupResponse, field: Field }[]
  machines: Set<InspectSetupResponse>
  reasons: Set<string>
}

export function sharedFields(hosts: InspectSetupResponse[], overrides: Overrides) {
  const byId = new Map<string, SharedField>()
  for (const host of hosts) {
    const fields = fieldsFor(host)
    for (const field of fields) {
      const row = byId.get(field.id) ?? {
        field,
        eligible: [],
        entries: [],
        machines: new Set(),
        reasons: new Set(),
      }
      row.entries.push({ host, field })
      if (available(field, fields, overrides)) {
        row.eligible.push(field)
        row.machines.add(host)
      }
      const reason = fieldReason(host, field)
      if (reason)
        row.reasons.add(reason)
      byId.set(field.id, row)
    }
  }
  return byId
}

/** Builds initial tool-selection overrides for recommended setup, tool actions, uninstall, and recovery flows. */
export function initialTask(hosts: InspectSetupResponse[], requested?: SetupTool): Overrides {
  if (requested) {
    return Object.fromEntries([SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS].map(tool => [`tool:${tool}`, tool === requested]))
  }
  const hasSelectedSkills = hosts.some(host => host.options.some(o => o.applicable && o.key?.option.case === 'tool'
    && o.key.option.value === SetupTool.SKILLS && initialChoice(o)))
  return hasSelectedSkills
    ? {}
    : { [`tool:${SetupTool.SKILLS}`]: false }
}

export function setOverride(values: Overrides, id: string, value: boolean | undefined, eligible: Field[], task: Overrides = {}): Overrides {
  const next = { ...values }
  if (value === undefined || eligible.every(field => effectiveChoice(field, task) === value))
    delete next[id]
  else
    next[id] = value
  return next
}

export function projectChoices(host: InspectSetupResponse, overrides: Overrides, mode = SetupMode.CONFIGURE, repairs: SetupRepair[] = [], predecessors: SetupPredecessor[] = []) {
  const fields = fieldsFor(host)
  const tools: SetupTool[] = []
  const changes: { key: SetupKey, selected: boolean }[] = []
  for (const field of fields) {
    if (!available(field, fields, overrides))
      continue
    const key = field.option.key!
    if (mode === SetupMode.UNINSTALL_SKILLS && key.option.case === 'startupUpdates')
      continue
    if (key.option.case === 'tool') {
      if (effectiveChoice(field, overrides))
        tools.push(key.option.value)
    }
    else if (overrides[field.id] !== undefined && initialChoice(field.option) !== overrides[field.id]) {
      changes.push({ key, selected: overrides[field.id]! })
    }
  }
  return create(SetupIntentSchema, {
    destinationId: host.destinationId,
    mode,
    tools,
    changes,
    repairs,
    predecessors,
  })
}

// ---------------------------------------------------------------------------
// Direct-edit baseline, eligibility, overrides, and intent projection
// ---------------------------------------------------------------------------

function isPresentDirectState(state: SetupState): boolean {
  return state !== SetupState.ABSENT
    && state !== SetupState.UNSPECIFIED
    && state !== SetupState.UNAVAILABLE
    && state !== SetupState.NEEDS_REVIEW
}

interface HostDirectIndex {
  resourcePresence: Map<string, boolean>
  skillsSaved: boolean
}

function indexHostDirect(host: InspectSetupResponse): HostDirectIndex {
  const resourcePresence = new Map<string, boolean>()
  for (const r of host.resources) {
    const key = r.key?.option
    if (key?.case !== 'cliDirectory' && key?.case !== 'completion')
      continue
    const id = `${key.case}:${key.value}`
    const present = isPresentDirectState(r.state)
    const prev = resourcePresence.get(id)
    resourcePresence.set(id, prev === undefined
      ? present
      : prev && present)
  }
  const skillsTool = host.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)
  return {
    resourcePresence,
    skillsSaved: skillsTool?.savedChoice !== undefined,
  }
}

function directBaselineWithIndex(field: Field, index: HostDirectIndex): boolean {
  const key = field.option.key?.option
  if (!key?.case)
    return false
  switch (key.case) {
    case 'cliDirectory':
    case 'completion':
      return index.resourcePresence.get(`${key.case}:${key.value}`) ?? false
    case 'startupProfileId':
    case 'startupUpdates':
      return initialChoice(field.option)
    case 'skillTarget':
    case 'skillName':
      return index.skillsSaved
        ? initialChoice(field.option)
        : false
    default:
      return initialChoice(field.option)
  }
}

export function directBaseline(host: InspectSetupResponse, field: Field): boolean {
  return directBaselineWithIndex(field, indexHostDirect(host))
}

export function effectiveDirect(host: InspectSetupResponse, field: Field, overrides: Overrides): boolean {
  return overrides[field.id] ?? directBaseline(host, field)
}

function effectiveDirectWithIndex(field: Field, overrides: Overrides, index: HostDirectIndex): boolean {
  return overrides[field.id] ?? directBaselineWithIndex(field, index)
}

function isEligibleDirect(field: Field, fields: Field[], overrides: Overrides, index: HostDirectIndex): boolean {
  if (!field.option.applicable || field.problem)
    return false
  const key = field.option.key?.option
  if (!key?.case)
    return false
  switch (key.case) {
    case 'cliDirectory':
    case 'completion':
      return !directBaselineWithIndex(field, index)
    case 'startupProfileId': {
      const shell = fields.find(f => f.option.key?.option.case === 'completion' && f.option.key.option.value === field.shell)
      return !!shell && (directBaselineWithIndex(shell, index) || (shell.option.applicable && overrides[shell.id] === true))
    }
    case 'skillTarget':
    case 'skillName':
    case 'startupUpdates':
      return true
    default:
      return false
  }
}

function hasEligibleOverriddenProfileInFamily(shell: SetupShell, fields: Field[], overrides: Overrides, index: HostDirectIndex): boolean {
  const completionField = fields.find(f => f.option.key?.option.case === 'completion' && f.option.key.option.value === shell)
  if (!completionField)
    return false
  const shellActive = directBaselineWithIndex(completionField, index)
    || (completionField.option.applicable && overrides[completionField.id] === true)
  if (!shellActive)
    return false
  return fields.some(f => f.option.key?.option.case === 'startupProfileId'
    && f.shell === shell
    && f.option.applicable
    && !f.problem
    && overrides[f.id] !== undefined
    && overrides[f.id] !== initialChoice(f.option))
}

export interface DirectHostField {
  host: InspectSetupResponse
  field: Field
}

export interface DirectField {
  field: Field
  entries: DirectHostField[]
  /** Entries that are either applicable or already installed (excludes inapplicable absent hosts from checkbox counts). */
  activeEntries: DirectHostField[]
  eligible: DirectHostField[]
  reasons: Set<string>
}

export function directFields(hosts: InspectSetupResponse[], overrides: Overrides): Map<string, DirectField> {
  const byId = new Map<string, DirectField>()
  for (const host of hosts) {
    const fields = fieldsFor(host)
    const index = indexHostDirect(host)
    for (const field of fields) {
      if (field.option.key?.option.case === 'tool')
        continue
      const row = byId.get(field.id) ?? {
        field,
        entries: [],
        activeEntries: [],
        eligible: [],
        reasons: new Set(),
      }
      row.entries.push({ host, field })
      if ((field.option.applicable && !field.problem) || directBaselineWithIndex(field, index))
        row.activeEntries.push({ host, field })
      if (isEligibleDirect(field, fields, overrides, index))
        row.eligible.push({ host, field })
      const reason = fieldReason(host, field)
      if (reason)
        row.reasons.add(reason)
      byId.set(field.id, row)
    }
  }
  return byId
}

function pruneUnusedAutoTargets(
  hostData: readonly { fields: Field[], index: HostDirectIndex }[],
  next: Record<string, boolean>,
  nextAuto: Set<string>,
): boolean {
  let changed = false
  for (const targetId of [...nextAuto]) {
    if (next[targetId] !== true) {
      nextAuto.delete(targetId)
      changed = true
      continue
    }
    const stillNeeded = hostData.some(({ fields, index }) => {
      const hasApplicableTarget = fields.some(f => f.id === targetId && f.option.applicable)
      if (!hasApplicableTarget)
        return false
      const hasBaselineTarget = fields.some(f => f.option.key?.option.case === 'skillTarget'
        && f.option.applicable
        && directBaselineWithIndex(f, index))
      if (hasBaselineTarget)
        return false
      return fields.some(f => f.option.key?.option.case === 'skillName'
        && f.option.applicable
        && effectiveDirectWithIndex(f, next, index))
    })
    if (!stillNeeded) {
      delete next[targetId]
      nextAuto.delete(targetId)
      changed = true
    }
  }
  return changed
}

export function applyDirectOverrides(
  hosts: InspectSetupResponse[],
  state: DirectOverrides,
  ids: readonly string[],
  value: boolean | undefined,
): DirectOverrides {
  if (!ids.length)
    return state
  const hostData = hosts.map(host => ({
    host,
    fields: fieldsFor(host),
    index: indexHostDirect(host),
  }))
  const next: Record<string, boolean> = { ...state.values }
  const nextAuto = new Set<string>(state.autoSelected)
  const enabledSkillIds: string[] = []
  let disabledSkill = false

  for (const id of ids) {
    const eligible: { field: Field, index: HostDirectIndex }[] = []
    let fieldCase: SetupKey['option']['case'] | undefined
    for (const { fields, index } of hostData) {
      for (const field of fields) {
        if (field.id !== id || field.option.key?.option.case === 'tool')
          continue
        fieldCase ??= field.option.key?.option.case
        if (isEligibleDirect(field, fields, next, index))
          eligible.push({ field, index })
      }
    }
    if (fieldCase === 'skillTarget')
      nextAuto.delete(id)
    if (value === undefined || !eligible.length || eligible.every(({ field, index }) => directBaselineWithIndex(field, index) === value))
      delete next[id]
    else
      next[id] = value
    if (fieldCase === 'skillName') {
      if (value === true)
        enabledSkillIds.push(id)
      else
        disabledSkill = true
    }
  }

  // Turning a skill ON when selected hosts have zero active targets auto-selects an applicable default target
  // without overriding an explicit user override or another selected machine's saved opt-out.
  for (const skillId of enabledSkillIds) {
    const hostsNeedingTarget = hostData.filter(({ fields, index }) => {
      const hasApplicableSkill = fields.some(f => f.id === skillId && f.option.applicable)
      if (!hasApplicableSkill)
        return false
      const targets = fields.filter(f => f.option.key?.option.case === 'skillTarget' && f.option.applicable)
      return !targets.some(t => effectiveDirectWithIndex(t, next, index))
    })
    if (hostsNeedingTarget.length > 0) {
      const candidateTargetIds = [
        ...new Set(hostsNeedingTarget.flatMap(({ fields }) => fields
          .filter(f => f.option.key?.option.case === 'skillTarget' && f.option.applicable && f.option.selectedByDefault)
          .map(f => f.id))),
      ]
      for (const targetId of candidateTargetIds) {
        if (next[targetId] !== undefined)
          continue
        const applicableOnAllNeeding = hostsNeedingTarget.every(({ fields }) => fields
          .some(f => f.id === targetId && f.option.applicable && f.option.selectedByDefault))
        if (!applicableOnAllNeeding)
          continue
        const anySavedFalse = hostData.some(({ fields }) => fields
          .some(f => f.id === targetId && f.option.savedChoice === false))
        if (anySavedFalse)
          continue
        next[targetId] = true
        nextAuto.add(targetId)
        break
      }
    }
  }

  // Clear auto-selected targets once no host needing them retains an active skill.
  if (disabledSkill && nextAuto.size > 0)
    pruneUnusedAutoTargets(hostData, next, nextAuto)

  // Keep autoSelected strictly aligned with active true overrides.
  for (const targetId of [...nextAuto]) {
    if (next[targetId] !== true)
      nextAuto.delete(targetId)
  }

  return { values: next, autoSelected: nextAuto }
}

export function applyDirectOverride(hosts: InspectSetupResponse[], state: DirectOverrides, id: string, value: boolean | undefined): DirectOverrides {
  return applyDirectOverrides(hosts, state, [id], value)
}

export function pruneDirectOverrides(hosts: InspectSetupResponse[], state: DirectOverrides): DirectOverrides {
  const keys = Object.keys(state.values)
  if ((!keys.length && !state.autoSelected.size) || !hosts.length)
    return state
  const rows = directFields(hosts, state.values)
  let changed = false
  let prunedSkill = false
  const next: Record<string, boolean> = {}
  for (const key of keys) {
    if (rows.get(key)?.eligible.length) {
      next[key] = state.values[key]!
    }
    else {
      changed = true
      if (rows.get(key)?.field.option.key?.option.case === 'skillName' || key.startsWith('skillName:'))
        prunedSkill = true
    }
  }
  const nextAuto = new Set<string>()
  for (const targetId of state.autoSelected) {
    if (next[targetId] === true)
      nextAuto.add(targetId)
    else
      changed = true
  }
  if (prunedSkill && nextAuto.size > 0) {
    const hostData = hosts.map(host => ({
      fields: fieldsFor(host),
      index: indexHostDirect(host),
    }))
    if (pruneUnusedAutoTargets(hostData, next, nextAuto))
      changed = true
  }
  return changed
    ? { values: next, autoSelected: nextAuto }
    : state
}

export function pendingChangeCount(
  hosts: InspectSetupResponse[],
  overrides: Overrides,
  precomputedRows?: Map<string, DirectField>,
): number {
  const rows = precomputedRows ?? directFields(hosts, overrides)
  const indices = new Map(hosts.map(host => [
    host,
    indexHostDirect(host),
  ]))
  let count = 0
  for (const [id, row] of rows) {
    if (!Object.hasOwn(overrides, id))
      continue
    const value = overrides[id]
    if (row.eligible.some(({ host, field }) => directBaselineWithIndex(field, indices.get(host) ?? indexHostDirect(host)) !== value))
      count++
  }
  return count
}

interface DirectSelection {
  fields: Field[]
  index: HostDirectIndex
  cliFields: Field[]
  includeCommands: boolean
  completionFields: Field[]
  completionTargets: Map<SetupShell, boolean>
  includeCompletion: boolean
  skillFields: Field[]
  includeSkills: boolean
  startupUpdates: Field | undefined
}

function resolveDirectSelection(host: InspectSetupResponse, overrides: Overrides): DirectSelection {
  const fields = fieldsFor(host)
  const index = indexHostDirect(host)

  const cliFields = fields.filter(f => f.option.key?.option.case === 'cliDirectory')
  const includeCommands = cliFields.some(f => isEligibleDirect(f, fields, overrides, index) && overrides[f.id] === true)

  const completionFields = fields.filter(f => f.option.key?.option.case === 'completion')
  const completionTargets = new Map<SetupShell, boolean>()
  for (const cf of completionFields) {
    const shell = cf.option.key!.option.case === 'completion'
      ? cf.option.key!.option.value
      : SetupShell.UNSPECIFIED
    const target = (isEligibleDirect(cf, fields, overrides, index) && overrides[cf.id] === true)
      || hasEligibleOverriddenProfileInFamily(shell, fields, overrides, index)
    completionTargets.set(shell, target)
  }
  const includeCompletion = [
    ...completionTargets.values(),
  ].some(Boolean)

  const skillFields = fields.filter(f => f.option.key?.option.case === 'skillName' || f.option.key?.option.case === 'skillTarget')
  const includeSkills = skillFields.some(f => f.option.applicable && overrides[f.id] !== undefined && overrides[f.id] !== directBaselineWithIndex(f, index))

  const startupUpdates = fields.find(f => f.option.key?.option.case === 'startupUpdates' && f.option.applicable)

  return {
    fields,
    index,
    cliFields,
    includeCommands,
    completionFields,
    completionTargets,
    includeCompletion,
    skillFields,
    includeSkills,
    startupUpdates,
  }
}

export function projectDirectEdit(
  host: InspectSetupResponse,
  overrides: Overrides,
  repairs: SetupRepair[] = [],
  predecessors: SetupPredecessor[] = [],
) {
  const sel = resolveDirectSelection(host, overrides)
  const tools: SetupTool[] = []
  const changes: { key: SetupKey, selected: boolean }[] = []

  if (sel.includeCommands) {
    tools.push(SetupTool.COMMANDS)
    for (const f of sel.cliFields) {
      const target = isEligibleDirect(f, sel.fields, overrides, sel.index) && overrides[f.id] === true
      if (target !== initialChoice(f.option))
        changes.push({ key: f.option.key!, selected: target })
    }
  }

  if (sel.includeCompletion) {
    tools.push(SetupTool.COMPLETION)
    for (const cf of sel.completionFields) {
      const shell = cf.option.key!.option.case === 'completion'
        ? cf.option.key!.option.value
        : SetupShell.UNSPECIFIED
      const target = sel.completionTargets.get(shell) ?? false
      if (target !== initialChoice(cf.option))
        changes.push({ key: cf.option.key!, selected: target })
    }
    for (const pf of sel.fields) {
      if (pf.option.key?.option.case !== 'startupProfileId' || !pf.option.applicable || pf.problem)
        continue
      if (pf.shell === undefined || !sel.completionTargets.get(pf.shell))
        continue
      const eff = effectiveDirectWithIndex(pf, overrides, sel.index)
      if (eff !== initialChoice(pf.option))
        changes.push({ key: pf.option.key!, selected: eff })
    }
  }

  if (sel.includeSkills) {
    tools.push(SetupTool.SKILLS)
    for (const sf of sel.skillFields) {
      if (sf.option.applicable) {
        const eff = effectiveDirectWithIndex(sf, overrides, sel.index)
        if (eff !== initialChoice(sf.option))
          changes.push({ key: sf.option.key!, selected: eff })
      }
      else if (sf.option.key?.option.case === 'skillTarget' && !directBaselineWithIndex(sf, sel.index) && initialChoice(sf.option) === true) {
        changes.push({ key: sf.option.key, selected: false })
      }
    }
  }

  if (sel.startupUpdates && overrides[sel.startupUpdates.id] !== undefined && overrides[sel.startupUpdates.id] !== initialChoice(sel.startupUpdates.option)) {
    changes.push({ key: sel.startupUpdates.option.key!, selected: overrides[sel.startupUpdates.id]! })
  }

  return create(SetupIntentSchema, {
    destinationId: host.destinationId,
    mode: SetupMode.CONFIGURE,
    tools,
    changes,
    repairs,
    predecessors,
  })
}

export function selectedDirectResourceRevisions(host: InspectSetupResponse, overrides: Overrides) {
  const sel = resolveDirectSelection(host, overrides)
  const selectedKeys = new Set<string>()

  if (sel.includeCommands) {
    selectedKeys.add(`tool:${SetupTool.COMMANDS}`)
    for (const f of sel.cliFields) {
      if (isEligibleDirect(f, sel.fields, overrides, sel.index) && overrides[f.id] === true) {
        const key = f.option.key && physicalChoiceId(f.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  if (sel.includeCompletion) {
    selectedKeys.add(`tool:${SetupTool.COMPLETION}`)
    for (const cf of sel.completionFields) {
      const shell = cf.option.key!.option.case === 'completion'
        ? cf.option.key!.option.value
        : SetupShell.UNSPECIFIED
      if (sel.completionTargets.get(shell)) {
        const key = cf.option.key && physicalChoiceId(cf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
    for (const pf of sel.fields) {
      if (pf.option.key?.option.case !== 'startupProfileId' || !pf.option.applicable || pf.problem)
        continue
      if (pf.shell !== undefined && sel.completionTargets.get(pf.shell) && effectiveDirectWithIndex(pf, overrides, sel.index)) {
        const key = pf.option.key && physicalChoiceId(pf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  if (sel.includeSkills) {
    selectedKeys.add(`tool:${SetupTool.SKILLS}`)
    for (const sf of sel.skillFields) {
      if (sf.option.applicable && effectiveDirectWithIndex(sf, overrides, sel.index)) {
        const key = sf.option.key && physicalChoiceId(sf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  if (sel.startupUpdates && effectiveDirectWithIndex(sel.startupUpdates, overrides, sel.index))
    selectedKeys.add('startupUpdates:')

  return matchResourceRevisions(host, selectedKeys)
}
