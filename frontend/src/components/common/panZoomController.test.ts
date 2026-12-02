import type { PanZoomControllerOptions } from './panZoomController'
import type { Size2D, ZoomMode } from './panZoomMath'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as reducedMotion from '~/lib/prefersReducedMotion'
import { pointerEvent, stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { createPanZoomController } from './panZoomController'

const DEFAULT_PADDING = {
  top: 44,
  right: 16,
  bottom: 16,
  left: 16,
}

async function flushAnimationFrames(): Promise<void> {
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
}

function parseTransform(el: HTMLElement): { scale: number, x: number, y: number } {
  const raw = el.style.transform
  const m = /scale\(([^)]+)\)\s*translate\(([^,\s]+)px(?:,\s*([^)\s]+)px)?\)/.exec(raw)
  if (!m)
    throw new Error(`unexpected transform: "${raw}"`)
  return {
    scale: Number(m[1]),
    x: Number(m[2]),
    y: m[3] !== undefined
      ? Number(m[3])
      : 0,
  }
}

function mountStage() {
  const host = document.createElement('div')
  const viewportEl = document.createElement('div')
  const toolbarEl = document.createElement('div')
  toolbarEl.className = 'panzoom-exclude'
  const stageEl = document.createElement('div')
  const surfaceEl = document.createElement('div')
  stageEl.appendChild(surfaceEl)
  viewportEl.append(toolbarEl, stageEl)
  host.appendChild(viewportEl)
  document.body.appendChild(host)
  return {
    host,
    viewportEl,
    toolbarEl,
    stageEl,
    surfaceEl,
  }
}

const originalResizeObserver = globalThis.ResizeObserver

