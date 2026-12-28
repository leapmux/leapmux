import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  bindTabRowTapHandlers,
  createTabTapController,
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

  describe('touch taps and double-taps', () => {
    it('activates immediately on a single touch tap with zero timer and triggers rename on a touch double-tap without dblclick', () => {
      let clock = 1000
      const ctrl = createTabTapController({ now: () => clock })
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      // Tap 1 activates synchronously with zero delay.
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1, clientX: 100, clientY: 40 }), 'a')
      clock += 50
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1, clientX: 101, clientY: 40 }), 'a')
      clock += 2
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
        activate,
        onDoubleTap,
      })

      expect(activate).toHaveBeenCalledOnce()
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Tap 2 within TOUCH_DOUBLE_TAP_MS and DOUBLE_TAP_RADIUS_PX triggers rename.
      clock += 160
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2, clientX: 108, clientY: 44 }), 'a')
      clock += 50
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2, clientX: 108, clientY: 44 }), 'a')
      clock += 2
      ctrl.onRowClick(makeClick(1), {
        key: 'a',
        canRename: true,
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

    it('falls back to activate when a row becomes non-renamable before the second touch tap', () => {
      let clock = 1000
      const ctrl = createTabTapController({ now: () => clock })
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 1 }), 'a')
      clock += 30
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 1 }), 'a')
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(1)

      clock += 60
      ctrl.onRowPointerDown(makePointer('pointerdown', { pointerId: 2 }), 'a')
      clock += 30
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerId: 2 }), 'a')
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: false, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(2)
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })
  })

  describe('fine-pointer pointerdown activation (desktop strip)', () => {
    it('activates once on fine-pointer pointerdown, skips duplicate click, and keeps dblclick rename working after switching tabs', () => {
      let clock = 1000
      const ctrl = createTabTapController({ now: () => clock })
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      document.body.appendChild(row)

      const pressMouse = (key: string, detail: number, pointerType: 'mouse' | 'pen' = 'mouse') => {
        ctrl.onRowPointerDown(
          makePointer('pointerdown', { pointerType, target: row }),
          key,
          { activateOnPointerDown: true, activate },
        )
        clock += 20
        ctrl.onRowPointerUp(makePointer('pointerup', { pointerType, target: row }), key)
        clock += 2
        ctrl.onRowClick(makeClick(detail), { key, canRename: true, activate, onDoubleTap })
      }

      // Click 1 on tab 'a' activates on pointerdown only once.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', target: row }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).toHaveBeenCalledTimes(1)
      clock += 20
      ctrl.onRowPointerUp(makePointer('pointerup', { pointerType: 'mouse', target: row }), 'a')
      clock += 2
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(1)

      // Pen press on tab 'b' activates immediately on pointerdown, then second press + dblclick opens rename.
      pressMouse('b', 1, 'pen')
      expect(activate).toHaveBeenCalledTimes(2)
      // Cross-tab rapid dblclick after switching from 'a' to 'b' is still blocked.
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Second click on 'b' followed by dblclick enters inline rename.
      pressMouse('b', 2, 'mouse')
      expect(activate).toHaveBeenCalledTimes(3)
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledOnce()

      ctrl.dispose()
    })

    it('skips pointerdown activation for touch presses, non-primary buttons, embedded controls, drag handles, and active rename', () => {
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      const dragHandle = document.createElement('span')
      dragHandle.dataset.dragHandle = ''
      const closeBtn = document.createElement('button')
      const bodyBtn = document.createElement('button')
      bodyBtn.dataset.dragRowBody = ''
      row.append(dragHandle, closeBtn, bodyBtn)
      document.body.appendChild(row)

      // Touch press does not activate on pointerdown (may pan horizontally).
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'touch', target: bodyBtn }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Secondary button (right-click) does not activate on pointerdown.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', button: 2, target: bodyBtn }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Non-primary pointer does not activate.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', isPrimary: false, target: bodyBtn }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Embedded close button does not activate.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', target: closeBtn }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Drag handle does not activate.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', target: dragHandle }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Active rename (activateOnPointerDown: false) does not activate on pointerdown.
      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', target: bodyBtn }),
        'a',
        { activateOnPointerDown: false, activate },
      )
      expect(activate).not.toHaveBeenCalled()

      // Keyboard Enter/Space and programmatic .click() (detail === 0) activate on click.
      ctrl.onRowClick(makeClick(0), { key: 'a', canRename: true, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(1)

      // Primary row body button activates on fine-pointer pointerdown.
      const handlers = bindTabRowTapHandlers(ctrl, {
        key: () => 'a',
        canRename: () => true,
        activateOnPointerDown: () => true,
        activate,
        onDoubleTap,
      })
      handlers.onPointerDown(makePointer('pointerdown', { pointerType: 'mouse', target: bodyBtn }))
      expect(activate).toHaveBeenCalledTimes(2)
      handlers.onPointerUp(makePointer('pointerup', { pointerType: 'mouse', target: bodyBtn }))
      handlers.onClick(makeClick(1))
      expect(activate).toHaveBeenCalledTimes(2)

      ctrl.dispose()
    })

    it('clears pointerdown activation on pointercancel so a later keyboard click still activates', () => {
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      ctrl.onRowPointerDown(
        makePointer('pointerdown', { pointerType: 'mouse', pointerId: 1 }),
        'a',
        { activateOnPointerDown: true, activate },
      )
      expect(activate).toHaveBeenCalledTimes(1)

      ctrl.onRowPointerCancel(makePointer('pointercancel', { pointerType: 'mouse', pointerId: 1 }))
      ctrl.onRowClick(makeClick(0), { key: 'a', canRename: true, activate, onDoubleTap })
      expect(activate).toHaveBeenCalledTimes(2)

      ctrl.dispose()
    })
  })

  describe('mouse dblclick and embedded control guards', () => {
    it('triggers rename on mouse double-click and blocks cross-tab or post-close synthetic dblclick', () => {
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()

      // Cross-tab rapid clicks: alpha then beta -> dblclick on beta must be ignored.
      ctrl.onRowClick(makeClick(1), { key: 'a', canRename: true, activate, onDoubleTap })
      ctrl.onRowClick(makeClick(2), { key: 'b', canRename: true, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      // Same-tab second click + dblclick renames.
      ctrl.onRowClick(makeClick(2), { key: 'b', canRename: true, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'b', canRename: true, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledTimes(1)

      // Close button click sliding neighbor under pointer blocks dblclick on neighbor.
      ctrl.recordExternalClick('__close__')
      ctrl.onRowClick(makeClick(2), { key: 'a', canRename: true, activate, onDoubleTap })
      ctrl.onRowDblClick(makeDblClick(), { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).toHaveBeenCalledOnce()

      ctrl.dispose()
    })

    it('ignores clicks and double-clicks targeting embedded row controls and blocks row-then-control dblclick', () => {
      const ctrl = createTabTapController()
      const activate = vi.fn()
      const onDoubleTap = vi.fn()
      const row = document.createElement('div')
      const dragHandle = document.createElement('span')
      dragHandle.dataset.dragHandle = ''
      const menuButton = document.createElement('button')
      row.append(dragHandle, menuButton)
      document.body.appendChild(row)

      const handleClick = makeClick(1)
      Object.defineProperty(handleClick, 'target', { value: dragHandle })
      ctrl.onRowClick(handleClick, { key: 'a', canRename: true, activate, onDoubleTap })
      expect(activate).not.toHaveBeenCalled()

      const handleDblClick = makeClick(2)
      Object.defineProperty(handleDblClick, 'target', { value: dragHandle })
      ctrl.onRowDblClick(handleDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      const menuDblClick = makeClick(2)
      Object.defineProperty(menuDblClick, 'target', { value: menuButton })
      ctrl.onRowDblClick(menuDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      const rowClick = makeClick(1)
      Object.defineProperty(rowClick, 'target', { value: row })
      ctrl.onRowClick(rowClick, { key: 'a', canRename: true, activate, onDoubleTap })
      ctrl.recordExternalClick('__disclosure__')
      const rowDblClick = makeClick(2)
      Object.defineProperty(rowDblClick, 'target', { value: row })
      ctrl.onRowDblClick(rowDblClick, { key: 'a', canRename: true, onDoubleTap })
      expect(onDoubleTap).not.toHaveBeenCalled()

      ctrl.dispose()
    })
  })
})
