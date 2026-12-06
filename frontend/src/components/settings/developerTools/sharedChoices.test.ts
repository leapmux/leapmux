import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  SetupDirectory,
  SetupOptionSchema,
  SetupResourceSchema,
  SetupShell,
  SetupShellInstallationSchema,
  SetupState,
  SetupTool,
} from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'
import {
  applyDirectOverride,
  applyDirectOverrides,
  directBaseline,
  effectiveChoice,
  EMPTY_DIRECT_OVERRIDES,
  fieldsFor,
  initialTask,
  pendingChangeCount,
  projectChoices,
  projectDirectEdit,
  pruneDirectOverrides,
  selectedDirectResourceRevisions,
  setOverride,
  sharedFields,
} from './sharedChoices'

function richHost(name: string) {
  const host = setupHost(name)
  host.installedShells = [
    create(SetupShellInstallationSchema, {
      shell: SetupShell.ZSH,
      executable: '/bin/zsh',
      isDefault: true,
      profileResolved: true,
      profileId: `${name}-zsh`,
      profileScope: 'Interactive',
      edition: 'zsh',
    }),
    create(SetupShellInstallationSchema, {
      shell: SetupShell.BASH,
      executable: '/bin/bash',
      isDefault: false,
      profileResolved: true,
      profileId: `${name}-bash`,
      profileScope: 'Interactive',
      edition: 'Bash',
    }),
  ]
  host.options = [
    create(SetupOptionSchema, {
      key: {
        option: { case: 'tool', value: SetupTool.COMMANDS },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
      },
      applicable: true,
      selectedByDefault: false,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'tool', value: SetupTool.COMPLETION },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'startupProfileId', value: `${name}-zsh` },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'completion', value: SetupShell.BASH },
      },
      applicable: true,
      selectedByDefault: false,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'startupProfileId', value: `${name}-bash` },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'tool', value: SetupTool.SKILLS },
      },
      applicable: true,
      selectedByDefault: false,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'skillTarget', value: 'agents' },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'skillTarget', value: 'claude' },
      },
      applicable: true,
      selectedByDefault: false,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'skillName', value: 'leapmux' },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      applicable: true,
      selectedByDefault: true,
    }),
    create(SetupOptionSchema, {
      key: {
        option: { case: 'startupUpdates', value: {} },
      },
      applicable: true,
      selectedByDefault: false,
    }),
  ]
  host.resources = [
    create(SetupResourceSchema, {
      id: 'cmd-user-leapmux',
      name: 'leapmux',
      revision: 'rev-cmd-user',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      qualifiers: [
        {
          option: { case: 'tool', value: SetupTool.COMMANDS },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: 'cmd-user-lmx',
      name: 'lmx',
      revision: 'rev-cmd-lmx',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.USER },
      },
      qualifiers: [
        {
          option: { case: 'tool', value: SetupTool.COMMANDS },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: 'cmd-sys-leapmux',
      name: 'leapmux',
      revision: 'rev-cmd-sys',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'cliDirectory', value: SetupDirectory.SYSTEM },
      },
      qualifiers: [
        {
          option: { case: 'tool', value: SetupTool.COMMANDS },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: 'comp-zsh',
      name: 'zsh completion',
      revision: 'rev-comp-zsh',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'completion', value: SetupShell.ZSH },
      },
      qualifiers: [
        {
          option: { case: 'tool', value: SetupTool.COMPLETION },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: `${name}-zsh`,
      name: 'zsh profile',
      revision: 'rev-prof-zsh',
      state: SetupState.UNVERIFIED,
      key: {
        option: { case: 'startupProfileId', value: `${name}-zsh` },
      },
      qualifiers: [
        {
          option: { case: 'completion', value: SetupShell.ZSH },
        },
        {
          option: { case: 'tool', value: SetupTool.COMPLETION },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: 'comp-bash',
      name: 'bash completion',
      revision: 'rev-comp-bash',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'completion', value: SetupShell.BASH },
      },
      qualifiers: [
        {
          option: { case: 'tool', value: SetupTool.COMPLETION },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: `${name}-bash`,
      name: 'bash profile',
      revision: 'rev-prof-bash',
      state: SetupState.UNVERIFIED,
      key: {
        option: { case: 'startupProfileId', value: `${name}-bash` },
      },
      qualifiers: [
        {
          option: { case: 'completion', value: SetupShell.BASH },
        },
        {
          option: { case: 'tool', value: SetupTool.COMPLETION },
        },
      ],
    }),
    create(SetupResourceSchema, {
      id: 'skill-agents-review',
      name: 'leapmux-review',
      revision: 'rev-skill-review',
      state: SetupState.ABSENT,
      key: {
        option: { case: 'skillName', value: 'leapmux-review' },
      },
      qualifiers: [
        {
          option: { case: 'skillTarget', value: 'agents' },
        },
        {
          option: { case: 'tool', value: SetupTool.SKILLS },
        },
      ],
    }),
  ]
  return host
}

describe('sharedFields', () => {
  it('groups different paths by shell edition and scope, keeps declined profiles, and excludes missing shells', () => {
    const hosts = [
      setupHost('mac'),
      setupHost('linux', true, true),
      setupHost('windows', false),
    ]
    const field = [
      ...sharedFields(hosts, {}).values(),
    ].find(r => r.field.shell === SetupShell.NUSHELL)!
    expect(field.machines.size).toBe(2)
    expect(field.eligible.map(f => effectiveChoice(f, {}))).toEqual([true, false])
    expect(hosts.map(h => projectChoices(h, {}).changes)).toEqual([[], [], []])
    const checked = setOverride({}, field.field.id, true, field.eligible)
    expect(projectChoices(hosts[1]!, checked).changes[0]?.key?.option).toEqual({ case: 'startupProfileId', value: 'linux-profile' })
    expect(projectChoices(hosts[2]!, checked).changes).toEqual([])
    expect(setOverride(checked, field.field.id, undefined, field.eligible)).toEqual({})
    expect(setOverride(checked, field.field.id, true, [field.eligible[0]!])).toEqual({})
  })
  it('excludes a protected startup entry while retaining its completion scripts', () => {
    const host = setupHost('build')
    const [resource] = host.resources
    resource!.state = SetupState.NEEDS_REVIEW
    resource!.reason = 'Multiple directory entries refer to this file.'
    const profile = [
      ...sharedFields([host], {}).values(),
    ].find(row => row.field.shell === SetupShell.NUSHELL)!
    expect(profile.machines.size).toBe(0)
    expect([...profile.reasons]).toEqual(['developer@build · Multiple directory entries refer to this file.'])
    const intent = projectChoices(host, { [profile.field.id]: false })
    expect(intent.tools).toContain(SetupTool.COMPLETION)
    expect(intent.changes).toEqual([])
  })
  it('changes the Worker startup policy without enrolling first-time skill installation', () => {
    const host = setupHost('worker')
    const row = sharedFields([host], {}).get('startupUpdates:')!
    expect(row.machines.size).toBe(1)
    const intent = projectChoices(host, setOverride({}, row.field.id, true, row.eligible))
    expect(intent.tools).not.toContain(SetupTool.SKILLS)
    expect(intent.changes.map(c => [c.key?.option.case, c.selected])).toEqual([
      ['startupUpdates', true],
    ])
  })
  it('keeps an initially unchecked Skills task off on a newly selected machine with saved skills', () => {
    const first = setupHost('one')
    const saved = setupHost('two')
    saved.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
    const general = initialTask([first])
    expect(projectChoices(saved, general).tools).not.toContain(SetupTool.SKILLS)
    expect(projectChoices(saved, initialTask([saved])).tools).toContain(SetupTool.SKILLS)
    const explicit = initialTask([saved], SetupTool.SKILLS)
    const id = `tool:${SetupTool.SKILLS}`
    const row = sharedFields([saved], explicit).get(id)!
    const off = setOverride({}, id, false, row.eligible, explicit)
    const restored = setOverride(off, id, true, row.eligible, explicit)
    expect(restored).toEqual({})
    expect(projectChoices(first, {
      ...explicit,
      ...restored,
    }).tools).toEqual([SetupTool.SKILLS])
  })
  it('keeps the explicit skills task when a destination joins and leaves an unrequested skill group off', () => {
    const host = setupHost('new')
    expect(projectChoices(host, {}).tools).not.toContain(SetupTool.SKILLS)
    expect(projectChoices(host, { [`tool:${SetupTool.SKILLS}`]: true, [`tool:${SetupTool.COMMANDS}`]: false }).tools).toEqual([SetupTool.COMPLETION, SetupTool.SKILLS])
  })
})

describe('directBaseline', () => {
  it('treats fresh absent CLI/completion and unsaved skills as false even with UNVERIFIED profile resources', () => {
    const host = richHost('fresh')
    const fields = fieldsFor(host)
    expect(directBaseline(host, fields.find(f => f.id === `cliDirectory:${SetupDirectory.USER}`)!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === `completion:${SetupShell.ZSH}`)!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === 'skillTarget:agents')!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === 'skillName:leapmux-review')!)).toBe(false)
  })

  it('requires every CLI or completion script resource to be present before treating it as installed', () => {
    const host = richHost('partial')
    host.resources.find(r => r.id === 'cmd-user-leapmux')!.state = SetupState.CURRENT
    const fields = fieldsFor(host)
    const userCli = fields.find(f => f.id === `cliDirectory:${SetupDirectory.USER}`)!
    expect(directBaseline(host, userCli)).toBe(false)

    host.resources.find(r => r.id === 'cmd-user-lmx')!.state = SetupState.CURRENT
    host.resources.find(r => r.id === 'comp-zsh')!.state = SetupState.CURRENT
    expect(directBaseline(host, userCli)).toBe(true)
    expect(directBaseline(host, fields.find(f => f.id === `completion:${SetupShell.ZSH}`)!)).toBe(true)
  })

  it('uses savedChoice for skills once a skill policy has been saved', () => {
    const host = richHost('saved')
    host.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
    host.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!.savedChoice = true
    host.options.find(o => o.key?.option.case === 'skillName' && o.key.option.value === 'leapmux')!.savedChoice = false
    const fields = fieldsFor(host)
    expect(directBaseline(host, fields.find(f => f.id === 'skillTarget:agents')!)).toBe(true)
    expect(directBaseline(host, fields.find(f => f.id === 'skillName:leapmux')!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === 'skillName:leapmux-review')!)).toBe(true)
  })

  it('treats UNAVAILABLE and NEEDS_REVIEW CLI directories and completions as not installed', () => {
    const host = richHost('unavailable')
    host.resources.find(r => r.id === 'cmd-user-leapmux')!.state = SetupState.UNAVAILABLE
    host.resources.find(r => r.id === 'cmd-user-lmx')!.state = SetupState.UNAVAILABLE
    host.resources.find(r => r.id === 'cmd-sys-leapmux')!.state = SetupState.NEEDS_REVIEW
    host.resources.find(r => r.id === 'comp-zsh')!.state = SetupState.UNAVAILABLE
    host.resources.find(r => r.id === 'comp-bash')!.state = SetupState.NEEDS_REVIEW
    const fields = fieldsFor(host)
    expect(directBaseline(host, fields.find(f => f.id === `cliDirectory:${SetupDirectory.USER}`)!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === `cliDirectory:${SetupDirectory.SYSTEM}`)!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === `completion:${SetupShell.ZSH}`)!)).toBe(false)
    expect(directBaseline(host, fields.find(f => f.id === `completion:${SetupShell.BASH}`)!)).toBe(false)
  })
})

