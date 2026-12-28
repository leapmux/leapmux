import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  createTabTapController,
  DOUBLE_TAP_DELAY_MS,
  DOUBLE_TAP_RADIUS_PX,
  TAP_MAX_MS,
  TAP_SLOP_PX,
  TOUCH_DOUBLE_TAP_MS,
} from './tabDoubleTap'

function makePointer(
  type: 'pointerdown' | 'pointermove' | 'pointerup' | 'pointercancel',
  init: Partial<PointerEventInit> & { target?: EventTarget } = {},
): PointerEvent {
  const event = new PointerEvent(type, {
    bubbles: true,
    cancelable: true,
    isPrimary: true,
    button: 0,
    pointerId: 1,
    pointerType: 'touch',
    clientX: 100,
    clientY: 40,
    ...init,
  })
  if (init.target)
    Object.defineProperty(event, 'target', { value: init.target })
  return event
}

function makeClick(detail = 1, init: Partial<MouseEventInit> = {}): MouseEvent {
  return new MouseEvent('click', {
    bubbles: true,
    cancelable: true,
    detail,
    clientX: 100,
    clientY: 40,
    ...init,
  })
}

function makeDblClick(): MouseEvent {
  return new MouseEvent('dblclick', {
    bubbles: true,
    cancelable: true,
    detail: 2,
    clientX: 100,
    clientY: 40,
  })
}

