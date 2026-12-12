import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped } from '~/test-support/clipStub'
import { menuOptionLabels, menuOptions, menuOptionValues, menuTrigger, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { limitDrawnOptions, LoadingMenu, MAX_DRAWN_OPTIONS } from './LoadingMenu'

afterEach(() => {
  cleanup()
})

const MENU = 'test-menu'

function renderMenu(overrides: Partial<Parameters<typeof LoadingMenu>[0]> = {}) {
  const onChange = vi.fn()
  const props = {
    'ariaLabel': 'Thing',
    'value': '',
    onChange,
    'isEmpty': false,
    'emptyLabel': 'No things',
    'options': [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
    ],
    'data-testid': MENU,
    ...overrides,
  }
  const result = render(() => <LoadingMenu {...props} />)
  return { onChange, unmount: result.unmount }
}

// The component that replaced `LoadingSelect`. Its predecessor needed an effect
// to re-apply `value` whenever the option children were swapped, because a
// `<select>` keeps its selection in `selectedIndex` -- browser state that the
// caller could not see. These cases pin that the replacement has no such state
// to fall out of step.
describe('the one-of-N menu (LoadingMenu)', () => {
  it('checks the option the value names, and only it', () => {
    renderMenu({ value: 'b' })
    openMenu(MENU)
    const items = within(screen.getByTestId(MENU)).getAllByRole('menuitemradio', { hidden: true })
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['false', 'true'])
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('follows the value across an option-list swap, with no effect to do it', () => {
    // The bug `LoadingSelect`'s createEffect existed for: a list that arrives
    // AFTER the caller seeded `value` left a `<select>` showing option zero.
    const { unmount } = renderMenu({ value: 'b', options: [] })
    expect(menuTriggerText(MENU)).toContain('No things')
    unmount()

    renderMenu({ value: 'b' })
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('shows the loading label and refuses interaction while loading', () => {
    renderMenu({ loadingLabel: 'Loading things...' })
    expect(menuTriggerText(MENU)).toContain('Loading things...')
    expect(menuTrigger(MENU)).toBeDisabled()
  })

  // The empty state is DERIVED from the options, so a caller cannot declare a
  // list empty while handing over entries, nor hand over none and claim
  // otherwise. `BranchSelect` did the first: it injected its own prompt row.
  it('shows the empty label and refuses interaction with nothing to pick', () => {
    renderMenu({ options: [] })
    expect(menuTriggerText(MENU)).toContain('No things')
    expect(menuTrigger(MENU)).toBeDisabled()
  })

  it('combines the caller disable with its own', () => {
    // The correlation callers used to repeat; the component owns it so no
    // caller can forget the loading half.
    renderMenu({ disabled: true })
    expect(menuTrigger(MENU)).toBeDisabled()
  })

  it('accepts a fresh choice after the caller re-enables an open menu', () => {
    const [disabled, setDisabled] = createSignal(false)
    const onChange = vi.fn()
    render(() => (
      <LoadingMenu
        ariaLabel="Thing"
        value="a"
        onChange={onChange}
        disabled={disabled()}
        emptyLabel="No things"
        options={[
          { value: 'a', label: 'Alpha' },
          { value: 'b', label: 'Beta' },
        ]}
        data-testid={MENU}
      />
    ))
    openMenu(MENU)
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
    setDisabled(true)
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'false')
    pickMenuValue(MENU, 'b')
    expect(onChange).not.toHaveBeenCalled()

    setDisabled(false)
    expect(menuTrigger(MENU)).toBeEnabled()
    openMenu(MENU)
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
    pickMenuValue(MENU, 'b')
    expect(onChange).toHaveBeenCalledExactlyOnceWith('b')
  })

  it('shows the placeholder when no choice has been made yet', () => {
    // A menu has no empty `<option>` to hold a prompt, so it lives on the
    // trigger. Without this a fresh dialog reads as though nothing exists.
    renderMenu({ value: '', placeholder: 'Pick a thing...' })
    expect(menuTriggerText(MENU)).toContain('Pick a thing...')
  })

  it('falls back to the empty label when the value is empty and no placeholder is given', () => {
    renderMenu({ value: '' })
    expect(menuTriggerText(MENU)).toContain('No things')
  })

  it('shows the raw value when it matches no option, never the empty label', () => {
    // A value outside the list is its own state and is NOT an empty list. The
    // empty label states the opposite of what the user can see -- "No things"
    // above a populated menu -- and the raw value is what they need in order to
    // repair the setting. This is reachable whenever a stored choice outlives
    // its option: a worker that goes offline, a shell that is uninstalled, an
    // enum whose schema dropped a member.
    renderMenu({ value: 'gone' })
    expect(menuTriggerText(MENU)).toContain('gone')
    expect(menuTriggerText(MENU)).not.toContain('No things')
  })

  // The predecessor gated its children behind a `<Switch>`, so a stale list was
  // never mounted while loading. Two regression tests covered it and both went
  // with the deleted component.
  //
  // This matters because the guard is not the trigger's `disabled`: a fetcher
  // keeps the previous entries until its next success, `DropdownMenu` renders
  // children eagerly, and the item rows take no `disabled` of their own -- so a
  // refresh fired while the popover is already OPEN (F5 and $mod+r carry no
  // `when` clause) left the user picking a branch from the repository that was
  // replaced. Disabling the trigger cannot help once the popover is showing.
  //
  // The rows mount at the first open, so the menu must be OPEN when the load
  // starts: a menu that renders while loading has a disabled trigger, nothing can
  // open it, and it would hold no row whatever the guard did.
  it('removes the rows of an open menu once it starts loading', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <LoadingMenu
        ariaLabel="Thing"
        value=""
        onChange={() => {}}
        emptyLabel="No things"
        {...(loading()
          ? { loadingLabel: 'Loading things...' }
          : {})}
        options={[
          { value: 'a', label: 'Alpha' },
          { value: 'b', label: 'Beta' },
        ]}
        data-testid={MENU}
      />
    ))
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta'])
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')

    setLoading(true)

    // `hidden: true` in the query, so a stale row would count even in a closed popover.
    expect(within(screen.getByTestId(MENU)).queryAllByRole('menuitemradio', { hidden: true })).toHaveLength(0)
    expect(within(screen.getByTestId(MENU)).getByText('Loading things...')).toBeInTheDocument()
    expect(menuTriggerText(MENU)).toContain('Loading things...')
  })

  it('does NOT render options while the list is empty', () => {
    renderMenu({ options: [] })
    expect(menuOptions(MENU)).toEqual([])
  })

  // A filter that matches nothing is not an empty menu. Disabling the trigger
  // under the user's own query would trap them with no way to clear it.
  it('stays enabled when the FILTER empties the list, not the options', () => {
    renderMenu({ filter: true, value: 'b' })
    fireEvent.input(screen.getByTestId('loading-menu-filter'), {
      target: { value: 'no-such-option' },
    })
    expect(menuOptions(MENU)).toEqual([])
    expect(menuTrigger(MENU)).not.toBeDisabled()
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('renders the options again once loading finishes', () => {
    // The teardown must be temporary: the list returns when the fetch lands.
    renderMenu({})
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta'])
  })

  // Presence of the label IS the loading state, so the two mistakes the old
  // `loading` + `loadingLabel` pair allowed -- a flag with no label (an empty
  // trigger) and a label behind a literal `false` flag (dead text) -- are no
  // longer writable.
  it('is loading exactly while a loading label is given', () => {
    const { unmount } = renderMenu({ loadingLabel: 'Fetching...' })
    expect(menuTriggerText(MENU)).toContain('Fetching...')
    expect(menuTrigger(MENU)).toBeDisabled()
    expect(menuOptions(MENU)).toEqual([])
    unmount()

    renderMenu({})
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta'])
    expect(menuTrigger(MENU)).not.toBeDisabled()
  })

  it('commits the picked value', () => {
    const { onChange } = renderMenu({ value: 'a' })
    pickMenuValue(MENU, 'b')
    expect(onChange).toHaveBeenCalledWith('b')
  })

  it('heads a group whenever it changes, and only then', () => {
    // `<optgroup label>` became a heading drawn on the boundary, so a run of
    // entries in one group is headed once rather than per item.
    renderMenu({
      options: [
        { value: 'a', label: 'Alpha', group: 'Local' },
        { value: 'b', label: 'Beta', group: 'Local' },
        { value: 'c', label: 'Gamma', group: 'Remote' },
      ],
    })
    openMenu(MENU)
    const popover = screen.getByTestId(MENU)
    expect(within(popover).getAllByText('Local')).toHaveLength(1)
    expect(within(popover).getAllByText('Remote')).toHaveLength(1)
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta', 'Gamma'])
  })

  describe('filter', () => {
    const many = [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
      { value: 'ab', label: 'Alphabet' },
    ]

    it('is absent unless asked for', () => {
      // A bounded list gets no filter: five entries do not need one, and an
      // unasked-for text box in a menu is noise.
      renderMenu({ options: many })
      expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
    })

    it('narrows the list, matching without regard to case', () => {
      renderMenu({ options: many, filter: true })
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'ALPHA' },
      })
      expect(menuOptions(MENU)).toEqual(['Alpha', 'Alphabet'])
    })

    it('says so rather than showing an empty menu', () => {
      renderMenu({ options: many, filter: true })
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'zzz' },
      })
      expect(menuOptions(MENU)).toEqual([])
      expect(screen.getByText('No matches')).toBeInTheDocument()
    })

    it('commits a value picked out of a filtered list', () => {
      const { onChange } = renderMenu({ options: many, filter: true })
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'bet' },
      })
      pickMenuValue(MENU, 'ab')
      expect(onChange).toHaveBeenCalledWith('ab')
    })
  })

  describe('row limit', () => {
    /** `count` options, `opt-0` to `opt-<count - 1>`. */
    function options(count: number) {
      return Array.from({ length: count }, (_, i) => ({ value: `opt-${i}`, label: `Option ${i}` }))
    }

    it('mounts every row of a filtered list at the limit, with no note', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS),
        filter: true,
      })

      expect(menuOptionValues(MENU)).toHaveLength(MAX_DRAWN_OPTIONS)
      expect(screen.queryByTestId('loading-menu-more')).toBeNull()
    })

    it('mounts the first rows of a longer filtered list, and says how many it leaves out', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })

      const values = menuOptionValues(MENU)
      expect(values).toHaveLength(MAX_DRAWN_OPTIONS)
      expect(values.at(-1)).toBe(`opt-${MAX_DRAWN_OPTIONS - 1}`)
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('5 more options are not shown. Type to filter the list.')
    })

    it('states one left-out option in the singular', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 1),
        filter: true,
      })
      openMenu(MENU)

      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('1 more option is not shown.')
    })

    it('finds a row past the limit through the filter', () => {
      const { onChange } = renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })
      openMenu(MENU)
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: `Option ${MAX_DRAWN_OPTIONS + 3}` },
      })

      expect(menuOptionValues(MENU)).toEqual([`opt-${MAX_DRAWN_OPTIONS + 3}`])
      expect(screen.queryByTestId('loading-menu-more')).toBeNull()
      pickMenuValue(MENU, `opt-${MAX_DRAWN_OPTIONS + 3}`)
      expect(onChange).toHaveBeenCalledWith(`opt-${MAX_DRAWN_OPTIONS + 3}`)
    })

    it('keeps a pinned row that the list holds past the limit', () => {
      renderMenu({
        options: [
          ...options(MAX_DRAWN_OPTIONS + 1),
          { value: 'escape', label: 'Enter an ID...', pinned: true },
        ],
        filter: true,
      })

      const values = menuOptionValues(MENU)
      expect(values).toHaveLength(MAX_DRAWN_OPTIONS + 1)
      expect(values.at(-1)).toBe('escape')
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('1 more option is not shown.')
    })

    // The checked row is how the user finds the current choice in the list, and
    // a value past the limit -- the checked-out branch in a large repository --
    // would otherwise leave no row checked until the user typed a query.
    it('keeps the row of the current value that the list holds past the limit', () => {
      const current = `opt-${MAX_DRAWN_OPTIONS + 3}`
      renderMenu({
        value: current,
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })

      const values = menuOptionValues(MENU)
      expect(values).toHaveLength(MAX_DRAWN_OPTIONS + 1)
      expect(values.at(-1)).toBe(current)
      const checked = within(screen.getByTestId(MENU)).getAllByRole('menuitemradio', { hidden: true }).filter(row => row.getAttribute('aria-checked') === 'true')
      expect(checked.map(row => row.getAttribute('data-testid'))).toEqual([`loading-menu-option-${current}`])
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('4 more options are not shown.')
    })

    // Like a pinned row, the row of the current value never counts against the
    // limit, wherever it sits in the list.
    it('draws the row of the current value once, beside the rows that the limit counts', () => {
      renderMenu({
        value: 'opt-3',
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })

      const values = menuOptionValues(MENU)
      expect(values).toHaveLength(MAX_DRAWN_OPTIONS + 1)
      expect(values.filter(value => value === 'opt-3')).toHaveLength(1)
      expect(values.at(-1)).toBe(`opt-${MAX_DRAWN_OPTIONS}`)
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('4 more options are not shown.')
    })

    // The open menu reads the current value again when it changes, so the row of
    // a value that moves past the limit stays drawn, and the row of the old one
    // counts against the limit again.
    it('follows a value that moves past the limit while the menu is open', () => {
      const moved = `opt-${MAX_DRAWN_OPTIONS + 3}`
      const [value, setValue] = createSignal('opt-0')
      render(() => (
        <LoadingMenu
          ariaLabel="Thing"
          value={value()}
          onChange={() => {}}
          emptyLabel="No things"
          options={options(MAX_DRAWN_OPTIONS + 5)}
          filter
          data-testid={MENU}
        />
      ))
      openMenu(MENU)
      const before = menuOptionValues(MENU)
      expect(before).toHaveLength(MAX_DRAWN_OPTIONS + 1)
      expect(before.at(-1)).toBe(`opt-${MAX_DRAWN_OPTIONS}`)
      expect(before).not.toContain(moved)

      setValue(moved)

      const after = menuOptionValues(MENU)
      expect(after).toHaveLength(MAX_DRAWN_OPTIONS + 1)
      expect(after).not.toContain(`opt-${MAX_DRAWN_OPTIONS}`)
      expect(after.at(-1)).toBe(moved)
    })

    it('leaves out the row of the current value when the query does not match it', () => {
      const current = `opt-${MAX_DRAWN_OPTIONS + 3}`
      renderMenu({
        value: current,
        options: [
          ...options(MAX_DRAWN_OPTIONS + 5),
          { value: 'other', label: 'Other' },
        ],
        filter: true,
      })
      openMenu(MENU)
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'Other' },
      })

      expect(menuOptionValues(MENU)).toEqual(['other'])
    })

    // The user who typed a query that still matches too many rows has already
    // done what "Type to filter" asks, so the note asks for a narrower query.
    it('asks for a narrower query when a typed query still matches too many rows', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })
      openMenu(MENU)
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'Option' },
      })

      expect(menuOptionValues(MENU)).toHaveLength(MAX_DRAWN_OPTIONS)
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('5 more options are not shown. Type more to narrow the list.')
    })

    it('asks for a query again once the typed one is cleared', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })
      openMenu(MENU)
      const filter = screen.getByTestId('loading-menu-filter')
      fireEvent.input(filter, {
        target: { value: 'Option' },
      })
      fireEvent.input(filter, {
        target: { value: '  ' },
      })

      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('5 more options are not shown. Type to filter the list.')
    })

    it('mounts every row of a list with no filter box, because nothing else reaches the rest', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: false,
      })

      expect(menuOptionValues(MENU)).toHaveLength(MAX_DRAWN_OPTIONS + 5)
      expect(screen.queryByTestId('loading-menu-more')).toBeNull()
    })
  })

  describe('the detail column', () => {
    const dated = [
      {
        value: 'a',
        label: 'Alpha',
        detail: {
          text: () => '3d ago',
        },
      },
      { value: 'b', label: 'Beta' },
    ]

    // The reason the detail is a slot and not text appended to the label: the
    // label clips, so anything inside it goes with the ellipsis.
    it('draws the detail outside the label, so a clipped label cannot take it', () => {
      renderMenu({ options: dated })
      openMenu(MENU)
      const label = screen.getByTestId('loading-menu-option-a-label')
      expect(label.textContent).toBe('Alpha')
      expect(screen.getByTestId('loading-menu-option-a').textContent).toContain('3d ago')
    })

    it('draws nothing beside a label with no detail', () => {
      renderMenu({ options: dated })
      openMenu(MENU)
      expect(screen.getByTestId('loading-menu-option-b').textContent?.trim()).toBe('Beta')
    })

    // The caller's element wins over its text, and both name the same thing.
    // `SessionSelect` supplies a live `RelativeTime` here.
    it('prefers the caller-rendered detail over its text', () => {
      renderMenu({
        options: [
          {
            value: 'a',
            label: 'Alpha',
            detail: {
              text: () => '3d ago',
              render: () => <em>three days</em>,
            },
          },
        ],
      })
      openMenu(MENU)
      const row = screen.getByTestId('loading-menu-option-a')
      expect(row.querySelector('em')?.textContent).toBe('three days')
      expect(row.textContent).not.toContain('3d ago')
    })

    // A renderer that ran once per row would put one DOM node in two places,
    // and the trigger and the row both draw the detail.
    it('runs the renderer again for the trigger, rather than moving one node', () => {
      const drawDetail = vi.fn(() => <em>three days</em>)
      renderMenu({
        value: 'a',
        options: [
          {
            value: 'a',
            label: 'Alpha',
            detail: {
              text: () => '3d ago',
              render: drawDetail,
            },
          },
        ],
      })
      // ONCE while closed: the trigger is always on screen, and the row
      // mounts at the open that reveals it.
      expect(drawDetail).toHaveBeenCalledTimes(1)
      openMenu(MENU)
      // Twice: the row and the trigger. Once would mean one DOM node asked to
      // sit in two places, and it would appear in whichever drew it last.
      expect(drawDetail).toHaveBeenCalledTimes(2)
      expect(menuTrigger(MENU).querySelector('em')?.textContent).toBe('three days')
      expect(screen.getByTestId('loading-menu-option-a').querySelector('em')?.textContent).toBe('three days')
    })

    // Picking a session must not drop its age from the field. The three other
    // trigger states describe the LIST, so no option's detail belongs there.
    it('shows the selected option detail on the trigger, and only for a real match', () => {
      const { unmount } = renderMenu({ value: 'a', options: dated })
      expect(menuTriggerText(MENU)).toContain('3d ago')
      unmount()

      renderMenu({ value: 'a', options: dated, loadingLabel: 'Loading things...' })
      expect(menuTriggerText(MENU)).not.toContain('3d ago')
    })

    // The label alone is not the row. `SessionSelect` moved the age of a
    // session out of the label, and a filter that read the label alone would
    // have dropped the "sessions from days ago" search with it.
    it('filters on the detail as well as the label', () => {
      renderMenu({ options: dated, filter: true })
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: '3d' },
      })
      expect(menuOptionValues(MENU)).toEqual(['a'])
    })
  })

  // Every row holds whatever the user's data is long enough to be -- a branch
  // name, a session title -- so a clipped label needs a route back to the rest.
  it('gives the whole label on hover once a row clips it', () => {
    vi.useFakeTimers()
    try {
      renderMenu({
        options: [
          { value: 'a', label: 'A label far wider than the row that holds it' },
        ],
      })
      openMenu(MENU)
      const label = screen.getByTestId('loading-menu-option-a-label')
      stubClipped(label)
      expect(hoverForTooltip(label)?.textContent).toBe('A label far wider than the row that holds it')
    }
    finally {
      vi.useRealTimers()
    }
  })

  // The TRIGGER clips too, and it is the narrower of the two: the field is one
  // row of a dialog, so the picked option's label is the one a user is most
  // likely to be unable to read in full.
  it('gives the whole trigger label on hover once the field clips it', () => {
    vi.useFakeTimers()
    try {
      renderMenu({
        value: 'a',
        options: [
          { value: 'a', label: 'A picked option far wider than the field' },
        ],
      })
      const label = menuTrigger(MENU).querySelector<HTMLElement>(`.${clippedText}`)!
      stubClipped(label)
      expect(hoverForTooltip(label)?.textContent).toBe('A picked option far wider than the field')
    }
    finally {
      vi.useRealTimers()
    }
  })

  // What a menu nobody opened must NOT allocate. `DropdownMenu` mounts its
  // children eagerly, so the per-row cost is paid by every mounted menu at rest
  // -- fifty rows for a full session list, and `BranchSelect`'s list has no
  // upper limit. A closed menu that nobody opened mounts no row at all; its
  // rows mount at the first open.
  it('mounts no row, and so no tooltip or live detail, until it is opened', () => {
    const drawDetail = vi.fn(() => <em>three days</em>)
    renderMenu({
      options: [
        {
          value: 'a',
          label: 'Alpha',
          detail: {
            text: () => '3d ago',
            render: drawDetail,
          },
        },
        {
          value: 'b',
          label: 'Beta',
          detail: {
            text: () => '5d ago',
            render: drawDetail,
          },
        },
      ],
    })

    // A closed menu that nobody opened holds no row, so no row drew the
    // caller's element or wrapped its label in a tooltip.
    expect(within(screen.getByTestId(MENU)).queryAllByRole('menuitemradio', { hidden: true })).toHaveLength(0)
    expect(drawDetail).not.toHaveBeenCalled()

    openMenu(MENU)

    expect(menuOptionValues(MENU)).toEqual(['a', 'b'])
    expect(menuOptionLabels(MENU)).toEqual(['Alpha', 'Beta'])
    expect(drawDetail).toHaveBeenCalledTimes(2)
    expect(screen.getByTestId('loading-menu-option-a').querySelector('em')?.textContent)
      .toBe('three days')
  })

  it('keeps its rows mounted after it closes, so a reopen mounts nothing', () => {
    const drawDetail = vi.fn(() => <em>three days</em>)
    renderMenu({
      options: [
        {
          value: 'a',
          label: 'Alpha',
          detail: {
            text: () => '3d ago',
            render: drawDetail,
          },
        },
      ],
    })
    openMenu(MENU)
    const row = screen.getByTestId('loading-menu-option-a')
    fireEvent.click(menuTrigger(MENU))
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'false')

    openMenu(MENU)

    expect(screen.getByTestId('loading-menu-option-a')).toBe(row)
    expect(drawDetail).toHaveBeenCalledOnce()
  })

  it('mounts its rows before the popover shows, so its first frame holds them', () => {
    renderMenu()
    const popover = screen.getByTestId(MENU)
    let rowsWhenShown = -1
    popover.addEventListener('toggle', () => {
      rowsWhenShown = within(popover).queryAllByRole('menuitemradio', { hidden: true }).length
    }, { once: true, capture: true })

    openMenu(MENU)

    expect(rowsWhenShown).toBe(2)
  })

  it('warms its caller through onOpen, the seam focus used to be', () => {
    // `WorkerSelector` prefetches the metadata for the workers it is about to
    // list. The `<select>` hung that on `focus`; a menu has only the open.
    const onOpen = vi.fn()
    renderMenu({ onOpen })
    expect(onOpen).not.toHaveBeenCalled()
    fireEvent.click(menuTrigger(MENU))
    expect(onOpen).toHaveBeenCalledTimes(1)
  })
})

