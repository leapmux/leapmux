import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { AvailableOptionGroupSchema, AvailableOptionSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { buildPlanMode, currentModeFor, currentValueOrDefault, effectiveCurrent, mergeStableOptionGroupRefs, optionGroupDefaultValue, resolvedCurrent, valueValidForGroup } from './settingsGroups'
import { OptionGroupMenuItems } from './settingsShared'

/**
 * Build a minimal effort option group fixture. Model/effort are ordinary option
 * groups now (the standalone AvailableModel/AvailableEffort messages were
 * removed), so validity is checked against the group's own options rather than
 * per-model.
 */
function effortGroup(effortIds: string[], defaultValue = 'auto'): AvailableOptionGroup {
  return {
    id: 'effort',
    label: 'Effort',
    options: effortIds.map(id => ({ id })),
    defaultValue,
  } as unknown as AvailableOptionGroup
}

const groups = [
  effortGroup(['auto', 'max', 'high', 'medium', 'low']),
]

describe('valueValidForGroup', () => {
  it('returns true when the effort is one of the group tiers', () => {
    expect(valueValidForGroup(groups, 'effort', 'max')).toBe(true)
    expect(valueValidForGroup(groups, 'effort', 'high')).toBe(true)
  })

  it('returns false when the effort is not offered by the group', () => {
    // "ultracode"/"xhigh" left over after switching to a model that drops them.
    expect(valueValidForGroup(groups, 'effort', 'ultracode')).toBe(false)
    expect(valueValidForGroup(groups, 'effort', 'xhigh')).toBe(false)
  })

  it('returns false for a group that offers no efforts', () => {
    expect(valueValidForGroup([
      effortGroup([]),
    ], 'effort', 'auto')).toBe(false)
  })

  it('returns false for an unknown group id', () => {
    expect(valueValidForGroup(groups, 'not-a-group', 'auto')).toBe(false)
  })

  it('returns false when the group list is empty or undefined', () => {
    expect(valueValidForGroup(undefined, 'effort', 'auto')).toBe(false)
    expect(valueValidForGroup([], 'effort', 'auto')).toBe(false)
  })
})

describe('currentValueOrDefault', () => {
  it('returns the current effort when the group still offers it', () => {
    expect(currentValueOrDefault(groups, 'effort', 'max')).toBe('max')
    expect(currentValueOrDefault(groups, 'effort', 'high')).toBe('high')
  })

  it('resolves an effort that the group does not offer to no selection', () => {
    // The exact optimistic-switch case: "ultracode"/"xhigh" left over from a
    // previous model must not stay selected in the menu items. The worker clears
    // such a tier, so no level is selected, and the group's default is not shown
    // in its place.
    expect(currentValueOrDefault(groups, 'effort', 'ultracode')).toBe('')
    expect(currentValueOrDefault(groups, 'effort', 'xhigh')).toBe('')
  })

  it('resolves an effort that nobody chose to no selection', () => {
    // The agent's own configuration decides an absent effort, so neither Auto nor the
    // group's default may look selected.
    expect(currentValueOrDefault(groups, 'effort', '')).toBe('')
  })

  it('falls back to the default for an unknown group or empty list', () => {
    expect(currentValueOrDefault(groups, 'not-a-group', 'high')).toBe('')
    expect(currentValueOrDefault(undefined, 'effort', 'high')).toBe('')
    expect(currentValueOrDefault([], 'effort', 'high')).toBe('')
  })

  it('never falls back to auto for an effort, even when the group offers it', () => {
    const g = [
      effortGroup(['auto', 'high', 'low'], ''),
    ] // empty default (transient handshake)
    expect(currentValueOrDefault(g, 'effort', 'xhigh')).toBe('')
    expect(currentValueOrDefault(g, 'effort', '')).toBe('')
  })

  it('returns empty for an effort group with an empty default that does NOT offer auto', () => {
    const g = [
      effortGroup(['high', 'low'], ''),
    ] // no auto tier, empty default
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

  // [V6] The MODEL select must never render blank: a dynamic-model ACP provider
  // (Copilot/OpenCode/Goose) can report a model list before any current/default resolves.
  // Unlike effort tiers (sorted strongest-first), the first model is the catalog's
  // most-preferred, so it is a safe fallback over rendering nothing.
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
    expect(currentValueOrDefault(modelGroup('gpt-4'), 'model', 'gpt-5')).toBe('gpt-5') // valid current wins
    expect(currentValueOrDefault(modelGroup('gpt-4'), 'model', 'bogus')).toBe('gpt-4') // declared default beats options[0]
  })

  it('returns empty for a model group with no options', () => {
    const empty = [
      { id: 'model', options: [], defaultValue: '' } as unknown as AvailableOptionGroup,
    ]
    expect(currentValueOrDefault(empty, 'model', '')).toBe('')
  })
})

describe('effectiveCurrent', () => {
  const group = { id: 'effort', currentValue: 'high' } as unknown as AvailableOptionGroup

  it('prefers the optimistic optionValues entry over the catalog currentValue', () => {
    expect(effectiveCurrent({ effort: 'low' }, group)).toBe('low')
  })

  it('falls back to the catalog currentValue when no optimistic value is set', () => {
    expect(effectiveCurrent({}, group)).toBe('high')
    expect(effectiveCurrent(undefined, group)).toBe('high')
  })

  it('returns empty string when neither is set or the group is missing', () => {
    expect(effectiveCurrent(undefined, undefined)).toBe('')
    expect(effectiveCurrent({}, { id: 'effort', currentValue: '' } as unknown as AvailableOptionGroup)).toBe('')
  })

  // S7: a stored empty string violates the invariant (setOptionValue deletes on empty); the
  // read warns and still falls through to the catalog current rather than masking it silently.
  it('warns and falls through to the catalog current when a stored value is empty', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(effectiveCurrent({ effort: '' }, group)).toBe('high')
    expect(warn).toHaveBeenCalledOnce()
    warn.mockRestore()
  })

  it('does not warn when the option key is simply absent', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(effectiveCurrent({}, group)).toBe('high')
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
    // currentMode reads the SAME group key the field reports, and falls back to the SAME default --
    // so the closure can't drift from the sibling fields (the drift an inline literal allowed).
    expect(pm.currentMode({
      optionValues: { collaboration_mode: 'plan' },
    })).toBe('plan')
    expect(pm.currentMode({ optionValues: {} })).toBe('collaborate')
    expect(pm.currentMode({})).toBe('collaborate')
  })
})

