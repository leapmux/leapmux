// @vitest-environment jsdom
import type { TapSelectGranularity } from './tapSelect'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { motion } from '~/styles/tokens'
import { inputOrEditableHosts, popoverHost } from '~/test-support/embeddedUi'
import { pointerEvent } from '~/test-support/pointer'
import { attachTapSelect, MULTI_TAP_MS, MULTI_TAP_RADIUS_PX } from './tapSelect'

const PARAGRAPH = 'the quick brown fox jumps over the lazy dog'
/** Where `brown` starts, so a case can aim at a word by name. */
const BROWN = PARAGRAPH.indexOf('brown')

/**
 * The layout jsdom does not have.
 *
 * `caretPositionFromPoint` needs a rendered box to hit-test, so jsdom implements
 * neither spelling of it and the gesture finds no caret at all there. This
 * supplies the one thing the environment is missing and nothing else: x IS the
 * character index in `node`. Everything downstream of the caret -- the word
 * boundaries, the paragraph boundaries, the range -- then runs for real against
 * real text, which is what these cases are about.
 */
function layoutOver(node: Text) {
  document.caretPositionFromPoint = ((x: number) => ({
    offsetNode: node,
    offset: Math.max(0, Math.min(Math.round(x), node.data.length)),
    // Part of the interface and read by nobody here. jsdom has no layout to
    // measure a caret against, and the gesture never asks for its rect.
    getClientRect: () => null,
  })) as unknown as typeof document.caretPositionFromPoint
}

