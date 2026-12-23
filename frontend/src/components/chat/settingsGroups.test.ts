import type { AvailableOption, AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { AvailableOptionGroupSchema, AvailableOptionSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  buildPlanMode,
  currentModeFor,
  currentValueOrDefault,
  effectiveCurrent,
  groupHasOptions,
  hasOptions,
  mergeStableOptionGroupRefs,
  optionGroupDefaultValue,
  optionSideEffectText,
  resolvedCurrent,
  selectedModelContextWindow,
  unsetEffortLabel,
  valueValidForGroup,
} from './settingsGroups'

function group(id: string, optionIds: string[]): AvailableOptionGroup {
  return {
    id,
    label: id,
    order: 0,
    mutable: true,
    defaultValue: optionIds[0] ?? '',
    currentValue: optionIds[0] ?? '',
    options: optionIds.map(o => ({ id: o, name: o })),
  } as unknown as AvailableOptionGroup
}

describe('hasOptions', () => {
  it('accepts a group that offers something to pick', () => {
    expect(hasOptions(group('model', ['opus']))).toBe(true)
  })

  it('rejects a group whose option list has not resolved yet', () => {
    // The worker reports a group before its options arrive. A chip that opens
    // onto nothing is a dead control, and a submenu is a dead end.
    expect(hasOptions(group('model', []))).toBe(false)
  })

  it('rejects an absent group', () => {
    expect(hasOptions(undefined)).toBe(false)
  })
})

describe('groupHasOptions', () => {
  const catalog = [
    group('model', ['opus', 'sonnet']),
    group('effort', []),
  ]

  it('finds a populated group by id', () => {
    expect(groupHasOptions(catalog, 'model')).toBe(true)
  })

  it('rejects a group that is present but empty', () => {
    expect(groupHasOptions(catalog, 'effort')).toBe(false)
  })

  it('rejects an id the catalog does not carry', () => {
    expect(groupHasOptions(catalog, 'permissionMode')).toBe(false)
  })

  it('rejects every id when there is no catalog at all', () => {
    // Pre-handshake. Both composer settings surfaces read this, so neither may
    // throw on the undefined catalog.
    expect(groupHasOptions(undefined, 'model')).toBe(false)
  })
})

describe('optionSideEffectText', () => {
  const catalog = [
    {
      id: 'allow_all',
      label: 'Allow All',
      options: [
        { id: 'off', name: 'Off' },
        { id: 'on', name: 'On' },
      ],
    },
    { id: 'copilot_assisted_approval', label: 'Assisted Approval', options: [] },
  ] as unknown as AvailableOptionGroup[]
  const option = (clears: { groupId: string, value: string }[]) =>
    ({ id: 'on', name: 'On', clears }) as unknown as AvailableOption

  it('names the group and value a selection also settles, using catalog labels', () => {
    expect(optionSideEffectText(catalog, option([
      { groupId: 'allow_all', value: 'off' },
    ])))
      .toBe('Also sets Allow All to Off.')
  })

  it('returns nothing for an option that settles nothing else', () => {
    expect(optionSideEffectText(catalog, option([]))).toBeUndefined()
  })

  it('treats an absent clears field as settling nothing', () => {
    // A catalog object does not always come from a decoded proto -- the tab store and
    // the tests build option literals by hand, and a picker renders whatever it holds.
    expect(optionSideEffectText(catalog, { id: 'on', name: 'On' } as unknown as AvailableOption))
      .toBeUndefined()
  })

  it('skips a side effect whose group the catalog does not carry', () => {
    // A worker can name a group this session never reported; describing it by its wire
    // id would say less than saying nothing.
    expect(optionSideEffectText(catalog, option([
      { groupId: 'absent', value: 'off' },
    ]))).toBeUndefined()
  })

  it('falls back to the wire ids when the group is present but the value is not', () => {
    expect(optionSideEffectText(catalog, option([
      { groupId: 'allow_all', value: 'unknown' },
    ])))
      .toBe('Also sets Allow All to unknown.')
  })
})

describe('unsetEffortLabel', () => {
  const effort = (observedValue: string, options: { id: string, name?: string }[]) =>
    ({
      id: 'effort',
      label: 'Effort',
      currentValue: '',
      observedValue,
      options,
    }) as unknown as AvailableOptionGroup

  it('names the level that the configuration runs', () => {
    expect(unsetEffortLabel(effort('low', [
      { id: 'auto', name: 'Auto' },
      { id: 'low', name: 'Low' },
    ]))).toBe('Low (configured)')
  })

  it('falls back to the raw level when the group does not list it', () => {
    expect(unsetEffortLabel(effort('turbo', [
      { id: 'low', name: 'Low' },
    ]))).toBe('turbo (configured)')
    expect(unsetEffortLabel(effort('low', [
      { id: 'low' },
    ]))).toBe('low (configured)')
  })

  it('says that the configuration decides when the agent reports no level', () => {
    expect(unsetEffortLabel(effort('', [
      { id: 'low', name: 'Low' },
    ]))).toBe('Configured')
    expect(unsetEffortLabel(undefined)).toBe('Configured')
  })
})

function effortGroup(effortIds: string[], defaultValue = 'auto'): AvailableOptionGroup {
  return {
    id: 'effort',
    label: 'Effort',
    options: effortIds.map(id => ({ id })),
    defaultValue,
  } as unknown as AvailableOptionGroup
}

const effortGroups = [
  effortGroup(['auto', 'max', 'high', 'medium', 'low']),
]

describe('selectedModelContextWindow', () => {
  const groups = [
    create(AvailableOptionGroupSchema, {
      id: 'model',
      options: [
        { id: 'stated', contextWindow: 200_000n },
        { id: 'listed', contextWindow: 1_000_000n, contextWindowEstimated: true },
        { id: 'unknown' },
      ],
    }),
  ]

  it('gives the window of the model, and whether the agent stated it', () => {
    expect(selectedModelContextWindow(groups, 'stated')).toEqual({ tokens: 200_000, estimated: false })
    expect(selectedModelContextWindow(groups, 'listed')).toEqual({ tokens: 1_000_000, estimated: true })
  })

  it.each(['unknown', 'absent', ''])('gives nothing for the model "%s"', (model) => {
    expect(selectedModelContextWindow(groups, model)).toBeUndefined()
    expect(selectedModelContextWindow(undefined, model)).toBeUndefined()
  })
})

describe('valueValidForGroup', () => {
  it('returns true when the effort is one of the group tiers', () => {
    expect(valueValidForGroup(effortGroups, 'effort', 'max')).toBe(true)
    expect(valueValidForGroup(effortGroups, 'effort', 'high')).toBe(true)
  })

  it('returns false when the effort is not offered by the group', () => {
    // "ultracode"/"xhigh" left over after switching to a model that drops them.
    expect(valueValidForGroup(effortGroups, 'effort', 'ultracode')).toBe(false)
    expect(valueValidForGroup(effortGroups, 'effort', 'xhigh')).toBe(false)
  })

  it('returns false for a group that offers no efforts', () => {
    expect(valueValidForGroup([
      effortGroup([]),
    ], 'effort', 'auto')).toBe(false)
  })

  it('returns false for an unknown group id', () => {
    expect(valueValidForGroup(effortGroups, 'not-a-group', 'auto')).toBe(false)
  })

  it('returns false when the group list is empty or undefined', () => {
    expect(valueValidForGroup(undefined, 'effort', 'auto')).toBe(false)
    expect(valueValidForGroup([], 'effort', 'auto')).toBe(false)
  })
})

describe('currentValueOrDefault', () => {
  it('returns the current effort when the group still offers it', () => {
    expect(currentValueOrDefault(effortGroups, 'effort', 'max')).toBe('max')
    expect(currentValueOrDefault(effortGroups, 'effort', 'high')).toBe('high')
  })

  it('resolves an effort that the group does not offer to no selection', () => {
    expect(currentValueOrDefault(effortGroups, 'effort', 'ultracode')).toBe('')
    expect(currentValueOrDefault(effortGroups, 'effort', 'xhigh')).toBe('')
  })

  it('resolves an effort that nobody chose to no selection', () => {
    expect(currentValueOrDefault(effortGroups, 'effort', '')).toBe('')
  })

  it('falls back to the default for an unknown group or empty list', () => {
    expect(currentValueOrDefault(effortGroups, 'not-a-group', 'high')).toBe('')
    expect(currentValueOrDefault(undefined, 'effort', 'high')).toBe('')
    expect(currentValueOrDefault([], 'effort', 'high')).toBe('')
  })

  it('never falls back to auto for an effort, even when the group offers it', () => {
    const g = [
      effortGroup(['auto', 'high', 'low'], ''),
    ]
    expect(currentValueOrDefault(g, 'effort', 'xhigh')).toBe('')
    expect(currentValueOrDefault(g, 'effort', '')).toBe('')
  })

  it('returns empty for an effort group with an empty default that does NOT offer auto', () => {
    const g = [
      effortGroup(['high', 'low'], ''),
    ]
    expect(currentValueOrDefault(g, 'effort', 'xhigh')).toBe('')
  })

  it('does not apply the auto fallback to a non-effort group', () => {
    const g = [
      {
        id: 'reasoning',
        options: [
          { id: 'auto' },
          { id: 'on' },
        ],
        defaultValue: '',
      } as unknown as AvailableOptionGroup,
    ]
    expect(currentValueOrDefault(g, 'reasoning', 'off')).toBe('')
  })

  const modelGroup = (defaultValue = '') => [
    {
      id: 'model',
      options: [
        { id: 'gpt-5' },
        { id: 'gpt-4' },
      ],
      defaultValue,
    } as unknown as AvailableOptionGroup,
  ]

  it('falls back to the first model when the model group has no default and the value is invalid', () => {
    expect(currentValueOrDefault(modelGroup(), 'model', '')).toBe('gpt-5')
    expect(currentValueOrDefault(modelGroup(), 'model', 'not-a-model')).toBe('gpt-5')
  })

  it('prefers a valid current and a declared default over the model first-option fallback', () => {
    expect(currentValueOrDefault(modelGroup('gpt-4'), 'model', 'gpt-5')).toBe('gpt-5')
    expect(currentValueOrDefault(modelGroup('gpt-4'), 'model', 'bogus')).toBe('gpt-4')
  })

  it('returns empty for a model group with no options', () => {
    const empty = [
      { id: 'model', options: [], defaultValue: '' } as unknown as AvailableOptionGroup,
    ]
    expect(currentValueOrDefault(empty, 'model', '')).toBe('')
  })
})

describe('effectiveCurrent', () => {
  const grp = { id: 'effort', currentValue: 'high' } as unknown as AvailableOptionGroup

  it('prefers the optimistic optionValues entry over the catalog currentValue', () => {
    expect(effectiveCurrent({ effort: 'low' }, grp)).toBe('low')
  })

  it('falls back to the catalog currentValue when no optimistic value is set', () => {
    expect(effectiveCurrent({}, grp)).toBe('high')
    expect(effectiveCurrent(undefined, grp)).toBe('high')
  })

  it('returns empty string when neither is set or the group is missing', () => {
    expect(effectiveCurrent(undefined, undefined)).toBe('')
    expect(effectiveCurrent({}, { id: 'effort', currentValue: '' } as unknown as AvailableOptionGroup)).toBe('')
  })

  it('warns and falls through to the catalog current when a stored value is empty', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(effectiveCurrent({ effort: '' }, grp)).toBe('high')
    expect(warn).toHaveBeenCalledOnce()
    warn.mockRestore()
  })

  it('does not warn when the option key is simply absent', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(effectiveCurrent({}, grp)).toBe('high')
    expect(warn).not.toHaveBeenCalled()
    warn.mockRestore()
  })
})

