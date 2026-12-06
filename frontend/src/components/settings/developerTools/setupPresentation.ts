import type { Overrides } from './sharedChoices'
import type { InspectSetupResponse, SetupOption, SetupResource, SetupShellInstallation } from '~/generated/proto/leapmux/v1/setup_pb'
import { SetupDirectory, SetupOutcome, SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { initialChoice, initialTask, shellLabels } from './sharedChoices'

export type BadgeVariant = 'success' | 'warning' | 'danger'

export interface StatusMeta {
  label: string
  variant?: BadgeVariant
}

const KNOWN_SKILL_TARGETS: Record<string, string> = {
  agents: 'Shared agents',
  claude: 'Claude Code',
  codex: 'Codex',
  cursor: 'Cursor',
  gemini: 'Gemini',
  antigravity: 'Antigravity',
}

export function skillTargetMeta(target: string): { label: string } {
  const trimmed = target.trim()
  if (!trimmed)
    return { label: 'Unknown directory' }
  const known = KNOWN_SKILL_TARGETS[trimmed.toLowerCase()]
  if (known)
    return { label: known }
  const formatted = trimmed.replaceAll(/[-_]+/g, ' ')
  return { label: formatted.charAt(0).toUpperCase() + formatted.slice(1) }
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

export function summarizeCommands(resources: SetupResource[]): StatusMeta {
  if (!resources.length)
    return { label: 'Not installed' }
  if (resources.some(r => r.state === SetupState.OWNED_BROKEN))
    return { label: 'Needs repair', variant: 'danger' }
  if (resources.some(r => r.state === SetupState.MODIFIED))
    return { label: 'Local edit', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.UNMANAGED))
    return { label: 'Unmanaged', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.SHADOWED))
    return { label: 'Shadowed on PATH', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.OUTDATED))
    return { label: 'Update available', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.NEEDS_REVIEW))
    return { label: 'Needs review', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.CURRENT || r.state === SetupState.PACKAGE_MANAGED))
    return { label: 'Installed', variant: 'success' }
  if (resources.some(r => r.state === SetupState.UNAVAILABLE))
    return { label: 'Unavailable', variant: 'danger' }
  return { label: 'Not installed' }
}

export function summarizeCompletions(resources: SetupResource[], shells: SetupShellInstallation[]): StatusMeta {
  if (!resources.length && !shells.length)
    return { label: 'Off' }
  if (resources.some(r => r.state === SetupState.OWNED_BROKEN))
    return { label: 'Needs repair', variant: 'danger' }
  const completionResources = resources.filter(r => r.key?.option.case === 'completion')
  const installedScripts = completionResources.filter(r =>
    r.state !== SetupState.ABSENT
    && r.state !== SetupState.UNSPECIFIED
    && r.state !== SetupState.UNAVAILABLE)
  if (resources.some(r => r.state === SetupState.MODIFIED))
    return { label: 'Local edit', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.UNMANAGED))
    return { label: 'Unmanaged', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.OUTDATED))
    return { label: 'Update available', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.NEEDS_REVIEW))
    return { label: 'Needs review', variant: 'warning' }
  if (shells.some(s => !s.profileResolved && s.shell !== SetupShell.FISH))
    return { label: 'Needs profile', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.UNAVAILABLE) && !installedScripts.length)
    return { label: 'Unavailable', variant: 'danger' }

  if (installedScripts.length > 0) {
    const installedShells = [
      ...new Set(installedScripts.flatMap(r => r.key?.option.case === 'completion'
        ? [r.key.option.value]
        : [])),
    ].sort((a, b) => a - b)
    for (const sh of installedShells) {
      const profileIds = new Set(shells
        .filter(s => s.shell === sh && s.profileId)
        .map(s => s.profileId))
      const verifyResources = resources.filter(r => profileIds.has(r.id))
      if (verifyResources.length > 0) {
        if (verifyResources.some(r => r.state === SetupState.UNVERIFIED))
          return { label: 'Unverified', variant: 'warning' }
      }
      else if (installedScripts.some(r => r.key?.option.case === 'completion' && r.key.option.value === sh && r.state === SetupState.UNVERIFIED)) {
        return { label: 'Unverified', variant: 'warning' }
      }
    }
    if (installedShells.length === 1)
      return { label: shellLabels[installedShells[0]!], variant: 'success' }
    return { label: `${installedShells.length} shells`, variant: 'success' }
  }
  if (completionResources.length > 0)
    return { label: 'Off' }
  if (resources.some(r => r.state === SetupState.UNVERIFIED))
    return { label: 'Unverified', variant: 'warning' }
  if (resources.some(r => r.state === SetupState.VERIFIED || r.state === SetupState.CURRENT))
    return { label: 'Verified', variant: 'success' }
  return { label: 'Off' }
}

