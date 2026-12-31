import type { ChatScrollVirtualizer } from './useChatScroll'
import type { ScrollAnchor } from '~/stores/chatTypes'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { deferred, flush, inRoot } from '~/test-support/async'
import { triggerResizeObserversSync } from '~/test-support/resizeObserverStub'
import { placementScrollTop } from './createLayoutShift'
import { useChatScroll } from './useChatScroll'
import { installScrollTestEnv, makeFakeScrollDiv, messagesAtSeqs, mountScrollHarness, rowMessages, settledValue, virtualizerNoOps, withContentAnchors, withStaticAdmission } from './useChatScroll.testkit'

installScrollTestEnv()

/**
 * A virtualizer stub that resolves an anchor to `Number(seq) * 200` scrollTop. The nearest
 * resolve gives the same, as the production one resolves the row itself first. A
 * `spacerInsetPx` puts the spacer that far below scroll coordinate 0, as the list's top
 * padding and row gap do: the conversions then differ by it.
 */
function seekVirt(spacerInsetPx = 0): ChatScrollVirtualizer {
  const resolve = (a: ScrollAnchor) => (a.seq !== undefined
    ? Number(a.seq) * 200 + a.offsetWithinRow
    : null)
  return withContentAnchors({
    ...virtualizerNoOps(),
    contentTopOf: scrollTop => scrollTop - spacerInsetPx,
    scrollTopOf: contentTop => contentTop + spacerInsetPx,
    placementScrollTopOf: contentTop => placementScrollTop(contentTop, top => top + spacerInsetPx, true),
    totalHeight: () => 5000,
    geometryVersion: () => 0,
    updateViewport: () => {},
    anchorAt: () => ({ id: 'x', offsetWithinRow: 0 }),
    scrollTopNearAnchor: resolve,
    scrollTopForAnchor: resolve,
  })
}

