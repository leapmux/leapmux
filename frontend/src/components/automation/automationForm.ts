/** The state of the form of an Automation, and its way from a spec and back to a spec. */

import type { AgentLaunch, AgentProvider, PermissionPreset } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AutomationCheck, AutomationEvent, AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import type { GitModeIntent } from '~/hooks/useGitModeState'
import type { ScheduleControls, Weekday } from '~/lib/automationSchedule'
import type { AgentDraftForm } from '~/stores/draftTabs.store'
import { clone, create, equals } from '@bufbuild/protobuf'
import { providerFor } from '~/components/chat/providers/registry'
import { PERMISSION_PRESET_SPECS } from '~/components/chat/providerSettings'
import { OPTION_ID_EFFORT, OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from '~/components/chat/settingsGroups'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { AUTOMATION } from '~/generated/contracts/automations'
import { AgentLaunchSchema, PermissionPresetKind, AgentProvider as Provider } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationConditionSchema, AutomationEventSchema, AutomationSpecSchema, AutomationTerminalSchema, AutomationWebhookMode } from '~/generated/proto/leapmux/v1/automation_pb'
import { GitSetupSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { intentForSetup, setupForIntent } from '~/hooks/useGitModeState'
import { buildSchedule, readSchedule, scheduleText } from '~/lib/automationSchedule'
import { durationText } from '~/lib/durationText'
import { shellBaseName } from '~/lib/shellCommand'
import { slugify } from '~/lib/slug'
import { utf8ByteLength, validateBranchName } from '~/lib/validate'

// ---- The state ----

/** What the menu for the days holds. `several` shows a button for each day, and `cron` a field for the five fields. */
export type DaysChoice = 'daily' | 'weekdays' | Weekday | 'several' | 'cron'

/** The controls of a time. Each one keeps its value while another choice hides it. */
export interface TimeControls {
  days: DaysChoice
  weekdays: readonly Weekday[]
  time: string
  cron: string
}

export interface TimeDraft {
  kind: 'time'
  controls: TimeControls
  zone: string
  randomDelaySeconds: number
  runAfterAbsence: boolean
}

export interface CommandDraft {
  command: string
  /** Empty for the default shell of the machine. */
  shell: string
}

export interface CheckDraft extends CommandDraft {
  kind: 'check'
  intervalSeconds: number
}

export interface WebhookDraft {
  kind: 'webhook'
  mode: AutomationWebhookMode
  signatureHeader: string
  maxRunsPerHour: number
  dedupWindowSeconds: number
}

export type EventDraft = {
  /** Identifies the event in the form: the ID of a stored one, or a new key. */
  key: string
  /** Empty for a time that has its schedule as the title. */
  title: string
} & (TimeDraft | CheckDraft | WebhookDraft)

/** The choices of the launcher that an Automation keeps. */
export interface LaunchDraft extends Pick<AgentDraftForm, 'additionalDirs' | 'git' | 'options' | 'prompt' | 'provider' | 'roleId' | 'startupOptions' | 'withoutWorkspaceMemory' | 'workerId' | 'workingDir'> {
  scratch: boolean
  /** A stored preset that the menus do not show yet, because the machine did not list the options of the program. */
  storedPreset: PermissionPresetKind
}

export interface AutomationDraft {
  runType: 'agent' | 'terminal'
  terminal: CommandDraft
  name: string
  events: readonly EventDraft[]
  launch: LaunchDraft
  /** Without a command, no condition exists. */
  condition: CommandDraft
  runLimitMs: number
  notifyWhenDone: boolean
  tidiesMemory: boolean
}

/** What the launcher shows for choices that nobody made. */
export interface ShownLaunch {
  provider: AgentProvider | undefined
  /** The options that the user chose, each with a value. */
  options: Readonly<Record<string, string>>
  /** Launch-default option keys explicitly cleared back to the provider's own default. */
  defaultOptions?: readonly string[]
  presets: readonly PermissionPreset[]
}

/** A new Automation without any event. */
export function newDraft(at: { workerId: string, workingDir: string }): AutomationDraft {
  return {
    runType: 'agent',
    terminal: { command: '', shell: '' },
    name: '',
    events: [],
    launch: { ...at, additionalDirs: [], git: undefined, options: {}, prompt: '', provider: undefined, roleId: undefined, startupOptions: {}, withoutWorkspaceMemory: undefined, scratch: false, storedPreset: PermissionPresetKind.UNSPECIFIED },
    condition: { command: '', shell: '' },
    runLimitMs: AUTOMATION.run.defaultMs,
    notifyWhenDone: false,
    tidiesMemory: false,
  }
}

let newKeys = 0
const newKey = () => `new-${++newKeys}`

export function newTime(): EventDraft {
  return {
    key: newKey(),
    title: '',
    kind: 'time',
    controls: controlsOf({ kind: 'days', days: ['mon', 'tue', 'wed', 'thu', 'fri'], time: '09:00' }),
    zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    randomDelaySeconds: 0,
    runAfterAbsence: true,
  }
}

export function newCheck(): EventDraft {
  return { key: newKey(), title: '', kind: 'check', command: '', shell: '', intervalSeconds: AUTOMATION.check.defaultIntervalSeconds }
}

export function newWebhook(): EventDraft {
  return {
    key: newKey(),
    title: '',
    kind: 'webhook',
    mode: AutomationWebhookMode.DOORBELL,
    signatureHeader: '',
    maxRunsPerHour: 0,
    dedupWindowSeconds: 0,
  }
}

// ---- The controls of a time ----

const WEEKDAYS: readonly Weekday[] = ['mon', 'tue', 'wed', 'thu', 'fri']
const EVERY_DAY: readonly Weekday[] = [...WEEKDAYS, 'sat', 'sun']
const DEFAULT_CRON = '0 9 * * mon-fri'

function controlsOf(schedule: ScheduleControls): TimeControls {
  if (schedule.kind === 'cron')
    return { days: 'cron', weekdays: ['mon'], time: '09:00', cron: schedule.fields }
  const { days, time } = schedule
  const choice = [
    { days: 'daily', holds: EVERY_DAY.length === days.length },
    { days: 'weekdays', holds: days.length === WEEKDAYS.length && WEEKDAYS.every(day => days.includes(day)) },
  ] as const
  return {
    days: choice.find(({ holds }) => holds)?.days ?? (days.length === 1 ? days[0]! : 'several'),
    weekdays: days,
    time,
    cron: DEFAULT_CRON,
  }
}

/** The controls for a stored expression. One that the app cannot read shows in the field for cron, as it is. */
export function readControls(expression: string): TimeControls {
  return controlsOf(readSchedule(expression) ?? { kind: 'cron', fields: expression })
}

/** The expression for the controls, or an empty text while a value is missing. */
export function expressionOf({ days, weekdays, time, cron }: TimeControls): string {
  if (days === 'cron')
    return buildSchedule({ kind: 'cron', fields: cron }) ?? ''
  const chosen = days === 'daily' ? EVERY_DAY : days === 'weekdays' ? WEEKDAYS : days === 'several' ? weekdays : [days]
  return buildSchedule({ kind: 'days', days: chosen, time }) ?? ''
}

// ---- From a spec ----

export function draftOf(spec: AutomationSpec, workerId: string): AutomationDraft {
  return {
    runType: spec.terminal ? 'terminal' : 'agent',
    terminal: { command: spec.terminal?.command ?? '', shell: spec.terminal?.shell ?? '' },
    name: spec.name,
    events: spec.events.flatMap(event => draftOfEvent(event) ?? []),
    launch: launchDraftOf(spec.launch ?? create(AgentLaunchSchema), spec.instruction, workerId),
    condition: { command: spec.onlyIf?.command ?? '', shell: spec.onlyIf?.shell ?? '' },
    runLimitMs: Number(spec.runLimitMs),
    notifyWhenDone: spec.notifyWhenDone,
    tidiesMemory: spec.tidiesMemory,
  }
}

function draftOfEvent({ eventId, title, kind }: AutomationEvent): EventDraft | undefined {
  const key = eventId || newKey()
  switch (kind.case) {
    case 'time':
      return {
        key,
        title,
        kind: 'time',
        controls: readControls(kind.value.expression),
        zone: kind.value.timeZone,
        randomDelaySeconds: kind.value.randomDelaySeconds,
        runAfterAbsence: kind.value.runAfterAbsence,
      }
    case 'check':
      return { key, title, kind: 'check', command: kind.value.command, shell: kind.value.shell, intervalSeconds: kind.value.intervalSeconds }
    case 'webhook': {
      const { mode, signatureHeader, maxRunsPerHour, dedupWindowSeconds } = kind.value
      return { key, title, kind: 'webhook', mode, signatureHeader, maxRunsPerHour, dedupWindowSeconds }
    }
    default:
      return undefined
  }
}

function launchDraftOf(launch: AgentLaunch, instruction: string, workerId: string): LaunchDraft {
  const startupIds = new Set(providerFor(launch.agentProvider)?.configuration?.startupOptionGroups?.map(({ id }) => id))
  const options = Object.entries(launch.options)
  return {
    workerId,
    workingDir: launch.workingDir,
    scratch: launch.scratch,
    additionalDirs: [...launch.additionalDirs],
    git: intentForSetup(launch.gitSetup),
    provider: launch.agentProvider || undefined,
    options: Object.fromEntries(options.filter(([id]) => !startupIds.has(id))),
    startupOptions: Object.fromEntries(options.filter(([id]) => startupIds.has(id))),
    storedPreset: launch.permissionPreset,
    roleId: launch.roleId,
    withoutWorkspaceMemory: launch.withoutWorkspaceMemory,
    prompt: instruction,
  }
}

// ---- Back to a spec ----

/** The present values, and the ones at the start with the spec that they came from. */
export interface DraftWithStart {
  now: AutomationDraft
  start: AutomationDraft
  /** Undefined for a new Automation. */
  base: AutomationSpec | undefined
}

const isSame = (a: unknown, b: unknown): boolean => JSON.stringify(a) === JSON.stringify(b)

/**
 * The spec for the present values. Each value that the user did not change comes from the spec at the start, so a save
 * without a change gives the same bytes, and a value that this form does not know stays.
 */
export function specOf({ now, start, base }: DraftWithStart, shown: ShownLaunch): AutomationSpec {
  const spec = base ? clone(AutomationSpecSchema, base) : create(AutomationSpecSchema)
  if (!base || now.name !== start.name)
    spec.name = now.name.trim()
  if (now.runType === 'terminal') {
    const { workingDir, scratch, git } = now.launch
    spec.launch = create(AgentLaunchSchema, { workingDir, scratch })
    const setup = !scratch && git && setupForIntent(git)
    if (setup)
      spec.launch.gitSetup = create(GitSetupSchema, setup)
    spec.terminal = create(AutomationTerminalSchema, now.terminal)
    spec.instruction = ''
  }
  else {
    delete spec.terminal
    const agentBase = base?.terminal ? undefined : base
    if (!agentBase || !isSame(now.launch, start.launch))
      spec.launch = launchOf(now.launch, agentBase && { draft: start.launch, launch: agentBase.launch ?? create(AgentLaunchSchema) }, shown)
    // The editor can drop the empty lines around the text.
    if (!agentBase || now.launch.prompt.trim() !== start.launch.prompt.trim())
      spec.instruction = now.launch.prompt
  }
  if (!base || !isSame(now.events, start.events))
    spec.events = now.events.map(event => eventOf(event, base ? start.events : [], base?.events ?? []))
  if (!base || !isSame(now.condition, start.condition)) {
    if (now.condition.command.trim() === '')
      delete spec.onlyIf
    else
      spec.onlyIf = create(AutomationConditionSchema, now.condition)
  }
  if (!base || now.runLimitMs !== start.runLimitMs)
    spec.runLimitMs = BigInt(now.runLimitMs)
  spec.notifyWhenDone = now.notifyWhenDone
  spec.tidiesMemory = now.tidiesMemory
  return spec
}

function eventOf(event: EventDraft, start: readonly EventDraft[], stored: readonly AutomationEvent[]): AutomationEvent {
  const before = start.find(({ key }) => key === event.key)
  const present = stored.find(({ eventId }) => eventId === event.key)
  if (present && isSame(before, event))
    return present
  const title = event.title.trim()
  const eventId = present?.eventId ?? ''
  if (event.kind === 'check') {
    const { command, shell, intervalSeconds } = event
    return create(AutomationEventSchema, { eventId, title, kind: { case: 'check', value: { command, shell, intervalSeconds } } })
  }
  if (event.kind === 'webhook') {
    const { mode, maxRunsPerHour, dedupWindowSeconds } = event
    const signatureHeader = mode === AutomationWebhookMode.MAILBOX ? event.signatureHeader.trim() : ''
    return create(AutomationEventSchema, { eventId, title, kind: { case: 'webhook', value: { mode, signatureHeader, maxRunsPerHour, dedupWindowSeconds } } })
  }
  const { controls, zone, randomDelaySeconds, runAfterAbsence } = event
  // Another spelling of the same schedule must not look like a change, because the Worker then plans the time again.
  const expression = present?.kind.case === 'time' && before?.kind === 'time' && isSame(before.controls, controls)
    ? present.kind.value.expression
    : expressionOf(controls)
  return create(AutomationEventSchema, { eventId, title, kind: { case: 'time', value: { expression, timeZone: zone, randomDelaySeconds, runAfterAbsence } } })
}

function launchOf(now: LaunchDraft, stored: { draft: LaunchDraft, launch: AgentLaunch } | undefined, shown: ShownLaunch): AgentLaunch {
  const launch = stored ? clone(AgentLaunchSchema, stored.launch) : create(AgentLaunchSchema)
  const changed = (...fields: (keyof LaunchDraft)[]) => !stored || fields.some(field => !isSame(now[field], stored.draft[field]))
  if (changed('workingDir'))
    launch.workingDir = now.workingDir
  launch.scratch = now.scratch
  if (changed('additionalDirs'))
    launch.additionalDirs = [...now.additionalDirs]
  if (changed('git', 'workingDir', 'scratch')) {
    const setup = now.scratch || !now.git ? undefined : setupForIntent(now.git)
    if (setup)
      launch.gitSetup = create(GitSetupSchema, setup)
    else
      delete launch.gitSetup
  }
  if (changed('roleId')) {
    if (now.roleId)
      launch.roleId = now.roleId
    else
      delete launch.roleId
  }
  if (changed('withoutWorkspaceMemory') && now.withoutWorkspaceMemory !== undefined)
    launch.withoutWorkspaceMemory = now.withoutWorkspaceMemory
  if (changed('provider', 'roleId'))
    launch.agentProvider = providerOf(now, shown)
  if (changed('provider', 'options', 'startupOptions')) {
    const { preset, options } = withPreset(shown)
    launch.options = options
    launch.defaultOptions = !stored && shown.defaultOptions?.length ? [...shown.defaultOptions] : []
    const hasExplicitPermission = hasPermissionOption(shown, options)
    // The stored preset stays while the program does not list it, but never beside an explicit permission option, because the two exclude each other.
    launch.permissionPreset = preset ?? (hasExplicitPermission ? PermissionPresetKind.UNSPECIFIED : now.storedPreset)
    if (launch.permissionPreset !== PermissionPresetKind.UNSPECIFIED || hasExplicitPermission)
      launch.defaultPermissions = false
  }
  return launch
}

/** Whether `options` explicitly sets any permission axis of the shown provider. */
function hasPermissionOption(shown: ShownLaunch, options: Record<string, string>): boolean {
  const permissionIds = new Set(shown.presets.flatMap(preset => Object.keys(preset.options)))
  if (permissionIds.size === 0)
    return OPTION_ID_PERMISSION_MODE in options
  for (const id of permissionIds) {
    if (id in options)
      return true
  }
  return false
}

/** The program to store: the one that the user chose or sees. */
function providerOf({ provider }: LaunchDraft, { provider: shown }: ShownLaunch): AgentProvider {
  return provider ?? shown ?? Provider.UNSPECIFIED
}

/** The options with Smart or Bypass as a preset, when they hold all options of one. */
function withPreset({ options, presets }: ShownLaunch): { preset: PermissionPresetKind | undefined, options: Record<string, string> } {
  const preset = presets.find(({ options: own }) => Object.keys(own).length > 0 && Object.entries(own).every(([id, value]) => options[id] === value))
  return {
    preset: preset?.kind,
    options: Object.fromEntries(Object.entries(options).filter(([id]) => !(preset && id in preset.options))),
  }
}

/** Whether a save would store something new. */
export function isChanged(draft: DraftWithStart, shown: ShownLaunch): boolean {
  return draft.now.launch.workerId !== draft.start.launch.workerId
    || !equals(AutomationSpecSchema, specOf(draft, shown), specOf({ ...draft, now: draft.start }, shown))
}

// ---- The branch prefix ----

/** What a run adds to the prefix: the date, the time, and the first 4 characters of its ID. */
const ADDED_ID = '4f2a'
const LONGEST_ADDITION = `-20261228-0900-${ADDED_ID}`

export function suggestedPrefix(name: string): string {
  return `automation/${slugify(name) || 'run'}`
}

/** The branch that a run at this moment would get. */
export function exampleBranch(prefix: string, at: Date): string {
  const two = (n: number) => String(n).padStart(2, '0')
  return `${prefix}-${at.getFullYear()}${two(at.getMonth() + 1)}${two(at.getDate())}-${two(at.getHours())}${two(at.getMinutes())}-${ADDED_ID}`
}

/** Why a prefix gives no branch name, in the words of the Worker, or `undefined`. */
export function prefixFault(prefix: string): string | undefined {
  const bytes = utf8ByteLength(prefix)
  if (bytes > AUTOMATION.branchPrefixMaxBytes)
    return `The branch prefix has ${bytes} bytes. Use at most ${AUTOMATION.branchPrefixMaxBytes}.`
  const fault = validateBranchName(prefix && prefix + LONGEST_ADDITION)
  return fault === null
    ? undefined
    : `This gives no valid branch name: it ${fault.replace('Branch name ', '').replace(/contain (\S+)$/, 'contain “$1”')}.`
}

// ---- Words ----

/** "every 5 minutes", "every minute", or "every 1 hour 30 minutes". */
export function everyText(seconds: number): string {
  return `every ${durationText(seconds * 1000).replace(/^1 (\w+)$/, '$1')}`
}

/** When a run starts after its planned time: "Exactly on Time", or "Up to 15 Minutes Later". */
export function startText(delaySeconds: number): string {
  if (delaySeconds === 0)
    return 'Exactly on Time'
  return `Up to ${durationText(delaySeconds * 1000).replace(/ [a-z]/g, start => start.toUpperCase())} Later`
}

/** The title of an event as the lists show it. Empty for a check without one, and for a time that is not complete. */
export function eventTitle(event: EventDraft): string {
  return event.title.trim() || (event.kind === 'time' ? scheduleText(expressionOf(event.controls)) : event.kind === 'webhook' ? 'Webhook' : '')
}

/** The line that says what the runs do, such as "Stops after 2 hours · quiet at the end". */
export function runOptionsText({ runLimitMs, notifyWhenDone }: Pick<AutomationDraft, 'runLimitMs' | 'notifyWhenDone'>): string {
  return `Stops after ${durationText(runLimitMs)} · ${notifyWhenDone ? 'tells you' : 'quiet'} at the end`
}

/** The shells that hide an error of a condition. `elvish` ends with 2 for each one, so it hides none. */
const SHELLS_THAT_HIDE_AN_ERROR: readonly string[] = AUTOMATION.shellsWithoutMissingProgram.filter(shell => shell !== 'elvish')

/** What the user must know about a shell, or `undefined`. */
export function shellNote(kind: 'check' | 'condition', shell: string): string | undefined {
  const name = shellBaseName(shell)
  if (kind === 'check') {
    return (AUTOMATION.shellsWithoutMissingProgram as readonly string[]).includes(name)
      ? `In ${name}, a program that does not exist looks like a problem. Test the check first.`
      : undefined
  }
  return SHELLS_THAT_HIDE_AN_ERROR.includes(name)
    ? `In ${name}, a command with an error looks like “no run”. Test the condition first.`
    : undefined
}

// ---- What is wrong ----

/** One value that nobody can save. The fields have the names of the file, such as `events[0].every`. */
export interface AutomationFault {
  field: string
  /** Complete without the field, because it stands below the control. */
  text: string
}

/** A fault of the Worker as a sentence. It writes some of them for the command line, without a capital letter and a period. */
export function faultSentence(text: string): string {
  const sentence = text.charAt(0).toUpperCase() + text.slice(1)
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`
}

/** The values that are too long, or that stand twice. The Worker checks the same ones, with the same words. */
export function limitFaults(spec: AutomationSpec): AutomationFault[] {
  const faults: AutomationFault[] = []
  const add = (field: string, text: string) => faults.push({ field, text })
  const checkBytes = (field: string, what: 'command' | 'instruction' | 'name', text: string, most: number) => {
    const bytes = utf8ByteLength(text)
    if (bytes > most)
      add(field, `The ${what} has ${bytes} bytes. Use at most ${most}.`)
  }
  checkBytes('name', 'name', spec.name, AUTOMATION.nameMaxBytes)
  const known = new Set<string>()
  spec.events.forEach(({ title, kind }, i) => {
    const place = `events[${i}]`
    if (kind.case === 'check')
      checkBytes(`${place}.check`, 'command', kind.value.command, AUTOMATION.check.commandMaxBytes)
    const characters = [...title].length
    const shown = title || (kind.case === 'time' ? scheduleText(kind.value.expression) : kind.case === 'webhook' ? 'Webhook' : '')
    const identity = `${kind.case}:${shown}`
    if (characters > AUTOMATION.eventTitleMaxChars)
      add(`${place}.title`, `The title has ${characters} characters. Use at most ${AUTOMATION.eventTitleMaxChars}.`)
    else if (shown !== '' && known.has(identity))
      add(`${place}.title`, `Two ${kind.case}s have the title “${shown}”. Give each one its own title.`)
    known.add(identity)
  })
  checkBytes('only_if', 'command', spec.onlyIf?.command ?? '', AUTOMATION.check.commandMaxBytes)
  checkBytes('terminal.command', 'command', spec.terminal?.command ?? '', AUTOMATION.check.commandMaxBytes)
  checkBytes('instruction', 'instruction', spec.instruction, AUTOMATION.instructionMaxBytes)
  return faults
}

/** The first thing that is missing, as the reason why the main button is off. `launch` is the one of the launcher. */
export function missingText(spec: AutomationSpec, launch: string | undefined): string | undefined {
  if (spec.events.length === 0)
    return 'Add an event first.'
  if (spec.name === '')
    return 'Give the Automation a name.'
  for (const { title, kind } of spec.events) {
    if (kind.case === 'time' && kind.value.expression === '')
      return 'Give the time a day and an hour that exist.'
    if (kind.case === 'check' && title === '')
      return 'Give the check a title.'
    if (kind.case === 'check' && kind.value.command.trim() === '')
      return 'Write the command of the check.'
  }
  if (spec.terminal)
    return launch ?? (spec.terminal.command.trim() === '' ? 'Write a terminal command.' : undefined)
  return launch ?? (spec.instruction.trim() === '' ? 'Write an instruction.' : undefined)
}

/** Why the launch cannot be stored, or `undefined`. */
export function missingInLaunch({ workerId, workingDir, scratch, git }: LaunchDraft, { isComplete, isFolderKnown }: { isComplete: boolean, isFolderKnown: boolean }): string | undefined {
  // Without this answer, a repository would look like a folder without Git, and each run would work in it directly.
  if (isComplete && !scratch && !isFolderKnown)
    return 'The machine still reads the folder.'
  if (isComplete)
    return undefined
  if (!workerId)
    return 'Choose a machine.'
  if (!scratch && !workingDir)
    return 'Choose a folder.'
  return (git && !scratch && missingInGit(git)) || 'Check how each run starts.'
}

function missingInGit(git: GitModeIntent): string | undefined {
  const setup = setupForIntent(git)?.mode
  switch (setup?.case) {
    case 'checkoutBranch':
      return setup.value ? undefined : 'Choose a branch.'
    case 'useWorktree':
      return setup.value?.selector?.value ? undefined : 'Choose a worktree.'
    case 'createBranch':
      return prefixFault(setup.value?.name ?? '') && 'Correct the branch prefix.'
    case 'createWorktree':
      return prefixFault(setup.value?.branch ?? '') && 'Correct the branch prefix.'
    default:
      return undefined
  }
}

// ---- The changes of somebody else ----

/**
 * What somebody else changed since `before`, in words: "every minute in place of every 5 minutes, and the mode Bypass". It
 * is empty only for the same values, because the user decides with it whether the own version goes over the other one.
 */
export function changesText(theirs: AutomationSpec, before: AutomationSpec): string {
  const changes: (string | false | undefined)[] = [
    theirs.name !== before.name && `the name “${theirs.name}”`,
    ...eventChanges(theirs.events, before.events),
    ...launchChanges(theirs.launch ?? create(AgentLaunchSchema), before.launch ?? create(AgentLaunchSchema)),
    Boolean(theirs.terminal) !== Boolean(before.terminal) && (theirs.terminal ? 'a terminal run' : 'an agent run'),
    theirs.terminal?.command !== before.terminal?.command && 'another terminal command',
    theirs.terminal?.shell !== before.terminal?.shell && 'another terminal shell',
    theirs.instruction !== before.instruction && 'another instruction',
    theirs.onlyIf?.command !== before.onlyIf?.command && (theirs.onlyIf ? `${before.onlyIf ? 'another' : 'a'} condition` : 'no condition'),
    theirs.onlyIf?.command === before.onlyIf?.command && theirs.onlyIf?.shell !== before.onlyIf?.shell && 'another shell for the condition',
    theirs.runLimitMs !== before.runLimitMs && `a time limit of ${durationText(Number(theirs.runLimitMs))}`,
    theirs.notifyWhenDone !== before.notifyWhenDone && (theirs.notifyWhenDone ? 'a notice at the end' : 'a quiet end'),
    theirs.tidiesMemory !== before.tidiesMemory && (theirs.tidiesMemory ? 'tidies up the shared memory' : 'does not tidy up the shared memory'),
  ]
  const texts = changes.filter(change => typeof change === 'string')
  if (texts.length === 0 && !equals(AutomationSpecSchema, theirs, before))
    return 'other values'
  return texts.length < 2
    ? texts.join('')
    : `${texts.slice(0, -1).join(', ')}, and ${texts.at(-1)}`
}

function eventChanges(theirs: readonly AutomationEvent[], before: readonly AutomationEvent[]): string[] {
  const titleOf = ({ title, kind }: AutomationEvent) => title || (kind.case === 'time' ? scheduleText(kind.value.expression) : '')
  const gone = before.filter(old => !theirs.some(({ eventId }) => eventId === old.eventId)).map(old => `no event “${titleOf(old)}”`)
  return [...gone, ...theirs.flatMap((event) => {
    const old = before.find(({ eventId }) => eventId === event.eventId)
    if (!old)
      return [`one more event “${titleOf(event)}”`]
    if (equals(AutomationEventSchema, old, event))
      return []
    if (event.kind.case === 'check' && old.kind.case === 'check')
      return checkChanges(event.kind.value, old.kind.value) ?? [`“${titleOf(event)}” in place of “${titleOf(old)}”`]
    return titleOf(event) === titleOf(old)
      ? [`other options for “${titleOf(event)}”`]
      : [`“${titleOf(event)}” in place of “${titleOf(old)}”`]
  })]
}

function checkChanges(theirs: AutomationCheck, before: AutomationCheck): string[] | undefined {
  const changes = [
    theirs.command !== before.command && 'another command of a check',
    theirs.shell !== before.shell && 'another shell of a check',
    theirs.intervalSeconds !== before.intervalSeconds && `${everyText(theirs.intervalSeconds)} in place of ${everyText(before.intervalSeconds)}`,
  ].filter(change => typeof change === 'string')
  return changes.length > 0 ? changes : undefined
}

function launchChanges(theirs: AgentLaunch, before: AgentLaunch): (string | false | undefined)[] {
  const choice = (words: string, now: string | undefined, old: string | undefined) => now !== old && (now ? `the ${words} ${now}` : `no ${words}`)
  // A preset and a mode are two ways to say the same thing, and a launch has only one of them.
  const modeOf = ({ permissionPreset, options }: AgentLaunch) =>
    PERMISSION_PRESET_SPECS.find(({ protoKind }) => protoKind === permissionPreset)?.shortLabel ?? options[OPTION_ID_PERMISSION_MODE]
  const known: string[] = [OPTION_ID_MODEL, OPTION_ID_EFFORT, OPTION_ID_PERMISSION_MODE]
  const others = (options: Record<string, string>) => Object.entries(options).filter(([id]) => !known.includes(id)).sort(([a], [b]) => a.localeCompare(b))
  return [
    theirs.agentProvider !== before.agentProvider && (theirs.agentProvider ? `the agent ${agentProviderLabel(theirs.agentProvider)}` : 'the agent of the role'),
    choice('model', theirs.options[OPTION_ID_MODEL], before.options[OPTION_ID_MODEL]),
    choice('effort', theirs.options[OPTION_ID_EFFORT], before.options[OPTION_ID_EFFORT]),
    choice('mode', modeOf(theirs), modeOf(before)),
    !isSame(others(theirs.options), others(before.options)) && 'other options of the agent',
    (theirs.roleId ?? '') !== (before.roleId ?? '') && (theirs.roleId ? 'another role' : 'no role'),
    (theirs.scratch !== before.scratch || theirs.workingDir !== before.workingDir) && (theirs.scratch ? 'Scratch' : `the folder ${theirs.workingDir}`),
    !isSame(theirs.additionalDirs, before.additionalDirs) && 'other additional folders',
    !isSame(intentForSetup(theirs.gitSetup), intentForSetup(before.gitSetup)) && 'another Git mode or branch',
    (theirs.withoutWorkspaceMemory ?? false) !== (before.withoutWorkspaceMemory ?? false) && `${theirs.withoutWorkspaceMemory ? 'without' : 'with'} the memory of the workspace`,
  ]
}