describe('currentModeFor', () => {
  const read = currentModeFor('permissionMode', 'default')

  it('reads the agent optionValues entry for the group key', () => {
    expect(read({
      optionValues: { permissionMode: 'plan' },
    })).toBe('plan')
  })

  it('falls back to the default when the key is absent or optionValues is undefined', () => {
    expect(read({ optionValues: {} })).toBe('default')
    expect(read({})).toBe('default')
  })
})

describe('buildPlanMode', () => {
  it('assembles the 4-field planMode shape with currentMode derived from the same key/default', () => {
    const pm = buildPlanMode('collaboration_mode', 'plan', 'collaborate')
    expect(pm.groupKey).toBe('collaboration_mode')
    expect(pm.planValue).toBe('plan')
    expect(pm.defaultValue).toBe('collaborate')
    expect(pm.currentMode({
      optionValues: { collaboration_mode: 'plan' },
    })).toBe('plan')
    expect(pm.currentMode({ optionValues: {} })).toBe('collaborate')
    expect(pm.currentMode({})).toBe('collaborate')
  })
})

describe('optionGroupDefaultValue', () => {
  it('returns the backend-declared default', () => {
    expect(optionGroupDefaultValue(effortGroups, 'effort')).toBe('auto')
  })

  it('returns empty (not the strongest tier) when the backend reports no default', () => {
    const noDefault = effortGroup(['xhigh', 'high', 'medium', 'low'], '')
    expect(optionGroupDefaultValue([noDefault], 'effort')).toBe('')
    expect(currentValueOrDefault([noDefault], 'effort', 'ultracode')).toBe('')
  })

  it('returns empty for an unknown group or no options', () => {
    expect(optionGroupDefaultValue(effortGroups, 'not-a-group')).toBe('')
    expect(optionGroupDefaultValue([
      effortGroup([]),
    ], 'effort')).toBe('')
  })
})