describe('optionGroupDefaultValue', () => {
  it('returns the backend-declared default', () => {
    expect(optionGroupDefaultValue(groups, 'effort')).toBe('auto')
  })

  it('returns empty (not the strongest tier) when the backend reports no default', () => {
    // effort/thought_level groups are sorted strongest-first, so options[0] is the most
    // aggressive tier. A blank backend default must NOT silently preselect it; an empty
    // result lets the select render unselected rather than wrong.
    const noDefault = effortGroup(['xhigh', 'high', 'medium', 'low'], '')
    expect(optionGroupDefaultValue([noDefault], 'effort')).toBe('')
    // currentValueOrDefault with an invalid current then also yields empty, not "xhigh".
    expect(currentValueOrDefault([noDefault], 'effort', 'ultracode')).toBe('')
  })

  it('returns empty for an unknown group or no options', () => {
    expect(optionGroupDefaultValue(groups, 'not-a-group')).toBe('')
    expect(optionGroupDefaultValue([
      effortGroup([]),
    ], 'effort')).toBe('')
  })
})

describe('mergeStableOptionGroupRefs', () => {
  function group(id: string, currentValue: string): AvailableOptionGroup {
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
      group('model', 'sonnet'),
      group('effort', 'high'),
    ]
    // Distinct objects, identical content (mirrors a re-decoded broadcast).
    const next = [
      group('model', 'sonnet'),
      group('effort', 'high'),
    ]
    expect(mergeStableOptionGroupRefs(next, prev)).toBe(prev)
  })

  it('reuses an unchanged group reference when a sibling changes', () => {
    const prev = [
      group('model', 'sonnet'),
      group('effort', 'high'),
    ]
    const next = [
      group('model', 'sonnet'),
      group('effort', 'xhigh'),
    ]
    const out = mergeStableOptionGroupRefs(next, prev)
    expect(out).not.toBe(prev)
    expect(out[0]).toBe(prev[0]) // unchanged model group keeps its reference
    expect(out[1]).toBe(next[1]) // changed effort group is the fresh one
    expect(out[1]?.currentValue).toBe('xhigh')
  })

  it('keeps the new reference for an added group', () => {
    const prev = [
      group('model', 'sonnet'),
    ]
    const next = [
      group('model', 'sonnet'),
      group('effort', 'high'),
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
    const groups = [
      { ...catalog[0]!, currentValue: 'low' } as AvailableOptionGroup,
    ]
    expect(resolvedCurrent(groups, { effort: 'max' }, 'effort')).toBe('max')
  })

  it('falls back to the catalog current value when nothing is optimistic', () => {
    const groups = [
      { ...catalog[0]!, currentValue: 'low' } as AvailableOptionGroup,
    ]
    expect(resolvedCurrent(groups, {}, 'effort')).toBe('low')
  })

  it('resolves an effort the group no longer offers to no selection', () => {
    // The optimistic-switch case: "xhigh" left over from the previous model.
    // The chip label, the checked radio, and an action's already-applied test
    // all read this, so they cannot disagree about the selection.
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

describe('OptionGroupMenuItems', () => {
  const smallItems = [
    { label: 'Low', value: 'low' },
    { label: 'High', value: 'high' },
  ]

  it('renders radio menu items for ≤7 options and fires onChange on click', async () => {
    const onChange = vi.fn()
    render(() => (
      <OptionGroupMenuItems
        label="Effort"
        items={smallItems}
        testIdPrefix="effort"
        current="low"
        onChange={onChange}
      />
    ))

    // Each option is a menuitemradio button.
    const items = screen.getAllByRole('menuitemradio')
    expect(items).toHaveLength(2)

    // The current value is marked aria-checked.
    const lowItem = screen.getByTestId('effort-low')
    expect(lowItem).toHaveAttribute('aria-checked', 'true')
    const highItem = screen.getByTestId('effort-high')
    expect(highItem).toHaveAttribute('aria-checked', 'false')

    // Clicking an item fires onChange with its value.
    await fireEvent.click(highItem)
    expect(onChange).toHaveBeenCalledWith('high')
  })

  it('marks the active radio item with data-selected and trailing check icon without a native radio input', () => {
    render(() => (
      <OptionGroupMenuItems
        label="Effort"
        items={smallItems}
        testIdPrefix="effort"
        current="low"
        onChange={() => {}}
      />
    ))

    const lowItem = screen.getByTestId('effort-low')
    expect(lowItem).toHaveAttribute('aria-checked', 'true')
    expect(lowItem).toHaveAttribute('data-selected', 'true')
    expect(lowItem.querySelector('input[type="radio"]')).toBeNull()
    expect(lowItem.querySelector('svg')).not.toBeNull()

    const highItem = screen.getByTestId('effort-high')
    expect(highItem).toHaveAttribute('aria-checked', 'false')
    expect(highItem).not.toHaveAttribute('data-selected')
    expect(highItem.querySelector('input[type="radio"]')).toBeNull()
    expect(highItem.querySelector('svg')).toBeNull()
  })

  it('disables items and suppresses onChange when disabled=true', async () => {
    const onChange = vi.fn()
    render(() => (
      <OptionGroupMenuItems
        label="Effort"
        items={smallItems}
        testIdPrefix="effort"
        current="low"
        onChange={onChange}
        disabled
        disabledReason="Controlled by the agent"
      />
    ))

    const items = screen.getAllByRole('menuitemradio')
    for (const item of items) {
      expect(item).toBeDisabled()
      // Through the Tooltip's offscreen description, not `title`. On `title`
      // the reason BECAME each item's accessible name, so a screen reader
      // announced it in place of the option.
      expect(item).not.toHaveAttribute('title')
      const describedBy = item.getAttribute('aria-describedby')
      expect(describedBy).toBeTruthy()
      expect(document.getElementById(describedBy!)?.textContent)
        .toBe('Controlled by the agent')
    }

    // Two items rendered above; the guard is type-level alone.
    const secondItem = items[1]
    if (secondItem !== undefined)
      await fireEvent.click(secondItem)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('renders a searchable SelectMenuPanel with sticky top filter and menuitemradio rows for >7 options', () => {
    const manyItems = Array.from({ length: 9 }, (_, i) => ({ label: `Model ${i}`, value: `m${i}` }))
    render(() => (
      <OptionGroupMenuItems
        label="Model"
        items={manyItems}
        testIdPrefix="model"
        current="m0"
        onChange={() => {}}
      />
    ))

    expect(screen.getByTestId('model-filter')).toBeInTheDocument()
    const rows = screen.getAllByRole('menuitemradio')
    expect(rows).toHaveLength(9)
    expect(screen.getByTestId('model-m0')).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('model-m0')).toHaveAttribute('data-selected', 'true')
  })

  it('fires onChange from the searchable SelectMenuPanel', async () => {
    const manyItems = Array.from({ length: 9 }, (_, i) => ({ label: `Model ${i}`, value: `m${i}` }))
    const onChange = vi.fn()
    render(() => (
      <OptionGroupMenuItems
        label="Model"
        items={manyItems}
        testIdPrefix="model"
        current="m0"
        onChange={onChange}
      />
    ))

    await fireEvent.click(screen.getByTestId('model-m3'))
    expect(onChange).toHaveBeenCalledWith('m3')
  })

  it('wraps a radio item in a Tooltip only when the option has description text', () => {
    // Same reason the filterable rows do: a Tooltip mounts its wrapper and its
    // listeners even with nothing to show, and most option values carry no
    // description.
    render(() => (
      <OptionGroupMenuItems
        label="Effort"
        items={[
          { label: 'High', value: 'high', tooltip: 'Comprehensive' },
          { label: 'Low', value: 'low' },
        ]}
        testIdPrefix="effort"
        current="high"
        onChange={() => {}}
      />
    ))

    const withTip = screen.getByTestId('effort-high').parentElement!
    expect(withTip.tagName).toBe('SPAN')
    expect((withTip as HTMLElement).style.display).toBe('contents')
    expect(screen.getByTestId('effort-low').parentElement!.tagName).not.toBe('SPAN')
  })

  it('shows the current value, not the group label, when disabled with >7 options', () => {
    const manyItems = Array.from({ length: 9 }, (_, i) => ({ label: `Model ${i}`, value: `m${i}` }))
    render(() => (
      <OptionGroupMenuItems
        label="Model"
        items={manyItems}
        testIdPrefix="model"
        current="m3"
        onChange={() => {}}
        disabled
        disabledReason="Controlled by the agent"
      />
    ))

    // No filter input; a read-only span that shows the selection. Showing only the
    // group label ("Model") would leave the user no way to see which model the
    // agent runs, since the list itself is not offered.
    expect(screen.queryByTestId('model-filter')).toBeNull()
    const readOnly = screen.getByText('Model 3')
    expect(readOnly.tagName).toBe('SPAN')
    // The reason rides a <Tooltip>, not a bare `title`. A <span> takes pointer
    // events, so the OS tooltip is not the only route -- and it ignores the app's
    // theme, waits on a browser delay, and never appears on touch.
    expect(readOnly).not.toHaveAttribute('title')
    const tip = readOnly.parentElement!
    expect(tip.tagName).toBe('SPAN')
    expect((tip as HTMLElement).style.display).toBe('contents')
  })

  it('falls back to the group label when the current value is not in the list', () => {
    const manyItems = Array.from({ length: 9 }, (_, i) => ({ label: `Model ${i}`, value: `m${i}` }))
    render(() => (
      <OptionGroupMenuItems
        label="Model"
        items={manyItems}
        testIdPrefix="model"
        current="gone"
        onChange={() => {}}
        disabled
        disabledReason="Controlled by the agent"
      />
    ))

    const readOnly = screen.getByText('Model')
    expect(readOnly).not.toHaveAttribute('title')
    expect(readOnly.parentElement!.style.display).toBe('contents')
  })
})