describe('pendingChangeCount', () => {
  it('auto-selects default agents target only when needed and excludes reverted or inapplicable edits', () => {
    const host = richHost('auto')
    const enabledSkill = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    expect(enabledSkill.values).toEqual({
      'skillName:leapmux-review': true,
      'skillTarget:agents': true,
    })
    expect([
      ...enabledSkill.autoSelected,
    ]).toEqual(['skillTarget:agents'])
    expect(pendingChangeCount([host], enabledSkill.values)).toBe(2)

    // Already having an active target (claude) does not auto-select agents.
    const withClaude = applyDirectOverride([host], {
      values: { 'skillTarget:claude': true },
      autoSelected: new Set(),
    }, 'skillName:leapmux-review', true)
    expect(withClaude.values['skillTarget:agents']).toBeUndefined()
    expect(withClaude.autoSelected.size).toBe(0)

    // Respects explicit user opt-out in the current edit session.
    const explicitOff = applyDirectOverride([host], {
      values: { 'skillTarget:agents': false },
      autoSelected: new Set(),
    }, 'skillName:leapmux-review', true)
    expect(explicitOff.values['skillTarget:agents']).toBe(false)
    expect(explicitOff.autoSelected.size).toBe(0)

    // Does not auto-select agents when another selected host has savedChoice: false.
    const optedOutHost = richHost('other')
    optedOutHost.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!.savedChoice = false
    const multi = applyDirectOverride([host, optedOutHost], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    expect(multi.values['skillTarget:agents']).toBeUndefined()

    // Does not auto-select inapplicable agents target and excludes inapplicable/problem/disabled fields from count.
    const noAgents = richHost('no-agents')
    noAgents.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!.applicable = false
    const inapplicable = applyDirectOverride([noAgents], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    expect(inapplicable.values['skillTarget:agents']).toBeUndefined()
    expect(pendingChangeCount([noAgents], { 'skillTarget:agents': true })).toBe(0)
    expect(pendingChangeCount([noAgents], { 'skillTarget:agents': true, ...inapplicable.values })).toBe(1)

    // Excludes disabled-shell startupProfileId and NEEDS_REVIEW problem overrides from count.
    const zshProfileFieldId = fieldsFor(host).find(f => f.option.key?.option.case === 'startupProfileId' && f.shell === SetupShell.ZSH)!.id
    expect(pendingChangeCount([host], { [zshProfileFieldId]: false })).toBe(0)

    const problemHost = richHost('problem')
    const problemZshProfile = problemHost.installedShells.find(s => s.shell === SetupShell.ZSH)!.profileId
    problemHost.resources.push(create(SetupResourceSchema, {
      id: 'startup-problem',
      name: 'Startup file',
      state: SetupState.NEEDS_REVIEW,
      reason: 'The existing startup file is read-only for this account.',
      key: {
        option: { case: 'startupProfileId', value: problemZshProfile },
      },
    }))
    const problemZshFieldId = fieldsFor(problemHost).find(f => f.option.key?.option.case === 'startupProfileId' && f.shell === SetupShell.ZSH)!.id
    expect(pendingChangeCount([problemHost], { [`completion:${SetupShell.ZSH}`]: true, [problemZshFieldId]: false })).toBe(1)

    // Turning off or undoing the only checked skill auto-clears the auto-selected target so pending changes return to 0.
    const unchecked = applyDirectOverride([host], enabledSkill, 'skillName:leapmux-review', false)
    expect(unchecked.values).toEqual({})
    expect(unchecked.autoSelected.size).toBe(0)
    expect(pendingChangeCount([host], unchecked.values)).toBe(0)

    const undone = applyDirectOverride([host], enabledSkill, 'skillName:leapmux-review', undefined)
    expect(undone.values).toEqual({})
    expect(undone.autoSelected.size).toBe(0)
    expect(pendingChangeCount([host], undone.values)).toBe(0)
  })

  it('keeps auto-selected target while another skill remains checked and clears it once the last skill is turned off', () => {
    const host = richHost('two-skills')
    const one = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux', true)
    const two = applyDirectOverride([host], one, 'skillName:leapmux-review', true)
    expect(two.values).toEqual({
      'skillName:leapmux': true,
      'skillName:leapmux-review': true,
      'skillTarget:agents': true,
    })

    const afterFirstOff = applyDirectOverride([host], two, 'skillName:leapmux', false)
    expect(afterFirstOff.values).toEqual({
      'skillName:leapmux-review': true,
      'skillTarget:agents': true,
    })
    expect(afterFirstOff.autoSelected.has('skillTarget:agents')).toBe(true)

    const afterLastOff = applyDirectOverride([host], afterFirstOff, 'skillName:leapmux-review', false)
    expect(afterLastOff.values).toEqual({})
    expect(afterLastOff.autoSelected.size).toBe(0)
    expect(pendingChangeCount([host], afterLastOff.values)).toBe(0)
  })

  it('preserves explicit target selections when skills are toggled back off', () => {
    const host = richHost('explicit-target')
    // Case 1: User checks Shared agents first, then toggles a skill on and back off.
    const pickedTarget = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillTarget:agents', true)
    expect(pickedTarget.autoSelected.size).toBe(0)
    const withSkill = applyDirectOverride([host], pickedTarget, 'skillName:leapmux-review', true)
    const skillOff = applyDirectOverride([host], withSkill, 'skillName:leapmux-review', false)
    expect(skillOff.values).toEqual({ 'skillTarget:agents': true })
    expect(pendingChangeCount([host], skillOff.values)).toBe(1)

    // Case 2: Skill auto-selects Shared agents, user adds Claude Code explicitly, then turns skill off -> only Shared agents clears.
    const auto = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    const plusClaude = applyDirectOverride([host], auto, 'skillTarget:claude', true)
    const cleared = applyDirectOverride([host], plusClaude, 'skillName:leapmux-review', false)
    expect(cleared.values).toEqual({ 'skillTarget:claude': true })
    expect(cleared.autoSelected.size).toBe(0)

    // Case 3: Select all skills on then off clears the auto-selected target cleanly.
    const allSkills = ['skillName:leapmux', 'skillName:leapmux-review']
    const allOn = applyDirectOverrides([host], EMPTY_DIRECT_OVERRIDES, allSkills, true)
    expect(allOn.values['skillTarget:agents']).toBe(true)
    const allOff = applyDirectOverrides([host], allOn, allSkills, false)
    expect(allOff.values).toEqual({})
    expect(allOff.autoSelected.size).toBe(0)

    // Case 4: Manually undoing an auto-selected target and re-checking it promotes it to explicit.
    const undoneTarget = applyDirectOverride([host], auto, 'skillTarget:agents', undefined)
    expect(undoneTarget.autoSelected.size).toBe(0)
    const recheckedTarget = applyDirectOverride([host], undoneTarget, 'skillTarget:agents', true)
    expect(recheckedTarget.autoSelected.size).toBe(0)
    const afterSkillRemoved = applyDirectOverride([host], recheckedTarget, 'skillName:leapmux-review', false)
    expect(afterSkillRemoved.values).toEqual({ 'skillTarget:agents': true })

    // Case 5: Empty ids list returns the exact input state reference.
    expect(applyDirectOverrides([host], auto, [], false)).toBe(auto)
  })

  it('auto-clears target in multi-machine edits when remaining active skills live only on hosts with baseline targets', () => {
    const fresh = richHost('fresh-multi')
    const configured = richHost('configured-multi')
    configured.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
    configured.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'claude')!.savedChoice = true
    configured.options.find(o => o.key?.option.case === 'skillName' && o.key.option.value === 'leapmux')!.savedChoice = true
    configured.options.find(o => o.key?.option.case === 'skillName' && o.key.option.value === 'leapmux-review')!.savedChoice = false

    const enabled = applyDirectOverride([fresh, configured], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    expect(enabled.values['skillTarget:agents']).toBe(true)
    expect(enabled.autoSelected.has('skillTarget:agents')).toBe(true)

    const disabled = applyDirectOverride([fresh, configured], enabled, 'skillName:leapmux-review', false)
    expect(disabled.values).toEqual({})
    expect(disabled.autoSelected.size).toBe(0)
  })

  it('prunes auto-selected targets when host refresh invalidates their skills or the target itself', () => {
    const host = richHost('prune-auto')
    const enabled = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    expect(pruneDirectOverrides([], enabled)).toBe(enabled)
    expect(pruneDirectOverrides([host], EMPTY_DIRECT_OVERRIDES)).toBe(EMPTY_DIRECT_OVERRIDES)

    const refreshedNoSkill = richHost('prune-auto')
    refreshedNoSkill.options.find(o => o.key?.option.case === 'skillName' && o.key.option.value === 'leapmux-review')!.applicable = false
    const prunedSkill = pruneDirectOverrides([refreshedNoSkill], enabled)
    expect(prunedSkill.values).toEqual({})
    expect(prunedSkill.autoSelected.size).toBe(0)

    const refreshedNoTarget = richHost('prune-auto')
    refreshedNoTarget.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!.applicable = false
    const prunedTarget = pruneDirectOverrides([refreshedNoTarget], enabled)
    expect(prunedTarget.values).toEqual({ 'skillName:leapmux-review': true })
    expect(prunedTarget.autoSelected.size).toBe(0)
  })
})

describe('projectDirectEdit', () => {
  it('enables SYSTEM CLI directory while explicitly deselecting untouched USER default on fresh or USER-installed hosts', () => {
    for (const userInstalled of [false, true]) {
      const host = richHost(userInstalled ? 'user-installed' : 'fresh')
      if (userInstalled) {
        host.resources.find(r => r.id === 'cmd-user-leapmux')!.state = SetupState.CURRENT
        host.resources.find(r => r.id === 'cmd-user-lmx')!.state = SetupState.CURRENT
      }
      const intent = projectDirectEdit(host, { [`cliDirectory:${SetupDirectory.SYSTEM}`]: true })
      expect(intent.tools).toEqual([SetupTool.COMMANDS])
      expect(intent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toEqual([
        ['cliDirectory', SetupDirectory.USER, false],
        ['cliDirectory', SetupDirectory.SYSTEM, true],
      ])
    }
  })

  it('isolates per-host CLI eligibility in multi-machine edits', () => {
    const hostA = richHost('host-a')
    hostA.resources.find(r => r.id === 'cmd-user-leapmux')!.state = SetupState.CURRENT
    hostA.resources.find(r => r.id === 'cmd-user-lmx')!.state = SetupState.CURRENT
    const intent = projectDirectEdit(hostA, {
      [`cliDirectory:${SetupDirectory.USER}`]: true,
      [`cliDirectory:${SetupDirectory.SYSTEM}`]: true,
    })
    expect(intent.tools).toEqual([SetupTool.COMMANDS])
    expect(intent.changes.map(c => [c.key?.option.value, c.selected])).toEqual([
      [SetupDirectory.USER, false],
      [SetupDirectory.SYSTEM, true],
    ])
  })

  it('enables non-default BASH completion while explicitly deselecting untouched ZSH default', () => {
    const host = richHost('shell')
    host.resources.find(r => r.id === 'comp-zsh')!.state = SetupState.CURRENT
    const intent = projectDirectEdit(host, { [`completion:${SetupShell.BASH}`]: true })
    expect(intent.tools).toEqual([SetupTool.COMPLETION])
    expect(intent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toEqual([
      ['completion', SetupShell.ZSH, false],
      ['completion', SetupShell.BASH, true],
    ])
  })

  it('emits COMPLETION, target shell true, untouched default false, and profile change when editing a profile on an installed non-default shell', () => {
    const host = richHost('bash-profile')
    host.resources.find(r => r.id === 'comp-bash')!.state = SetupState.CURRENT
    const bashProfileField = fieldsFor(host).find(f => f.shell === SetupShell.BASH)!
    const intent = projectDirectEdit(host, { [bashProfileField.id]: false })
    expect(intent.tools).toEqual([SetupTool.COMPLETION])
    expect(intent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toEqual([
      ['completion', SetupShell.ZSH, false],
      ['completion', SetupShell.BASH, true],
      ['startupProfileId', 'bash-profile-bash', false],
    ])
  })

  it('enables a single skill on a fresh host while explicitly deselecting other default skills and omitting COMMANDS/COMPLETION', () => {
    const host = richHost('skills')
    const overrides = applyDirectOverride([host], EMPTY_DIRECT_OVERRIDES, 'skillName:leapmux-review', true)
    const intent = projectDirectEdit(host, overrides.values)
    expect(intent.tools).toEqual([SetupTool.SKILLS])
    expect(intent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toEqual([
      ['skillName', 'leapmux', false],
    ])
  })

  it('deselects inapplicable fresh default skillTarget but preserves inapplicable savedChoice true target', () => {
    const fresh = richHost('fresh-no-agents')
    fresh.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!.applicable = false
    const freshIntent = projectDirectEdit(fresh, {
      'skillTarget:claude': true,
      'skillName:leapmux-review': true,
    })
    expect(freshIntent.tools).toEqual([SetupTool.SKILLS])
    expect(freshIntent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toContainEqual(['skillTarget', 'agents', false])
    expect(freshIntent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toContainEqual(['skillTarget', 'claude', true])

    const saved = richHost('saved-no-agents')
    saved.options.find(o => o.key?.option.case === 'tool' && o.key.option.value === SetupTool.SKILLS)!.savedChoice = true
    const savedAgents = saved.options.find(o => o.key?.option.case === 'skillTarget' && o.key.option.value === 'agents')!
    savedAgents.savedChoice = true
    savedAgents.applicable = false
    const savedIntent = projectDirectEdit(saved, { 'skillTarget:claude': true })
    expect(savedIntent.tools).toEqual([SetupTool.SKILLS])
    expect(savedIntent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).not.toContainEqual(['skillTarget', 'agents', false])
    expect(savedIntent.changes.map(c => [c.key?.option.case, c.key?.option.value, c.selected])).toContainEqual(['skillTarget', 'claude', true])
  })

  it('keeps tools empty when only startupUpdates changes', () => {
    const host = richHost('startup-only')
    const intent = projectDirectEdit(host, { 'startupUpdates:': true })
    expect(intent.tools).toEqual([])
    expect(intent.changes.map(c => [c.key?.option.case, c.selected])).toEqual([
      ['startupUpdates', true],
    ])
  })
})

describe('selectedDirectResourceRevisions', () => {
  it('synthesizes tool keys and returns matching revisions for active direct edits', () => {
    const host = richHost('revs')
    const revisions = selectedDirectResourceRevisions(host, {
      [`cliDirectory:${SetupDirectory.SYSTEM}`]: true,
      [`completion:${SetupShell.ZSH}`]: true,
      'skillTarget:agents': true,
      'skillName:leapmux-review': true,
    })
    expect(revisions.get('cmd-sys-leapmux')).toBe('rev-cmd-sys')
    expect(revisions.get('cmd-user-leapmux')).toBeUndefined()
    expect(revisions.get('comp-zsh')).toBe('rev-comp-zsh')
    expect(revisions.get('revs-zsh')).toBe('rev-prof-zsh')
    expect(revisions.get('skill-agents-review')).toBe('rev-skill-review')
  })
})
