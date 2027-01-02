import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createEffect, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { stubRect } from '~/test-support/clipStub'
import { createMockVisualViewport } from '~/test-support/visualViewportStub'
import * as gesture from './contextMenuGesture'
import { createAnchoredTooltip, dismissActiveTooltip, focusWithoutTooltip, HIDE_DELAY_MS, SHOW_DELAY_MS, Tooltip } from './Tooltip'

describe('tooltip', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    HTMLElement.prototype.showPopover = vi.fn()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('opens only the inner tooltip and restores the outer one when the pointer returns', () => {
    const outer = vi.fn(() => 'Notification')
    render(() => (
      <Tooltip contentFactory={outer}>
        <div data-testid="row">
          <Tooltip text="Timestamp"><span>1m</span></Tooltip>
        </div>
      </Tooltip>
    ))
    const row = screen.getByTestId('row')
    const time = screen.getByText('1m')
    fireEvent.mouseEnter(row)
    vi.advanceTimersByTime(SHOW_DELAY_MS - 1)
    fireEvent.mouseEnter(time)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(outer).not.toHaveBeenCalled()
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Timestamp')
    fireEvent.mouseLeave(time, { relatedTarget: row })
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Notification')
  })

  it('keeps the enclosing tooltip when a nested label fits or has no content', () => {
    render(() => (
      <Tooltip text="Enclosing">
        <div data-testid="row">
          <Tooltip showWhen="clipped" text="Label"><span>Fits</span></Tooltip>
          <Tooltip text=""><span>Empty</span></Tooltip>
        </div>
      </Tooltip>
    ))
    const row = screen.getByTestId('row')
    fireEvent.mouseEnter(row)
    fireEvent.mouseEnter(screen.getByText('Fits'))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const outer = screen.getByRole('tooltip', { hidden: true })
    expect(outer).toHaveTextContent('Enclosing')
    const empty = screen.getByText('Empty')
    fireEvent.mouseLeave(screen.getByText('Fits'), { relatedTarget: empty })
    fireEvent.mouseEnter(empty)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBe(outer)
  })

  it('releases the trigger when a visible tooltip loses its text', () => {
    const [text, setText] = createSignal('Original')
    render(() => <Tooltip text={text()}><span>Target</span></Tooltip>)
    const target = screen.getByText('Target')
    fireEvent.mouseEnter(target)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(target).toHaveAttribute('aria-describedby')
    setText('')
    expect(target).not.toHaveAttribute('aria-describedby')
    setText('Updated')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    fireEvent.mouseEnter(target)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Updated')
  })

  it('gives a focused child priority over its enclosing tooltip', () => {
    render(() => (
      <Tooltip text="Row">
        <div><Tooltip text="Child"><button type="button">Open</button></Tooltip></div>
      </Tooltip>
    ))
    screen.getByRole('button').focus()
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Child')
  })

  it('applies aria-describedby while visible', () => {
    render(() => (
      <Tooltip text="Tooltip text">
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Trigger' })
    expect(button).not.toHaveAttribute('aria-describedby')

    fireEvent.mouseEnter(button)
    vi.advanceTimersByTime(700)

    const tooltip = screen.getByRole('tooltip', { hidden: true })
    expect(button).toHaveAttribute('aria-describedby', tooltip.id)

    fireEvent.mouseLeave(button)
    vi.advanceTimersByTime(100)
    expect(button).not.toHaveAttribute('aria-describedby')
  })

  it('builds rich content only after the tooltip opens', () => {
    const contentFactory = vi.fn(() => <strong>Rich details</strong>)
    render(() => (
      <Tooltip text="Tooltip text" contentFactory={contentFactory}>
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    expect(contentFactory).not.toHaveBeenCalled()
    fireEvent.mouseEnter(screen.getByRole('button', { name: 'Trigger' }))
    vi.advanceTimersByTime(700)

    expect(contentFactory).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Rich details')
  })

  it('re-clamps a flipped tooltip when its content resizes asynchronously', () => {
    let resizeCallback: ResizeObserverCallback | undefined
    const disconnectSpy = vi.fn()
    class FakeResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        resizeCallback = cb
      }

      observe = vi.fn()
      unobserve = vi.fn()
      disconnect = disconnectSpy
    }
    vi.stubGlobal('ResizeObserver', FakeResizeObserver)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    render(() => (
      <Tooltip contentFactory={() => <div>Async body</div>}>
        <button type="button">Top trigger</button>
      </Tooltip>
    ))
    const button = screen.getByRole('button', { name: 'Top trigger' })
    stubRect(button, {
      left: 100,
      top: 8,
      right: 180,
      bottom: 32,
      width: 80,
      height: 24,
    })

    fireEvent.mouseEnter(button)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const popover = screen.getByRole('tooltip', { hidden: true })
    stubRect(popover, {
      left: 90,
      top: 0,
      right: 190,
      bottom: 20,
      width: 100,
      height: 20,
    })
    vi.advanceTimersByTime(32)
    // Flipped below trigger: bottom (32) + 6 + height (20) = 58.
    expect(popover.style.top).toBe('58px')

    // Async Markdown finishes and grows the tooltip to 72px tall: re-clamps to 32 + 6 + 72 = 110.
    stubRect(popover, {
      left: 90,
      top: 0,
      right: 190,
      bottom: 72,
      width: 100,
      height: 72,
    })
    resizeCallback?.([], {} as ResizeObserver)
    expect(popover.style.top).toBe('110px')

    // Dismissing disconnects the ResizeObserver cleanly.
    fireEvent.mouseLeave(button)
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(disconnectSpy).toHaveBeenCalledTimes(1)
  })

  it('dismisses immediately on click so it does not linger over a triggered menu', () => {
    render(() => (
      <Tooltip text="Tooltip text">
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Trigger' })

    fireEvent.mouseEnter(button)
    vi.advanceTimersByTime(700)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    fireEvent.click(button)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(button).not.toHaveAttribute('aria-describedby')
  })

  it('repositions a visible tooltip live when visualViewport shifts', () => {
    const vv = createMockVisualViewport(262, 452)
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 262)
    vi.stubGlobal('visualViewport', vv)
    onTestFinished(() => {
      vi.unstubAllGlobals()
    })

    render(() => (
      <Tooltip text="Live viewport tip">
        <button type="button">Trigger</button>
      </Tooltip>
    ))
    const button = screen.getByRole('button', { name: 'Trigger' })
    stubRect(button, {
      left: 100,
      top: 560,
      right: 140,
      bottom: 584,
      width: 40,
      height: 24,
    })

    fireEvent.mouseEnter(button)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const popover = screen.getByRole('tooltip', { hidden: true })
    stubRect(popover, {
      left: 70,
      top: 532,
      right: 170,
      bottom: 554,
      width: 100,
      height: 22,
    })
    vi.advanceTimersByTime(32)
    expect(popover.style.top).toBe('554px')

    // Keyboard shifts trigger near the top of the visual viewport: flips below to 484 + 6 + 22 = 512.
    stubRect(button, {
      left: 100,
      top: 460,
      right: 140,
      bottom: 484,
      width: 40,
      height: 24,
    })
    vv.dispatch('resize')
    vi.advanceTimersByTime(32)
    expect(popover.style.top).toBe('512px')

    fireEvent.click(button)
    expect(vv.listenerCount('resize')).toBe(0)
  })

  describe('with placement="right"', () => {
    const TIP = { width: 100, height: 40 }

    /** Opens the tooltip of a trigger at `trigger` in a window of 1000 x 800 px, and gives the popover after its clamp. */
    function openBeside(trigger: { left: number, top: number, width: number, height: number }, windowWidth = 1000): HTMLElement {
      vi.stubGlobal('innerWidth', windowWidth)
      vi.stubGlobal('innerHeight', 800)
      vi.stubGlobal('visualViewport', undefined)
      onTestFinished(() => {
        vi.unstubAllGlobals()
      })
      render(() => (
        <Tooltip text="Reason" placement="right">
          <button type="button">Trigger</button>
        </Tooltip>
      ))
      const button = screen.getByRole('button', { name: 'Trigger' })
      stubRect(button, {
        ...trigger,
        right: trigger.left + trigger.width,
        bottom: trigger.top + trigger.height,
      })
      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      const popover = screen.getByRole('tooltip', { hidden: true })
      stubRect(popover, TIP)
      vi.advanceTimersByTime(32)
      return popover
    }

    it('opens beside the trigger, at the same height', () => {
      const popover = openBeside({ left: 300, top: 400, width: 200, height: 24 })

      expect(popover.style.left).toBe('512px')
      expect(popover.style.top).toBe('412px')
      expect(popover.style.transform).toBe('translate(0, -50%)')
    })

    it('opens on the left side when the right side has no room', () => {
      const popover = openBeside({ left: 700, top: 400, width: 200, height: 24 })

      // 700 - 12 - 100 = 588.
      expect(popover.style.left).toBe('588px')
      expect(popover.style.top).toBe('412px')
      expect(popover.style.transform).toBe('translate(0, -50%)')
    })

    it('opens above the trigger when neither side has room', () => {
      const popover = openBeside({ left: 20, top: 400, width: 200, height: 24 }, 240)

      expect(popover.style.left).toBe('120px')
      expect(popover.style.top).toBe('394px')
      expect(popover.style.transform).toBe('translate(-50%, -100%)')
    })

    it.each([
      ['top', 0, 24],
      ['bottom', 780, 776],
    ])('stays inside the window at its %s edge', (_edge, top, expectedCenter) => {
      const popover = openBeside({ left: 300, top, width: 200, height: 20 })

      expect(popover.style.left).toBe('512px')
      expect(popover.style.top).toBe(`${expectedCenter}px`)
    })
  })

  it('uses tooltip text as aria-label when ariaLabel is true', () => {
    render(() => (
      <Tooltip text="Zoom In" ariaLabel>
        <button type="button">
          +
        </button>
      </Tooltip>
    ))

    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'Zoom In')
  })

  it('uses the explicit ariaLabel when provided', () => {
    render(() => (
      <Tooltip text="Tooltip text" ariaLabel="Explicit label">
        <button type="button">
          +
        </button>
      </Tooltip>
    ))

    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'Explicit label')
  })

  it('leaves a name that its target drops during the first render', () => {
    const [name, setName] = createSignal<string | undefined>('Review: Token store')
    render(() => {
      // A measurement of the first render can change what the button says.
      createEffect(() => setName(undefined))
      return <Tooltip text="Allow only this request"><button aria-label={name()}>Allow</button></Tooltip>
    })
    expect(screen.getByRole('button', { name: 'Allow' })).not.toHaveAttribute('aria-label')
  })

  it('gives its target the own name back, also a new one', () => {
    const [name, setName] = createSignal('First')
    const [label, setLabel] = createSignal<string>()
    render(() => <Tooltip text="Text" {...(label() !== undefined && { ariaLabel: label()! })}><button aria-label={name()}>x</button></Tooltip>)
    setLabel('From the tooltip')
    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'From the tooltip')
    setLabel(undefined)
    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'First')
    setName('Second')
    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'Second')
    setLabel('Again')
    setLabel(undefined)
    expect(screen.getByRole('button')).toHaveAttribute('aria-label', 'Second')
  })

  it('leaves visible text targets without an aria-label by default', () => {
    render(() => (
      <Tooltip text="Helpful details">
        <button type="button">Visible label</button>
      </Tooltip>
    ))

    expect(screen.getByRole('button', { name: 'Visible label' })).not.toHaveAttribute('aria-label')
  })

  describe('showWhen=clipped', () => {
    const stubRect = (el: Element, rect: Partial<DOMRect>) => {
      const full: DOMRect = {
        x: 0,
        y: 0,
        top: 0,
        left: 0,
        right: 0,
        bottom: 0,
        width: 0,
        height: 0,
        toJSON: () => '',
        ...rect,
      } as DOMRect
      Object.defineProperty(el, 'getBoundingClientRect', {
        value: () => full,
        configurable: true,
      })
    }

    it('suppresses the tooltip when the target fits without clipping', () => {
      render(() => (
        <Tooltip text="Tooltip text" showWhen="clipped">
          <button type="button">Trigger</button>
        </Tooltip>
      ))

      const button = screen.getByRole('button', { name: 'Trigger' })
      // Inside viewport, no overflow ancestors, scrollWidth==clientWidth==0.
      stubRect(button, {
        left: 10,
        top: 10,
        right: 60,
        bottom: 30,
        width: 50,
        height: 20,
      })

      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(700)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
      expect(button).not.toHaveAttribute('aria-describedby')
    })

    it('shows the tooltip when the target truncates its own text', () => {
      render(() => (
        <Tooltip text="Tooltip text" showWhen="clipped">
          {/* jsdom doesn't expand the `overflow` shorthand, so set the longhand. */}
          <button type="button" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
            A very long label that gets cut off
          </button>
        </Tooltip>
      ))

      const button = screen.getByRole('button')
      stubRect(button, {
        left: 10,
        top: 10,
        right: 60,
        bottom: 30,
        width: 50,
        height: 20,
      })
      Object.defineProperty(button, 'scrollWidth', { value: 200, configurable: true })
      Object.defineProperty(button, 'clientWidth', { value: 50, configurable: true })

      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    it('shows the tooltip when a nested overflow-hidden descendant truncates while the wrapper fits', () => {
      render(() => (
        <Tooltip text="Full nested label" showWhen="clipped">
          <span data-testid="wrapper" style={{ 'overflow-x': 'visible', 'overflow-y': 'visible' }}>
            <span data-testid="middle" style={{ 'overflow-x': 'visible', 'overflow-y': 'visible' }}>
              <span data-testid="deep" style={{ 'overflow-x': 'hidden', 'overflow-y': 'visible' }}>
                A very long nested label
              </span>
            </span>
          </span>
        </Tooltip>
      ))

      const wrapper = screen.getByTestId('wrapper')
      const deep = screen.getByTestId('deep')
      stubRect(wrapper, {
        left: 10,
        top: 10,
        right: 100,
        bottom: 30,
        width: 90,
        height: 20,
      })
      Object.defineProperty(deep, 'scrollWidth', { value: 240, configurable: true })
      Object.defineProperty(deep, 'clientWidth', { value: 80, configurable: true })

      fireEvent.mouseEnter(wrapper)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    it('shows the tooltip when a direct overflow-hidden child truncates while the wrapper fits', () => {
      render(() => (
        <Tooltip text="Full label +5" showWhen="clipped">
          <span data-testid="wrapper" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
            <span data-testid="inner" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
              A very long label
            </span>
          </span>
        </Tooltip>
      ))

      const wrapper = screen.getByTestId('wrapper')
      const inner = screen.getByTestId('inner')
      stubRect(wrapper, {
        left: 10,
        top: 10,
        right: 90,
        bottom: 30,
        width: 80,
        height: 20,
      })
      Object.defineProperty(wrapper, 'scrollWidth', { value: 80, configurable: true })
      Object.defineProperty(wrapper, 'clientWidth', { value: 80, configurable: true })
      Object.defineProperty(inner, 'scrollWidth', { value: 180, configurable: true })
      Object.defineProperty(inner, 'clientWidth', { value: 60, configurable: true })

      fireEvent.mouseEnter(wrapper)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    it('stays hidden when a direct overflow-hidden child fits inside its own box', () => {
      render(() => (
        <Tooltip text="Short label" showWhen="clipped">
          <span data-testid="wrapper" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
            <span data-testid="inner" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
              Short
            </span>
          </span>
        </Tooltip>
      ))

      const wrapper = screen.getByTestId('wrapper')
      const inner = screen.getByTestId('inner')
      stubRect(wrapper, {
        left: 10,
        top: 10,
        right: 90,
        bottom: 30,
        width: 80,
        height: 20,
      })
      Object.defineProperty(wrapper, 'scrollWidth', { value: 80, configurable: true })
      Object.defineProperty(wrapper, 'clientWidth', { value: 80, configurable: true })
      Object.defineProperty(inner, 'scrollWidth', { value: 40, configurable: true })
      Object.defineProperty(inner, 'clientWidth', { value: 60, configurable: true })

      fireEvent.mouseEnter(wrapper)
      vi.advanceTimersByTime(700)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    })

    it('shows the tooltip when an <input> value overflows its width', () => {
      // <input> always clips its value internally, even though browsers
      // typically report overflow as `visible`. The clip-detector should
      // still catch this case.
      render(() => (
        <Tooltip text="long path" showWhen="clipped">
          <input type="text" value="long path" />
        </Tooltip>
      ))

      const input = screen.getByRole('textbox')
      stubRect(input, {
        left: 0,
        top: 0,
        right: 50,
        bottom: 20,
        width: 50,
        height: 20,
      })
      Object.defineProperty(input, 'scrollWidth', { value: 200, configurable: true })
      Object.defineProperty(input, 'clientWidth', { value: 50, configurable: true })

      fireEvent.mouseEnter(input)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    it('shows the tooltip when an overflow ancestor clips the target', () => {
      render(() => (
        <div style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden', 'width': '100px' }}>
          <Tooltip text="Tooltip text" showWhen="clipped">
            <button type="button">Trigger</button>
          </Tooltip>
        </div>
      ))

      const button = screen.getByRole('button')
      const container = button.closest('div')!
      // Button rect extends past the container's right edge.
      stubRect(button, {
        left: 0,
        top: 0,
        right: 200,
        bottom: 30,
        width: 200,
        height: 30,
      })
      stubRect(container, {
        left: 0,
        top: 0,
        right: 100,
        bottom: 30,
        width: 100,
        height: 30,
      })

      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    it('shows the tooltip when the target is hidden behind a scrollbar', () => {
      // Container's bounding rect right edge is 100, but its client area
      // (excluding the 15px scrollbar) ends at 85. Target's right edge
      // sits at 95 — visible inside the bounding rect, but covered by
      // the scrollbar. Should still report as clipped.
      render(() => (
        <div style={{ 'overflow-x': 'auto', 'overflow-y': 'auto', 'width': '100px' }}>
          <Tooltip text="Tooltip text" showWhen="clipped">
            <button type="button">Trigger</button>
          </Tooltip>
        </div>
      ))

      const button = screen.getByRole('button')
      const container = button.closest('div')!
      stubRect(button, {
        left: 0,
        top: 0,
        right: 95,
        bottom: 30,
        width: 95,
        height: 30,
      })
      stubRect(container, {
        left: 0,
        top: 0,
        right: 100,
        bottom: 30,
        width: 100,
        height: 30,
      })
      Object.defineProperty(container, 'clientLeft', { value: 0, configurable: true })
      Object.defineProperty(container, 'clientTop', { value: 0, configurable: true })
      Object.defineProperty(container, 'clientWidth', { value: 85, configurable: true })
      Object.defineProperty(container, 'clientHeight', { value: 30, configurable: true })

      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(700)

      expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    })

    // A row scrolled part-way out of a vertical list FITS its own box. Treating
    // that as clipped would show a tooltip that repeats the visible label, on
    // every sidebar row that happens to sit at the edge of its scroller.
    it('ignores an ancestor that cuts the target vertically only', () => {
      render(() => (
        <div style={{ 'overflow-x': 'hidden', 'overflow-y': 'auto', 'height': '30px' }}>
          <Tooltip text="Tooltip text" showWhen="clipped">
            <button type="button">Row label</button>
          </Tooltip>
        </div>
      ))

      const button = screen.getByRole('button')
      const container = button.closest('div')!
      // The target sits ABOVE the scroller's client box, and fits it sideways.
      stubRect(button, {
        left: 10,
        top: 10,
        right: 60,
        bottom: 30,
        width: 50,
        height: 20,
      })
      stubRect(container, {
        left: 0,
        top: 20,
        right: 100,
        bottom: 50,
        width: 100,
        height: 30,
      })
      Object.defineProperty(container, 'clientLeft', { value: 0, configurable: true })
      Object.defineProperty(container, 'clientTop', { value: 0, configurable: true })
      Object.defineProperty(container, 'clientWidth', { value: 100, configurable: true })
      Object.defineProperty(container, 'clientHeight', { value: 30, configurable: true })

      fireEvent.mouseEnter(button)
      vi.advanceTimersByTime(700)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    })
  })

  /**
   * Touch pointers get no tooltip. A tap once opened it — with no hover
   * delay — but the tooltip covered the very element that the user just
   * pressed, so a tap must leave it closed. A tap synthesizes `mouseenter`
   * before `click`; the `click` dismissal clears that pending hover timer,
   * so nothing appears later either.
   */
  describe('touch', () => {
    const tap = (el: Element) => {
      fireEvent.mouseEnter(el)
      fireEvent(el, new PointerEvent('pointerup', { pointerType: 'touch', bubbles: true }))
      fireEvent.click(el)
    }

    it('does not open on a tap', () => {
      render(() => (
        <Tooltip text="Tooltip text">
          <button type="button">Trigger</button>
        </Tooltip>
      ))

      tap(screen.getByRole('button', { name: 'Trigger' }))
      vi.advanceTimersByTime(700)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
      expect(screen.getByRole('button', { name: 'Trigger' })).not.toHaveAttribute('aria-describedby')
    })

    it('does not open on a tap even when the label is clipped', () => {
      render(() => (
        <Tooltip text="Tooltip text" showWhen="clipped">
          {/* jsdom doesn't expand the `overflow` shorthand, so set the longhand. */}
          <button type="button" style={{ 'overflow-x': 'hidden', 'overflow-y': 'hidden' }}>
            A very long label that gets cut off
          </button>
        </Tooltip>
      ))

      const button = screen.getByRole('button')
      Object.defineProperty(button, 'scrollWidth', { value: 200, configurable: true })
      Object.defineProperty(button, 'clientWidth', { value: 50, configurable: true })

      tap(button)
      vi.advanceTimersByTime(700)

      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    })
  })

  it('warns and leaves invalid children unchanged', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const { container } = render(() => (
      <Tooltip text="Broken">
        <>
          <span>One</span>
          <span>Two</span>
        </>
      </Tooltip>
    ))

    expect(warn).toHaveBeenCalled()
    expect(container.textContent).toContain('OneTwo')
    expect(screen.queryByRole('tooltip')).toBeNull()
  })

  it('does not present while a long-press menu is up', () => {
    vi.spyOn(gesture, 'holdIsOverMenu').mockReturnValue(true)

    render(() => (
      <Tooltip text="Tooltip text">
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    fireEvent.mouseEnter(screen.getByRole('button', { name: 'Trigger' }))
    vi.advanceTimersByTime(700)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('does not present when a hold starts after the delay is armed', () => {
    const hold = vi.spyOn(gesture, 'holdIsOverMenu').mockReturnValue(false)

    render(() => (
      <Tooltip text="Tooltip text">
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    fireEvent.mouseEnter(screen.getByRole('button', { name: 'Trigger' }))
    hold.mockReturnValue(true)
    vi.advanceTimersByTime(700)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('hides a visible tooltip when dismissActiveTooltip runs', () => {
    render(() => (
      <Tooltip text="Tooltip text">
        <button type="button">Trigger</button>
      </Tooltip>
    ))

    fireEvent.mouseEnter(screen.getByRole('button', { name: 'Trigger' }))
    vi.advanceTimersByTime(700)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    dismissActiveTooltip()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })
})

/**
 * A disabled control, which is the case `title` used to serve.
 *
 * A `title` long enough to state a reason BECOMES the control's accessible
 * name, so a screen reader announced the remedy where the label belongs and
 * every by-name lookup stopped matching. The tooltip has to cover the case
 * itself, or the lint rule `leapmux/no-dom-title` takes away the only
 * route these controls had.
 */
describe('tooltip on a disabled control', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    HTMLElement.prototype.showPopover = vi.fn()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  const wrapperOf = (el: Element): HTMLElement => el.parentElement!

  /**
   * Let the MutationObserver deliver.
   *
   * The initial state is read synchronously when the target resolves, so only
   * a CHANGE lags -- by one microtask, which no pointer can beat.
   */
  const flushAttributeChange = () => Promise.resolve()

  it('leaves the control its own accessible name', () => {
    render(() => (
      <Tooltip text="Open the hub over HTTPS to add a passkey.">
        <button type="button" disabled>Add Passkey</button>
      </Tooltip>
    ))

    // The name is the LABEL. This is the whole defect: with the reason on
    // `title`, this lookup found nothing and the name was the reason.
    const button = screen.getByRole('button', { name: 'Add Passkey' })
    expect(button).not.toHaveAttribute('title')
    expect(button).not.toHaveAttribute('aria-label')
  })

  // A disabled control takes no focus, so `focusin` never fires and the
  // tooltip can only ever open under a pointer. The description is the only
  // route a screen-reader user has, so it does not wait for the tooltip.
  it('describes the control for as long as it is disabled', () => {
    render(() => (
      <Tooltip text="Open the hub over HTTPS to add a passkey.">
        <button type="button" disabled>Add Passkey</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Add Passkey' })
    const describedBy = button.getAttribute('aria-describedby')
    expect(describedBy).toBeTruthy()
    const description = document.getElementById(describedBy!)
    expect(description?.textContent).toBe('Open the hub over HTTPS to add a passkey.')
  })

  // A disabled control is inert for its whole SUBTREE, so a target INSIDE one
  // is as unreachable as the control itself. `ClippedText` puts its target
  // exactly there -- the label inside a control -- so a clipped value inside a
  // disabled menu trigger had no route back at all until the ancestor counted.
  it('describes a target that sits inside a disabled control', () => {
    render(() => (
      <button type="button" disabled>
        <Tooltip text="feature/a-branch-name-far-wider-than-the-field">
          <span>feature/a-branch-name…</span>
        </Tooltip>
      </button>
    ))

    const label = screen.getByText('feature/a-branch-name…')
    const describedBy = label.getAttribute('aria-describedby')
    expect(describedBy).toBeTruthy()
    expect(document.getElementById(describedBy!)?.textContent)
      .toBe('feature/a-branch-name-far-wider-than-the-field')
  })

  // A dialog that greys out a destructive action states WHY in its body, and
  // wraps the control so a reader who hovers learns it too. Without
  // `describedBy` the same sentence reaches the accessibility tree twice, and
  // any locator that matches on the text resolves to two elements.
  it('points at the caller element and renders no copy of its own', () => {
    const reason = 'This worktree is locked (held by the e2e test).'
    render(() => (
      <div>
        <div id="visible-reason">{reason}</div>
        <Tooltip text={reason} describedBy="visible-reason">
          <button type="button" disabled>Delete</button>
        </Tooltip>
      </div>
    ))

    const button = screen.getByRole('button', { name: 'Delete' })
    expect(button.getAttribute('aria-describedby')).toBe('visible-reason')

    // ONE node carries the sentence: the one the caller already renders.
    const carrying = Array.from(document.querySelectorAll('*'))
      .filter(el => el.children.length === 0 && el.textContent === reason)
    expect(carrying).toHaveLength(1)
    expect(carrying[0]!.id).toBe('visible-reason')
  })

  // The wrapper is `display: contents` everywhere else, which puts it outside
  // the box tree and therefore outside the hit test -- so it would never see
  // the pointer that the disabled child itself refuses.
  it('gives the wrapper a box, and takes it back when the control is enabled', async () => {
    const [disabled, setDisabled] = createSignal(true)
    render(() => (
      <Tooltip text="Busy">
        <button type="button" disabled={disabled()}>Save</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Save' })
    expect(wrapperOf(button).style.display).toBe('inline-flex')

    // Reactive, because `disabled` moves while the tooltip stays mounted: a
    // button is disabled only while its request is in flight. A read at mount
    // would leave the wrapper boxless for a control that became disabled a
    // tick later.
    setDisabled(false)
    await flushAttributeChange()
    expect(wrapperOf(button).style.display).toBe('contents')
    expect(button).not.toHaveAttribute('aria-describedby')

    setDisabled(true)
    await flushAttributeChange()
    expect(wrapperOf(button).style.display).toBe('inline-flex')
    expect(button.getAttribute('aria-describedby')).toBeTruthy()
  })

  // A pointer guard decides "this press belongs to an embedded control" by
  // walking UP from `event.target`. When the wrapper takes the box it IS that
  // target, and no control sits above it -- so the guard needs a mark on the
  // wrapper itself. See EMBEDDED_UI_SELECTOR in `~/lib/dragActivators.ts`,
  // where a press on a disabled row button used to drag the whole row.
  it('marks the wrapper exactly while it takes a box', async () => {
    const [disabled, setDisabled] = createSignal(true)
    render(() => (
      <Tooltip text="Busy">
        <button type="button" disabled={disabled()}>Save</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Save' })
    expect(wrapperOf(button)).toHaveAttribute('data-tooltip-box')

    setDisabled(false)
    await flushAttributeChange()
    // Boxless again, so the wrapper is out of the hit test and the mark would
    // guard a press that can no longer land on it.
    expect(wrapperOf(button)).not.toHaveAttribute('data-tooltip-box')
  })

  it('leaves an unmarked wrapper on a control that refuses no pointer event', () => {
    render(() => (
      <Tooltip text="Save">
        <button type="button">Save</button>
      </Tooltip>
    ))
    expect(wrapperOf(screen.getByRole('button'))).not.toHaveAttribute('data-tooltip-box')
  })

  // An icon-only control passes its own NAME as `text` and asks for
  // `ariaLabel`. Publishing a description as well announced "Move Up, button,
  // unavailable, Move Up", and every lookup on that text resolved two
  // elements. A description exists to state a REASON the name does not carry.
  it('publishes no description that only repeats the name', () => {
    render(() => (
      <Tooltip text="Move Up" ariaLabel>
        <button type="button" disabled><svg /></button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Move Up' })
    expect(button).toHaveAttribute('aria-label', 'Move Up')
    expect(button).not.toHaveAttribute('aria-describedby')
  })

  it('still describes a disabled control whose reason differs from its name', () => {
    render(() => (
      <Tooltip text="The worker is offline." ariaLabel="New Agent">
        <button type="button" disabled><svg /></button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'New Agent' })
    const describedBy = button.getAttribute('aria-describedby')
    expect(describedBy).toBeTruthy()
    expect(document.getElementById(describedBy!)?.textContent).toBe('The worker is offline.')
  })

  it('opens from the wrapper, which is what the pointer can reach', () => {
    render(() => (
      <Tooltip text="Open the hub over HTTPS to add a passkey.">
        <button type="button" disabled>Add Passkey</button>
      </Tooltip>
    ))

    const wrapper = wrapperOf(screen.getByRole('button', { name: 'Add Passkey' }))
    fireEvent.mouseEnter(wrapper)
    vi.advanceTimersByTime(700)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Open the hub over HTTPS')

    fireEvent.mouseLeave(wrapper)
    vi.advanceTimersByTime(100)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  // `aria-disabled` takes pointer events of its own, so it needs no wrapper
  // box -- but it still reads as unavailable, so the component still owes it
  // the reason.
  it('describes an aria-disabled control too', () => {
    render(() => (
      <Tooltip text="Not while the worktree is dirty.">
        <button type="button" aria-disabled="true">Switch branch</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Switch branch' })
    expect(button.getAttribute('aria-describedby')).toBeTruthy()
  })

  // And it gets NO box. The wider predicate drove the wrapper too, so an
  // `aria-disabled` control -- which dispatches its own pointer events and
  // needs no wrapper at all -- put an inert inline-flex box into whatever row
  // it sat in.
  it('leaves an aria-disabled control boxless', () => {
    render(() => (
      <Tooltip text="Not while the worktree is dirty.">
        <button type="button" aria-disabled="true">Switch branch</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Switch branch' })
    expect(wrapperOf(button).style.display).toBe('contents')
  })

  // An EMPTY tooltip has nothing a hover could open, so a disabled control
  // under one needs no box either. Two dialog footers ship exactly this shape:
  // a ConfirmButton wrapped in `<Tooltip text={reason() || undefined}>`, where
  // the button is also disabled for unrelated reasons -- an in-flight submit,
  // a repository state that is still loading. Without this the footer's flex
  // row gains an inert box at rest and again for the whole submit.
  it('leaves the wrapper boxless when there is nothing to show', async () => {
    const [reason, setReason] = createSignal<string | undefined>(undefined)
    render(() => (
      // `''`, not a conditional spread: the prop must stay reactive, and the
      // empty string is `Tooltip`'s own "nothing to show".
      <Tooltip text={reason() ?? ''}>
        <button type="button" disabled>Delete</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Delete' })
    expect(wrapperOf(button).style.display).toBe('contents')
    expect(button).not.toHaveAttribute('aria-describedby')

    // And it takes the box the moment there IS something to show.
    setReason('This branch is checked out.')
    await flushAttributeChange()
    expect(wrapperOf(button).style.display).toBe('inline-flex')
    expect(button.getAttribute('aria-describedby')).toBeTruthy()
  })

  // Per INSTANCE, and the instance count is not limited by the call sites:
  // ClippedText, RelativeTime and IconButton each render a Tooltip
  // unconditionally, so a busy chat screen holds hundreds and a virtualized
  // list allocates and disconnects one for each recycled row on the scroll
  // path.
  it('installs no MutationObserver when there is nothing to show', () => {
    const RealObserver = globalThis.MutationObserver
    const constructed = vi.fn()
    class CountingObserver extends RealObserver {
      constructor(callback: MutationCallback) {
        super(callback)
        constructed()
      }
    }
    vi.stubGlobal('MutationObserver', CountingObserver)
    try {
      render(() => (
        <Tooltip>
          <button type="button" disabled>Delete</button>
        </Tooltip>
      ))
      expect(constructed).not.toHaveBeenCalled()

      render(() => (
        <Tooltip text="This branch is checked out.">
          <button type="button" disabled>Remove</button>
        </Tooltip>
      ))
      expect(constructed).toHaveBeenCalledTimes(1)
    }
    finally {
      vi.stubGlobal('MutationObserver', RealObserver)
    }
  })

  // The listeners sit on the wrapper AND on the target at once, so a disabled
  // flip cannot re-host them. Choosing one host made the disabled state a
  // dependency of that effect: a flip while the pointer already rested on the
  // control moved the listeners with no new `mouseenter` behind them, and that
  // hover's tooltip never opened.
  it('still opens from the target while the control is enabled', () => {
    render(() => (
      <Tooltip text="Save the draft.">
        <button type="button">Save</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Save' })
    fireEvent.mouseEnter(button)
    vi.advanceTimersByTime(700)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Save the draft.')
  })

  it('opens from the wrapper after the control becomes disabled under the pointer', async () => {
    const [disabled, setDisabled] = createSignal(false)
    render(() => (
      <Tooltip text="Saving…">
        <button type="button" disabled={disabled()}>Save</button>
      </Tooltip>
    ))

    const button = screen.getByRole('button', { name: 'Save' })
    setDisabled(true)
    await flushAttributeChange()

    fireEvent.mouseEnter(wrapperOf(button))
    vi.advanceTimersByTime(700)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Saving…')
  })
})

describe('createAnchoredTooltip', () => {
  const createdAnchors: HTMLElement[] = []

  function makeAnchor(label: string, describedBy?: string): HTMLButtonElement {
    const btn = document.createElement('button')
    btn.type = 'button'
    btn.textContent = label
    if (describedBy !== undefined)
      btn.setAttribute('aria-describedby', describedBy)
    document.body.appendChild(btn)
    createdAnchors.push(btn)
    stubRect(btn, {
      left: 100,
      top: 100,
      right: 200,
      bottom: 120,
      width: 100,
      height: 20,
    })
    return btn
  }

  function mountTooltip() {
    let tip!: ReturnType<typeof createAnchoredTooltip>
    const rendered = render(() => {
      tip = createAnchoredTooltip()
      return <tip.Popover />
    })
    return { tip, unmount: rendered.unmount }
  }

  beforeEach(() => {
    vi.useFakeTimers()
    vi.spyOn(HTMLElement.prototype, 'showPopover').mockImplementation(() => {})
  })

  afterEach(() => {
    dismissActiveTooltip()
    for (const anchor of createdAnchors.splice(0))
      anchor.remove()
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('gives a delegated link priority over the row even when pointerover precedes mouseenter', () => {
    const { tip } = mountTooltip()
    const outer = vi.fn(() => 'Row')
    render(() => (
      <Tooltip contentFactory={outer}>
        <div data-testid="row"><span>Link</span></div>
      </Tooltip>
    ))
    const link = screen.getByText('Link')
    tip.show(link, '/repo/example')
    fireEvent.mouseEnter(screen.getByTestId('row'))
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(outer).not.toHaveBeenCalled()
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/example')
  })

  it('opens after SHOW_DELAY_MS, preserves pre-existing aria-describedby tokens, and restores them on hide and unmount', () => {
    const a = makeAnchor('A', 'existing-hint')
    const { tip, unmount } = mountTooltip()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS - 1)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    vi.advanceTimersByTime(1)
    const popover = screen.getByRole('tooltip', { hidden: true })
    expect(popover).toHaveTextContent('/repo/a.ts')
    expect(a.getAttribute('aria-describedby')).toBe(`existing-hint ${popover.id}`)

    // Hide via hide() and letting HIDE_DELAY_MS elapse.
    tip.hide()
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(a.getAttribute('aria-describedby')).toBe('existing-hint')

    // Re-open and unmount while visible: aria-describedby still restores.
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    unmount()
    expect(a.getAttribute('aria-describedby')).toBe('existing-hint')
  })

  it('stays hidden when text is empty or undefined and opens after SHOW_DELAY_MS when text becomes non-empty on the same target', () => {
    const a = makeAnchor('A')
    const [text, setText] = createSignal<string | undefined>(undefined)
    const { tip } = mountTooltip()

    // oxlint-disable-next-line solid/reactivity -- createAnchoredTooltip tracks the accessor inside its createEffect
    tip.show(a, () => text())
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    setText('')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    setText('/repo/later.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS - 1)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    vi.advanceTimersByTime(1)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/later.ts')
  })

  it('cancels the pending show timer when hide is called before SHOW_DELAY_MS', () => {
    const a = makeAnchor('A')
    const { tip } = mountTooltip()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    tip.hide()
    vi.advanceTimersByTime(SHOW_DELAY_MS * 2)

    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('cleans aria-describedby on A and opens for B after a fresh delay when switching targets', () => {
    const a = makeAnchor('A')
    const b = makeAnchor('B')
    const { tip } = mountTooltip()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(a.getAttribute('aria-describedby')).toBeTruthy()

    tip.show(b, '/repo/b.ts')
    expect(a).not.toHaveAttribute('aria-describedby')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const popover = screen.getByRole('tooltip', { hidden: true })
    expect(popover).toHaveTextContent('/repo/b.ts')
    expect(b.getAttribute('aria-describedby')).toBe(popover.id)
  })

  it('keeps tooltip visible across HIDE_DELAY_MS and handles A -> hide -> A and A -> hide -> B', () => {
    const a = makeAnchor('A')
    const b = makeAnchor('B')
    const { tip } = mountTooltip()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/a.ts')

    tip.hide()

    // Pointer move inside HOVER_MARGIN_PX keeps the tooltip open during HIDE_DELAY_MS.
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    document.dispatchEvent(new PointerEvent('pointermove', { clientX: 150, clientY: 110 }))
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/a.ts')

    // Returning to A within HIDE_DELAY_MS cancels the hide timer and keeps it open.
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(HIDE_DELAY_MS * 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/a.ts')

    // Leaving A then arriving on B within HIDE_DELAY_MS dismisses A immediately and delays B.
    tip.hide()
    vi.advanceTimersByTime(HIDE_DELAY_MS / 2)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/a.ts')

    tip.show(b, '/repo/b.ts')
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(a).not.toHaveAttribute('aria-describedby')

    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/b.ts')
  })

  it('dismisses immediately and detaches pointermove when reactive text clears while anchored', () => {
    const addSpy = vi.spyOn(document, 'addEventListener')
    const removeSpy = vi.spyOn(document, 'removeEventListener')
    const a = makeAnchor('A')
    const [text, setText] = createSignal<string | undefined>('/repo/a.ts')
    const { tip } = mountTooltip()

    // oxlint-disable-next-line solid/reactivity -- createAnchoredTooltip tracks the accessor inside its createEffect
    tip.show(a, () => text())

    // Before SHOW_DELAY_MS elapses: clearing text cancels the timer without attaching pointermove.
    vi.advanceTimersByTime(SHOW_DELAY_MS / 2)
    setText('')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(addSpy.mock.calls.filter(c => c[0] === 'pointermove')).toHaveLength(0)

    // Open, then clear text while target remains anchored: hides immediately and removes pointermove.
    setText('/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    expect(addSpy.mock.calls.filter(c => c[0] === 'pointermove')).toHaveLength(1)

    setText(undefined)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(removeSpy.mock.calls.filter(c => c[0] === 'pointermove')).toHaveLength(1)
  })

  it('hides immediately when dismiss or dismissActiveTooltip is called', () => {
    const a = makeAnchor('A')
    const { tip } = mountTooltip()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    tip.dismiss()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Re-open, then hide via dismissActiveTooltip().
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    dismissActiveTooltip()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('suppresses opening when holdIsOverMenu or touchReleaseOpensMenu is true', () => {
    const a = makeAnchor('A')
    const holdSpy = vi.spyOn(gesture, 'holdIsOverMenu').mockReturnValue(true)
    const touchSpy = vi.spyOn(gesture, 'touchReleaseOpensMenu').mockReturnValue(false)
    const { tip } = mountTooltip()

    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    holdSpy.mockReturnValue(false)
    touchSpy.mockReturnValue(true)
    tip.dismiss()
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    touchSpy.mockReturnValue(false)
    tip.dismiss()
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
  })

  it('dismisses on global pointermove outside HOVER_MARGIN_PX', () => {
    const a = makeAnchor('A')
    const { tip } = mountTooltip()
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    document.dispatchEvent(new PointerEvent('pointermove', { clientX: 500, clientY: 500 }))
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('aborts or dismisses immediately when the target disconnects before show, before hide, or on pointermove', () => {
    const { tip } = mountTooltip()

    // 1. Disconnected before SHOW_DELAY_MS fires -> never opens.
    const a = makeAnchor('A')
    tip.show(a, '/repo/a.ts')
    a.remove()
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // 2. Disconnected while visible then hide() -> dismisses immediately without HIDE_DELAY_MS.
    const b = makeAnchor('B')
    tip.show(b, '/repo/b.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    b.remove()
    tip.hide()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // 3. Disconnected while visible -> pointermove over its zeroed (0, 0) rect still dismisses immediately.
    const c = makeAnchor('C')
    tip.show(c, '/repo/c.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    c.remove()
    stubRect(c, {
      left: 0,
      top: 0,
      right: 0,
      bottom: 0,
      width: 0,
      height: 0,
    })
    document.dispatchEvent(new PointerEvent('pointermove', { clientX: 0, clientY: 0 }))
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // 4. Disconnected during HIDE_DELAY_MS -> pointermove dismisses immediately.
    const d = makeAnchor('D')
    tip.show(d, '/repo/d.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
    tip.hide()
    d.remove()
    document.dispatchEvent(new PointerEvent('pointermove', { clientX: 150, clientY: 110 }))
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('keeps a keyboard-focused tooltip open when the pointer moves elsewhere on the page', () => {
    const a = makeAnchor('A')
    a.focus()
    const { tip } = mountTooltip()
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    document.dispatchEvent(new PointerEvent('pointermove', { clientX: 500, clientY: 500 }))
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()
  })

  it('does not re-arm showTimer after explicit dismissal when reactive text updates', () => {
    const a = makeAnchor('A')
    const [text, setText] = createSignal('/repo/a.ts')
    const { tip } = mountTooltip()
    // oxlint-disable-next-line solid/reactivity -- createAnchoredTooltip tracks the accessor inside its createEffect
    tip.show(a, () => text())
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    tip.dismiss()
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

    // Updating reactive text after dismiss must not pop the tooltip back open.
    setText('/repo/a-updated.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS * 2)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('re-clamps viewport position when text changes while visible on the same target', () => {
    const a = makeAnchor('A')
    stubRect(a, {
      left: 10,
      top: 100,
      right: 30,
      bottom: 120,
      width: 20,
      height: 20,
    })
    const [text, setText] = createSignal('/a')
    const { tip } = mountTooltip()
    // oxlint-disable-next-line solid/reactivity -- createAnchoredTooltip tracks the accessor inside its createEffect
    tip.show(a, () => text())
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    const popover = screen.getByRole('tooltip', { hidden: true })
    // Simulate narrow initial width, then wider width after text grows.
    stubRect(popover, {
      left: 0,
      top: 70,
      right: 40,
      bottom: 92,
      width: 40,
      height: 22,
    })
    vi.advanceTimersByTime(32)
    const initialLeft = Number.parseFloat(popover.style.left)

    stubRect(popover, {
      left: -90,
      top: 70,
      right: 110,
      bottom: 92,
      width: 200,
      height: 22,
    })
    setText('/very/long/resolved/path/file.ts')
    vi.advanceTimersByTime(32)
    const clampedLeft = Number.parseFloat(popover.style.left)
    expect(clampedLeft).toBeGreaterThan(initialLeft)
  })

  it('dismisses immediately when the anchored target receives a click', () => {
    const a = makeAnchor('A')
    const { tip } = mountTooltip()
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    fireEvent.click(a)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('dismisses on auxclick, tracks activeTarget across HIDE_DELAY_MS, and notifies onDismiss for internal dismissals only', () => {
    const onDismiss = vi.fn()
    const a = makeAnchor('A')
    const b = makeAnchor('B')
    let tip!: ReturnType<typeof createAnchoredTooltip>
    render(() => {
      tip = createAnchoredTooltip({ onDismiss })
      return <tip.Popover />
    })

    expect(tip.activeTarget()).toBeUndefined()
    tip.show(a, '/repo/a.ts')
    expect(tip.activeTarget()).toBe(a)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toBeInTheDocument()

    // Switching anchors does not emit a spurious onDismiss.
    tip.show(b, '/repo/b.ts')
    expect(onDismiss).not.toHaveBeenCalled()
    expect(tip.activeTarget()).toBe(b)
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('/repo/b.ts')

    // activeTarget stays populated while hiding during HIDE_DELAY_MS, then clears and notifies onDismiss('dismiss').
    tip.hide()
    expect(tip.activeTarget()).toBe(b)
    vi.advanceTimersByTime(HIDE_DELAY_MS)
    expect(tip.activeTarget()).toBeUndefined()
    expect(onDismiss).toHaveBeenLastCalledWith('dismiss')

    // auxclick dismisses immediately and notifies onDismiss('click').
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    a.dispatchEvent(new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(tip.activeTarget()).toBeUndefined()
    expect(onDismiss).toHaveBeenLastCalledWith('click')

    // External dismissActiveTooltip notifies onDismiss('dismiss'), while direct tip.dismiss() does not.
    tip.show(a, '/repo/a.ts')
    vi.advanceTimersByTime(SHOW_DELAY_MS)
    dismissActiveTooltip()
    expect(onDismiss).toHaveBeenCalledTimes(3)
    expect(onDismiss).toHaveBeenLastCalledWith('dismiss')

    tip.show(a, '/repo/a.ts')
    tip.dismiss()
    expect(onDismiss).toHaveBeenCalledTimes(3)
  })

  it('clamps and repositions live against visualViewport and --vv-shift while visible', () => {
    const vv = createMockVisualViewport(262, 452)
    vi.stubGlobal('innerWidth', 390)
    vi.stubGlobal('innerHeight', 262)
    vi.stubGlobal('visualViewport', vv)
    onTestFinished(() => {
      vi.unstubAllGlobals()
      document.documentElement.style.removeProperty('--vv-shift')
    })

    const a = makeAnchor('A')
    stubRect(a, {
      left: 100,
      top: 460,
      right: 140,
      bottom: 484,
      width: 40,
      height: 24,
    })
    const { tip } = mountTooltip()
    tip.show(a, 'Viewport tip')
    vi.advanceTimersByTime(SHOW_DELAY_MS)

    const popover = screen.getByRole('tooltip', { hidden: true })
    stubRect(popover, {
      left: 70,
      top: 432,
      right: 170,
      bottom: 454,
      width: 100,
      height: 22,
    })
    // Trigger sits near viewport.top (452): aboveTop = 460 - 6 - 22 = 432 < 456 -> flips below to 484 + 6 + 22 = 512.
    vv.dispatch('resize')
    vi.advanceTimersByTime(32)
    expect(popover.style.top).toBe('512px')

    // Keyboard dismisses on iOS 26 with residual offsetTop = 120 and --vv-shift = -120px:
    // visible band is [-120, 680]; trigger at y = -50..-26 has room above (-50 - 6 - 22 = -78 >= -116),
    // so live repositioning moves the tooltip back above at top = -56px.
    vv.height = 800
    vv.offsetTop = 120
    vi.stubGlobal('innerHeight', 800)
    document.documentElement.style.setProperty('--vv-shift', '-120px')
    stubRect(a, {
      left: 100,
      top: -50,
      right: 140,
      bottom: -26,
      width: 40,
      height: 24,
    })
    vv.dispatch('resize')
    vi.advanceTimersByTime(32)
    expect(popover.style.top).toBe('-56px')

    tip.dismiss()
    expect(vv.listenerCount('resize')).toBe(0)
  })

  it('anchors tooltips onto SVGElement targets such as <g>, sets aria-describedby, and dismisses on click', () => {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    const group = document.createElementNS('http://www.w3.org/2000/svg', 'g')
    group.setAttribute('data-diagram-link', 'https://example.com')
    svg.appendChild(group)
    document.body.appendChild(svg)
    onTestFinished(() => svg.remove())

    const { tip } = mountTooltip()
    tip.show(group, 'https://example.com')
    expect(tip.activeTarget()).toBe(group)
    vi.advanceTimersByTime(SHOW_DELAY_MS)

    const popover = screen.getByRole('tooltip', { hidden: true })
    expect(popover).toHaveTextContent('https://example.com')
    expect(group.getAttribute('aria-describedby')).toBe(popover.id)

    fireEvent.click(group)
    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
    expect(group.getAttribute('aria-describedby')).toBeNull()
  })

  it('preserves caller aria-describedby IDs added dynamically after mount', () => {
    vi.useFakeTimers()
    try {
      const [errorId, setErrorId] = createSignal<string | undefined>(undefined)
      render(() => (
        <Tooltip text="Helpful hint">
          <button
            type="button"
            aria-describedby={errorId()}
          >
            Action
          </button>
        </Tooltip>
      ))

      const btn = screen.getByRole('button', { name: 'Action' })
      expect(btn.getAttribute('aria-describedby')).toBeNull()

      // Caller attaches an error description after mount.
      setErrorId('dynamic-error-id')
      expect(btn.getAttribute('aria-describedby')).toBe('dynamic-error-id')

      // Showing the tooltip appends its ID without dropping the caller's ID.
      fireEvent.mouseEnter(btn)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      const popover = screen.getByRole('tooltip', { hidden: true })
      const describedWhileOpen = (btn.getAttribute('aria-describedby') ?? '').split(/\s+/)
      expect(describedWhileOpen).toContain('dynamic-error-id')
      expect(describedWhileOpen).toContain(popover.id)

      // Hiding the tooltip removes only its own ID and keeps the caller's dynamic ID.
      fireEvent.mouseLeave(btn)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      expect(btn.getAttribute('aria-describedby')).toBe('dynamic-error-id')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('suppresses focusin tooltips during focusWithoutTooltip and restores suppression on throw', () => {
    vi.useFakeTimers()
    try {
      render(() => (
        <Tooltip text="Restore target">
          <button type="button">Restore</button>
        </Tooltip>
      ))

      const btn = screen.getByRole('button', { name: 'Restore' })
      focusWithoutTooltip(btn)
      expect(document.activeElement).toBe(btn)
      expect(vi.getTimerCount()).toBe(0)
      vi.advanceTimersByTime(SHOW_DELAY_MS + 50)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

      // Pointer hover still works after programmatic focus restoration.
      fireEvent.mouseEnter(btn)
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Restore target')
      fireEvent.mouseLeave(btn)
      vi.advanceTimersByTime(HIDE_DELAY_MS)
      expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()

      // A throwing focus() must still release the suppression flag so later focusin works.
      const broken = {
        focus: () => {
          throw new Error('focus failed')
        },
      } as unknown as HTMLElement
      expect(() => focusWithoutTooltip(broken)).toThrow('focus failed')

      btn.blur()
      btn.focus()
      vi.advanceTimersByTime(SHOW_DELAY_MS)
      expect(screen.getByRole('tooltip', { hidden: true })).toHaveTextContent('Restore target')
    }
    finally {
      vi.useRealTimers()
    }
  })
})
