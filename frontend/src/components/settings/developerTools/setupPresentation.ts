import type { Overrides } from './sharedChoices'
import type { InspectSetupResponse, SetupKey, SetupOption, SetupResource, SetupShellInstallation } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupDirectory, SetupMode, SetupOutcome, SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { fieldsFor, initialChoice, shellLabels } from './sharedChoices'

export type BadgeVariant = 'success' | 'warning' | 'danger'

export interface StatusMeta {
  label: string
  variant?: BadgeVariant
}

const STATE_META: Record<SetupState, StatusMeta> = {
  [SetupState.UNSPECIFIED]: { label: 'Unknown' },
  [SetupState.ABSENT]: { label: 'Not installed' },
  [SetupState.CURRENT]: { label: 'Installed', variant: 'success' },
  [SetupState.OUTDATED]: { label: 'Update available', variant: 'warning' },
  [SetupState.MODIFIED]: { label: 'Local edit', variant: 'warning' },
  [SetupState.UNMANAGED]: { label: 'Unmanaged', variant: 'warning' },
  [SetupState.OWNED_BROKEN]: { label: 'Needs repair', variant: 'danger' },
  [SetupState.SHADOWED]: { label: 'Shadowed on PATH', variant: 'warning' },
  [SetupState.PACKAGE_MANAGED]: { label: 'Package managed', variant: 'success' },
  [SetupState.UNVERIFIED]: { label: 'Unverified', variant: 'warning' },
  [SetupState.VERIFIED]: { label: 'Verified', variant: 'success' },
  [SetupState.NEEDS_REVIEW]: { label: 'Needs review', variant: 'warning' },
  [SetupState.UNAVAILABLE]: { label: 'Unavailable', variant: 'danger' },
}

export function stateMeta(state: SetupState): StatusMeta {
  return STATE_META[state] ?? STATE_META[SetupState.UNSPECIFIED]
}

const OUTCOME_META: Record<SetupOutcome, StatusMeta> = {
  [SetupOutcome.UNSPECIFIED]: { label: 'Unknown' },
  [SetupOutcome.APPLIED]: { label: 'Applied', variant: 'success' },
  [SetupOutcome.UNCHANGED]: { label: 'Unchanged' },
  [SetupOutcome.KEPT]: { label: 'Kept' },
  [SetupOutcome.SKIPPED]: { label: 'Skipped' },
  [SetupOutcome.NEEDS_PERMISSION]: { label: 'Needs permission', variant: 'warning' },
  [SetupOutcome.NEEDS_REVIEW]: { label: 'Needs review', variant: 'warning' },
  [SetupOutcome.FAILED]: { label: 'Failed', variant: 'danger' },
  [SetupOutcome.NOT_STARTED]: { label: 'Not started' },
}

export function outcomeMeta(outcome: SetupOutcome): StatusMeta {
  return OUTCOME_META[outcome] ?? OUTCOME_META[SetupOutcome.UNSPECIFIED]
}

export function mayRepair(resource: SetupResource): boolean {
  return resource.state === SetupState.MODIFIED || resource.state === SetupState.UNMANAGED
}

export function isUninstallMode(mode: SetupMode | undefined): boolean {
  return mode === SetupMode.UNINSTALL_COMPLETION || mode === SetupMode.UNINSTALL_SKILLS
}

export function optionCaseToTool(optionCase: SetupKey['option']['case']): SetupTool {
  if (optionCase === 'cliDirectory')
    return SetupTool.COMMANDS
  if (optionCase === 'skillName' || optionCase === 'skillTarget' || optionCase === 'startupUpdates')
    return SetupTool.SKILLS
  return SetupTool.COMPLETION
}

export function skillNameFromId(id: string): string {
  return id.startsWith('skillName:')
    ? id.slice('skillName:'.length)
    : id
}

