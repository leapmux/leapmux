import type { InspectSetupResponse, SetupKey, SetupOption, SetupPredecessor, SetupRepair } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { SetupDirectory, SetupIntentSchema, SetupMode, SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { skillTargetMeta } from './setupPresentation'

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

export interface SharedField {
  field: Field
  eligible: Field[]
  machines: Set<InspectSetupResponse>
  installed: number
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
        installed: 0,
        machines: new Set(),
        reasons: new Set(),
      }
      if (field.option.key?.option.case === 'completion')
        row.installed++
      if (available(field, fields, overrides)) {
        row.eligible.push(field)
        row.machines.add(host)
      }
      const reason = field.problem ?? (!field.option.applicable && field.option.reason)
      if (reason)
        row.reasons.add(`${host.account}@${host.hostname} · ${reason}`)
      byId.set(field.id, row)
    }
  }
  return byId
}
/** The task selected on the status page applies to machines added later. */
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

export function directBaseline(host: InspectSetupResponse, field: Field): boolean {
  const key = field.option.key?.option
  if (!key?.case)
    return false
  switch (key.case) {
    case 'cliDirectory': {
      const matching = host.resources.filter(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === key.value)
      return matching.length > 0 && matching.every(r => r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
    }
    case 'completion': {
      const matching = host.resources.filter(r => r.key?.option.case === 'completion' && r.key.option.value === key.value)
      return matching.length > 0 && matching.every(r => r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
    }
    case 'startupProfileId':
    case 'startupUpdates':
      return initialChoice(field.option)
    case 'skillTarget':
    case 'skillName': {
      const skillsTool = host.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)
      if (skillsTool?.savedChoice !== undefined)
        return initialChoice(field.option)
      return false
    }
    default:
      return initialChoice(field.option)
  }
}

export function effectiveDirect(host: InspectSetupResponse, field: Field, overrides: Overrides): boolean {
  return overrides[field.id] ?? directBaseline(host, field)
}

function isEligibleDirect(host: InspectSetupResponse, field: Field, fields: Field[], overrides: Overrides): boolean {
  if (!field.option.applicable || field.problem)
    return false
  const key = field.option.key?.option
  if (!key?.case)
    return false
  switch (key.case) {
    case 'cliDirectory':
    case 'completion':
      return !directBaseline(host, field)
    case 'startupProfileId': {
      const shell = fields.find(f => f.option.key?.option.case === 'completion' && f.option.key.option.value === field.shell)
      return !!shell && (directBaseline(host, shell) || (shell.option.applicable && overrides[shell.id] === true))
    }
    case 'skillTarget':
    case 'skillName':
    case 'startupUpdates':
      return true
    default:
      return false
  }
}

function hasEligibleOverriddenProfileInFamily(host: InspectSetupResponse, shell: SetupShell, fields: Field[], overrides: Overrides): boolean {
  const completionField = fields.find(f => f.option.key?.option.case === 'completion' && f.option.key.option.value === shell)
  if (!completionField)
    return false
  const shellActive = directBaseline(host, completionField) || (completionField.option.applicable && overrides[completionField.id] === true)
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
  eligible: DirectHostField[]
  machines: Set<InspectSetupResponse>
  installed: number
  reasons: Set<string>
}

export function directFields(hosts: InspectSetupResponse[], overrides: Overrides): Map<string, DirectField> {
  const byId = new Map<string, DirectField>()
  for (const host of hosts) {
    const fields = fieldsFor(host)
    for (const field of fields) {
      if (field.option.key?.option.case === 'tool')
        continue
      const row = byId.get(field.id) ?? {
        field,
        entries: [],
        eligible: [],
        machines: new Set(),
        installed: 0,
        reasons: new Set(),
      }
      row.entries.push({ host, field })
      if (field.option.key?.option.case === 'completion')
        row.installed++
      if (isEligibleDirect(host, field, fields, overrides)) {
        row.eligible.push({ host, field })
        row.machines.add(host)
      }
      const reason = field.problem ?? (!field.option.applicable && field.option.reason)
      if (reason)
        row.reasons.add(`${host.account}@${host.hostname} · ${reason}`)
      byId.set(field.id, row)
    }
  }
  return byId
}

export function applyDirectOverride(hosts: InspectSetupResponse[], overrides: Overrides, id: string, value: boolean | undefined): Overrides {
  const rows = directFields(hosts, overrides)
  const row = rows.get(id)
  const next: Record<string, boolean> = { ...overrides }
  if (value === undefined || !row?.eligible.length || row.eligible.every(({ host, field }) => directBaseline(host, field) === value))
    delete next[id]
  else
    next[id] = value

  // Turning a skill ON when selected hosts have zero active targets auto-selects an applicable default target
  // without overriding an explicit user override or another selected machine's saved opt-out.
  if (value === true && row?.field.option.key?.option.case === 'skillName') {
    const hostsNeedingTarget = hosts.filter((host) => {
      const fields = fieldsFor(host)
      const hasApplicableSkill = fields.some(f => f.id === id && f.option.applicable)
      if (!hasApplicableSkill)
        return false
      const targets = fields.filter(f => f.option.key?.option.case === 'skillTarget' && f.option.applicable)
      return !targets.some(t => effectiveDirect(host, t, next))
    })
    if (hostsNeedingTarget.length > 0) {
      const candidateTargetIds = [
        ...new Set(hostsNeedingTarget.flatMap(host => fieldsFor(host)
          .filter(f => f.option.key?.option.case === 'skillTarget' && f.option.applicable && f.option.selectedByDefault)
          .map(f => f.id))),
      ]
      for (const targetId of candidateTargetIds) {
        if (next[targetId] !== undefined)
          continue
        const applicableOnAllNeeding = hostsNeedingTarget.every(host => fieldsFor(host)
          .some(f => f.id === targetId && f.option.applicable && f.option.selectedByDefault))
        if (!applicableOnAllNeeding)
          continue
        const anySavedFalse = hosts.some(host => fieldsFor(host)
          .some(f => f.id === targetId && f.option.savedChoice === false))
        if (anySavedFalse)
          continue
        next[targetId] = true
        break
      }
    }
  }

  return next
}

export function pendingChangeCount(hosts: InspectSetupResponse[], overrides: Overrides): number {
  const rows = directFields(hosts, overrides)
  let count = 0
  for (const [id, row] of rows) {
    if (!Object.hasOwn(overrides, id))
      continue
    const value = overrides[id]
    if (row.eligible.some(({ host, field }) => directBaseline(host, field) !== value))
      count++
  }
  return count
}

export function projectDirectEdit(
  host: InspectSetupResponse,
  overrides: Overrides,
  repairs: SetupRepair[] = [],
  predecessors: SetupPredecessor[] = [],
) {
  const fields = fieldsFor(host)
  const tools: SetupTool[] = []
  const changes: { key: SetupKey, selected: boolean }[] = []

  // 1. Command-line tools
  const cliFields = fields.filter(f => f.option.key?.option.case === 'cliDirectory')
  const includeCommands = cliFields.some(f => isEligibleDirect(host, f, fields, overrides) && overrides[f.id] === true)
  if (includeCommands) {
    tools.push(SetupTool.COMMANDS)
    for (const f of cliFields) {
      const target = isEligibleDirect(host, f, fields, overrides) && overrides[f.id] === true
      if (target !== initialChoice(f.option))
        changes.push({ key: f.option.key!, selected: target })
    }
  }

  // 2. Shell completion
  const completionFields = fields.filter(f => f.option.key?.option.case === 'completion')
  const completionTargets = new Map<SetupShell, boolean>()
  for (const cf of completionFields) {
    const shell = cf.option.key!.option.case === 'completion'
      ? cf.option.key!.option.value
      : SetupShell.UNSPECIFIED
    const target = (isEligibleDirect(host, cf, fields, overrides) && overrides[cf.id] === true)
      || hasEligibleOverriddenProfileInFamily(host, shell, fields, overrides)
    completionTargets.set(shell, target)
  }
  const includeCompletion = [
    ...completionTargets.values(),
  ].some(Boolean)
  if (includeCompletion) {
    tools.push(SetupTool.COMPLETION)
    for (const cf of completionFields) {
      const shell = cf.option.key!.option.case === 'completion'
        ? cf.option.key!.option.value
        : SetupShell.UNSPECIFIED
      const target = completionTargets.get(shell) ?? false
      if (target !== initialChoice(cf.option))
        changes.push({ key: cf.option.key!, selected: target })
    }
    for (const pf of fields) {
      if (pf.option.key?.option.case !== 'startupProfileId' || !pf.option.applicable || pf.problem)
        continue
      if (pf.shell === undefined || !completionTargets.get(pf.shell))
        continue
      const eff = effectiveDirect(host, pf, overrides)
      if (eff !== initialChoice(pf.option))
        changes.push({ key: pf.option.key!, selected: eff })
    }
  }

  // 3. Agent Skills
  const skillFields = fields.filter(f => f.option.key?.option.case === 'skillName' || f.option.key?.option.case === 'skillTarget')
  const includeSkills = skillFields.some(f => f.option.applicable && overrides[f.id] !== undefined && overrides[f.id] !== directBaseline(host, f))
  if (includeSkills) {
    tools.push(SetupTool.SKILLS)
    for (const sf of skillFields) {
      if (sf.option.applicable) {
        const eff = effectiveDirect(host, sf, overrides)
        if (eff !== initialChoice(sf.option))
          changes.push({ key: sf.option.key!, selected: eff })
      }
      else if (sf.option.key?.option.case === 'skillTarget' && !directBaseline(host, sf) && initialChoice(sf.option) === true) {
        changes.push({ key: sf.option.key, selected: false })
      }
    }
  }

  // 4. Worker startup updates (independent of tools: [])
  const startupUpdates = fields.find(f => f.option.key?.option.case === 'startupUpdates' && f.option.applicable)
  if (startupUpdates && overrides[startupUpdates.id] !== undefined && overrides[startupUpdates.id] !== initialChoice(startupUpdates.option)) {
    changes.push({ key: startupUpdates.option.key!, selected: overrides[startupUpdates.id]! })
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
  const fields = fieldsFor(host)
  const selectedKeys = new Set<string>()

  const cliFields = fields.filter(f => f.option.key?.option.case === 'cliDirectory')
  const includeCommands = cliFields.some(f => isEligibleDirect(host, f, fields, overrides) && overrides[f.id] === true)
  if (includeCommands) {
    selectedKeys.add(`tool:${SetupTool.COMMANDS}`)
    for (const f of cliFields) {
      if (isEligibleDirect(host, f, fields, overrides) && overrides[f.id] === true) {
        const key = f.option.key && physicalChoiceId(f.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  const completionFields = fields.filter(f => f.option.key?.option.case === 'completion')
  const completionTargets = new Map<SetupShell, boolean>()
  for (const cf of completionFields) {
    const shell = cf.option.key!.option.case === 'completion'
      ? cf.option.key!.option.value
      : SetupShell.UNSPECIFIED
    const target = (isEligibleDirect(host, cf, fields, overrides) && overrides[cf.id] === true)
      || hasEligibleOverriddenProfileInFamily(host, shell, fields, overrides)
    completionTargets.set(shell, target)
  }
  if ([
    ...completionTargets.values(),
  ].some(Boolean)) {
    selectedKeys.add(`tool:${SetupTool.COMPLETION}`)
    for (const cf of completionFields) {
      const shell = cf.option.key!.option.case === 'completion'
        ? cf.option.key!.option.value
        : SetupShell.UNSPECIFIED
      if (completionTargets.get(shell)) {
        const key = cf.option.key && physicalChoiceId(cf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
    for (const pf of fields) {
      if (pf.option.key?.option.case !== 'startupProfileId' || !pf.option.applicable || pf.problem)
        continue
      if (pf.shell !== undefined && completionTargets.get(pf.shell) && effectiveDirect(host, pf, overrides)) {
        const key = pf.option.key && physicalChoiceId(pf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  const skillFields = fields.filter(f => f.option.key?.option.case === 'skillName' || f.option.key?.option.case === 'skillTarget')
  const includeSkills = skillFields.some(f => f.option.applicable && overrides[f.id] !== undefined && overrides[f.id] !== directBaseline(host, f))
  if (includeSkills) {
    selectedKeys.add(`tool:${SetupTool.SKILLS}`)
    for (const sf of skillFields) {
      if (sf.option.applicable && effectiveDirect(host, sf, overrides)) {
        const key = sf.option.key && physicalChoiceId(sf.option.key.option)
        if (key)
          selectedKeys.add(key)
      }
    }
  }

  const startupUpdates = fields.find(f => f.option.key?.option.case === 'startupUpdates' && f.option.applicable)
  if (startupUpdates && effectiveDirect(host, startupUpdates, overrides))
    selectedKeys.add('startupUpdates:')

  return matchResourceRevisions(host, selectedKeys)
}
