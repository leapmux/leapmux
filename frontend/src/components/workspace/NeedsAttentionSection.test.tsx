import type { AttentionItem } from './attentionQueue'
import type { AttentionQueueActions } from './NeedsAttentionSection'
import type { PermissionOption, PermissionPrompt } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController, ProviderSettingChange } from '~/components/chat/providerSettings'
import type { ControlRequest } from '~/stores/control.store'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { CLICK_AFTER_RELEASE_GRACE_MS } from '~/components/common/contextMenuGesture'
import { SHOW_DELAY_MS } from '~/components/common/Tooltip'
import { ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { motion } from '~/styles/tokens'
import { deferred } from '~/test-support/async'
import { hoverForTooltip, stubFitting, stubRect, unhoverTooltip } from '~/test-support/clipStub'
import { ANSWER_SETTLE_MS, NEEDS_ATTENTION_SOFT_CAP, NeedsAttentionPanel, NeedsAttentionSection } from './NeedsAttentionSection'

const toast = vi.hoisted(() => ({ showInfoToast: vi.fn(), showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', () => toast)

const NO_ACTIONS: AttentionQueueActions = { permissionPresets: () => undefined, answer: async () => {}, snooze: async () => {} }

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
    render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={[first, second]} onSelect={() => {}} onDismiss={() => {}} />)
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
      makeItem('four'),
      makeItem('five'),
    ])
    render(() => (
      <NeedsAttentionSection
        actions={NO_ACTIONS}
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
      <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => setItems([two])} />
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
    const view = render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => {}} />)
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
    const above = [makeItem('x'), makeItem('y')]
    const [items, setItems] = createSignal([...above, first, last])
    const view = render(() => (
      <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => setItems([...above, first, last])} />
    ))
    try {
      const oldLast = screen.getByText('Agent last')
      setItems([...above, first, middle, last])
      expect(oldLast.closest('[inert]')).toHaveAttribute('aria-hidden', 'true')
      expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 1 More')
      vi.advanceTimersByTime(1000)
      expect(oldLast).not.toBeInTheDocument()

      const dismiss = screen.getAllByTestId('needs-attention-dismiss')[3]!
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
    const above = [makeItem('x'), makeItem('y')]
    const [items, setItems] = createSignal([...above, first, second, third, fourth])
    const view = render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    try {
      screen.getByTestId('needs-attention-show-more').click()
      const rows = () => screen.getAllByTestId('needs-attention-row').slice(above.length)
      const original = rows()
      setItems([...above, fourth, second, first, third])
      expect(rows()).toEqual([
        original[3],
        original[1],
        original[0],
        original[2],
      ])
      setItems([...above, fourth, third])
      expect(rows()).toEqual([original[3], original[2]])
      expect(screen.getAllByTestId('needs-attention-exit')).toHaveLength(2)
      expect(screen.getByText('Show Less').closest('[inert]')).toBeInTheDocument()
      setItems([...above, second, fourth, third])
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
    const view = render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={onSelect} onDismiss={() => {}} />)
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
        actions={NO_ACTIONS}
        items={[blocker, errorItem, ready]}
        onSelect={onSelect}
        onDismiss={onDismiss}
      />
    ))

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

  it('previews four tabs and reports requests and errors below them', async () => {
    const requests = ['a', 'b', 'c', 'f', 'g'].map(id => makeItem(id, { tier: 'action', dismissable: false }))
    const error = makeItem('d', { tier: 'error', reasonLabel: 'Exited (1)' })
    const ready = makeItem('e')
    const onDismiss = vi.fn()
    render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={[...requests, error, ready]} onSelect={() => {}} onDismiss={onDismiss} />)
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(4)
    await fireEvent.click(screen.getByText('Show 3 More · 1 request · 1 error'))
    await fireEvent.click(screen.getByText('Clear Done'))
    expect(onDismiss).toHaveBeenCalledExactlyOnceWith(ready)
  })

  it('fills an open slot with the next update and resets the preview after the queue shrinks', async () => {
    const request = makeItem('request', { tier: 'action', dismissable: false, timestamp: 0 })
    const newest = makeItem('newest')
    const older = makeItem('older')
    const between = [makeItem('x'), makeItem('y')]
    const [items, setItems] = createSignal([request, ...between, newest, older])
    render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    expect(screen.getByText('Agent newest')).toBeVisible()
    expect(screen.queryByText('Agent older')).toBeNull()
    setItems([...between, newest, older])
    expect(screen.getByText('Agent older')).toBeVisible()
    expect(screen.queryByTestId('needs-attention-show-more')).toBeNull()
    setItems([request, ...between, newest, older])
    await fireEvent.click(screen.getByText('Show 1 More'))
    expect(screen.getByText('Agent older')).toBeVisible()
    setItems([older])
    setItems([request, ...between, newest, older])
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
        actions={NO_ACTIONS}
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
        actions={NO_ACTIONS}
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
        actions={NO_ACTIONS}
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
    const view = render(() => <NeedsAttentionPanel actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => {}} />)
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
})

