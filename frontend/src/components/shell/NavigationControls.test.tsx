import type { ResolvedNavigationHistoryItem, ResolvedNavigationHistoryList } from './useNavigationHistory'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { dismissActiveTooltip, HIDE_DELAY_MS, SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { shortcutHint } from '~/lib/shortcuts/display'
import { NavigationControls, PRESS_SLOP_PX, PRIMARY_HOLD_MS } from './NavigationControls'

function makeItem(
  visitId: string,
  title: string,
  section: 'forward' | 'current' | 'back',
  workspaceName = 'Storefront',
  detail?: string,
): ResolvedNavigationHistoryItem {
  return {
    visitId,
    entry: {
      visitId,
      target: { kind: 'tab', tabType: TabType.FILE, tabId: `tab-${visitId}`, workspaceHintId: 'ws-1' },
      recordedAt: 1000,
    },
    title,
    workspaceName,
    ...(detail ? { detail } : {}),
    tabType: TabType.FILE,
    kind: 'tab',
    section,
  }
}

describe('NavigationControls', () => {
  afterEach(() => {
    dismissActiveTooltip()
    cleanup()
    vi.useRealTimers()
  })

  it('disables both arrows natively when history is empty and uses aria-disabled at one-sided boundary', () => {
    const [canGoBack, setCanGoBack] = createSignal(false)
    const [canGoForward, setCanGoForward] = createSignal(false)
    const onBack = vi.fn()
    const onForward = vi.fn()
    const entries = (): ResolvedNavigationHistoryList => ({
      forward: canGoForward() ? [makeItem('f1', 'auth.go', 'forward', 'Storefront', 'Line 142')] : [],
      current: makeItem('c1', 'Fix login', 'current'),
      back: canGoBack() ? [makeItem('b1', 'README.md', 'back')] : [],
    })

    render(() => (
      <NavigationControls
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        backLabel={() => 'README.md'}
        forwardLabel={() => 'auth.go'}
        onBack={onBack}
        onForward={onForward}
        entries={entries}
        onJumpToVisit={vi.fn()}
      />
    ))

    const backBtn = screen.getByTestId('nav-back-button') as HTMLButtonElement
    const fwdBtn = screen.getByTestId('nav-forward-button') as HTMLButtonElement

    // Total history empty -> native disabled.
    expect(backBtn.disabled).toBe(true)
    expect(fwdBtn.disabled).toBe(true)

    // Forward history exists while Back is at boundary -> Back uses aria-disabled="true" (not native disabled).
    setCanGoForward(true)
    expect(backBtn.disabled).toBe(false)
    expect(backBtn.getAttribute('aria-disabled')).toBe('true')
    expect(fwdBtn.disabled).toBe(false)
    expect(fwdBtn.getAttribute('aria-disabled')).toBeNull()

    // Clicking aria-disabled Back is a no-op; clicking enabled Forward fires onForward.
    fireEvent.click(backBtn)
    expect(onBack).not.toHaveBeenCalled()
    fireEvent.click(fwdBtn)
    expect(onForward).toHaveBeenCalledTimes(1)

    // Right-clicking aria-disabled Back still opens the history popover.
    fireEvent.contextMenu(backBtn)
    const popover = screen.getByTestId('nav-history-popover')
    expect(popover.matches(':popover-open')).toBe(true)

    setCanGoBack(true)
    expect(backBtn.getAttribute('aria-disabled')).toBeNull()
  })

  it('opens popover on primary press-and-hold in manual mode without data-ctx-hold-inert, suppresses trailing click, and cancels on drag', () => {
    vi.useFakeTimers()
    const onBack = vi.fn()
    const onJumpToVisit = vi.fn()
    const entries = (): ResolvedNavigationHistoryList => ({
      forward: [],
      current: makeItem('c1', 'auth.go', 'current'),
      back: [makeItem('b1', 'Fix login', 'back'), makeItem('b2', 'README.md', 'back')],
    })

    render(() => (
      <NavigationControls
        canGoBack={() => true}
        canGoForward={() => false}
        backLabel={() => 'Fix login'}
        forwardLabel={() => undefined}
        onBack={onBack}
        onForward={vi.fn()}
        entries={entries}
        onJumpToVisit={onJumpToVisit}
      />
    ))

    const backBtn = screen.getByTestId('nav-back-button')

    // Dragging beyond PRESS_SLOP_PX cancels the hold.
    fireEvent.pointerDown(backBtn, { button: 0, clientX: 10, clientY: 10 })
    fireEvent.pointerMove(window, { clientX: 10 + PRESS_SLOP_PX + 4, clientY: 10 })
    vi.advanceTimersByTime(PRIMARY_HOLD_MS + 50)
    expect(screen.getByTestId('nav-history-popover').matches(':popover-open')).toBe(false)
    fireEvent.pointerUp(window)

    // Holding for PRIMARY_HOLD_MS opens manual popover without data-ctx-hold-inert.
    fireEvent.pointerDown(backBtn, { button: 0, clientX: 10, clientY: 10 })
    vi.advanceTimersByTime(PRIMARY_HOLD_MS)

    const popover = screen.getByTestId('nav-history-popover')
    expect(popover.matches(':popover-open')).toBe(true)
    expect(popover.getAttribute('popover')).toBe('manual')
    expect(popover.hasAttribute('data-ctx-hold-inert')).toBe(false)

    // Release and trailing click on button must NOT trigger onBack or dismiss popover.
    fireEvent.pointerUp(window)
    fireEvent.click(backBtn)
    expect(onBack).not.toHaveBeenCalled()
    expect(popover.matches(':popover-open')).toBe(true)

    // Clicking a row jumps to that visitId.
    const rows = screen.getAllByTestId('nav-history-item')
    fireEvent.click(rows[0]!)
    expect(onJumpToVisit).toHaveBeenCalledWith('b1')
    expect(popover.matches(':popover-open')).toBe(false)

    // Primary press-and-hold on an aria-disabled boundary arrow (Forward while Back exists) also opens the popover.
    const fwdBtn = screen.getByTestId('nav-forward-button')
    expect(fwdBtn.getAttribute('aria-disabled')).toBe('true')
    fireEvent.pointerDown(fwdBtn, { button: 0, clientX: 20, clientY: 10 })
    vi.advanceTimersByTime(PRIMARY_HOLD_MS)
    expect(popover.matches(':popover-open')).toBe(true)
    fireEvent.pointerUp(window)
    expect(popover.matches(':popover-open')).toBe(true)
  })

  it('shows filter input when history exceeds 8 items, shows empty state at 0 items, and opens via popoverOpenRequest', () => {
    const [requestCount, setRequestCount] = createSignal(0)
    const [items, setItems] = createSignal<ResolvedNavigationHistoryList>({
      forward: [],
      current: undefined,
      back: [],
    })
    const onJumpToVisit = vi.fn()

    render(() => (
      <NavigationControls
        canGoBack={() => items().back.length > 0}
        canGoForward={() => items().forward.length > 0}
        backLabel={() => items().back[0]?.title}
        forwardLabel={() => items().forward[0]?.title}
        onBack={vi.fn()}
        onForward={vi.fn()}
        entries={items}
        onJumpToVisit={onJumpToVisit}
        popoverOpenRequest={requestCount}
      />
    ))

    // Initial render does not open popover (defer: true).
    expect(screen.getByTestId('nav-history-popover').matches(':popover-open')).toBe(false)

    // Incrementing popoverOpenRequest opens popover and renders empty state when 0 items.
    setRequestCount(1)
    expect(screen.getByTestId('nav-history-popover').matches(':popover-open')).toBe(true)
    expect(screen.getByTestId('nav-history-empty').textContent).toContain('No navigation history')

    // Populate 10 items: search input appears and filters rows.
    setItems({
      forward: [makeItem('f1', 'Preview Login', 'forward', 'Storefront')],
      current: makeItem('c1', 'auth.go', 'current', 'Storefront', 'Line 142'),
      back: Array.from({ length: 8 }, (_, i) => makeItem(`b${i}`, `File ${i}.ts`, 'back', 'Billing')),
    })

    const filterInput = screen.getByTestId('nav-history-filter') as HTMLInputElement
    fireEvent.input(filterInput, { target: { value: 'Preview' } })
    const filteredRows = screen.getAllByTestId('nav-history-item')
    expect(filteredRows).toHaveLength(1)
    expect(filteredRows[0]!.textContent).toContain('Preview Login')
  })

  it('shows dynamic Title Case tooltips for disabled, boundary, and enabled arrows', () => {
    vi.useFakeTimers()
    const [canGoBack, setCanGoBack] = createSignal(false)
    const [canGoForward, setCanGoForward] = createSignal(false)
    const [backLabel, setBackLabel] = createSignal<string | undefined>('README.md')
    const [forwardLabel] = createSignal<string | undefined>('auth.go')
    const entries = (): ResolvedNavigationHistoryList => ({
      forward: canGoForward() ? [makeItem('f1', 'auth.go', 'forward')] : [],
      current: makeItem('c1', 'Fix login', 'current'),
      back: canGoBack() ? [makeItem('b1', 'README.md', 'back')] : [],
    })

    render(() => (
      <NavigationControls
        canGoBack={canGoBack}
        canGoForward={canGoForward}
        backLabel={backLabel}
        forwardLabel={forwardLabel}
        onBack={vi.fn()}
        onForward={vi.fn()}
        entries={entries}
        onJumpToVisit={vi.fn()}
      />
    ))

    const backBtn = screen.getByTestId('nav-back-button')
    const fwdBtn = screen.getByTestId('nav-forward-button')

    const expectHoverTooltip = (target: HTMLElement, expectedText: string) => {
      fireEvent.mouseEnter(target)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true }).textContent).toBe(expectedText)
      fireEvent.mouseLeave(target)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    }

    const expectFocusTooltip = (target: HTMLElement, expectedText: string) => {
      fireEvent.focusIn(target)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true }).textContent).toBe(expectedText)
      fireEvent.focusOut(target)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    }

    // Disabled arrows (empty history) render plain "Go Back" / "Go Forward" even if labels exist.
    expectHoverTooltip(backBtn, shortcutHint('Go Back', 'app.goBack'))
    expectHoverTooltip(fwdBtn, shortcutHint('Go Forward', 'app.goForward'))

    // Boundary arrow (aria-disabled Back while Forward is enabled) renders "Go Back" vs "Go Forward to auth.go".
    setCanGoForward(true)
    expectHoverTooltip(backBtn, shortcutHint('Go Back', 'app.goBack'))
    expectFocusTooltip(backBtn, shortcutHint('Go Back', 'app.goBack'))
    expectHoverTooltip(fwdBtn, shortcutHint('Go Forward to auth.go', 'app.goForward'))
    expectFocusTooltip(fwdBtn, shortcutHint('Go Forward to auth.go', 'app.goForward'))

    // Both arrows enabled render "Go Back to README.md" and "Go Forward to auth.go".
    setCanGoBack(true)
    expectHoverTooltip(backBtn, shortcutHint('Go Back to README.md', 'app.goBack'))
    expectFocusTooltip(backBtn, shortcutHint('Go Back to README.md', 'app.goBack'))
    expectHoverTooltip(fwdBtn, shortcutHint('Go Forward to auth.go', 'app.goForward'))

    // Enabled arrow with an absent label falls back to "Go Back".
    setBackLabel(undefined)
    expectHoverTooltip(backBtn, shortcutHint('Go Back', 'app.goBack'))
  })

  it('skips reading entries and building menu rows while the history popover is closed', () => {
    const entries = vi.fn((): ResolvedNavigationHistoryList => ({
      forward: [],
      current: makeItem('c1', 'auth.go', 'current'),
      back: [makeItem('b1', 'README.md', 'back')],
    }))

    render(() => (
      <NavigationControls
        canGoBack={() => true}
        canGoForward={() => false}
        backLabel={() => 'README.md'}
        forwardLabel={() => undefined}
        onBack={vi.fn()}
        onForward={vi.fn()}
        entries={entries}
        onJumpToVisit={vi.fn()}
      />
    ))

    expect(entries).not.toHaveBeenCalled()
    expect(screen.queryByTestId('nav-history-item')).toBeNull()

    fireEvent.contextMenu(screen.getByTestId('nav-back-button'))
    expect(entries).toHaveBeenCalled()
    expect(screen.getByTestId('nav-history-item')).toBeTruthy()
  })

  it('switches popover rowIcon color to primary-foreground when its menuitem is highlighted', () => {
    const cssSource = readFileSync(
      join(dirname(fileURLToPath(import.meta.url)), 'NavigationControls.css.ts'),
      'utf8',
    )
    expect(cssSource).toMatch(/\[role\^="menuitem"\]:is\(:hover, :focus, \[data-highlighted="true"\]\):not\(:disabled, \[aria-disabled="true"\]\) \$\{rowIcon\}/)
    expect(cssSource).toContain(`color: 'var(--primary-foreground)'`)
  })
})
