import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { claimPresenceWhenReady, mountPresenceHeartbeat } from './heartbeat'

describe('mountPresenceHeartbeat', () => {
  beforeEach(() => {
    // Fake performance so monotonicNow (throttle clock) advances with
    // vi.advanceTimersByTime — wall Date.now is irrelevant here.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  it('does NOT fire on module mount — pingNow is the stream-mount entry point', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      clientId: () => 'tab-1',
      sender,
    })
    expect(sender).not.toHaveBeenCalled()
    hb.stop()
  })

  it('fires an immediate heartbeat on pingNow with clientId', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    expect(sender).toHaveBeenCalledTimes(1)
    expect(sender).toHaveBeenCalledWith('tab-1')
    hb.stop()
  })

  it('does not fire when disabled on pingNow or input', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => false,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    document.dispatchEvent(new KeyboardEvent('keydown'))
    window.dispatchEvent(new Event('focus'))
    expect(sender).not.toHaveBeenCalled()
    hb.stop()
  })

  it('skips redundant input, focus, and visibility claims while already active leader', () => {
    const sender = vi.fn()
    let leader = true
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      isActiveLeader: () => leader,
      clientId: () => 'tab-1',
      sender,
    })
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new KeyboardEvent('keydown'))
    document.dispatchEvent(new Event('visibilitychange'))
    window.dispatchEvent(new Event('focus'))
    expect(sender).not.toHaveBeenCalled()

    // Once another client takes leadership, window focus reclaims immediately.
    leader = false
    window.dispatchEvent(new Event('focus'))
    expect(sender).toHaveBeenCalledTimes(1)
    expect(sender).toHaveBeenCalledWith('tab-1')
    hb.stop()
  })

  it('reclaims on input after losing leadership without waiting for the 5s throttle', () => {
    const sender = vi.fn()
    let leader = false
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      isActiveLeader: () => leader,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    expect(sender).toHaveBeenCalledTimes(1)
    sender.mockClear()

    // Immediate burst within 1s reclaim guard is coalesced.
    document.dispatchEvent(new KeyboardEvent('keydown'))
    expect(sender).not.toHaveBeenCalled()

    // Past the 1s reclaim guard (well before 5s), input reclaims leadership.
    vi.advanceTimersByTime(1_001)
    document.dispatchEvent(new KeyboardEvent('keydown'))
    expect(sender).toHaveBeenCalledTimes(1)

    // Becoming leader silences subsequent input.
    leader = true
    vi.advanceTimersByTime(10_000)
    document.dispatchEvent(new KeyboardEvent('keydown'))
    expect(sender).toHaveBeenCalledTimes(1)
    hb.stop()
  })

  it('throttles input events by 5s when isActiveLeader is omitted', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    sender.mockClear()

    document.dispatchEvent(new KeyboardEvent('keydown'))
    expect(sender).not.toHaveBeenCalled()

    vi.advanceTimersByTime(5_001)
    document.dispatchEvent(new KeyboardEvent('keydown'))
    expect(sender).toHaveBeenCalledTimes(1)
    hb.stop()
  })

  it('fires immediately on visibility change to visible when not active leader', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      isActiveLeader: () => false,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    sender.mockClear()
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    expect(sender).toHaveBeenCalledTimes(1)
    hb.stop()
  })

  it('does not fire on a long idle window — the hub holds presence for the WS lifetime', () => {
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      clientId: () => 'tab-1',
      sender,
    })
    hb.pingNow()
    sender.mockClear()
    vi.advanceTimersByTime(5 * 60_000)
    expect(sender).not.toHaveBeenCalled()
    hb.stop()
  })

  it('returned stop unbinds listeners including window focus', () => {
    const sender = vi.fn()
    const hb = mountPresenceHeartbeat({
      enabled: () => true,
      isActiveLeader: () => false,
      clientId: () => 'tab-1',
      sender,
    })
    hb.stop()
    document.dispatchEvent(new KeyboardEvent('keydown'))
    window.dispatchEvent(new Event('focus'))
    vi.advanceTimersByTime(60_000)
    expect(sender).not.toHaveBeenCalled()
  })
})

describe('claimPresenceWhenReady', () => {
  function claims(initial: { bootstrapped: boolean, visible?: boolean, focused?: boolean }) {
    let count = 0
    let setBootstrapped!: (value: boolean) => void
    const visible = initial.visible ?? true
    const focused = initial.focused ?? true
    const dispose = createRoot((disposeRoot) => {
      const [bootstrapped, writeBootstrapped] = createSignal(initial.bootstrapped)
      setBootstrapped = writeBootstrapped
      claimPresenceWhenReady({
        bootstrapped,
        pingNow: () => {
          count++
        },
        isVisible: () => visible,
        isFocused: () => focused,
      })
      return disposeRoot
    })
    return {
      count: () => count,
      setBootstrapped: (value: boolean) => setBootstrapped(value),
      dispose,
    }
  }

  it('sends nothing before the stream bootstraps', () => {
    const claim = claims({ bootstrapped: false })
    expect(claim.count()).toBe(0)
    claim.dispose()
  })

  it('claims presence when a visible, focused stream bootstraps', () => {
    const claim = claims({ bootstrapped: false, visible: true, focused: true })
    claim.setBootstrapped(true)
    expect(claim.count()).toBe(1)
    claim.dispose()
  })

  it('does not steal presence on bootstrap when the tab is hidden', () => {
    const claim = claims({ bootstrapped: false, visible: false, focused: true })
    claim.setBootstrapped(true)
    expect(claim.count()).toBe(0)
    claim.dispose()
  })

  it('does not steal presence on bootstrap when the window is unfocused', () => {
    const claim = claims({ bootstrapped: false, visible: true, focused: false })
    claim.setBootstrapped(true)
    expect(claim.count()).toBe(0)
    claim.dispose()
  })

  it('claims again on each new bootstrap of a visible, focused stream', () => {
    const claim = claims({ bootstrapped: true, visible: true, focused: true })
    claim.setBootstrapped(false)
    claim.setBootstrapped(true)
    expect(claim.count()).toBe(2)
    claim.dispose()
  })
})
