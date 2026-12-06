import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  SetupDirectory,
  SetupOptionSchema,
  SetupOutcome,
  SetupResourceSchema,
  SetupShell,
  SetupShellInstallationSchema,
  SetupState,
  SetupTool,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import {
  formatBatchHeading,
  formatProfileConfirmation,
  hasRecommendedSetup,
  outcomeMeta,
  stateMeta,
  summarizeCommands,
  summarizeCompletions,
  summarizeSkills,
} from './setupPresentation'
import { skillTargetMeta } from './sharedChoices'

function commandResource(dir: SetupDirectory, name: string, state: SetupState) {
  return create(SetupResourceSchema, {
    id: `cmd:${dir}:${name}`,
    name,
    state,
    key: {
      option: { case: 'cliDirectory', value: dir },
    },
  })
}

function skillResource(name: string, target: string, state: SetupState) {
  return create(SetupResourceSchema, {
    id: `skill:${target}:${name}`,
    name,
    state,
    key: {
      option: { case: 'skillName', value: name },
    },
    qualifiers: [
      {
        option: { case: 'skillTarget', value: target },
      },
    ],
  })
}

describe('summarizeCommands', () => {
  it('returns Installed when USER commands are current and SYSTEM commands are absent', () => {
    const resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.CURRENT),
      commandResource(SetupDirectory.USER, 'lmx', SetupState.CURRENT),
      commandResource(SetupDirectory.SYSTEM, 'leapmux', SetupState.ABSENT),
      commandResource(SetupDirectory.SYSTEM, 'lmx', SetupState.ABSENT),
    ]
    expect(summarizeCommands(resources)).toEqual({ label: 'Installed', variant: 'success' })
  })

  it('returns Not installed for empty resources', () => {
    expect(summarizeCommands([])).toEqual({ label: 'Not installed' })
  })

  it('elevates SHADOWED, OUTDATED, and OWNED_BROKEN states', () => {
    expect(summarizeCommands([
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.SHADOWED),
    ])).toEqual({
      label: 'Shadowed on PATH',
      variant: 'warning',
    })
    expect(summarizeCommands([
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.OUTDATED),
    ])).toEqual({
      label: 'Update available',
      variant: 'warning',
    })
    expect(summarizeCommands([
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.OWNED_BROKEN),
    ])).toEqual({
      label: 'Needs repair',
      variant: 'danger',
    })
  })
})

describe('summarizeCompletions', () => {
  it('returns Off when no shells or resources exist', () => {
    expect(summarizeCompletions([], [])).toEqual({ label: 'Off' })
  })

  it('distinguishes verified, unverified, unresolved profile, broken, and modified states', () => {
    const zsh = create(SetupShellInstallationSchema, {
      shell: SetupShell.ZSH,
      profileId: 'zsh-main',
      profileResolved: true,
    })
    const bash = create(SetupShellInstallationSchema, {
      shell: SetupShell.BASH,
      profileId: 'bash-main',
      profileResolved: true,
    })
    const unresolvedPs = create(SetupShellInstallationSchema, {
      shell: SetupShell.POWERSHELL,
      profileId: 'pwsh-main',
      profileResolved: false,
    })
    // Real backend completion scripts and startup files stay UNVERIFIED even
    // after the Verify resource (id === profileId) transitions to VERIFIED.
    const installedScript = create(SetupResourceSchema, {
      id: 'comp:zsh',
      state: SetupState.UNVERIFIED,
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
    })
    const startupFile = create(SetupResourceSchema, {
      id: 'startup:zsh',
      name: 'Startup file',
      state: SetupState.UNVERIFIED,
      key: {
        option: { case: 'startupProfileId', value: 'zsh-main' },
      },
    })
    const absentBashScript = create(SetupResourceSchema, {
      id: 'comp:bash',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'completion', value: SetupShell.BASH },
      },
    })
    const unverifiedBashVerify = create(SetupResourceSchema, { id: 'bash-main', state: SetupState.UNVERIFIED })
    const verifiedRes = create(SetupResourceSchema, { id: 'zsh-main', state: SetupState.VERIFIED })
    const unverifiedRes = create(SetupResourceSchema, { id: 'zsh-main', state: SetupState.UNVERIFIED })
    const brokenRes = create(SetupResourceSchema, { id: 'comp:zsh', state: SetupState.OWNED_BROKEN })
    const modifiedRes = create(SetupResourceSchema, { id: 'comp:zsh', state: SetupState.MODIFIED })

    expect(summarizeCompletions(
      [
        installedScript,
        startupFile,
        verifiedRes,
        absentBashScript,
        unverifiedBashVerify,
      ],
      [zsh, bash],
    )).toEqual({ label: 'zsh', variant: 'success' })
    expect(summarizeCompletions(
      [
        installedScript,
        startupFile,
        unverifiedRes,
        absentBashScript,
        unverifiedBashVerify,
      ],
      [zsh, bash],
    )).toEqual({ label: 'Unverified', variant: 'warning' })
    expect(summarizeCompletions([installedScript], [unresolvedPs])).toEqual({ label: 'Needs profile', variant: 'warning' })
    expect(summarizeCompletions([brokenRes], [zsh])).toEqual({ label: 'Needs repair', variant: 'danger' })
    expect(summarizeCompletions([modifiedRes], [zsh])).toEqual({ label: 'Local edit', variant: 'warning' })

    // If one installed shell is verified while a second installed shell has no
    // Verify resource and an UNVERIFIED script, summarizeCompletions stays Unverified.
    const unverifiedElvishScript = create(SetupResourceSchema, {
      id: 'comp:elvish',
      state: SetupState.UNVERIFIED,
      key: {
        option: { case: 'completion', value: SetupShell.ELVISH },
      },
    })
    expect(summarizeCompletions([installedScript, verifiedRes, unverifiedElvishScript], [zsh])).toEqual({ label: 'Unverified', variant: 'warning' })
  })
})