const COMMAND_ISSUE_ORDER: readonly SetupState[] = [
  SetupState.OWNED_BROKEN,
  SetupState.MODIFIED,
  SetupState.UNMANAGED,
  SetupState.SHADOWED,
  SetupState.OUTDATED,
  SetupState.NEEDS_REVIEW,
]

const COMMON_ISSUE_ORDER: readonly SetupState[] = [
  SetupState.OWNED_BROKEN,
  SetupState.MODIFIED,
  SetupState.UNMANAGED,
  SetupState.OUTDATED,
  SetupState.NEEDS_REVIEW,
]

function firstPriorityStateMeta(resources: readonly SetupResource[], order: readonly SetupState[]): StatusMeta | undefined {
  for (const state of order) {
    if (resources.some(r => r.state === state))
      return stateMeta(state)
  }
  return undefined
}

export function summarizeCommands(resources: SetupResource[]): StatusMeta {
  if (!resources.length)
    return stateMeta(SetupState.ABSENT)
  const issue = firstPriorityStateMeta(resources, COMMAND_ISSUE_ORDER)
  if (issue)
    return issue
  if (resources.some(r => r.state === SetupState.CURRENT || r.state === SetupState.PACKAGE_MANAGED))
    return stateMeta(SetupState.CURRENT)
  if (resources.some(r => r.state === SetupState.UNAVAILABLE))
    return stateMeta(SetupState.UNAVAILABLE)
  return stateMeta(SetupState.ABSENT)
}

export function summarizeCliDirectory(resources: SetupResource[], installedFallback: boolean): StatusMeta | undefined {
  const issue = firstPriorityStateMeta(resources, COMMAND_ISSUE_ORDER)
  if (issue)
    return issue
  if (resources.some(r => r.state === SetupState.UNAVAILABLE))
    return stateMeta(SetupState.UNAVAILABLE)
  if (installedFallback)
    return stateMeta(SetupState.CURRENT)
  return undefined
}

