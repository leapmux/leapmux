import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { createScrollInputActivity } from './chatScrollInputActivity'

/** The disposers of the roots of the test, so that a failed test leaves no window listener. */
const disposers: (() => void)[] = []

/** A tracker inside a reactive root, which adds its window listeners at the mount. */
function mountActivity() {
  const onInputStarted = vi.fn()
  const loadAtEdge = vi.fn(() => false)
  const onInputEnded = vi.fn()
  let dispose!: () => void
  const activity = createRoot((d) => {
    dispose = d
    return createScrollInputActivity({
      onInputStarted,
      loadAtEdge,
      getList: () => document.body,
      onInputEnded,
    })
  })
  disposers.push(dispose)
  return {
    activity,
    onInputStarted,
    loadAtEdge,
    onInputEnded,
    dispose,
  }
}

afterEach(() => {
  for (const dispose of disposers.splice(0))
    dispose()
})

/** A `pointerdown` of the list. */
function pointerDown(pointerId: number, init: { isPrimary?: boolean, pointerType?: string } = {}): PointerEvent {
  return new PointerEvent('pointerdown', {
    pointerId,
    buttons: 1,
    isPrimary: init.isPrimary ?? true,
    pointerType: init.pointerType ?? 'mouse',
  })
}

/** Dispatch `event` from the document body, so it reaches the capture listeners of the window. */
function fromBody(event: Event): void {
  document.body.dispatchEvent(event)
}

/** A touch event whose `touches` list holds the fingers at `points`. */
function touchesAt(...points: [x: number, y: number][]): TouchEvent {
  return {
    touches: points.map(([clientX, clientY]) => ({ clientX, clientY })),
  } as unknown as TouchEvent
}