describe('summarizeSkills', () => {
  it('counts only selected/active targets so absent copies in unselected targets do not inflate totals', () => {
    const skillNames = [
      's1',
      's2',
      's3',
      's4',
      's5',
      's6',
      's7',
    ]
    const unselected = [
      'claude',
      'codex',
      'cursor',
      'gemini',
      'antigravity',
    ]
    const resources = [
      ...skillNames.map(name => skillResource(name, 'agents', SetupState.CURRENT)),
      ...unselected.flatMap(target => skillNames.map(name => skillResource(name, target, SetupState.ABSENT))),
    ]
    const options = [
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        savedChoice: true,
      }),
      ...skillNames.map(name => create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value: name },
        },
        applicable: true,
        savedChoice: true,
      })),
    ]
    expect(summarizeSkills(resources, options)).toEqual({ label: '7 of 7 installed', variant: 'success' })
  })

  it('handles zero installed, partial outdated, modified, and missing or unavailable copies on another active target', () => {
    expect(summarizeSkills([
      skillResource('leapmux', 'agents', SetupState.ABSENT),
    ], [])).toEqual({ label: 'Not installed' })
    expect(summarizeSkills([
      skillResource('leapmux', 'agents', SetupState.CURRENT),
      skillResource('leapmux-review', 'agents', SetupState.OUTDATED),
    ], [])).toEqual({ label: 'Update available', variant: 'warning' })
    expect(summarizeSkills([
      skillResource('leapmux', 'agents', SetupState.MODIFIED),
    ], [])).toEqual({ label: 'Local edit', variant: 'warning' })

    const twoTargets = [
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'agents' },
        },
        applicable: true,
        savedChoice: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillTarget', value: 'claude' },
        },
        applicable: true,
        savedChoice: true,
      }),
      create(SetupOptionSchema, {
        key: {
          option: { case: 'skillName', value: 'leapmux' },
        },
        applicable: true,
        savedChoice: true,
      }),
    ]
    expect(summarizeSkills([
      skillResource('leapmux', 'agents', SetupState.CURRENT),
      skillResource('leapmux', 'claude', SetupState.ABSENT),
    ], twoTargets)).not.toEqual({ label: '1 of 1 installed', variant: 'success' })
    expect(summarizeSkills([
      skillResource('leapmux', 'agents', SetupState.CURRENT),
      skillResource('leapmux', 'claude', SetupState.UNAVAILABLE),
    ], twoTargets)).toEqual({ label: 'Unavailable', variant: 'danger' })
  })
})