export function aggregateSkillBadge(resources: SetupResource[]): StatusMeta | undefined {
  const nonAbsent = resources.filter(r => r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
  if (!nonAbsent.length)
    return undefined
  const issue = firstPriorityStateMeta(nonAbsent, COMMON_ISSUE_ORDER)
  if (issue)
    return issue
  if (nonAbsent.some(r => r.state === SetupState.UNAVAILABLE))
    return stateMeta(SetupState.UNAVAILABLE)
  if (nonAbsent.some(r => r.state === SetupState.CURRENT || r.state === SetupState.PACKAGE_MANAGED))
    return stateMeta(SetupState.CURRENT)
  return undefined
}

function isInstalledCompletionScript(resource: SetupResource): boolean {
  return resource.key?.option.case === 'completion'
    && resource.state !== SetupState.ABSENT
    && resource.state !== SetupState.UNSPECIFIED
    && resource.state !== SetupState.UNAVAILABLE
}

export function shellResourcesFor(host: InspectSetupResponse, shell: SetupShell): SetupResource[] {
  const profileIds = new Set(host.installedShells.filter(s => s.shell === shell).map(s => s.profileId))
  return host.resources.filter((r) => {
    const opt = r.key?.option
    if (opt?.case === 'completion' && opt.value === shell)
      return true
    if (opt?.case === 'startupProfileId' && profileIds.has(opt.value))
      return true
    if (profileIds.has(r.id))
      return true
    return r.qualifiers.some(q => q.option.case === 'completion' && q.option.value === shell)
  })
}

function completionResourcesForHost(host: InspectSetupResponse): SetupResource[] {
  return host.resources.filter((r) => {
    const c = r.key?.option.case
    return c !== 'cliDirectory' && c !== 'skillName' && c !== 'skillTarget'
  })
}

interface CompletionHostScope {
  resources: SetupResource[]
  shells: SetupShellInstallation[]
}

function evaluateCompletions(
  scopes: CompletionHostScope[],
  mode: 'summary' | 'shell-row',
): StatusMeta | undefined {
  const allRes = scopes.flatMap(s => s.resources)
  const allShells = scopes.flatMap(s => s.shells)
  if (!allRes.length && !allShells.length) {
    return mode === 'summary'
      ? { label: 'Off' }
      : undefined
  }
  if (allRes.some(r => r.state === SetupState.OWNED_BROKEN))
    return stateMeta(SetupState.OWNED_BROKEN)
  const allCompletionResources = allRes.filter(r => r.key?.option.case === 'completion')
  const allInstalledScripts = allCompletionResources.filter(isInstalledCompletionScript)
  const warningIssue = firstPriorityStateMeta(allRes, COMMON_ISSUE_ORDER.slice(1))
  if (warningIssue)
    return warningIssue
  if (allShells.some(s => !s.profileResolved && s.shell !== SetupShell.FISH))
    return { label: 'Needs profile', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.UNAVAILABLE) && !allInstalledScripts.length)
    return stateMeta(SetupState.UNAVAILABLE)

  if (allInstalledScripts.length > 0) {
    let anyVerified = false
    for (const scope of scopes) {
      const hostInstalled = scope.resources.filter(isInstalledCompletionScript)
      const hostShells = [
        ...new Set(hostInstalled.flatMap(r => r.key?.option.case === 'completion'
          ? [r.key.option.value]
          : [])),
      ]
      for (const sh of hostShells) {
        const profileIds = new Set(scope.shells
          .filter(s => s.shell === sh && s.profileId)
          .map(s => s.profileId))
        const verifyResources = scope.resources.filter(r => profileIds.has(r.id))
        if (verifyResources.length > 0) {
          if (verifyResources.some(r => r.state === SetupState.UNVERIFIED))
            return stateMeta(SetupState.UNVERIFIED)
          if (verifyResources.some(r => r.state === SetupState.VERIFIED))
            anyVerified = true
        }
        else if (hostInstalled.some(r => r.key?.option.case === 'completion' && r.key.option.value === sh && r.state === SetupState.UNVERIFIED)) {
          return stateMeta(SetupState.UNVERIFIED)
        }
        else if (scope.resources.some(r => r.state === SetupState.VERIFIED)) {
          anyVerified = true
        }
      }
    }
    if (mode === 'shell-row') {
      return anyVerified
        ? stateMeta(SetupState.VERIFIED)
        : stateMeta(SetupState.CURRENT)
    }
    const installedShells = [
      ...new Set(allInstalledScripts.flatMap(r => r.key?.option.case === 'completion'
        ? [r.key.option.value]
        : [])),
    ].sort((a, b) => a - b)
    if (installedShells.length === 1)
      return { label: shellLabels[installedShells[0]!], variant: 'success' }
    return { label: `${installedShells.length} shells`, variant: 'success' }
  }

  if (mode === 'shell-row')
    return undefined
  if (allCompletionResources.length > 0)
    return { label: 'Off' }
  if (allRes.some(r => r.state === SetupState.UNVERIFIED))
    return stateMeta(SetupState.UNVERIFIED)
  if (allRes.some(r => r.state === SetupState.VERIFIED || r.state === SetupState.CURRENT))
    return stateMeta(SetupState.VERIFIED)
  return { label: 'Off' }
}

export function summarizeCompletions(resources: SetupResource[], shells: SetupShellInstallation[]): StatusMeta {
  return evaluateCompletions([
    { resources, shells },
  ], 'summary') ?? { label: 'Off' }
}

export function summarizeCompletionsForHosts(hosts: InspectSetupResponse[]): StatusMeta {
  if (!hosts.length)
    return { label: 'Off' }
  return evaluateCompletions(
    hosts.map(host => ({
      resources: completionResourcesForHost(host),
      shells: host.installedShells,
    })),
    'summary',
  ) ?? { label: 'Off' }
}