describe('createScrollInputActivity', () => {
  it('starts with no input down', () => {
    const { activity } = mountActivity()
    expect(activity.isActive()).toBe(false)
  })

  describe('pointers', () => {
    it.each([
      'pointerup',
      'pointercancel',
      'lostpointercapture',
      'blur',
    ])('retires the right drag once after %s', (end) => {
      const { activity, onInputStarted, loadAtEdge, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'pen' }))
      activity.onPointerDown(pointerDown(2))
      expect(onInputStarted).toHaveBeenCalledOnce()
      fromBody(new PointerEvent('pointerup', { pointerId: 3, bubbles: true }))
      fromBody(new PointerEvent('lostpointercapture', { pointerId: 1, buttons: 1, bubbles: true }))
      const move = (clientY: number) => activity.onPointerMove(new PointerEvent('pointermove', {
        pointerId: 1,
        pointerType: 'pen',
        buttons: 1,
        clientY,
      }))
      move(20)
      expect(loadAtEdge).toHaveBeenCalledOnce()
      if (end !== 'blur') {
        fromBody(new PointerEvent(end, { pointerId: 1, buttons: 0, bubbles: true }))
        move(40)
        expect(loadAtEdge).toHaveBeenCalledOnce()
        fromBody(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
        expect(activity.isActive()).toBe(true)
        expect(onInputEnded).not.toHaveBeenCalled()
      }
      window.dispatchEvent(new FocusEvent('blur'))
      move(60)
      expect(loadAtEdge).toHaveBeenCalledOnce()
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('replaces a stale primary without a synthetic release', () => {
      const { activity, onInputStarted, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      activity.onPointerDown(pointerDown(2, { isPrimary: false }))
      activity.onPointerDown(pointerDown(3))
      expect(onInputStarted).toHaveBeenCalledTimes(2)
      expect(onInputEnded).not.toHaveBeenCalled()
      fromBody(new PointerEvent('pointerup', { pointerId: 3 }))
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('replaces only pointers of the same type as the new primary', () => {
      const { activity, onInputStarted, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'pen' }))
      activity.onPointerDown(pointerDown(2))
      activity.onPointerDown(pointerDown(3, { pointerType: 'touch' }))
      activity.onPointerDown(pointerDown(4, { pointerType: 'pen' }))
      expect(onInputStarted).toHaveBeenCalledOnce()
      fromBody(new PointerEvent('pointerup', { pointerId: 4 }))
      fromBody(new MouseEvent('contextmenu'))
      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()
      fromBody(new PointerEvent('pointerup', { pointerId: 3 }))
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('ends a pointer at its release anywhere in the window', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      expect(activity.isActive()).toBe(true)

      fromBody(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('ends a pointer at pointercancel', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))

      fromBody(new PointerEvent('pointercancel', { pointerId: 1, bubbles: true }))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('ends the pointer in the capture phase, before a listener of the target', () => {
      const { activity } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      const target = document.createElement('div')
      document.body.append(target)
      let activeAtTarget: boolean | undefined
      target.addEventListener('pointerup', () => {
        activeAtTarget = activity.isActive()
      })

      target.dispatchEvent(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))

      expect(activeAtTarget).toBe(false)
      target.remove()
    })

    it('reports no end for the release of a pointer that it does not track', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))

      fromBody(new PointerEvent('pointerup', { pointerId: 2, bubbles: true }))

      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()
    })

    it('stays active while a second pointer stays down', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      activity.onPointerDown(pointerDown(2, { isPrimary: false, pointerType: 'touch' }))

      fromBody(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()

      fromBody(new PointerEvent('pointerup', { pointerId: 2, bubbles: true }))
      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('drops a pointer whose release did not arrive when a primary pointer goes down', () => {
      const { activity } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      activity.onPointerDown(pointerDown(3))

      fromBody(new PointerEvent('pointerup', { pointerId: 3, bubbles: true }))

      expect(activity.isActive()).toBe(false)
    })

    it('ends a missed pen release only on hover of that pen', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'pen' }))
      const hover = (pointerId: number) => activity.onPointerMove(new PointerEvent('pointermove', {
        pointerId,
        pointerType: 'pen',
        buttons: 0,
      }))
      hover(2)
      expect(activity.isActive()).toBe(true)
      hover(1)
      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('ends a mouse at contextmenu', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'mouse' }))

      fromBody(new MouseEvent('contextmenu', { bubbles: true }))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('keeps a touch or a pen down at contextmenu, as a long press opens the menu', () => {
      for (const pointerType of ['touch', 'pen']) {
        const { activity, onInputEnded } = mountActivity()
        activity.onPointerDown(pointerDown(1, { pointerType }))

        fromBody(new MouseEvent('contextmenu', { bubbles: true }))

        expect(activity.isActive()).toBe(true)
        expect(onInputEnded).not.toHaveBeenCalled()
      }
    })

    it('ends a pointer whose capture ends with no button down', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'pen' }))

      fromBody(new PointerEvent('lostpointercapture', { pointerId: 1, buttons: 0, bubbles: true }))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('keeps a pointer whose capture ends while a button stays down', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'pen' }))

      fromBody(new PointerEvent('lostpointercapture', { pointerId: 1, buttons: 1, bubbles: true }))

      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()
    })

    it('ends every pointer at a blur of the window', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1))
      activity.onPointerDown(pointerDown(2, { isPrimary: false, pointerType: 'touch' }))

      window.dispatchEvent(new FocusEvent('blur'))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('reports no end at a blur of the window with no input down', () => {
      const { activity, onInputEnded } = mountActivity()

      window.dispatchEvent(new FocusEvent('blur'))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).not.toHaveBeenCalled()
    })

    it('reports no end at a blur of the window while a finger stays down', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'touch' }))
      activity.onTouchStart(touchesAt([10, 10]))

      window.dispatchEvent(new FocusEvent('blur'))

      // The blur ends the pointer, and the touch list still holds the finger.
      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()
    })

    it('ends a pointer that went down twice at its one release', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(2, { isPrimary: false, pointerType: 'touch' }))
      activity.onPointerDown(pointerDown(2, { isPrimary: false, pointerType: 'touch' }))

      fromBody(new PointerEvent('pointerup', { pointerId: 2, bubbles: true }))

      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('removes its window listeners at the cleanup of its owner', () => {
      const { activity, onInputEnded, dispose } = mountActivity()
      activity.onPointerDown(pointerDown(1))

      dispose()
      fromBody(new PointerEvent('pointerup', { pointerId: 1, bubbles: true }))
      window.dispatchEvent(new FocusEvent('blur'))

      expect(onInputEnded).not.toHaveBeenCalled()
    })
  })

  describe('touches', () => {
    it.each([true, false])('starts once with paired events and pointer first %s', (pointerFirst) => {
      const { activity, onInputStarted } = mountActivity()
      const start = () => activity.onPointerDown(pointerDown(1, { pointerType: 'touch' }))
      if (pointerFirst)
        start()
      activity.onTouchStart(touchesAt([0, 0]))
      if (!pointerFirst)
        start()
      activity.onTouchStart(touchesAt([0, 0], [5, 10]))
      expect(onInputStarted).toHaveBeenCalledOnce()
    })

    it('tracks touches on different children until the last list finger lifts', () => {
      const { activity, onInputEnded } = mountActivity()
      const first = document.createElement('div')
      const second = document.createElement('div')
      document.body.append(first, second)
      const touches = (...targets: Element[]) => ({
        touches: targets.map(target => ({ target, clientX: 0, clientY: 0 })),
      }) as unknown as TouchEvent
      try {
        activity.onTouchStart(touches(first))
        activity.onTouchStart(touches(first, second))
        activity.onTouchEnd(touches(second))
        expect(activity.isActive()).toBe(true)
        expect(onInputEnded).not.toHaveBeenCalled()
        activity.onTouchEnd(touches(document.documentElement))
        expect(activity.isActive()).toBe(false)
        expect(onInputEnded).toHaveBeenCalledOnce()
      }
      finally {
        first.remove()
        second.remove()
      }
    })

    it('stays active until the last finger lifts', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10]))
      activity.onTouchStart(touchesAt([10, 10], [50, 50]))
      expect(activity.isActive()).toBe(true)

      activity.onTouchEnd(touchesAt([50, 50]))
      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()

      activity.onTouchEnd(touchesAt())
      expect(activity.isActive()).toBe(false)
      expect(onInputEnded).toHaveBeenCalledOnce()
    })

    it('reports no end while a pointer stays down', () => {
      const { activity, onInputEnded } = mountActivity()
      activity.onPointerDown(pointerDown(1, { pointerType: 'mouse' }))
      activity.onTouchStart(touchesAt([10, 10]))

      activity.onTouchEnd(touchesAt())

      expect(activity.isActive()).toBe(true)
      expect(onInputEnded).not.toHaveBeenCalled()
    })

    it('corrects a missed touch end at the next touch event', () => {
      const { activity, onInputStarted } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10]))
      // The end of that touch did not arrive. The next gesture lists one finger again, so
      // its end leaves no input down, where a counter would stay at one.
      activity.onTouchStart(touchesAt([20, 20]))
      expect(onInputStarted).toHaveBeenCalledTimes(2)
      activity.onTouchEnd(touchesAt())
      expect(activity.isActive()).toBe(false)
    })
  })

  describe('onTouchMove', () => {
    it('resets to the last point even after horizontal or small moves', () => {
      const { activity } = mountActivity()
      activity.onTouchStart(touchesAt([0, 0]))
      expect(activity.onTouchMove(touchesAt([0, 50]))).toBe(-1)
      activity.resetOrigin()
      expect(activity.onTouchMove(touchesAt([1, 50]))).toBe(0)
      expect(activity.onTouchMove(touchesAt([1, 58]))).toBe(0)
      expect(activity.onTouchMove(touchesAt([1, 59]))).toBe(-1)
      activity.resetOrigin()
      expect(activity.onTouchMove(touchesAt([40, 64]))).toBe(0)
      activity.resetOrigin()
      expect(activity.onTouchMove(touchesAt([40, 55]))).toBe(1)
      activity.onTouchEnd(touchesAt())
      activity.resetOrigin()
      expect(activity.onTouchMove(touchesAt([0, 0]))).toBe(0)
    })

    it('finds a drag of one finger past the slop', () => {
      const { activity } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10]))
      expect(activity.onTouchMove(touchesAt([10, 10 + PRESS_SLOP_PX]))).toBe(0)
      expect(activity.onTouchMove(touchesAt([10, 11 + PRESS_SLOP_PX]))).toBe(-1)
      expect(activity.onTouchMove(touchesAt([10, 9 - PRESS_SLOP_PX]))).toBe(1)
    })

    it('finds no drag for a swipe that travels farther sideways', () => {
      const { activity } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10]))
      expect(activity.onTouchMove(touchesAt([90, 30]))).toBe(0)
    })

    it('finds no drag for a diagonal travel of equal distances', () => {
      const { activity } = mountActivity()
      const travel = PRESS_SLOP_PX + 20
      activity.onTouchStart(touchesAt([10, 10]))
      expect(activity.onTouchMove(touchesAt([10 + travel, 10 + travel]))).toBe(0)
      expect(activity.onTouchMove(touchesAt([10 + travel, 11 + travel]))).toBe(-1)
    })

    it('finds no drag for two fingers', () => {
      const { activity } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10], [10, 200]))
      expect(activity.onTouchMove(touchesAt([10, 60], [10, 150]))).toBe(0)
    })

    it('finds no drag with no touch', () => {
      const { activity } = mountActivity()
      expect(activity.onTouchMove(touchesAt([10, 60]))).toBe(0)
    })

    it('measures from where the count of fingers last changed', () => {
      const { activity } = mountActivity()
      activity.onTouchStart(touchesAt([10, 10], [10, 200]))
      // One finger lifts at its place: the travel counts from the remaining finger.
      activity.onTouchEnd(touchesAt([10, 200]))
      expect(activity.onTouchMove(touchesAt([10, 200 + PRESS_SLOP_PX]))).toBe(0)
      expect(activity.onTouchMove(touchesAt([10, 201 + PRESS_SLOP_PX]))).toBe(-1)
    })
  })
})