describe('mergeStableOptionGroupRefs', () => {
  function protoGroup(id: string, currentValue: string): AvailableOptionGroup {
    return create(AvailableOptionGroupSchema, {
      id,
      label: id,
      order: 10,
      currentValue,
      options: [
        create(AvailableOptionSchema, { id: 'x', name: 'x' }),
      ],
    })
  }

  it('returns the previous array when every group is unchanged', () => {
    const prev = [
      protoGroup('model', 'sonnet'),
      protoGroup('effort', 'high'),
    ]
    const next = [
      protoGroup('model', 'sonnet'),
      protoGroup('effort', 'high'),
    ]
    expect(mergeStableOptionGroupRefs(next, prev)).toBe(prev)
  })

  it('reuses an unchanged group reference when a sibling changes', () => {
    const prev = [
      protoGroup('model', 'sonnet'),
      protoGroup('effort', 'high'),
    ]
    const next = [
      protoGroup('model', 'sonnet'),
      protoGroup('effort', 'xhigh'),
    ]
    const out = mergeStableOptionGroupRefs(next, prev)
    expect(out).not.toBe(prev)
    expect(out[0]).toBe(prev[0])
    expect(out[1]).toBe(next[1])
    expect(out[1]?.currentValue).toBe('xhigh')
  })

  it('keeps the new reference for an added group', () => {
    const prev = [
      protoGroup('model', 'sonnet'),
    ]
    const next = [
      protoGroup('model', 'sonnet'),
      protoGroup('effort', 'high'),
    ]
    const out = mergeStableOptionGroupRefs(next, prev)
    expect(out[0]).toBe(prev[0])
    expect(out[1]).toBe(next[1])
  })
})