describe('useChatScroll jump to seq', () => {
  it('lands on an in-window seq: writes the resolved row top minus the align offset', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]))
      const onJumpToSeq = vi.fn()
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)
      // The seek runs outside the update of the root, as a click on the rail does. Inside
      // the update, the hook shows the place only when the update completes.
      await Promise.resolve()

      void hook.jumpToSeq(5n)

      // scrollTopForAnchor(seq 5) = 1000; landing subtracts the 8px align offset.
      expect(div.getScrollTop()).toBe(992)
      // In-window: no fetch.
      expect(onJumpToSeq).not.toHaveBeenCalled()
    }))

  it('resolves to whether the landing moved the view (the contract the rail drag-release hold relies on)', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
      }))
      hook.attachListRef(div.el)

      // From scrollTop 0, landing on seq 5 moves the view to 992 -> resolves 'moved'.
      expect(await hook.jumpToSeq(5n)).toBe('moved')
      expect(div.getScrollTop()).toBe(992)
      // Landing on seq 5 AGAIN targets the same 992 -> no move -> resolves 'unchanged'. This is
      // the "scrolls nowhere" signal the rail's drag-release fallback keys off to clear the
      // held thumb instead of waiting forever for a metrics change that never comes.
      expect(await hook.jumpToSeq(5n)).toBe('unchanged')
      expect(div.getScrollTop()).toBe(992)
    }))

  it('lands at an unchanged position for the exact source and rejects a replacement at the same sequence', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(992)
      const [exactId, setExactId] = createSignal('original-message')
      const messages = () => messagesAtSeqs([1, 5, 10])
      const opts = withStaticAdmission({
        virtualizer: seekVirt(),
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
      })
      const hook = useChatScroll({
        ...opts,
        loadedRows: {
          ...opts.loadedRows,
          exactId: () => exactId(),
        },
      })
      hook.attachListRef(div.el)
      expect(await hook.jumpToLoadedMessage(5n, 'original-message')).toBe('unchanged')
      setExactId('replacement-message')
      expect(await hook.jumpToLoadedMessage(5n, 'original-message')).toBe('failed')
      expect(div.getScrollTop()).toBe(992)
    }))

  it('fetches around an out-of-window seq, then lands once the window swaps', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(2500)
      // The loaded window is seqs 100..110; the target (5) is far below it.
      const [messages, setMessages] = createSignal(messagesAtSeqs([100, 101, 102, 103, 104]))
      const onJumpToSeq = vi.fn(async (_seq: bigint) => {
        // The paginator swaps the window to a page around the target.
        setMessages(messagesAtSeqs([3, 4, 5, 6, 7]))
        return true
      })
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => true,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)

      void hook.jumpToSeq(5n)
      // The seq, plus the abort signal that lets a caller who gave up stop this fetch.
      expect(onJumpToSeq).toHaveBeenCalledWith(5n, expect.any(AbortSignal))

      // Let the onJumpToSeq promise resolve, then the landing runs.
      await Promise.resolve()
      await Promise.resolve()

      expect(div.getScrollTop()).toBe(992) // scrollTopForAnchor(5) = 1000, minus 8
    }))

  it('cancels the out-of-window landing when the user scrolls while the fetch is in flight', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(2500)
      const [messages, setMessages] = createSignal(messagesAtSeqs([100, 101, 102, 103, 104]))
      let releaseFetch: ((applied: boolean) => void) | undefined
      const onJumpToSeq = vi.fn(() => new Promise<boolean>((r) => {
        releaseFetch = r
      }))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => true,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)

      void hook.jumpToSeq(5n)
      // The reader scrolls (a genuine wheel gesture, not an ambient layout scroll)
      // while the fetch is pending.
      hook.handlers.onWheel(new WheelEvent('wheel', { bubbles: true, deltaY: -100 }))
      div.setScrollTop(1800)
      hook.handlers.onScroll()

      // The fetch resolves and swaps the window -- but the landing must be cancelled.
      setMessages(messagesAtSeqs([3, 4, 5, 6, 7]))
      releaseFetch?.(true)
      await Promise.resolve()
      await Promise.resolve()

      // The reader stays where they scrolled to; no seek-jump write clobbered it.
      expect(div.getScrollTop()).toBe(1800)
    }))

  it('does not cancel an out-of-window landing for ambient scroll noise before the fetch resolves', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(2500)
      const [messages, setMessages] = createSignal(messagesAtSeqs([100, 101, 102, 103, 104]))
      let releaseFetch: ((applied: boolean) => void) | undefined
      const onJumpToSeq = vi.fn(() => new Promise<boolean>((r) => {
        releaseFetch = r
      }))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => true,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)

      void hook.jumpToSeq(5n)
      // Browser scroll anchoring/layout can emit a scroll event during the window swap
      // without a fresh input gesture. That should not clear the pending seek.
      div.setScrollTop(2450)
      hook.handlers.onScroll()

      setMessages(messagesAtSeqs([3, 4, 5, 6, 7]))
      releaseFetch?.(true)
      await Promise.resolve()
      await Promise.resolve()

      expect(div.getScrollTop()).toBe(992)
    }))

  it('abandons an in-flight out-of-window landing when takeReaderInput runs (a fresh thumb re-grab)', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(2500)
      const [messages, setMessages] = createSignal(messagesAtSeqs([100, 101, 102, 103, 104]))
      let releaseFetch: ((applied: boolean) => void) | undefined
      const onJumpToSeq = vi.fn(() => new Promise<boolean>((r) => {
        releaseFetch = r
      }))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => true,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)

      void hook.jumpToSeq(5n)
      // A fresh thumb-drag grab takes manual control while the fetch is still pending.
      // The drag scrolls only programmatically, so it never trips the user-scroll seek
      // cancel -- the rail calls takeReaderInput explicitly on grab.
      hook.takeReaderInput()

      // The fetch resolves and swaps the window, but the abandoned seek must NOT land.
      setMessages(messagesAtSeqs([3, 4, 5, 6, 7]))
      releaseFetch?.(true)
      await Promise.resolve()
      await Promise.resolve()

      // No seek-jump write clobbered the viewport; it is left for the live drag to drive.
      expect(div.getScrollTop()).toBe(2500)
    }))

  describe('abandoning an out-of-window seek aborts its fetch, not just its landing', () => {
    // Suppressing the landing leaves the page fetch running, and that fetch SWAPS THE WINDOW on
    // arrival. The reader then keeps the scroll position they took manual control of, while the
    // loaded window is centred on a target they abandoned -- so the next scroll-up or edge fill
    // pages around the wrong place. The signal is what actually stops it.

    /**
     * Stand up a hook whose out-of-window fetch stays pending until the test calls
     * `releaseFetch`, and capture its abort signal. An abort ends the seek, not the fetch.
     */
    function seekWithHeldFetch() {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(2500)
      const [messages] = createSignal(messagesAtSeqs([100, 101, 102, 103, 104]))
      const signals: (AbortSignal | undefined)[] = []
      const releases: ((applied: boolean) => void)[] = []
      const onJumpToSeq = vi.fn((_seq: bigint, signal?: AbortSignal) => {
        signals.push(signal)
        return new Promise<boolean>((resolve) => {
          releases.push(resolve)
        })
      })
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => true,
        hasNewerMessages: () => false,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)
      /** Complete every held fetch, as a fetch that the abort reaches too late does. */
      const releaseFetch = () => {
        for (const release of releases.splice(0))
          release(true)
      }
      return { hook, signals, div, releaseFetch }
    }

    it('aborts the fetch when takeReaderInput abandons the seek', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        expect(signals[0]?.aborted).toBe(false)

        hook.takeReaderInput()
        expect(signals[0]?.aborted).toBe(true)
        dispose()
      }))

    it('aborts the previous fetch when a newer out-of-window jump supersedes it', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        void hook.jumpToSeq(9n)
        // Two disjoint pages would otherwise race, and the loser could land last.
        expect(signals[0]?.aborted).toBe(true)
        expect(signals[1]?.aborted).toBe(false)
        dispose()
      }))

    /** A touch event whose `touches` list holds the fingers at `points`. */
    const touchesAt = (...points: [x: number, y: number][]) => ({
      touches: points.map(([clientX, clientY]) => ({ clientX, clientY })),
    }) as unknown as TouchEvent

    it('cancels a pending landing on a vertical touch move', async () => {
      let dispose!: () => void
      const { hook, signals, div, releaseFetch } = createRoot((d) => {
        dispose = d
        return seekWithHeldFetch()
      })
      const landing = hook.jumpToSeq(5n)
      expect(signals[0]?.aborted).toBe(false)
      const before = div.getScrollTop()

      hook.handlers.onTouchStart(touchesAt([10, 10]))
      hook.handlers.onTouchMove(touchesAt([10, 40]))

      expect(signals[0]?.aborted).toBe(true)
      // The fetch completes after the touch move. The landing that follows must not write:
      // without the cancel, it would land on the row nearest seq 5 at 992.
      const writes = div.scrollTopWrites()
      releaseFetch()
      expect(await landing).toBe('failed')
      expect(div.getScrollTop()).toBe(before)
      expect(div.scrollTopWrites()).toBe(writes)
      dispose()
    })

    it('keeps a pending landing through a horizontal swipe', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        // A sideways swipe on a wide code block: it scrolls nothing in the list.
        hook.handlers.onTouchStart(touchesAt([10, 10]))
        hook.handlers.onTouchMove(touchesAt([90, 30]))
        expect(signals[0]?.aborted).toBe(false)
        dispose()
      }))

    it('keeps a pending landing for a vertical move inside the touch slop', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        hook.handlers.onTouchStart(touchesAt([10, 10]))
        hook.handlers.onTouchMove(touchesAt([10, 10 + PRESS_SLOP_PX]))
        expect(signals[0]?.aborted).toBe(false)
        hook.handlers.onTouchMove(touchesAt([10, 11 + PRESS_SLOP_PX]))
        expect(signals[0]?.aborted).toBe(true)
        dispose()
      }))

    it('keeps a pending landing through a pinch', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        hook.handlers.onTouchStart(touchesAt([10, 10]))
        hook.handlers.onTouchStart(touchesAt([10, 10], [10, 200]))
        hook.handlers.onTouchMove(touchesAt([10, 60], [10, 150]))
        expect(signals[0]?.aborted).toBe(false)
        dispose()
      }))

    it('aborts a pending fetch when an IN-WINDOW jump supersedes it', () =>
      createRoot((dispose) => {
        const { hook, signals } = seekWithHeldFetch()
        void hook.jumpToSeq(5n)
        // 102 is inside the loaded span, so this jump lands at once and issues no fetch of its
        // own -- but the running one must still stop, or its swap arrives after this landing.
        void hook.jumpToSeq(102n)
        expect(signals[0]?.aborted).toBe(true)
        dispose()
      }))
  })

  it('writes a clamped programmatic scroll for in-window drag through previewScrollTo', () =>
    createRoot((dispose) => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([1, 2, 3]))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
      }))
      hook.attachListRef(div.el)

      hook.previewScrollTo(1200)
      expect(div.getScrollTop()).toBe(1200)
      // Clamped to the max scroll (scrollHeight - clientHeight = 4500).
      hook.previewScrollTo(99999)
      expect(div.getScrollTop()).toBe(4500)
      dispose()
    }))

  it('places a drag preview at the scroll coordinate of its content coordinate', () => {
    const h = mountScrollHarness()
    h.scrollTo(2000)
    // Row 0 grows by half a pixel. The rebase of the placement leaves a shift below one
    // pixel in place, so the scroll coordinate of content 1200 is 1199.5.
    h.changeAbove(0.5)

    h.hook.previewScrollTo(1200)

    expect(h.virt.layoutShift()).toBe(-0.5)
    expect(h.div.getScrollTop()).toBe(1199.5)
    h.dispose()
  })

  it('places a drag preview at the content top at the top of the scroller, above the inset of the spacer', () =>
    createRoot((dispose) => {
      const insetPx = 28
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000 + insetPx)
      div.setClientHeight(500)
      div.setScrollTop(2000)
      const [messages] = createSignal(messagesAtSeqs([1, 2, 3]))
      const virt = seekVirt(insetPx)
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
      }))
      hook.attachListRef(div.el)

      // Inside the content, a preview converts its content coordinate exactly.
      hook.previewScrollTo(1200)
      expect(div.getScrollTop()).toBe(1200 + insetPx)
      // The top end of a scrub reaches the top of the scroller, as the bottom end reaches its
      // bottom through the clamp: the inset above the first row is part of the history's top.
      hook.previewScrollTo(0)
      expect(div.getScrollTop()).toBe(0)
      hook.previewScrollTo(99999)
      expect(div.getScrollTop()).toBe(5000 + insetPx - 500)
      dispose()
    }))

  describe('an out-of-window seek from the bottom', () => {
    // The loaded window holds seqs 101..150 on the rows of the harness, so seq 21 is out of
    // it. The page around seq 21 holds seqs 1..50 on the same rows: row 20 has seq 21, and
    // its top is at 2000.
    const loadedWindow = rowMessages(101)
    const pageAroundTarget = rowMessages(1)

    /** A harness over the loaded window whose seek fetch stays pending until `fetch` settles. */
    function seekFromTheBottom(hasNewer: boolean) {
      const fetch = deferred<boolean>()
      const onJumpToSeq = vi.fn(() => fetch.promise)
      const h = mountScrollHarness({
        hasNewer,
        messages: loadedWindow,
        hookOptions: { onJumpToSeq },
      })
      return { h, fetch, onJumpToSeq }
    }

    it('keeps atBottom while the page loads, and clears it at the landing', async () => {
      const { h, fetch, onJumpToSeq } = seekFromTheBottom(false)
      // The mount follows the tail.
      expect(h.div.getScrollTop()).toBe(4500)
      expect(h.hook.atBottom()).toBe(true)

      const landing = h.hook.jumpToSeq(21n)
      expect(onJumpToSeq).toHaveBeenCalledOnce()
      // The view did not move, so the scroll-to-bottom button stays hidden.
      expect(h.hook.atBottom()).toBe(true)

      h.setMessages(pageAroundTarget)
      fetch.resolve(true)
      expect(await landing).toBe('moved')

      expect(h.div.getScrollTop()).toBe(1992)
      expect(h.hook.atBottom()).toBe(false)
      h.dispose()
    })

    it('lands, and does not follow, when the swap reaches the live tail', async () => {
      const { h, fetch } = seekFromTheBottom(true)
      await h.anchoredAt(4500)
      expect(h.hook.atBottom()).toBe(true)
      expect(h.hook.isFollowing()).toBe(false)

      const landing = h.hook.jumpToSeq(21n)
      // The page is the latest one: the swap clears the newer pages under a reader whom
      // atBottom still places at the bottom, so the hook enters follow mode.
      h.setMessages(pageAroundTarget)
      h.setHasNewer(false)
      expect(h.hook.isFollowing()).toBe(true)
      // The landing is a placement, which ends follow mode.
      fetch.resolve(true)
      expect(await landing).toBe('moved')

      expect(h.div.getScrollTop()).toBe(1992)
      expect(h.hook.isFollowing()).toBe(false)
      expect(h.hook.atBottom()).toBe(false)
      h.dispose()
    })

    it('returns to follow mode at the live bottom when the fetch fails', async () => {
      const { h, fetch } = seekFromTheBottom(false)
      const landing = h.hook.jumpToSeq(21n)
      // The seek ends the request for the tail before its fetch.
      expect(h.hook.isFollowing()).toBe(false)

      fetch.reject(new Error('the page did not load'))

      expect(await landing).toBe('failed')
      // The view did not move, and the position check finds the reader at the live bottom.
      expect(h.div.getScrollTop()).toBe(4500)
      expect(h.hook.isFollowing()).toBe(true)
      expect(h.hook.atBottom()).toBe(true)
      h.dispose()
    })
  })

  describe('a command of the reader during an out-of-window seek', () => {
    // The loaded window holds seqs 101..150 on the rows of the harness, so seq 21 is out of
    // it. Each case starts at 2000, where the seek would land at 1992.

    /** A reader at 2000 whose seek to seq 21 waits for its fetch. */
    async function seekFrom2000() {
      const fetch = deferred<boolean>()
      const h = mountScrollHarness({
        messages: rowMessages(101),
        hookOptions: {
          onJumpToSeq: () => fetch.promise,
        },
      })
      await h.anchoredAt(2000)
      const landing = h.hook.jumpToSeq(21n)
      /** The page of the seek arrives, after the command of the case. */
      const deliverPage = () => {
        h.setMessages(rowMessages(1))
        fetch.resolve(true)
      }
      return { h, landing, deliverPage }
    }

    /** Let the scroll-to-bottom animation run to its end. */
    async function finishAnimation(h: { frame: () => Promise<void> }): Promise<void> {
      for (let i = 0; i < 80; i++)
        await h.frame()
    }

    it('ends the seek for a page through pageScroll', async () => {
      const { h, landing, deliverPage } = await seekFrom2000()

      // The application shortcut calls pageScroll with no key event of the list.
      h.hook.pageScroll(1)
      deliverPage()

      expect(await landing).toBe('failed')
      // One page of 500 - 48 = 452px below the start, and no landing at 1992.
      expect(h.div.getScrollTop()).toBe(2452)
      h.dispose()
    })

    it('ends the seek for the scroll-to-bottom button', async () => {
      const { h, landing, deliverPage } = await seekFrom2000()

      h.hook.scrollToBottom()
      deliverPage()

      expect(await landing).toBe('failed')
      await finishAnimation(h)
      expect(h.div.getScrollTop()).toBe(4500)
      h.dispose()
    })

    it('ends the seek for a send', async () => {
      const { h, landing, deliverPage } = await seekFrom2000()

      h.hook.forceScrollToBottom()
      deliverPage()

      expect(await landing).toBe('failed')
      expect(h.div.getScrollTop()).toBe(4500)
      h.dispose()
    })

    it('ends the seek for the End key', async () => {
      const { h, landing, deliverPage } = await seekFrom2000()

      h.hook.handlers.onKeyDown(new KeyboardEvent('keydown', { key: 'End', cancelable: true }))
      deliverPage()

      expect(await landing).toBe('failed')
      expect(h.div.getScrollTop()).toBe(4500)
      h.dispose()
    })
  })

  it('renders the rows at the landing before its scroll event', async () => {
    // Row 20 has seq 21.
    const h = mountScrollHarness({
      messages: rowMessages(1),
    })
    h.updateViewport.mockClear()

    expect(await h.hook.jumpToSeq(21n)).toBe('moved')

    expect(h.div.getScrollTop()).toBe(1992)
    expect(h.updateViewport).toHaveBeenLastCalledWith(1992, 500, undefined)
    h.dispose()
  })

  it('reports the placement of a seek to the virtualizer, with the position that it wrote', async () => {
    // Row 20 has seq 21.
    const h = mountScrollHarness({
      messages: rowMessages(1),
    })
    h.scrollTo(2400)
    // A scroll of the reader is no placement.
    expect(h.notePlacement).not.toHaveBeenCalled()

    expect(await h.hook.jumpToSeq(21n)).toBe('moved')

    // The landing keeps 8px above the top of row 20, which is 2000.
    expect(h.div.getScrollTop()).toBe(1992)
    expect(h.notePlacement).toHaveBeenCalledTimes(1)
    expect(h.notePlacement).toHaveBeenLastCalledWith(1992)
    h.dispose()
  })

  it('resolves the landing row after the rebase', async () => {
    // Row 20 has seq 21.
    const messages = rowMessages(1)
    const h = mountScrollHarness({ messages })
    h.scrollTo(2000)
    h.scrollTo(1990)
    h.changeAbove(300)
    expect(h.rebaseCount()).toBe(0)

    expect(await h.hook.jumpToSeq(21n)).toBe('moved')

    expect(h.rebaseCount()).toBe(1)
    expect(h.virt.layoutShift()).toBe(0)
    // The top of row 20 is 2300 after the change, and the landing keeps 8px above it.
    expect(h.div.getScrollTop()).toBe(2292)
    h.dispose()
  })
})

