import type { InspectSetupResponse, SetupKey, SetupOption, SetupPredecessor, SetupRepair } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { SetupDirectory, SetupIntentSchema, SetupMode, SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'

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
          label: `${key.value} skill directory`,
          group: SetupTool.SKILLS,
        },
      ]
      case 'startupUpdates': return [
        {
          option,
          id,
          label: 'Update selected skills at Worker startup',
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
