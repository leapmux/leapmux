/// <reference types="vitest/globals" />
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { extractStyleCallBlock } from '~/test-support/styleSource'
import { FilterTabBar } from './FilterTabBar'
import * as styles from './FilterTabBar.css'

/**
 * A filter bar is a TAB SET: picking a tab swaps the region below it. role=tab
 * brings a keyboard contract with it -- Tab reaches the set, the arrows move
 * within it -- which is what this pins.
 */
describe('filter tab bar (FilterTabBar)', () => {
  const tabs = [
    { key: 'all', label: 'All' },
    { key: 'subagent', label: 'Subagents' },
    { key: 'shell', label: 'Shell' },
  ] as const

  function renderBar(onSelect: (key: 'all' | 'subagent' | 'shell') => void = () => {}) {
    const [active, setActive] = createSignal<'all' | 'subagent' | 'shell'>('all')
    const result = render(() => (
      <FilterTabBar
        tabs={tabs}
        active={active()}
        onSelect={(key) => {
          setActive(key)
          onSelect(key)
        }}
        ariaLabel="Filter tasks"
        panelId="panel-1"
        testId="task-filter-tab-bar"
        tabTestId={key => `task-filter-${key}`}
      />
    ))
    return { ...result, active }
  }

  it('names the set and ties each tab to the region it swaps', () => {
    const { getByTestId } = renderBar()
    expect(getByTestId('task-filter-tab-bar')).toHaveAttribute('aria-label', 'Filter tasks')
    expect(getByTestId('task-filter-shell')).toHaveAttribute('aria-controls', 'panel-1')
  })

  it('marks exactly the active tab selected', () => {
    const { getByTestId, active } = renderBar()
    expect(getByTestId('task-filter-all')).toHaveAttribute('aria-selected', 'true')
    expect(getByTestId('task-filter-shell')).toHaveAttribute('aria-selected', 'false')

    fireEvent.click(getByTestId('task-filter-shell'))
    expect(active()).toBe('shell')
    expect(getByTestId('task-filter-all')).toHaveAttribute('aria-selected', 'false')
    expect(getByTestId('task-filter-shell')).toHaveAttribute('aria-selected', 'true')
  })

  it('fills the active tab, and draws no line below it', () => {
    const { getByTestId } = renderBar()
    fireEvent.click(getByTestId('task-filter-shell'))
    expect(getByTestId('task-filter-shell')).toHaveClass(styles.tabButtonActive)
    expect(getByTestId('task-filter-all')).not.toHaveClass(styles.tabButtonActive)

    const source = readFileSync(join(dirname(fileURLToPath(import.meta.url)), 'FilterTabBar.css.ts'), 'utf8')
    const active = extractStyleCallBlock(source, 'tabButtonActive')
    expect(active).toContain(`backgroundColor: 'var(--sidebar-selected)'`)
    expect(active).toContain(`color: 'var(--foreground)'`)
    expect(active).not.toMatch(/border|boxShadow/)
  })

  // Roving tabindex: Tab reaches the SET, not each tab in it, so only the
  // selected tab stays in the tab order.
  it('keeps only the selected tab in the tab order', () => {
    const { getByTestId } = renderBar()
    expect(getByTestId('task-filter-all')).toHaveAttribute('tabindex', '0')
    expect(getByTestId('task-filter-subagent')).toHaveAttribute('tabindex', '-1')

    fireEvent.click(getByTestId('task-filter-subagent'))
    expect(getByTestId('task-filter-all')).toHaveAttribute('tabindex', '-1')
    expect(getByTestId('task-filter-subagent')).toHaveAttribute('tabindex', '0')
  })

  /**
   * A mouse selection has to move focus for the same reason the keyboard one
   * does: the roving tabindex left the old tab, so focus must not stay behind
   * it. WebKit does not focus a button on click, so without this the newly
   * selected tab holds `tabIndex=0` while focus sits on `<body>` -- and the
   * arrow keys, which the TABLIST handles, then reach nothing.
   */
  it('moves focus to the tab a click selects', () => {
    const { getByTestId } = renderBar()
    fireEvent.click(getByTestId('task-filter-shell'))
    expect(document.activeElement).toBe(getByTestId('task-filter-shell'))
  })

  // The ref map only ever inserted, so a caller whose tabs shrink left a
  // detached button behind for `selectTab` to focus -- which lands on `<body>`.
  it('forgets a tab that leaves the set', () => {
    const [tabList, setTabList] = createSignal<readonly { key: 'all' | 'shell', label: string }[]>([
      { key: 'all', label: 'All' },
      { key: 'shell', label: 'Shell' },
    ])
    const [active, setActive] = createSignal<'all' | 'shell'>('all')
    const { getByTestId, queryByTestId } = render(() => (
      <FilterTabBar
        tabs={tabList()}
        active={active()}
        onSelect={setActive}
        ariaLabel="Filter tasks"
        panelId="panel-1"
        tabTestId={key => `task-filter-${key}`}
      />
    ))
    expect(getByTestId('task-filter-shell')).toBeDefined()

    setTabList([
      { key: 'all', label: 'All' },
    ])
    expect(queryByTestId('task-filter-shell')).toBeNull()

    // The surviving tab still takes focus, which a stale entry would steal.
    fireEvent.click(getByTestId('task-filter-all'))
    expect(document.activeElement).toBe(getByTestId('task-filter-all'))
  })

  it('moves the selection with the arrow keys, and focus with it', () => {
    const { getByTestId } = renderBar()
    fireEvent.keyDown(getByTestId('task-filter-tab-bar'), { key: 'ArrowRight' })
    expect(getByTestId('task-filter-subagent')).toHaveAttribute('aria-selected', 'true')
    // The tab that just left the tab order must hand focus over, or the next
    // arrow press lands on nothing.
    expect(document.activeElement).toBe(getByTestId('task-filter-subagent'))
  })

  it('leaves a key it does not own to the browser', () => {
    const { getByTestId } = renderBar()
    const bar = getByTestId('task-filter-tab-bar')
    const event = new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true })
    bar.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(false)
    expect(getByTestId('task-filter-all')).toHaveAttribute('aria-selected', 'true')
  })

  // A <button> defaults to type="submit". A filter bar inside a form would
  // otherwise submit it on every tab click.
  it('declares the button type so a tab click cannot submit a form', () => {
    const { getByTestId } = renderBar()
    expect(getByTestId('task-filter-all')).toHaveAttribute('type', 'button')
  })

  it('reports the selected key to the caller', () => {
    const onSelect = vi.fn()
    const { getByTestId } = renderBar(onSelect)
    fireEvent.click(getByTestId('task-filter-shell'))
    expect(onSelect).toHaveBeenCalledWith('shell')
  })

  it('renders an inline count badge only when count is defined, including zero', () => {
    const { getByTestId, queryByTestId } = render(() => (
      <FilterTabBar
        tabs={[
          { key: 'all', label: 'All' },
          { key: 'branch', label: 'Branch', count: 12 },
          { key: 'changes', label: 'Changes', count: 0 },
        ]}
        active="all"
        onSelect={() => {}}
        ariaLabel="Filter files"
        panelId="panel-counts"
        tabTestId={key => `files-filter-${key}`}
      />
    ))
    expect(queryByTestId('files-filter-all-count')).toBeNull()
    expect(getByTestId('files-filter-branch-count')).toHaveTextContent('12')
    expect(getByTestId('files-filter-changes-count')).toHaveTextContent('0')
  })

  it('preserves tab button DOM identity and focus when counts refresh with new tab object literals', () => {
    const [branchCount, setBranchCount] = createSignal(2)
    const { getByTestId } = render(() => (
      <FilterTabBar
        tabs={[
          { key: 'all', label: 'All' },
          { key: 'branch', label: 'Branch', count: branchCount() },
          { key: 'changes', label: 'Changes', count: 1 },
        ]}
        active="branch"
        onSelect={() => {}}
        ariaLabel="Filter files"
        panelId="panel-counts"
        tabTestId={key => `files-filter-${key}`}
      />
    ))
    const branchBtn = getByTestId('files-filter-branch')
    branchBtn.focus()
    expect(document.activeElement).toBe(branchBtn)

    setBranchCount(5)
    expect(getByTestId('files-filter-branch')).toBe(branchBtn)
    expect(getByTestId('files-filter-branch-count')).toHaveTextContent('5')
    expect(document.activeElement).toBe(branchBtn)
  })
})