// The row of a seek can be staged: loaded, and not measured yet. The seek then waits, and
// the view moves once, when the admission reports the row as reached.
describe('useChatScroll a seek outside the window during the first view', () => {
  it('asks for no place of the old window while the fetch of the seek is pending', () => {
    const h = mountScrollHarness({
      holdTargets: true,
      awaitingFirstView: true,
      messages: rowMessages(1),
      hookOptions: {
        onJumpToSeq: vi.fn(() => new Promise<boolean>(() => {})),
      },
    })
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
    ])

    void h.hook.jumpToSeq(1000n)

    // The page of the seek replaces the rows, and its landing asks for the row.
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
    ])
    h.dispose()
  })

  it('asks for the place of the reader again when the fetch of the seek fails', async () => {
    const fetch = deferred<boolean>()
    const h = mountScrollHarness({
      holdTargets: true,
      awaitingFirstView: true,
      messages: rowMessages(1),
      hookOptions: {
        onJumpToSeq: vi.fn(() => fetch.promise),
      },
    })
    void h.hook.jumpToSeq(1000n)
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
    ])

    fetch.reject(new Error('the fetch failed'))
    await flush()

    // No page arrives, so the rows of the window still need a first view. The seek ended
    // the request for the tail, and the reader has no anchor yet.
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
      { kind: 'top' },
    ])
    h.dispose()
  })
})