describe('NeedsAttentionSection answers', () => {
  const ALLOW = { optionId: 'yes', kind: 'allow_once' }
  const DENY = { optionId: 'no', kind: 'reject_once' }
  const ALWAYS = { optionId: 'always', kind: 'allow_always' }

  function request(agentId: string, permission: Partial<PermissionPrompt> = {}, init: Partial<ControlRequest> = {}): ControlRequest {
    return {
      requestId: 'r1',
      agentId,
      claimToken: `${agentId}-token`,
      prompt: { kind: 'permission', permission: { title: 'Bash', command: 'npm test', options: [ALLOW, ALWAYS, DENY], ...permission } },
      editorRole: 'none',
      payload: {},
      ...init,
    }
  }

  function entry(asked: ControlRequest, attentionSeq = 7n): AttentionItem {
    const item = makeItem(asked.agentId, { tier: 'action', reasonLabel: 'Approve Bash', dismissable: false, request: asked })
    return { ...item, tab: { ...item.tab, workerId: 'w1', attentionSeq } as Tab }
  }

  /** A queue whose answers and snoozes remove the entry, as the Worker does. */
  function renderQueue(requests: ControlRequest[], permissionPresets: AttentionQueueActions['permissionPresets'] = () => undefined, settled = true) {
    const [items, setItems] = createSignal(requests.map(asked => entry(asked)))
    const answer = vi.fn(async (asked: ControlRequest, _option: PermissionOption): Promise<unknown> => setItems(all => all.filter(item => item.request !== asked)))
    const snooze = vi.fn(async (item: AttentionItem, _until: Date): Promise<unknown> => setItems(all => all.filter(other => other.key !== item.key)))
    const onSelect = vi.fn()
    const onFocusAfterEmpty = vi.fn()
    const view = render(() => (
      <NeedsAttentionSection
        items={items()}
        onSelect={onSelect}
        onDismiss={() => {}}
        onFocusAfterEmpty={onFocusAfterEmpty}
        actions={{ permissionPresets, answer, snooze }}
      />
    ))
    if (settled) {
      vi.advanceTimersByTime(ANSWER_SETTLE_MS)
      vi.setSystemTime(Date.now() - ANSWER_SETTLE_MS)
    }
    return { ...view, answer, snooze, onSelect, onFocusAfterEmpty, setItems }
  }

  const row = (agentId: string) => within(document.querySelector<HTMLElement>(`[data-tab-id="${agentId}"]`)!)

  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime('2026-12-24T10:00:00Z')
    toast.showWarnToast.mockClear()
  })
  afterEach(() => {
    vi.useRealTimers()
  })
  const settle = (ms = 0) => vi.advanceTimersByTimeAsync(ms)

  it('shows the command, and sends only the one-time answers', async () => {
    const first = request('a')
    const second = request('b', { command: '', input: { file_path: '/repo/x.ts' }, title: 'Edit' })
    const queue = renderQueue([first, second])
    expect(row('a').getByTestId('needs-attention-subject')).toHaveTextContent('npm test')
    expect(row('b').getByTestId('needs-attention-subject')).toHaveTextContent('/repo/x.ts')
    fireEvent.click(row('a').getByRole('button', { name: 'Allow' }))
    await settle(ANSWER_SETTLE_MS)
    fireEvent.click(row('b').getByRole('button', { name: 'Deny' }))
    await settle()
    expect(queue.answer.mock.calls).toEqual([[first, ALLOW], [second, DENY]])
    expect(queue.onSelect).not.toHaveBeenCalled()
  })

  it.each([
    ['only an approval that lasts', [ALWAYS, DENY], 'This prompt offers no one-time approval. Open it to answer.'],
    ['two one-time approvals', [ALLOW, { optionId: 'other', kind: 'allow_once' }, DENY], 'This prompt offers more than one approval. Open it to choose.'],
  ])('turns Allow off for %s', (_, options, reason) => {
    const queue = renderQueue([request('a', { options })])
    const allow = row('a').getByTestId('needs-attention-allow')
    expect(allow).toBeDisabled()
    expect(allow).toHaveAccessibleDescription(reason)
    expect(row('a').getByTestId('needs-attention-deny')).toBeEnabled()
    fireEvent.click(allow)
    expect(queue.answer).not.toHaveBeenCalled()
  })

  it('turns both answers off without a one-time refusal, and while an answer is on its way', () => {
    renderQueue([
      request('lasting', { options: [ALLOW, { optionId: 'never', kind: 'reject_always' }] }),
      request('pending', {}, { responseState: ControlResponseState.PENDING }),
      request('broken', { options: [] }, { payloadFault: 'malformed' }),
    ])
    expect(row('lasting').getByTestId('needs-attention-allow')).toBeEnabled()
    expect(row('lasting').getByTestId('needs-attention-deny')).toHaveAccessibleDescription('This prompt offers no one-time refusal. Open it to answer.')
    for (const agent of ['pending', 'broken']) {
      expect(row(agent).getByTestId('needs-attention-allow')).toBeDisabled()
      expect(row(agent).getByTestId('needs-attention-deny')).toBeDisabled()
    }
    expect(row('pending').getByTestId('needs-attention-deny')).toHaveAccessibleDescription('LeapMux saved your answer, but the agent has not confirmed it yet.')
  })

  it('gives every entry the same form, with short buttons that say what they do', () => {
    renderQueue([request('a'), request('b')])
    for (const agent of ['a', 'b']) {
      const allow = row(agent).getByTestId('needs-attention-allow')
      expect(allow).toHaveTextContent('Allow')
      fireEvent.mouseEnter(allow)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Allow only this request')
      expect(row(agent).getByRole('button', { name: 'Snooze for 30 Minutes' }).textContent).toBe('')
    }
    const [first, second] = screen.getAllByTestId('needs-attention-row')
    expect(first!.className).toBe(second!.className)
  })

  it('names a refusal that also ends the turn', () => {
    renderQueue([request('a', { options: [ALLOW, { ...DENY, endsTurn: true }] })])
    expect(row('a').getByTestId('needs-attention-deny')).toHaveTextContent('Cancel')
  })

  it('says why an answer did not reach the agent, and keeps the entry', async () => {
    const queue = renderQueue([request('a')])
    queue.answer.mockRejectedValueOnce(new Error('the Worker is offline'))
    fireEvent.click(row('a').getByTestId('needs-attention-deny'))
    await settle()
    expect(toast.showWarnToast).toHaveBeenCalledOnce()
    expect(String(toast.showWarnToast.mock.calls[0]?.[1])).toContain('Could not send the answer: the Worker is offline')
    expect(row('a').getByTestId('needs-attention-deny')).toBeEnabled()
  })

  it('ignores the second click of a double click, which reaches the next entry or the next request', async () => {
    const first = request('a')
    const next = request('a', { command: 'rm -rf build' }, { requestId: 'r2', claimToken: 'a-second' })
    const queue = renderQueue([first, request('b', { command: 'ls' })])
    queue.answer.mockImplementationOnce(async () => queue.setItems(([, other]) => [entry(next), other!]))
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    await settle()
    expect(row('a').getByTestId('needs-attention-subject')).toHaveTextContent('rm -rf build')
    expect(row('a').getByTestId('needs-attention-allow')).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    fireEvent.click(row('b').getByTestId('needs-attention-allow'))
    await settle(ANSWER_SETTLE_MS - 1)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    expect(queue.answer).toHaveBeenCalledOnce()

    await settle(1)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    await settle()
    expect(queue.answer).toHaveBeenLastCalledWith(next, ALLOW)
  })

  it('ignores a click just after the first entry of an empty list pushed the rows below it down', async () => {
    const queue = renderQueue([request('a')], undefined, false)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    await settle(ANSWER_SETTLE_MS - 1)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    expect(queue.answer).not.toHaveBeenCalled()
    await settle(1)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    expect(queue.answer).toHaveBeenCalledOnce()
    await settle()
  })

  it('sends one answer for two clicks, while the Worker takes its time', async () => {
    const queue = renderQueue([request('a')])
    const answer = deferred<unknown>()
    queue.answer.mockReturnValueOnce(answer.promise)
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    fireEvent.click(row('a').getByTestId('needs-attention-allow'))
    fireEvent.click(row('a').getByTestId('needs-attention-deny'))
    expect(queue.answer).toHaveBeenCalledOnce()
    answer.reject(new Error('refused'))
    await settle()
    expect(row('a').getByTestId('needs-attention-allow')).toBeEnabled()
  })

  it('moves the focus to the next entry after an answer, and stops a held key there', async () => {
    const queue = renderQueue([request('a'), request('b')])
    const allow = row('a').getByTestId('needs-attention-allow')
    allow.focus()
    fireEvent.keyDown(allow, { key: 'Enter' })
    allow.click()
    await settle()
    const next = row('b').getByRole('button', { name: /Agent b/ })
    expect(next).toHaveFocus()
    // The browser clicks the focused button for each repeat that no handler prevents.
    expect(fireEvent.keyDown(next, { key: 'Enter', repeat: true })).toBe(false)
    fireEvent.keyUp(next, { key: 'Enter' })
    expect(fireEvent.keyDown(next, { key: 'Enter' })).toBe(true)

    await settle(ANSWER_SETTLE_MS)
    const last = row('b').getByTestId('needs-attention-allow')
    last.focus()
    last.click()
    await settle()
    expect(queue.onFocusAfterEmpty).toHaveBeenCalledOnce()
  })

  it('leaves the focus where the user moved it during the answer', async () => {
    const queue = renderQueue([request('a'), request('b')])
    const answer = deferred<unknown>()
    queue.answer.mockReturnValueOnce(answer.promise)
    const allow = row('a').getByTestId('needs-attention-allow')
    allow.focus()
    allow.click()
    const elsewhere = document.body.appendChild(document.createElement('input'))
    elsewhere.focus()
    queue.setItems(([, other]) => [other!])
    answer.resolve(undefined)
    await settle()
    expect(elsewhere).toHaveFocus()
    elsewhere.remove()
  })

  it('gives the whole command in the tooltip when the box cuts it after two lines', () => {
    const command = 'cd backend &&\n  go test -short ./internal/hub/auth/... &&\n  rm -rf ./build'
    renderQueue([request('a', { command })])
    const subject = row('a').getByTestId('needs-attention-subject')
    stubFitting(subject)
    expect(hoverForTooltip(subject), 'a command that fits needs no tooltip').toBeNull()
    unhoverTooltip(subject)

    // Each line is short enough, so the box cuts only the height.
    subject.style.overflowY = 'hidden'
    Object.defineProperties(subject, {
      scrollHeight: { value: 54, configurable: true },
      clientHeight: { value: 36, configurable: true },
    })
    expect(hoverForTooltip(subject)?.textContent).toBe(command)
  })

  it('snoozes for 30 minutes with the label, and for a time from the menu', async () => {
    const queue = renderQueue([request('a'), request('b')])
    const untilOf = (call: number) => queue.snooze.mock.calls[call]?.[1].toISOString()
    fireEvent.click(row('a').getByTestId('needs-attention-snooze'))
    await settle()
    expect(queue.snooze.mock.calls[0]?.[0].key).toBe(makeItem('a').key)
    expect(untilOf(0)).toBe('2026-12-24T10:30:00.000Z')
    expect(document.querySelector('[data-testid="needs-attention-row"][data-tab-id="a"]')).toBeNull()

    const choose = row('b').getByRole('button', { name: 'Choose How Long' })
    fireEvent.click(choose)
    const menu = row('b').getByTestId('needs-attention-snooze-menu')
    expect(within(menu).getAllByRole('menuitem', { hidden: true }).map(item => item.textContent)).toEqual(['30 Minutes', '2 Hours', 'Until Tomorrow at 9:00'])
    fireEvent.click(within(menu).getByText('2 Hours'))
    await settle()
    expect(untilOf(1)).toBe('2026-12-24T12:00:00.000Z')
    expect(queue.answer).not.toHaveBeenCalled()
  })

  it('keeps an entry that the Worker cannot snooze, and says so', async () => {
    const queue = renderQueue([request('a')])
    queue.snooze.mockRejectedValueOnce(new Error('offline'))
    fireEvent.click(row('a').getByTestId('needs-attention-snooze'))
    await settle()
    expect(row('a').getByTestId('needs-attention-snooze')).toBeEnabled()
    expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Cannot snooze the entry', expect.any(Error))
  })

  it('offers only the snooze for a question, and no snooze without an event of the tab', () => {
    const question = { ...request('q'), prompt: { kind: 'question', questions: [] } } as ControlRequest
    const [items] = createSignal([entry(question), entry(request('new'), 0n)])
    render(() => <NeedsAttentionSection actions={NO_ACTIONS} items={items()} onSelect={() => {}} onDismiss={() => {}} />)
    expect(row('q').queryByTestId('needs-attention-allow')).toBeNull()
    expect(row('q').queryByTestId('needs-attention-subject')).toBeNull()
    expect(row('q').getByTestId('needs-attention-snooze')).toBeEnabled()
    expect(row('new').getByTestId('needs-attention-allow')).toBeEnabled()
    expect(row('new').queryByTestId('needs-attention-snooze')).toBeNull()
  })

  describe('with permission presets', () => {
    const SMART = { sets: { permissionMode: 'auto' } }
    const BYPASS = { sets: { permissionMode: 'bypassPermissions' } }
    const apply = vi.fn(async (_change: ProviderSettingChange) => {})
    const both: PermissionPresetController = { smart: SMART, bypass: BYPASS, apply }
    const chevron = (agentId: string) => row(agentId).queryByTestId('needs-attention-allow-choose')
    const menuItems = (agentId: string) => within(row(agentId).getByTestId('needs-attention-allow-menu')).getAllByRole('menuitem', { hidden: true })
    const choose = (agentId: string, name: string) => {
      fireEvent.click(chevron(agentId)!)
      fireEvent.click(menuItems(agentId).find(item => item.textContent === name)!)
    }

    beforeEach(() => {
      apply.mockReset()
      apply.mockResolvedValue(undefined)
    })

    // The order in the DOM is the order on the screen, and `Tab` follows it.
    it.each<[string, ControlRequest, string[]]>([
      ['a permission', request('a'), ['Snooze for 30 Minutes', 'Choose How Long', 'Deny', 'Allow', 'More Ways to Allow']],
      ['a refusal that ends the turn', request('a', { options: [ALLOW, { ...DENY, endsTurn: true }] }), ['Snooze for 30 Minutes', 'Choose How Long', 'Cancel', 'Allow', 'More Ways to Allow']],
      ['a question', { ...request('a'), prompt: { kind: 'question', questions: [] } } as ControlRequest, ['Snooze for 30 Minutes', 'Choose How Long']],
    ])('puts Allow last and the snooze first for %s', (_label, asked, names) => {
      renderQueue([asked], () => both)
      const actions = row('a').getByTestId('needs-attention-snooze').closest<HTMLElement>('[data-testid="needs-attention-actions"]')!
      const buttons = [...actions.querySelectorAll('button[data-testid]')]
      for (const [i, button] of buttons.entries())
        expect(button).toHaveAccessibleName(names[i])
      expect(buttons).toHaveLength(names.length)
    })

    // The menu then covers the entries below it, and not the chat beside the sidebar.
    it('lines each menu up with the outer edge of its split button', () => {
      renderQueue([request('a')], () => both)
      const open = (group: string, menu: string, edges: Partial<DOMRect>) => {
        const box = { top: 100, bottom: 124, height: 24 }
        stubRect(row('a').getByRole('group', { name: group }), { ...box, ...edges })
        const more = row('a').getByTestId(`needs-attention-${menu}-choose`)
        stubRect(more, { ...box, left: edges.right! - 20, right: edges.right!, width: 20 })
        const popover = row('a').getByTestId(`needs-attention-${menu}-menu`)
        stubRect(popover, { width: 200, height: 80 })
        fireEvent.click(more)
        return popover.style.left
      }
      expect(open('Snooze', 'snooze', { left: 8, right: 56, width: 48 })).toBe('8px')
      expect(open('Allow', 'allow', { left: 160, right: 240, width: 80 })).toBe('40px')
    })

    it.each<[string, PermissionPresetController | undefined, string[]]>([
      ['a provider with both presets', both, ['Allow and Use Smart Permissions', 'Allow and Use Bypass Permissions']],
      ['a provider with Bypass only', { bypass: BYPASS, apply }, ['Allow and Use Bypass Permissions']],
      ['an agent that already uses Smart', { ...both, active: 'smart' }, ['Allow and Use Bypass Permissions']],
      ['a provider without a preset', undefined, []],
      ['an agent that already uses its only preset', { bypass: BYPASS, apply, active: 'bypass' }, []],
      ['presets that nobody can apply', { smart: SMART }, []],
    ])('offers the presets of %s', (_, presets, labels) => {
      renderQueue([request('a'), request('b')], () => presets)
      // The open entry and the short ones offer the same.
      for (const agent of ['a', 'b']) {
        expect(row(agent).getByTestId('needs-attention-allow')).toBeEnabled()
        if (labels.length === 0) {
          expect(chevron(agent)).toBeNull()
          continue
        }
        expect(chevron(agent)).toHaveAccessibleName('More Ways to Allow')
        expect(menuItems(agent).map(item => item.textContent)).toEqual(labels)
      }
    })

    it('offers no preset for a prompt whose options are separate decisions', () => {
      renderQueue([request('a', { independentOptions: true })], () => both)
      expect(row('a').getByTestId('needs-attention-allow')).toBeEnabled()
      expect(chevron('a')).toBeNull()
    })

    it('shows the menu when the option catalog arrives, and keeps the focus on the button', () => {
      const [presets, setPresets] = createSignal<PermissionPresetController>()
      render(() => <NeedsAttentionSection actions={{ ...NO_ACTIONS, permissionPresets: () => presets() }} items={[entry(request('a'))]} onSelect={() => {}} onDismiss={() => {}} />)
      const allow = row('a').getByTestId('needs-attention-allow')
      allow.focus()
      expect(chevron('a')).toBeNull()
      setPresets(both)
      expect(chevron('a')).toBeInTheDocument()
      expect(allow).toBeInTheDocument()
      expect(allow).toHaveFocus()
    })

    it('selects the preset after the agent has the one-time approval', async () => {
      const asked = request('a')
      const queue = renderQueue([asked, request('b')], () => both)
      const answer = deferred<unknown>()
      queue.answer.mockReturnValueOnce(answer.promise)
      choose('a', 'Allow and Use Smart Permissions')
      await settle()
      expect(queue.answer).toHaveBeenCalledExactlyOnceWith(asked, ALLOW)
      expect(apply, 'a provider can restart for the preset, so the answer comes first').not.toHaveBeenCalled()
      answer.resolve(undefined)
      await settle()
      expect(apply).toHaveBeenCalledExactlyOnceWith({ ...SMART, permissionPreset: 'smart' })
      expect(toast.showWarnToast).not.toHaveBeenCalled()
    })

    it('changes no permissions with Allow, Deny, or a refused approval', async () => {
      const queue = renderQueue([request('a'), request('b'), request('c')], () => both)
      queue.answer.mockRejectedValueOnce(new Error('the Worker is offline'))
      choose('a', 'Allow and Use Bypass Permissions')
      await settle()
      expect(String(toast.showWarnToast.mock.calls[0]?.[1])).toContain('Could not send the answer: the Worker is offline')
      expect(row('a').getByTestId('needs-attention-allow')).toBeEnabled()
      fireEvent.click(row('b').getByTestId('needs-attention-allow'))
      await settle(ANSWER_SETTLE_MS)
      fireEvent.click(row('c').getByTestId('needs-attention-deny'))
      await settle()
      expect(queue.answer).toHaveBeenCalledTimes(3)
      expect(apply).not.toHaveBeenCalled()
    })

    it('keeps the approval when only the preset fails, and blames no answer for it', async () => {
      const queue = renderQueue([request('a'), request('b')], () => both)
      apply.mockRejectedValueOnce(new Error('the agent refused the mode'))
      choose('a', 'Allow and Use Smart Permissions')
      await settle()
      expect(queue.answer).toHaveBeenCalledOnce()
      expect(document.querySelector('[data-testid="needs-attention-row"][data-tab-id="a"]')).toBeNull()
      const messages = toast.showWarnToast.mock.calls.map(call => call.join(' '))
      expect(messages).toEqual([expect.stringContaining('the agent refused the mode')])
      expect(messages[0]).not.toContain('Could not send the answer')
    })

    it('does not make the next prompt of the agent wait for the preset', async () => {
      const next = request('a', { command: 'ls' }, { requestId: 'r2', claimToken: 'a-second' })
      const queue = renderQueue([request('a')], () => both)
      queue.answer.mockImplementationOnce(async () => queue.setItems([entry(next)]))
      const applied = deferred<void>()
      apply.mockReturnValueOnce(applied.promise)
      choose('a', 'Allow and Use Smart Permissions')
      await settle(ANSWER_SETTLE_MS)
      expect(apply).toHaveBeenCalledOnce()
      expect(row('a').getByTestId('needs-attention-allow')).toBeEnabled()
      applied.resolve()
    })

    it.each([
      ['no one-time approval', { options: [ALWAYS, DENY] }, {}, 'This prompt offers no one-time approval. Open it to answer.'],
      ['an answer on its way', {}, { responseState: ControlResponseState.PENDING }, 'LeapMux saved your answer, but the agent has not confirmed it yet.'],
    ])('turns the menu off with the button for %s', (_, permission, init, reason) => {
      const queue = renderQueue([request('a', permission, init)], () => both)
      expect(row('a').getByTestId('needs-attention-allow')).toBeDisabled()
      expect(chevron('a')).toBeDisabled()
      expect(chevron('a')).toHaveAccessibleName('More Ways to Allow')
      expect(chevron('a')).toHaveAccessibleDescription(reason)
      choose('a', 'Allow and Use Smart Permissions')
      expect(queue.answer).not.toHaveBeenCalled()
    })

    it('sends one answer while the Worker takes its time', async () => {
      const queue = renderQueue([request('a')], () => both)
      const answer = deferred<unknown>()
      queue.answer.mockReturnValueOnce(answer.promise)
      choose('a', 'Allow and Use Smart Permissions')
      fireEvent.click(menuItems('a')[1]!)
      fireEvent.click(row('a').getByTestId('needs-attention-allow'))
      expect(chevron('a')).toBeDisabled()
      expect(queue.answer).toHaveBeenCalledOnce()
      answer.resolve(undefined)
      await settle()
      expect(apply).toHaveBeenCalledOnce()
    })

    it('ignores the menu just after the entries moved, and closes it for another request', async () => {
      const queue = renderQueue([request('a')], () => both)
      fireEvent.click(chevron('a')!)
      const menu = row('a').getByTestId('needs-attention-allow-menu')
      expect(menu.matches(':popover-open')).toBe(true)
      const next = request('a', { command: 'rm -rf build' }, { requestId: 'r2', claimToken: 'a-second' })
      queue.setItems([entry(next)])
      expect(row('a').getByTestId('needs-attention-subject')).toHaveTextContent('rm -rf build')
      expect(menu.matches(':popover-open'), 'the user opened the menu for the first command').toBe(false)

      choose('a', 'Allow and Use Bypass Permissions')
      expect(menu.matches(':popover-open')).toBe(false)
      await settle(ANSWER_SETTLE_MS - 1)
      fireEvent.click(menuItems('a')[1]!)
      expect(queue.answer).not.toHaveBeenCalled()
      await settle(1)
      choose('a', 'Allow and Use Bypass Permissions')
      await settle()
      expect(queue.answer).toHaveBeenCalledExactlyOnceWith(next, ALLOW)
      expect(apply).toHaveBeenCalledExactlyOnceWith({ ...BYPASS, permissionPreset: 'bypass' })
    })

    it('answers once for a held key, which opens the menu or chooses in it', async () => {
      const queue = renderQueue([request('a'), request('b')], () => both)
      const open = chevron('a')!
      open.focus()
      fireEvent.keyDown(open, { key: 'Enter' })
      open.click()
      const [smart] = menuItems('a')
      smart!.focus()
      // The browser clicks the focused item for each repeat that no handler prevents.
      expect(fireEvent.keyDown(smart!, { key: 'Enter', repeat: true })).toBe(false)
      fireEvent.keyUp(smart!, { key: 'Enter' })
      expect(queue.answer).not.toHaveBeenCalled()

      expect(fireEvent.keyDown(smart!, { key: 'Enter' })).toBe(true)
      smart!.click()
      await settle()
      const next = row('b').getByRole('button', { name: /Agent b/ })
      expect(next).toHaveFocus()
      expect(fireEvent.keyDown(next, { key: 'Enter', repeat: true })).toBe(false)
      expect(queue.answer).toHaveBeenCalledOnce()
      expect(queue.onSelect).not.toHaveBeenCalled()
    })
  })
})