describe('resolvedCurrent', () => {
  const catalog = [
    effortGroup(['auto', 'max', 'high', 'low'], 'high'),
  ]

  it('prefers the optimistic value over the catalog current value', () => {
    const grps = [
      { ...catalog[0]!, currentValue: 'low' } as AvailableOptionGroup,
    ]
    expect(resolvedCurrent(grps, { effort: 'max' }, 'effort')).toBe('max')
  })

  it('falls back to the catalog current value when nothing is optimistic', () => {
    const grps = [
      { ...catalog[0]!, currentValue: 'low' } as AvailableOptionGroup,
    ]
    expect(resolvedCurrent(grps, {}, 'effort')).toBe('low')
  })

  it('resolves an effort the group no longer offers to no selection', () => {
    expect(resolvedCurrent(catalog, { effort: 'xhigh' }, 'effort')).toBe('')
  })

  it('clamps a value that another group no longer offers to the group default', () => {
    const modes = [
      {
        id: 'permissionMode',
        options: [
          { id: 'default' },
          { id: 'plan' },
        ],
        defaultValue: 'default',
      } as unknown as AvailableOptionGroup,
    ]
    expect(resolvedCurrent(modes, { permissionMode: 'retired' }, 'permissionMode')).toBe('default')
  })

  it('returns an empty string for an unknown group', () => {
    expect(resolvedCurrent(catalog, { effort: 'max' }, 'not-a-group')).toBe('')
  })

  it('returns an empty string for an undefined catalog', () => {
    expect(resolvedCurrent(undefined, {}, 'effort')).toBe('')
  })
})
