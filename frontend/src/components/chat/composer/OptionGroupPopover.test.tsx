import type { AvailableOptionGroup } from '~/generated/proto/leapmux/v1/agent_pb'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { resolvedCurrent } from '~/components/chat/settingsGroups'
import { MAX_DRAWN_OPTIONS } from '~/components/common/SelectMenu'
import { reasonOf } from '~/test-support/tooltipReason'
import { OptionGroupPopover } from './OptionGroupPopover'

// A spy that passes each call through, so a case can count how often the popover resolves its current value.
vi.mock('~/components/chat/settingsGroups', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/chat/settingsGroups')>()
  return {
    ...actual,
    resolvedCurrent: vi.fn(actual.resolvedCurrent),
  }
})

function group(overrides: Partial<Omit<AvailableOptionGroup, 'options'>> & { options: { id: string, name?: string, description?: string }[] }): AvailableOptionGroup {
  return {
    id: 'model',
    label: 'Model',
    mutable: true,
    defaultValue: '',
    currentValue: '',
    order: 0,
    ...overrides,
  } as unknown as AvailableOptionGroup
}

function renderPopover(opts: {
  groups?: AvailableOptionGroup[]
  values?: Record<string, string>
  disabled?: boolean
  popoverTestId?: string
} = {}) {
  const onChange = vi.fn()
  render(() => (
    <OptionGroupPopover
      groupId="model"
      optionGroups={opts.groups ?? [
        group({
          options: [
            { id: 'opus', name: 'Opus' },
            { id: 'sonnet', name: 'Sonnet' },
          ],
          currentValue: 'opus',
        }),
      ]}
      optionValues={opts.values ?? {}}
      onChange={onChange}
      {...(opts.disabled
        ? { disabledReason: 'This subagent doesn\'t accept messages.' }
        : {})}
      {...(opts.popoverTestId === undefined
        ? {}
        : { popoverTestId: opts.popoverTestId })}
      trigger={(triggerProps, view) => (
        <button data-testid="trigger" {...triggerProps}>
          {view.currentLabel || view.label}
          {view.mutable ? '' : ' (locked)'}
        </button>
      )}
    />
  ))
  const trigger = screen.getByTestId('trigger')
  // OPENED, because the items mount only while the popover is open: the
  // enclosing menu's roving focus queries `[role=menuitem]` over its whole
  // subtree, so a closed submenu's items would be phantom ArrowDown stops.
  // `vitest.setup.ts` stubs `showPopover` and dispatches `toggle`, which is
  // what drives that gate.
  fireEvent.click(trigger)
  return { onChange, trigger }
}