describe('createPanZoomController', () => {
  beforeEach(() => {
    vi.spyOn(reducedMotion, 'prefersReducedMotion').mockReturnValue(false)
  })

  afterEach(() => {
    document.body.innerHTML = ''
    vi.unstubAllGlobals()
    globalThis.ResizeObserver = originalResizeObserver
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('snaps without animation on initial mount, handles zero/null/non-zero content sizes, refresh(), ResizeObserver, and no-op setZoom repeats', async () => {
    installControllableResizeObserver()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const onFitScaleChange = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: 'panzoom-exclude',
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 0, h: 0 },
      onFitScaleChange,
    })

    await flushAnimationFrames()
    expect(surfaceEl.style.transition).toBe('none')
    expect(controller.getFitScale()).toBeNull()
    expect(parseTransform(surfaceEl)).toEqual({ scale: 1, x: 0, y: 0 })

    // Set non-zero content size -> recalculates fit scale (400x400 inside 400x400 avail -> 0.5 for 800x400).
    controller.setContentSize({ w: 800, h: 400 })
    await flushAnimationFrames()
    expect(controller.getFitScale()).toBeCloseTo(0.5, 4)
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(0.5, 4)
    expect(onFitScaleChange).toHaveBeenLastCalledWith(0.5)

    // Pan away, then repeat setZoom('fit') without forceRefit: it must be a no-op
    // (no panzoomreset or panzoomchange events, and pan stays displaced).
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: 40,
      deltaY: 20,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    const displaced = parseTransform(surfaceEl)
    expect(displaced.x).not.toBe(0)
    expect(displaced.y).not.toBe(0)

    let resetEvents = 0
    let changeEvents = 0
    const onReset = () => {
      resetEvents += 1
    }
    const onChange = () => {
      changeEvents += 1
    }
    surfaceEl.addEventListener('panzoomreset', onReset)
    surfaceEl.addEventListener('panzoomchange', onChange)

    controller.setZoom('fit')
    await flushAnimationFrames()
    expect(resetEvents).toBe(0)
    expect(changeEvents).toBe(0)
    expect(parseTransform(surfaceEl)).toEqual(displaced)

    // Calling setZoom('fit', { forceRefit: true }) emits panzoomreset and recenters pan to (0, 0).
    controller.setZoom('fit', { forceRefit: true })
    await flushAnimationFrames()
    surfaceEl.removeEventListener('panzoomreset', onReset)
    surfaceEl.removeEventListener('panzoomchange', onChange)
    expect(resetEvents).toBe(1)
    expect(changeEvents).toBe(1)
    expect(surfaceEl.style.transition).not.toBe('none')
    expect(parseTransform(surfaceEl)).toEqual({ scale: 0.5, x: 0, y: 0 })

    // ResizeObserver updates fit scale.
    stubBoundingRect(viewportEl, 832, 460)
    triggerResizeObserverForSync(viewportEl)
    await flushAnimationFrames()
    expect(controller.getFitScale()).toBeCloseTo(1, 4)
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(1, 4)

    // refresh() picks up newly measured stage padding and viewport size.
    stageEl.style.padding = '80px 40px 20px 40px'
    stubBoundingRect(viewportEl, 480, 500)
    controller.refresh()
    await flushAnimationFrames()
    expect(controller.getFitScale()).toBeCloseTo(0.5, 4)
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(0.5, 4)

    // setZoom('actual') and setZoom(2) transition cleanly; setContentSize(null) does not throw.
    controller.setZoom('actual')
    await flushAnimationFrames()
    expect(controller.getZoom()).toBe('actual')
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(1, 4)

    controller.setZoom(2)
    await flushAnimationFrames()
    expect(controller.getZoom()).toBe(2)
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(2, 4)

    controller.setContentSize(null)
    expect(controller.getFitScale()).toBeNull()
    controller.destroy()
  })

  it('handles disconnected surfaceEl safely without throwing on any method', () => {
    const viewportEl = document.createElement('div')
    const stageEl = document.createElement('div')
    const surfaceEl = document.createElement('div')
    stageEl.appendChild(surfaceEl)
    viewportEl.appendChild(stageEl)

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: 'panzoom-exclude',
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 200, h: 100 },
    })

    expect(() => {
      controller.setZoom('actual')
      controller.setContentSize(null)
      controller.setAllowTextSelection(true)
      controller.refresh()
      controller.destroy()
    }).not.toThrow()
    expect(controller.getZoom()).toBe('actual')
  })

  it('supports controlled mode rejection without mutating zoom on keys, clears syncedNumericScale on gesture rejection, and recenters on 0 when already in fit', async () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    let controlledZoom: ZoomMode = 'actual'
    let acceptChanges = false
    const onZoomChange = vi.fn((next: ZoomMode) => {
      if (acceptChanges)
        controlledZoom = next
    })
    const onInteract = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: 'panzoom-exclude',
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 400, h: 200 },
      getControlledZoom: () => controlledZoom,
      onZoomChange,
      onInteract,
    })
    await flushAnimationFrames()

    // Controlled parent rejects '+' / '-' / '0' / '1': onZoomChange is called, Panzoom scale stays 1.
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '+', bubbles: true }))
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '=', bubbles: true }))
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '-', bubbles: true }))
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '0', bubbles: true }))
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '1', bubbles: true }))
    await flushAnimationFrames()
    expect(onZoomChange).toHaveBeenCalledWith(1.25)
    expect(onZoomChange).toHaveBeenCalledWith(0.75)
    expect(onZoomChange).toHaveBeenCalledWith('fit')
    expect(onZoomChange).toHaveBeenCalledWith('actual')
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(1, 4)

    // Controlled parent rejects Ctrl+wheel zoom: syncedNumericScale is cleared, so a later explicit
    // setZoom with that exact scale is NOT swallowed as an echo.
    onZoomChange.mockClear()
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      ctrlKey: true,
      deltaY: -40,
      deltaMode: 0,
      clientX: 250,
      clientY: 200,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    expect(onZoomChange).toHaveBeenCalledTimes(1)
    const wheelScale = onZoomChange.mock.calls[0]![0] as number
    expect(typeof wheelScale).toBe('number')

    const countPanzoomZoom = async (action: () => void): Promise<number> => {
      let count = 0
      const listener = () => {
        count += 1
      }
      surfaceEl.addEventListener('panzoomzoom', listener)
      try {
        action()
        await flushAnimationFrames()
      }
      finally {
        surfaceEl.removeEventListener('panzoomzoom', listener)
      }
      return count
    }

    // Call setZoom(wheelScale) directly without any intervening setZoom call:
    // if syncedNumericScale had leaked, applyZoom would swallow it as an echo
    // and emit zero panzoomzoom events.
    expect(surfaceEl.style.transition).toBe('none')
    const wheelSetZoomEvents = await countPanzoomZoom(() => {
      controlledZoom = wheelScale
      controller.setZoom(wheelScale)
    })
    expect(wheelSetZoomEvents).toBe(1)
    expect(surfaceEl.style.transition).not.toBe('none')
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(wheelScale, 4)

    // Controlled touch pinch rejection also clears syncedNumericScale.
    controlledZoom = 'actual'
    controller.setZoom('actual')
    await flushAnimationFrames()
    onZoomChange.mockClear()
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      pointerType: 'touch',
      x: 180,
      y: 200,
    }))
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 2,
      pointerType: 'touch',
      isPrimary: false,
      x: 220,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 2,
      pointerType: 'touch',
      isPrimary: false,
      x: 300,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 2,
      pointerType: 'touch',
      isPrimary: false,
      x: 300,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      pointerType: 'touch',
      x: 180,
      y: 200,
    }))
    await flushAnimationFrames()
    expect(onZoomChange).toHaveBeenCalledWith(1.25)

    expect(surfaceEl.style.transition).toBe('none')
    const pinchSetZoomEvents = await countPanzoomZoom(() => {
      controlledZoom = 1.25
      controller.setZoom(1.25)
    })
    expect(pinchSetZoomEvents).toBe(1)
    expect(surfaceEl.style.transition).not.toBe('none')
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(1.25, 4)

    // Controlled mode already at 'fit': pan away, then press '0' -> recenters to (0, 0) AND invokes onZoomChange('fit').
    acceptChanges = true
    controlledZoom = 'fit'
    controller.setZoom('fit')
    await flushAnimationFrames()

    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: 50,
      deltaY: 30,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).not.toBe(0)

    onZoomChange.mockClear()
    onInteract.mockClear()
    viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '0', bubbles: true }))
    await flushAnimationFrames()
    expect(onInteract).toHaveBeenCalledTimes(1)
    expect(onZoomChange).toHaveBeenCalledWith('fit')
    expect(parseTransform(surfaceEl).x).toBe(0)
    expect(parseTransform(surfaceEl).y).toBe(0)

    controller.destroy()
  })

  it('handles Ctrl+wheel vs plain wheel (line and page deltaMode), drag threshold click suppression, and SVG text selection toggle', async () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    const text = document.createElementNS('http://www.w3.org/2000/svg', 'text')
    text.textContent = 'Node'
    const clickable = document.createElement('div')
    const onClickableClick = vi.fn()
    clickable.addEventListener('click', onClickableClick)
    svg.appendChild(text)
    surfaceEl.append(svg, clickable)

    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: 'panzoom-exclude',
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 'actual',
      allowTextSelection: true,
      contentSize: { w: 400, h: 200 },
    })
    await flushAnimationFrames()

    // Plain wheel in line mode (deltaMode = 1) and page mode (deltaMode = 2) pans smoothly.
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: 2,
      deltaY: 1,
      deltaMode: 1,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    const afterLine = parseTransform(surfaceEl)
    expect(afterLine.x).toBeLessThan(0)
    expect(afterLine.y).toBeLessThan(0)

    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: -0.2,
      deltaY: 0,
      deltaMode: 2,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).toBeGreaterThan(afterLine.x)

    // Ctrl+wheel zooms in uncontrolled mode.
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      ctrlKey: true,
      deltaY: -40,
      deltaMode: 0,
      clientX: 250,
      clientY: 200,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    expect(typeof controller.getZoom()).toBe('number')
    expect(controller.getZoom() as number).toBeGreaterThan(1)

    // Drag < 4px allows click.
    clickable.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 12, y: 12, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 12, y: 12, buttons: 0 }))
    clickable.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onClickableClick).toHaveBeenCalledTimes(1)

    // Drag > 4px suppresses next click.
    clickable.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 30, y: 10, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 30, y: 10, buttons: 0 }))
    clickable.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onClickableClick).toHaveBeenCalledTimes(1)

    // Mouse pointerdown on <svg><text> bypasses drag when allowTextSelection: true.
    controller.setZoom('actual')
    controller.setZoom('fit')
    controller.setZoom('actual')
    await flushAnimationFrames()
    const beforeTextDrag = parseTransform(surfaceEl)
    text.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 20, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 80, y: 40, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 80, y: 40, buttons: 0 }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual(beforeTextDrag)

    // Turning off allowTextSelection enables drag on <svg><text>.
    controller.setAllowTextSelection(false)
    expect(surfaceEl.style.userSelect).toBe('none')
    text.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 20, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 40, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 70, y: 40, buttons: 0 }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).toBe(beforeTextDrag.x + 50)

    controller.destroy()
  })

  it('binds keyboard shortcuts to keyboardTargetEl, ignores typing elements, and cleans up mid-drag timers/listeners on destroy()', async () => {
    const { host, viewportEl, stageEl, surfaceEl } = mountStage()
    const input = document.createElement('input')
    host.appendChild(input)

    const removeDocSpy = vi.spyOn(document, 'removeEventListener')
    const removeKeySpy = vi.spyOn(host, 'removeEventListener')
    const clearTimeoutSpy = vi.spyOn(globalThis, 'clearTimeout')

    const opts: PanZoomControllerOptions = {
      viewportEl,
      stageEl,
      surfaceEl,
      keyboardTargetEl: host,
      excludeClass: 'panzoom-exclude',
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 'actual',
      contentSize: { w: 400, h: 200 } satisfies Size2D,
    }
    const controller = createPanZoomController(opts)
    await flushAnimationFrames()

    // Typing inside <input> inside keyboardTargetEl does not trigger shortcuts.
    input.dispatchEvent(new KeyboardEvent('keydown', { key: '+', bubbles: true }))
    expect(controller.getZoom()).toBe('actual')

    // Keys on keyboardTargetEl work (+, =, -, 1, 0, Arrow keys).
    host.dispatchEvent(new KeyboardEvent('keydown', { key: '+', bubbles: true }))
    expect(controller.getZoom()).toBe(1.25)
    host.dispatchEvent(new KeyboardEvent('keydown', { key: '=', bubbles: true }))
    expect(controller.getZoom()).toBe(1.5)
    host.dispatchEvent(new KeyboardEvent('keydown', { key: '-', bubbles: true }))
    expect(controller.getZoom()).toBe(1.25)
    host.dispatchEvent(new KeyboardEvent('keydown', { key: '1', bubbles: true }))
    expect(controller.getZoom()).toBe('actual')
    await flushAnimationFrames()

    const beforeArrow = parseTransform(surfaceEl)
    host.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowLeft', bubbles: true }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).toBeGreaterThan(beforeArrow.x)

    host.dispatchEvent(new KeyboardEvent('keydown', { key: '0', bubbles: true }))
    expect(controller.getZoom()).toBe('fit')

    // Finish a drag to arm the click-suppression timer, then start another drag and destroy mid-drag.
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      x: 10,
      y: 10,
      button: 0,
      buttons: 1,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 1,
      x: 40,
      y: 10,
      buttons: 1,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      x: 40,
      y: 10,
      buttons: 0,
    }))
    // Timer is now pending; also start an active drag without clearing timer by testing destroy right after drag.
    clearTimeoutSpy.mockClear()
    controller.destroy()
    expect(clearTimeoutSpy).toHaveBeenCalled()
    expect(removeKeySpy).toHaveBeenCalledWith('keydown', expect.any(Function))

    // Second controller destroyed mid-drag removes document listeners.
    const controller2 = createPanZoomController(opts)
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 2,
      x: 10,
      y: 10,
      button: 0,
      buttons: 1,
    }))
    removeDocSpy.mockClear()
    controller2.destroy()
    expect(removeDocSpy).toHaveBeenCalledWith('pointermove', expect.any(Function))
    expect(removeDocSpy).toHaveBeenCalledWith('pointerup', expect.any(Function))
    expect(removeDocSpy).toHaveBeenCalledWith('pointerleave', expect.any(Function))
    expect(removeDocSpy).toHaveBeenCalledWith('pointercancel', expect.any(Function))
  })
})