describe('stateMeta', () => {
  it('provides a non-empty label for every SetupState value', () => {
    const values = Object.values(SetupState).filter((v): v is SetupState => typeof v === 'number')
    for (const value of values) {
      const meta = stateMeta(value)
      expect(meta.label.length).toBeGreaterThan(0)
    }
    expect(stateMeta(SetupState.CURRENT).variant).toBe('success')
    expect(stateMeta(SetupState.OWNED_BROKEN).variant).toBe('danger')
    expect(stateMeta(SetupState.OUTDATED).variant).toBe('warning')
  })
})

describe('outcomeMeta', () => {
  it('provides a non-empty label for every SetupOutcome value', () => {
    const values = Object.values(SetupOutcome).filter((v): v is SetupOutcome => typeof v === 'number')
    for (const value of values) {
      const meta = outcomeMeta(value)
      expect(meta.label.length).toBeGreaterThan(0)
    }
    expect(outcomeMeta(SetupOutcome.APPLIED)).toEqual({ label: 'Applied', variant: 'success' })
    expect(outcomeMeta(SetupOutcome.FAILED)).toEqual({ label: 'Failed', variant: 'danger' })
    expect(outcomeMeta(SetupOutcome.NEEDS_REVIEW)).toEqual({ label: 'Needs review', variant: 'warning' })
  })
})

describe('skillTargetMeta', () => {
  it('maps all six known targets and falls back cleanly for unknown or empty values', () => {
    expect(skillTargetMeta('agents')).toEqual({ label: 'Shared agents' })
    expect(skillTargetMeta('claude')).toEqual({ label: 'Claude Code' })
    expect(skillTargetMeta('codex')).toEqual({ label: 'Codex' })
    expect(skillTargetMeta('cursor')).toEqual({ label: 'Cursor' })
    expect(skillTargetMeta('gemini')).toEqual({ label: 'Gemini' })
    expect(skillTargetMeta('antigravity')).toEqual({ label: 'Antigravity' })
    expect(skillTargetMeta('custom-agent')).toEqual({ label: 'Custom agent' })
    expect(skillTargetMeta('')).toEqual({ label: 'Unknown directory' })
    expect(skillTargetMeta('constructor')).toEqual({ label: 'Constructor' })
    expect(skillTargetMeta('toString')).toEqual({ label: 'ToString' })
  })
})

describe('formatProfileConfirmation', () => {
  it('quotes profile IDs for POSIX, PowerShell, and Nushell', () => {
    const zsh = create(SetupShellInstallationSchema, { shell: SetupShell.ZSH, profileId: 'a\'b' })
    expect(formatProfileConfirmation(zsh)).toBe(`leapmux setup resolve-profile --shell zsh --profile-id 'a'\\''b' --profile-path PATH_TO_PROFILE`)

    const pwsh = create(SetupShellInstallationSchema, { shell: SetupShell.POWERSHELL, profileId: 'user\'s profile' })
    expect(formatProfileConfirmation(pwsh)).toBe(`leapmux setup resolve-profile --shell powershell --profile-id 'user''s profile' --profile-path $PROFILE.CurrentUserAllHosts`)

    const nu = create(SetupShellInstallationSchema, { shell: SetupShell.NUSHELL, profileId: 'c:\\nu"cfg' })
    expect(formatProfileConfirmation(nu)).toBe(`leapmux setup resolve-profile --shell nushell --profile-id "c:\\\\nu\\"cfg" --profile-path $nu.config-path`)
  })
})

