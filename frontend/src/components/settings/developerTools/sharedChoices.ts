import type { InspectSetupResponse, SetupKey, SetupOption, SetupPredecessor, SetupRepair, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { create } from '@bufbuild/protobuf'
import { SetupDirectory, SetupIntentSchema, SetupMode, SetupShell, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'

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
}
export type Overrides = Readonly<Record<string, boolean>>
export function fieldsFor(host: InspectSetupResponse): Field[] {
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
        const p = host.installedShells.find(p => p.profileId === key.value)
        if (!p)
          return []
        const edition = p.shell === SetupShell.POWERSHELL
          ? ` (${p.edition} · ${p.profileScope})`
          : ''
        return [
          {
            option,
            id: JSON.stringify([
              'profile',
              p.shell,
              p.edition,
              p.profileScope,
            ]),
            label: `Update ${shellLabels[p.shell]} startup file${edition}`,
            group: SetupTool.COMPLETION,
            shell: p.shell,
          },
        ]
      }
      case 'startupFile': return [
        {
          option,
          id,
          label: `Update ${shellLabels[key.value]} startup file`,
          group: SetupTool.COMPLETION,
          shell: key.value,
        },
      ]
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

export function initialChoice(option: SetupOption): boolean {
  return option.savedChoice ?? option.selectedByDefault
}
export function effectiveChoice(field: Field, overrides: Overrides) {
  return overrides[field.id] ?? initialChoice(field.option)
}
function available(field: Field, fields: Field[], overrides: Overrides) {
  if (!field.option.applicable)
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

export function includesResource(host: InspectSetupResponse, resource: SetupResource, values: Overrides) {
  const fields = fieldsFor(host)
  return [resource.key, ...resource.qualifiers].every((key) => {
    if (!key?.option.case)
      return false
    const field = fields.find(f => f.option.key?.option.case === key.option.case && f.option.key?.option.value === key.option.value)
    return !!field && available(field, fields, values) && effectiveChoice(field, values)
  })
}

export function sharedFields(hosts: InspectSetupResponse[], overrides: Overrides) {
  const byId = new Map<string, { field: Field, eligible: Field[], machines: Set<InspectSetupResponse>, installed: number, reasons: Set<string> }>()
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
      if (!field.option.applicable && field.option.reason)
        row.reasons.add(`${host.account}@${host.hostname} · ${field.option.reason}`)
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
