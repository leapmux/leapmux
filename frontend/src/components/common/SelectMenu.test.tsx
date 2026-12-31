import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import Monitor from 'lucide-solid/icons/monitor'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped, unhoverTooltip } from '~/test-support/clipStub'
import { menuOptions, menuOptionValues, menuTrigger, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { limitDrawnOptions, MAX_DRAWN_OPTIONS, SELECT_MENU_FILTER_THRESHOLD, SelectMenu, SelectMenuPanel } from './SelectMenu'

afterEach(() => {
  cleanup()
})

const MENU = 'test-menu'

function renderMenu(overrides: Partial<Parameters<typeof SelectMenu>[0]> = {}) {
  const onChange = vi.fn()
  const props = {
    'ariaLabel': 'Thing',
    'value': '',
    onChange,
    'emptyLabel': 'No things',
    'options': [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
    ],
    'data-testid': MENU,
    ...overrides,
  }
  const result = render(() => <SelectMenu {...props} />)
  return { onChange, unmount: result.unmount }
}

describe('SelectMenu', () => {
  it('checks the option the value specifies, marks it data-selected, and omits native radio inputs', () => {
    renderMenu({ value: 'b' })
    openMenu(MENU)
    const items = within(screen.getByTestId(MENU)).getAllByRole('menuitemradio', { hidden: true })
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['false', 'true'])
    expect(items[1]).toHaveAttribute('data-selected', 'true')
    expect(screen.getByTestId(MENU).querySelector('input[type="radio"]')).toBeNull()
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('keeps a checkbox menu open and updates every check from the selected values', () => {
    const [selected, setSelected] = createSignal(['a'])
    const onChange = vi.fn()
    render(() => (
      <SelectMenu
        ariaLabel="Things"
        value={selected()}
        onChange={onChange}
        emptyLabel="No things"
        options={[{ value: 'a', label: 'Alpha' }, { value: 'b', label: 'Beta' }]}
        data-testid={MENU}
      />
    ))
    openMenu(MENU)
    const items = within(screen.getByTestId(MENU)).getAllByRole('menuitemcheckbox', { hidden: true })
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['true', 'false'])
    fireEvent.click(items[1]!)
    expect(onChange).toHaveBeenCalledWith('b')
    expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
    setSelected(['a', 'b'])
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['true', 'true'])
    setSelected([])
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['false', 'false'])
  })

  it('follows the value across an option-list swap', () => {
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

  it('shows the empty label and refuses interaction with nothing to pick', () => {
    renderMenu({ options: [] })
    expect(menuTriggerText(MENU)).toContain('No things')
    expect(menuTrigger(MENU)).toBeDisabled()
  })

  it('combines the caller disable with its own', () => {
    renderMenu({ disabled: true })
    expect(menuTrigger(MENU)).toBeDisabled()
  })

  it('accepts a fresh choice after the caller re-enables an open menu', () => {
    const [disabled, setDisabled] = createSignal(false)
    const onChange = vi.fn()
    render(() => (
      <SelectMenu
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
    renderMenu({ value: '', placeholder: 'Pick a thing...' })
    expect(menuTriggerText(MENU)).toContain('Pick a thing...')
  })

  it('falls back to the empty label when the value is empty and no placeholder is given', () => {
    renderMenu({ value: '' })
    expect(menuTriggerText(MENU)).toContain('No things')
  })

  it('shows the raw value when it matches no option, never the empty label', () => {
    renderMenu({ value: 'gone' })
    expect(menuTriggerText(MENU)).toContain('gone')
    expect(menuTriggerText(MENU)).not.toContain('No things')
  })

  it('removes the rows of an open menu once it starts loading', () => {
    const [loading, setLoading] = createSignal(false)
    render(() => (
      <SelectMenu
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

    expect(within(screen.getByTestId(MENU)).queryAllByRole('menuitemradio', { hidden: true })).toHaveLength(0)
    expect(within(screen.getByTestId(MENU)).getByText('Loading things...')).toBeInTheDocument()
    expect(menuTriggerText(MENU)).toContain('Loading things...')
  })

  it('stays enabled when the filter empties the list, not the options', () => {
    renderMenu({ filter: true, value: 'b' })
    fireEvent.input(screen.getByTestId('loading-menu-filter'), {
      target: { value: 'no-such-option' },
    })
    expect(menuOptions(MENU)).toEqual([])
    expect(menuTrigger(MENU)).not.toBeDisabled()
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('commits the picked value', () => {
    const { onChange } = renderMenu({ value: 'a' })
    pickMenuValue(MENU, 'b')
    expect(onChange).toHaveBeenCalledWith('b')
  })

  it('heads a group whenever it changes, and separates consecutive groups', () => {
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
    expect(within(popover).getAllByRole('separator', { hidden: true })).toHaveLength(1)
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta', 'Gamma'])
  })

  describe('filter and search keyboard navigation', () => {
    const many = [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
      { value: 'ab', label: 'Alphabet' },
    ]

    it('is absent unless asked for on a short list', () => {
      renderMenu({ options: many })
      expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
    })

    it('narrows the list without regard to case and highlights matching text', () => {
      renderMenu({ options: many, filter: true })
      openMenu(MENU)
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'ALPHA' },
      })
      expect(menuOptions(MENU)).toEqual(['Alpha', 'Alphabet'])
      const bold = screen.getByTestId('loading-menu-option-a-label').querySelector('strong')
      expect(bold?.textContent).toBe('Alpha')
    })

    it('finds the words of a query in any order, also when they are in different texts of an option', () => {
      renderMenu({
        filter: true,
        options: [
          {
            value: 'opus',
            label: 'claude-opus-5-6',
            searchText: 'Claude Opus 5.6 Anthropic',
            detail: {
              text: () => '$4 / $20',
            },
          },
          {
            value: 'sonnet',
            label: 'claude-sonnet-5-6',
            searchText: 'Claude Sonnet 5.6 Anthropic',
            detail: {
              text: () => '$2 / $10',
            },
          },
        ],
      })
      openMenu(MENU)
      const rows = (query: string) => {
        fireEvent.input(screen.getByRole('combobox'), {
          target: { value: query },
        })
        return within(screen.getByTestId(MENU)).queryAllByRole('menuitemradio').map(row => row.getAttribute('data-testid'))
      }
      expect(rows('5.6 opus')).toEqual(['loading-menu-option-opus'])
      expect(screen.getByTestId('loading-menu-option-opus').querySelector('strong')).toHaveTextContent('opus')
      expect(rows('anthropic $10')).toEqual(['loading-menu-option-sonnet'])
      expect(rows('claude 5.6')).toHaveLength(2)
      expect(rows('opus sonnet')).toEqual([])
    })

    it('shows the no-matches message when filter matches nothing', () => {
      renderMenu({ options: many, filter: true })
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'zzz' },
      })
      expect(menuOptions(MENU)).toEqual([])
      expect(screen.getByText('No matches')).toBeInTheDocument()
    })

    it('navigates with ArrowDown/ArrowUp and selects with Enter from the top search input', () => {
      const { onChange } = renderMenu({
        options: Array.from({ length: 10 }, (_, i) => ({
          value: `opt-${i}`,
          label: i === 2
            ? 'Beta'
            : i === 5
              ? 'Better'
              : `Item ${i}`,
        })),
      })
      openMenu(MENU)
      const input = screen.getByTestId('loading-menu-filter') as HTMLInputElement
      fireEvent.input(input, {
        target: { value: 'bet' },
      })
      expect(menuOptions(MENU)).toEqual(['Beta', 'Better'])

      fireEvent.keyDown(input, { key: 'ArrowDown' })
      expect(screen.getByTestId('loading-menu-option-opt-5')).toHaveAttribute('data-highlighted', 'true')

      fireEvent.keyDown(input, { key: 'ArrowUp' })
      expect(screen.getByTestId('loading-menu-option-opt-2')).toHaveAttribute('data-highlighted', 'true')

      fireEvent.keyDown(input, { key: 'ArrowDown' })
      expect(screen.getByTestId('loading-menu-option-opt-5')).toHaveAttribute('data-highlighted', 'true')

      fireEvent.keyDown(input, { key: 'Enter' })
      expect(onChange).toHaveBeenCalledExactlyOnceWith('opt-5')
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'false')
      expect(input.value).toBe('')
    })

    it('closes the menu on Escape from the search input', () => {
      renderMenu({ options: many, filter: true })
      openMenu(MENU)
      const input = screen.getByTestId('loading-menu-filter')
      fireEvent.keyDown(input, { key: 'Escape' })
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'false')
    })

    it('grows a filter box automatically above SELECT_MENU_FILTER_THRESHOLD (7)', () => {
      const exactThreshold = Array.from({ length: SELECT_MENU_FILTER_THRESHOLD }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
      const { unmount } = renderMenu({ options: exactThreshold })
      expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
      unmount()

      const overThreshold = Array.from({ length: SELECT_MENU_FILTER_THRESHOLD + 1 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
      renderMenu({ options: overThreshold })
      expect(screen.queryByTestId('loading-menu-filter')).not.toBeNull()
    })

    it('lets the caller override filter in both directions', () => {
      const { unmount } = renderMenu({
        options: [
          { value: 'a', label: 'Alpha' },
        ],
        filter: true,
      })
      expect(screen.queryByTestId('loading-menu-filter')).not.toBeNull()
      unmount()

      const big = Array.from({ length: 30 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
      renderMenu({ options: big, filter: false })
      expect(screen.queryByTestId('loading-menu-filter')).toBeNull()
    })
  })

  describe('variants, header actions, and footer', () => {
    it('renders chip variant with leading icon, header refresh button, and keeps popover open on refresh', () => {
      const onRefresh = vi.fn()
      renderMenu({
        variant: 'chip',
        icon: Monitor,
        headerTitle: 'Worker',
        onRefresh,
        refreshing: false,
        refreshTitle: 'Refresh Workers',
        refreshTestId: 'worker-refresh',
        value: 'a',
      })
      const trigger = menuTrigger(MENU)
      expect(trigger).toHaveTextContent('Alpha')
      expect(trigger.querySelector('svg')).not.toBeNull()

      openMenu(MENU)
      const menu = screen.getByTestId(MENU)
      expect(within(menu).getByText('Worker')).toBeInTheDocument()
      expect(trigger).toHaveAttribute('aria-expanded', 'true')
      fireEvent.click(screen.getByTestId('worker-refresh'))
      expect(onRefresh).toHaveBeenCalledOnce()
      expect(trigger).toHaveAttribute('aria-expanded', 'true')
    })

    it('renders an optional footer without closing the menu on footer clicks', () => {
      const onFooterAction = vi.fn()
      renderMenu({
        value: 'a',
        footer: <button type="button" data-testid="load-more" onClick={onFooterAction}>Load more</button>,
      })
      openMenu(MENU)
      fireEvent.click(screen.getByTestId('load-more'))
      expect(onFooterAction).toHaveBeenCalledOnce()
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
    })

    it('keeps a refreshable chip trigger enabled when empty or loading so Refresh stays reachable', () => {
      const onRefresh = vi.fn()
      renderMenu({
        variant: 'chip',
        options: [],
        loadingLabel: 'Loading Workers…',
        onRefresh,
        refreshTestId: 'empty-chip-refresh',
      })
      expect(menuTrigger(MENU)).toBeEnabled()
      openMenu(MENU)
      expect(within(screen.getByTestId(MENU)).getByText('Loading Workers…')).toBeInTheDocument()
      fireEvent.click(screen.getByTestId('empty-chip-refresh'))
      expect(onRefresh).toHaveBeenCalledOnce()
    })

    it('skips disabled options during searchable keyboard navigation and ignores Enter when all rows are disabled', () => {
      const { onChange, unmount } = renderMenu({
        filter: true,
        options: [
          { value: 'a', label: 'Alpha' },
          { value: 'b', label: 'Beta', disabled: true },
          { value: 'c', label: 'Charlie' },
        ],
      })
      openMenu(MENU)
      const input = screen.getByTestId('loading-menu-filter')
      fireEvent.keyDown(input, { key: 'ArrowDown' })
      fireEvent.keyDown(input, { key: 'Enter' })
      expect(onChange).toHaveBeenCalledExactlyOnceWith('c')
      unmount()

      const { onChange: onDisabledChange } = renderMenu({
        filter: true,
        options: [
          { value: 'x', label: 'Blocked', disabled: true },
        ],
      })
      openMenu(MENU)
      fireEvent.keyDown(screen.getByTestId('loading-menu-filter'), { key: 'Enter' })
      expect(onDisabledChange).not.toHaveBeenCalled()
    })

    it('supports controlled query and setQuery without clearing external state on select', () => {
      const [query, setQuery] = createSignal('')
      let latestQuery = ''
      const onSetQuery = (value: string) => {
        latestQuery = value
        setQuery(value)
      }
      const { onChange } = renderMenu({
        filter: true,
        query,
        setQuery: onSetQuery,
        options: [
          { value: 'a', label: 'Alpha' },
          { value: 'b', label: 'Beta' },
        ],
      })
      openMenu(MENU)
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: 'bet' },
      })
      expect(latestQuery).toBe('bet')
      expect(menuOptionValues(MENU)).toEqual(['b'])
      pickMenuValue(MENU, 'b')
      expect(onChange).toHaveBeenCalledExactlyOnceWith('b')
      expect(latestQuery).toBe('bet')
    })
  })

  describe('row limit', () => {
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

    it('keeps pinned rows and the currently selected row past the limit', () => {
      const current = `opt-${MAX_DRAWN_OPTIONS + 3}`
      renderMenu({
        value: current,
        options: [
          ...options(MAX_DRAWN_OPTIONS + 5),
          { value: 'escape', label: 'Enter an ID...', pinned: true },
        ],
        filter: true,
      })
      const values = menuOptionValues(MENU)
      expect(values).toContain(current)
      expect(values).toContain('escape')
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('4 more options are not shown.')
    })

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

    it('follows a value that moves past the limit while the menu is open', () => {
      const moved = `opt-${MAX_DRAWN_OPTIONS + 3}`
      const [value, setValue] = createSignal('opt-0')
      render(() => (
        <SelectMenu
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

    it('asks for a narrower query when a typed query still matches too many rows, and reverts once cleared', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: true,
      })
      openMenu(MENU)
      const filter = screen.getByTestId('loading-menu-filter')
      fireEvent.input(filter, {
        target: { value: 'Option' },
      })

      expect(menuOptionValues(MENU)).toHaveLength(MAX_DRAWN_OPTIONS)
      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('5 more options are not shown. Type more to narrow the list.')

      fireEvent.input(filter, {
        target: { value: '  ' },
      })

      expect(screen.getByTestId('loading-menu-more')).toHaveTextContent('5 more options are not shown. Type to filter the list.')
    })

    it('mounts every row when filter is false', () => {
      renderMenu({
        options: options(MAX_DRAWN_OPTIONS + 5),
        filter: false,
      })
      expect(menuOptionValues(MENU)).toHaveLength(MAX_DRAWN_OPTIONS + 5)
      expect(screen.queryByTestId('loading-menu-more')).toBeNull()
    })
  })

  describe('detail column and lazy mount', () => {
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

    it('draws the detail outside the label and filters on detail text', () => {
      renderMenu({ options: dated, filter: true })
      openMenu(MENU)
      expect(screen.getByTestId('loading-menu-option-a-label').textContent).toBe('Alpha')
      expect(screen.getByTestId('loading-menu-option-a').textContent).toContain('3d ago')
      expect(screen.getByTestId('loading-menu-option-b').textContent?.trim()).toBe('Beta')
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: '3d' },
      })
      expect(menuOptionValues(MENU)).toEqual(['a'])
    })

    it('prefers the caller-rendered detail over its text and invokes render separately for trigger and row', () => {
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
      // Once while closed for the trigger; row mounts lazily on open.
      expect(drawDetail).toHaveBeenCalledTimes(1)
      openMenu(MENU)
      // Twice: once for the trigger and once for the row, so neither steals one DOM node from the other.
      expect(drawDetail).toHaveBeenCalledTimes(2)
      expect(menuTrigger(MENU).querySelector('em')?.textContent).toBe('three days')
      const row = screen.getByTestId('loading-menu-option-a')
      expect(row.querySelector('em')?.textContent).toBe('three days')
      expect(row.textContent).not.toContain('3d ago')
    })

    it('shows the selected option detail on the trigger, and suppresses it while loading', () => {
      const { unmount } = renderMenu({ value: 'a', options: dated })
      expect(menuTriggerText(MENU)).toContain('3d ago')
      unmount()

      renderMenu({ value: 'a', options: dated, loadingLabel: 'Loading things...' })
      expect(menuTriggerText(MENU)).not.toContain('3d ago')
    })

    it('mounts no row until opened and keeps rows mounted across reopen', () => {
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
      expect(within(screen.getByTestId(MENU)).queryAllByRole('menuitemradio', { hidden: true })).toHaveLength(0)
      expect(drawDetail).not.toHaveBeenCalled()

      openMenu(MENU)
      const row = screen.getByTestId('loading-menu-option-a')
      expect(drawDetail).toHaveBeenCalledOnce()

      fireEvent.click(menuTrigger(MENU))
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

    it('gives the whole clipped label on hover for both row and trigger', () => {
      vi.useFakeTimers()
      try {
        renderMenu({
          value: 'a',
          options: [
            { value: 'a', label: 'A picked option far wider than the field' },
          ],
        })
        const trigLabel = menuTrigger(MENU).querySelector<HTMLElement>(`.${clippedText}`)!
        stubClipped(trigLabel)
        expect(hoverForTooltip(trigLabel)?.textContent).toBe('A picked option far wider than the field')
        unhoverTooltip(trigLabel)

        openMenu(MENU)
        const rowLabel = screen.getByTestId('loading-menu-option-a-label')
        stubClipped(rowLabel)
        expect(hoverForTooltip(rowLabel)?.textContent).toBe('A picked option far wider than the field')
        unhoverTooltip(rowLabel)
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('announces ariaInvalid and ariaDescribedBy only when set', () => {
      const { unmount } = renderMenu({ ariaInvalid: true, ariaDescribedBy: 'why-not' })
      expect(menuTrigger(MENU).getAttribute('aria-invalid')).toBe('true')
      expect(menuTrigger(MENU).getAttribute('aria-describedby')).toBe('why-not')
      unmount()

      const { unmount: unmountDefault } = renderMenu()
      expect(menuTrigger(MENU).getAttribute('aria-invalid')).toBeNull()
      expect(menuTrigger(MENU).getAttribute('aria-describedby')).toBeNull()
      unmountDefault()

      renderMenu({ ariaInvalid: false })
      expect(menuTrigger(MENU).getAttribute('aria-invalid')).toBeNull()
    })
  })

  describe('non-filtered keyboard contract', () => {
    const LETTERS = [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
      { value: 'g', label: 'Gamma' },
      { value: 'd', label: 'Delta' },
    ]

    const openLettersMenu = (overrides: Partial<Parameters<typeof SelectMenu>[0]> = {}) => {
      const result = renderMenu({ options: LETTERS, ...overrides })
      const popover = screen.getByTestId(MENU)
      popover.showPopover()
      return { ...result, popover }
    }

    const focusedLabel = () => (document.activeElement as HTMLElement | null)?.textContent?.trim()

    it('moves down and up with arrow keys, wraps at both ends, and jumps with Home/End', () => {
      const { popover } = openLettersMenu()

      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect(focusedLabel()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect(focusedLabel()).toBe('Beta')
      fireEvent.keyDown(popover, { key: 'ArrowUp' })
      expect(focusedLabel()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'ArrowUp' })
      expect(focusedLabel()).toBe('Delta')
      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect(focusedLabel()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'End' })
      expect(focusedLabel()).toBe('Delta')
      fireEvent.keyDown(popover, { key: 'Home' })
      expect(focusedLabel()).toBe('Alpha')
    })

    it('jumps by first letter, expires the type-ahead buffer, matches multi-character prefixes, and cycles repeated letters', () => {
      vi.useFakeTimers()
      try {
        const { popover, unmount } = openLettersMenu()
        fireEvent.keyDown(popover, { key: 'g' })
        expect(focusedLabel()).toBe('Gamma')

        // Inside the buffer window: "gd" matches nothing, keeping focus on Gamma.
        fireEvent.keyDown(popover, { key: 'd' })
        expect(focusedLabel()).toBe('Gamma')

        vi.advanceTimersByTime(1000)
        fireEvent.keyDown(popover, { key: 'd' })
        expect(focusedLabel()).toBe('Delta')
        unmount()

        const { popover: prefixPopover, unmount: unmountPrefix } = openLettersMenu({
          options: [
            { value: 'br', label: 'Bravo' },
            { value: 'be', label: 'Beta' },
          ],
        })
        fireEvent.keyDown(prefixPopover, { key: 'b' })
        expect(focusedLabel()).toBe('Bravo')
        fireEvent.keyDown(prefixPopover, { key: 'e' })
        expect(focusedLabel()).toBe('Beta')
        unmountPrefix()

        const { popover: cyclePopover } = openLettersMenu({
          options: [
            { value: 'b1', label: 'Bravo' },
            { value: 'b2', label: 'Beta' },
          ],
        })
        fireEvent.keyDown(cyclePopover, { key: 'b' })
        expect(focusedLabel()).toBe('Bravo')
        fireEvent.keyDown(cyclePopover, { key: 'b' })
        expect(focusedLabel()).toBe('Beta')
        fireEvent.keyDown(cyclePopover, { key: 'b' })
        expect(focusedLabel()).toBe('Bravo')
      }
      finally {
        vi.useRealTimers()
      }
    })

    it('skips disabled options in non-filtered mode and leaves typed characters to a focused filter input', () => {
      const { popover, unmount } = openLettersMenu()
      const rows = [
        ...popover.querySelectorAll<HTMLElement>('[role="menuitemradio"]'),
      ]
      rows[1]!.setAttribute('disabled', '')
      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect(focusedLabel()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect(focusedLabel()).toBe('Gamma')
      unmount()

      const many = Array.from({ length: 15 }, (_, i) => ({ value: `v${i}`, label: `Option ${i}` }))
      const { popover: filteredPopover } = openLettersMenu({ options: many })
      const input = screen.getByTestId('loading-menu-filter') as HTMLInputElement
      input.focus()
      fireEvent.keyDown(filteredPopover, { key: 'o' })
      expect(document.activeElement).toBe(input)
    })

    it('keeps the trigger DOM node stable when a conditional loadingLabel spread toggles', () => {
      const [loading, setLoading] = createSignal(true)
      render(() => (
        <SelectMenu
          ariaLabel="Thing"
          value=""
          onChange={vi.fn()}
          {...(loading()
            ? { loadingLabel: 'Loading things...' }
            : {})}
          emptyLabel="No things"
          options={[]}
          data-testid={MENU}
        />
      ))
      const triggerBefore = menuTrigger(MENU)
      expect(triggerBefore).toHaveTextContent('Loading things...')
      setLoading(false)
      expect(menuTrigger(MENU)).toBe(triggerBefore)
      expect(triggerBefore).toHaveTextContent('No things')
    })

    it('invokes onOpen when opening and onClose when closing', () => {
      const onOpen = vi.fn()
      const onClose = vi.fn()
      renderMenu({ onOpen, onClose })

      expect(onOpen).not.toHaveBeenCalled()
      expect(onClose).not.toHaveBeenCalled()

      openMenu(MENU)
      expect(onOpen).toHaveBeenCalledOnce()
      expect(onClose).not.toHaveBeenCalled()

      screen.getByTestId(MENU).hidePopover()
      expect(onOpen).toHaveBeenCalledOnce()
      expect(onClose).toHaveBeenCalledOnce()
    })

    it('does not focus the search input while closed or after closing', () => {
      const outside = document.createElement('button')
      document.body.append(outside)
      const rafCallbacks: FrameRequestCallback[] = []
      const rafSpy = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
        rafCallbacks.push(cb)
        return rafCallbacks.length
      })
      const cancelSpy = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation(() => {})
      try {
        const flushRaf = () => {
          while (rafCallbacks.length > 0)
            rafCallbacks.shift()?.(0)
        }

        renderMenu({
          options: Array.from({ length: 10 }, (_, i) => ({
            value: `opt-${i}`,
            label: `Option ${i}`,
          })),
          onClose: () => outside.focus(),
        })
        outside.focus()
        flushRaf()
        expect(document.activeElement).toBe(outside)

        openMenu(MENU)
        flushRaf()
        const input = screen.getByTestId('loading-menu-filter')
        expect(document.activeElement).toBe(input)

        screen.getByTestId(MENU).hidePopover()
        expect(document.activeElement).toBe(outside)
        flushRaf()
        expect(document.activeElement).toBe(outside)
      }
      finally {
        rafSpy.mockRestore()
        cancelSpy.mockRestore()
        outside.remove()
      }
    })
  })
})

describe('limitDrawnOptions', () => {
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

  it('keeps exempt options alongside the first limited non-exempt options', () => {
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

  it('keeps only exempt options at a limit of zero, keeps every option at infinity, and keeps an empty list empty', () => {
    expect(limitDrawnOptions([
      option('a'),
      option('pin', true),
    ], 0, isExempt)).toEqual({
      options: [
        option('pin', true),
      ],
      hidden: 1,
    })

    const list = [
      option('a'),
      option('b'),
    ]
    expect(limitDrawnOptions(list, Number.POSITIVE_INFINITY, isExempt)).toEqual({
      options: list,
      hidden: 0,
    })
    expect(limitDrawnOptions([], 0, isExempt)).toEqual({
      options: [],
      hidden: 0,
    })
  })
})

describe('SelectMenuPanel', () => {
  it('clamps highlightedIndex when options shrink underneath an open searchable list', () => {
    const big = Array.from({ length: 9 }, (_, i) => ({ value: `m${i}`, label: `Model ${i}` }))
    const [options, setOptions] = createSignal(big)
    const onSelect = vi.fn()
    render(() => (
      <SelectMenuPanel
        ariaLabel="Test options"
        options={options()}
        value=""
        emptyLabel="Empty"
        filter
        filterTestId="panel-filter"
        optionTestIdPrefix="panel-opt"
        onSelect={onSelect}
      />
    ))

    const input = screen.getByTestId('panel-filter')
    for (let i = 0; i < 8; i++)
      fireEvent.keyDown(input, { key: 'ArrowDown' })

    setOptions(big.slice(0, 3))

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('m2')
  })

  it('opens on the selected row and falls back to the first row when the selection is absent', () => {
    const [resetKey, setResetKey] = createSignal(0)
    const onSelect = vi.fn()
    const { unmount } = render(() => (
      <SelectMenuPanel
        ariaLabel="Test options"
        options={[
          { value: 'alpha', label: 'Alpha' },
          { value: 'bravo', label: 'Bravo' },
          { value: 'charlie', label: 'Charlie' },
        ]}
        value="charlie"
        emptyLabel="Empty"
        filter
        filterTestId="panel-filter"
        optionTestIdPrefix="panel-opt"
        resetKey={resetKey}
        onSelect={onSelect}
      />
    ))

    setResetKey(1)
    fireEvent.keyDown(screen.getByTestId('panel-filter'), { key: 'Enter' })
    expect(onSelect).toHaveBeenLastCalledWith('charlie')
    unmount()

    const [fallbackKey, setFallbackKey] = createSignal(0)
    const onFallbackSelect = vi.fn()
    render(() => (
      <SelectMenuPanel
        ariaLabel="Test options"
        options={[
          { value: 'alpha', label: 'Alpha' },
          { value: 'bravo', label: 'Bravo' },
        ]}
        value="gone"
        emptyLabel="Empty"
        filter
        filterTestId="panel-filter"
        optionTestIdPrefix="panel-opt"
        resetKey={fallbackKey}
        onSelect={onFallbackSelect}
      />
    ))

    setFallbackKey(1)
    fireEvent.keyDown(screen.getByTestId('panel-filter'), { key: 'Enter' })
    expect(onFallbackSelect).toHaveBeenLastCalledWith('alpha')
  })

  it('resets highlightedIndex and clears internal filter text when resetKey changes', () => {
    const [resetKey, setResetKey] = createSignal(1)
    const onSelect = vi.fn()
    render(() => (
      <SelectMenuPanel
        ariaLabel="Test options"
        options={[
          { value: 'alpha', label: 'Alpha' },
          { value: 'bravo', label: 'Bravo' },
          { value: 'charlie', label: 'Charlie' },
        ]}
        value=""
        emptyLabel="Empty"
        filter
        filterTestId="panel-filter"
        optionTestIdPrefix="panel-opt"
        resetKey={resetKey}
        onSelect={onSelect}
      />
    ))

    const input = screen.getByTestId('panel-filter') as HTMLInputElement
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSelect).toHaveBeenLastCalledWith('charlie')

    fireEvent.input(input, {
      target: { value: 'alph' },
    })
    expect(screen.queryByTestId('panel-opt-bravo')).toBeNull()

    setResetKey(2)
    expect(input.value).toBe('')
    expect(screen.getByTestId('panel-opt-bravo')).toBeInTheDocument()
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSelect).toHaveBeenLastCalledWith('alpha')
  })

  it('recovers from loading to loaded options and shows the selected label', () => {
    const [loading, setLoading] = createSignal(true)
    const [options, setOptions] = createSignal<readonly { value: string, label: string }[]>([])
    render(() => (
      <SelectMenu
        ariaLabel="Thing"
        value="b"
        onChange={vi.fn()}
        loadingLabel={loading()
          ? 'Loading things...'
          : undefined}
        emptyLabel="No things"
        options={options()}
        data-testid={MENU}
      />
    ))
    expect(menuTrigger(MENU)).toBeDisabled()
    expect(menuTriggerText(MENU)).toContain('Loading things...')

    setOptions([
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
    ])
    setLoading(false)

    expect(menuTrigger(MENU)).toBeEnabled()
    expect(menuTriggerText(MENU)).toContain('Beta')
  })

  it('shows the option reason when a disabled row has no menu-wide reason', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <SelectMenu
          ariaLabel="Thing"
          value="a"
          onChange={vi.fn()}
          emptyLabel="Empty"
          options={[{ value: 'a', label: 'A' }, { value: 'b', label: 'B', disabled: true, tooltip: 'Needs trust' }]}
          data-testid={MENU}
        />
      ))
      openMenu(MENU)
      expect(hoverForTooltip(screen.getByTestId('loading-menu-option-b').parentElement!)?.textContent).toBe('Needs trust')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('shows option tooltips when enabled and gives disabledReason precedence when disabled', () => {
    vi.useFakeTimers()
    try {
      const [disabled, setDisabled] = createSignal(false)
      render(() => (
        <SelectMenu
          ariaLabel="Thing"
          value="a"
          onChange={vi.fn()}
          emptyLabel="No things"
          disabled={disabled()}
          disabledReason="Menu is locked"
          options={[
            { value: 'a', label: 'Alpha', tooltip: 'Alpha details' },
            {
              value: 'b',
              label: 'Beta',
              disabled: true,
              tooltip: 'Hidden when disabled',
            },
          ]}
          data-testid={MENU}
        />
      ))

      openMenu(MENU)
      const alphaRow = screen.getByTestId('loading-menu-option-a')
      expect(hoverForTooltip(alphaRow)?.textContent).toBe('Alpha details')
      unhoverTooltip(alphaRow)

      // Disabled option suppresses option.tooltip and falls back to disabledReason.
      const betaRow = screen.getByTestId('loading-menu-option-b')
      expect(hoverForTooltip(betaRow.parentElement!)?.textContent).toBe('Menu is locked')
      unhoverTooltip(betaRow.parentElement!)

      setDisabled(true)
      // Opening while disabled closes the menu, and disabledReason is attached to the trigger.
      expect(screen.getByTestId(MENU).matches(':popover-open')).toBe(false)
      expect(hoverForTooltip(menuTrigger(MENU).parentElement!)?.textContent).toBe('Menu is locked')
      unhoverTooltip(menuTrigger(MENU).parentElement!)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('exposes ARIA combobox attributes, skips disabled rows on input/hover/arrows, and wraps navigation', () => {
    const onChange = vi.fn()
    renderMenu({
      filter: true,
      onChange,
      options: [
        { value: 'd1', label: 'Alpha Disabled', disabled: true },
        { value: 'e1', label: 'Alpha One' },
        { value: 'd2', label: 'Alpha Mid Disabled', disabled: true },
        { value: 'e2', label: 'Alpha Two' },
      ],
    })
    openMenu(MENU)

    const input = screen.getByRole('combobox', { name: 'Filter Thing' })
    const list = within(screen.getByTestId(MENU)).getByRole('menu')
    expect(input).toHaveAttribute('aria-controls', list.id)
    expect(input).toHaveAttribute('aria-autocomplete', 'list')
    expect(input).toHaveAttribute('aria-expanded', 'true')

    fireEvent.input(input, {
      target: { value: 'Alpha' },
    })
    const e1 = screen.getByTestId('loading-menu-option-e1')
    const e2 = screen.getByTestId('loading-menu-option-e2')
    const d1 = screen.getByTestId('loading-menu-option-d1')
    expect(e1).toHaveAttribute('data-highlighted', 'true')
    expect(input).toHaveAttribute('aria-activedescendant', e1.id)

    // Hovering a disabled row must not move the highlight onto it.
    fireEvent.mouseMove(d1)
    expect(d1).not.toHaveAttribute('data-highlighted')
    expect(e1).toHaveAttribute('data-highlighted', 'true')

    // ArrowDown skips d2 to reach e2, then wraps to e1.
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(e2).toHaveAttribute('data-highlighted', 'true')
    expect(input).toHaveAttribute('aria-activedescendant', e2.id)
    fireEvent.keyDown(input, { key: 'ArrowDown' })
    expect(e1).toHaveAttribute('data-highlighted', 'true')

    // ArrowUp wraps from e1 to e2.
    fireEvent.keyDown(input, { key: 'ArrowUp' })
    expect(e2).toHaveAttribute('data-highlighted', 'true')

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onChange).toHaveBeenCalledExactlyOnceWith('e2')
  })

  it('ignores Enter while loadingLabel is shown', () => {
    const onChange = vi.fn()
    renderMenu({
      filter: true,
      loadingLabel: 'Loading…',
      onRefresh: vi.fn(),
      onChange,
    })
    openMenu(MENU)
    fireEvent.keyDown(screen.getByRole('combobox', { name: 'Filter Thing' }), { key: 'Enter' })
    expect(onChange).not.toHaveBeenCalled()
  })

  it('does not leak opaque option values into filter matches, highlights detail matches, and keeps clipped tooltip during filtering', () => {
    vi.useFakeTimers()
    try {
      renderMenu({
        filter: true,
        options: [
          {
            value: 'opaque-uuid-9999',
            label: 'Primary Worker With Very Long Clipped Label',
            detail: {
              text: () => 'us-east-1',
              mono: true,
            },
            searchText: 'region-alias',
          },
          { value: 'other', label: 'Secondary' },
        ],
      })
      openMenu(MENU)
      const input = screen.getByRole('combobox', { name: 'Filter Thing' })

      // Opaque value must not match.
      fireEvent.input(input, {
        target: { value: 'opaque-uuid' },
      })
      expect(menuOptionValues(MENU)).toEqual([])

      // searchText matches.
      fireEvent.input(input, {
        target: { value: 'region-alias' },
      })
      expect(menuOptionValues(MENU)).toEqual(['opaque-uuid-9999'])

      // Detail matches and renders highlighted <strong> text.
      fireEvent.input(input, {
        target: { value: 'east' },
      })
      expect(menuOptionValues(MENU)).toEqual(['opaque-uuid-9999'])
      const row = screen.getByTestId('loading-menu-option-opaque-uuid-9999')
      expect(row.querySelector('strong')?.textContent).toBe('east')

      // Highlighted label still reveals full text on hover when clipped.
      fireEvent.input(input, {
        target: { value: 'Primary' },
      })
      const rowLabel = screen.getByTestId('loading-menu-option-opaque-uuid-9999-label')
      expect(rowLabel.querySelector('strong')?.textContent).toBe('Primary')
      stubClipped(rowLabel)
      expect(hoverForTooltip(rowLabel)?.textContent).toBe('Primary Worker With Very Long Clipped Label')
      unhoverTooltip(rowLabel)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('applies detail.mono and dynamic triggerTooltip on triggers', () => {
    vi.useFakeTimers()
    try {
      const [tip, setTip] = createSignal<string | undefined>('First tip')
      render(() => (
        <SelectMenu
          ariaLabel="Thing"
          value="a"
          onChange={vi.fn()}
          emptyLabel="No things"
          triggerTooltip={tip()}
          options={[
            {
              value: 'a',
              label: 'Alpha',
              detail: {
                text: () => 'v1.2.3',
                mono: true,
              },
            },
          ]}
          data-testid={MENU}
        />
      ))
      const trigger = menuTrigger(MENU)
      expect(trigger).toHaveTextContent('v1.2.3')
      expect(hoverForTooltip(trigger)?.textContent).toBe('First tip')
      unhoverTooltip(trigger)

      setTip('Updated tip')
      expect(hoverForTooltip(trigger)?.textContent).toBe('Updated tip')
      unhoverTooltip(trigger)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('clears an abandoned internal filter query on reopen', () => {
    renderMenu({
      filter: true,
      options: [
        { value: 'a', label: 'Alpha' },
        { value: 'b', label: 'Beta' },
      ],
    })
    openMenu(MENU)
    const input = screen.getByRole('combobox', { name: 'Filter Thing' }) as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'Beta' },
    })
    expect(menuOptions(MENU)).toEqual(['Beta'])

    // Close without selecting, then reopen: query resets and full list returns.
    screen.getByTestId(MENU).hidePopover()
    openMenu(MENU)
    expect(input.value).toBe('')
    expect(menuOptions(MENU)).toEqual(['Alpha', 'Beta'])
  })

  it('scrolls the highlighted row into view in O(1) by element id without calling list.querySelectorAll', () => {
    const callbacks: FrameRequestCallback[] = []
    const origRaf = globalThis.requestAnimationFrame
    const origCancel = globalThis.cancelAnimationFrame
    globalThis.requestAnimationFrame = (cb) => {
      callbacks.push(cb)
      return callbacks.length
    }
    globalThis.cancelAnimationFrame = vi.fn()
    try {
      const many = Array.from({ length: 10 }, (_, i) => ({ value: `opt-${i}`, label: `Option ${i}` }))
      const { unmount } = renderMenu({ options: many, value: 'opt-0' })
      openMenu(MENU)
      callbacks.splice(0).forEach(cb => cb(0))

      const list = within(screen.getByTestId(MENU)).getByRole('menu')
      const queryAllSpy = vi.spyOn(list, 'querySelectorAll')
      const row1 = screen.getByTestId('loading-menu-option-opt-1')
      const scrollSpy = vi.fn()
      row1.scrollIntoView = scrollSpy

      fireEvent.keyDown(screen.getByRole('combobox', { name: 'Filter Thing' }), { key: 'ArrowDown' })
      callbacks.splice(0).forEach(cb => cb(0))
      expect(scrollSpy).toHaveBeenCalledWith({ block: 'nearest' })
      expect(queryAllSpy).not.toHaveBeenCalled()
      unmount()

      // Also verify non-filtered panel opening with selected > 0 uses O(1) lookup.
      renderMenu({
        filter: false,
        value: 'opt-2',
        options: [
          { value: 'opt-0', label: 'Option 0' },
          { value: 'opt-1', label: 'Option 1' },
          { value: 'opt-2', label: 'Option 2' },
        ],
      })
      openMenu(MENU)
      const shortList = within(screen.getByTestId(MENU)).getByRole('menu')
      const shortQuerySpy = vi.spyOn(shortList, 'querySelectorAll')
      const row2 = screen.getByTestId('loading-menu-option-opt-2')
      const scrollSpy2 = vi.fn()
      row2.scrollIntoView = scrollSpy2
      callbacks.splice(0).forEach(cb => cb(0))
      expect(scrollSpy2).toHaveBeenCalledWith({ block: 'nearest' })
      expect(shortQuerySpy).not.toHaveBeenCalled()
    }
    finally {
      globalThis.requestAnimationFrame = origRaf
      globalThis.cancelAnimationFrame = origCancel
    }
  })

  it('latches the open list height while a filter query is active and clears it on empty query or close', () => {
    const many = Array.from({ length: 12 }, (_, i) => ({ value: `opt-${i}`, label: `Option ${i}` }))
    renderMenu({ options: many, value: 'opt-0' })
    openMenu(MENU)

    const list = within(screen.getByTestId(MENU)).getByRole('menu')
    Object.defineProperty(list, 'offsetHeight', { value: 280, configurable: true })
    expect(list.style.height).toBe('')

    const input = screen.getByRole('combobox', { name: 'Filter Thing' })
    fireEvent.input(input, {
      target: { value: 'Option 1' },
    })
    expect(list.style.height).toBe('280px')

    // Clearing the filter query releases the latched height.
    fireEvent.input(input, {
      target: { value: '' },
    })
    expect(list.style.height).toBe('')

    // Re-entering a query latches again, and closing the popover clears it.
    fireEvent.input(input, {
      target: { value: 'Option 2' },
    })
    expect(list.style.height).toBe('280px')
    screen.getByTestId(MENU).hidePopover()
    expect(list.style.height).toBe('')
  })

  it('orders filtered options within each group using rank while preserving group order and pinned items', () => {
    const onSelect = vi.fn()
    render(() => (
      <SelectMenuPanel
        ariaLabel="Ranked"
        value=""
        onSelect={onSelect}
        filter
        options={[
          { value: 'g1-low', label: 'Review low', group: 'Skills' },
          { value: 'g1-high', label: 'Review high', group: 'Skills' },
          { value: 'g1-pinned', label: 'Pinned skill', group: 'Skills', pinned: true },
          { value: 'g1-drop', label: 'Unrelated', group: 'Skills' },
          { value: 'g2-low', label: 'Command low', group: 'Commands' },
          { value: 'g2-high', label: 'Command high', group: 'Commands' },
        ]}
        rank={(opt, q) => {
          if (opt.value === 'g1-drop')
            return null
          if (!opt.label.toLowerCase().includes(q.toLowerCase()))
            return null
          return opt.value.endsWith('-high') ? 100 : 10
        }}
      />
    ))

    const input = screen.getByRole('combobox', { name: 'Filter Ranked' })
    fireEvent.input(input, { target: { value: 'e' } })
    const items = screen.getAllByRole('menuitemradio').map(row => row.textContent)
    expect(items).toEqual(['Pinned skill', 'Review high', 'Review low'])

    fireEvent.input(input, { target: { value: 'high' } })
    const bothGroups = screen.getAllByRole('menuitemradio').map(row => row.textContent)
    expect(bothGroups).toEqual(['Pinned skill', 'Review high', 'Command high'])
  })

  it('invokes onSecondaryAction on Mod+Enter for enabled highlighted options and falls back to onSelect when omitted', () => {
    const onSelect = vi.fn()
    const onSecondaryAction = vi.fn()
    const { unmount } = render(() => (
      <SelectMenuPanel
        ariaLabel="Actions"
        value=""
        onSelect={onSelect}
        onSecondaryAction={onSecondaryAction}
        filter
        options={[
          { value: 'first', label: 'First action' },
          { value: 'second', label: 'Second action' },
          { value: 'blocked', label: 'Blocked action', disabled: true },
        ]}
      />
    ))

    const input = screen.getByRole('combobox', { name: 'Filter Actions' })
    fireEvent.input(input, { target: { value: 'action' } })

    fireEvent.keyDown(input, { key: 'Enter', metaKey: true })
    expect(onSecondaryAction).toHaveBeenCalledExactlyOnceWith('first')
    expect(onSelect).not.toHaveBeenCalled()

    fireEvent.keyDown(input, { key: 'ArrowDown' })
    fireEvent.keyDown(input, { key: 'Enter', ctrlKey: true })
    expect(onSecondaryAction).toHaveBeenLastCalledWith('second')
    expect(onSelect).not.toHaveBeenCalled()

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('second')
    unmount()

    // Without onSecondaryAction, Mod+Enter falls back to onSelect.
    onSelect.mockClear()
    render(() => (
      <SelectMenuPanel
        ariaLabel="Fallback"
        value=""
        onSelect={onSelect}
        filter
        options={[{ value: 'only', label: 'Only option' }]}
      />
    ))
    const input2 = screen.getByRole('combobox', { name: 'Filter Fallback' })
    fireEvent.input(input2, { target: { value: 'only' } })
    fireEvent.keyDown(input2, { key: 'Enter', metaKey: true })
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('only')
  })
})
