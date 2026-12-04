import { describe, expect, it } from 'vitest'
import { SetupShell, SetupState, SetupTool } from '~/generated/proto/leapmux/v1/setup_pb'
import { setupHost } from '~/test-support/developerTools'

import { effectiveChoice, initialTask, projectChoices, setOverride, sharedFields } from './sharedChoices'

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
