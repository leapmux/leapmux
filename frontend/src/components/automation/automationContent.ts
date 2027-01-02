/** The complete content of an Automation in words, for a user who decides about it and did not write it. */

import type { AgentLaunch } from '~/generated/proto/leapmux/v1/agent_pb'
import type { Automation, AutomationSchedule, AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GitSetup } from '~/generated/proto/leapmux/v1/git_pb'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { GIT_MODE_LABELS, GitMode } from '~/hooks/useGitModeState'
import { scheduleText } from '~/lib/automationSchedule'
import { durationText } from '~/lib/durationText'
import { everyText } from './automationForm'
import { permissionWords } from './automationState'

/** One value, below its label. */
export interface ContentPart {
  label: string
  text: string
  /** It is a command, a path, or a branch, so each of its characters counts. */
  isCode: boolean
  isMarkdown?: boolean
  /** It can do something without a question that Smart asks about. */
  isWarning?: boolean
}

export interface AutomationContent {
  /** The commands, the permissions, the agent, the instruction, and the times, in this order. */
  main: ContentPart[]
  /** Everything else, as short values. */
  rest: ContentPart[]
}

const prose = (label: string, text: string): ContentPart => ({ label, text, isCode: false })
const code = (label: string, text: string): ContentPart => ({ label, text, isCode: true })

const inShell = (shell: string) => shell && `, in ${shell}`
const withTitle = (label: string, title: string) => title ? `${label}: ${title}` : label

export const TIDY_RIGHTS_SENTENCES = 'Its agent can change the entries of every level except the workspaces, when the run looks at them. It can read the committed files of your repositories on this machine.'

/** `roleName` gives the name of a role, or `undefined` for one that nobody knows. */
export function contentOf(spec: AutomationSpec, { agentProvider }: Pick<Automation, 'agentProvider'>, roleName: (roleId: string) => string | undefined): AutomationContent {
  const { launch } = spec
  const options = launch?.options ?? {}
  const permissions = permissionWords({ permissionPreset: launch?.permissionPreset ?? 0, permissionMode: options[OPTION_ID_PERMISSION_MODE] ?? '' })
  return {
    main: [
      ...(spec.tidiesMemory ? [{ ...prose('Shared memory', TIDY_RIGHTS_SENTENCES), isWarning: true }] : []),
      ...spec.events.flatMap(({ title, kind }) => kind.case === 'check'
        ? [code(withTitle(`Check, ${everyText(kind.value.intervalSeconds)}${inShell(kind.value.shell)}`, title), kind.value.command)]
        : []),
      ...(spec.onlyIf ? [code(`Only if${inShell(spec.onlyIf.shell)}`, spec.onlyIf.command)] : []),
      ...(spec.terminal
        ? [code(`Terminal command${inShell(spec.terminal.shell)}`, spec.terminal.command)]
        : [
            { ...prose('Permissions', permissions.text), isWarning: permissions.isWarning },
            prose('Agent', agentProviderLabel(launch?.agentProvider || agentProvider)),
            { ...prose('Instruction', spec.instruction), isMarkdown: true },
          ]),
      ...spec.events.flatMap(({ title, kind }) => kind.case === 'time' ? [prose(withTitle('Time', title), timeText(kind.value))] : []),
    ],
    rest: [
      ...(launch?.roleId ? [prose('Role', roleName(launch.roleId) ?? 'A deleted role')] : []),
      ...(options[OPTION_ID_MODEL] ? [prose('Model', options[OPTION_ID_MODEL])] : []),
      ...(options[OPTION_ID_EFFORT] ? [prose('Effort', options[OPTION_ID_EFFORT])] : []),
      ...otherOptions(options),
      ...(launch?.withoutWorkspaceMemory ? [prose('Memory of the workspace', 'not used')] : []),
      ...(launch ? placeOf(launch) : []),
      prose('Stop a run after', durationText(Number(spec.runLimitMs))),
      prose('When a run ends', spec.notifyWhenDone ? 'tells you' : 'quiet'),
    ],
  }
}

const NAMED_OPTIONS: readonly string[] = [OPTION_ID_MODEL, OPTION_ID_EFFORT, OPTION_ID_PERMISSION_MODE]

/** Each other option of the program, with the words of the program. */
function otherOptions(options: Readonly<Record<string, string>>): ContentPart[] {
  return Object.entries(options)
    .filter(([id]) => !NAMED_OPTIONS.includes(id))
    .sort(([a], [b]) => a < b ? -1 : 1)
    .map(([id, value]) => code(`Option ${id}`, value))
}

/** Every value of a time, such as "Weekdays at 09:00, Asia/Seoul, up to 15 minutes later, and once after the machine was off". */
function timeText({ expression, timeZone, randomDelaySeconds, runAfterAbsence }: AutomationSchedule): string {
  return [
    scheduleText(expression),
    timeZone,
    randomDelaySeconds > 0 && `up to ${durationText(randomDelaySeconds * 1000)} later`,
    runAfterAbsence ? 'and once after the machine was off' : 'and not after the machine was off',
  ].filter(Boolean).join(', ')
}

function placeOf({ additionalDirs, gitSetup, scratch, workingDir }: AgentLaunch): ContentPart[] {
  if (scratch)
    return [prose('Folder', 'Scratch')]
  return [
    code('Folder', workingDir),
    ...additionalDirs.map(dir => code('Additional folder', dir)),
    code('Git mode', gitModeText(gitSetup)),
  ]
}

function gitModeText(setup: GitSetup | undefined): string {
  const from = (base: string) => base ? `, from ${shortRef(base)}` : ', from the current branch'
  const mode = setup?.mode
  switch (mode?.case) {
    case 'createWorktree':
      return `${GIT_MODE_LABELS[GitMode.CreateWorktree]} (${shortRef(mode.value.branch)}${from(mode.value.baseBranch)})`
    case 'createBranch':
      return `${GIT_MODE_LABELS[GitMode.CreateBranch]} (${shortRef(mode.value.name)}${from(mode.value.baseBranch)})`
    case 'checkoutBranch':
      return `${GIT_MODE_LABELS[GitMode.SwitchBranch]} (${shortRef(mode.value)})`
    case 'useWorktree':
      return `${GIT_MODE_LABELS[GitMode.UseWorktree]} (${mode.value.selector.case === 'branch' ? `branch ${shortRef(mode.value.selector.value)}` : mode.value.selector.value ?? ''})`
    default:
      return GIT_MODE_LABELS[GitMode.Current]
  }
}

/** A ref as the app shows it. "refs/remotes/origin/x:refs/heads/x" makes a new local branch from a remote one. */
function shortRef(ref: string): string {
  const [source, branch] = ref.split(':')
  return branch === undefined
    ? ref.replace(/^refs\/(?:heads|remotes)\//, '')
    : `${shortRef(branch)} from ${shortRef(source!)}`
}
