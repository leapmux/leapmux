import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'

import { useChatScroll } from './useChatScroll'
import { innerScrollerTarget, installScrollTestEnv, makeFakeScrollDiv, makeStubVirtualizer, mountScrollHarness, withStaticAdmission } from './useChatScroll.testkit'

installScrollTestEnv()

describe('useChatScroll explicit edge-intent tolerance', () => {
  function setupEdge(scrollTop: number) {
    const div = makeFakeScrollDiv()
    div.setScrollHeight(5000)
    div.setClientHeight(500)
    div.setScrollTop(scrollTop)
    const [messages] = createSignal<AgentChatMessage[]>([])
    let olderLoads = 0
    let newerLoads = 0
    const hook = useChatScroll(withStaticAdmission({
      virtualizer: makeStubVirtualizer(),
      messages,
      hasOlderMessages: () => true,
      hasNewerMessages: () => true,
      onLoadOlderMessages: () => { olderLoads++ },
      onLoadNewerMessages: () => { newerLoads++ },
    }))
    hook.attachListRef(div.el)
    return {
      hook,
      getOlder: () => olderLoads,
      getNewer: () => newerLoads,
    }
  }

  it('loads older on a wheel-up at a sub-pixel scrollTop (fractional DPI/zoom)', () =>
    createRoot((dispose) => {
      // A layout change or clamp on a fractional-DPI display can leave scrollTop at 0.5 even
      // when the viewport is visually at the very top. An exact `=== 0` gate would
      // never fire here while the tolerant bottom side does -- the two edges must
      // behave symmetrically.
      const { hook, getOlder } = setupEdge(0.5)
      hook.handlers.onWheel({ deltaX: 0, deltaY: -120, ctrlKey: false } as WheelEvent)
      expect(getOlder()).toBe(1)
      dispose()
    }))

  it('does NOT load older on a wheel-up when scrolled past the edge tolerance', () =>
    createRoot((dispose) => {
      // Well below the top: a wheel-up is ordinary scrolling, not a reach-the-top
      // intent, so it must not page older.
      const { hook, getOlder } = setupEdge(200)
      hook.handlers.onWheel({ deltaX: 0, deltaY: -120, ctrlKey: false } as WheelEvent)
      expect(getOlder()).toBe(0)
      dispose()
    }))

  it('loads newer on a wheel-down at a sub-pixel distance from the bottom', () =>
    createRoot((dispose) => {
      // 1px above the clamped bottom (distFromBottom 1): the tolerant bottom gate
      // still reads this as bottom-intent.
      const { hook, getNewer } = setupEdge(4499)
      hook.handlers.onWheel({ deltaX: 0, deltaY: 120, ctrlKey: false } as WheelEvent)
      expect(getNewer()).toBe(1)
      dispose()
    }))
})

