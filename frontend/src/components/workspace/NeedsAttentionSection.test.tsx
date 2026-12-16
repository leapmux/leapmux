import type { AttentionItem } from './attentionQueue'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { CLICK_AFTER_RELEASE_GRACE_MS } from '~/components/common/contextMenuGesture'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { motion } from '~/styles/tokens'
import { NEEDS_ATTENTION_SOFT_CAP, NeedsAttentionSection } from './NeedsAttentionSection'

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
    subtitle: 'Backend · app / main',
    pendingCount: 0,
    timestamp: 100,
    dismissable: true,
    ...overrides,
  }
}

describe('NeedsAttentionSection', () => {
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

    const rows = screen.getAllByTestId('needs-attention-row')
    expect(rows).toHaveLength(3)
    expect(within(rows[0]!).queryByTestId('needs-attention-reason')).toBeNull()
    expect(rows[0]!).toHaveAttribute('aria-label', 'Agent a1 — Needs permission (Backend · app / main)')
    expect(rows[0]!).toHaveAttribute('data-tier', 'action')
    expect(within(rows[0]!).queryByTestId('needs-attention-dismiss')).toBeNull()
    expect(rows[1]!).toHaveAttribute('data-tier', 'error')
    expect(within(rows[1]!).getByTestId('needs-attention-dismiss')).toBeInTheDocument()
    expect(rows[2]!).toHaveAttribute('data-tier', 'ready')
    expect(within(rows[2]!).getByTestId('needs-attention-dismiss')).toBeInTheDocument()

    await fireEvent.click(rows[0]!)
    expect(onSelect).toHaveBeenCalledWith(blocker)

    await fireEvent.click(within(rows[1]!).getByTestId('needs-attention-dismiss'))
    expect(onDismiss).toHaveBeenCalledWith(errorItem)

    await fireEvent.click(within(rows[2]!).getByTestId('needs-attention-dismiss'))
    expect(onDismiss).toHaveBeenCalledWith(ready)
    expect(onSelect).toHaveBeenCalledTimes(1)
  })

  it('caps the initial list at NEEDS_ATTENTION_SOFT_CAP and expands on Show N more', async () => {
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
    expect(showMore).toHaveTextContent('Show 2 more')

    await fireEvent.click(showMore)
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(NEEDS_ATTENTION_SOFT_CAP + 2)
    expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show less')

    await fireEvent.click(screen.getByTestId('needs-attention-show-more'))
    expect(screen.getAllByTestId('needs-attention-row')).toHaveLength(NEEDS_ATTENTION_SOFT_CAP)
    expect(screen.getByTestId('needs-attention-show-more')).toHaveTextContent('Show 2 more')
  })

  it('does not intercept Enter or Space when focus is on the nested dismiss button', async () => {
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

    const row = screen.getByTestId('needs-attention-row')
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

      // Long-pressing the nested Dismiss button must not arm row click suppression.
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
