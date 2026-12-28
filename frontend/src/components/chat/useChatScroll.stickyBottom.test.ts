import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { inRoot } from '~/test-support/async'
import { distFromBottom, FOLLOW_TOLERANCE_PX } from './chatScrollGeometry'
import { useChatScroll } from './useChatScroll'
import { installScrollTestEnv, makeFakeScrollDiv, makeGrowableVirtualizer, makeStubVirtualizer, mountScrollHarness, withStaticAdmission } from './useChatScroll.testkit'

installScrollTestEnv()

describe('useChatScroll auto-scroll signature', () => {
  it('scrolls to bottom when agentStatus transitions from ACTIVE to STARTING', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      // Viewport: content is 1000px tall, viewport 500px, user is at the
      // bottom (scrollTop = scrollHeight - clientHeight).
      div.setScrollHeight(1000)
      div.setClientHeight(500)
      div.setScrollTop(500)

      const [messages] = createSignal<AgentChatMessage[]>([])
      const [agentWorking] = createSignal<boolean | undefined>(false)
      const [agentStatus, setAgentStatus] = createSignal<AgentStatus | undefined>(AgentStatus.ACTIVE)

      const hook = useChatScroll(withStaticAdmission({
        virtualizer: makeStubVirtualizer(),
        messages,
        agentWorking,
        agentStatus,
      }))
      hook.attachListRef(div.el)

      // Drain the initial createEffect run. The first run records the
      // current scrollHeight as lastAutoScrollHeight, so subsequent runs
      // only scroll when scrollHeight grows.
      await Promise.resolve()
      await Promise.resolve()

      // Simulate the inline AgentStartupBanner appearing: scrollHeight
      // grows because the banner is rendered after the message list.
      // The auto-scroll effect must re-run because agentStatus changed,
      // even though messages.length and messageVersion did not.
      div.setScrollHeight(1100)
      setAgentStatus(AgentStatus.STARTING)
      await Promise.resolve()
      await Promise.resolve()

      // Auto-scroll writes scrollTop = scrollHeight (1100); the fake div
      // clamps to scrollHeight - clientHeight (600), matching the real
      // browser behavior the hook relies on.
      expect(div.getScrollTop()).toBe(600)
    }))

  it('still saves the at-bottom state even without an anchor', () => {
    createRoot((dispose) => {
      const div = makeFakeScrollDiv()
      div.setScrollHeight(500)
      div.setClientHeight(500) // content fits -> at the bottom
      const [messages] = createSignal<AgentChatMessage[]>([])
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: makeStubVirtualizer(),
        messages,
      }))
      hook.attachListRef(div.el)
      hook.handlers.onScroll()
      const state = hook.getScrollState()
      expect(state).toBeDefined()
      expect(state!.atBottom).toBe(true)
      expect(state!.anchor).toBeUndefined()
      dispose()
    })
  })
})