describe('hasRecommendedSetup', () => {
  it('returns none when empty or all resources are current', () => {
    expect(hasRecommendedSetup([]).ready).toBe(false)
    const host = setupHost('clean')
    host.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.CURRENT),
    ]
    expect(hasRecommendedSetup([host])).toMatchObject({ ready: false, kind: 'none' })
  })

  it('returns install for absent default tools and update for outdated or broken tools', () => {
    const cliUserOption = create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      applicable: true,
      selectedByDefault: true,
    })
    const fresh = setupHost('fresh')
    fresh.options.push(cliUserOption)
    fresh.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.ABSENT),
    ]
    const install = hasRecommendedSetup([fresh])
    expect(install.ready).toBe(true)
    expect(install.kind).toBe('install')
    expect(install.task[`tool:${SetupTool.SKILLS}`]).toBe(false)

    const outdated = setupHost('outdated')
    outdated.options.push(cliUserOption)
    outdated.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.OUTDATED),
    ]
    const update = hasRecommendedSetup([outdated])
    expect(update.ready).toBe(true)
    expect(update.kind).toBe('update')
    expect(update.task).toEqual({
      [`tool:${SetupTool.COMMANDS}`]: true,
      [`tool:${SetupTool.COMPLETION}`]: false,
      [`tool:${SetupTool.SKILLS}`]: false,
      [`cliDirectory:${SetupDirectory.USER}`]: true,
    })
  })

  it('excludes unrequested tools from install summary/task, honors savedChoice opt-outs, and targets non-default updates', () => {
    const cliUser = create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      applicable: true,
      selectedByDefault: true,
    })
    const cliSystem = create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
      },
      applicable: true,
      selectedByDefault: false,
    })

    // Only COMMANDS absent -> should not announce or include Shell completion.
    const cliOnly = setupHost('cli-only')
    cliOnly.options.push(cliUser)
    cliOnly.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.ABSENT),
    ]
    const cliInstall = hasRecommendedSetup([cliOnly])
    expect(cliInstall.kind).toBe('install')
    expect(cliInstall.summary).not.toContain('shell completion')
    expect(cliInstall.task[`tool:${SetupTool.COMPLETION}`]).toBe(false)

    // Saved opt-out on cliDirectory:USER -> should not report ready.
    const optedOut = setupHost('opted-out')
    optedOut.options.push(create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      applicable: true,
      selectedByDefault: true,
      savedChoice: false,
    }))
    optedOut.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.ABSENT),
    ]
    expect(hasRecommendedSetup([optedOut]).ready).toBe(false)

    // Saved opt-out on tool:COMMANDS -> should not report ready.
    const optedOutTool = setupHost('opted-out-tool')
    optedOutTool.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.COMMANDS)!.savedChoice = false
    optedOutTool.options.push(cliUser)
    optedOutTool.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.ABSENT),
    ]
    expect(hasRecommendedSetup([optedOutTool]).ready).toBe(false)

    // Outdated SYSTEM CLI directory -> task enables cliDirectory:SYSTEM explicitly.
    const sysOutdated = setupHost('sys-outdated')
    sysOutdated.options.push(cliUser, cliSystem)
    sysOutdated.resources = [
      commandResource(SetupDirectory.USER, 'leapmux', SetupState.ABSENT),
      commandResource(SetupDirectory.SYSTEM, 'leapmux', SetupState.OUTDATED),
    ]
    const sysUpdate = hasRecommendedSetup([sysOutdated])
    expect(sysUpdate.ready).toBe(true)
    expect(sysUpdate.task[`cliDirectory:${SetupDirectory.SYSTEM}`]).toBe(true)
  })
})

describe('formatBatchHeading', () => {
  it('falls back to a short batch label when timestamp is zero or negative', () => {
    expect(formatBatchHeading(0, '550e8400-e29b-41d4-a716-446655440000')).toBe('Saved batch (550e8400)')
    expect(formatBatchHeading(-1, 'abcdef123456')).toBe('Saved batch (abcdef12)')
  })

  it('formats same-day, yesterday, and older timestamps against injected now', () => {
    const now = new Date(2026, 11, 6, 19, 45, 0).getTime()
    const sameDay = new Date(2026, 11, 6, 19, 42, 0).getTime()
    const yesterday = new Date(2026, 11, 5, 10, 15, 0).getTime()
    const older = new Date(2026, 10, 20, 8, 0, 0).getTime()

    expect(formatBatchHeading(sameDay, 'batch-1', now)).toMatch(/^Today, /)
    expect(formatBatchHeading(yesterday, 'batch-2', now)).toMatch(/^Yesterday, /)
    expect(formatBatchHeading(older, 'batch-3', now)).toContain('2026')
  })
})
