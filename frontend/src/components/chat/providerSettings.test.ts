import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { PermissionPresetKind, PermissionPresetSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { activePermissionPreset, permissionPresetActive, permissionPresetController, permissionPresetsFromProto, samePermissionPreset } from './providerSettings'

/**
 * A mutable option group fixture. `permissionPresetActive` reads the optimistic
 * value first and the catalog's confirmed `currentValue` second.
 */
function group(id: string, optionIds: string[], currentValue: string): AvailableOptionGroup {
  return {
    id,
    label: id,
    options: optionIds.map(optionId => ({ id: optionId })),
    defaultValue: optionIds[0],
    currentValue,
    mutable: true,
  } as unknown as AvailableOptionGroup
}

const MODES = ['default', 'auto', 'bypassPermissions']

describe('permissionPresetActive', () => {
  const groups = [
    group('permissionMode', MODES, 'auto'),
  ]

  it('reports a preset whose every axis already holds its value', () => {
    expect(permissionPresetActive({
      sets: { permissionMode: 'auto' },
    }, groups, {})).toBe(true)
  })

  it('reports nothing for a preset that would change an axis', () => {
    expect(permissionPresetActive({
      sets: { permissionMode: 'bypassPermissions' },
    }, groups, {})).toBe(false)
  })

  it('prefers the optimistic value over the catalog value', () => {
    // A switch the user just made, before the agent confirms it. The pill must
    // open on where the session is going, not where it was.
    const values = { permissionMode: 'bypassPermissions' }
    expect(permissionPresetActive({
      sets: { permissionMode: 'bypassPermissions' },
    }, groups, values)).toBe(true)
    expect(permissionPresetActive({
      sets: { permissionMode: 'auto' },
    }, groups, values)).toBe(false)
  })

  it('requires EVERY axis of a multi-axis preset', () => {
    // Codex switches approval, network and sandbox together. Two of three
    // matching is not the preset.
    const codex = [
      group('permissionMode', ['on-request', 'never'], 'never'),
      group('network_access', ['disabled', 'enabled'], 'enabled'),
      group('sandbox_policy', ['read-only', 'danger-full-access'], 'read-only'),
    ]
    const preset = {
      sets: { permissionMode: 'never', network_access: 'enabled', sandbox_policy: 'danger-full-access' },
    }

    expect(permissionPresetActive(preset, codex, {})).toBe(false)
    expect(permissionPresetActive(preset, codex, { sandbox_policy: 'danger-full-access' })).toBe(true)
  })

  it('reports nothing for an absent preset or one that sets nothing', () => {
    // An empty change writes no axis, so "already applied" would be vacuously
    // true and would open the group on a preset that does nothing.
    expect(permissionPresetActive(undefined, groups, {})).toBe(false)
    expect(permissionPresetActive({ sets: {} }, groups, {})).toBe(false)
  })

  it.each([
    ['missing', ''],
    ['off-list', 'unknown'],
  ])('does not treat a %s current value as the default preset', (_, currentValue) => {
    const unresolvedCurrent = [
      group('permissionMode', ['smart', 'bypass'], currentValue),
    ]

    expect(permissionPresetActive({
      sets: { permissionMode: 'smart' },
    }, unresolvedCurrent, {})).toBe(false)
  })
})

describe('activePermissionPreset', () => {
  const presets = {
    smart: {
      sets: { permissionMode: 'auto' },
    },
    bypass: {
      sets: { permissionMode: 'bypassPermissions' },
    },
  }

  it('reports the preset the session has on', () => {
    expect(activePermissionPreset(presets, [
      group('permissionMode', MODES, 'auto'),
    ], {})).toBe('smart')
    expect(activePermissionPreset(presets, [
      group('permissionMode', MODES, 'bypassPermissions'),
    ], {})).toBe('bypass')
  })

  it('reports nothing when neither preset is on', () => {
    expect(activePermissionPreset(presets, [
      group('permissionMode', MODES, 'default'),
    ], {})).toBeUndefined()
    expect(activePermissionPreset({}, [
      group('permissionMode', MODES, 'auto'),
    ], {})).toBeUndefined()
  })

  it('prefers bypass when both presets report active', () => {
    // Copilot can keep both axes on, but Allow All supplies the effective
    // permission behavior. An untouched request must preserve that stronger
    // state rather than reapply Assisted Approval and clear Allow All.
    const copilot = {
      smart: {
        sets: { copilot_assisted_approval: 'on' },
      },
      bypass: {
        sets: { allow_all: 'on' },
      },
    }
    const groups = [
      group('copilot_assisted_approval', ['off', 'on'], 'on'),
      group('allow_all', ['off', 'on'], 'on'),
    ]

    expect(activePermissionPreset(copilot, groups, {})).toBe('bypass')
  })

  it('reports nothing without a catalog', () => {
    expect(activePermissionPreset(presets, undefined, undefined)).toBeUndefined()
  })
})

describe('permissionPresetsFromProto', () => {
  const smart = create(PermissionPresetSchema, {
    kind: PermissionPresetKind.SMART,
    options: { permissionMode: 'auto' },
  })
  const bypass = create(PermissionPresetSchema, {
    kind: PermissionPresetKind.BYPASS,
    options: { permissionMode: 'bypassPermissions', sandbox: 'off' },
  })

  it('keys each published preset by its kind', () => {
    expect(permissionPresetsFromProto([bypass, smart])).toEqual({
      smart: {
        sets: { permissionMode: 'auto' },
      },
      bypass: {
        sets: { permissionMode: 'bypassPermissions', sandbox: 'off' },
      },
    })
  })

  it('returns no preset for an agent that publishes none', () => {
    expect(permissionPresetsFromProto([])).toEqual({})
    expect(permissionPresetsFromProto(undefined)).toEqual({})
  })

  // A kind that no spec lists has no label to draw it with.
  it('leaves out a kind that no spec lists', () => {
    const unknown = create(PermissionPresetSchema, {
      kind: 99 as PermissionPresetKind,
      options: { permissionMode: 'x' },
    })
    const unspecified = create(PermissionPresetSchema, {
      kind: PermissionPresetKind.UNSPECIFIED,
      options: { permissionMode: 'y' },
    })
    expect(permissionPresetsFromProto([unknown, unspecified, smart])).toEqual({
      smart: {
        sets: { permissionMode: 'auto' },
      },
    })
  })

  it('copies the options, so a change to a preset leaves the message as it was', () => {
    const presets = permissionPresetsFromProto([smart])
    presets.smart!.sets.permissionMode = 'changed'
    expect(smart.options.permissionMode).toBe('auto')
  })
})

describe('samePermissionPreset', () => {
  it('compares two presets by the values that they set', () => {
    expect(samePermissionPreset({
      sets: { permissionMode: 'auto' },
    }, {
      sets: { permissionMode: 'auto' },
    })).toBe(true)
    expect(samePermissionPreset({
      sets: { permissionMode: 'auto' },
    }, {
      sets: { permissionMode: 'never' },
    })).toBe(false)
    expect(samePermissionPreset({
      sets: { permissionMode: 'auto' },
    }, {
      sets: { permissionMode: 'auto', sandbox: 'off' },
    })).toBe(false)
    expect(samePermissionPreset({ sets: {} }, { sets: {} })).toBe(true)
  })

  it('treats an absent preset as equal only to another absent one', () => {
    expect(samePermissionPreset(undefined, undefined)).toBe(true)
    expect(samePermissionPreset(undefined, {
      sets: { permissionMode: 'auto' },
    })).toBe(false)
    expect(samePermissionPreset({
      sets: { permissionMode: 'auto' },
    }, undefined)).toBe(false)
  })
})

describe('permissionPresetController', () => {
  const PRESETS = [
    create(PermissionPresetSchema, { kind: PermissionPresetKind.SMART, options: { permissionMode: 'auto' } }),
    create(PermissionPresetSchema, { kind: PermissionPresetKind.BYPASS, options: { permissionMode: 'bypassPermissions' } }),
  ]
  const agent = (init: Partial<Parameters<typeof permissionPresetController>[0]> = {}) => ({
    permissionPresets: PRESETS,
    optionGroups: [group('permissionMode', MODES, 'default')],
    parentAgentId: '',
    ...init,
  })

  it('gives the presets of the provider, the active one, and the way to apply one', () => {
    const apply = () => {}
    expect(permissionPresetController(agent(), apply)).toEqual({
      smart: { sets: { permissionMode: 'auto' } },
      bypass: { sets: { permissionMode: 'bypassPermissions' } },
      apply,
    })
    const smart = agent({ optionGroups: [group('permissionMode', MODES, 'auto')] })
    expect(permissionPresetController(smart, undefined)).toEqual({
      smart: { sets: { permissionMode: 'auto' } },
      bypass: { sets: { permissionMode: 'bypassPermissions' } },
      active: 'smart',
    })
  })

  it('leaves out a preset that the session cannot select', () => {
    const presets = permissionPresetController(agent({ optionGroups: [group('permissionMode', ['default', 'bypassPermissions'], 'default')] }), undefined)
    expect(presets).toEqual({ bypass: { sets: { permissionMode: 'bypassPermissions' } } })
  })

  it('gives a subagent the presets for an approval of its plan, and no way to change its settings', () => {
    const subagent = agent({ parentAgentId: 'root', optionGroups: [group('permissionMode', MODES, 'auto')] })
    expect(permissionPresetController(subagent, () => {})).toEqual({
      smart: { sets: { permissionMode: 'auto' } },
      bypass: { sets: { permissionMode: 'bypassPermissions' } },
      active: 'smart',
    })
  })

  it.each([
    ['no agent', undefined],
    ['an agent whose option catalog has not arrived', agent({ optionGroups: [] })],
    ['a provider without a preset', agent({ permissionPresets: [] })],
  ])('gives nothing for %s', (_, subject) => {
    expect(permissionPresetController(subject, () => {})).toBeUndefined()
  })
})