describe('useChatScroll scroll-to-bottom animation', () => {
  it('hands off to sticky-bottom instead of chasing a target that grows every frame', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setClientHeight(500)
      let scrollHeight = 10000
      div.setScrollHeight(scrollHeight)
      div.setScrollTop(0)
      const [messages] = createSignal<AgentChatMessage[]>([])
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: makeStubVirtualizer(),
        messages,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()
      await Promise.resolve()

      hook.scrollToBottom()
      // Grow the target far faster than the step can close it each frame, so the
      // animation can only terminate via the frame cap -- never by reaching the
      // bottom. stickToBottom jumps scrollTop to the absolute bottom; the chase
      // (scrollTop += step) never lands there while the target keeps moving.
      let frames = 0
      let stuck = false
      while (frames < 200) {
        scrollHeight += 100000
        div.setScrollHeight(scrollHeight)
        await Promise.resolve() // run one animate frame against this height
        frames++
        if (div.getScrollTop() === scrollHeight - 500) {
          stuck = true
          break
        }
      }
      expect(stuck).toBe(true)
      // The frame cap is 60; the hand-off fires shortly after. An uncapped loop
      // would chase all the way to the 200-frame safety bound.
      expect(frames).toBeLessThanOrEqual(65)
      expect(distFromBottom(div.el)).toBeLessThanOrEqual(FOLLOW_TOLERANCE_PX)
    }))

  it('a tap (pointerdown) mid-animation stops the coasting scroll immediately', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setClientHeight(500)
      div.setScrollHeight(10000)
      div.setScrollTop(0)
      const [messages] = createSignal<AgentChatMessage[]>([])
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: makeStubVirtualizer(),
        messages,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()
      await Promise.resolve()

      // Park at the top AFTER the mount restick settles, so the animation genuinely
      // has 9500px to travel.
      div.setScrollTop(0)
      hook.handlers.onScroll()
      expect(div.getScrollTop()).toBe(0)

      // Start the animation and grab the surface BEFORE its first frame delivers
      // (the testkit rAF fires on a microtask, so nothing has run yet). The grab's
      // cancelPendingScroll must cancel that queued frame so the view never moves.
      // (The testkit's rAF is cancelable for exactly this: with a no-op
      // cancelAnimationFrame the "cancelled" frame still fired, kept writing
      // scrollTop, and this regression was unobservable.)
      hook.scrollToBottom()
      hook.handlers.onPointerDown(new PointerEvent('pointerdown', { pointerId: 1, isPrimary: true }))
      await Promise.resolve()
      await Promise.resolve()
      await Promise.resolve()

      expect(div.getScrollTop()).toBe(0) // the queued frame never ran
    }))
})

describe('useChatScroll tail growth', () => {
  it('stays 20px above the tail when the tail grows', () =>
    inRoot(async () => {
      const div = makeFakeScrollDiv()
      div.setClientHeight(500)
      div.setScrollHeight(2000)
      const { virt, setTotal } = makeGrowableVirtualizer()
      setTotal(2000)
      const [messages] = createSignal<AgentChatMessage[]>([])
      const hook = useChatScroll(withStaticAdmission({
        virtualizer: virt,
        messages,
      }))
      hook.attachListRef(div.el)
      await Promise.resolve()
      await Promise.resolve()
      expect(div.getScrollTop()).toBe(1500)

      div.setScrollTop(1480)
      hook.handlers.onScroll()
      div.setScrollHeight(2100)
      setTotal(2100)
      await Promise.resolve()
      await Promise.resolve()

      expect(div.getScrollTop()).toBe(1480)
    }))
})

describe('useChatScroll buffer-fill pause', () => {
  it('pauses the buffer fill on a zero wheel', async () => {
    const onLoadOlderMessages = vi.fn()
    const h = mountScrollHarness({
      messages: [],
      hookOptions: {
        hasOlderMessages: () => true,
        onLoadOlderMessages,
      },
    })
    await h.anchoredAt(600)
    onLoadOlderMessages.mockClear()

    // The trackpad momentum-cancel: the reader rests the fingers to stop a scroll.
    h.hook.handlers.onWheel(new WheelEvent('wheel', { deltaX: 0, deltaY: 0 }))
    h.setMessages([{} as AgentChatMessage])
    expect(onLoadOlderMessages).not.toHaveBeenCalled()

    h.scrollTo(590)
    expect(onLoadOlderMessages).toHaveBeenCalled()
    h.dispose()
  })
})

describe('useChatScroll restickIfAtBottom', () => {
  it('writes nothing when the view sits less than a pixel above the bottom', () => {
    const h = mountScrollHarness()
    // A fractional zoom leaves a sub-pixel range below a follower that a browser cannot
    // scroll: its scrollTop holds whole device pixels.
    h.div.setScrollHeight(5000.5)
    const writes = h.div.scrollTopWrites()

    h.hook.restickIfAtBottom()

    expect(h.div.scrollTopWrites()).toBe(writes)
    expect(h.hook.isFollowing()).toBe(true)
    h.dispose()
  })

  it('follows a growth of a whole pixel', () => {
    const h = mountScrollHarness()
    h.div.setScrollHeight(5001)

    h.hook.restickIfAtBottom()

    expect(h.div.getScrollTop()).toBe(4501)
    h.dispose()
  })
})

