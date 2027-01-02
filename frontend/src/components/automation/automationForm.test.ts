import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AutomationDraft, DraftWithStart, ShownLaunch } from './automationForm'
import type { AutomationSpec } from '~/generated/proto/leapmux/v1/automation_pb'
import { create, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider, PermissionPresetKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { AutomationSpecSchema } from '~/generated/proto/leapmux/v1/automation_pb'
import { GitMode } from '~/hooks/useGitModeState'
import {
  changesText,
  draftOf,
  eventTitle,
  everyText,
  exampleBranch,
  expressionOf,
  faultSentence,
  isChanged,
  limitFaults,
  missingInLaunch,
  missingText,
  newCheck,
  newDraft,
  newTime,
  prefixFault,
  readControls,
  runOptionsText,
  shellNote,
  specOf,
  startText,
  suggestedPrefix,
} from './automationForm'
import '~/components/chat/providers'

type SpecInit = MessageInitShape<typeof AutomationSpecSchema>

const { CLAUDE_CODE, CODEX, MUSE_CODE } = AgentProvider
const { SMART, BYPASS, UNSPECIFIED } = PermissionPresetKind

const PRESETS = [
  { kind: SMART, options: { permissionMode: 'auto' } },
  { kind: BYPASS, options: { permissionMode: 'bypassPermissions' } },
] as unknown as ShownLaunch['presets']
const shows = (patch: Partial<ShownLaunch> = {}): ShownLaunch => ({ provider: CLAUDE_CODE, options: {}, presets: PRESETS, ...patch })

const time = (value: Record<string, unknown> = {}) => ({ eventId: 'e-time', title: '', kind: { case: 'time' as const, value: { expression: 'weekdays 09:00', timeZone: 'Asia/Seoul', runAfterAbsence: true, ...value } } })
const check = (value: Record<string, unknown> = {}, title = 'The disk is full') => ({ eventId: 'e-check', title, kind: { case: 'check' as const, value: { command: 'df -Pk /', shell: '', intervalSeconds: 300, ...value } } })
function spec(init: SpecInit = {}): AutomationSpec {
  return create(AutomationSpecSchema, {
    name: 'Watch',
    instruction: 'Find the cause.',
    runLimitMs: 7_200_000n,
    launch: { agentProvider: CLAUDE_CODE, workingDir: '/src/api' },
    events: [time()],
    ...init,
  } as SpecInit)
}

/** An open form for a stored spec, with a change of the user. */
function edited(base: AutomationSpec, change: (draft: AutomationDraft) => AutomationDraft = draft => draft): DraftWithStart {
  const start = draftOf(base, 'w-1')
  return { base, start, now: change(structuredClone(start)) }
}
const withLaunch = (patch: Partial<AutomationDraft['launch']>) => (draft: AutomationDraft): AutomationDraft => ({ ...draft, launch: { ...draft.launch, ...patch } })

const SPECS: Record<string, AutomationSpec> = {
  'a time': spec(),
  'a terminal command with its own shell': spec({ instruction: '', terminal: { command: 'echo foo\necho bar\n', shell: '/bin/sh' }, launch: { scratch: true } }),
  'nothing but what a save needs': create(AutomationSpecSchema, { events: [time()] }),
  'a time in another spelling': spec({ events: [time({ expression: ' FRI,Mon,wed  08:05 ', randomDelaySeconds: 420, runAfterAbsence: false })] }),
  'cron, and an expression that the app cannot read': spec({ events: [time({ expression: '0  9 * * MON-FRI' }), { ...time({ expression: 'every full moon' }), eventId: 'e-2', title: 'Full moon' }] }),
  'two checks with every value': spec({ events: [check({ command: '\n# A comment\n! pgrep nginx\n', shell: 'zsh', intervalSeconds: 90 }), { ...check({}, 'Other'), eventId: 'e-2' }] }),
  'a new worktree, a role, and options': spec({
    launch: { agentProvider: CODEX, workingDir: '/src/api', additionalDirs: ['/src/lib'], roleId: 'on-call', withoutWorkspaceMemory: true, options: { effort: 'high', model: 'gpt-6', sandbox: 'x' }, permissionPreset: BYPASS, gitSetup: { mode: { case: 'createWorktree', value: { branch: 'automation/watch', baseBranch: 'origin/main' } } } },
  }),
  'a new branch without a base': spec({ launch: { workingDir: '/src/api', gitSetup: { mode: { case: 'createBranch', value: { name: 'auto', baseBranch: '' } } } } }),
  'a branch': spec({ launch: { workingDir: '/src/api', gitSetup: { mode: { case: 'checkoutBranch', value: 'refs/remotes/origin/x:refs/heads/x' } } } }),
  'a worktree by its path': spec({ launch: { workingDir: '/src/api', gitSetup: { mode: { case: 'useWorktree', value: { selector: { case: 'path', value: '/src/fix' } } } } } }),
  'a worktree by its branch': spec({ launch: { workingDir: '/src/api', gitSetup: { mode: { case: 'useWorktree', value: { selector: { case: 'branch', value: 'fix' } } } } } }),
  'scratch, no role on purpose, and a mode': spec({ launch: { agentProvider: CLAUDE_CODE, scratch: true, roleId: '', withoutWorkspaceMemory: false, options: { permissionMode: 'plan' } } }),
  'a startup option': spec({ launch: { agentProvider: MUSE_CODE, workingDir: '/src/api', options: { model: 'muse', trust: 'yes' } } }),
  'a condition, a limit, and a notice': spec({ onlyIf: { shell: 'bash', command: 'git diff --quiet\n' }, runLimitMs: 300_000n, notifyWhenDone: true }),
  'an instruction with empty lines': spec({ instruction: '\n\nFind the cause.\n\n- a\n- b\n' }),
}

describe('specOf', () => {
  it.each(Object.entries(SPECS))('gives the same bytes without a change: %s', (_name, stored) => {
    const draft = edited(stored)
    expect(toBinary(AutomationSpecSchema, specOf(draft, shows()))).toEqual(toBinary(AutomationSpecSchema, stored))
    expect(isChanged(draft, shows())).toBe(false)
  })

  it('shares only the location between run types and requires the matching content', () => {
    const stored = spec({ launch: { workingDir: '/src/api', additionalDirs: ['/src/docs'], agentProvider: CODEX, roleId: 'r', permissionPreset: BYPASS } })
    const draft = edited(stored, now => ({ ...now, runType: 'terminal' }))
    expect(missingText(specOf(draft, shows()), undefined)).toBe('Write a terminal command.')
    draft.now.terminal = { shell: 'zsh', command: 'git status' }
    const terminal = specOf(draft, shows())
    expect(terminal.launch).toMatchObject({ workingDir: '/src/api', additionalDirs: [], agentProvider: 0, permissionPreset: UNSPECIFIED })
    expect(terminal.launch?.roleId).toBeUndefined()
    expect(terminal.instruction).toBe('')
    expect(terminal.terminal).toMatchObject(draft.now.terminal)
    expect(missingText(terminal, undefined)).toBeUndefined()
    const agent = specOf(edited(terminal, now => ({ ...now, runType: 'agent' })), shows())
    expect(agent.terminal).toBeUndefined()
    expect(agent.launch?.workingDir).toBe('/src/api')
    expect(missingText(agent, undefined)).toBe('Write an instruction.')
  })

  it('keeps a value that the form does not know', () => {
    const stored = spec()
    stored.$unknown = [{ no: 99, wireType: 0, data: new Uint8Array([1]) }]
    const saved = specOf(edited(stored, draft => ({ ...draft, name: 'Other' })), shows())
    expect(saved.name).toBe('Other')
    expect(saved.$unknown).toEqual(stored.$unknown)
  })

  it('does not take the spelling of the editor for a change of the instruction', () => {
    const stored = SPECS['an instruction with empty lines']!
    expect(specOf(edited(stored, withLaunch({ prompt: stored.instruction.trim() })), shows()).instruction).toBe(stored.instruction)
    expect(specOf(edited(stored, withLaunch({ prompt: 'Other' })), shows()).instruction).toBe('Other')
  })

  it('keeps the expression of a time when only another value of it changes', () => {
    const stored = SPECS['a time in another spelling']!
    const saved = specOf(edited(stored, draft => ({ ...draft, events: draft.events.map(event => ({ ...event, randomDelaySeconds: 900 })) as AutomationDraft['events'] })), shows())
    expect(saved.events[0]).toMatchObject({ eventId: 'e-time', kind: { value: { expression: ' FRI,Mon,wed  08:05 ', randomDelaySeconds: 900 } } })
  })

  it('keeps the ID of each stored event, and gives none to a new one', () => {
    const stored = SPECS['two checks with every value']!
    const saved = specOf(edited(stored, draft => ({ ...draft, events: [newTime(), { ...draft.events[1]!, title: ' Renamed ' }] })), shows())
    expect(saved.events.map(({ eventId, title }) => ({ eventId, title }))).toEqual([{ eventId: '', title: '' }, { eventId: 'e-2', title: 'Renamed' }])
  })

  it('stores no condition without a command, also not its shell', () => {
    const stored = SPECS['a condition, a limit, and a notice']!
    expect(specOf(edited(stored, draft => ({ ...draft, condition: { command: ' \n', shell: 'bash' } })), shows()).onlyIf).toBeUndefined()
    expect(specOf(edited(spec(), draft => ({ ...draft, condition: { command: 'true', shell: '' } })), shows()).onlyIf).toMatchObject({ command: 'true', shell: '' })
  })

  describe('of the launch', () => {
    const launchOf = (draft: DraftWithStart, shown: Partial<ShownLaunch> = {}) => specOf(draft, shows(shown)).launch!
    const fresh = (patch: Partial<AutomationDraft['launch']> = {}): DraftWithStart => {
      const start = newDraft({ workerId: 'w-1', workingDir: '/src/api' })
      return { base: undefined, start, now: withLaunch(patch)(start) }
    }

    it('leaves an untouched model, effort, and mode open, and states the program that the user sees', () => {
      expect(launchOf(fresh(), { provider: CODEX })).toMatchObject({ agentProvider: CODEX, options: {}, permissionPreset: UNSPECIFIED, workingDir: '/src/api' })
      expect(launchOf(fresh(), { provider: CODEX }).roleId).toBeUndefined()
      expect(launchOf(fresh(), { provider: CODEX }).withoutWorkspaceMemory).toBeUndefined()
    })

    it('sends the program that the form shows, also with a role', () => {
      expect(launchOf(fresh({ roleId: 'on-call', provider: CODEX }), { provider: CODEX })).toMatchObject({ roleId: 'on-call', agentProvider: CODEX })
      expect(launchOf(fresh({ roleId: 'on-call', provider: CLAUDE_CODE }), { provider: CLAUDE_CODE }).agentProvider).toBe(CLAUDE_CODE)
      expect(launchOf(fresh({ roleId: 'careful' }), { provider: CODEX }).agentProvider, 'the role has no program').toBe(CODEX)
    })

    it('stores Smart and Bypass as a preset, and each other mode as an option', () => {
      const options = (chosen: Record<string, string>) => launchOf(fresh({ options: chosen }), { options: chosen })
      expect(options({ model: 'opus', permissionMode: 'auto' })).toMatchObject({ options: { model: 'opus' }, permissionPreset: SMART })
      expect(options({ permissionMode: 'bypassPermissions' })).toMatchObject({ options: {}, permissionPreset: BYPASS })
      expect(options({ permissionMode: 'plan' })).toMatchObject({ options: { permissionMode: 'plan' }, permissionPreset: UNSPECIFIED })
    })

    it('keeps a stored preset that the program does not list, but never beside a mode', () => {
      const stored = spec({ launch: { agentProvider: CLAUDE_CODE, permissionPreset: SMART } })
      const change = (options: Record<string, string>) => launchOf(edited(stored, withLaunch({ options })), { options, presets: [] })
      expect(change({ model: 'opus' })).toMatchObject({ permissionPreset: SMART, options: { model: 'opus' } })
      expect(change({ permissionMode: 'plan' })).toMatchObject({ permissionPreset: UNSPECIFIED, options: { permissionMode: 'plan' } })
    })

    it('drops the Git mode for Scratch, and for another folder', () => {
      const stored = SPECS['a new worktree, a role, and options']!
      const scratch = launchOf(edited(stored, withLaunch({ scratch: true, workingDir: '', additionalDirs: [], git: undefined })))
      expect(scratch).toMatchObject({ scratch: true, workingDir: '', additionalDirs: [] })
      expect(scratch.gitSetup).toBeUndefined()
      expect(launchOf(edited(stored, withLaunch({ workingDir: '/tmp', git: { mode: GitMode.Current } }))).gitSetup).toBeUndefined()
    })

    it('stores a changed Git mode', () => {
      const git = { mode: GitMode.CreateBranch as const, createBranch: 'auto/x', createBranchError: null, createBranchBase: 'origin/main' }
      expect(launchOf(edited(spec(), withLaunch({ git }))).gitSetup?.mode).toMatchObject({ case: 'createBranch', value: { name: 'auto/x', baseBranch: 'origin/main' } })
    })

    it('removes a role that the user cleared', () => {
      const cleared = launchOf(edited(SPECS['a new worktree, a role, and options']!, withLaunch({ roleId: '' })))
      expect(cleared.roleId).toBeUndefined()
      expect(cleared.options).toEqual({ effort: 'high', model: 'gpt-6', sandbox: 'x' })
    })

    it('sends defaultOptions for a new Automation and strips them for an edited Automation', () => {
      const created = launchOf(fresh({ options: { effort: '' } }), { options: {}, defaultOptions: ['effort'] })
      expect(created.defaultOptions).toEqual(['effort'])
      const stored = spec({ launch: { agentProvider: CLAUDE_CODE, options: { model: 'opus' } } })
      const updated = launchOf(edited(stored, withLaunch({ options: { model: 'sonnet' } })), { options: { model: 'sonnet' }, defaultOptions: ['effort'] })
      expect(updated.defaultOptions).toEqual([])
    })
  })
})

describe('isChanged', () => {
  it('knows a value that the user typed back', () => {
    expect(isChanged(edited(spec(), draft => ({ ...draft, name: 'Watch ' })), shows()), 'a space at the end changes nothing').toBe(false)
    expect(isChanged(edited(spec(), draft => ({ ...draft, name: 'Other' })), shows())).toBe(true)
  })

  it('counts another machine', () => {
    const start = newDraft({ workerId: 'w-1', workingDir: '' })
    expect(isChanged({ base: undefined, start, now: start }, shows())).toBe(false)
    expect(isChanged({ base: undefined, start, now: withLaunch({ workerId: 'w-2' })(start) }, shows())).toBe(true)
  })
})

describe('the controls of a time', () => {
  it.each([
    ['daily 02:30', 'daily'],
    ['weekdays 09:00', 'weekdays'],
    ['mon,tue,wed,thu,fri 09:00', 'weekdays'],
    ['mon,tue,wed,thu,sat 09:00', 'several'],
    ['sun 09:00', 'sun'],
    ['0 9 * * mon-fri', 'cron'],
    ['every full moon', 'cron'],
  ])('read %j as the choice %s', (expression, days) => {
    expect(readControls(expression).days).toBe(days)
  })

  it('build the expression, and nothing while a value is missing', () => {
    const controls = readControls('mon,thu 14:00')
    expect(expressionOf(controls)).toBe('mon,thu 14:00')
    expect(expressionOf({ ...controls, days: 'daily' })).toBe('daily 14:00')
    expect(expressionOf({ ...controls, days: 'fri' })).toBe('fri 14:00')
    expect(expressionOf({ ...controls, weekdays: [] })).toBe('')
    expect(expressionOf({ ...controls, time: '9' })).toBe('')
    expect(expressionOf({ ...controls, days: 'cron', cron: '0 9 * *' })).toBe('')
  })
})

describe('the branch prefix', () => {
  it('follows the name', () => {
    expect(suggestedPrefix('Watch payments-api!')).toBe('automation/watch-payments-api')
    expect(suggestedPrefix('')).toBe('automation/run')
    expect(suggestedPrefix('디스크')).toBe('automation/run')
    expect(exampleBranch('automation/watch', new Date(2026, 11, 8, 9, 2))).toBe('automation/watch-20261208-0902-4f2a')
  })

  it('says why it gives no branch name', () => {
    expect(prefixFault('automation/watch')).toBeUndefined()
    // The addition of a run completes a name that is not valid alone.
    expect(prefixFault('automation/')).toBeUndefined()
    expect(prefixFault('automation/watch..ci')).toBe('This gives no valid branch name: it must not contain “..”.')
    expect(prefixFault('')).toBe('This gives no valid branch name: it must not be empty.')
    expect(prefixFault('-x')).toBe('This gives no valid branch name: it must not start with /, ., or -.')
    expect(prefixFault('a b')).toBe('This gives no valid branch name: it contains invalid characters.')
    expect(prefixFault('x'.repeat(200))).toBeUndefined()
    expect(prefixFault('x'.repeat(201))).toBe('The branch prefix has 201 bytes. Use at most 200.')
  })
})

describe('the words', () => {
  it('say how often a check looks', () => {
    expect([60, 300, 3600, 5400, 9000].map(everyText)).toEqual(['every minute', 'every 5 minutes', 'every hour', 'every 1 hour 30 minutes', 'every 2 hours 30 minutes'])
  })

  it('say when a run starts', () => {
    expect([0, 300, 900, 1800, 3600, 420, 60, 90].map(startText)).toEqual([
      'Exactly on Time',
      'Up to 5 Minutes Later',
      'Up to 15 Minutes Later',
      'Up to 30 Minutes Later',
      'Up to 1 Hour Later',
      'Up to 7 Minutes Later',
      'Up to 1 Minute Later',
      'Up to 1 Minute 30 Seconds Later',
    ])
  })

  it('make a sentence of a fault of the Worker', () => {
    expect(faultSentence('no month of this schedule has this day of the month')).toBe('No month of this schedule has this day of the month.')
    expect(faultSentence('"99" is not a value for the hour: use 0 to 23')).toBe('"99" is not a value for the hour: use 0 to 23.')
    expect(faultSentence('The folder /src/x does not exist.')).toBe('The folder /src/x does not exist.')
  })

  it('say what the runs do', () => {
    expect(runOptionsText({ runLimitMs: 7_200_000, notifyWhenDone: false })).toBe('Stops after 2 hours · quiet at the end')
    expect(runOptionsText({ runLimitMs: 1_800_000, notifyWhenDone: true })).toBe('Stops after 30 minutes · tells you at the end')
    expect(runOptionsText({ runLimitMs: 9_000_000, notifyWhenDone: false }), 'a value of a file').toBe('Stops after 2 hours 30 minutes · quiet at the end')
  })

  it('warn about a shell that hides an error', () => {
    expect(shellNote('check', '/bin/tcsh')).toBe('In tcsh, a program that does not exist looks like a problem. Test the check first.')
    expect(shellNote('check', '/usr/bin/elvish')).toMatch(/^In elvish,/)
    expect(shellNote('condition', '/opt/nu')).toBe('In nu, a command with an error looks like “no run”. Test the condition first.')
    expect(shellNote('condition', '/usr/bin/elvish')).toBeUndefined()
    expect(shellNote('check', '/bin/zsh')).toBeUndefined()
    expect(shellNote('check', '')).toBeUndefined()
  })

  it('give a time its schedule as the title', () => {
    const [event] = draftOf(spec(), 'w-1').events
    expect(eventTitle(event!)).toBe('Weekdays at 09:00')
    expect(eventTitle({ ...event!, title: 'Morning' })).toBe('Morning')
    expect(eventTitle(newCheck())).toBe('')
  })
})

describe('limitFaults', () => {
  const faults = (init: SpecInit) => limitFaults(spec(init))

  it('accepts each value at its limit', () => {
    expect(faults({ name: 'n'.repeat(128), instruction: 'i'.repeat(65_536), events: [check({ command: 'c'.repeat(16_384) }, 't'.repeat(200))], onlyIf: { command: 'c'.repeat(16_384) } })).toEqual([])
  })

  it('gives the field and the words of the Worker for a longer one', () => {
    expect(faults({ name: 'é'.repeat(65), instruction: 'i'.repeat(65_537), events: [time(), check({ command: 'c'.repeat(16_385) }, 't'.repeat(201))], onlyIf: { command: 'c'.repeat(16_385) } })).toEqual([
      { field: 'name', text: 'The name has 130 bytes. Use at most 128.' },
      { field: 'events[1].check', text: 'The command has 16385 bytes. Use at most 16384.' },
      { field: 'events[1].title', text: 'The title has 201 characters. Use at most 200.' },
      { field: 'only_if', text: 'The command has 16385 bytes. Use at most 16384.' },
      { field: 'instruction', text: 'The instruction has 65537 bytes. Use at most 65536.' },
    ])
  })

  it('refuses two events of one kind with one title', () => {
    const twice = [check(), { ...check(), eventId: 'e-2' }]
    expect(faults({ events: twice })).toEqual([{ field: 'events[1].title', text: 'Two checks have the title “The disk is full”. Give each one its own title.' }])
    expect(faults({ events: [time(), { ...time({ timeZone: 'UTC' }), eventId: 'e-2' }] })).toEqual([{ field: 'events[1].title', text: 'Two times have the title “Weekdays at 09:00”. Give each one its own title.' }])
    expect(faults({ events: [time(), check({}, 'Weekdays at 09:00')] }), 'another kind').toEqual([])
    expect(faults({ events: [check({}, ''), check({}, '')] }), 'a missing title has another text').toEqual([])
  })
})

describe('missingText', () => {
  const missing = (init: SpecInit, launch?: string) => missingText(spec(init), launch)

  it.each([
    ['Add an event first.', { events: [], name: '', instruction: '' }],
    ['Give the Automation a name.', { name: '' }],
    ['Give the check a title.', { events: [check({}, '')] }],
    ['Write the command of the check.', { events: [check({ command: ' \n' })] }],
    ['Give the time a day and an hour that exist.', { events: [time({ expression: '' })] }],
    ['Write an instruction.', { instruction: ' \n' }],
  ])('says %j', (text, init) => {
    expect(missing(init as SpecInit)).toBe(text)
  })

  it('says what the launcher misses before the instruction', () => {
    expect(missing({ instruction: '' }, 'Choose a folder.')).toBe('Choose a folder.')
    expect(missing({})).toBeUndefined()
  })

  it('leaves a complete schedule that is wrong to the machine', () => {
    expect(missing({ events: [time({ expression: '0 0 30 2 *' })] })).toBeUndefined()
  })
})

describe('missingInLaunch', () => {
  const base = newDraft({ workerId: 'w-1', workingDir: '/src/api' }).launch

  it('gives the first missing choice, and nothing for a complete launch', () => {
    expect(missingInLaunch({ ...base, workerId: '' }, { isComplete: false, isFolderKnown: true })).toBe('Choose a machine.')
    expect(missingInLaunch({ ...base, workingDir: '' }, { isComplete: false, isFolderKnown: true })).toBe('Choose a folder.')
    expect(missingInLaunch({ ...base, git: { mode: GitMode.SwitchBranch, checkoutBranch: '', checkoutBranchError: null } }, { isComplete: false, isFolderKnown: true })).toBe('Choose a branch.')
    expect(missingInLaunch({ ...base, git: { mode: GitMode.UseWorktree, useWorktreePath: '' } }, { isComplete: false, isFolderKnown: true })).toBe('Choose a worktree.')
    expect(missingInLaunch({ ...base, git: { mode: GitMode.CreateWorktree, worktreeBranch: 'a..b', worktreeBranchError: 'x', worktreeBaseBranch: '' } }, { isComplete: false, isFolderKnown: true })).toBe('Correct the branch prefix.')
    expect(missingInLaunch({ ...base, scratch: true, workingDir: '' }, { isComplete: false, isFolderKnown: true })).toBe('Check how each run starts.')
    expect(missingInLaunch({ ...base, workingDir: '' }, { isComplete: true, isFolderKnown: true })).toBeUndefined()
  })

  it('waits until the machine said what the folder is', () => {
    expect(missingInLaunch(base, { isComplete: true, isFolderKnown: false })).toBe('The machine still reads the folder.')
    expect(missingInLaunch({ ...base, scratch: true, workingDir: '' }, { isComplete: true, isFolderKnown: false })).toBeUndefined()
  })
})

describe('changesText', () => {
  it('says what somebody else changed', () => {
    const before = spec({ events: [check()] })
    expect(changesText(before, before)).toBe('')
    expect(changesText(spec({ events: [check({ intervalSeconds: 60 })] }), before)).toBe('every minute in place of every 5 minutes')
    expect(changesText(spec({ events: [check({ intervalSeconds: 60 })], launch: { ...before.launch!, permissionPreset: BYPASS } }), before)).toBe('every minute in place of every 5 minutes, and the mode Bypass')
  })

  it.each([
    [{ name: 'Other' }, 'the name “Other”'],
    [{ events: [check({ command: 'x' })] }, 'another command of a check'],
    [{ events: [check({}, 'Other')] }, '“Other” in place of “The disk is full”'],
    [{ events: [] }, 'no event “The disk is full”'],
    [{ events: [check(), time()] }, 'one more event “Weekdays at 09:00”'],
    [{ launch: { workingDir: '/src/api', agentProvider: CODEX } }, 'the agent Codex'],
    [{ launch: { workingDir: '/src/api', agentProvider: CLAUDE_CODE, options: { model: 'opus', permissionMode: 'plan', x: 'y' } } }, 'the model opus, the mode plan, and other options of the agent'],
    [{ launch: { agentProvider: CLAUDE_CODE, scratch: true } }, 'Scratch'],
    [{ launch: { workingDir: '/other', agentProvider: CLAUDE_CODE, roleId: 'r' } }, 'another role, and the folder /other'],
    [{ launch: { workingDir: '/src/api', agentProvider: CLAUDE_CODE, gitSetup: { mode: { case: 'checkoutBranch', value: 'x' } } } }, 'another Git mode or branch'],
    [{ instruction: 'Other', onlyIf: { command: 'true' }, runLimitMs: 300_000n, notifyWhenDone: true }, 'another instruction, a condition, a time limit of 5 minutes, and a notice at the end'],
  ] as [SpecInit, string][])('knows the change %#', (change, text) => {
    expect(changesText(spec({ events: [check()], ...change }), spec({ events: [check()] }))).toBe(text)
  })

  it('knows a mode that went away or that another one replaced', () => {
    const launch = (permission: SpecInit['launch']) => spec({ launch: { workingDir: '/src/api', agentProvider: CLAUDE_CODE, ...permission } })
    const bypass = launch({ permissionPreset: BYPASS })
    expect(changesText(launch({}), bypass)).toBe('no mode')
    expect(changesText(launch({ options: { permissionMode: 'plan' } }), bypass)).toBe('the mode plan')
    expect(changesText(bypass, launch({ options: { permissionMode: 'plan' } }))).toBe('the mode Bypass')
  })

  it('never says that nothing changed when it has no words for a change', () => {
    const [first, second] = [check({}, 'A'), check({}, 'B')]
    const before = spec({ events: [{ ...first, eventId: '1' }, { ...second, eventId: '2' }] })
    expect(changesText(spec({ events: [{ ...second, eventId: '2' }, { ...first, eventId: '1' }] }), before)).toBe('other values')
  })

  it('knows a time with other options, and a condition that went away', () => {
    expect(changesText(spec({ events: [time({ randomDelaySeconds: 300 })] }), spec({ onlyIf: { command: 'true' } }))).toBe('other options for “Weekdays at 09:00”, and no condition')
  })
})