describe('useChatScroll overscroll-at-top drag', () => {
  function setupHook(scrollTop: number) {
    const div = makeFakeScrollDiv()
    div.setScrollHeight(5000)
    div.setClientHeight(500)
    div.setScrollTop(scrollTop)
    const [messages] = createSignal<AgentChatMessage[]>([])
    let olderLoads = 0
    const hook = useChatScroll(withStaticAdmission({
      virtualizer: makeStubVirtualizer(),
      messages,
      hasOlderMessages: () => true,
      onLoadOlderMessages: () => { olderLoads++ },
    }))
    hook.attachListRef(div.el)
    return {
      hook,
      olderLoads: () => olderLoads,
    }
  }

  const touch = (clientY: number, clientX = 0, count = 1, target: EventTarget | null = null) => ({
    touches: Array.from({ length: count }, () => ({ clientX, clientY })),
    target,
  }) as unknown as TouchEvent
  const pointer = (clientY: number, pointerType = 'touch', clientX = 0, pointerId = 1, buttons = 1) =>
    new PointerEvent('pointermove', {
      clientY,
      pointerType,
      clientX,
      pointerId,
      buttons,
      isPrimary: pointerId === 1,
    })
  const endPointer = (pointerId = 1, type = 'pointerup', buttons = 0) =>
    document.body.dispatchEvent(new PointerEvent(type, { pointerId, buttons, bubbles: true }))

  function edgeHarness(top = 0) {
    let older = false
    const load = vi.fn()
    const h = mountScrollHarness({
      holdTargets: true,
      hookOptions: {
        hasOlderMessages: () => older,
        onLoadOlderMessages: load,
        onLoadNewerMessages: load,
      },
    })
    h.scrollTo(top)
    h.setStagedNewer(true)
    const wait = (command = 'send') => {
      if (command === 'End')
        h.press('End')
      else
        h.hook.forceScrollToBottom()
      expect(h.currentTargetState()).toBe('waiting')
      older = true
    }
    return {
      h,
      events: h.hook.handlers,
      load,
      wait,
    }
  }

  it.each([
    'pointer first',
    'touch first',
    'fresh touch',
    'fresh pointer',
  ])('recognizes a fresh press during an animation with %s', async (order) => {
    const h = mountScrollHarness()
    await h.anchoredAt(2000)
    const events = h.hook.handlers
    if (order === 'pointer first')
      events.onPointerDown(pointer(0))
    if (order === 'touch first')
      events.onTouchStart(touch(0))
    h.hook.scrollToBottom()
    await h.frame()
    const midway = h.div.getScrollTop()
    expect(midway).toBeGreaterThan(2000)
    expect(midway).toBeLessThan(h.maxScrollTop())
    if (order === 'pointer first' || order === 'fresh touch')
      events.onTouchStart(touch(0))
    else
      events.onPointerDown(pointer(0))
    for (let frame = 0; frame < 25; frame++)
      await h.frame()
    expect(h.div.getScrollTop()).toBe(order.startsWith('fresh')
      ? midway
      : h.maxScrollTop())
    events.onTouchEnd(touch(0, 0, 0))
    endPointer()
    h.dispose()
  })

  it('ends the chat touch while another finger remains outside the list', () => {
    const { h, events, wait, load } = edgeHarness()
    const first = {
      clientX: 0,
      clientY: 0,
      target: h.div.el,
      identifier: 1,
    }
    const outside = { ...first, target: document.body, identifier: 2 }
    events.onTouchStart({
      touches: [first, outside],
    } as unknown as TouchEvent)
    events.onTouchEnd({
      touches: [outside],
    } as unknown as TouchEvent)
    wait()
    events.onPointerDown(pointer(0))
    events.onPointerMove(pointer(15))
    expect(load).toHaveBeenCalledOnce()
    endPointer()
    h.dispose()
  })

  for (const command of ['send', 'End']) {
    it.each(['touch', 'paired', 'pen'])(`respects a nested reversal after ${command} with %s`, (device) => {
      const { h, events, load, wait } = edgeHarness()
      const target = innerScrollerTarget(h.div.el, { scrollTop: 40 })
      const point = (y: number) => {
        const event = pointer(y, device === 'pen'
          ? 'pen'
          : 'touch')
        Object.defineProperty(event, 'target', { value: target })
        return event
      }
      const move = (y: number) => {
        if (device !== 'touch')
          events.onPointerMove(point(y))
        if (device !== 'pen')
          events.onTouchMove(touch(y, 0, 1, target))
      }
      try {
        if (device !== 'touch')
          events.onPointerDown(point(100))
        if (device !== 'pen')
          events.onTouchStart(touch(100, 0, 1, target))
        wait(command)
        move(140)
        target.parentElement!.scrollTop = 0
        move(125)
        move(125)
        expect(h.currentTargetState()).toBe('waiting')
        expect(load).not.toHaveBeenCalled()
        move(145)
        expect(h.currentTargetState()).toBeUndefined()
        expect(load).toHaveBeenCalledOnce()
      }
      finally {
        events.onTouchEnd(touch(0, 0, 0))
        endPointer()
        h.div.el.remove()
        h.dispose()
      }
    })

    it.each(['touch', 'pen'])(`keeps a consumed %s pointer drag inactive after ${command}`, (device) => {
      const { h, events, load, wait } = edgeHarness()
      wait()
      events.onPointerDown(pointer(0, device))
      events.onPointerMove(pointer(20, device))
      expect(load).toHaveBeenCalledOnce()
      expect(h.currentTargetState()).toBeUndefined()
      wait(command)
      events.onPointerMove(pointer(40, device))
      expect(h.currentTargetState()).toBe('waiting')
      expect(load).toHaveBeenCalledOnce()
      endPointer()
      h.reachTarget()
      expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      h.dispose()
    })

    it.each([false, true])(`keeps a sideways drag after ${command} with delayed touch start and repeated command %s`, (repeat) => {
      const { h, events, load, wait } = edgeHarness(100)
      try {
        events.onPointerDown(pointer(0))
        events.onPointerMove(pointer(50))
        h.div.setScrollTop(0)
        wait(command)
        events.onTouchStart(touch(0))
        if (repeat)
          wait(command)
        events.onTouchMove(touch(50, 1))
        events.onTouchMove(touch(58, 1))
        expect(h.currentTargetState()).toBe('waiting')
        expect(load).not.toHaveBeenCalled()
        h.reachTarget()
        expect(h.div.getScrollTop()).toBe(h.maxScrollTop())
      }
      finally {
        events.onTouchEnd(touch(0, 0, 0))
        endPointer()
        h.dispose()
      }
    })

    it.each([
      'pointer first',
      'touch first',
      'pointer cancellation',
      'missed touchend',
      'late touch',
      'consumed pointer',
    ])(`keeps both drag thresholds after ${command} with %s`, (order) => {
      const consumed = order === 'consumed pointer'
      const { h, events, load, wait } = edgeHarness(consumed ? 0 : 100)
      try {
        if (order === 'missed touchend') {
          events.onPointerDown(pointer(100))
          events.onTouchStart(touch(100))
          endPointer()
        }
        if (consumed)
          wait()
        if (order === 'touch first')
          events.onTouchStart(touch(0))
        events.onPointerDown(pointer(0))
        const delayedStart = order === 'late touch' || consumed
        if (!delayedStart && order !== 'touch first')
          events.onTouchStart(touch(0))
        events.onPointerMove(pointer(50))
        if (order === 'pointer cancellation')
          endPointer(1, 'pointercancel')
        expect(load).toHaveBeenCalledTimes(consumed ? 1 : 0)
        load.mockClear()
        h.div.setScrollTop(0)
        wait(command)
        if (delayedStart)
          events.onTouchStart(touch(0))
        events.onTouchMove(touch(50, 1))
        expect.soft(h.currentTargetState()).toBe('waiting')
        expect.soft(load).not.toHaveBeenCalled()
        events.onTouchMove(touch(58, 1))
        expect.soft(h.currentTargetState()).toBe('waiting')
        expect(load).not.toHaveBeenCalled()
        events.onTouchMove(touch(59, 1))
        expect(h.currentTargetState()).toBeUndefined()
        expect(load).not.toHaveBeenCalled()
        events.onTouchMove(touch(61, 1))
        expect(load).not.toHaveBeenCalled()
        events.onTouchMove(touch(62, 1))
        expect(load).toHaveBeenCalledTimes(consumed ? 0 : 1)
      }
      finally {
        events.onTouchEnd(touch(0, 0, 0))
        endPointer()
        h.dispose()
      }
    })

    it.each(['touch', 'pen'])(`restarts a held %s drag after ${command}`, (device) => {
      const { h, events, load, wait } = edgeHarness(100)
      const move = (y: number, x = 1) => device === 'touch'
        ? events.onTouchMove(touch(y, x))
        : events.onPointerMove(pointer(y, device, x))
      if (device === 'touch')
        events.onTouchStart(touch(0))
      else
        events.onPointerDown(pointer(0, device))
      move(50, 0)
      h.div.setScrollTop(0)
      wait(command)
      move(50)
      expect(h.currentTargetState()).toBe('waiting')
      expect(load).not.toHaveBeenCalled()
      move(device === 'pen'
        ? 61
        : 59)
      expect(h.currentTargetState()).toBe(device === 'pen'
        ? 'waiting'
        : undefined)
      expect(load).not.toHaveBeenCalled()
      move(62)
      expect(h.currentTargetState()).toBeUndefined()
      expect(load).toHaveBeenCalledOnce()
      if (device === 'touch')
        events.onTouchEnd(touch(0, 0, 0))
      else
        endPointer()
      h.dispose()
    })
  }

  it.each([
    'pointerup',
    'pointercancel',
    'lostpointercapture',
    'blur',
  ])('discards the pen origin after %s outside the list', (end) => {
    const { h, events, load, wait } = edgeHarness()
    events.onPointerDown(pointer(0, 'pen'))
    if (end === 'blur')
      window.dispatchEvent(new Event('blur'))
    else
      endPointer(1, end)
    wait()
    events.onPointerMove(pointer(20, 'pen', 0, 1, 0))
    events.onPointerMove(pointer(20, 'pen'))
    expect(load).not.toHaveBeenCalled()
    h.reachTarget()
    expect(h.div.getScrollTop()).toBe(4500)
    h.dispose()
  })

  it.each([
    ['pen', 'mouse'],
    ['pen', 'touch'],
    ['touch', 'pen'],
  ])('keeps a %s drag active across a primary %s press', (first, second) => {
    const { h, events, load, wait } = edgeHarness()
    const other = (clientY: number) => new PointerEvent('pointermove', {
      pointerType: second,
      pointerId: 2,
      isPrimary: true,
      buttons: 1,
      clientY,
    })
    try {
      events.onPointerDown(pointer(0, first))
      events.onPointerDown(other(0))
      wait()
      events.onPointerMove(pointer(12, first))
      expect(load).toHaveBeenCalledOnce()
      endPointer()
      events.onPointerMove(other(12))
      expect(load).toHaveBeenCalledTimes(second === 'mouse'
        ? 1
        : 2)
    }
    finally {
      endPointer(2)
      h.dispose()
    }
  })

  it('keeps only the initiating pen through unrelated input and capture loss with contact', () => {
    const { h, events, load, wait } = edgeHarness()
    events.onPointerDown(pointer(0, 'pen'))
    wait()
    events.onPointerMove(pointer(20, 'pen', 0, 2))
    endPointer(2)
    endPointer(1, 'lostpointercapture', 1)
    expect(load).not.toHaveBeenCalled()
    events.onPointerMove(pointer(12, 'pen'))
    expect(load).toHaveBeenCalledOnce()
    endPointer()
    h.dispose()
  })

  it.each([
    'pointer',
    'touch',
    'pointer first',
    'touch first',
    'late touch',
    'pointercancel',
  ])('loads once for one finger with %s', (order) => {
    const { h, events, load, wait } = edgeHarness()
    wait()
    if (order !== 'touch')
      events.onPointerDown(pointer(0))
    if (order === 'late touch')
      events.onPointerMove(pointer(20))
    if (order !== 'pointer')
      events.onTouchStart(touch(0))
    if (order === 'pointercancel')
      endPointer(1, 'pointercancel')
    if (order === 'touch first')
      events.onTouchMove(touch(20))
    if (order !== 'touch' && order !== 'pointercancel')
      events.onPointerMove(pointer(20))
    if (order !== 'pointer')
      events.onTouchMove(touch(20))
    expect(load).toHaveBeenCalledOnce()
    if (order !== 'pointer')
      events.onTouchEnd(touch(0, 0, 0))
    endPointer()
    h.dispose()
  })

  it('keeps touch in control when the paired pointer starts second', () => {
    const { h, events, load, wait } = edgeHarness()
    wait()
    events.onTouchStart(touch(0))
    events.onPointerDown(pointer(0))
    events.onPointerMove(pointer(20))
    expect(h.currentTargetState()).toBe('waiting')
    expect(load).not.toHaveBeenCalled()
    events.onTouchMove(touch(20))
    expect(h.currentTargetState()).toBeUndefined()
    expect(load).toHaveBeenCalledOnce()
    events.onTouchEnd(touch(0, 0, 0))
    endPointer()
    h.dispose()
  })

  it.each([true, false])('excludes a pinch with paired touch events %s', (paired) => {
    const { h, events, load, wait } = edgeHarness()
    wait()
    events.onPointerDown(pointer(0))
    if (paired)
      events.onTouchStart(touch(0))
    events.onPointerDown(pointer(0, 'touch', 0, 2))
    if (paired) {
      events.onTouchStart(touch(0, 0, 2))
      events.onTouchMove(touch(20, 0, 2))
    }
    events.onPointerMove(pointer(20, 'touch', 0, 2))
    events.onPointerMove(pointer(20))
    endPointer(2)
    if (paired) {
      events.onTouchEnd(touch(20))
      events.onTouchMove(touch(20))
      events.onTouchEnd(touch(0, 0, 0))
    }
    events.onPointerMove(pointer(20))
    endPointer()
    expect(h.currentTargetState()).toBe('waiting')
    expect(load).not.toHaveBeenCalled()
    events.onPointerDown(pointer(0))
    events.onPointerMove(pointer(20))
    expect(load).toHaveBeenCalledOnce()
    endPointer()
    h.dispose()
  })

  for (const sign of [-1, 1]) {
    it.each([true, false])(`routes a touch in direction ${sign} with inner room %s`, (room) => {
      const { h, events, load, wait } = edgeHarness(sign === -1
        ? 0
        : 4500)
      h.setHoldsTail(false)
      wait()
      // Keep the command pending, but make the corresponding edge loadable.
      // Staged rows alone prevent a newer page request even at the bottom.
      if (sign === 1) {
        h.setHasNewer(true)
        h.setStagedNewer(false)
      }
      const target = innerScrollerTarget(h.div.el, {
        scrollTop: room
          ? 200
          : (sign === -1
              ? 0
              : 700),
      })
      try {
        events.onTouchStart(touch(0, 0, 1, target))
        for (const distance of [9, 20]) {
          events.onTouchMove(touch(-sign * distance, 0, 1, target))
          expect(h.currentTargetState()).toBe(room ? 'waiting' : undefined)
          expect(load).toHaveBeenCalledTimes(!room && distance === 20
            ? 1
            : 0)
        }
      }
      finally {
        events.onTouchEnd(touch(0, 0, 0))
        h.div.el.remove()
        h.dispose()
      }
    })
  }

  it('loads older history on a downward touch drag past the threshold while at the top', () => {
    createRoot((dispose) => {
      const { hook, olderLoads } = setupHook(0)
      hook.handlers.onTouchStart(touch(100))
      hook.handlers.onTouchMove(touch(120)) // +20px > 12px threshold
      expect(olderLoads()).toBe(1)
      dispose()
    })
  })

  it('ignores a sub-threshold drag and a drag when not scrolled to the top', () => {
    createRoot((dispose) => {
      const sub = setupHook(0)
      sub.hook.handlers.onTouchStart(touch(100))
      sub.hook.handlers.onTouchMove(touch(108)) // +8px < threshold
      expect(sub.olderLoads()).toBe(0)

      const notTop = setupHook(300) // scrollTop != 0 -> not at the top
      notTop.hook.handlers.onTouchStart(touch(100))
      notTop.hook.handlers.onTouchMove(touch(140))
      expect(notTop.olderLoads()).toBe(0)
      dispose()
    })
  })

  it('handles non-mouse pointer drags but ignores mouse pointers', () => {
    createRoot((dispose) => {
      const { hook, olderLoads } = setupHook(0)
      // Mouse pointer is ignored (it scrolls via the wheel).
      hook.handlers.onPointerDown(pointer(100, 'mouse'))
      hook.handlers.onPointerMove(pointer(140, 'mouse'))
      expect(olderLoads()).toBe(0)
      // A touch pointer drag past the threshold loads older.
      hook.handlers.onPointerDown(pointer(100))
      hook.handlers.onPointerMove(pointer(140))
      expect(olderLoads()).toBe(1)
      dispose()
    })
  })
})