describe('LoadingMenu keyboard contract', () => {
  // What retiring the native `<select>` took away. A `<select>` gave arrow
  // keys, Home/End and type-ahead for free; a keyboard user was left Tabbing
  // through every option, which on a twelve-shell machine is twelve presses to
  // reach the last one.
  const LETTERS = [
    { value: 'a', label: 'Alpha' },
    { value: 'b', label: 'Beta' },
    { value: 'g', label: 'Gamma' },
    { value: 'd', label: 'Delta' },
  ]

  function openMenu(overrides: Partial<Parameters<typeof LoadingMenu>[0]> = {}) {
    const r = renderMenu({ options: LETTERS, ...overrides })
    const popover = screen.getByTestId(MENU)
    popover.showPopover()
    return { ...r, popover }
  }

  const items = () =>
    [
      ...screen.getByTestId(MENU).querySelectorAll<HTMLElement>('[role="menuitemradio"]'),
    ]

  const focusedLabel = () => (document.activeElement as HTMLElement | null)?.textContent?.trim()

  it('moves down and up with the arrow keys, and wraps at both ends', () => {
    const { popover } = openMenu()
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(focusedLabel()).toBe('Alpha')
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(focusedLabel()).toBe('Beta')
    fireEvent.keyDown(popover, { key: 'ArrowUp' })
    expect(focusedLabel()).toBe('Alpha')
    // Wrapping is what the native control does, and it is what puts the last
    // option one press away from the first.
    fireEvent.keyDown(popover, { key: 'ArrowUp' })
    expect(focusedLabel()).toBe('Delta')
  })

  it('jumps to the ends with Home and End', () => {
    const { popover } = openMenu()
    fireEvent.keyDown(popover, { key: 'End' })
    expect(focusedLabel()).toBe('Delta')
    fireEvent.keyDown(popover, { key: 'Home' })
    expect(focusedLabel()).toBe('Alpha')
  })

  it('jumps to an option by its first letter, without focusing the list first', () => {
    // The requirement type-ahead exists for: the user opens the menu and types.
    // No Tab, no arrow key, no click into the list.
    const { popover } = openMenu()
    fireEvent.keyDown(popover, { key: 'g' })
    expect(focusedLabel()).toBe('Gamma')
  })

  it('starts a new search once the buffer goes quiet', () => {
    // Two letters typed QUICKLY are one prefix -- `g` then `d` searches "gd"
    // and matches nothing, which is what a `<select>` does too. It is only
    // after the pause that `d` means "the next thing starting with d".
    vi.useFakeTimers()
    try {
      const { popover } = openMenu()
      fireEvent.keyDown(popover, { key: 'g' })
      expect(focusedLabel()).toBe('Gamma')

      // Still inside the window: the buffer is "gd", which matches nothing, so
      // focus does not move to a wrong answer.
      fireEvent.keyDown(popover, { key: 'd' })
      expect(focusedLabel()).toBe('Gamma')

      vi.advanceTimersByTime(1000)
      fireEvent.keyDown(popover, { key: 'd' })
      expect(focusedLabel()).toBe('Delta')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('matches a multi-character prefix, so `be` finds Beta over Bravo', () => {
    const { popover } = openMenu({
      options: [
        { value: 'br', label: 'Bravo' },
        { value: 'be', label: 'Beta' },
      ],
    })
    fireEvent.keyDown(popover, { key: 'b' })
    expect(focusedLabel()).toBe('Bravo')
    fireEvent.keyDown(popover, { key: 'e' })
    expect(focusedLabel()).toBe('Beta')
  })

  it('cycles through the options sharing a letter when that letter repeats', () => {
    const { popover } = openMenu({
      options: [
        { value: 'b1', label: 'Bravo' },
        { value: 'b2', label: 'Beta' },
      ],
    })
    fireEvent.keyDown(popover, { key: 'b' })
    expect(focusedLabel()).toBe('Bravo')
    fireEvent.keyDown(popover, { key: 'b' })
    expect(focusedLabel()).toBe('Beta')
    fireEvent.keyDown(popover, { key: 'b' })
    expect(focusedLabel()).toBe('Bravo')
  })

  it('skips a disabled option rather than stranding focus on it', () => {
    const { popover } = openMenu()
    items()[1]!.setAttribute('disabled', '')
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(focusedLabel()).toBe('Alpha')
    fireEvent.keyDown(popover, { key: 'ArrowDown' })
    expect(focusedLabel()).toBe('Gamma')
  })

  it('leaves a typed character to the filter box when one has focus', () => {
    // The filter IS the type-ahead for a long menu, so the key must reach the
    // input rather than moving focus off it.
    const many = Array.from({ length: 15 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
    const { popover } = openMenu({ options: many })
    const input = screen.getByTestId('loading-menu-filter') as HTMLInputElement
    input.focus()
    fireEvent.keyDown(popover, { key: 'o' })
    expect(document.activeElement).toBe(input)
  })
})

describe('LoadingMenu filter threshold', () => {
  it('grows a filter box once the list is long enough to be work to scan', () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
    renderMenu({ options: many })
    expect(screen.queryByTestId('loading-menu-filter')).not.toBeNull()
  })

  it('shows none for a list a reader takes in at a glance', () => {
    renderMenu({
      options: [
        { value: 'a', label: 'Alpha' },
      ],
    })
    expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
  })

  it('lets the caller override in both directions', () => {
    // `BranchSelect` states it although its repository may hold three branches
    // today; a caller that knows its list stays short can refuse it.
    const { unmount } = renderMenu({
      options: [
        { value: 'a', label: 'Alpha' },
      ],
      filter: true,
    })
    expect(screen.queryByTestId('loading-menu-filter')).not.toBeNull()
    unmount()

    const many = Array.from({ length: 30 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
    renderMenu({ options: many, filter: false })
    expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
  })

  // A menu normally cannot hold an unacceptable value, because every option
  // came from the field that owns it. These two props exist for the field that
  // SHARES its value with a text input, where the value survives the swap
  // between the two controls and the menu can inherit an error it did not
  // cause. Without them the trigger announces nothing beside a Create button
  // that refuses to run.
  it('announces an invalid value and points at the reason', () => {
    renderMenu({ ariaInvalid: true, ariaDescribedBy: 'why-not' })
    const trigger = menuTrigger(MENU)
    expect(trigger.getAttribute('aria-invalid')).toBe('true')
    expect(trigger.getAttribute('aria-describedby')).toBe('why-not')
  })

  // Absent, not "false": an `aria-invalid="false"` on every menu in the app
  // would be noise a screen reader reads out, and the attribute's absence is
  // what states that the control is fine.
  it('leaves both attributes off when the caller says nothing', () => {
    renderMenu()
    const trigger = menuTrigger(MENU)
    expect(trigger.getAttribute('aria-invalid')).toBeNull()
    expect(trigger.getAttribute('aria-describedby')).toBeNull()

    cleanup()
    renderMenu({ ariaInvalid: false })
    expect(menuTrigger(MENU).getAttribute('aria-invalid')).toBeNull()
  })
})

describe('limitDrawnOptions', () => {
  /** An option that the exemption below keeps when `exempt` is true. */
  const option = (value: string, exempt = false) => ({ value, exempt })
  const isExempt = (o: { exempt: boolean }) => o.exempt

  it('keeps the list itself when it fits', () => {
    const list = [
      option('a'),
      option('b'),
    ]

    const limited = limitDrawnOptions(list, 2, isExempt)

    expect(limited.options).toBe(list)
    expect(limited.hidden).toBe(0)
  })

  it('keeps the first options that the limit counts in order, and every exempt one', () => {
    const list = [
      option('pin-1', true),
      option('a'),
      option('b'),
      option('c'),
      option('pin-2', true),
    ]

    const limited = limitDrawnOptions(list, 2, isExempt)

    expect(limited.options.map(o => o.value)).toEqual(['pin-1', 'a', 'b', 'pin-2'])
    expect(limited.hidden).toBe(1)
  })

  it('keeps only the exempt options at a limit of zero', () => {
    const limited = limitDrawnOptions([
      option('a'),
      option('pin', true),
    ], 0, isExempt)

    expect(limited.options.map(o => o.value)).toEqual(['pin'])
    expect(limited.hidden).toBe(1)
  })

  it('keeps every option at a limit of infinity', () => {
    const list = [
      option('a'),
      option('b'),
    ]

    expect(limitDrawnOptions(list, Number.POSITIVE_INFINITY, isExempt)).toEqual({ options: list, hidden: 0 })
  })

  it('keeps an empty list empty', () => {
    expect(limitDrawnOptions([], 0, isExempt)).toEqual({ options: [], hidden: 0 })
  })
})