function completionResourcesForHost(host: InspectSetupResponse): SetupResource[] {
  return host.resources.filter((r) => {
    const c = r.key?.option.case
    return c !== 'cliDirectory' && c !== 'skillName' && c !== 'skillTarget'
  })
}

export function summarizeCompletionsForHosts(hosts: InspectSetupResponse[]): StatusMeta {
  if (hosts.length === 0)
    return { label: 'Off' }
  if (hosts.length === 1)
    return summarizeCompletions(completionResourcesForHost(hosts[0]!), hosts[0]!.installedShells)

  const allRes = hosts.flatMap(completionResourcesForHost)
  const allShells = hosts.flatMap(h => h.installedShells)
  if (!allRes.length && !allShells.length)
    return { label: 'Off' }
  if (allRes.some(r => r.state === SetupState.OWNED_BROKEN))
    return { label: 'Needs repair', variant: 'danger' }
  const allCompletionResources = allRes.filter(r => r.key?.option.case === 'completion')
  const allInstalledScripts = allCompletionResources.filter(r =>
    r.state !== SetupState.ABSENT
    && r.state !== SetupState.UNSPECIFIED
    && r.state !== SetupState.UNAVAILABLE)
  if (allRes.some(r => r.state === SetupState.MODIFIED))
    return { label: 'Local edit', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.UNMANAGED))
    return { label: 'Unmanaged', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.OUTDATED))
    return { label: 'Update available', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.NEEDS_REVIEW))
    return { label: 'Needs review', variant: 'warning' }
  if (allShells.some(s => !s.profileResolved && s.shell !== SetupShell.FISH))
    return { label: 'Needs profile', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.UNAVAILABLE) && !allInstalledScripts.length)
    return { label: 'Unavailable', variant: 'danger' }

  if (allInstalledScripts.length > 0) {
    for (const host of hosts) {
      const hostRes = completionResourcesForHost(host)
      const hostInstalled = hostRes.filter(r =>
        r.key?.option.case === 'completion'
        && r.state !== SetupState.ABSENT
        && r.state !== SetupState.UNSPECIFIED
        && r.state !== SetupState.UNAVAILABLE)
      const hostShells = [
        ...new Set(hostInstalled.flatMap(r => r.key?.option.case === 'completion'
          ? [r.key.option.value]
          : [])),
      ]
      for (const sh of hostShells) {
        const profileIds = new Set(host.installedShells
          .filter(s => s.shell === sh && s.profileId)
          .map(s => s.profileId))
        const verifyResources = hostRes.filter(r => profileIds.has(r.id))
        if (verifyResources.length > 0) {
          if (verifyResources.some(r => r.state === SetupState.UNVERIFIED))
            return { label: 'Unverified', variant: 'warning' }
        }
        else if (hostInstalled.some(r => r.key?.option.case === 'completion' && r.key.option.value === sh && r.state === SetupState.UNVERIFIED)) {
          return { label: 'Unverified', variant: 'warning' }
        }
      }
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
  if (allCompletionResources.length > 0)
    return { label: 'Off' }
  if (allRes.some(r => r.state === SetupState.UNVERIFIED))
    return { label: 'Unverified', variant: 'warning' }
  if (allRes.some(r => r.state === SetupState.VERIFIED || r.state === SetupState.CURRENT))
    return { label: 'Verified', variant: 'success' }
  return { label: 'Off' }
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
    return { label: 'Not installed' }
  if (relevant.some(r => r.state === SetupState.OWNED_BROKEN))
    return { label: 'Needs repair', variant: 'danger' }
  if (relevant.some(r => r.state === SetupState.MODIFIED))
    return { label: 'Local edit', variant: 'warning' }
  if (relevant.some(r => r.state === SetupState.UNMANAGED))
    return { label: 'Unmanaged', variant: 'warning' }
  if (relevant.some(r => r.state === SetupState.OUTDATED))
    return { label: 'Update available', variant: 'warning' }
  if (relevant.some(r => r.state === SetupState.NEEDS_REVIEW))
    return { label: 'Needs review', variant: 'warning' }

  const installedNames = new Set(relevant.flatMap(r => (r.state === SetupState.CURRENT || r.state === SetupState.PACKAGE_MANAGED) && r.key?.option.case === 'skillName'
    ? [r.key.option.value]
    : []))
  if (installedNames.size === 0) {
    if (relevant.some(r => r.state === SetupState.UNAVAILABLE))
      return { label: 'Unavailable', variant: 'danger' }
    return { label: 'Not installed' }
  }
  const savedSkillNames = new Set(options.flatMap(o => o.key?.option.case === 'skillName' && o.savedChoice === true
    ? [o.key.option.value]
    : []))
  const expectedNames = savedSkillNames.size > 0
    ? savedSkillNames
    : new Set(relevant.flatMap(r => r.key?.option.case === 'skillName'
        ? [r.key.option.value]
        : []))
  const total = Math.max(installedNames.size, expectedNames.size)
  return {
    label: `${installedNames.size} of ${total} installed`,
    variant: installedNames.size === total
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

  for (const host of hosts) {
    const cliUserOption = host.options.find(o => o.key?.option.case === 'cliDirectory' && o.key.option.value === SetupDirectory.USER && o.applicable)
    const cliOptions = new Set(host.options.flatMap(o => o.applicable && o.key?.option.case === 'cliDirectory'
      ? [o.key.option.value]
      : []))
    const completionOptions = new Map(host.options.flatMap(o => o.applicable && o.key?.option.case === 'completion'
      ? [
          [o.key.option.value, o] as const,
        ]
      : []))
    const skillsTool = host.options.find(o => o.applicable && o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)
    const skillsSaved = !!skillsTool && initialChoice(skillsTool)

    for (const r of host.resources) {
      const key = r.key?.option
      if (!key?.case)
        continue
      if (key.case === 'cliDirectory') {
        if (!cliOptions.has(key.value))
          continue
        if (r.state === SetupState.ABSENT && cliUserOption && key.value === SetupDirectory.USER)
          installTools.add(SetupTool.COMMANDS)
        else if (UPDATE_STATES.has(r.state))
          updateTools.add(SetupTool.COMMANDS)
      }
      else if (key.case === 'completion') {
        const opt = completionOptions.get(key.value)
        if (!opt)
          continue
        if (r.state === SetupState.ABSENT && initialChoice(opt))
          installTools.add(SetupTool.COMPLETION)
        else if (UPDATE_STATES.has(r.state))
          updateTools.add(SetupTool.COMPLETION)
      }
      else if (key.case === 'startupProfileId') {
        const opt = host.options.find(o => o.applicable && o.key?.option.case === 'startupProfileId' && o.key.option.value === key.value)
        if (opt && UPDATE_STATES.has(r.state))
          updateTools.add(SetupTool.COMPLETION)
      }
      else if (key.case === 'skillName') {
        if (UPDATE_STATES.has(r.state)) {
          updateTools.add(SetupTool.SKILLS)
        }
        else if (r.state === SetupState.ABSENT && skillsSaved) {
          const skillOpt = host.options.find(o => o.applicable && o.key?.option.case === 'skillName' && o.key.option.value === key.value)
          const target = r.qualifiers.find(q => q.option.case === 'skillTarget')?.option.value
          const targetOpt = typeof target === 'string'
            ? host.options.find(o => o.applicable && o.key?.option.case === 'skillTarget' && o.key.option.value === target)
            : undefined
          if (skillOpt && initialChoice(skillOpt) && targetOpt && initialChoice(targetOpt))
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

  if (installTools.size > 0) {
    const task = {
      ...initialTask(hosts),
    }
    if (updateTools.has(SetupTool.SKILLS))
      task[`tool:${SetupTool.SKILLS}`] = true
    const activeNames = [SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS]
      .filter(tool => task[`tool:${tool}`] !== false)
      .map(tool => toolNames[tool])
    return {
      ready: true,
      kind: 'install',
      summary: `Set up ${formatList(activeNames)} with recommended defaults.`,
      task,
    }
  }

  if (updateTools.size > 0) {
    const ordered = [SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS].filter(tool => updateTools.has(tool))
    const task: Overrides = Object.fromEntries(
      [SetupTool.COMMANDS, SetupTool.COMPLETION, SetupTool.SKILLS].map(tool => [
        `tool:${tool}`,
        updateTools.has(tool),
      ]),
    )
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