export function summarizeShellCompletion(hosts: InspectSetupResponse[], shell: SetupShell): StatusMeta | undefined {
  return evaluateCompletions(
    hosts.map(host => ({
      resources: shellResourcesFor(host, shell),
      shells: host.installedShells.filter(s => s.shell === shell),
    })),
    'shell-row',
  )
}

export function summarizeSkills(resources: SetupResource[], options: SetupOption[]): StatusMeta {
  const skillResources = resources.filter(r => r.key?.option.case === 'skillName')
  const savedTargets = new Set(options.flatMap(o => o.key?.option.case === 'skillTarget' && o.savedChoice === true
    ? [o.key.option.value]
    : []))
  const presentTargets = new Set<string>()
  for (const r of skillResources) {
    if (r.state === SetupState.ABSENT || r.state === SetupState.UNSPECIFIED)
      continue
    const target = r.qualifiers.find(q => q.option.case === 'skillTarget')?.option.value
    if (typeof target === 'string')
      presentTargets.add(target)
  }
  const activeTargets = savedTargets.size > 0
    ? new Set([
        ...savedTargets,
        ...presentTargets,
      ])
    : presentTargets

  const relevant = skillResources.filter((r) => {
    if (r.state !== SetupState.ABSENT && r.state !== SetupState.UNSPECIFIED)
      return true
    const target = r.qualifiers.find(q => q.option.case === 'skillTarget')?.option.value
    return typeof target === 'string' && activeTargets.has(target)
  })

  if (!relevant.length)
    return stateMeta(SetupState.ABSENT)
  const issue = firstPriorityStateMeta(relevant, COMMON_ISSUE_ORDER)
  if (issue)
    return issue
  if (relevant.some(r => r.state === SetupState.UNAVAILABLE))
    return stateMeta(SetupState.UNAVAILABLE)

  const bySkill = new Map<string, SetupResource[]>()
  for (const r of relevant) {
    if (r.key?.option.case !== 'skillName')
      continue
    const name = r.key.option.value
    const list = bySkill.get(name) ?? []
    list.push(r)
    bySkill.set(name, list)
  }

  let anyInstalled = false
  const fullyInstalledNames = new Set<string>()
  for (const [name, copies] of bySkill) {
    const installedCopies = copies.filter(r => r.state === SetupState.CURRENT || r.state === SetupState.PACKAGE_MANAGED)
    if (installedCopies.length > 0)
      anyInstalled = true
    if (installedCopies.length === copies.length && copies.length > 0)
      fullyInstalledNames.add(name)
  }
  if (!anyInstalled)
    return stateMeta(SetupState.ABSENT)

  const savedSkillNames = new Set(options.flatMap(o => o.key?.option.case === 'skillName' && o.savedChoice === true
    ? [o.key.option.value]
    : []))
  const expectedNames = savedSkillNames.size > 0
    ? savedSkillNames
    : new Set(bySkill.keys())
  const total = Math.max(fullyInstalledNames.size, expectedNames.size)
  return {
    label: `${fullyInstalledNames.size} of ${total} installed`,
    variant: fullyInstalledNames.size === total
      ? 'success'
      : 'warning',
  }
}

export function formatProfileConfirmation(shell: SetupShellInstallation): string {
  const family = shellLabels[shell.shell].toLowerCase()
  let id = shell.profileId
  if (!/^\w[\w-]*$/.test(id)) {
    if (shell.shell === SetupShell.POWERSHELL)
      id = `'${id.replaceAll('\'', '\'\'')}'`
    else if (shell.shell === SetupShell.NUSHELL)
      id = `"${id.replaceAll('\\', '\\\\').replaceAll('"', '\\"')}"`
    else
      id = `'${id.replaceAll('\'', '\'\\\'\'')}'`
  }
  const profile = shell.shell === SetupShell.POWERSHELL
    ? '$PROFILE.CurrentUserAllHosts'
    : shell.shell === SetupShell.NUSHELL
      ? '$nu.config-path'
      : 'PATH_TO_PROFILE'
  return `leapmux setup resolve-profile --shell ${family} --profile-id ${id} --profile-path ${profile}`
}

