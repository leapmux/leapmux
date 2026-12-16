import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import Monitor from 'lucide-solid/icons/monitor'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped } from '~/test-support/clipStub'
import { menuOptions, menuOptionValues, menuTrigger, menuTriggerText, openMenu, pickMenuValue } from '~/test-support/menu'
import { limitDrawnOptions, MAX_DRAWN_OPTIONS, SELECT_MENU_FILTER_THRESHOLD, SelectMenu } from './SelectMenu'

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
  it('checks the option the value names, marks it data-selected, and omits native radio inputs', () => {
    renderMenu({ value: 'b' })
    openMenu(MENU)
    const items = within(screen.getByTestId(MENU)).getAllByRole('menuitemradio', { hidden: true })
    expect(items.map(el => el.getAttribute('aria-checked'))).toEqual(['false', 'true'])
    expect(items[1]).toHaveAttribute('data-selected', 'true')
    expect(screen.getByTestId(MENU).querySelector('input[type="radio"]')).toBeNull()
    expect(menuTriggerText(MENU)).toContain('Beta')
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

      fireEvent.keyDown(input, { key: 'Enter' })
      expect(onChange).toHaveBeenCalledExactlyOnceWith('opt-5')
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'false')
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
        refreshTitle: 'Refresh workers',
        refreshTestId: 'worker-refresh',
        value: 'a',
      })
      openMenu(MENU)
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
      fireEvent.click(screen.getByTestId('worker-refresh'))
      expect(onRefresh).toHaveBeenCalledOnce()
      expect(menuTrigger(MENU)).toHaveAttribute('aria-expanded', 'true')
    })

    it('renders ghost variant with configurable size', () => {
      renderMenu({
        variant: 'ghost',
        size: 'bar',
        value: 'a',
      })
      expect(menuTrigger(MENU)).toHaveAttribute('data-size', 'bar')
      expect(menuTriggerText(MENU)).toContain('Alpha')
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
        loadingLabel: 'Loading workers…',
        onRefresh,
        refreshTestId: 'empty-chip-refresh',
      })
      expect(menuTrigger(MENU)).toBeEnabled()
      openMenu(MENU)
      expect(within(screen.getByTestId(MENU)).getByText('Loading workers…')).toBeInTheDocument()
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
      fireEvent.input(screen.getByTestId('loading-menu-filter'), {
        target: { value: '3d' },
      })
      expect(menuOptionValues(MENU)).toEqual(['a'])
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

        openMenu(MENU)
        const rowLabel = screen.getByTestId('loading-menu-option-a-label')
        stubClipped(rowLabel)
        expect(hoverForTooltip(rowLabel)?.textContent).toBe('A picked option far wider than the field')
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

      renderMenu()
      expect(menuTrigger(MENU).getAttribute('aria-invalid')).toBeNull()
      expect(menuTrigger(MENU).getAttribute('aria-describedby')).toBeNull()
    })
  })

  describe('non-filtered keyboard contract', () => {
    const LETTERS = [
      { value: 'a', label: 'Alpha' },
      { value: 'b', label: 'Beta' },
      { value: 'g', label: 'Gamma' },
      { value: 'd', label: 'Delta' },
    ]

    it('moves with arrow keys, Home/End, and type-ahead', () => {
      renderMenu({ options: LETTERS })
      const popover = screen.getByTestId(MENU)
      popover.showPopover()

      fireEvent.keyDown(popover, { key: 'ArrowDown' })
      expect((document.activeElement as HTMLElement | null)?.textContent?.trim()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'End' })
      expect((document.activeElement as HTMLElement | null)?.textContent?.trim()).toBe('Delta')
      fireEvent.keyDown(popover, { key: 'Home' })
      expect((document.activeElement as HTMLElement | null)?.textContent?.trim()).toBe('Alpha')
      fireEvent.keyDown(popover, { key: 'g' })
      expect((document.activeElement as HTMLElement | null)?.textContent?.trim()).toBe('Gamma')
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
})