describe('createTabTapController', () => {
  afterEach(() => {
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  describe('non-deferred surfaces (desktop strip and desktop sidebar)', () => {
    it('activates immediately on a single touch tap and triggers rename on a touch double-tap without dblclick', () => {
      let clock = 1000
      const ctrl = createTabTapController({ now: () => clock })
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      // Tap 1
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1, clientX: 100, clientY: 40 }), 'a')
      clock += 50
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1, clientX: 101, clientY: 40 }), 'a')
      clock += 2
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        deferSingleTap: false,
        activate,
        onDoubleTap,
      })

      expect(activate).toHaveBeenCalledOnce()
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Tap 2 within TOUCH_DOUBLE_TAP_MS and DOUBLE_TAP_RADIUS_PX
      clock += 160
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2, clientX: 108, clientY: 44 }), 'a')
      clock += 50
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2, clientX: 108, clientY: 44 }), 'a')
      clock += 2
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        deferSingleTap: false,
        activate,
        onDoubleTap,
      })

      expect(activate).toHaveBeenCalledOnce()
      expect(onDoubleTap).toHaveBeenCalledTimes(1)

      // A trailing browser dblclick on the same row is suppressed without bubbling.
      const dbl = makeDblClick()
      const stopSpy = vi.spyOn(dbl, 'stopPropagation')
      ctrl.onRowDblClick(dbl, { key: 'a', canRename: true, onDoubleTap })
      expect(stopSpy).toHaveBeenCalledOnce()
      expect(onDoubleTap).toHaveBeenCalledOnce()

      ctrl.dispose()
    })

    it('rejects touch double-taps that exceed the time window, distance radius, slop, or long-press duration', () => {
      let clock = 1000
      const ctrl = createTabTapController({ now: () => clock })
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      const tap = (key: string, opts: {
        pointerId: number
        x?: number
        y?: number
        holdMs?: number
        moveX?: number
      }) => {
        const x = opts.x ?? 100
        const y = opts.y ?? 40
        ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: opts.pointerId, clientX: x, clientY: y }), key)
        if (opts.moveX !== undefined)
          ctrl.onRowPointerMove(makePointer('pointermove', { pointerId: opts.pointerId, clientX: opts.moveX, clientY: y }))
        clock += opts.holdMs ?? 40
        ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: opts.pointerId, clientX: opts.moveX ?? x, clientY: y }), key)
        clock += 2
        ctrl.onRowClick(makeClick(1), {
          key,
          canRename: true,
          deferSingleTap: false,
          activate,
          onDoubleTap,
        })
      }

      // Too slow (> TOUCH_DOUBLE_TAP_MS)
      tap('a', { pointerId: 1 })
      clock += TOUCH_DOUBLE_TAP_MS + 10
      tap('a', { pointerId: 2 })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Too far (> DOUBLE_TAP_RADIUS_PX)
      clock += 500
      tap('a', { pointerId: 3, x: 100 })
      clock += 100
      tap('a', { pointerId: 4, x: 100 + DOUBLE_TAP_RADIUS_PX + 5 })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Second press drifted past TAP_SLOP_PX
      clock += 500
      tap('a', { pointerId: 5, x: 100 })
      clock += 100
      tap('a', { pointerId: 6, x: 100, moveX: 100 + TAP_SLOP_PX + 2 })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // First press held past TAP_MAX_MS (long press)
      clock += 500
      tap('a', { pointerId: 7, holdMs: TAP_MAX_MS + 20 })
      clock += 100
      tap('a', { pointerId: 8 })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Two different rows
      clock += 500
      tap('a', { pointerId: 9 })
      clock += 100
      tap('b', { pointerId: 10 })
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })

    it('triggers rename on mouse double-click and blocks cross-tab or post-close synthetic dblclick', () => {
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      // Cross-tab rapid clicks: alpha then beta -> dblclick on beta must be ignored.
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, deferSingleTap: false, activate, onDoubleTap })
      ctrl.onRowClick(makeClick(2), { key: 'b', canRename: true, deferSingleTap: false, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Same-tab second click + dblclick renames.
      ctrl.onRowClick(makeClick(2), { key: 'b', canRename: true, deferSingleTap: false, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledTimes(1)

      // Close button click sliding neighbor under pointer blocks dblclick on neighbor.
      ctrl.recordExternalClick('__close__')
      ctrl.onRowClick(makeClick(2), { key: 'a', canRename: true, deferSingleTap: false, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledOnce()

      ctrl.dispose()
    })
  })

  describe('deferred surfaces (mobile sidebar drawer and mobile tab sheet)', () => {
    it('defers single-tap activation on renamable rows until DOUBLE_TAP_DELAY_MS elapses', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      document.body.appendChild(row)

      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1, target: row }), 'a')
      vi.advanceTimersByTime(40)
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1, target: row }), 'a')
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        deferSingleTap: true,
        rowEl: row,
        activate,
        onDoubleTap,
      })

      expect(activate).not.toHaveBeenCalled()
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS - 1)
      expect(activate).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1)
      expect(activate).toHaveBeenCalledOnce()
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })

    it('cancels deferred activation on second tap pointerdown and opens rename on tap 2 click even if tap 2 lifts past the delay', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      document.body.appendChild(row)

      // Tap 1
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1, target: row }), 'a')
      vi.advanceTimersByTime(40)
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1, target: row }), 'a')
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        deferSingleTap: true,
        rowEl: row,
        activate,
        onDoubleTap,
      })

      // Tap 2 starts at +200ms (inside 250ms), and lifts at +290ms (past 250ms).
      vi.advanceTimersByTime(200)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2, target: row }), 'a')
      vi.advanceTimersByTime(90)
      // Pending single-tap timer must NOT have fired while finger 2 was down.
      expect(activate).not.toHaveBeenCalled()

      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2, target: row }), 'a')
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        deferSingleTap: true,
        rowEl: row,
        activate,
        onDoubleTap,
      })

      expect(activate).not.toHaveBeenCalled()
      expect(onDoubleTap).toHaveBeenCalledTimes(1)

      // Advancing further never triggers a stale switch.
      vi.advanceTimersByTime(1000)
      expect(activate).not.toHaveBeenCalled()

      ctrl.dispose()
    })

    it('activates immediately for non-renamable rows and keyboard or programmatic clicks', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      document.body.appendChild(row)

      // Non-renamable row (e.g. file tab) activates immediately on touch tap.
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1, target: row }), 'file:f1')
      vi.advanceTimersByTime(40)
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1, target: row }), 'file:f1')
      ctrl.onRowClick(makeClick(1), {
        key: 'file:f1',
        canRename: false,
        deferSingleTap: true,
        rowEl: row,
        activate,
        onDoubleTap,
      })
      expect(activate).toHaveBeenCalledTimes(1)

      // Keyboard Enter/Space produces click with detail === 0 and no pointerup.
      ctrl.onRowClick(makeClick(0), {
        key: 'agent:a1',
        canRename: true,
        deferSingleTap: true,
        rowEl: row,
        activate,
        onDoubleTap,
      })
      expect(activate).toHaveBeenCalledTimes(2)
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })

    it('cancels pending activation when another row, an outside element, an embedded control, Escape, or a long press interrupts', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activateA = vi.fn()
      const activateB = vi.fn()
      const onDoubleTap = vi.fn()
      const rowA = document.createElement('div')
      const closeBtn = document.createElement('button')
      rowA.appendChild(closeBtn)
      const rowB = document.createElement('div')
      const outside = document.createElement('div')
      document.body.append(rowA, rowB, outside)

      const tapA = (id: number) => {
        ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: id, target: rowA }), 'a')
        vi.advanceTimersByTime(30)
        ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: id, target: rowA }), 'a')
        ctrl.onRowClick(makeClick(1), {
          key: 'a',
          canRename: true,
          deferSingleTap: true,
          rowEl: rowA,
          activate: activateA,
          onDoubleTap,
        })
      }

      // 1. Tapping row B cancels row A's pending switch.
      tapA(1)
      vi.advanceTimersByTime(100)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2, target: rowB }), 'b')
      vi.advanceTimersByTime(30)
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2, target: rowB }), 'b')
      ctrl.onRowClick(makeClick(1), {
        key: 'b',
        canRename: true,
        deferSingleTap: true,
        rowEl: rowB,
        activate: activateB,
        onDoubleTap,
      })
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS)
      expect(activateA).not.toHaveBeenCalled()
      expect(activateB).toHaveBeenCalledOnce()

      // 2. Pressing outside cancels pending switch.
      tapA(3)
      outside.dispatchEvent(makePointer('pointerdown', { pointerId: 4 }))
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activateA).not.toHaveBeenCalled()

      // 3. Pressing an embedded button inside the pending row cancels pending switch.
      tapA(5)
      closeBtn.dispatchEvent(makePointer('pointerdown', { pointerId: 6 }))
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activateA).not.toHaveBeenCalled()

      // 4. Pressing Escape cancels pending switch.
      tapA(7)
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activateA).not.toHaveBeenCalled()

      // 5. Second press turning into a long-press cancels pending switch without renaming.
      tapA(8)
      vi.advanceTimersByTime(100)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 9, target: rowA }), 'a')
      vi.advanceTimersByTime(TAP_MAX_MS + 50)
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 9, target: rowA }), 'a')
      expect(activateA).not.toHaveBeenCalled()
      expect(onDoubleTap).not.toHaveBeenCalled()

      // 6. Pointercancel during the second press clears the gesture without activating or renaming.
      tapA(10)
      vi.advanceTimersByTime(80)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 11, target: rowA }), 'a')
      ctrl.onRowPointerCancel(makePointer('pointercancel', { pointerId: 11, target: rowA }))
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activateA).not.toHaveBeenCalled()
      expect(onDoubleTap).not.toHaveBeenCalled()

      // 7. Dispose cancels any pending timer cleanly.
      tapA(12)
      ctrl.dispose()
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activateA).not.toHaveBeenCalled()
    })

    it('handles mouse double-click, synthetic detail clicks, far touch taps, primary row body buttons, and secondary clicks', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      const bodyButton = document.createElement('button')
      bodyButton.dataset.dragRowBody = ''
      const innerClose = document.createElement('button')
      row.append(bodyButton, innerClose)
      document.body.appendChild(row)

      // Mouse double-click on a primary row body button (`data-drag-row-body`) triggers rename without switching.
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerType: 'mouse', pointerId: 1, clientX: 50, target: bodyButton }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerType: 'mouse', pointerId: 1, clientX: 50, target: bodyButton }), 'a')
      ctrl.onRowClick(makeClick(1, { clientX: 50 }), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      vi.advanceTimersByTime(80)
      // Mouse Click 2 pairs on the same row even outside touch radius.
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerType: 'mouse', pointerId: 1, clientX: 120, target: bodyButton }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerType: 'mouse', pointerId: 1, clientX: 120, target: bodyButton }), 'a')
      ctrl.onRowClick(makeClick(2, { clientX: 120 }), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      expect(activate).not.toHaveBeenCalled()
      expect(onDoubleTap).toHaveBeenCalledTimes(1)

      // Secondary-button pointerdown is ignored and does not cancel an unrelated pending tap.
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      ctrl.onRowPointerDown(makePointer('pointerdown', { button: 2, pointerType: 'mouse', target: row }), 'a')
      // Synthetic second click (without pointer events) pairs with the pending deferred click and renames.
      ctrl.onRowClick(makeClick(2), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      expect(activate).not.toHaveBeenCalled()
      expect(onDoubleTap).toHaveBeenCalledTimes(2)

      // Touch Tap 2 on the same row but farther than DOUBLE_TAP_RADIUS_PX cancels Tap 1 and does NOT rename.
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2, clientX: 20, target: row }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2, clientX: 20, target: row }), 'a')
      ctrl.onRowClick(makeClick(1, { clientX: 20 }), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      vi.advanceTimersByTime(80)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 3, clientX: 20 + DOUBLE_TAP_RADIUS_PX + 10, target: row }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 3, clientX: 20 + DOUBLE_TAP_RADIUS_PX + 10, target: row }), 'a')
      ctrl.onRowClick(makeClick(1, { clientX: 20 + DOUBLE_TAP_RADIUS_PX + 10 }), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledTimes(2)
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS)
      expect(activate).toHaveBeenCalledTimes(1)

      // Pressing an embedded button directly on onRowPointerDown cancels pending without starting an active press.
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 4, target: innerClose }), 'a')
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activate).toHaveBeenCalledTimes(1)

      // If a row becomes non-renamable between Tap 1 and Tap 2, Tap 2 falls back to activate().
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 5, clientX: 40, target: row }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 5, clientX: 40, target: row }), 'a')
      ctrl.onRowClick(makeClick(1, { clientX: 40 }), { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      vi.advanceTimersByTime(60)
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 6, clientX: 40, target: row }), 'a')
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 6, clientX: 40, target: row }), 'a')
      ctrl.onRowClick(makeClick(1, { clientX: 40 }), { key: 'a', canRename: false, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(2)
      expect(onDoubleTap).toHaveBeenCalledTimes(2)

      ctrl.dispose()
    })

    it('ignores clicks and double-clicks targeting embedded row controls and blocks row-then-control dblclick', () => {
      vi.useFakeTimers()
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      const dragHandle = document.createElement('span')
      dragHandle.dataset.dragHandle = ''
      const menuButton = document.createElement('button')
      row.append(dragHandle, menuButton)
      document.body.appendChild(row)

      // Clicking or double-clicking a drag handle inside the row must neither activate nor rename.
      const handleClick = makeClick(1)
      Object.defineProperty(handleClick, 'target', { value: dragHandle })
      ctrl.onRowClick(handleClick, { key: 'a', canRename: true, deferSingleTap: true, rowEl: row, activate, onDoubleTap })
      vi.advanceTimersByTime(DOUBLE_TAP_DELAY_MS + 50)
      expect(activate).not.toHaveBeenCalled()

      const handleDblClick = makeClick(2)
      Object.defineProperty(handleDblClick, 'target', { value: dragHandle })
      ctrl.onRowDblClick(handleDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Double-clicking an embedded menu trigger button must not bubble into inline rename.
      const menuDblClick = makeClick(2)
      Object.defineProperty(menuDblClick, 'target', { value: menuButton })
      ctrl.onRowDblClick(menuDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Clicking row 'a' then rapidly clicking an external control (shifting prevClickKey='a',
      // lastClickKey='__disclosure__') must NOT allow a synthesized dblclick on 'a' to rename.
      const rowClick = makeClick(1)
      Object.defineProperty(rowClick, 'target', { value: row })
      ctrl.onRowClick(rowClick, { key: 'a', canRename: true, deferSingleTap: false, rowEl: row, activate, onDoubleTap })
      ctrl.recordExternalClick('__disclosure__')
      const rowDblClick = makeClick(2)
      Object.defineProperty(rowDblClick, 'target', { value: row })
      ctrl.onRowDblClick(rowDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })
  })
})
