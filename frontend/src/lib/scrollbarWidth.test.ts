import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SIDEBAR_SCROLLBAR_WIDTH_VAR } from '~/styles/tokens'
import {
  attachScrollbarWidthObserver,
  measureVerticalScrollbarWidth,
  observeScrollbarWidth,
} from './scrollbarWidth'

class MockResizeObserver {
  static instances: MockResizeObserver[] = []
  readonly observed = new Set<Element>()
  disconnected = false
  readonly callback: ResizeObserverCallback

  constructor(callback: ResizeObserverCallback) {
    this.callback = callback
    MockResizeObserver.instances.push(this)
  }

  observe(target: Element): void {
    this.observed.add(target)
  }

  unobserve(target: Element): void {
    this.observed.delete(target)
  }

  disconnect(): void {
    this.disconnected = true
    this.observed.clear()
  }

  trigger(target: Element): void {
    if (this.disconnected || !this.observed.has(target))
      return
    this.callback(
      [
        { target } as ResizeObserverEntry,
      ],
      this as unknown as ResizeObserver,
    )
  }
}

function setBoxMetrics(el: HTMLElement, offsetWidth: number, clientWidth: number): void {
  Object.defineProperty(el, 'offsetWidth', { configurable: true, value: offsetWidth })
  Object.defineProperty(el, 'clientWidth', { configurable: true, value: clientWidth })
}

describe('scrollbarWidth', () => {
  const originalResizeObserver = globalThis.ResizeObserver
  const originalRaf = globalThis.requestAnimationFrame
  const originalCaf = globalThis.cancelAnimationFrame

  beforeEach(() => {
    MockResizeObserver.instances = []
    globalThis.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver
    globalThis.requestAnimationFrame = ((cb: FrameRequestCallback) => {
      cb(0)
      return 1
    }) as typeof requestAnimationFrame
    globalThis.cancelAnimationFrame = (() => {}) as typeof cancelAnimationFrame
  })

  afterEach(() => {
    globalThis.ResizeObserver = originalResizeObserver
    globalThis.requestAnimationFrame = originalRaf
    globalThis.cancelAnimationFrame = originalCaf
    vi.restoreAllMocks()
  })

  it('measures vertical scrollbar width excluding horizontal borders and clamps negatives to 0', () => {
    const el = document.createElement('div')
    document.body.appendChild(el)
    try {
      setBoxMetrics(el, 240, 240)
      expect(measureVerticalScrollbarWidth(el)).toBe(0)

      setBoxMetrics(el, 240, 232)
      expect(measureVerticalScrollbarWidth(el)).toBe(8)

      el.style.borderLeftWidth = '1px'
      el.style.borderRightWidth = '2px'
      setBoxMetrics(el, 240, 229)
      expect(measureVerticalScrollbarWidth(el)).toBe(8)

      // Negative diff (e.g. border larger than mock offsetWidth) clamps to 0.
      setBoxMetrics(el, 2, 10)
      expect(measureVerticalScrollbarWidth(el)).toBe(0)
    }
    finally {
      el.remove()
    }
  })

  it('publishes --sidebar-scrollbar-width on mount, updates on ResizeObserver, and cleans up on dispose', () => {
    const el = document.createElement('div')
    document.body.appendChild(el)
    setBoxMetrics(el, 240, 240)

    const dispose = observeScrollbarWidth(el)
    try {
      expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('0px')
      expect(MockResizeObserver.instances).toHaveLength(1)
      const observer = MockResizeObserver.instances[0]!
      expect(observer.observed.has(el)).toBe(true)

      const setPropertySpy = vi.spyOn(el.style, 'setProperty')

      setBoxMetrics(el, 240, 232)
      observer.trigger(el)
      expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('8px')
      expect(setPropertySpy).toHaveBeenCalledTimes(1)

      // Repeated callbacks with an unchanged width skip redundant style writes.
      observer.trigger(el)
      expect(setPropertySpy).toHaveBeenCalledTimes(1)

      setBoxMetrics(el, 240, 240)
      observer.trigger(el)
      expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('0px')
      expect(setPropertySpy).toHaveBeenCalledTimes(2)
    }
    finally {
      dispose()
      el.remove()
    }

    expect(MockResizeObserver.instances[0]!.disconnected).toBe(true)
    expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('')
  })

  it('attaches and swaps observers reactively via attachScrollbarWidthObserver', () => {
    const first = document.createElement('div')
    const second = document.createElement('div')
    setBoxMetrics(first, 240, 232)
    setBoxMetrics(second, 240, 240)
    document.body.append(first, second)

    try {
      let setEl!: (next: HTMLElement | undefined) => void
      const disposeRoot = createRoot((dispose) => {
        const [el, setter] = createSignal<HTMLElement | undefined>(undefined)
        setEl = setter
        attachScrollbarWidthObserver(el)
        return dispose
      })

      expect(first.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('')
      setEl(first)
      expect(first.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('8px')

      setEl(undefined)
      expect(first.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('')

      setEl(second)
      expect(second.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('0px')

      disposeRoot()
      expect(second.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('')
    }
    finally {
      first.remove()
      second.remove()
    }
  })

  it('still sets the initial value when ResizeObserver is unavailable', () => {
    globalThis.ResizeObserver = undefined as unknown as typeof ResizeObserver
    const el = document.createElement('div')
    setBoxMetrics(el, 240, 232)
    document.body.appendChild(el)

    const dispose = observeScrollbarWidth(el)
    try {
      expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('8px')
    }
    finally {
      dispose()
      el.remove()
    }
    expect(el.style.getPropertyValue(SIDEBAR_SCROLLBAR_WIDTH_VAR)).toBe('')
  })
})