// The options live inside a `popover` <menu>, which stays inaccessible to a
// plain role query even while open, because jsdom stubs the Popover API. Role
// queries therefore pass `hidden: true`; the roles themselves are the point of
// the assertions.
describe('OptionGroupPopover', () => {
  it('shows the resolved current option in the trigger view', () => {
    const { trigger } = renderPopover()
    expect(trigger).toHaveTextContent('Opus')
  })

  it('prefers the optimistic value over the catalog current value', () => {
    const { trigger } = renderPopover({
      values: { model: 'sonnet' },
    })
    expect(trigger).toHaveTextContent('Sonnet')
  })

  it('clamps a current value the group no longer offers to the group default', () => {
    // The optimistic-switch case: an effort tier left over from the previous
    // model. The trigger and the checked radio must agree on the clamped value.
    const { trigger } = renderPopover({
      groups: [
        group({
          options: [
            { id: 'opus', name: 'Opus' },
          ],
          currentValue: 'gone',
          defaultValue: 'opus',
        }),
      ],
    })
    expect(trigger).toHaveTextContent('Opus')
    expect(screen.getByRole('menuitemradio', { name: /Opus/, hidden: true })).toHaveAttribute('aria-checked', 'true')
  })

  it('labels an effort that nobody chose as configured, and selects no option', () => {
    // The agent's own configuration decides an absent effort. Neither Auto nor the
    // group's default may look selected, or the user could not choose Auto.
    const effort = group({
      id: 'effort',
      label: 'Effort',
      defaultValue: 'high',
      options: [
        { id: 'auto', name: 'Auto' },
        { id: 'high', name: 'High' },
      ],
    })
    render(() => (
      <OptionGroupPopover
        groupId="effort"
        optionGroups={[effort]}
        optionValues={{}}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))
    const trigger = screen.getByTestId('trigger')
    expect(trigger).toHaveTextContent('Configured')
    fireEvent.click(trigger)
    for (const name of [/Auto/, /High/])
      expect(screen.getByRole('menuitemradio', { name, hidden: true })).toHaveAttribute('aria-checked', 'false')
  })

  it('labels an effort that nobody chose with the level that its configuration runs, and selects no option', () => {
    // The agent reports that level as the observed value. It is no choice, so no option
    // looks selected, and the Worker never stores it.
    const effort = group({
      id: 'effort',
      label: 'Effort',
      observedValue: 'high',
      options: [
        { id: 'auto', name: 'Auto' },
        { id: 'high', name: 'High' },
      ],
    })
    render(() => (
      <OptionGroupPopover
        groupId="effort"
        optionGroups={[effort]}
        optionValues={{}}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))
    const trigger = screen.getByTestId('trigger')
    expect(trigger).toHaveTextContent('High (configured)')
    fireEvent.click(trigger)
    for (const name of [/Auto/, /High/])
      expect(screen.getByRole('menuitemradio', { name, hidden: true })).toHaveAttribute('aria-checked', 'false')
  })

  it('labels any group whose level nobody chose with the observed level, whatever its id', () => {
    // An ACP provider's effort axis can use its own id, such as Devin's thought_level.
    const thinking = group({
      id: 'thinking_effort',
      label: 'Thinking',
      observedValue: 'high',
      options: [
        { id: 'low', name: 'Low' },
        { id: 'high', name: 'High' },
      ],
    })
    render(() => (
      <OptionGroupPopover
        groupId="thinking_effort"
        optionGroups={[thinking]}
        optionValues={{}}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))
    expect(screen.getByTestId('trigger')).toHaveTextContent('High (configured)')
  })

  it('labels a chosen effort by its option, never by an observed value', () => {
    const effort = group({
      id: 'effort',
      label: 'Effort',
      currentValue: 'auto',
      observedValue: 'high',
      options: [
        { id: 'auto', name: 'Auto' },
        { id: 'high', name: 'High' },
      ],
    })
    render(() => (
      <OptionGroupPopover
        groupId="effort"
        optionGroups={[effort]}
        optionValues={{}}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))
    expect(screen.getByTestId('trigger')).toHaveTextContent(/^Auto$/)
  })

  it('dispatches the selected value keyed by group id', async () => {
    const { onChange } = renderPopover()
    await fireEvent.click(screen.getByTestId('model-sonnet'))
    expect(onChange).toHaveBeenCalledWith({
      sets: { model: 'sonnet' },
    })
  })

  it('does not dispatch for an agent-controlled group, and says so', async () => {
    const { onChange, trigger } = renderPopover({
      groups: [
        group({
          mutable: false,
          options: [
            { id: 'opus', name: 'Opus' },
            { id: 'sonnet', name: 'Sonnet' },
          ],
          currentValue: 'opus',
        }),
      ],
    })
    expect(trigger).toHaveTextContent('(locked)')
    const item = screen.getByTestId('model-sonnet')
    expect(item).toBeDisabled()
    expect(reasonOf(item)).toBe('This setting is controlled by the agent')
    await fireEvent.click(item)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('shows the provider\'s own reason for a group it states one for', () => {
    renderPopover({
      groups: [
        group({
          mutable: false,
          options: [
            { id: 'opus', name: 'Opus' },
          ],
          currentValue: 'opus',
          readOnlyReason: 'Start a new session for another model.',
        }),
      ],
    })
    expect(reasonOf(screen.getByTestId('model-opus'))).toBe('Start a new session for another model.')
  })

  it('shows the generic reason for a group whose stated reason is empty', () => {
    // An empty string is what the wire holds for a provider that states no reason,
    // because proto3 sends no absent string. It must not blank the tooltip.
    renderPopover({
      groups: [
        group({
          mutable: false,
          options: [
            { id: 'opus', name: 'Opus' },
          ],
          currentValue: 'opus',
          readOnlyReason: '',
        }),
      ],
    })
    expect(reasonOf(screen.getByTestId('model-opus'))).toBe('This setting is controlled by the agent')
  })

  it('shows the caller\'s reason over the provider\'s own reason', () => {
    // The composer accepts no input at all, which is the reason that applies to
    // every group, so it wins over the reason one group states.
    renderPopover({
      groups: [
        group({
          mutable: false,
          options: [
            { id: 'opus', name: 'Opus' },
          ],
          currentValue: 'opus',
          readOnlyReason: 'Start a new session for another model.',
        }),
      ],
      disabled: true,
    })
    expect(reasonOf(screen.getByTestId('model-opus'))).toBe('This subagent doesn\'t accept messages.')
  })

  it('ignores a stated reason for a group the reader can change', async () => {
    const { onChange } = renderPopover({
      groups: [
        group({
          mutable: true,
          options: [
            { id: 'opus', name: 'Opus' },
            { id: 'sonnet', name: 'Sonnet' },
          ],
          currentValue: 'opus',
          readOnlyReason: 'Start a new session for another model.',
        }),
      ],
    })
    const item = screen.getByTestId('model-sonnet')
    expect(item).not.toBeDisabled()
    expect(item).not.toHaveAttribute('aria-describedby')
    await fireEvent.click(item)
    expect(onChange).toHaveBeenCalledWith({
      sets: { model: 'sonnet' },
    })
  })

  it('does not dispatch when the composer itself is disabled, and shows the CALLER\'s reason', async () => {
    // A non-steerable subagent: the group is mutable, but the composer accepts
    // no input, so a settings RPC must not leave the client. The sentence is the
    // caller's, not this component's -- the `[+]` menu's attach item and the
    // editor's placeholder show the same one, and inventing a second wording here
    // made one open menu disagree with itself.
    const { onChange } = renderPopover({ disabled: true })
    const item = screen.getByTestId('model-sonnet')
    expect(item).toBeDisabled()
    expect(reasonOf(item)).toBe('This subagent doesn\'t accept messages.')
    await fireEvent.click(item)
    expect(onChange).not.toHaveBeenCalled()
  })

  it('renders nothing selectable, and an empty view, for an absent group', () => {
    const { trigger } = renderPopover({ groups: [] })
    expect(trigger).toHaveTextContent('model')
    expect(screen.queryByRole('menuitemradio', { hidden: true })).toBeNull()
  })

  it('switches to a searchable menu past the searchable threshold while keeping menuitemradio roles', () => {
    const many = Array.from({ length: 8 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    renderPopover({
      groups: [
        group({ options: many, currentValue: 'm0' }),
      ],
    })
    expect(screen.getByTestId('model-filter')).toBeInTheDocument()
    expect(screen.getAllByRole('menuitemradio', { hidden: true })).toHaveLength(8)
  })

  it('keeps radio items at exactly the threshold', () => {
    const seven = Array.from({ length: 7 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    renderPopover({
      groups: [
        group({ options: seven, currentValue: 'm0' }),
      ],
    })
    expect(screen.queryByTestId('model-filter')).toBeNull()
    expect(screen.getAllByRole('menuitemradio', { hidden: true })).toHaveLength(7)
  })

  it('gives the menu the group name, so its items announce which axis they set', () => {
    // A bare menu of menuitemradio children carries no accessible name, and
    // the values alone ("default", "plan") do not say what they configure.
    renderPopover({ popoverTestId: 'model-popover' })
    const popover = screen.getByTestId('model-popover')
    expect(popover).not.toHaveAttribute('aria-label')
    expect(within(popover).getByRole('menu', { hidden: true })).toHaveAttribute('aria-label', 'Model')
  })

  it('keeps each option row\'s DOM stable across a catalog re-broadcast', async () => {
    // The worker re-broadcasts the WHOLE option catalog on every status push, so
    // the same group arrives as a fresh object with the same ids many times
    // during a settle. If a push rebuilds the rows, one lands between the user's
    // pointerdown and their click and the pick is lost -- the model picker goes
    // effectively unclickable under load.
    //
    // The `items` memo's value comparator hands back the previous array whenever
    // option ids and labels are unchanged, so `<For>` inside `SelectMenuPanel`
    // reuses every row DOM node across broadcasts. This test asserts the
    // OUTCOME directly so it catches any regression that rebuilds rows.
    const options = [
      { id: 'opus', name: 'Opus' },
      { id: 'sonnet', name: 'Sonnet' },
    ]
    const [groups, setGroups] = createSignal([
      group({ options, currentValue: 'opus' }),
    ])
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={() => {}}
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    fireEvent.click(screen.getByTestId('trigger'))
    const before = screen.getByTestId('model-sonnet')
    // Fresh objects, identical values -- exactly what a status push delivers.
    setGroups([
      group({
        options: options.map(o => ({ ...o })),
        currentValue: 'opus',
      }),
    ])
    await Promise.resolve()

    expect(screen.getByTestId('model-sonnet')).toBe(before)
  })

  it('holds the option list still while the popover is open', async () => {
    // A push can change the SET of options, not only their objects: the worker
    // inserts the CLI's resolved model at its canonical slot, and the live CLI
    // catalog replaces the static fallback wholesale shortly after an agent
    // starts. An insert ABOVE the row that the user aims at slides that row down
    // by its own height between the hit test and the click, and the option that
    // took its place is what gets applied -- a click on "Opus (1M context)"
    // launched Fable 5, the row directly above it.
    const [groups, setGroups] = createSignal([
      group({
        options: [
          { id: 'opus[1m]', name: 'Opus (1M context)' },
          { id: 'sonnet', name: 'Sonnet' },
        ],
        currentValue: 'sonnet',
      }),
    ])
    const onChange = vi.fn()
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={onChange}
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))

    const rowIds = () => screen.getAllByRole('menuitemradio', { hidden: true })
      .map(el => el.getAttribute('data-testid'))
    expect(rowIds()).toEqual(['model-opus[1m]', 'model-sonnet'])

    // The push that moves the rows: a model lands ABOVE the two already listed.
    const withFable = [
      { id: 'fable[1m]', name: 'Fable 5' },
      { id: 'opus[1m]', name: 'Opus (1M context)' },
      { id: 'sonnet', name: 'Sonnet' },
    ]
    setGroups([
      group({ options: withFable, currentValue: 'sonnet' }),
    ])
    await Promise.resolve()

    // Still the list the user opened, in the order they saw it.
    expect(rowIds()).toEqual(['model-opus[1m]', 'model-sonnet'])
    // And the row still dispatches the value it shows.
    await fireEvent.click(screen.getByTestId('model-opus[1m]'))
    expect(onChange).toHaveBeenCalledWith({
      sets: { model: 'opus[1m]' },
    })

    // Closing releases the freeze: the next open shows the new model.
    await fireEvent.click(screen.getByTestId('trigger'))
    await Promise.resolve()
    expect(rowIds()).toEqual(['model-fable[1m]', 'model-opus[1m]', 'model-sonnet'])
  })

  /**
   * The other half of the freeze. Holding the list still stops a row sliding
   * under the pointer, but the same push that ADDS an option can REMOVE one --
   * the live CLI catalog replaces the static fallback wholesale, so a fallback
   * model it does not carry disappears. The frozen row for it is still rendered
   * and still wired, and applying it would relaunch the agent on an id the
   * provider rejects: the failure the freeze exists to prevent, from the other
   * direction.
   */
  it('does not apply a frozen option the live catalog withdrew', async () => {
    const [groups, setGroups] = createSignal([
      group({
        options: [
          { id: 'legacy', name: 'Legacy' },
          { id: 'sonnet', name: 'Sonnet' },
        ],
        currentValue: 'sonnet',
      }),
    ])
    const onChange = vi.fn()
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={onChange}
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    expect(screen.getByTestId('model-legacy')).toBeInTheDocument()

    // The live catalog lands and does not carry `legacy`.
    setGroups([
      group({
        options: [
          { id: 'sonnet', name: 'Sonnet' },
        ],
        currentValue: 'sonnet',
      }),
    ])
    await Promise.resolve()

    // The frozen row is still on screen -- that is what the freeze does.
    await fireEvent.click(screen.getByTestId('model-legacy'))
    expect(onChange, 'a withdrawn option relaunches nothing').not.toHaveBeenCalled()

    // Picking dismisses the popover, and the rows mount only while it is open,
    // so the second pick reopens first -- which is the sequence the user
    // performs too.
    await fireEvent.click(screen.getByTestId('trigger'))
    // ...while a row the catalog still offers applies as usual.
    await fireEvent.click(screen.getByTestId('model-sonnet'))
    expect(onChange).toHaveBeenCalledWith({
      sets: { model: 'sonnet' },
    })
  })

  it('fills an empty list that opened before its catalog arrived', async () => {
    // The freeze holds a list STILL; it must not hold a list EMPTY. A group whose
    // options did not land yet has nothing to keep in place, and freezing on
    // the empty list would leave the menu blank until the user closed it again.
    const [groups, setGroups] = createSignal([
      group({ options: [] }),
    ])
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={() => {}}
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    expect(screen.queryByRole('menuitemradio', { hidden: true })).toBeNull()

    setGroups([
      group({
        options: [
          { id: 'sonnet', name: 'Sonnet' },
        ],
        currentValue: 'sonnet',
      }),
    ])
    await Promise.resolve()

    expect(screen.getByTestId('model-sonnet')).toBeInTheDocument()
  })

  // A catalog can offer hundreds of models. Each row reads the current value to mark itself selected, so a resolution per read
  // scanned the whole catalog once for each row: a stall of seconds on each status push.
  it('resolves the current value once per change, not once per option row', async () => {
    const options = Array.from({ length: 400 }, (_, index) => ({ id: `model-${index}`, name: `Model ${index}` }))
    const [values, setValues] = createSignal<Record<string, string>>({ model: 'model-0' })
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={[
          group({ options, currentValue: 'model-0' }),
        ]}
        optionValues={values()}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))
    await fireEvent.click(screen.getByTestId('trigger'))
    expect(screen.getAllByRole('menuitemradio', { hidden: true }).length).toBeLessThanOrEqual(MAX_DRAWN_OPTIONS + 1)

    vi.mocked(resolvedCurrent).mockClear()
    setValues({ model: 'model-399' })
    await Promise.resolve()

    expect(screen.getByTestId('trigger')).toHaveTextContent('Model 399')
    expect(screen.getByTestId('model-model-399')).toHaveAttribute('aria-checked', 'true')
    expect(vi.mocked(resolvedCurrent).mock.calls.length).toBeLessThanOrEqual(1)
  })

  it('keeps the trigger label live while the list is frozen', async () => {
    // Only the MENU freezes. The chip is what the user reads to see which model
    // the agent runs, so a settled value that arrives while the menu is open has to
    // reach it -- freezing the label would leave the chip contradicting the
    // agent for as long as the menu stayed open.
    const [groups, setGroups] = createSignal([
      group({
        options: [
          { id: 'sonnet', name: 'Sonnet' },
        ],
        currentValue: 'sonnet',
      }),
    ])
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={() => {}}
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    expect(screen.getByTestId('trigger')).toHaveTextContent('Sonnet')

    setGroups([
      group({
        options: [
          { id: 'sonnet', name: 'Sonnet' },
          { id: 'opus[1m]', name: 'Opus (1M context)' },
        ],
        currentValue: 'opus[1m]',
      }),
    ])
    await Promise.resolve()

    expect(screen.getByTestId('trigger')).toHaveTextContent('Opus (1M context)')
    // ...and the frozen menu still shows the rows the user opened.
    expect(screen.queryByTestId('model-opus[1m]')).toBeNull()
  })

  it('closes a searchable popover without firing onChange when clicking a withdrawn frozen option', async () => {
    const initialOptions = Array.from({ length: 10 }, (_, i) => ({
      id: `model-${i}`,
      name: `Model ${i}`,
    }))
    const [groups, setGroups] = createSignal([
      group({ options: initialOptions, currentValue: 'model-0' }),
    ])
    const onChange = vi.fn()
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={onChange}
        popoverTestId="model-popover"
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    const popover = screen.getByTestId('model-popover')
    expect(popover.matches(':popover-open')).toBe(true)

    // Replace catalog while open, withdrawing model-9.
    setGroups([
      group({
        options: initialOptions.slice(0, 9),
        currentValue: 'model-0',
      }),
    ])
    await Promise.resolve()

    // Clicking the frozen withdrawn option must not apply it and must close the popover.
    await fireEvent.click(screen.getByTestId('model-model-9'))
    expect(onChange).not.toHaveBeenCalled()
    expect(popover.matches(':popover-open')).toBe(false)
  })

  it('keeps the popover open and trigger DOM stable when catalog size crosses the filter threshold or currentLabel updates', async () => {
    const seven = Array.from({ length: 7 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    const eight = [
      ...seven,
      { id: 'm7', name: 'Model 7' },
    ]
    const [groups, setGroups] = createSignal([
      group({ options: seven, currentValue: 'm0' }),
    ])
    const [disabledReason, setDisabledReason] = createSignal<string | undefined>(undefined)
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={groups()}
        optionValues={{}}
        onChange={() => {}}
        disabledReason={disabledReason()}
        popoverTestId="model-popover"
        trigger={(triggerProps, view) => (
          <button data-testid="trigger" {...triggerProps}>{view.currentLabel}</button>
        )}
      />
    ))

    const triggerBefore = screen.getByTestId('trigger')
    await fireEvent.click(triggerBefore)
    const popoverBefore = screen.getByTestId('model-popover')
    expect(popoverBefore.matches(':popover-open')).toBe(true)

    // Growing past the filter threshold and toggling disabledReason must not remount the open popover or trigger.
    setGroups([
      group({ options: eight, currentValue: 'm1' }),
    ])
    setDisabledReason('Agent is busy')
    await Promise.resolve()

    expect(screen.getByTestId('trigger')).toBe(triggerBefore)
    expect(triggerBefore).toHaveTextContent('Model 1')
    expect(screen.getByTestId('model-popover')).toBe(popoverBefore)
    expect(popoverBefore.matches(':popover-open')).toBe(true)
  })

  it('renders the read-only searchable fallback inside a styled empty block', async () => {
    const ten = Array.from({ length: 10 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    render(() => (
      <OptionGroupPopover
        groupId="model"
        optionGroups={[
          group({ options: ten, currentValue: 'm2', mutable: false }),
        ]}
        optionValues={{}}
        popoverTestId="model-popover"
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    const fallback = screen.getByText('Model 2')
    expect(fallback.tagName).toBe('DIV')
    expect(fallback.className).not.toBe('')
    expect(fallback).not.toHaveAttribute('title')
    expect(fallback.parentElement!.style.display).toBe('contents')
  })

  it('falls back to the group label when disabled with >7 options and current is absent from the list', async () => {
    const ten = Array.from({ length: 10 }, (_, i) => ({ id: `m${i}`, name: `Model ${i}` }))
    render(() => (
      <OptionGroupPopover
        groupId="customAxis"
        optionGroups={[
          group({
            id: 'customAxis',
            label: 'Reasoning',
            options: ten,
            currentValue: 'gone',
            defaultValue: '',
            mutable: false,
          }),
        ]}
        optionValues={{}}
        popoverTestId="axis-popover"
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    await fireEvent.click(screen.getByTestId('trigger'))
    const fallback = screen.getByText('Reasoning')
    expect(fallback.tagName).toBe('DIV')
    expect(fallback).not.toHaveAttribute('title')
    expect(fallback.parentElement!.style.display).toBe('contents')
  })

  it('wraps a radio option in a Tooltip only when it has description text', () => {
    render(() => (
      <OptionGroupPopover
        groupId="effort"
        optionGroups={[
          group({
            id: 'effort',
            label: 'Effort',
            currentValue: 'high',
            options: [
              { id: 'high', name: 'High', description: 'Comprehensive' },
              { id: 'low', name: 'Low' },
            ],
          }),
        ]}
        optionValues={{}}
        trigger={triggerProps => <button data-testid="trigger" {...triggerProps} />}
      />
    ))

    const withTip = screen.getByTestId('effort-high').parentElement!
    expect(withTip.tagName).toBe('SPAN')
    expect((withTip as HTMLElement).style.display).toBe('contents')
    expect(screen.getByTestId('effort-low').parentElement!.tagName).not.toBe('SPAN')
  })
})