describe('useChatScroll a seek that waits for its row', () => {
  // The harness: 50 rows of 100px in a 500px view, with the seqs 1 to 50, so the mount
  // follows the tail at 4500, and seq 21 is the row at 2000. The landing of a seek to
  // seq 21 is at 1992. The target of each request waits until the test reaches it.

  /** A follower at 4500 whose seek to seq 21 waits. `outcome()` is the result of the seek, or `undefined` while it is pending. */
  function waitingSeek(opts: Parameters<typeof mountScrollHarness>[0] = {}) {
    const h = mountScrollHarness({
      messages: rowMessages(1),
      holdTargets: true,
      ...opts,
    })
    const seek = (seq: bigint) => settledValue(h.hook.jumpToSeq(seq))
    return {
      h,
      outcome: seek(21n),
      seek,
    }
  }

  it('keeps the view until the row is reached, then lands', async () => {
    const { h, outcome } = waitingSeek()
    await flush()

    expect(h.div.getScrollTop()).toBe(4500)
    expect(outcome()).toBeUndefined()
    // The reader asked for another place, so the view follows no tail meanwhile.
    expect(h.hook.isFollowing()).toBe(false)

    h.reachTarget()
    await flush()
    expect(h.div.getScrollTop()).toBe(1992)
    expect(outcome()).toBe('moved')
    h.dispose()
  })

  it('ends the wait when the placement of its place throws', async () => {
    const { h, outcome } = waitingSeek()
    await flush()
    h.virt.scrollTopNearAnchor = () => {
      throw new Error('the placement failed')
    }

    expect(() => h.reachTarget()).toThrow('the placement failed')
    await flush()

    // The wait is over: its promise settled with no placement, and its request of the
    // admission ended, so the admission keeps no target for it.
    expect(outcome()).toBe('failed')
    expect(h.currentTargetState()).toBeUndefined()
    h.dispose()
  })

  it('ends the wait for a wheel of the reader', async () => {
    const { h, outcome } = waitingSeek()

    h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaY: 100 }))
    await flush()
    expect(outcome()).toBe('failed')

    const writes = h.div.scrollTopWrites()
    h.reachTarget()
    expect(h.div.scrollTopWrites()).toBe(writes)
    // The view is still at the bottom of the live tail, so the reader follows again.
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('ends the wait for a drag of the reader', async () => {
    const { h, outcome } = waitingSeek()

    h.hook.handlers.onPointerDown(new PointerEvent('pointerdown', { pointerId: 1, isPrimary: true }))
    h.scrollTo(4000)
    await flush()
    expect(outcome()).toBe('failed')

    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(4000)
    h.dispose()
  })

  it('keeps the wait through a scroll event with no input of the reader', async () => {
    // The momentum of a fling before the command, or the move of a pane that the browser
    // shows again: the browser fires such an event with no input.
    const { h, outcome } = waitingSeek()

    h.scrollTo(4000)
    await flush()
    expect(outcome()).toBeUndefined()

    h.reachTarget()
    await flush()
    expect(h.div.getScrollTop()).toBe(1992)
    expect(outcome()).toBe('moved')
    h.dispose()
  })

  it('replaces the wait when a newer seek inside the window starts', async () => {
    const { h, outcome, seek } = waitingSeek()

    const newer = seek(31n)
    await flush()
    expect(outcome()).toBe('failed')
    expect(newer()).toBeUndefined()

    h.reachTarget()
    await flush()
    expect(h.div.getScrollTop()).toBe(2992)
    expect(newer()).toBe('moved')
    h.dispose()
  })

  it('ends the wait at once when a seek outside the window starts', async () => {
    const fetch = deferred<boolean>()
    const { h, outcome, seek } = waitingSeek({
      hookOptions: {
        onJumpToSeq: () => fetch.promise,
      },
    })

    seek(500n)
    await flush()

    // Before the fetch of the newer seek settles.
    expect(outcome()).toBe('failed')
    h.dispose()
  })

  it('ends the wait when the row leaves the loaded rows', async () => {
    const { h, outcome } = waitingSeek()

    h.loseTarget()
    await flush()

    expect(outcome()).toBe('failed')
    expect(h.div.getScrollTop()).toBe(4500)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('ends the wait when the hook unmounts', async () => {
    const { h, outcome } = waitingSeek()

    h.dispose()
    await flush()

    expect(outcome()).toBe('failed')
  })

  it('shows a place that was reached with no layout box when the pane is shown', async () => {
    const { h, outcome } = waitingSeek()
    h.div.setClientHeight(0)
    await h.resizeFlush()

    const writes = h.div.scrollTopWrites()
    h.reachTarget()
    await flush()
    expect(h.div.scrollTopWrites()).toBe(writes)
    expect(outcome()).toBeUndefined()

    h.div.setClientHeight(500)
    await h.resizeFlush()
    await flush()
    expect(h.div.getScrollTop()).toBe(1992)
    expect(outcome()).toBe('moved')
    h.dispose()
  })

  it('keeps the wait through the scroll event of a browser that moves a pane at its show', async () => {
    const { h, outcome } = waitingSeek()
    h.div.setClientHeight(0)
    await h.resizeFlush()
    h.reachTarget()

    // The show: the resize callback, then a move of the browser, then the frame.
    h.div.setClientHeight(500)
    triggerResizeObserversSync()
    h.div.setScrollTop(100)
    h.hook.handlers.onScroll()
    await h.frame()
    await flush()

    expect(h.div.getScrollTop()).toBe(1992)
    expect(outcome()).toBe('moved')
    h.dispose()
  })

  it('shows a place that is reached between the resize callback of a show and its flush, in place of the last anchor', async () => {
    const h = mountScrollHarness({
      messages: rowMessages(1),
      holdTargets: true,
    })
    await h.anchoredAt(3000)
    const outcome = settledValue(h.hook.jumpToSeq(21n))
    h.div.setClientHeight(0)
    await h.resizeFlush()

    // The browser gives the pane its layout box one frame before the flush of the show,
    // and the rows of the place measure in that frame. The pane still counts as hidden.
    h.div.setClientHeight(500)
    triggerResizeObserversSync()
    const writes = h.div.scrollTopWrites()
    h.reachTarget()
    expect(h.div.scrollTopWrites()).toBe(writes)

    await h.frame()
    await flush()
    // The flush shows the place. A restore of the last anchor would put the view at 3000.
    expect(h.div.getScrollTop()).toBe(1992)
    expect(outcome()).toBe('moved')
    h.dispose()
  })

  it('lands a row with its offset via jumpToAnchor', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(10000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([30, 31, 32]))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()

      expect(await hook.jumpToAnchor({ seq: 31n, offsetWithinRow: 120 })).toBe('moved')
      // seq 31 top is 6200; plus 120 offset, minus 0 alignOffsetPx = 6320.
      expect(div.getScrollTop()).toBe(6320)
    }))

  it('lands a row with a custom alignOffsetPx', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(10000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([30, 31, 32]))
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()

      expect(await hook.jumpToSeq(31n, 40)).toBe('moved')
      // seq 31 top is 6200; minus 40 alignOffsetPx = 6160.
      expect(div.getScrollTop()).toBe(6160)
    }))

  it('fetches the page of an anchor outside the window via jumpToAnchor, then lands with its offset', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(10000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages, setMessages] = createSignal(messagesAtSeqs([1, 2, 3]))
      const onJumpToSeq = vi.fn(async () => {
        setMessages(messagesAtSeqs([30, 31, 32]))
        return true
      })
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => true,
        onJumpToSeq,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()

      expect(await hook.jumpToAnchor({ seq: 31n, offsetWithinRow: 120 })).toBe('moved')
      expect(onJumpToSeq).toHaveBeenCalledWith(31n, expect.any(AbortSignal))
      expect(div.getScrollTop()).toBe(6320)
    }))

  it('saves the anchor with its offset for a hidden pane and saves the same anchor for jumpToSeq with a custom align offset', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(10000)
      div.setClientHeight(0) // hidden
      const [messages, setMessages] = createSignal(messagesAtSeqs([1, 2, 3]))
      const onSaveViewportScroll = vi.fn()
      const onJumpToSeq = vi.fn(async () => {
        setMessages(messagesAtSeqs([30, 31, 32]))
        return true
      })
      const virt = seekVirt()
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => true,
        onJumpToSeq,
        onSaveViewportScroll,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()

      expect(await hook.jumpToAnchor({ seq: 31n, offsetWithinRow: 120 })).toBe('failed')
      expect(onSaveViewportScroll).toHaveBeenLastCalledWith({
        anchor: { id: 'm31', offsetWithinRow: 120, seq: 31n },
        atBottom: false,
        hasMoreNewer: true,
      })

      setMessages(messagesAtSeqs([1, 2, 3]))
      expect(await hook.jumpToSeq(31n, 40)).toBe('failed')
      const savedCustom = onSaveViewportScroll.mock.calls.at(-1)?.[0]
      setMessages(messagesAtSeqs([1, 2, 3]))
      expect(await hook.jumpToSeq(31n)).toBe('failed')
      const savedDefault = onSaveViewportScroll.mock.calls.at(-1)?.[0]
      expect(savedCustom).toEqual(savedDefault)
      expect(savedCustom).toEqual({
        anchor: { id: 'm31', offsetWithinRow: 0, seq: 31n },
        atBottom: false,
        hasMoreNewer: true,
      })
    }))

  it('does not retain an abort listener on the caller signal when requestPlace settles synchronously', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(5000)
      div.setClientHeight(500)
      div.setScrollTop(0)
      const [messages] = createSignal(messagesAtSeqs([1, 2, 3, 4, 5, 6, 7, 8, 9, 10]))
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: seekVirt(),
        messages,
        hasOlderMessages: () => false,
        hasNewerMessages: () => false,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()

      const controller = new AbortController()
      const liveListeners = new Set<EventListenerOrEventListenerObject>()
      const origAdd = controller.signal.addEventListener.bind(controller.signal)
      const origRemove = controller.signal.removeEventListener.bind(controller.signal)
      vi.spyOn(controller.signal, 'addEventListener').mockImplementation((type, listener, options) => {
        if (type === 'abort' && listener)
          liveListeners.add(listener)
        return origAdd(type, listener, options)
      })
      vi.spyOn(controller.signal, 'removeEventListener').mockImplementation((type, listener, options) => {
        if (type === 'abort' && listener)
          liveListeners.delete(listener)
        return origRemove(type, listener, options)
      })

      expect(await hook.jumpToSeq(5n, undefined, 'nearest', controller.signal)).toBe('moved')
      expect(liveListeners.size).toBe(0)
    }))
})
