import type { ScrollHarness } from './useChatScroll.testkit'
import { batch, createMemo, createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { triggerResizeObserversSync } from '~/test-support/resizeObserverStub'
import { deferredJump, innerScrollerTarget, installScrollTestEnv, messagesAtSeqs, mountScrollHarness, mountWithPendingJump, settleJump } from './useChatScroll.testkit'

installScrollTestEnv()

// The harness: 50 rows of 100px in a 500px view, so the bottom is at 4500.

function finger(clientY: number, clientX = 0) {
  return {
    touches: [
      { clientX, clientY },
    ],
  } as unknown as TouchEvent
}

function pressList(h: ScrollHarness, device = 'pointer', pointerId = 1) {
  if (device === 'touch')
    h.hook.handlers.onTouchStart(finger(0))
  else
    h.hook.handlers.onPointerDown(new PointerEvent('pointerdown', { pointerId, isPrimary: true, buttons: 1 }))
  return () => {
    if (device === 'touch')
      h.hook.handlers.onTouchEnd({ touches: [] } as unknown as TouchEvent)
    else
      document.body.dispatchEvent(new PointerEvent('pointerup', { pointerId, bubbles: true }))
  }
}

function requestTail(h: ScrollHarness, command = 'send') {
  if (command === 'button')
    h.hook.scrollToBottom()
  else if (command === 'End')
    h.press('End')
  else
    h.hook.forceScrollToBottom()
}

function waitingAt(top = 2000) {
  const h = mountScrollHarness({ holdTargets: true })
  h.scrollTo(top)
  h.onMomentumScroll.mockClear()
  h.setStagedNewer(true)
  h.hook.forceScrollToBottom()
  expect(h.currentTargetState()).toBe('waiting')
  return h
}

describe('useChatScroll follow mode', () => {
  it.each([1, 2, 3])('applies the logical bottom tolerance during a bounce on a %i px range', (range) => {
    const h = mountScrollHarness({
      heights: [500 + range],
    })
    h.hook.forceScrollToBottom()
    expect(h.div.getScrollTop()).toBe(range)
    const release = pressList(h, 'touch')
    h.div.setRawScrollTop(-5)
    expect.soft(h.hook.isFollowing()).toBe(range <= 2)
    h.hook.handlers.onScroll()
    expect.soft(h.hook.isFollowing()).toBe(range <= 2)
    release()
    h.div.setScrollHeight(700)
    h.hook.restickIfAtBottom()
    expect(h.div.getScrollTop()).toBe(range <= 2
      ? 200
      : 0)
    h.dispose()
  })

  it('follows at mount', () => {
    const h = mountScrollHarness()
    expect(h.div.getScrollTop()).toBe(4500)
    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    h.dispose()
  })

  it('stays at the bottom when the tail grows', () => {
    const h = mountScrollHarness()
    h.changeBelow(200)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('leaves on a scroll that moves up past the tolerance', () => {
    const h = mountScrollHarness()
    h.scrollTo(4490)
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.hook.atBottom()).toBe(false)
    h.dispose()
  })

  it('stays for a move inside the tolerance', () => {
    const h = mountScrollHarness()
    h.scrollTo(4499)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('leaves after many small steps', () => {
    const h = mountScrollHarness()
    const following: boolean[] = []
    for (let step = 1; step <= 20; step++) {
      h.scrollTo(4500 - step * 0.5)
      following.push(h.hook.isFollowing())
    }
    expect(following[3]).toBe(true)
    expect(following[4]).toBe(false)
    h.dispose()
  })

  it('does not leave on a scroll event that did not move', () => {
    const h = mountScrollHarness()
    h.div.setScrollHeight(5200)
    h.hook.handlers.onScroll()
    h.hook.handlers.onScroll()
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('does not leave when the viewport shrinks before the stick', () => {
    const h = mountScrollHarness()
    h.div.setClientHeight(400)
    h.hook.handlers.onScroll()
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  describe('a viewport that grows taller under a follower', () => {
    it.each([4496.5, 4497.5, 4495, 4494.5, 4497])('distinguishes a fractional clamp at %f from a move past it', (top) => {
      const h = mountScrollHarness()
      h.div.setClientHeight(503)
      h.div.setScrollHeight(5040)
      h.div.setRawScrollTop(top)
      h.hook.handlers.onScroll()
      const follows = top >= 4495
      expect(h.hook.isFollowing()).toBe(follows)
      expect(h.div.getScrollTop()).toBe(follows ? 4537 : top)
      const writes = h.div.scrollTopWrites()
      h.hook.handlers.onScroll()
      expect(h.div.scrollTopWrites()).toBe(writes)
      expect(h.onMomentumScroll).toHaveBeenCalledTimes(follows ? 0 : 1)
      h.changeBelow(120)
      expect(h.div.getScrollTop()).toBe(follows
        ? h.maxScrollTop()
        : top)
      h.dispose()
    })

    function notedFraction() {
      const h = mountScrollHarness()
      h.div.setRawScrollTop(4500.5)
      h.hook.handlers.onScroll()
      h.onMomentumScroll.mockClear()
      return h
    }

    it.each([0, 40])('retains fractional contact after %i pixels of growth', (growth) => {
      const h = notedFraction()
      const writes = h.div.scrollTopWrites()
      h.div.setClientHeight(503)
      h.div.setScrollHeight(5000 + growth)
      h.div.setRawScrollTop(4497.5)
      h.hook.handlers.onScroll()
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.hook.isFollowing()).toBe(true)
      expect(h.div.getScrollTop()).toBe(growth ? 4537 : 4497.5)
      expect(h.div.scrollTopWrites() - writes).toBe(growth ? 1 : 0)
      h.dispose()
    })

    it.each([true, false])('ignores a stationary fractional top after growth with held pointer %s', (held) => {
      const h = notedFraction()
      const release = held
        ? pressList(h)
        : undefined
      h.setHasNewer(true)
      h.div.setScrollHeight(5040)
      expect(h.div.getScrollTop()).toBe(4500.5)
      h.hook.handlers.onScroll()
      release?.()
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.hook.getScrollState()).toMatchObject({ atBottom: true })
      h.dispose()
    })

    it('keeps elastic travel on the quiet timer', async () => {
      const h = mountScrollHarness()
      h.div.setRawScrollTop(4530)
      h.hook.handlers.onScroll()
      h.changeBelow(60)
      h.div.setRawScrollTop(4500)
      h.hook.handlers.onScroll()
      expect(h.rebaseCount()).toBe(0)
      await h.rest()
      expect(h.rebaseCount()).toBe(1)
      h.dispose()
    })

    it('does not invent movement when content grows first and the top stays put', () => {
      const h = mountScrollHarness()
      const writes = h.div.scrollTopWrites()
      h.div.setScrollHeight(5200)
      h.div.setClientHeight(600)
      h.hook.handlers.onScroll()
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.div.getScrollTop()).toBe(4500)
      expect(h.div.scrollTopWrites()).toBe(writes)
      expect(h.hook.isFollowing()).toBe(true)
      h.dispose()
    })

    it('prefers the measured contraction over an estimate', () => {
      const h = mountScrollHarness()
      h.div.setScrollHeight(5020)
      h.div.setClientHeight(600)
      expect(h.div.getScrollTop()).toBe(4420)
      triggerResizeObserversSync()
      h.div.setScrollHeight(5060)
      h.hook.handlers.onScroll()
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.div.getScrollTop()).toBe(4460)
      h.dispose()
    })

    it('preserves a jump through a measured contraction', async () => {
      const { h, jump } = await mountWithPendingJump(opts => mountScrollHarness({
        ...opts,
        heights: Array.from<number>({ length: 51 }).fill(50),
      }))
      h.onMomentumScroll.mockClear()
      h.div.setScrollHeight(2570)
      h.div.setClientHeight(600)
      triggerResizeObserversSync()
      h.div.setScrollHeight(2610)
      h.hook.handlers.onScroll()
      expect(h.div.getScrollTop()).toBe(1970)
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.hook.getScrollState()).toMatchObject({ atBottom: true })
      h.setHasNewer(false)
      jump.resolve(true)
      await settleJump(jump.promise)
      expect(h.div.getScrollTop()).toBe(2010)
      h.dispose()
    })

    it.each([
      { top: 43375, held: false, follows: true },
      { top: 43372, held: false, follows: true },
      { top: 43371.5, held: false, follows: false },
      { top: 43374.5, held: true, follows: false },
    ])('checks the composer peak before the next frame at $top', ({ top, held, follows }) => {
      // Chromium can advance the expanding padding between a draft clear and
      // the first ResizeObserver delivery. The intermediate clamp survives.
      const h = mountScrollHarness({ clientHeight: 295, scrollHeight: 43773 })
      const rect = vi.spyOn(h.div.el, 'getBoundingClientRect')
      rect.mockReturnValue(new DOMRect(0, 0, 0, 294.921875))
      h.hook.forceScrollToBottom()
      expect(h.div.getScrollTop()).toBe(43478)
      const writes = h.div.scrollTopWrites()
      rect.mockReturnValue(new DOMRect(0, 0, 0, 398.921875))
      h.div.setClientHeight(399)
      h.div.setRawScrollTop(43375)
      h.hook.noteScrollRange()
      expect(h.div.scrollTopWrites()).toBe(writes)
      rect.mockReturnValue(new DOMRect(0, 0, 0, 395.296875))
      h.div.setClientHeight(395)
      const release = held
        ? pressList(h)
        : undefined
      h.div.setRawScrollTop(top)
      triggerResizeObserversSync()
      h.div.setScrollHeight(44023)
      h.hook.handlers.onScroll()
      release?.()
      expect(h.div.getScrollTop()).toBe(follows ? 43628 : top)
      expect(h.hook.isFollowing()).toBe(follows)
      expect(h.onMomentumScroll).toHaveBeenCalledTimes(follows || held
        ? 0
        : 1)
      h.dispose()
    })

    it('tracks the tail through fractional composer frames, admission and streaming', async () => {
      const h = mountScrollHarness()
      await h.anchoredAt(4499.5)
      h.onMomentumScroll.mockClear()
      const rect = vi.spyOn(h.div.el, 'getBoundingClientRect')
      for (const [height, fall] of [
        [500.4, 0.5],
        [501.2, 1],
        [503.4, 2.5],
      ] as const) {
        const top = h.div.getScrollTop()
        rect.mockReturnValue(new DOMRect(0, 0, 0, height))
        h.div.setClientHeight(Math.round(height))
        h.div.setScrollHeight(h.div.el.scrollHeight + 40)
        h.div.setRawScrollTop(top - fall)
        triggerResizeObserversSync()
        h.hook.handlers.onScroll()
        expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
        expect(h.hook.isFollowing()).toBe(true)
        await h.frame()
        expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      }
      for (const growth of [120, 60]) {
        h.changeBelow(growth)
        expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      }
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      h.dispose()
    })

    for (const device of ['pointer', 'touch', 'passive']) {
      it.each([
        'event',
        'frame',
        'stick',
        ...device === 'passive'
          ? []
          : ['release'],
      ])(`respects half a pixel of ${device} movement before %s`, async (first) => {
        const h = mountScrollHarness()
        const release = device === 'passive'
          ? undefined
          : pressList(h, device)
        const writes = h.div.scrollTopWrites()
        const top = release ? 4496.5 : 4499.5
        h.div.setClientHeight(release ? 503 : 500)
        h.div.setScrollHeight(5040)
        h.div.setRawScrollTop(top)
        triggerResizeObserversSync()
        if (first === 'release')
          release?.()
        if (first === 'stick')
          h.hook.restickIfAtBottom()
        if (first === 'frame')
          await h.frame()
        expect(h.hook.readHistoryIntent()).toBe('history')
        h.hook.handlers.onScroll()
        if (first !== 'release')
          release?.()
        await h.frame()
        h.changeBelow(120)
        expect(h.div.scrollTopWrites()).toBe(writes)
        expect(h.div.getScrollTop()).toBe(top)
        expect(h.hook.isFollowing()).toBe(false)
        expect(h.onMomentumScroll).toHaveBeenCalledTimes(release ? 0 : 1)
        h.dispose()
      })
    }

    it('reports movement after a stationary release once', () => {
      const h = mountScrollHarness()
      pressList(h)()
      h.scrollTo(4000)
      h.hook.handlers.onScroll()
      expect(h.onMomentumScroll).toHaveBeenCalledOnce()
      h.dispose()
    })

    it.each(['stick', 'event'])('respects a downward drag before %s', (first) => {
      const h = mountScrollHarness()
      const release = pressList(h)
      const writes = h.div.scrollTopWrites()
      h.div.setScrollHeight(5200)
      h.div.setScrollTop(4550)
      expect(h.hook.readHistoryIntent()).toBe('history')
      if (first === 'stick')
        h.hook.restickIfAtBottom()
      h.hook.handlers.onScroll()
      release()
      h.changeBelow(120)
      expect(h.div.getScrollTop()).toBe(4550)
      expect(h.div.scrollTopWrites()).toBe(writes)
      h.dispose()
    })

    it.each([4698, 4550])('retains follow for a near-bottom drag or passive travel to %i', (top) => {
      const h = mountScrollHarness()
      const release = top === 4698
        ? pressList(h)
        : undefined
      h.div.setScrollHeight(5200)
      h.scrollTo(top)
      release?.()
      expect(h.hook.isFollowing()).toBe(true)
      h.dispose()
    })

    it.each([
      [4400, 'append'],
      [4400, 'resize'],
      [4460, 'resize'],
      [4400, 'observer'],
      [4460, 'observer'],
    ] as const)('keeps an observed drag to %i through %s', (top, order) => {
      const h = mountScrollHarness()
      const release = pressList(h)
      h.div.setScrollTop(top)
      h.hook.restickIfAtBottom()
      if (order === 'append')
        h.div.setScrollHeight(5200)
      h.div.setClientHeight(600)
      if (order === 'observer')
        triggerResizeObserversSync()
      if (order !== 'append')
        h.div.setScrollHeight(5040)
      expect(h.hook.readHistoryIntent()).toBe('history')
      h.hook.restickIfAtBottom()
      h.hook.handlers.onScroll()
      release()
      h.changeBelow(40)
      expect(h.div.getScrollTop()).toBe(4400)
      expect(h.hook.isFollowing()).toBe(false)
      h.hook.forceScrollToBottom()
      expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      h.div.setClientHeight(620)
      h.hook.handlers.onScroll()
      expect(h.hook.isFollowing()).toBe(true)
      h.dispose()
    })

    it('cancels a returned excursion before a contraction', () => {
      const h = mountScrollHarness()
      const release = pressList(h)
      const writes = h.div.scrollTopWrites()
      for (const top of [4400, 4500]) {
        h.div.setScrollTop(top)
        h.hook.restickIfAtBottom()
      }
      expect(h.hook.isFollowing()).toBe(true)
      expect(h.div.scrollTopWrites()).toBe(writes)
      h.div.setClientHeight(600)
      triggerResizeObserversSync()
      h.div.setScrollHeight(5040)
      h.hook.handlers.onScroll()
      release()
      expect(h.div.getScrollTop()).toBe(4440)
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      h.dispose()
    })

    it('keeps a released drag in the coordinates after a rebase', () => {
      const h = mountScrollHarness()
      const release = pressList(h)
      h.scrollTo(400)
      h.changeAbove(600)
      expect(h.div.getScrollTop()).toBe(1000)
      h.div.setScrollTop(390)
      release()
      expect(h.div.getScrollTop()).toBe(390)
      h.hook.handlers.onScroll()
      expect(h.div.getScrollTop()).toBe(390)
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      h.dispose()
    })

    // A send from the bottom. The composer grew while the reader wrote, so the list is
    // 400px tall and the follower is at its bottom, 4600. The send shrinks the composer:
    // the list grows back to 500px, and the browser clamps the position to 4500.
    async function followerWithGrownComposer() {
      const h = mountScrollHarness()
      h.div.setClientHeight(400)
      await h.resizeFlush()
      expect(h.div.getScrollTop()).toBe(4600)
      expect(h.hook.isFollowing()).toBe(true)
      return h
    }

    it('stays when the tail grows before the scroll event of the clamp arrives', async () => {
      const h = await followerWithGrownComposer()
      h.div.setClientHeight(500)
      expect(h.div.getScrollTop()).toBe(4500)
      // The thinking indicator mounts in the same frame, so the maximum position is 4540
      // when the scroll event of the clamp arrives: the view is 40px above the bottom.
      h.div.setScrollHeight(5040)

      h.hook.handlers.onScroll()

      expect(h.hook.isFollowing()).toBe(true)
      // The answer arrives, and the follower goes to the bottom with it.
      h.changeBelow(200)
      expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      h.dispose()
    })

    it('follows the tail that grew after the clamp, before any scroll event', async () => {
      const h = await followerWithGrownComposer()
      h.div.setClientHeight(500)
      h.div.setScrollHeight(5040)

      // ChatView calls this after the thinking indicator renders.
      expect(h.hook.isFollowing()).toBe(true)
      h.hook.restickIfAtBottom()

      expect(h.div.getScrollTop()).toBe(4540)
      h.hook.handlers.onScroll()
      expect(h.hook.isFollowing()).toBe(true)
      h.dispose()
    })

    it('reads the scroll event of the clamp as no move of the reader', async () => {
      const h = await followerWithGrownComposer()
      h.onMomentumScroll.mockClear()
      h.div.setClientHeight(500)
      h.div.setScrollHeight(5040)

      h.hook.handlers.onScroll()

      // A move of the reader with no pointer down reports momentum, and a clamp does not.
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      h.dispose()
    })

    it('leaves when the reader moves up farther than the viewport grew', async () => {
      const h = await followerWithGrownComposer()
      h.div.setClientHeight(500)
      h.div.setScrollHeight(5040)
      // The clamp accounts for 100px. The reader moved 30px more.
      h.div.setScrollTop(4470)

      expect(h.hook.isFollowing()).toBe(false)
      h.hook.handlers.onScroll()

      expect(h.hook.isFollowing()).toBe(false)
      expect(h.hook.atBottom()).toBe(false)
      h.dispose()
    })

    it('leaves on a move up after the scroll event of the clamp, which the growth no longer explains', async () => {
      const h = mountScrollHarness()
      h.div.setClientHeight(400)
      await h.resizeFlush()
      // The follower is at 4600. The list grows to 500px, which clamps the position to
      // 4500, and its event arrives. The reader then scrolls up by 60px with no change of
      // the viewport, so the growth explains none of it.
      h.div.setClientHeight(500)
      h.hook.handlers.onScroll()
      expect(h.hook.isFollowing()).toBe(true)

      h.scrollTo(4440)

      expect(h.hook.isFollowing()).toBe(false)
      h.dispose()
    })

    it('reads the clamp as no move for a reader near the bottom who does not follow', async () => {
      const h = mountScrollHarness()
      h.div.setClientHeight(400)
      await h.resizeFlush()
      // The reader leaves the bottom, 4600, for 4550 and rests there.
      await h.anchoredAt(4550)
      expect(h.hook.isFollowing()).toBe(false)
      h.onMomentumScroll.mockClear()

      // The list grows to 500px: the maximum is 4500, so the browser moves the reader by
      // 50px. The tail then grows by 40px before the scroll event arrives.
      h.div.setClientHeight(500)
      h.div.setScrollHeight(5040)
      expect(h.div.getScrollTop()).toBe(4500)
      h.hook.handlers.onScroll()

      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      expect(h.hook.isFollowing()).toBe(false)
      expect(h.div.getScrollTop()).toBe(4500)
      h.dispose()
    })
  })

  it('stays when a check recorded the clamp of a content shrink, and the tail grows before its scroll event arrives', () => {
    const h = mountScrollHarness()
    h.onMomentumScroll.mockClear()
    // A tail sibling shrinks by 100px: the browser clamps the follower to 4400. The check
    // of a re-stick records that clamp, and it writes nothing, because the view is at the
    // bottom.
    h.div.setScrollHeight(4900)
    h.hook.restickIfAtBottom()
    expect(h.div.getScrollTop()).toBe(4400)
    // The tail grows by 300px, and the scroll event of the clamp arrives before a stick.
    h.div.setScrollHeight(5200)

    h.hook.handlers.onScroll()

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    h.changeBelow(100)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.dispose()
  })

  it('leaves on an upward wheel with scroll room', () => {
    const h = mountScrollHarness()
    h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaY: -10 }))
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('stays on an upward wheel that a scroller inside the list takes', () => {
    const h = mountScrollHarness()
    const target = innerScrollerTarget(h.div.el, { scrollTop: 200 })
    h.div.el.addEventListener('wheel', h.hook.handlers.onWheel)
    target.dispatchEvent(new WheelEvent('wheel', { deltaY: -10, bubbles: true }))
    expect(h.hook.isFollowing()).toBe(true)
    // The view stays at the bottom when new output arrives below.
    h.changeBelow(200)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.div.el.remove()
    h.dispose()
  })

  it('stays on an upward wheel without scroll room', () => {
    const h = mountScrollHarness({
      heights: [100, 100, 100],
    })
    h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaY: -10 }))
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('enters when a scroll reaches the bottom', async () => {
    const h = mountScrollHarness()
    await h.anchoredAt(4000)
    expect(h.hook.isFollowing()).toBe(false)
    h.scrollTo(4499)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('does not enter at the loaded bottom while newer messages exist', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.hook.getScrollState()).toMatchObject({ atBottom: false })
    h.dispose()
  })

  it('does not follow a window that is paged away', () => {
    const h = mountScrollHarness({ hasNewer: true, scrollTopBeforeMount: 1000 })
    h.div.setScrollHeight(5100)
    h.hook.restickIfAtBottom()
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(1000)
    expect(h.hook.getScrollState()).toMatchObject({ atBottom: false })
    h.dispose()
  })

  it('does not start to follow when the newer pages arrive after a scroll', () => {
    const h = mountScrollHarness({ hasNewer: true, scrollTopBeforeMount: 1000 })
    h.scrollTo(1200)
    h.setHasNewer(false)
    h.div.setScrollHeight(5100)
    h.hook.restickIfAtBottom()
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(1200)
    h.dispose()
  })

  it('returns to the tail when a gap closes without a move of the reader', () => {
    const h = mountScrollHarness()
    h.setHasNewer(true)
    // The scroller rests, so this change rebases: an own write, which must not end the request.
    h.changeAbove(60)
    expect(h.rebaseCount()).toBe(1)
    h.changeBelow(300)
    h.setHasNewer(false)

    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('keeps the request when the browser clamps the bottom during a gap', () => {
    const h = mountScrollHarness()
    h.setHasNewer(true)
    // ChatView removes the tail siblings while newer messages exist: the content shrinks,
    // and the browser clamps the position at the loaded bottom.
    h.div.setScrollHeight(4900)
    expect(h.div.getScrollTop()).toBe(4400)
    h.hook.handlers.onScroll()
    h.changeBelow(300)
    h.setHasNewer(false)

    expect(h.div.getScrollTop()).toBe(4700)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('follows when the tail becomes live and a tail sibling appears in the same step', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    // ChatView adds the thinking indicator in the update that clears the flag.
    h.div.setScrollHeight(5040)
    h.setHasNewer(false)

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4540)
    h.dispose()
  })

  it('does not follow when the tail becomes live under a mount that never scrolled', () => {
    const h = mountScrollHarness({ hasNewer: true, scrollTopBeforeMount: 1000 })
    h.setHasNewer(false)
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(1000)
    h.dispose()
  })

  it('does not enter follow mode for a hidden pane', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    h.div.setClientHeight(0)
    await h.resizeFlush()
    h.changeBelow(300)
    h.setHasNewer(false)
    h.div.setClientHeight(500)
    await h.resizeFlush()

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('reads follow mode from the request while the pane is hidden', () => {
    const h = mountScrollHarness()
    // A hidden pane reads its position as 0, which would read as a move up from the bottom.
    h.div.setClientHeight(0)
    h.div.setScrollTop(0)
    expect(h.hook.isFollowing()).toBe(true)

    h.setHasNewer(true)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('does not take the loaded bottom for a request at a resize', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    h.div.setClientHeight(480)
    await h.resizeFlush()
    h.setHasNewer(false)
    h.changeBelow(300)

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('updates atBottom when a newer page lands below a reader at the loaded bottom', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    h.changeBelow(300)
    h.setHasNewer(false)

    expect(h.hook.atBottom()).toBe(false)
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('follows when the tail becomes live under a reader at the loaded bottom', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)
    h.setHasNewer(false)
    h.changeBelow(300)

    expect(h.hook.isFollowing()).toBe(true)
    // The rule holds the bottom of the content for a follower: the rows move up by the
    // growth, and the view stays at the bottom with no write while the scroller moves.
    expect(h.virt.layoutShift()).toBe(-300)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    // The rebase at rest moves the shift into the scroll position.
    await h.rest()
    expect(h.div.getScrollTop()).toBe(4800)
    h.dispose()
  })

  it('does not return to the bottom after the reader scrolled up 20px', () => {
    const h = mountScrollHarness()
    h.scrollTo(4480)
    h.changeBelow(100)
    expect(h.div.getScrollTop()).toBe(4480)
    h.dispose()
  })

  it('re-sticks when a tail sibling grows', () => {
    const h = mountScrollHarness()
    h.updateViewport.mockClear()
    h.div.setScrollHeight(5100)
    h.hook.restickIfAtBottom()
    expect(h.div.getScrollTop()).toBe(4600)
    expect(h.updateViewport).not.toHaveBeenCalled()
    h.dispose()
  })

  it('does not re-stick an anchored reader', async () => {
    const h = mountScrollHarness()
    await h.anchoredAt(4000)
    h.div.setScrollHeight(5100)
    h.hook.restickIfAtBottom()
    expect(h.div.getScrollTop()).toBe(4000)
    h.dispose()
  })
})

describe('useChatScroll isFollowingTracked', () => {
  /** A memo over the tracked accessor, as the rail owner of ChatView is, with its run count. */
  function trackedFollowMemo(hook: { isFollowingTracked: () => boolean }) {
    let runs = 0
    const { following, dispose } = createRoot((dispose) => {
      const following = createMemo(() => {
        runs++
        return hook.isFollowingTracked()
      })
      return { following, dispose }
    })
    return {
      following,
      runs: () => runs,
      dispose,
    }
  }

  it('runs a memo again when the reader leaves the tail and when the reader enters it', () => {
    const h = mountScrollHarness()
    const memo = trackedFollowMemo(h.hook)
    expect(memo.following()).toBe(true)

    h.scrollTo(4000)
    expect(memo.following()).toBe(false)

    h.scrollTo(4500)
    expect(memo.following()).toBe(true)
    expect(memo.runs()).toBe(3)
    memo.dispose()
    h.dispose()
  })

  it('runs a memo again when the jump to the latest page settles under a reader place that stays the tail', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    const memo = trackedFollowMemo(h.hook)
    // The reader place is the tail already, and the jump did not settle.
    expect(memo.following()).toBe(false)
    h.setHasNewer(false)
    expect(memo.following()).toBe(false)

    jump.resolve(true)
    await settleJump(jump.promise)

    expect(memo.following()).toBe(true)
    expect(h.hook.isFollowing()).toBe(true)
    memo.dispose()
    h.dispose()
  })

  it('gives a computation that reads isFollowing no dependency on the reader place', () => {
    const h = mountScrollHarness()
    let runs = 0
    const dispose = createRoot((dispose) => {
      createMemo(() => {
        runs++
        return h.hook.isFollowing()
      })
      return dispose
    })
    expect(runs).toBe(1)

    h.scrollTo(4000)
    expect(h.hook.isFollowing()).toBe(false)

    expect(runs).toBe(1)
    dispose()
    h.dispose()
  })
})

describe('useChatScroll forceScrollToBottom', () => {
  it('sticks at once when the tail is loaded', async () => {
    const h = mountScrollHarness()
    await h.anchoredAt(2000)
    h.hook.forceScrollToBottom()
    expect(h.div.getScrollTop()).toBe(4500)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('jumps to the latest page when windowed away', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    expect(jump.onJumpToLatest).toHaveBeenCalledOnce()

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('leaves follow mode when the jump fails', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)

    jump.reject(new Error('the latest page did not load'))
    await settleJump(jump.promise)

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(2000)
    expect(h.hook.getScrollState()).toMatchObject({ atBottom: false })
    h.dispose()
  })

  it.each([
    'clamp',
    'stationary',
    'up',
    'down',
    'passive clamp',
  ])('settles a jump before the event for %s', async (move) => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.onMomentumScroll.mockClear()
    const release = move === 'passive clamp'
      ? undefined
      : pressList(h)
    const writes = h.div.scrollTopWrites()
    if (move.endsWith('clamp')) {
      h.div.setScrollHeight(2400)
      h.hook.restickIfAtBottom()
      h.div.setScrollHeight(5000)
      h.hook.handlers.onScroll()
      expect(h.div.getScrollTop()).toBe(1900)
      expect(h.hook.getScrollState()).toMatchObject({ atBottom: true })
    }
    const drag = move === 'up' || move === 'down'
    const top = move === 'up'
      ? 1800
      : 2200
    if (drag)
      h.div.setScrollTop(top)
    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)
    expect(h.div.getScrollTop()).toBe(drag ? top : 4500)
    h.hook.handlers.onScroll()
    release?.()
    expect(h.div.getScrollTop()).toBe(drag ? top : 4500)
    if (drag)
      expect(h.div.scrollTopWrites()).toBe(writes)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    h.dispose()
  })

  it('leaves a newer command intact when an earlier jump settles', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    const release = pressList(h)
    h.div.setScrollTop(1800)
    h.setHasNewer(false)
    h.hook.forceScrollToBottom()
    jump.resolve(true)
    await settleJump(jump.promise)
    release()
    expect(h.hook.isFollowing()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  for (const command of ['send', 'button', 'End']) {
    for (const before of [true, false]) {
      it.each(['wheel', 'ArrowUp'])(`orders %s with ${command} when input comes first ${before}`, async (input) => {
        const jump = deferredJump()
        const h = mountScrollHarness({
          hasNewer: true,
          hookOptions: { onJumpToLatest: jump.onJumpToLatest },
        })
        await h.anchoredAt(2000)
        if (!before)
          requestTail(h, command)
        if (input === 'wheel')
          h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaY: -10 }))
        else
          h.press(input)
        h.div.setScrollTop(1800)
        if (before)
          requestTail(h, command)
        h.hook.handlers.onScroll()
        h.setHasNewer(false)
        jump.resolve(true)
        await settleJump(jump.promise)
        expect(h.div.getScrollTop()).toBe(before ? 4500 : 1800)
        h.dispose()
      })
    }

    for (const pending of ['jump', 'admission']) {
      it.each([
        [true, true],
        [true, false],
        [false, true],
        [false, false],
      ])(`resets touch travel for ${command} during ${pending} with prior DOM travel %s and new drag %s`, async (moved, drag) => {
        const jump = deferredJump()
        const jumping = pending === 'jump'
        const h = mountScrollHarness({
          hasNewer: jumping,
          holdTargets: !jumping,
          hookOptions: { onJumpToLatest: jump.onJumpToLatest },
        })
        h.scrollTo(2000)
        h.setStagedNewer(!jumping)
        const release = pressList(h, 'touch')
        h.hook.handlers.onTouchMove(finger(50))
        if (moved)
          h.div.setScrollTop(1800)
        requestTail(h, command)
        const cancelled = () => jumping
          ? jump.onJumpToLatest.mock.calls[0]?.[0]?.aborted
          : h.currentTargetState() !== 'waiting'
        for (const y of [50, 58]) {
          h.hook.handlers.onTouchMove(finger(y, 1))
          expect(cancelled()).toBe(false)
        }
        if (drag) {
          h.hook.handlers.onTouchMove(finger(59, 1))
          expect(cancelled()).toBe(true)
        }
        release()
        h.setHasNewer(false)
        jump.resolve(true)
        await settleJump(jump.promise)
        h.reachTarget()
        expect(h.div.getScrollTop()).toBe(drag
          ? (moved ? 1800 : 2000)
          : 4500)
        h.dispose()
      })
    }
  }

  it('sticks after the jump when a row above the viewport measures during the request', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.changeAbove(60)

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('keeps the request through the scroll event of a rebase during the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    // A row above the viewport measures, the rebase at rest writes, and its event arrives.
    h.changeAbove(60)
    expect(h.rebaseCount()).toBe(1)
    h.hook.handlers.onScroll()

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    // The event moved nothing, so it ends no request, although the view sits above the bottom.
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('keeps the position of a reader who scrolled during the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.scrollTo(1000)

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(1000)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('keeps the position of a reader who scrolled down during the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.scrollTo(2300)

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(2300)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('keeps the position of a reader who pages down during the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    // A page of 500 - 48 = 452px leaves the view above the loaded bottom.
    h.hook.pageScroll(1)
    expect(h.div.getScrollTop()).toBe(2452)

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(2452)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('keeps the request when the pane is hidden and shown during the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.changeAbove(60)
    await h.hideThenShow()

    h.setHasNewer(false)
    jump.resolve(true)
    await settleJump(jump.promise)

    // The show sticks to the loaded bottom, because the resize holds the request.
    expect(h.div.getScrollTop()).toBe(4560)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('saves a pending request for the tail as an at-bottom state', async () => {
    const { h } = await mountWithPendingJump(mountScrollHarness)
    h.changeAbove(60)

    expect(h.hook.atBottom()).toBe(false)
    expect(h.hook.getScrollState()).toMatchObject({ atBottom: true, hasMoreNewer: true })
    h.dispose()
  })

  it('saves an anchor for a reader at the loaded bottom of a paged-away window', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)

    expect(h.hook.atBottom()).toBe(true)
    expect(h.hook.getScrollState()).toMatchObject({
      atBottom: false,
      hasMoreNewer: true,
      anchor: { id: 'r45', offsetWithinRow: 0 },
    })
    h.dispose()
  })

  it('leaves follow mode when the jump fails after a row above the viewport measured', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)
    h.changeAbove(60)

    jump.reject(new Error('the latest page did not load'))
    await settleJump(jump.promise)
    h.setHasNewer(false)

    expect(h.div.getScrollTop()).toBe(2060)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('re-checks the bottom when newer messages remain after the jump', async () => {
    const { h, jump } = await mountWithPendingJump(mountScrollHarness)

    jump.resolve(true)
    await settleJump(jump.promise)

    expect(h.div.getScrollTop()).toBe(2000)
    expect(h.hook.atBottom()).toBe(false)
    h.dispose()
  })

  it.each([
    'dispatch',
    'frame',
    'wheel',
    'ArrowUp',
  ])('stops an animation before overwriting new input with %s first', async (order) => {
    const h = mountScrollHarness()
    await h.anchoredAt(2000)
    const release = order === 'dispatch' || order === 'frame'
      ? pressList(h)
      : undefined
    h.hook.scrollToBottom()
    const writes = h.div.scrollTopWrites()
    if (order === 'wheel')
      h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaY: -10 }))
    if (order === 'ArrowUp')
      h.press(order)
    h.div.setScrollTop(1800)
    if (order === 'frame')
      await h.frame()
    h.hook.handlers.onScroll()
    await h.frame()
    release?.()
    await h.frame()
    expect(h.div.scrollTopWrites()).toBe(writes)
    expect(h.div.getScrollTop()).toBe(1800)
    h.dispose()
  })

  it.each([
    'inner',
    'horizontal',
    'zoom',
    'editable',
  ])('continues an animation through %s input', async (input) => {
    const h = mountScrollHarness()
    await h.anchoredAt(2000)
    h.hook.scrollToBottom()
    try {
      if (input === 'inner') {
        const target = innerScrollerTarget(h.div.el, { scrollTop: 200 })
        h.div.el.addEventListener('wheel', h.hook.handlers.onWheel)
        target.dispatchEvent(new WheelEvent('wheel', { deltaY: -10, bubbles: true }))
      }
      else if (input === 'editable') {
        const field = document.createElement('input')
        h.div.el.appendChild(field)
        h.div.el.addEventListener('keydown', h.hook.handlers.onKeyDown)
        field.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowUp', bubbles: true }))
      }
      else {
        // The happy-dom WheelEvent constructor discards modifier keys.
        h.hook.handlers.onWheel({
          deltaX: input === 'horizontal'
            ? 20
            : 0,
          deltaY: -10,
          ctrlKey: input === 'zoom',
        } as WheelEvent)
      }
      for (let frame = 0; frame < 80 && h.div.getScrollTop() < 4500; frame++)
        await h.frame()
      expect(h.div.getScrollTop()).toBe(4500)
    }
    finally {
      h.div.el.remove()
      h.dispose()
    }
  })

  it('selects the jump or the animation in scrollToBottom', async () => {
    const windowed = deferredJump()
    const away = mountScrollHarness({
      hasNewer: true,
      hookOptions: { onJumpToLatest: windowed.onJumpToLatest },
    })
    await away.anchoredAt(2000)
    away.hook.scrollToBottom()
    expect(windowed.onJumpToLatest).toHaveBeenCalledOnce()
    away.dispose()

    const live = deferredJump()
    const h = mountScrollHarness({
      hookOptions: { onJumpToLatest: live.onJumpToLatest },
    })
    await h.anchoredAt(2000)
    h.hook.scrollToBottom()
    for (let frame = 0; frame < 80 && h.div.getScrollTop() < h.maxScrollTop(); frame++)
      await h.frame()

    expect(live.onJumpToLatest).not.toHaveBeenCalled()
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.dispose()
  })
})

// Staged rows are loaded rows that the list does not hold yet: a hidden copy still
// measures them. The harness states what the admission reports beside the rows of its
// virtualizer (see mountScrollHarness).
describe('useChatScroll follow mode with staged rows', () => {
  it('does not follow at the bottom of the list while rows that it showed before are staged below', async () => {
    // After a width change, the rows below the list were in the list before. A reader at
    // the bottom end of the measured rows did not ask for the tail.
    const h = mountScrollHarness({ stagedNewer: true, holdsTail: false })
    await h.anchoredAt(2000)

    h.scrollTo(4500)

    expect(h.hook.atBottom()).toBe(true)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('follows at the bottom once the rows that were staged below joined', async () => {
    const h = mountScrollHarness({ stagedNewer: true, holdsTail: false })
    await h.anchoredAt(2000)
    h.scrollTo(4500)
    expect(h.hook.isFollowing()).toBe(false)

    h.setStagedNewer(false)
    h.setHoldsTail(true)
    h.hook.handlers.onScroll()

    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('follows when the reader reaches the bottom while a new message is staged', async () => {
    // Only a new message is staged below, so the rows of the list still hold the tail.
    const h = mountScrollHarness({ stagedNewer: true })
    await h.anchoredAt(2000)

    h.scrollTo(4500)
    expect(h.hook.isFollowing()).toBe(true)

    // The message joins: the list grows below, with no scroll event.
    h.setStagedNewer(false)
    h.changeBelow(300)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.dispose()
  })

  it('does not follow when a newer page arrives under a reader at the loaded bottom', async () => {
    const h = mountScrollHarness({ hasNewer: true })
    await h.anchoredAt(4000)
    h.scrollTo(4500)

    // The page arrives: its rows are staged, and they are no new messages.
    batch(() => {
      h.setStagedNewer(true)
      h.setHoldsTail(false)
      h.setHasNewer(false)
    })

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('keeps a follower in follow mode while a new message is staged', () => {
    const h = mountScrollHarness()
    expect(h.hook.isFollowing()).toBe(true)

    h.setStagedNewer(true)
    h.changeBelow(300)

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.dispose()
  })

  it('keeps a follower in follow mode for a forced scroll to the bottom while a new message is staged', () => {
    // The target of a request would wait here: the new message is not measured yet.
    const h = mountScrollHarness({ holdTargets: true })
    expect(h.hook.isFollowing()).toBe(true)
    h.setStagedNewer(true)

    // A send and a control response force the scroll to the bottom.
    h.hook.forceScrollToBottom()

    // The reader has the tail already, so nothing waits: follow mode shows the message
    // when it is measured, and no row of the loaded bottom counts as loading.
    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atStagedBottomEdge()).toBe(false)
    expect(h.requestedTargets()).toEqual([])
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    h.dispose()
  })

  it('waits for the tail at a forced scroll to the bottom when rows that the list showed before are staged below', () => {
    const h = mountScrollHarness({ holdTargets: true })
    // After a width change, the rows below the rows of the list are no new messages.
    h.setStagedNewer(true)
    h.setHoldsTail(false)

    h.hook.forceScrollToBottom()

    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
    ])
    expect(h.hook.isFollowing()).toBe(false)
    h.reachTarget()
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('keeps a returned drag out of the waiting request', () => {
    const h = waitingAt()
    const release = pressList(h)
    for (const top of [1800, 2000]) {
      h.div.setScrollTop(top)
      h.hook.restickIfAtBottom()
    }
    release()
    h.hook.handlers.onScroll()
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    expect(h.currentTargetState()).toBe('waiting')
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  for (const top of [1800, 2200]) {
    it.each([
      'event',
      'admission',
      'frame',
      'release',
    ])(`protects a drag to ${top} across %s before delivery`, async (first) => {
      const h = waitingAt()
      h.div.setClientHeight(600)
      triggerResizeObserversSync()
      const release = pressList(h)
      const writes = h.div.scrollTopWrites()
      h.div.setScrollTop(top)
      if (first === 'release')
        release()
      if (first === 'admission')
        h.reachTarget()
      await h.frame()
      if (first !== 'event')
        h.reachTarget()
      h.hook.handlers.onScroll()
      expect(h.currentTargetState()).toBeUndefined()
      h.reachTarget()
      if (first !== 'release')
        release()
      expect(h.div.getScrollTop()).toBe(top)
      expect(h.div.scrollTopWrites()).toBe(writes)
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      h.dispose()
    })
  }

  it('keeps an exact contraction during a press while waiting', async () => {
    const h = waitingAt()
    const release = pressList(h)
    h.div.setClientHeight(600)
    h.div.setScrollHeight(2500)
    triggerResizeObserversSync()
    h.div.setScrollHeight(5000)
    await h.frame()
    h.hook.handlers.onScroll()
    expect(h.currentTargetState()).toBe('waiting')
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(4400)
    release()
    h.dispose()
  })

  for (const device of ['pointer', 'touch']) {
    for (const observed of [true, false]) {
      it.each([
        'admission',
        'dispatch',
        'release',
        'drag',
      ])(`distinguishes passive travel before ${device} with observation ${observed} and %s first`, (first) => {
        const h = waitingAt()
        h.div.setScrollTop(2200)
        if (observed)
          h.hook.restickIfAtBottom()
        const release = pressList(h, device)
        if (first === 'drag') {
          h.div.setScrollTop(2000)
          h.hook.restickIfAtBottom()
          if (device === 'pointer') {
            h.hook.handlers.onPointerDown(new PointerEvent('pointerdown', { pointerId: 2, isPrimary: false }))
          }
          else {
            h.hook.handlers.onTouchStart({
              touches: [{}, {}],
            } as unknown as TouchEvent)
          }
        }
        if (first === 'release')
          release()
        expect(h.onMomentumScroll).not.toHaveBeenCalled()
        if (first === 'admission')
          h.reachTarget()
        h.hook.handlers.onScroll()
        if (first !== 'release')
          release()
        if (device === 'pointer' && first === 'drag')
          window.dispatchEvent(new PointerEvent('pointerup', { pointerId: 2 }))
        if (first !== 'admission' && first !== 'drag')
          expect(h.currentTargetState()).toBe('waiting')
        expect(h.onMomentumScroll).toHaveBeenCalledTimes(first === 'release' || first === 'dispatch'
          ? 1
          : 0)
        h.reachTarget()
        expect(h.div.getScrollTop()).toBe(first === 'drag'
          ? 2000
          : 4500)
        h.dispose()
      })
    }
  }

  for (const end of [848.8, 848.3]) {
    it.each([true, false])(`measures a fractional return to ${end} with release first %s`, (releaseFirst) => {
      const h = waitingAt(800)
      h.div.setScrollTop(848.8)
      const release = pressList(h)
      h.div.setScrollTop(2898.4)
      h.hook.restickIfAtBottom()
      h.div.setScrollTop(end)
      if (releaseFirst)
        release()
      h.hook.handlers.onScroll()
      if (!releaseFirst)
        release()
      h.hook.handlers.onScroll()
      expect(h.onMomentumScroll).toHaveBeenCalledTimes(end === 848.8
        ? 1
        : 0)
      h.reachTarget()
      expect(h.div.getScrollTop()).toBe(end === 848.8
        ? 4500
        : end)
      h.dispose()
    })
  }

  for (const presses of [1, 2]) {
    it.each([2000, 4500])(`keeps an excursion from %i continuous across ${presses} stationary gestures`, (top) => {
      const h = top === 2000
        ? waitingAt()
        : mountScrollHarness()
      if (top === 4500)
        h.div.setScrollHeight(5200)
      h.div.setScrollTop(top === 2000
        ? 2200
        : 4600)
      triggerResizeObserversSync()
      for (let i = 0; i < presses; i++)
        pressList(h)()
      h.div.setScrollTop(top)
      h.updateViewport.mockClear()
      vi.advanceTimersByTime(100)
      h.hook.handlers.onScroll()
      expect(h.updateViewport).toHaveBeenLastCalledWith(top, 500, undefined)
      expect(h.onMomentumScroll).not.toHaveBeenCalled()
      if (top === 2000)
        expect(h.currentTargetState()).toBe('waiting')
      h.reachTarget()
      expect(h.hook.isFollowing()).toBe(true)
      h.dispose()
    })
  }

  it.each([2200, 2300])('starts a replacement pointer at its own press before movement to %i', (top) => {
    const h = waitingAt()
    pressList(h)
    h.div.setScrollTop(2200)
    const release = pressList(h, 'pointer', 2)
    h.div.setScrollTop(top)
    h.hook.handlers.onScroll()
    release()
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(top === 2200
      ? 4500
      : top)
    h.dispose()
  })

  function observeTwice(h: ScrollHarness) {
    const before = h.hook.readHistoryIntent()
    for (let i = 0; i < 2; i++) {
      h.hook.restickIfAtBottom()
      expect(h.hook.readHistoryIntent()).toBe(before)
    }
  }

  function dragAcrossClamp() {
    const h = waitingAt()
    const release = pressList(h)
    h.div.setScrollTop(2200)
    observeTwice(h)
    h.div.setScrollHeight(2400)
    observeTwice(h)
    h.div.setScrollHeight(5000)
    observeTwice(h)
    h.updateViewport.mockClear()
    return { h, release }
  }

  it.each([
    'clamp',
    'drag',
    'observed',
    'release',
    'return',
    'unobserved',
  ])('uses the latest uninterrupted displacement for %s', (order) => {
    const { h, release } = order === 'unobserved'
      ? (() => {
          const h = waitingAt()
          return {
            h,
            release: pressList(h),
          }
        })()
      : dragAcrossClamp()
    if (order !== 'clamp')
      h.div.setScrollTop(1700)
    if (['observed', 'return', 'release'].includes(order))
      observeTwice(h)
    if (order === 'return') {
      h.div.setScrollTop(1900)
      observeTwice(h)
    }
    if (order === 'observed') {
      triggerResizeObserversSync()
      h.div.setScrollHeight(5040)
      observeTwice(h)
    }
    vi.advanceTimersByTime(100)
    if (order === 'release')
      release()
    else
      h.hook.handlers.onScroll()
    const newer = order === 'return' || order === 'clamp'
    const top = newer ? 1900 : 1700
    expect(h.currentTargetState()).toBeUndefined()
    expect(h.updateViewport).toHaveBeenLastCalledWith(top, 500, {
      dir: newer ? 'newer' : 'older',
      px: order === 'unobserved'
        ? 300
        : 200,
    })
    h.hook.handlers.onScroll()
    expect(h.updateViewport).toHaveBeenLastCalledWith(top, 500, undefined)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(top)
    if (order !== 'release')
      release()
    h.dispose()
  })

  it.each([1900, 1900.5])('separates a raw contact at %f from fractional travel', (contact) => {
    const h = waitingAt()
    const release = pressList(h)
    h.div.setScrollTop(1999.5)
    observeTwice(h)
    h.div.setScrollHeight(2400)
    h.div.setRawScrollTop(contact)
    observeTwice(h)
    h.div.setScrollHeight(5000)
    expect(h.div.getScrollTop()).toBe(contact)
    observeTwice(h)
    h.div.setScrollTop(1900.5)
    vi.advanceTimersByTime(100)
    h.hook.handlers.onScroll()
    expect(h.currentTargetState()).toBeUndefined()
    expect(h.updateViewport).toHaveBeenLastCalledWith(1900.5, 500, {
      dir: contact === 1900
        ? 'newer'
        : 'older',
      px: 0.5,
    })
    release()
    h.dispose()
  })

  it.each([0, 10, 100])('times the next displacement after a clamp with second step %i', async (step) => {
    const { h, release } = dragAcrossClamp()
    if (step)
      vi.advanceTimersByTime(100)
    h.hook.handlers.onScroll()
    expect(h.currentTargetState()).toBeUndefined()
    expect(h.updateViewport).toHaveBeenLastCalledWith(1900, 500, step
      ? { dir: 'newer', px: 200 }
      : undefined)
    if (!step)
      await h.resizeFlush()
    vi.advanceTimersByTime(100)
    const top = 1900 + (step || 100)
    h.div.setScrollTop(top)
    h.hook.handlers.onScroll()
    expect(h.updateViewport).toHaveBeenLastCalledWith(top, 500, { dir: 'newer', px: step || 300 })
    release()
    h.dispose()
  })

  it('times a reader move across a pure clamp from the last reader sample', () => {
    const h = mountScrollHarness()
    h.scrollTo(2000)
    vi.advanceTimersByTime(40)
    h.div.setScrollHeight(2450)
    h.hook.handlers.onScroll()
    h.div.setScrollHeight(5000)
    h.div.setScrollTop(2050)
    vi.advanceTimersByTime(60)
    h.hook.handlers.onScroll()
    expect(h.updateViewport).toHaveBeenLastCalledWith(2050, 500, { dir: 'newer', px: 100 })
    h.dispose()
  })

  it('resumes paused prefetch on delivery after declining admission', async () => {
    let older = false
    let fetching = false
    const onLoadOlderMessages = vi.fn(() => {
      fetching = true
    })
    const h = mountScrollHarness({
      holdTargets: true,
      hookOptions: {
        hasOlderMessages: () => older,
        fetchingOlder: () => fetching,
        onLoadOlderMessages,
      },
    })
    h.scrollTo(2000)
    h.setStagedNewer(true)
    h.hook.forceScrollToBottom()
    const release = pressList(h)
    older = true
    h.div.setClientHeight(600)
    triggerResizeObserversSync()
    h.div.setScrollTop(100)
    h.reachTarget()
    await h.frame()
    expect(onLoadOlderMessages).not.toHaveBeenCalled()
    h.hook.handlers.onScroll()
    expect(onLoadOlderMessages).toHaveBeenCalledOnce()
    release()
    h.dispose()
  })

  it.each(['send', 'End'])('keeps a drag at the old inferred maximum after %s', (command) => {
    const h = mountScrollHarness({ holdTargets: true })
    h.scrollTo(4490)
    h.setStagedNewer(true)
    const release = pressList(h)
    try {
      h.div.setScrollHeight(5200)
      h.div.setClientHeight(600)
      expect(h.div.getScrollTop()).toBe(4490)
      // The command sees the new range before the resize observer. A later drag
      // to the old inferred contact at 4400 is not a clamp in that range.
      requestTail(h, command)
      expect(h.currentTargetState()).toBe('waiting')
      h.div.setScrollTop(4400)
      h.reachTarget()
      expect(h.div.getScrollTop()).toBe(4400)
    }
    finally {
      release()
      h.dispose()
    }
  })

  for (const command of ['send', 'End', 'button']) {
    it.each(['dispatch', 'admission', 'new drag'])(`allows only a drag after ${command} to cancel with %s first`, (order) => {
      const h = mountScrollHarness({ holdTargets: true })
      h.scrollTo(2000)
      h.setStagedNewer(true)
      const release = pressList(h)
      h.div.setScrollTop(1800)
      requestTail(h, command)
      if (order === 'new drag')
        h.div.setScrollTop(1600)
      if (order === 'admission')
        h.reachTarget()
      h.hook.handlers.onScroll()
      h.reachTarget()
      expect(h.div.getScrollTop()).toBe(order === 'new drag'
        ? 1600
        : 4500)
      release()
      h.dispose()
    })
  }

  it('keeps a waiting tail at an exact inferred contact during a press', () => {
    const h = mountScrollHarness({ holdTargets: true })
    h.setStagedNewer(true)
    h.setHoldsTail(false)
    h.hook.forceScrollToBottom()
    const release = pressList(h)
    h.div.setClientHeight(503)
    h.div.setScrollHeight(5001)
    triggerResizeObserversSync()
    h.hook.handlers.onScroll()
    expect(h.currentTargetState()).toBe('waiting')
    h.div.setScrollHeight(5041)
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(4538)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    release()
    h.dispose()
  })

  it('waits for the tail, and sticks when it is reached, at a forced scroll to the bottom of a reader who scrolled up', async () => {
    const h = mountScrollHarness({ holdTargets: true })
    await h.anchoredAt(2000)
    h.setStagedNewer(true)

    h.hook.forceScrollToBottom()

    // The reader has no tail yet, so the view stays until the last rows are measured.
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
    ])
    expect(h.div.getScrollTop()).toBe(2000)

    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('asks for the tail, and starts no animation, for the button while no row is in the list', async () => {
    const h = mountScrollHarness({ awaitingFirstView: true, holdTargets: true })
    const writes = h.div.scrollTopWrites()

    h.hook.scrollToBottom()
    await h.frame()
    await h.frame()

    // The first view asked for the tail, and the button asks again: no row of the list
    // holds a bottom that an animation could move to.
    expect(h.requestedTargets()).toEqual([
      { kind: 'tail' },
      { kind: 'tail' },
    ])
    expect(h.div.scrollTopWrites()).toBe(writes)
    h.dispose()
  })

  it('enters follow mode again at the bottom of a window with no row', async () => {
    // Content outside the rows makes the list scroll: a banner, or a streaming block.
    // The admission reports a held tail for a window with no row.
    const h = mountScrollHarness({ heights: [], scrollHeight: 5000 })
    await h.anchoredAt(1000)
    expect(h.hook.isFollowing()).toBe(false)

    h.scrollTo(4500)

    expect(h.hook.atBottom()).toBe(true)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('asks for the top when a jump to the latest page fails during the first view', async () => {
    const jump = deferredJump()
    const h = mountScrollHarness({
      hasNewer: true,
      awaitingFirstView: true,
      holdTargets: true,
      hookOptions: {
        savedViewportScroll: () => ({ atBottom: true, hasMoreNewer: true }),
        onClearSavedViewportScroll: vi.fn(),
        onJumpToLatest: jump.onJumpToLatest,
      },
    })
    // The mount starts the jump, and asks for no place while it is pending.
    expect(jump.onJumpToLatest).toHaveBeenCalledOnce()
    expect(h.requestedTargets()).toEqual([])

    jump.reject(new Error('the latest page did not load'))
    await settleJump(jump.promise)

    // The request for the tail ended with its fetch, also during the first view.
    expect(h.hook.getScrollState()).toMatchObject({ atBottom: false })
    expect(h.requestedTargets().at(-1)).toEqual({ kind: 'top' })

    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(0)
    expect(h.hook.isFollowing()).toBe(false)
    h.dispose()
  })

  it('waits for the rows of the latest page when the jump of End arrives on staged rows', async () => {
    const { h, jump } = await mountWithPendingJump(opts => mountScrollHarness({ ...opts, holdTargets: true }))

    // The store clears its newer-pages flag when the page arrives, before the landing of
    // the jump runs. The rows of the page are staged then, and they are no new messages,
    // so the rows of the list do not hold the tail.
    h.setStagedNewer(true)
    h.setHoldsTail(false)
    h.setHasNewer(false)
    h.changeBelow(300)
    expect(h.div.getScrollTop()).toBe(2000)
    expect(h.hook.isFollowing()).toBe(false)

    jump.resolve(true)
    await settleJump(jump.promise)
    expect(h.div.getScrollTop()).toBe(2000)
    expect(h.requestedTargets().at(-1)).toEqual({ kind: 'tail' })

    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('keeps follow mode when hasNewerMessages briefly hides and restores tail siblings before a scroll event', () => {
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 500 })
    expect(h.div.getScrollTop()).toBe(4500)
    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)

    // Setting hasNewerMessages unmounts tail siblings (e.g. ThinkingIndicator) in the same
    // render pass, shrinking scrollHeight and clamping scrollTop down by their height.
    const indicatorHeight = 52
    h.div.setScrollHeight(5000 - indicatorHeight)
    expect(h.div.getScrollTop()).toBe(4500 - indicatorHeight)
    h.setHasNewer(true)

    // Clearing hasNewerMessages before the browser delivers the clamped scroll event
    // remounts the tail siblings, restoring scrollHeight while scrollTop is still clamped.
    h.div.setScrollHeight(5000)
    h.setHasNewer(false)

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4500)

    // Delivering the scroll event afterward must not misread the earlier clamp as an upward scroll.
    h.hook.handlers.onScroll()
    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('preserves a real upward scroll that happens before hasNewerMessages hides and restores tail siblings', () => {
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 500 })
    expect(h.div.getScrollTop()).toBe(4500)

    // The reader scrolls up before the event fires, then hasNewerMessages hides and restores tail siblings.
    h.div.setScrollTop(4000)
    h.div.setScrollHeight(4948)
    h.setHasNewer(true)
    h.div.setScrollHeight(5000)
    h.setHasNewer(false)

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.hook.atBottom()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4000)

    h.hook.handlers.onScroll()
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4000)
    h.dispose()
  })

  it('resticks past restored tail siblings when hasNewerMessages clears in the same update as an older prepend', () => {
    const h = mountScrollHarness({
      scrollHeight: 5000,
      clientHeight: 500,
      hasNewer: false,
      messages: messagesAtSeqs([10, 11]),
    })
    expect(h.div.getScrollTop()).toBe(4500)

    // Hide tail siblings and deliver the clamped scroll event so seen matches 4448.
    h.div.setScrollHeight(4948)
    h.setHasNewer(true)
    h.hook.handlers.onScroll()
    expect(h.div.getScrollTop()).toBe(4448)

    // Clear hasNewerMessages (restoring tail siblings) alongside a pure older prepend,
    // which skips the auto-scroll effect's tail branch.
    h.div.setScrollHeight(5000)
    batch(() => {
      h.setMessages(messagesAtSeqs([9, 10, 11]))
      h.setHasNewer(false)
    })

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it('keeps a scrolled-up reader in place when hasNewerMessages toggles false -> true -> false', async () => {
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 500 })
    await h.anchoredAt(1500)
    expect(h.hook.isFollowing()).toBe(false)
    expect(h.hook.atBottom()).toBe(false)

    h.div.setScrollHeight(4948)
    h.setHasNewer(true)
    h.div.setScrollHeight(5000)
    h.setHasNewer(false)

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.hook.atBottom()).toBe(false)
    expect(h.div.getScrollTop()).toBe(1500)
    h.dispose()
  })

  it('keeps follow mode when a control answer closes the banner, rebounds height, and appends the response', () => {
    // Question banner open: viewport is shrunk to 350px, stuck at bottom (4650).
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 350 })
    expect(h.div.getScrollTop()).toBe(4650)
    h.onMomentumScroll.mockClear()

    // Submitting the answer unmounts the control banner: viewport peaks at 600px,
    // clamping scrollTop to 4400. The composer layout observer notes that peak.
    h.div.setClientHeight(600)
    expect(h.div.getScrollTop()).toBe(4400)
    h.hook.noteScrollRange()

    // Before ResizeObserver or the delayed scroll event arrives, restoring a saved
    // multiline chat draft (or a padding transition) rebounds the viewport to 540px
    // while the persisted response row and ThinkingIndicator grow scrollHeight to 5080.
    h.div.setClientHeight(540)
    triggerResizeObserversSync()
    h.div.setScrollHeight(5080)
    h.hook.handlers.onScroll()

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.div.getScrollTop()).toBe(5080 - 540)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    h.dispose()
  })

  it('keeps follow mode when a new question collapses ThinkingIndicator or swaps a multiline draft before shrinking the viewport', async () => {
    // Agent working at bottom with a multiline chat draft (500px viewport).
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 500 })
    expect(h.div.getScrollTop()).toBe(4500)
    h.onMomentumScroll.mockClear()

    // WAITING_FOR_USER collapses ThinkingIndicator (-36px) and swapDraft clears the
    // multiline chat draft (+80px viewport), clamping scrollTop twice; tail-sibling
    // ResizeObserver and composer layout observer note each clamp.
    h.div.setScrollHeight(4964)
    h.hook.restickIfAtBottom()
    h.div.setClientHeight(580)
    expect(h.div.getScrollTop()).toBe(4964 - 580)
    h.hook.noteScrollRange()

    // ControlRequestContent then mounts and shrinks the viewport to 350px.
    h.div.setClientHeight(350)
    triggerResizeObserversSync()
    await h.frame()
    h.hook.handlers.onScroll()

    expect(h.hook.isFollowing()).toBe(true)
    expect(h.hook.atBottom()).toBe(true)
    expect(h.div.getScrollTop()).toBe(4964 - 350)
    expect(h.onMomentumScroll).not.toHaveBeenCalled()
    h.dispose()
  })

  it('still leaves follow mode on a real upward scroll right before a control banner closes and rebounds', () => {
    const h = mountScrollHarness({ scrollHeight: 5000, clientHeight: 350 })
    expect(h.div.getScrollTop()).toBe(4650)

    // Reader scrolls up 400px before the scroll event arrives.
    h.div.setScrollTop(4250)
    h.div.setClientHeight(600)
    h.hook.noteScrollRange()
    h.div.setClientHeight(540)
    triggerResizeObserversSync()
    h.div.setScrollHeight(5080)
    h.hook.handlers.onScroll()

    expect(h.hook.isFollowing()).toBe(false)
    expect(h.div.getScrollTop()).toBe(4250)
    h.dispose()
  })
})