describe('useChatScroll tabActive suspension', () => {
  it('defers streaming auto-scroll while inactive and flushes synchronously on reveal without older-buffer fetch', () => {
    const [tabActive, setTabActive] = createSignal(true)
    const onLoadOlderMessages = vi.fn()
    const h = mountScrollHarness({
      messages: [{} as AgentChatMessage],
      hookOptions: {
        tabActive,
        hasOlderMessages: () => true,
        onLoadOlderMessages,
      },
    })
    expect(h.hook.isFollowing()).toBe(true)

    // Hide the tab (`visibility: hidden` keeps clientHeight > 0).
    setTabActive(false)
    const writesBeforeHiddenStream = h.div.scrollTopWrites()
    h.div.setScrollHeight(6000)
    h.setMessages([{} as AgentChatMessage, {} as AgentChatMessage])

    // Zero scroll writes while inactive.
    expect(h.div.scrollTopWrites()).toBe(writesBeforeHiddenStream)
    expect(h.div.getScrollTop()).toBe(4500)

    // Returning to the tab flushes synchronously to the bottom before older-buffer fill runs.
    onLoadOlderMessages.mockClear()
    setTabActive(true)
    expect(h.div.getScrollTop()).toBe(5500)
    expect(onLoadOlderMessages).not.toHaveBeenCalled()
    h.dispose()
  })

  it('preserves a scrolled-up reading position across hidden streaming updates and reveal', async () => {
    const [tabActive, setTabActive] = createSignal(true)
    const h = mountScrollHarness({
      messages: [{} as AgentChatMessage],
      hookOptions: { tabActive },
    })
    await h.anchoredAt(1200)
    expect(h.hook.isFollowing()).toBe(false)

    setTabActive(false)
    const writesBefore = h.div.scrollTopWrites()
    h.div.setScrollHeight(6000)
    h.setMessages([{} as AgentChatMessage, {} as AgentChatMessage])
    expect(h.div.scrollTopWrites()).toBe(writesBefore)

    setTabActive(true)
    expect(h.div.getScrollTop()).toBe(1200)
    expect(h.div.scrollTopWrites()).toBe(writesBefore)
    h.dispose()
  })

  it('skips restickIfAtBottom writes while tabActive is false and flushes on reveal', () => {
    const [tabActive, setTabActive] = createSignal(true)
    const h = mountScrollHarness({
      messages: [{} as AgentChatMessage],
      hookOptions: { tabActive },
    })
    expect(h.hook.isFollowing()).toBe(true)

    setTabActive(false)
    const writesBefore = h.div.scrollTopWrites()
    h.div.setScrollHeight(5600)
    h.hook.restickIfAtBottom()
    expect(h.div.scrollTopWrites()).toBe(writesBefore)
    expect(h.div.getScrollTop()).toBe(4500)

    setTabActive(true)
    expect(h.div.getScrollTop()).toBe(5100)
    h.dispose()
  })

  it('still captures scroll state while tabActive is false so unmounting a hidden warm pane preserves reading position', async () => {
    const [tabActive, setTabActive] = createSignal(true)
    const h = mountScrollHarness({
      messages: [{} as AgentChatMessage],
      hookOptions: { tabActive },
    })
    await h.anchoredAt(1200)
    expect(h.hook.isFollowing()).toBe(false)

    setTabActive(false)
    const saved = h.hook.getScrollState()
    expect(saved).toBeDefined()
    expect(saved?.atBottom).toBe(false)
    h.dispose()
  })
})