describe('attachTapSelect', () => {
  let root: HTMLElement
  let para: HTMLParagraphElement
  let detach: () => void
  let onSelect: ReturnType<typeof vi.fn<(granularity: TapSelectGranularity) => void>>
  /** The clock `monotonicNow` reads, so a case can put a gap between two taps. */
  let clock: number

  beforeEach(() => {
    vi.useFakeTimers()
    clock = 1000
    vi.spyOn(performance, 'now').mockImplementation(() => clock)
    root = document.createElement('div')
    para = document.createElement('p')
    para.textContent = PARAGRAPH
    root.append(para)
    document.body.append(root)
    layoutOver(para.firstChild as Text)
    onSelect = vi.fn()
    detach = attachTapSelect(root, { onSelect })
  })

  afterEach(() => {
    detach()
    document.body.innerHTML = ''
    document.head.innerHTML = ''
    window.getSelection()?.removeAllRanges()
    Reflect.deleteProperty(document, 'caretPositionFromPoint')
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  interface TapOpts {
    /** Where the press lands. Defaults to the paragraph's own text. */
    on?: Element
    pointerType?: string
    isPrimary?: boolean
    /** Finger travel between the press and the release. */
    drift?: number
    /** How long the finger stays down. Advances the clock between the two events. */
    holdMs?: number
    /**
     * Where the rest of the press is dispatched, when it is not the press
     * target. This is what pointer capture on an ancestor does to every event
     * after the `pointerdown`.
     */
    releaseOn?: EventTarget
  }

  function tap(x: number, opts: TapOpts = {}) {
    const target = opts.on ?? para
    const rest = opts.releaseOn ?? target
    const shared = {
      pointerType: opts.pointerType ?? 'touch',
      y: 0,
      ...(opts.isPrimary !== undefined
        ? { isPrimary: opts.isPrimary }
        : {}),
    }
    target.dispatchEvent(pointerEvent('pointerdown', { ...shared, x }))
    if (opts.drift !== undefined)
      rest.dispatchEvent(pointerEvent('pointermove', { ...shared, x: x + opts.drift }))
    clock += opts.holdMs ?? 0
    rest.dispatchEvent(pointerEvent('pointerup', { ...shared, x }))
  }

  function selected(): string {
    return window.getSelection()?.toString() ?? ''
  }

  describe('what a tap sequence selects', () => {
    it('selects the word under a double tap', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('brown')
    })

    it('widens the selection to the paragraph on a third tap', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe(PARAGRAPH)
    })

    it('keeps the paragraph on a fourth tap', () => {
      for (let i = 0; i < 4; i++)
        tap(BROWN + 2)
      expect(selected()).toBe(PARAGRAPH)
    })

    it('selects nothing on a single tap', () => {
      tap(BROWN + 2)
      expect(selected()).toBe('')
      expect(onSelect).not.toHaveBeenCalled()
    })

    it('reports the granularity of each selection', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(onSelect.mock.calls).toEqual([
        ['word'],
        ['paragraph'],
      ])
    })

    it('starts a new sequence after the previous one finished', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('brown')

      clock += MULTI_TAP_MS + 1
      const lazy = PARAGRAPH.indexOf('lazy')
      tap(lazy + 1)
      expect(selected()).toBe('brown')
      tap(lazy + 1)
      expect(selected()).toBe('lazy')
    })
  })

  // Another gesture on an ANCESTOR can call `setPointerCapture`, and every event
  // after that `pointerdown` is then dispatched at the capturing element and
  // travels only its own ancestor chain -- so nothing inside this region sees the
  // rest of the press. The mobile drawer swipe captures to the centre pane above
  // the transcript (~/lib/horizontalSwipe.ts), which is exactly this shape.
  describe('a press whose later events are retargeted away', () => {
    let elsewhere: HTMLElement

    beforeEach(() => {
      elsewhere = document.createElement('div')
      document.body.append(elsewhere)
    })

    it('still counts the taps and selects', () => {
      tap(BROWN + 2, { releaseOn: elsewhere })
      tap(BROWN + 2, { releaseOn: elsewhere })
      expect(selected()).toBe('brown')
    })

    // Each of these ends the sequence, so its assertion is that NOTHING is
    // selected -- which a gesture that saw no events at all would satisfy too.
    // The clean pair afterwards is the control: it selects, so the gesture was
    // alive the whole time and the drift or the cancel is what stopped it.
    it('still sees the travel that ends a tap', () => {
      tap(BROWN + 2, { releaseOn: elsewhere })
      tap(BROWN + 2, { releaseOn: elsewhere, drift: PRESS_SLOP_PX + 5 })
      expect(selected()).toBe('')

      tap(BROWN + 2, { releaseOn: elsewhere })
      tap(BROWN + 2, { releaseOn: elsewhere })
      expect(selected()).toBe('brown')
    })

    it('still sees the cancel that ends a sequence', () => {
      tap(BROWN + 2, { releaseOn: elsewhere })
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      elsewhere.dispatchEvent(pointerEvent('pointercancel', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      tap(BROWN + 2, { releaseOn: elsewhere })
      expect(selected()).toBe('')

      tap(BROWN + 2, { releaseOn: elsewhere })
      expect(selected()).toBe('brown')
    })
  })

  describe('what ends a sequence before it selects', () => {
    it('ignores a mouse, which has the same two defaults already', () => {
      tap(BROWN + 2, { pointerType: 'mouse' })
      tap(BROWN + 2, { pointerType: 'mouse' })
      expect(selected()).toBe('')
    })

    it('ignores a second finger', () => {
      tap(BROWN + 2)
      tap(BROWN + 2, { isPrimary: false })
      expect(selected()).toBe('')
    })

    it('ends the sequence when a press travels past the slop', () => {
      tap(BROWN + 2)
      tap(BROWN + 2, { drift: PRESS_SLOP_PX + 5 })
      expect(selected()).toBe('')
      // ...and the drifting press is not the first tap of a new sequence either.
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })

    it('keeps a press that drifts inside the slop', () => {
      tap(BROWN + 2)
      tap(BROWN + 2, { drift: PRESS_SLOP_PX - 1 })
      expect(selected()).toBe('brown')
    })

    // Two long presses in a row would otherwise count as a double tap, and select
    // a word behind the message menu the second one opened.
    it('ends the sequence when a press is held long enough to be a long press', () => {
      tap(BROWN + 2)
      tap(BROWN + 2, { holdMs: motion.longPress })
      expect(selected()).toBe('')
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })

    it('keeps a press held just under the long-press threshold', () => {
      tap(BROWN + 2)
      tap(BROWN + 2, { holdMs: motion.longPress - 1 })
      expect(selected()).toBe('brown')
    })

    it('ends the sequence when the taps are too far apart in time', () => {
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })

    it('chains two taps inside the window', () => {
      tap(BROWN + 2)
      clock += MULTI_TAP_MS
      tap(BROWN + 2)
      expect(selected()).toBe('brown')
    })

    it('ends the sequence when the taps land too far apart', () => {
      tap(BROWN)
      tap(BROWN + MULTI_TAP_RADIUS_PX + 1)
      expect(selected()).toBe('')
    })

    it('ends the sequence when the browser cancels the touch', () => {
      tap(BROWN + 2)
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      para.dispatchEvent(pointerEvent('pointercancel', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })

    it('selects nothing where the platform reports no caret', () => {
      Reflect.deleteProperty(document, 'caretPositionFromPoint')
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('')
      expect(onSelect).not.toHaveBeenCalled()
    })

    it('selects nothing when the caret lands outside the region', () => {
      const outside = document.createElement('p')
      outside.textContent = 'somewhere else'
      document.body.append(outside)
      layoutOver(outside.firstChild as Text)
      tap(2)
      tap(2)
      expect(selected()).toBe('')
    })
  })

  /**
   * The two spellings of the caret hit-test, and the shape each can report.
   *
   * `caretPositionFromPoint` is the standard one and `caretRangeFromPoint` is
   * the older one WebKit shipped first, so a device running an older Safari
   * reaches the gesture only through the fallback. Neither is in jsdom, so a
   * case that installs one spelling and not the other is the only way to
   * exercise the choice at all.
   */
  describe('the caret the platform reports', () => {
    /** The WebKit spelling: a collapsed Range rather than a position. */
    function rangeSpellingOver(node: Text) {
      Reflect.deleteProperty(document, 'caretPositionFromPoint')
      document.caretRangeFromPoint = ((x: number) => {
        const range = document.createRange()
        range.setStart(node, Math.max(0, Math.min(Math.round(x), node.data.length)))
        range.collapse(true)
        return range
      }) as typeof document.caretRangeFromPoint
    }

    afterEach(() => {
      Reflect.deleteProperty(document, 'caretRangeFromPoint')
    })

    it('falls back to the older spelling when it is the only one', () => {
      rangeSpellingOver(para.firstChild as Text)
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('brown')
    })

    // The standard spelling wins where both exist, so one engine's quirks in
    // the legacy one cannot change what a tap selects.
    it('prefers the standard spelling when the platform has both', () => {
      const lazy = PARAGRAPH.indexOf('lazy')
      rangeSpellingOver(para.firstChild as Text)
      document.caretPositionFromPoint = (() => ({
        offsetNode: para.firstChild as Text,
        offset: lazy + 1,
        getClientRect: () => null,
      })) as unknown as typeof document.caretPositionFromPoint

      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('lazy')
    })

    /**
     * An engine reports the position inside an ELEMENT when the point falls
     * between that element's children -- in a paragraph's padding, or past the
     * end of its last line. `offset` is then a child index, so the gesture has
     * to walk to the text the element holds.
     */
    it('normalizes a caret the engine reports on an element', () => {
      document.caretPositionFromPoint = (() => ({
        offsetNode: para,
        offset: 0,
        getClientRect: () => null,
      })) as unknown as typeof document.caretPositionFromPoint

      tap(0)
      tap(0)
      expect(selected()).toBe('the')
    })

    it('selects nothing when the element it reports holds no text', () => {
      const empty = document.createElement('div')
      root.append(empty)
      document.caretPositionFromPoint = (() => ({
        offsetNode: empty,
        offset: 0,
        getClientRect: () => null,
      })) as unknown as typeof document.caretPositionFromPoint

      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })
  })

  describe('presses that belong to something else', () => {
    // The shared fragment every pointer guard in the app composes. A member
    // dropped from it must fail here as well as in the other guards' specs.
    it.each([
      ...inputOrEditableHosts(),
      popoverHost(),
      (() => {
        const host = document.createElement('button')
        host.textContent = 'Retry'
        return { label: '<button>', host, target: host }
      })(),
      (() => {
        const host = document.createElement('div')
        host.setAttribute('role', 'button')
        host.textContent = 'Retry'
        return { label: '[role="button"]', host, target: host }
      })(),
      (() => {
        const host = document.createElement('a')
        host.href = '#somewhere'
        host.textContent = 'a link'
        return { label: 'a[href]', host, target: host }
      })(),
      (() => {
        const host = document.createElement('details')
        const inner = document.createElement('summary')
        inner.textContent = 'Show more'
        host.append(inner)
        return { label: '<summary>', host, target: inner }
      })(),
      (() => {
        const host = document.createElement('div')
        host.setAttribute('data-no-tap-select', '')
        const inner = document.createElement('span')
        inner.textContent = 'Quote'
        host.append(inner)
        return { label: '[data-no-tap-select]', host, target: inner }
      })(),
    ])('declines a press inside $label', ({ host, target }) => {
      root.append(host)
      tap(BROWN + 2, { on: target })
      tap(BROWN + 2, { on: target })
      expect(selected()).toBe('')
    })

    it('ends an open sequence rather than interrupting it', () => {
      const button = document.createElement('button')
      root.append(button)
      tap(BROWN + 2)
      tap(BROWN + 2, { on: button })
      tap(BROWN + 2)
      expect(selected()).toBe('')
    })
  })

  describe('the user-select suppression it lifts', () => {
    let suppressed: HTMLElement

    beforeEach(() => {
      const style = document.createElement('style')
      style.textContent = '.suppressed { user-select: none; }'
      document.head.append(style)
      suppressed = document.createElement('div')
      suppressed.className = 'suppressed'
      root.append(suppressed)
      suppressed.append(para)
    })

    /** Collapse the selection the way the popover's Copy does, and report it. */
    function clearSelection() {
      window.getSelection()?.removeAllRanges()
      document.dispatchEvent(new Event('selectionchange'))
    }

    /** Give the live range geometry, so a press can land ON the highlight. */
    function highlightAt(rect: { left: number, right: number, top: number, bottom: number }) {
      const live = window.getSelection()!.getRangeAt(0) as Range & { getClientRects: () => DOMRectList }
      live.getClientRects = () => [rect] as unknown as DOMRectList
    }

    it('lifts the suppression on the element that declares it', () => {
      expect(getComputedStyle(suppressed).userSelect).toBe('none')
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(suppressed.style.userSelect).toBe('text')
      expect(suppressed.style.webkitUserSelect).toBe('text')
    })

    it('puts it back when the selection is cleared', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clearSelection()
      expect(suppressed.style.userSelect).toBe('')
      expect(suppressed.style.webkitUserSelect).toBe('')
    })

    it('puts it back on the next tap that starts something new', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      tap(BROWN + 2)
      expect(suppressed.style.userSelect).toBe('')
    })

    // The row must have its suppression back before the press can be held long
    // enough for the message menu or the platform's callout to claim it.
    it('puts it back while a still finger is held, before the long press', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      vi.advanceTimersByTime(motion.longPress - 1)
      expect(suppressed.style.userSelect).toBe('')
      expect(window.getSelection()?.rangeCount).toBe(0)
    })

    // A reader scrolls to see the rest of what they selected, and a scroll
    // starts as a press away from the highlight.
    it('keeps it through a scroll that starts away from the highlight', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      para.dispatchEvent(pointerEvent('pointermove', { pointerType: 'touch', x: BROWN + 2, y: PRESS_SLOP_PX + 5 }))
      vi.advanceTimersByTime(motion.longPress)
      para.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: BROWN + 2, y: PRESS_SLOP_PX + 5 }))
      expect(suppressed.style.userSelect).toBe('text')
      expect(window.getSelection()?.getRangeAt(0).toString()).toBe('brown')
    })

    // iOS takes the touch for its own scroll and cancels the pointer before the
    // finger travels far in this page's coordinates.
    it('keeps it when the browser takes the touch for a scroll', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      para.dispatchEvent(pointerEvent('pointercancel', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      vi.advanceTimersByTime(motion.longPress)
      expect(suppressed.style.userSelect).toBe('text')
      expect(window.getSelection()?.getRangeAt(0).toString()).toBe('brown')
    })

    it('keeps it when a drift inside the slop is followed by a cancel', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      para.dispatchEvent(pointerEvent('pointermove', { pointerType: 'touch', x: BROWN + 2, y: PRESS_SLOP_PX - 1 }))
      para.dispatchEvent(pointerEvent('pointercancel', { pointerType: 'touch', x: BROWN + 2, y: PRESS_SLOP_PX - 1 }))
      vi.advanceTimersByTime(motion.longPress)
      expect(suppressed.style.userSelect).toBe('text')
    })

    /**
     * The selection goes with the lift, and the browser cannot do it for us.
     *
     * It collapses a selection when the next press places a caret, and it places
     * no caret in text it may not select -- so a lift put back on its own
     * strands the range. Measured in Chromium: `rangeCount` stayed 1 and
     * `isCollapsed` false after the press, with only `Selection.toString()`
     * reading empty. The message menu and the drawer swipe both stand aside for
     * a live selection, so a stranded one takes them away for good.
     */
    it('takes the selection away with it', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(window.getSelection()?.rangeCount).toBe(1)

      clock += MULTI_TAP_MS + 1
      tap(BROWN + 2)
      expect(window.getSelection()?.rangeCount).toBe(0)
    })

    // A selection the gesture did not have to lift for is the browser's to
    // manage: a file view has no suppression, and a mouse never comes here.
    it('leaves a selection it never lifted for alone', () => {
      suppressed.classList.remove('suppressed')
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(window.getSelection()?.toString()).toBe('brown')

      clock += MULTI_TAP_MS + 1
      tap(BROWN + 2)
      expect(window.getSelection()?.toString()).toBe('brown')
    })

    it('keeps it lifted for a finger that lands on the highlight', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      highlightAt({
        left: 0,
        right: 200,
        top: 0,
        bottom: 40,
      })
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 50, y: 20 }))
      expect(suppressed.style.userSelect).toBe('text')
    })

    // The platform draws its selection handles below the last line of the
    // highlight, so the press that reaches for one lands outside every rect the
    // selection reports. Dropping the lift there would end the selection the
    // finger came to adjust.
    it('keeps it lifted for a finger reaching just past the highlight', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      highlightAt({
        left: 0,
        right: 200,
        top: 0,
        bottom: 40,
      })
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 50, y: 60 }))
      expect(suppressed.style.userSelect).toBe('text')
    })

    it('drops it for a finger well clear of the highlight', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      highlightAt({
        left: 0,
        right: 200,
        top: 0,
        bottom: 40,
      })
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 50, y: 400 }))
      para.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: 50, y: 400 }))
      expect(suppressed.style.userSelect).toBe('')
    })

    it('keeps it for a finger reaching just past the highlight, through the release', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      highlightAt({
        left: 0,
        right: 200,
        top: 0,
        bottom: 40,
      })
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 50, y: 60 }))
      vi.advanceTimersByTime(motion.longPress)
      para.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: 50, y: 60 }))
      expect(suppressed.style.userSelect).toBe('text')
    })

    it('drops nothing after detach', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      clock += MULTI_TAP_MS + 1
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      detach()
      detach = () => {}
      // Detach puts the lift back. The selection stays, and the timer the press
      // armed must not fire into a gesture that no longer exists.
      window.getSelection()?.removeAllRanges()
      const range = document.createRange()
      range.selectNodeContents(para)
      window.getSelection()?.addRange(range)
      vi.advanceTimersByTime(motion.longPress)
      expect(window.getSelection()?.rangeCount).toBe(1)
    })

    it('puts it back on detach', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      detach()
      detach = () => {}
      expect(suppressed.style.userSelect).toBe('')
    })

    it('leaves nothing lifted when the attempt selects nothing', () => {
      Reflect.deleteProperty(document, 'caretPositionFromPoint')
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(suppressed.style.userSelect).toBe('')
    })

    it('restores what the element already declared inline', () => {
      suppressed.style.userSelect = 'none'
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(suppressed.style.userSelect).toBe('text')
      clearSelection()
      expect(suppressed.style.userSelect).toBe('none')
    })

    it('keeps the lift while the selection is still inside the region', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      document.dispatchEvent(new Event('selectionchange'))
      expect(suppressed.style.userSelect).toBe('text')
    })
  })

  describe('the mouse events a tap synthesizes', () => {
    function mousedown(): boolean {
      return !para.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, cancelable: true }))
    }

    it('refuses the default action of the one that follows a selection', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      // Unrefused, this collapses the selection at the caret a frame after the
      // gesture set it, and its own default action is the engine's word select.
      expect(mousedown()).toBe(true)
    })

    it('refuses only the first one', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(mousedown()).toBe(true)
      expect(mousedown()).toBe(false)
    })

    it('stops refusing once the grace window passes with no mousedown', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      vi.advanceTimersByTime(2000)
      expect(mousedown()).toBe(false)
    })

    it('refuses nothing when no selection was made', () => {
      tap(BROWN + 2)
      expect(mousedown()).toBe(false)
    })
  })

  /**
   * The mouse's third click.
   *
   * jsdom has no native triple-click, so these cases can show only what the
   * gesture does and whether it refuses the default. What the default would
   * select instead -- the row's footer, past the paragraph -- is in the E2E
   * spec that drives a real engine.
   */
  describe('a mouse triple-click', () => {
    let next: HTMLParagraphElement

    beforeEach(() => {
      next = document.createElement('p')
      next.textContent = 'the next paragraph'
      root.append(next)
    })

    interface ClickOpts {
      on?: Element
      button?: number
    }

    /**
     * Dispatch a mouse press the way an engine numbers it, and return its `mousedown`. A real mouse
     * press starts with a `pointerdown` of the mouse.
     */
    function mouseDown(detail: number, opts: ClickOpts = {}): MouseEvent {
      ;(opts.on ?? para).dispatchEvent(pointerEvent('pointerdown', { pointerType: 'mouse', x: BROWN + 2, y: 0 }))
      const event = new MouseEvent('mousedown', {
        bubbles: true,
        cancelable: true,
        composed: true,
        detail,
        button: opts.button ?? 0,
        clientX: BROWN + 2,
        clientY: 0,
      })
      ;(opts.on ?? para).dispatchEvent(event)
      return event
    }

    it('selects the paragraph and nothing past it', () => {
      const third = mouseDown(3)
      expect(third.defaultPrevented).toBe(true)
      expect(selected()).toBe(PARAGRAPH)
      expect(onSelect).toHaveBeenCalledWith('paragraph')
    })

    // An engine keeps counting while the clicks keep coming, and holds its
    // paragraph selection for each count past three.
    it('keeps the paragraph on a fourth click', () => {
      mouseDown(3)
      const fourth = mouseDown(4)
      expect(fourth.defaultPrevented).toBe(true)
      expect(selected()).toBe(PARAGRAPH)
    })

    it('leaves the first two clicks to the browser', () => {
      expect(mouseDown(1).defaultPrevented).toBe(false)
      expect(mouseDown(2).defaultPrevented).toBe(false)
      expect(selected()).toBe('')
      expect(onSelect).not.toHaveBeenCalled()
    })

    it('leaves a triple-click of another button alone', () => {
      expect(mouseDown(3, { button: 2 }).defaultPrevented).toBe(false)
      expect(selected()).toBe('')
    })

    it('leaves a triple-click on embedded UI alone', () => {
      const button = document.createElement('button')
      button.textContent = 'Retry'
      root.append(button)
      expect(mouseDown(3, { on: button }).defaultPrevented).toBe(false)
      expect(selected()).toBe('')
    })

    it('leaves a triple-click outside the region alone', () => {
      const outside = document.createElement('p')
      outside.textContent = 'somewhere else'
      document.body.append(outside)
      expect(mouseDown(3, { on: outside }).defaultPrevented).toBe(false)
      expect(selected()).toBe('')
    })

    it('leaves a triple-click that another handler already refused', () => {
      const refuse = (e: Event) => e.preventDefault()
      document.addEventListener('mousedown', refuse, true)
      try {
        mouseDown(3)
        expect(selected()).toBe('')
        expect(onSelect).not.toHaveBeenCalled()
      }
      finally {
        document.removeEventListener('mousedown', refuse, true)
      }
    })

    // Refusing the default with nothing to put in its place would leave the
    // click selecting nothing at all.
    it('leaves the triple-click to the browser where the platform reports no caret', () => {
      Reflect.deleteProperty(document, 'caretPositionFromPoint')
      expect(mouseDown(3).defaultPrevented).toBe(false)
    })

    // The guard a touch selection arms eats the next `mousedown`. A mouse press
    // after a triple-click is a real press, and it must still place its caret.
    it('refuses nothing after the triple-click', () => {
      mouseDown(3)
      expect(mouseDown(1).defaultPrevented).toBe(false)
    })

    // Chromium synthesizes a `mousedown` for a touch, and numbers it with the taps
    // before it: a long press after a double tap arrives as a third click. The
    // press was a touch, so it is no mouse triple-click.
    it('ignores the mousedown that a touch synthesizes', () => {
      tap(BROWN + 2)
      tap(BROWN + 2)
      expect(selected()).toBe('brown')
      para.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      clock += motion.longPress + 100
      para.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: BROWN + 2, y: 0 }))
      vi.advanceTimersByTime(2000)
      const synthesized = new MouseEvent('mousedown', {
        bubbles: true,
        cancelable: true,
        detail: 3,
        clientX: BROWN + 2,
      })
      para.dispatchEvent(synthesized)
      expect(synthesized.defaultPrevented).toBe(false)
      expect(selected()).toBe('brown')
    })

    it('stops once detached', () => {
      detach()
      detach = () => {}
      expect(mouseDown(3).defaultPrevented).toBe(false)
      expect(selected()).toBe('')
    })
  })

  it('stops selecting once detached', () => {
    detach()
    detach = () => {}
    tap(BROWN + 2)
    tap(BROWN + 2)
    expect(selected()).toBe('')
  })

  describe('open Shadow DOM targets', () => {
    function composedTouchTap(target: Element, x: number) {
      const init: PointerEventInit = {
        pointerType: 'touch',
        pointerId: 1,
        isPrimary: true,
        button: 0,
        clientX: x,
        clientY: 0,
        bubbles: true,
        cancelable: true,
        composed: true,
      }
      target.dispatchEvent(new PointerEvent('pointerdown', init))
      target.dispatchEvent(new PointerEvent('pointerup', init))
    }

    function mountPierreShadow(): {
      host: HTMLElement
      shadow: ShadowRoot
      lineEl: HTMLElement
      lineText: Text
      expandBtn: HTMLElement
      separatorContent: HTMLElement
    } {
      const host = document.createElement('diffs-container')
      const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
      shadow.innerHTML = '<style>.line { display: block; white-space: pre; }</style>'
        + '<pre data-diff><code data-code><div data-content>'
        + '<div class="line" data-line>const hello_world = 42</div>'
        + '<div data-separator="line-info">'
        + '<div data-expand-button><span>+</span></div>'
        + '<div data-separator-content><span>9 unmodified lines</span></div>'
        + '</div>'
        + '</div></code></pre>'
      root.append(host)
      const lineEl = shadow.querySelector('[data-line]') as HTMLElement
      return {
        host,
        shadow,
        lineEl,
        lineText: lineEl.firstChild as Text,
        expandBtn: shadow.querySelector('[data-expand-button]') as HTMLElement,
        separatorContent: shadow.querySelector('[data-separator-content]') as HTMLElement,
      }
    }

    it('selects a word inside an open ShadowRoot via caretPositionFromPoint shadowRoots and setBaseAndExtent', () => {
      const style = document.createElement('style')
      style.textContent = '.suppressed { user-select: none; }'
      document.head.append(style)
      root.classList.add('suppressed')

      const { shadow, lineEl, lineText } = mountPierreShadow()
      const caretSpy = vi.fn((x: number, _y: number, opts?: { shadowRoots?: ShadowRoot[] }) => {
        expect(opts?.shadowRoots).toContain(shadow)
        return {
          offsetNode: lineText,
          offset: Math.max(0, Math.min(Math.round(x), lineText.data.length)),
          getClientRect: () => null,
        }
      })
      document.caretPositionFromPoint = caretSpy as unknown as typeof document.caretPositionFromPoint

      const setBaseAndExtent = vi.fn()
      const addRange = vi.fn()
      vi.spyOn(window, 'getSelection').mockReturnValue({
        setBaseAndExtent,
        removeAllRanges: vi.fn(),
        addRange,
      } as unknown as Selection)

      const wordIndex = lineText.data.indexOf('hello_world') + 2
      composedTouchTap(lineEl, wordIndex)
      composedTouchTap(lineEl, wordIndex)

      expect(caretSpy).toHaveBeenCalled()
      expect(setBaseAndExtent).toHaveBeenCalledWith(
        lineText,
        lineText.data.indexOf('hello_world'),
        lineText,
        lineText.data.indexOf('hello_world') + 'hello_world'.length,
      )
      expect(addRange).not.toHaveBeenCalled()
      // Lift crossed ShadowRoot -> host -> light-DOM root.
      expect(root.style.userSelect).toBe('text')
      expect(onSelect).toHaveBeenCalledWith('word')
    })

    it('ignores taps on Pierre expand buttons and separator content inside open ShadowRoot', () => {
      const { expandBtn, separatorContent, lineEl, lineText } = mountPierreShadow()
      layoutOver(lineText)

      const setBaseAndExtent = vi.fn()
      vi.spyOn(window, 'getSelection').mockReturnValue({
        setBaseAndExtent,
        removeAllRanges: vi.fn(),
        addRange: vi.fn(),
      } as unknown as Selection)

      composedTouchTap(expandBtn.firstElementChild as Element, 8)
      composedTouchTap(expandBtn.firstElementChild as Element, 8)
      composedTouchTap(separatorContent.firstElementChild as Element, 8)
      composedTouchTap(separatorContent.firstElementChild as Element, 8)

      expect(setBaseAndExtent).not.toHaveBeenCalled()
      expect(onSelect).not.toHaveBeenCalled()

      // Control: a composed double-tap on the sibling code line still selects.
      const wordIndex = lineText.data.indexOf('hello_world') + 2
      composedTouchTap(lineEl, wordIndex)
      composedTouchTap(lineEl, wordIndex)
      expect(setBaseAndExtent).toHaveBeenCalledOnce()
    })

    it('ignores taps on Pierre gutter and no-newline chrome inside open ShadowRoot without lifting user-select', () => {
      const style = document.createElement('style')
      style.textContent = '.suppressed { user-select: none; }'
      document.head.append(style)
      root.classList.add('suppressed')

      const host = document.createElement('diffs-container')
      const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
      shadow.innerHTML = '<pre data-diff><code data-code>'
        + '<div data-gutter><div data-column-number><span data-line-number-content>42</span></div></div>'
        + '<div data-content><div data-line>const x = 1</div><div data-no-newline>No newline at end of file</div></div>'
        + '</code></pre>'
      root.append(host)

      const gutterSpan = shadow.querySelector('[data-line-number-content]') as HTMLElement
      const noNewlineEl = shadow.querySelector('[data-no-newline]') as HTMLElement
      const gutterText = gutterSpan.firstChild as Text
      layoutOver(gutterText)

      const setBaseAndExtent = vi.fn()
      vi.spyOn(window, 'getSelection').mockReturnValue({
        setBaseAndExtent,
        removeAllRanges: vi.fn(),
        addRange: vi.fn(),
      } as unknown as Selection)

      composedTouchTap(gutterSpan, 1)
      composedTouchTap(gutterSpan, 1)
      composedTouchTap(noNewlineEl, 1)
      composedTouchTap(noNewlineEl, 1)

      expect(setBaseAndExtent).not.toHaveBeenCalled()
      expect(onSelect).not.toHaveBeenCalled()
      expect(root.style.userSelect).toBe('')
    })

    it('falls back to Shadow DOM text rects when caretPositionFromPoint is absent (WebKit < 26.2)', () => {
      const host = document.createElement('diffs-container')
      const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
      shadow.innerHTML = '<style>.line { display: block; white-space: pre; }</style>'
        + '<pre data-diff><code data-code><div data-content>'
        + '<div class="line" data-line><span>const </span><span>hello_world</span><span> = 42</span></div>'
        + '</div></code></pre>'
      root.append(host)

      const spans = Array.from(shadow.querySelectorAll('[data-line] > span')) as HTMLElement[]
      const t0 = spans[0]!.firstChild as Text // "const " (cols 0..5, y=0..16)
      const t1 = spans[1]!.firstChild as Text // "hello_world" (cols 6..16, y=0..16)
      const t2 = spans[2]!.firstChild as Text // " = 42" (wrapped to second visual line y=20..36, cols 0..4)

      const charCoords = new Map<Text, { baseX: number, y: number }>([
        [
          t0,
          { baseX: 0, y: 0 },
        ],
        [
          t1,
          { baseX: 60, y: 0 },
        ],
        [
          t2,
          { baseX: 0, y: 20 },
        ],
      ])
      const charWidth = 10
      const lineHeight = 16

      // Simulate WebKit < 26.2: no caretPositionFromPoint, and caretRangeFromPoint
      // clamps to the shadow host instead of piercing ShadowRoot.
      delete (document as unknown as Record<string, unknown>).caretPositionFromPoint
      document.caretRangeFromPoint = vi.fn(() => {
        const range = document.createRange()
        range.setStart(host, 0)
        range.collapse(true)
        return range
      })

      const origGetClientRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
      Object.defineProperty(Range.prototype, 'getClientRects', {
        configurable: true,
        writable: true,
        value(this: Range) {
          if (this.startContainer !== this.endContainer || this.startContainer.nodeType !== Node.TEXT_NODE)
            return [] as unknown as DOMRectList
          const coords = charCoords.get(this.startContainer as Text)
          if (!coords || this.endOffset <= this.startOffset)
            return [] as unknown as DOMRectList
          const left = coords.baseX + this.startOffset * charWidth
          const width = (this.endOffset - this.startOffset) * charWidth
          const rect = {
            left,
            right: left + width,
            top: coords.y,
            bottom: coords.y + lineHeight,
            width,
            height: lineHeight,
            x: left,
            y: coords.y,
            toJSON: () => ({}),
          } as DOMRect
          return [rect] as unknown as DOMRectList
        },
      })

      try {
        const setBaseAndExtent = vi.fn()
        vi.spyOn(window, 'getSelection').mockReturnValue({
          setBaseAndExtent,
          removeAllRanges: vi.fn(),
          addRange: vi.fn(),
        } as unknown as Selection)

        const tapAt = (target: Element, clientX: number, clientY: number) => {
          const init: PointerEventInit = {
            pointerType: 'touch',
            pointerId: 1,
            isPrimary: true,
            button: 0,
            clientX,
            clientY,
            bubbles: true,
            cancelable: true,
            composed: true,
          }
          target.dispatchEvent(new PointerEvent('pointerdown', init))
          target.dispatchEvent(new PointerEvent('pointerup', init))
        }

        // Double-tap on "hello_world" (x=85 falls inside character index 2 of t1).
        tapAt(spans[1]!, 85, 8)
        tapAt(spans[1]!, 85, 8)
        expect(setBaseAndExtent).toHaveBeenLastCalledWith(t1, 0, t1, t1.data.length)
        expect(onSelect).toHaveBeenLastCalledWith('word')

        // Third tap extends to the full logical line across spans, including wrapped t2.
        tapAt(spans[1]!, 85, 8)
        expect(setBaseAndExtent).toHaveBeenLastCalledWith(t0, 0, t2, t2.data.length)
        expect(onSelect).toHaveBeenLastCalledWith('paragraph')

        // Double-tap on the wrapped second visual line selects "42".
        vi.advanceTimersByTime(600)
        tapAt(spans[2]!, 35, 28)
        tapAt(spans[2]!, 35, 28)
        expect(setBaseAndExtent).toHaveBeenLastCalledWith(t2, 3, t2, 5)
      }
      finally {
        if (origGetClientRects)
          Object.defineProperty(Range.prototype, 'getClientRects', origGetClientRects)
        else
          delete (Range.prototype as unknown as Record<string, unknown>).getClientRects
      }
    })
  })
})