export interface RecommendedSetup {
  ready: boolean
  kind: 'install' | 'update' | 'none'
  summary: string
  task: Overrides
}

const UPDATE_STATES = new Set<SetupState>([
  SetupState.OUTDATED,
  SetupState.OWNED_BROKEN,
  SetupState.MODIFIED,
  SetupState.UNMANAGED,
])

function formatList(items: string[]): string {
  if (items.length <= 1)
    return items[0] ?? ''
  if (items.length === 2)
    return `${items[0]} and ${items[1]}`
  return `${items.slice(0, -1).join(', ')}, and ${items.at(-1)}`
}

export function hasRecommendedSetup(hosts: InspectSetupResponse[]): RecommendedSetup {
  if (!hosts.length) {
    return {
      ready: false,
      kind: 'none',
      summary: '',
      task: {},
    }
  }

  const installTools = new Set<SetupTool>()
  const updateTools = new Set<SetupTool>()
  const updateOverrides: Record<string, boolean> = {}

  for (const host of hosts) {
    const fields = fieldsFor(host)
    const profileFieldById = new Map(fields.flatMap(f => f.option.key?.option.case === 'startupProfileId'
      ? [
          [f.option.key.option.value, f] as const,
        ]
      : []))
    const commandsTool = host.options.find(o => o.applicable && o.key?.option.case === 'tool' && o.key.option.value === SetupTool.COMMANDS)
    const commandsAllowed = !commandsTool || initialChoice(commandsTool)
    const completionTool = host.options.find(o => o.applicable && o.key?.option.case === 'tool' && o.key.option.value === SetupTool.COMPLETION)
    const completionAllowed = !completionTool || initialChoice(completionTool)
    const skillsTool = host.options.find(o => o.applicable && o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)
    const skillsSaved = !!skillsTool && initialChoice(skillsTool)

    const cliUserOption = host.options.find(o => o.key?.option.case === 'cliDirectory' && o.key.option.value === SetupDirectory.USER && o.applicable)
    const cliOptions = new Set(host.options.flatMap(o => o.applicable && o.key?.option.case === 'cliDirectory'
      ? [o.key.option.value]
      : []))
    const completionOptions = new Map(host.options.flatMap(o => o.applicable && o.key?.option.case === 'completion'
      ? [
          [o.key.option.value, o] as const,
        ]
      : []))
    const skillNameOptions = new Map(host.options.flatMap(o => o.applicable && o.key?.option.case === 'skillName'
      ? [
          [o.key.option.value, o] as const,
        ]
      : []))
    const skillTargetOptions = new Map(host.options.flatMap(o => o.applicable && o.key?.option.case === 'skillTarget'
      ? [
          [o.key.option.value, o] as const,
        ]
      : []))

    for (const r of host.resources) {
      const key = r.key?.option
      if (!key?.case)
        continue
      if (key.case === 'cliDirectory') {
        if (!cliOptions.has(key.value))
          continue
        if (r.state === SetupState.ABSENT && commandsAllowed && cliUserOption && initialChoice(cliUserOption) && key.value === SetupDirectory.USER) {
          installTools.add(SetupTool.COMMANDS)
        }
        else if (UPDATE_STATES.has(r.state)) {
          updateTools.add(SetupTool.COMMANDS)
          updateOverrides[`cliDirectory:${key.value}`] = true
        }
      }
      else if (key.case === 'completion') {
        const opt = completionOptions.get(key.value)
        if (!opt)
          continue
        if (r.state === SetupState.ABSENT && completionAllowed && initialChoice(opt)) {
          installTools.add(SetupTool.COMPLETION)
        }
        else if (UPDATE_STATES.has(r.state)) {
          updateTools.add(SetupTool.COMPLETION)
          updateOverrides[`completion:${key.value}`] = true
        }
      }
      else if (key.case === 'startupProfileId') {
        const profileField = profileFieldById.get(key.value)
        if (profileField && profileField.option.applicable && !profileField.problem && UPDATE_STATES.has(r.state)) {
          updateTools.add(SetupTool.COMPLETION)
          updateOverrides[profileField.id] = true
          if (profileField.shell !== undefined && completionOptions.has(profileField.shell))
            updateOverrides[`completion:${profileField.shell}`] = true
        }
      }
      else if (key.case === 'skillName') {
        const skillOpt = skillNameOptions.get(key.value)
        const target = r.qualifiers.find(q => q.option.case === 'skillTarget')?.option.value
        const targetOpt = typeof target === 'string'
          ? skillTargetOptions.get(target)
          : undefined
        if (UPDATE_STATES.has(r.state)) {
          updateTools.add(SetupTool.SKILLS)
          if (skillOpt)
            updateOverrides[`skillName:${key.value}`] = true
          if (targetOpt && typeof target === 'string')
            updateOverrides[`skillTarget:${target}`] = true
        }
        else if (r.state === SetupState.ABSENT && skillsSaved && skillOpt && initialChoice(skillOpt) && targetOpt && initialChoice(targetOpt)) {
          installTools.add(SetupTool.SKILLS)
        }
      }
    }
  }

  const toolNames: Record<SetupTool, string> = {
    [SetupTool.UNSPECIFIED]: 'developer tools',
    [SetupTool.COMMANDS]: 'command-line tools',
    [SetupTool.COMPLETION]: 'shell completion',
    [SetupTool.SKILLS]: 'Agent Skills',
  }

  const orderedTools = [SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS]

  if (installTools.size > 0) {
    const activeTools = new Set([
      ...installTools,
      ...updateTools,
    ])
    const task: Overrides = {
      ...Object.fromEntries(orderedTools.map(tool => [
        `tool:${tool}`,
        activeTools.has(tool),
      ])),
      ...updateOverrides,
    }
    const activeNames = orderedTools
      .filter(tool => activeTools.has(tool))
      .map(tool => toolNames[tool])
    return {
      ready: true,
      kind: 'install',
      summary: `Set up ${formatList(activeNames)} with recommended defaults.`,
      task,
    }
  }

  if (updateTools.size > 0) {
    const ordered = orderedTools.filter(tool => updateTools.has(tool))
    const task: Overrides = {
      ...Object.fromEntries(orderedTools.map(tool => [
        `tool:${tool}`,
        updateTools.has(tool),
      ])),
      ...updateOverrides,
    }
    return {
      ready: true,
      kind: 'update',
      summary: `Updates or repairs are available for ${formatList(ordered.map(tool => toolNames[tool]))}.`,
      task,
    }
  }

  return {
    ready: false,
    kind: 'none',
    summary: '',
    task: {},
  }
}

export function formatBatchHeading(unixMillis: number, batchId: string, now?: number): string {
  if (!Number.isFinite(unixMillis) || unixMillis <= 0)
    return `Saved batch (${batchId.slice(0, 8)})`
  const date = new Date(unixMillis)
  const reference = new Date(now ?? Date.now())
  const timeText = date.toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' })
  if (date.getFullYear() === reference.getFullYear() && date.getMonth() === reference.getMonth() && date.getDate() === reference.getDate())
    return `Today, ${timeText}`
  const yesterday = new Date(reference.getFullYear(), reference.getMonth(), reference.getDate() - 1)
  if (date.getFullYear() === yesterday.getFullYear() && date.getMonth() === yesterday.getMonth() && date.getDate() === yesterday.getDate())
    return `Yesterday, ${timeText}`
  return formatLocalDateTime(date)
}
