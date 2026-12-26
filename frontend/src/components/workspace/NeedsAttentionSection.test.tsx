import type { AttentionItem } from './attentionQueue'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { CLICK_AFTER_RELEASE_GRACE_MS } from '~/components/common/contextMenuGesture'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { motion } from '~/styles/tokens'
import { NEEDS_ATTENTION_SOFT_CAP, NeedsAttentionPanel, NeedsAttentionSection } from './NeedsAttentionSection'

function makeItem(id: string, overrides: Partial<AttentionItem> = {}): AttentionItem {
  const tab = {
    type: TabType.AGENT,
    id,
    title: `Agent ${id}`,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0',
  } as Tab
  return {
    key: `${TabType.AGENT}:${id}`,
    tab,
    workspaceId: 'ws-1',
    workspaceTitle: 'Backend',
    tier: 'ready',
    reasonLabel: 'Ready',
    subtitle: 'Backend · app · main',
    pendingCount: 0,
    timestamp: 100,
    dismissable: true,
    ...overrides,
  }
}

describe('NeedsAttentionSection', () => {
  it('keeps same-title tabs distinguishable and exposes their event time to keyboard users', () => {
    const first = makeItem('a', { subtitle: 'Backend · app · fix' })
    const second = makeItem('b', {
      tab: { ...first.tab, id: 'b' } as Tab,
      subtitle: 'Backend · app · main',
    })
    render(() => <NeedsAttentionSection items={[first, second]} onSelect={() => {}} onDismiss={() => {}} />)
    const rows = screen.getAllByTestId('needs-attention-row')
    expect(rows[0]).toHaveTextContent('Backend · app · fix')
    expect(rows[1]).toHaveTextContent('Backend · app · main')
    const open = within(rows[0]!).getByRole('button', { name: /Agent a/ })
    expect(open).toHaveAttribute('aria-description', formatLocalDateTime(new Date(first.timestamp)))
    expect(open).not.toContainElement(within(rows[0]!).getByRole('button', { name: 'Dismiss' }))
  })

  it('keeps keyboard focus in the queue when dismissing an item or clearing updates', async () => {
    const request = makeItem('request', { tier: 'action', dismissable: false })
    const [items, setItems] = createSignal([
      makeItem('one'),
      makeItem('two'),
      makeItem('three'),
      request,
    ])
    render(() => (
      <NeedsAttentionSection
        items={items()}
        onSelect={() => {}}
        onDismiss={item => setItems(prev => prev.filter(other => other.key !== item.key))}
      />
    ))
    const dismiss = screen.getAllByTestId('needs-attention-dismiss')[0]!
    dismiss.focus()
    dismiss.click()
    await vi.waitFor(() => expect(screen.getByRole('button', { name: /Agent two/ })).toHaveFocus())
    screen.getByTestId('needs-attention-show-more').click()
    const clear = screen.getByTestId('needs-attention-clear-done')
    clear.focus()
    clear.click()
    await vi.waitFor(() => expect(screen.getByRole('button', { name: /Agent request/ })).toHaveFocus())
  })

  it('keeps the same survivor focused while the dismissed row fades and retires', async () => {
    vi.useFakeTimers()
    const one = makeItem('one')
    const two = makeItem('two')
    const [items, setItems] = createSignal([one, two])
    const view = render(() => (
      <NeedsAttentionSection items={items()} onSelect={() => {}} onDismiss={() => setItems([two])} />
    ))
    try {
      const survivor = screen.getByRole('button', { name: /Agent two/ })
      const dismiss = screen.getAllByTestId('needs-attention-dismiss')[0]!
      dismiss.focus()
      dismiss.click()
      await Promise.resolve()
      expect(survivor).toHaveFocus()
      expect(dismiss.closest('[inert]')).toHaveAttribute('aria-hidden', 'true')
      expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(1)
      vi.advanceTimersByTime(1000)
      expect(dismiss).not.toBeInTheDocument()
      expect(survivor).toHaveFocus()
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('cancels a pending exit on a quick return and keeps the latest row data', () => {
    vi.useFakeTimers()
    const one = makeItem('one')
    const two = makeItem('two')
    const [items, setItems] = createSignal([one])
    const view = render(() => <NeedsAttentionSection items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    try {
      const survivor = screen.getByText('Agent one')
      setItems([one, two])
      const second = screen.getByText('Agent two')
      setItems([one])
      expect(second.closest('[inert]')).toBeInTheDocument()
      setItems([
        one,
        { ...two, reasonLabel: 'Finished again' },
      ])
      vi.advanceTimersByTime(1000)
      expect(second.closest('[inert]')).toBeNull()
      expect(survivor).toBeInTheDocument()
      expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(2)
      expect(screen.getByText('Finished again')).toBeVisible()
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('retains displaced rows and the previous footer only until the slide ends', async () => {
    vi.useFakeTimers()
    const first = makeItem('first')
    const middle = makeItem('middle')
    const last = makeItem('last')
    const [items, setItems] = createSignal([first, last])
    const view = render(() => (
      <NeedsAttentionSection items={items()} onSelect={() => {}} onDismiss={() => setItems([first, last])} />
    ))
    try {
      const oldLast = screen.getByText('Agent last')
      setItems([first, middle, last])
      expect(oldLast.closest('[inert]')).toHaveAttribute('aria-hidden', 'true')
      expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 1 More')
      vi.advanceTimersByTime(1000)
      expect(oldLast).not.toBeInTheDocument()

      const dismiss = screen.getAllByTestId('needs-attention-dismiss')[1]!
      dismiss.focus()
      dismiss.click()
      await Promise.resolve()
      expect(screen.getByRole('button', { name: /Agent last/ })).toHaveFocus()
      expect(dismiss.closest('[inert]')).toBeInTheDocument()
      const footer = screen.getByText('Show 1 More')
      expect(footer.closest('[inert]')).toBeInTheDocument()
      expect(screen.queryByTestId('needs-attention-show-more')).toBeNull()
      vi.advanceTimersByTime(1000)
      expect(footer).not.toBeInTheDocument()
      expect(dismiss).not.toBeInTheDocument()
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('preserves keyed rows through reorders, multiple removals and a new arrival during an exit', () => {
    vi.useFakeTimers()
    const first = makeItem('first')
    const second = makeItem('second')
    const third = makeItem('third')
    const fourth = makeItem('fourth')
    const [items, setItems] = createSignal([first, second, third, fourth])
    const view = render(() => <NeedsAttentionSection items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    try {
      screen.getByTestId('needs-attention-show-more').click()
      const rows = () => screen.getAllByTestId('needs-attention-row')
      const original = rows()
      setItems([fourth, second, first, third])
      expect(rows()).toEqual([
        original[3],
        original[1],
        original[0],
        original[2],
      ])
      setItems([fourth, third])
      expect(rows()).toEqual([original[3], original[2]])
      expect(screen.getAllByTestId('needs-attention-exit')).toHaveLength(2)
      expect(screen.getByText('Show Less').closest('[inert]')).toBeInTheDocument()
      setItems([second, fourth, third])
      vi.advanceTimersByTime(1000)
      expect(rows()).toEqual([original[1], original[3]])
      expect(screen.queryByTestId('needs-attention-exit')).toBeNull()
      expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 1 More')
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('shows a compact clock with the event time and removes it when the same tab loses its timestamp', () => {
    vi.useFakeTimers()
    const timestamp = Date.now() - 50_000
    const initial = makeItem('clock', { timestamp })
    const [items, setItems] = createSignal([initial])
    const onSelect = vi.fn()
    const view = render(() => <NeedsAttentionSection items={items()} onSelect={onSelect} onDismiss={() => {}} />)
    try {
      const row = screen.getByTestId('needs-attention-row')
      expect(screen.getByRole('button', { name: /Agent clock/ })).toHaveAttribute('aria-description', formatLocalDateTime(new Date(timestamp)))
      const age = within(row).getByText('50s')
      expect(age.querySelector('svg')).toBeInTheDocument()
      expect(row.querySelector('[data-widest-age]')).toBeNull()
      fireEvent.mouseEnter(age)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent(formatLocalDateTime(new Date(timestamp)))
      vi.advanceTimersByTime(15_000)
      expect(age.textContent?.trim()).toBe('1m')
      fireEvent.click(age)
      expect(onSelect).toHaveBeenCalledExactlyOnceWith(initial)
      const title = within(row).getByText('Agent clock').parentElement!
      for (const unavailable of [0, -1, Number.NaN, Number.MAX_VALUE]) {
        setItems([
          makeItem('clock', { timestamp: unavailable }),
        ])
        expect(title).toHaveTextContent(/^Agent clock$/)
        expect(title.querySelector('svg')).toBeNull()
      }
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('renders rows with tier metadata, fires onSelect on click, and offers dismiss only on dismissable items', async () => {
    const onSelect = vi.fn()
    const onDismiss = vi.fn()
    const blocker = makeItem('a1', {
      tier: 'action',
      reasonLabel: 'Needs permission',
      dismissable: false,
    })
    const errorItem = makeItem('t1', {
      tier: 'error',
      reasonLabel: 'Exited (1)',
      dismissable: true,
    })
    const ready = makeItem('a2', {
      tier: 'ready',
      reasonLabel: 'Ready',
      dismissable: true,
    })

    render(() => (
      <NeedsAttentionSection
        items={[blocker, errorItem, ready]}
        onSelect={onSelect}
        onDismiss={onDismiss}
      />
    ))

    await fireEvent.click(screen.getByTestId('needs-attention-show-more'))
    const rows = screen.getAllByTestId('needs-attention-row')
    expect(rows).toHaveLength(3)
    expect(within(rows[0]!).getByTestId('needs-attention-reason')).toHaveTextContent('Needs permission')
    expect(within(rows[0]!).getByRole('button')).toHaveAttribute('aria-label', 'Agent a1 — Needs permission (Backend · app · main)')
    expect(rows[0]!).toHaveAttribute('data-tier', 'action')
    expect(within(rows[0]!).queryByTestId('needs-attention-dismiss')).toBeNull()
    expect(rows[1]!).toHaveAttribute('data-tier', 'error')
    expect(within(rows[1]!).getByTestId('needs-attention-dismiss')).toBeInTheDocument()
    expect(rows[2]!).toHaveAttribute('data-tier', 'ready')
    expect(within(rows[2]!).getByTestId('needs-attention-dismiss')).toBeInTheDocument()

    await fireEvent.click(within(rows[0]!).getByRole('button'))
    expect(onSelect).toHaveBeenCalledWith(blocker)

    await fireEvent.click(within(rows[1]!).getByTestId('needs-attention-dismiss'))
    expect(onDismiss).toHaveBeenCalledWith(errorItem)

    await fireEvent.click(within(rows[2]!).getByTestId('needs-attention-dismiss'))
    expect(onDismiss).toHaveBeenCalledWith(ready)
    expect(onSelect).toHaveBeenCalledTimes(1)
  })

  it('previews two tabs and reports requests and errors below them', async () => {
    const requests = ['a', 'b', 'c'].map(id => makeItem(id, { tier: 'action', dismissable: false }))
    const error = makeItem('d', { tier: 'error', reasonLabel: 'Exited (1)' })
    const ready = makeItem('e')
    const onDismiss = vi.fn()
    render(() => <NeedsAttentionSection items={[...requests, error, ready]} onSelect={() => {}} onDismiss={onDismiss} />)
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(2)
    await fireEvent.click(screen.getByText('Show 3 More · 1 request · 1 error'))
    await fireEvent.click(screen.getByText('Clear Done'))
    expect(onDismiss).toHaveBeenCalledExactlyOnceWith(ready)
  })

  it('fills an open slot with the next update and resets the preview after the queue shrinks', async () => {
    const request = makeItem('request', { tier: 'action', dismissable: false, timestamp: 0 })
    const newest = makeItem('newest')
    const older = makeItem('older')
    const [items, setItems] = createSignal([request, newest, older])
    render(() => <NeedsAttentionSection items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    expect(screen.getByText('Agent newest')).toBeVisible()
    expect(screen.queryByText('Agent older')).toBeNull()
    setItems([newest, older])
    expect(screen.getByText('Agent older')).toBeVisible()
    expect(screen.queryByTestId('needs-attention-show-more')).toBeNull()
    setItems([request, newest, older])
    await fireEvent.click(screen.getByText('Show 1 More'))
    expect(screen.getByText('Agent older')).toBeVisible()
    setItems([older])
    setItems([request, newest, older])
    expect(screen.getByText('Agent older').closest('[inert]')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /Agent older/ })).toBeNull()
    await vi.waitFor(() => expect(screen.queryByText('Agent older')).toBeNull())
    setItems([])
    expect(screen.queryByTestId('needs-attention-row')).toBeNull()
  })

  it('caps the initial list at NEEDS_ATTENTION_SOFT_CAP and expands on Show N More', async () => {
    const items = Array.from({ length: NEEDS_ATTENTION_SOFT_CAP + 2 }, (_, idx) => makeItem(`a${idx + 1}`))

    render(() => (
      <NeedsAttentionSection
        items={items}
        onSelect={() => {}}
        onDismiss={() => {}}
      />
    ))

    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(NEEDS_ATTENTION_SOFT_CAP)
    const showMore = screen.getByTestId('needs-attention-show-more')
    expect(showMore).toHaveTextContent('Show 2 More')

    await fireEvent.click(showMore)
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(NEEDS_ATTENTION_SOFT_CAP + 2)
    expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show Less')

    await fireEvent.click(screen.getByTestId('needs-attention-show-more'))
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(NEEDS_ATTENTION_SOFT_CAP)
    expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 2 More')
  })

  it('does not intercept Enter or Space when focus is on the dismiss button', async () => {
    const onSelect = vi.fn()
    const onDismiss = vi.fn()
    const ready = makeItem('a2', { dismissable: true })

    render(() => (
      <NeedsAttentionSection
        items={[ready]}
        onSelect={onSelect}
        onDismiss={onDismiss}
      />
    ))

    const dismiss = screen.getByTestId('needs-attention-dismiss')
    const enterNotPrevented = fireEvent.keyDown(dismiss, { key: 'Enter', bubbles: true, cancelable: true })
    const spaceNotPrevented = fireEvent.keyDown(dismiss, { key: ' ', bubbles: true, cancelable: true })

    expect(enterNotPrevented).toBe(true)
    expect(spaceNotPrevented).toBe(true)
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('ignores touch long-press and right-click while still selecting on a normal tap', () => {
    const onSelect = vi.fn()
    const ready = makeItem('a1')
    render(() => (
      <NeedsAttentionSection
        items={[ready]}
        onSelect={onSelect}
        onDismiss={() => {}}
      />
    ))

    const row = screen.getByRole('button', { name: /Agent a1/ })
    const dismiss = screen.getByTestId('needs-attention-dismiss')
    const touchPointer = (pointerId: number, isPrimary = true) => ({
      pointerType: 'touch',
      isPrimary,
      button: 0,
      pointerId,
    })
    const nowSpy = vi.spyOn(performance, 'now')
    try {
      // Touch long-press (>= motion.longPress) followed by synthetic click must not select.
      nowSpy.mockReturnValue(1000)
      fireEvent.pointerDown(row, touchPointer(1))
      // A secondary finger/palm contact during the hold must not defeat primary suppression.
      fireEvent.pointerDown(row, touchPointer(99, false))
      nowSpy.mockReturnValue(1000 + motion.longPress)
      fireEvent.pointerUp(row, touchPointer(1))
      fireEvent.click(row)
      expect(onSelect).not.toHaveBeenCalled()

      // Right-click must not select.
      fireEvent.contextMenu(row)
      expect(onSelect).not.toHaveBeenCalled()

      // Normal short touch tap selects.
      nowSpy.mockReturnValue(3000)
      fireEvent.pointerDown(row, touchPointer(2))
      nowSpy.mockReturnValue(3060)
      fireEvent.pointerUp(row, touchPointer(2))
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(1)
      expect(onSelect).toHaveBeenCalledWith(ready)

      // Touch contextmenu raised before pointerup suppresses trailing click even on shorter holds.
      nowSpy.mockReturnValue(4000)
      fireEvent.pointerDown(row, touchPointer(3))
      fireEvent.contextMenu(row)
      nowSpy.mockReturnValue(4200)
      fireEvent.pointerUp(row, touchPointer(3))
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(1)

      // Touch long-press with no trailing synthetic click expires after the grace period so later clicks work.
      nowSpy.mockReturnValue(5000)
      fireEvent.pointerDown(row, touchPointer(4))
      nowSpy.mockReturnValue(5000 + motion.longPress)
      fireEvent.pointerUp(row, touchPointer(4))
      nowSpy.mockReturnValue(5000 + motion.longPress + CLICK_AFTER_RELEASE_GRACE_MS + 10)
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(2)

      // Long-pressing the sibling Dismiss button must not arm row click suppression.
      nowSpy.mockReturnValue(7000)
      fireEvent.pointerDown(dismiss, touchPointer(5))
      nowSpy.mockReturnValue(7000 + motion.longPress)
      fireEvent.pointerUp(dismiss, touchPointer(5))
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(3)

      // Off-row pointerup clears touchPress so a later keyboard contextmenu does not suppress click.
      nowSpy.mockReturnValue(9000)
      fireEvent.pointerDown(row, touchPointer(6))
      nowSpy.mockReturnValue(9050)
      fireEvent.pointerUp(document, touchPointer(6))
      nowSpy.mockReturnValue(9050 + CLICK_AFTER_RELEASE_GRACE_MS + 10)
      fireEvent.contextMenu(row)
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(4)

      // Cancelled touch resets press state so a subsequent click selects normally.
      nowSpy.mockReturnValue(11000)
      fireEvent.pointerDown(row, touchPointer(7))
      fireEvent.pointerCancel(row, touchPointer(7))
      fireEvent.click(row)
      expect(onSelect).toHaveBeenCalledTimes(5)
    }
    finally {
      nowSpy.mockRestore()
    }
  })
})

describe('NeedsAttentionPanel', () => {
  it('keeps the outgoing rows inert and cancels their removal when updates return', () => {
    vi.useFakeTimers()
    const [items, setItems] = createSignal([
      makeItem('first'),
    ])
    const view = render(() => <NeedsAttentionPanel items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    try {
      const first = screen.getByText('Agent first')
      setItems([])
      expect(first.closest('[inert]')).toHaveAttribute('aria-hidden', 'true')
      setItems([
        makeItem('second'),
      ])
      expect(first.closest('[inert]')).toHaveAttribute('aria-hidden', 'true')
      vi.advanceTimersByTime(1000)
      expect(first).not.toBeInTheDocument()
      expect(screen.getByText('Agent second').closest('[inert]')).toBeNull()
      setItems([])
      vi.advanceTimersByTime(1000)
      expect(screen.queryByTestId('needs-attention-list')).toBeNull()
    }
    finally {
      view.unmount()
      vi.useRealTimers()
    }
  })

  it('shows a WorkerIcon on Needs Attention rows only when multiple Workers exist', () => {
    workerInfoStore.applyIdentity('w-1', { icon: 'os:linux', color: WorkerColor.ORANGE })
    const makeRegistry = (ids: string[]): WorkerRegistry => ({
      workers: () => ids.map(id => ({ id, online: true }) as unknown as Worker),
      sshGatewayWorkers: () => [],
      loaded: () => true,
      error: () => null,
      refetch: async () => {},
      openRegisterWorker: () => {},
      openConnectSsh: () => {},
    })
    const baseItem = makeItem('a1')
    const itemWithWorker: AttentionItem = {
      ...baseItem,
      tab: { ...baseItem.tab, workerId: 'w-1' } as Tab,
    }

    try {
      const single = render(() => (
        <WorkerRegistryProvider registry={makeRegistry(['w-1'])}>
          <NeedsAttentionSection items={[itemWithWorker]} onSelect={() => {}} onDismiss={() => {}} />
        </WorkerRegistryProvider>
      ))
      expect(single.container.querySelector('[data-testid="worker-icon"]')).toBeNull()
      single.unmount()

      const multi = render(() => (
        <WorkerRegistryProvider registry={makeRegistry(['w-1', 'w-2'])}>
          <NeedsAttentionSection items={[itemWithWorker]} onSelect={() => {}} onDismiss={() => {}} />
        </WorkerRegistryProvider>
      ))
      const icon = multi.container.querySelector('[data-testid="worker-icon"]')
      expect(icon).toBeTruthy()
      expect(icon!.getAttribute('data-worker-icon')).toBe('os:linux')
      multi.unmount()
    }
    finally {
      workerInfoStore.removeName('w-1')
    }
  })
})
