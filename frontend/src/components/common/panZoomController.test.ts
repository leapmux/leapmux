// @vitest-environment jsdom
import type { PanzoomEventDetail } from '@panzoom/panzoom'
import type { PanZoomControllerOptions } from './panZoomController'
import type { Size2D, ZoomMode } from './panZoomMath'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as reducedMotion from '~/lib/prefersReducedMotion'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { pointerEvent, stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { createPanZoomController, PANZOOM_EXCLUDE_CLASS } from './panZoomController'

const DEFAULT_PADDING = {
  top: 44,
  right: 16,
  bottom: 16,
  left: 16,
}

function mountStage() {
  const host = document.createElement('div')
  const viewportEl = document.createElement('div')
  const toolbarEl = document.createElement('div')
  toolbarEl.className = PANZOOM_EXCLUDE_CLASS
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

  it.each(['fit', 'actual', 1.25] as const)('retains pan for %s through missing geometry and clamps after shrink', async (initialZoom) => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const options = {
      viewportEl,
      stageEl,
      surfaceEl,
      initialZoom,
      panState: {},
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 1600, h: 1200 },
    }
    const controller = createPanZoomController(options)
    await flushAnimationFrames()
    viewportEl.dispatchEvent(new WheelEvent('wheel', { deltaX: 250, deltaY: 100 }))
    await flushAnimationFrames()
    const original = parseTransform(surfaceEl)
    expect(original.x).not.toBe(0)
    controller.setContentSize(null)
    controller.setContentSize(options.contentSize)
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual(original)
    controller.destroy()
    const second = createPanZoomController(options)
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual(original)
    second.setContentSize({ w: 3200, h: 2400 })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual({
      ...original,
      scale: initialZoom === 'fit'
        ? 0.125
        : original.scale,
    })
    second.setContentSize({ w: 32, h: 32 })
    await flushAnimationFrames()
    const shrunk = parseTransform(surfaceEl)
    expect(Math.abs(shrunk.x * shrunk.scale)).toBeLessThan(200 + 16 * shrunk.scale)
    second.setZoom('fit', { forceRefit: true })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).toBe(0)
    second.destroy()
  })

  it.each([
    { mode: 'actual', scaleAfterShrink: 1 },
    { mode: 0.5, scaleAfterShrink: 0.5 },
  ] as const)('applies $mode zoom after the image shrinks and grows again', async ({ mode, scaleAfterShrink }) => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const large = { w: 10000, h: 10000 }
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      initialZoom: mode,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: large,
    })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBe(0.5)

    controller.setContentSize({ w: 800, h: 800 })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBe(scaleAfterShrink)
    expect(controller.getZoom()).toBe(mode)

    controller.setContentSize(large)
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBe(0.5)
    expect(controller.getZoom()).toBe(mode)
    controller.destroy()
  })

  it.each(['controlled', 'uncontrolled'] as const)('restores %s zoom below the provisional minimum when geometry arrives', async (ownership) => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const zoom = 0.15
    const point = { x: 30, y: 50 }
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      initialZoom: zoom,
      ...(ownership === 'controlled' && {
        getControlledZoom: () => zoom,
      }),
      panState: { point },
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: null,
    })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBe(0.25)
    controller.setContentSize({ w: 4000, h: 4000 })
    await flushAnimationFrames()
    expect(controller.getZoom()).toBe(zoom)
    expect(parseTransform(surfaceEl)).toEqual({ scale: zoom, ...point })
    controller.destroy()
  })

  it.each(['wheel', 'keyboard', 'drag'] as const)('keeps a newer %s pan while waiting for image geometry', async (input) => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      initialZoom: 'actual',
      panState: {
        point: { x: 30, y: 50 },
      },
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: null,
    })
    await flushAnimationFrames()
    if (input === 'wheel') {
      viewportEl.dispatchEvent(new WheelEvent('wheel', { deltaX: 48 }))
    }
    else if (input === 'keyboard') {
      viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight' }))
    }
    else {
      viewportEl.dispatchEvent(pointerEvent('pointerdown', { x: 60, y: 40, buttons: 1 }))
      document.dispatchEvent(pointerEvent('pointermove', { x: 12, y: 40, buttons: 1 }))
      document.dispatchEvent(pointerEvent('pointerup', { x: 12, y: 40 }))
    }
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).x).toBe(-48)
    controller.setContentSize({ w: 1600, h: 1200 })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual({ scale: 1, x: -48, y: 0 })
    controller.destroy()
  })

  it.each(['toolbar', 'keyboard'] as const)('clears saved pan on %s Fit before geometry arrives', async (input) => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const panState = {
      point: { x: 30, y: 50 },
    }
    const options = {
      viewportEl,
      stageEl,
      surfaceEl,
      panState,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: null,
    }
    const controller = createPanZoomController(options)
    if (input === 'toolbar')
      controller.setZoom('fit', { forceRefit: true })
    else
      viewportEl.dispatchEvent(new KeyboardEvent('keydown', { key: '0' }))
    controller.setContentSize({ w: 1600, h: 1200 })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual({ scale: 0.25, x: 0, y: 0 })
    controller.destroy()

    const remount = createPanZoomController({
      ...options,
      contentSize: { w: 1600, h: 1200 },
    })
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual({ scale: 0.25, x: 0, y: 0 })
    remount.destroy()
  })

  it('snaps without animation on initial mount, handles zero/null/non-zero content sizes, ResizeObserver, and no-op setZoom repeats', async () => {
    installControllableResizeObserver()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const onFitScaleChange = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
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

    // ResizeObserver picks up newly measured stage padding and viewport size.
    stageEl.style.padding = '80px 40px 20px 40px'
    stubBoundingRect(viewportEl, 480, 500)
    triggerResizeObserverForSync(viewportEl)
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
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 200, h: 100 },
    })

    expect(() => {
      controller.setZoom('actual')
      controller.setContentSize(null)
      controller.setAllowTextSelection(true)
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
      excludeClass: PANZOOM_EXCLUDE_CLASS,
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
      excludeClass: PANZOOM_EXCLUDE_CLASS,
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
      excludeClass: PANZOOM_EXCLUDE_CLASS,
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

  it('ignores 0x0 ResizeObserver hidden deliveries, ignores sub-epsilon fit jitter, and matches content-box sizing', async () => {
    installControllableResizeObserver()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    viewportEl.style.padding = '10px 20px'
    viewportEl.style.border = '2px solid transparent'
    // Border-box 476x484 with 20px horizontal padding + 2px border each side = 432x460 content-box.
    stubBoundingRect(viewportEl, 476, 484)
    const onFitScaleChange = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 800, h: 400 },
      onFitScaleChange,
    })
    await flushAnimationFrames()
    // Content-box 432x460 minus stage padding (32, 60) = 400x400 -> fitScale = 0.5.
    expect(controller.getFitScale()).toBeCloseTo(0.5, 4)
    expect(onFitScaleChange).toHaveBeenCalledTimes(1)
    expect(onFitScaleChange).toHaveBeenCalledWith(0.5)

    // Pan away from origin before hidden 0x0 ResizeObserver delivery.
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: 40,
      deltaY: 20,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    const panned = parseTransform(surfaceEl)
    expect(panned.x).not.toBe(0)

    // Hidden element delivers 0x0 contentRect: must NOT reset fitScale or pan.
    stubBoundingRect(viewportEl, 0, 0)
    triggerResizeObserverForSync(viewportEl)
    await flushAnimationFrames()
    expect(controller.getFitScale()).toBeCloseTo(0.5, 4)
    expect(parseTransform(surfaceEl)).toEqual(panned)
    expect(onFitScaleChange).toHaveBeenCalledTimes(1)

    // Sub-epsilon resize mismatch must NOT recenter pan or fire onFitScaleChange.
    stubBoundingRect(viewportEl, 432.00001, 460)
    triggerResizeObserverForSync(viewportEl)
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual(panned)
    expect(onFitScaleChange).toHaveBeenCalledTimes(1)

    controller.destroy()
  })

  it('restores controlled zoom after a rejected wheel gesture and avoids NaN pan when stage padding exhausts stage dimensions', async () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const controlledZoom: ZoomMode = 'actual'
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 400, h: 200 },
      getControlledZoom: () => controlledZoom,
      onZoomChange: () => {},
    })
    await flushAnimationFrames()

    // Rejected Ctrl+wheel mutates Panzoom directly; explicit setZoom('actual') must restore scale 1.
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      ctrlKey: true,
      deltaY: -80,
      deltaMode: 0,
      clientX: 250,
      clientY: 200,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBeGreaterThan(1.1)

    controller.setZoom('actual')
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBeCloseTo(1, 4)
    expect(surfaceEl.style.transition).not.toBe('none')

    // Stage shrunk below its padding (padding 44+16=60px height): Ctrl+wheel must not produce NaN pan.
    stageEl.style.padding = '44px 16px 16px 16px'
    stubBoundingRect(stageEl, 200, 60)
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      ctrlKey: true,
      deltaY: -40,
      deltaMode: 0,
      clientX: 100,
      clientY: 30,
      bubbles: true,
      cancelable: true,
    }))
    await flushAnimationFrames()
    const tinyTransform = parseTransform(surfaceEl)
    expect(Number.isFinite(tinyTransform.scale)).toBe(true)
    expect(Number.isFinite(tinyTransform.x)).toBe(true)
    expect(Number.isFinite(tinyTransform.y)).toBe(true)
    expect(tinyTransform.scale).toBeGreaterThan(1)

    controller.destroy()
  })

  it('silences Panzoom constructor timer writes and events when destroyed before timers settle', () => {
    vi.useFakeTimers()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const eventsAfterDestroy: string[] = []
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 2,
      allowTextSelection: false,
      contentSize: { w: 400, h: 200 },
    })

    // Destroy synchronously while constructor/initial-zoom timers are still pending.
    expect(vi.getTimerCount()).toBeGreaterThan(0)
    controller.destroy()
    expect(surfaceEl.style.transform).toBe('')
    expect(surfaceEl.style.transition).toBe('')
    expect(viewportEl.style.userSelect).toBe('')
    expect(stageEl.style.userSelect).toBe('')
    expect(surfaceEl.style.userSelect).toBe('')

    const record = (e: Event) => eventsAfterDestroy.push(e.type)
    surfaceEl.addEventListener('panzoompan', record)
    surfaceEl.addEventListener('panzoomzoom', record)
    surfaceEl.addEventListener('panzoomchange', record)

    vi.runAllTimers()
    surfaceEl.removeEventListener('panzoompan', record)
    surfaceEl.removeEventListener('panzoomzoom', record)
    surfaceEl.removeEventListener('panzoomchange', record)

    expect(surfaceEl.style.transform).toBe('')
    expect(surfaceEl.style.transition).toBe('')
    expect(eventsAfterDestroy).toEqual([])
  })

  it('clears transform, transition, and userSelect across viewport, stage, and surface when destroyed after a settled frame', () => {
    vi.useFakeTimers()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 2,
      allowTextSelection: false,
      contentSize: { w: 400, h: 200 },
    })
    vi.runAllTimers()
    expect(surfaceEl.style.transform).not.toBe('')
    expect(surfaceEl.style.transition).not.toBe('')
    expect(viewportEl.style.userSelect).toBe('none')
    expect(stageEl.style.userSelect).toBe('none')
    expect(surfaceEl.style.userSelect).toBe('none')

    controller.destroy()
    expect(surfaceEl.style.transform).toBe('')
    expect(surfaceEl.style.transition).toBe('')
    expect(viewportEl.style.userSelect).toBe('')
    expect(stageEl.style.userSelect).toBe('')
    expect(surfaceEl.style.userSelect).toBe('')
  })

  it('prevents a sequentially destroyed controller from clobbering a newer controller mounted on the same surfaceEl', () => {
    vi.useFakeTimers()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const controllerA = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 3,
      contentSize: { w: 400, h: 200 },
    })
    expect(vi.getTimerCount()).toBeGreaterThan(0)
    controllerA.destroy()

    const observedEvents: Array<{ type: string, scale: number }> = []
    const record = (e: Event) => {
      observedEvents.push({
        type: e.type,
        scale: (e as CustomEvent<PanzoomEventDetail>).detail.scale,
      })
    }
    surfaceEl.addEventListener('panzoompan', record)
    surfaceEl.addEventListener('panzoomzoom', record)
    surfaceEl.addEventListener('panzoomchange', record)

    const controllerB = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 2,
      contentSize: { w: 400, h: 200 },
    })
    vi.runAllTimers()
    surfaceEl.removeEventListener('panzoompan', record)
    surfaceEl.removeEventListener('panzoomzoom', record)
    surfaceEl.removeEventListener('panzoomchange', record)

    expect(parseTransform(surfaceEl).scale).toBe(2)
    expect(observedEvents.filter(e => e.scale === 3)).toEqual([])
    controllerB.destroy()
  })

  it('preserves the newer activeSurfaceTokens entry on overlapping mount so a destroyed controller does not clear transition', () => {
    vi.useFakeTimers()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    // Pan overlapA so its constructor setTimeout queues a late rAF after overlapB settles.
    const overlapA = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 3,
      contentSize: { w: 400, h: 200 },
    })
    viewportEl.dispatchEvent(new WheelEvent('wheel', {
      deltaX: 40,
      deltaY: 0,
      bubbles: true,
      cancelable: true,
    }))
    const overlapB = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 2,
      contentSize: { w: 400, h: 200 },
    })
    overlapA.destroy()
    vi.runAllTimers()

    expect(parseTransform(surfaceEl).scale).toBe(2)
    expect(surfaceEl.style.transition).not.toBe('')
    overlapB.destroy()
  })

  it('keeps click suppressed across delayed compatibility click after touch drag and expires suppression after 400ms', async () => {
    vi.useFakeTimers()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    const clickable = document.createElement('button')
    const onClick = vi.fn()
    clickable.addEventListener('click', onClick)
    surfaceEl.appendChild(clickable)

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 'actual',
      contentSize: { w: 400, h: 200 },
    })

    clickable.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 10, y: 10 }))
    document.dispatchEvent(pointerEvent('pointermove', { pointerType: 'touch', x: 40, y: 10 }))
    document.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: 40, y: 10 }))

    // Delayed compatibility click arriving 50ms after pointerup must still be suppressed.
    vi.advanceTimersByTime(50)
    const suppressedClick = new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 })
    clickable.dispatchEvent(suppressedClick)
    expect(suppressedClick.defaultPrevented).toBe(true)
    expect(onClick).not.toHaveBeenCalled()

    // After 400ms (CLICK_SUPPRESS_TIMEOUT_MS), a click without a new pointerdown is delivered.
    clickable.dispatchEvent(pointerEvent('pointerdown', { pointerType: 'touch', x: 10, y: 10 }))
    document.dispatchEvent(pointerEvent('pointermove', { pointerType: 'touch', x: 40, y: 10 }))
    document.dispatchEvent(pointerEvent('pointerup', { pointerType: 'touch', x: 40, y: 10 }))

    vi.advanceTimersByTime(400)
    const deliveredClick = new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 })
    clickable.dispatchEvent(deliveredClick)
    expect(deliveredClick.defaultPrevented).toBe(false)
    expect(onClick).toHaveBeenCalledTimes(1)

    controller.destroy()
  })

  it('keeps fitScale null when viewport border and padding exhaust the bounding box', () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    viewportEl.style.padding = '16px'
    viewportEl.style.border = '4px solid transparent'
    stubBoundingRect(viewportEl, 40, 40)
    const onFitScaleChange = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 200, h: 100 },
      onFitScaleChange,
    })

    expect(controller.getFitScale()).toBeNull()
    expect(onFitScaleChange).toHaveBeenCalledTimes(1)
    expect(onFitScaleChange).toHaveBeenCalledWith(null)
    controller.destroy()
  })

  it('treats method calls, duplicate destroy(), and ResizeObserver deliveries after destroy() as no-ops', async () => {
    installControllableResizeObserver()
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    const onFitScaleChange = vi.fn()
    const onZoomChange = vi.fn()

    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      contentSize: { w: 800, h: 400 },
      onFitScaleChange,
      onZoomChange,
    })
    await flushAnimationFrames()

    controller.destroy()
    onFitScaleChange.mockClear()
    onZoomChange.mockClear()

    expect(() => {
      controller.setZoom('actual')
      controller.setZoom(2)
      controller.setContentSize({ w: 200, h: 200 })
      controller.setAllowTextSelection(false)
      controller.setAllowTextSelection(true)
      controller.destroy()
      stubBoundingRect(viewportEl, 832, 460)
      triggerResizeObserverForSync(viewportEl)
    }).not.toThrow()
    await flushAnimationFrames()

    expect(onFitScaleChange).not.toHaveBeenCalled()
    expect(onZoomChange).not.toHaveBeenCalled()
    expect(surfaceEl.style.transform).toBe('')
    expect(surfaceEl.style.transition).toBe('')
    expect(viewportEl.style.userSelect).toBe('')
    expect(stageEl.style.userSelect).toBe('')
    expect(surfaceEl.style.userSelect).toBe('')
  })

  it('ignores plain wheel and Ctrl+wheel events targeting .panzoom-exclude controls', async () => {
    const { viewportEl, toolbarEl, stageEl, surfaceEl } = mountStage()
    const toolbarButton = document.createElement('button')
    toolbarEl.appendChild(toolbarButton)
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const onInteract = vi.fn()
    const onZoomChange = vi.fn()
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 'actual',
      contentSize: { w: 400, h: 200 },
      onInteract,
      onZoomChange,
    })
    await flushAnimationFrames()
    const initialTransform = parseTransform(surfaceEl)

    const plainWheel = new WheelEvent('wheel', {
      deltaX: 40,
      deltaY: 20,
      bubbles: true,
      cancelable: true,
    })
    toolbarEl.dispatchEvent(plainWheel)
    expect(plainWheel.defaultPrevented).toBe(false)

    const ctrlWheel = new WheelEvent('wheel', {
      ctrlKey: true,
      deltaY: -80,
      bubbles: true,
      cancelable: true,
    })
    toolbarButton.dispatchEvent(ctrlWheel)
    expect(ctrlWheel.defaultPrevented).toBe(false)

    await flushAnimationFrames()
    expect(onInteract).not.toHaveBeenCalled()
    expect(onZoomChange).not.toHaveBeenCalled()
    expect(parseTransform(surfaceEl)).toEqual(initialTransform)
    controller.destroy()
  })

  it('ignores Ctrl/Meta/Alt modified key shortcuts and pans vertically on ArrowUp and ArrowDown', async () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 500, 400)
    stubBoundingRect(stageEl, 500, 400)
    stubBoundingRect(surfaceEl, 500, 400)

    const onInteract = vi.fn()
    const onZoomChange = vi.fn()
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      initialZoom: 'actual',
      contentSize: { w: 400, h: 200 },
      onInteract,
      onZoomChange,
    })
    await flushAnimationFrames()

    for (const init of [
      { key: '=', ctrlKey: true },
      { key: '-', metaKey: true },
      { key: '0', altKey: true },
    ]) {
      const ev = new KeyboardEvent('keydown', {
        ...init,
        bubbles: true,
        cancelable: true,
      })
      viewportEl.dispatchEvent(ev)
      expect(ev.defaultPrevented).toBe(false)
    }
    expect(controller.getZoom()).toBe('actual')
    expect(onInteract).not.toHaveBeenCalled()
    expect(onZoomChange).not.toHaveBeenCalled()

    const beforeArrows = parseTransform(surfaceEl)
    const upEvent = new KeyboardEvent('keydown', {
      key: 'ArrowUp',
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(upEvent)
    await flushAnimationFrames()
    expect(upEvent.defaultPrevented).toBe(true)
    const afterUp = parseTransform(surfaceEl)
    expect(afterUp.y).toBeGreaterThan(beforeArrows.y)

    const downEvent = new KeyboardEvent('keydown', {
      key: 'ArrowDown',
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(downEvent)
    await flushAnimationFrames()
    expect(downEvent.defaultPrevented).toBe(true)
    expect(parseTransform(surfaceEl).y).toBeLessThan(afterUp.y)

    controller.destroy()
  })

  it('passes plain wheel and unzoomed single-finger touch through to parent scrollers in inline mode, while preserving Ctrl/Meta wheel zoom and pinch-to-zoom', async () => {
    const { viewportEl, stageEl, surfaceEl } = mountStage()
    stubBoundingRect(viewportEl, 432, 460)
    stubBoundingRect(stageEl, 432, 460)
    stubBoundingRect(surfaceEl, 432, 460)

    const onInteract = vi.fn()
    const onZoomChange = vi.fn()
    const controller = createPanZoomController({
      viewportEl,
      stageEl,
      surfaceEl,
      excludeClass: PANZOOM_EXCLUDE_CLASS,
      defaultViewportPadding: DEFAULT_PADDING,
      inline: true,
      initialZoom: 'fit',
      contentSize: { w: 800, h: 400 },
      onInteract,
      onZoomChange,
    })
    await flushAnimationFrames()

    // Inline fit starts with vertical touch passthrough on viewport, stage, and surface.
    expect(viewportEl.style.touchAction).toBe('pan-y')
    expect(stageEl.style.touchAction).toBe('pan-y')
    expect(surfaceEl.style.touchAction).toBe('pan-y')

    // Plain wheel never calls preventDefault() and never pans the inline image.
    const initial = parseTransform(surfaceEl)
    const plainWheel = new WheelEvent('wheel', {
      deltaX: 20,
      deltaY: 120,
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(plainWheel)
    await flushAnimationFrames()
    expect(plainWheel.defaultPrevented).toBe(false)
    expect(parseTransform(surfaceEl)).toEqual(initial)
    expect(onInteract).not.toHaveBeenCalled()

    // Single-finger touch drag at fit zoom does not pan the inline image.
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      pointerType: 'touch',
      x: 200,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 1,
      pointerType: 'touch',
      x: 200,
      y: 120,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      pointerType: 'touch',
      x: 200,
      y: 120,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl)).toEqual(initial)
    expect(onInteract).not.toHaveBeenCalled()

    // Two-finger touch pinch from fit promotes the first deferred pointer and zooms.
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      pointerType: 'touch',
      x: 160,
      y: 200,
    }))
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 2,
      pointerType: 'touch',
      x: 240,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 2,
      pointerType: 'touch',
      x: 340,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 2,
      pointerType: 'touch',
      x: 340,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      pointerType: 'touch',
      x: 160,
      y: 200,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surfaceEl).scale).toBeGreaterThan(initial.scale)
    expect(viewportEl.style.touchAction).toBe('none')
    expect(stageEl.style.touchAction).toBe('none')
    expect(surfaceEl.style.touchAction).toBe('none')

    // Once zoomed past fit, single-finger touch pans the image, while plain wheel still scrolls the transcript.
    const zoomedBeforeTouch = parseTransform(surfaceEl)
    surfaceEl.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 3,
      pointerType: 'touch',
      x: 200,
      y: 200,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 3,
      pointerType: 'touch',
      x: 250,
      y: 240,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 3,
      pointerType: 'touch',
      x: 250,
      y: 240,
    }))
    await flushAnimationFrames()
    const zoomedAfterTouch = parseTransform(surfaceEl)
    expect(zoomedAfterTouch.x).not.toBeCloseTo(zoomedBeforeTouch.x, 3)

    const plainWheelWhileZoomed = new WheelEvent('wheel', {
      deltaY: 120,
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(plainWheelWhileZoomed)
    await flushAnimationFrames()
    expect(plainWheelWhileZoomed.defaultPrevented).toBe(false)
    expect(parseTransform(surfaceEl)).toEqual(zoomedAfterTouch)

    // Ctrl+wheel still zooms to cursor in inline mode.
    const ctrlWheel = new WheelEvent('wheel', {
      deltaY: -120,
      ctrlKey: true,
      clientX: 200,
      clientY: 200,
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(ctrlWheel)
    await flushAnimationFrames()
    expect(ctrlWheel.defaultPrevented).toBe(true)
    expect(parseTransform(surfaceEl).scale).toBeGreaterThan(zoomedAfterTouch.scale)

    // Returning to fit restores vertical touch passthrough.
    controller.setZoom('fit')
    await flushAnimationFrames()
    expect(viewportEl.style.touchAction).toBe('pan-y')
    expect(stageEl.style.touchAction).toBe('pan-y')
    expect(surfaceEl.style.touchAction).toBe('pan-y')

    // Switching inline off restores full-canvas touchAction and wheel panning.
    controller.setInline(false)
    expect(viewportEl.style.touchAction).toBe('none')
    const wheelNonInline = new WheelEvent('wheel', {
      deltaY: 80,
      bubbles: true,
      cancelable: true,
    })
    viewportEl.dispatchEvent(wheelNonInline)
    await flushAnimationFrames()
    expect(wheelNonInline.defaultPrevented).toBe(true)

    controller.destroy()
    expect(viewportEl.style.touchAction).toBe('')
  })

  it('caps pinch/wheel scale for large high-DPI images, coalesces same-frame transform writes, and prevents Safari/iOS gesture events', async () => {
    const originalDpr = window.devicePixelRatio
    Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
    try {
      const { viewportEl, stageEl, surfaceEl } = mountStage()
      stubBoundingRect(viewportEl, 390, 384)
      stubBoundingRect(stageEl, 390, 384)
      stubBoundingRect(surfaceEl, 390, 384)

      const controller = createPanZoomController({
        viewportEl,
        stageEl,
        surfaceEl,
        excludeClass: PANZOOM_EXCLUDE_CLASS,
        defaultViewportPadding: DEFAULT_PADDING,
        inline: true,
        contentSize: { w: 2880, h: 1800 },
      })
      await flushAnimationFrames()

      // Track every DOM transform write during a burst of rapid pinch wheel events in one frame.
      const transformWrites: string[] = []
      const originalSetProperty = surfaceEl.style.setProperty.bind(surfaceEl.style)
      const originalGetPropertyValue = surfaceEl.style.getPropertyValue.bind(surfaceEl.style)
      Object.defineProperty(surfaceEl.style, 'transform', {
        configurable: true,
        get: () => originalGetPropertyValue('transform'),
        set: (value: string) => {
          transformWrites.push(value)
          originalSetProperty('transform', value)
        },
      })

      // Queue requestAnimationFrame like a real browser frame (vitest.setup.ts
      // runs rAF synchronously by default) so the burst lands within one frame.
      const queuedFrames: FrameRequestCallback[] = []
      const rafSpy = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb: FrameRequestCallback) => {
        queuedFrames.push(cb)
        return queuedFrames.length
      })
      try {
        for (let i = 0; i < 8; i++) {
          viewportEl.dispatchEvent(new WheelEvent('wheel', {
            ctrlKey: true,
            deltaY: -240,
            clientX: 195,
            clientY: 192,
            bubbles: true,
            cancelable: true,
          }))
        }
        while (queuedFrames.length > 0)
          queuedFrames.shift()!(performance.now())
      }
      finally {
        rafSpy.mockRestore()
      }

      const finalScale = parseTransform(surfaceEl).scale
      // 2880x1800 at 3x DPR must stay capped well below ZOOM_MAX (5) to avoid WebKit Jetsam OOM.
      expect(finalScale).toBeLessThan(1)
      expect(finalScale).toBeGreaterThan(0.5)
      // Same-frame burst must coalesce to a single DOM transform write (not 8-16 writes).
      expect(transformWrites).toHaveLength(1)

      // Safari / iOS gesturestart and gesturechange events are prevented on the viewport,
      // while gestures originating on .panzoom-exclude controls are left untouched.
      const gestureStart = new Event('gesturestart', { bubbles: true, cancelable: true })
      viewportEl.dispatchEvent(gestureStart)
      expect(gestureStart.defaultPrevented).toBe(true)

      const gestureChange = new Event('gesturechange', { bubbles: true, cancelable: true })
      viewportEl.dispatchEvent(gestureChange)
      expect(gestureChange.defaultPrevented).toBe(true)

      const excludedBtn = document.createElement('button')
      excludedBtn.className = PANZOOM_EXCLUDE_CLASS
      viewportEl.appendChild(excludedBtn)
      const excludedGesture = new Event('gesturestart', { bubbles: true, cancelable: true })
      excludedBtn.dispatchEvent(excludedGesture)
      expect(excludedGesture.defaultPrevented).toBe(false)

      // Actual-size ('actual' / key '1') still clamps to the high-DPI backing-store maxScale.
      controller.setZoom('actual')
      await flushAnimationFrames()
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(finalScale, 4)

      controller.destroy()
    }
    finally {
      Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: originalDpr })
    }
  })

  it('re-clamps active non-fit scale when contentSize arrives, clamps stored numeric zoom, and refreshes live DPR', async () => {
    const originalDpr = window.devicePixelRatio
    Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
    try {
      const { viewportEl, stageEl, surfaceEl } = mountStage()
      stubBoundingRect(viewportEl, 390, 384)
      stubBoundingRect(stageEl, 390, 384)
      stubBoundingRect(surfaceEl, 390, 384)

      const changes: ZoomMode[] = []
      const controller = createPanZoomController({
        viewportEl,
        stageEl,
        surfaceEl,
        excludeClass: PANZOOM_EXCLUDE_CLASS,
        defaultViewportPadding: DEFAULT_PADDING,
        initialZoom: 2,
        contentSize: null,
        onZoomChange: mode => changes.push(mode),
      })
      await flushAnimationFrames()
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(2, 4)

      // Once large contentSize arrives asynchronously, active scale must clamp into the 3x DPR budget.
      controller.setContentSize({ w: 2880, h: 1800 })
      await flushAnimationFrames()
      const maxAt3x = parseTransform(surfaceEl).scale
      expect(maxAt3x).toBeLessThan(1)
      expect(controller.getZoom()).toBeCloseTo(maxAt3x, 4)
      expect(changes).toEqual([
        controller.getZoom(),
      ])

      // Attempting to set an out-of-range numeric zoom must store the clamped value, not 5.
      controller.setZoom(5)
      await flushAnimationFrames()
      expect(controller.getZoom()).toBeCloseTo(maxAt3x, 4)
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(maxAt3x, 4)

      // Moving the window to a 1x display without resizing must refresh DPR live for zoomIn/setZoom.
      Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 1 })
      controller.setZoom(1.5)
      await flushAnimationFrames()
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(1.5, 4)
      expect(controller.getZoom()).toBeCloseTo(1.5, 4)

      // Increasing layerCount on a high-DPI display tightens zoomRange and re-clamps the live scale immediately.
      Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
      controller.setContentSize({ w: 2000, h: 1500 })
      controller.setZoom(0.9)
      await flushAnimationFrames()
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(0.9, 4)
      controller.setLayerCount(2)
      await flushAnimationFrames()
      const dualMax = controller.getZoomRange().max
      expect(dualMax).toBeLessThan(0.75)
      expect(parseTransform(surfaceEl).scale).toBeCloseTo(dualMax, 4)
      expect(controller.getZoom()).toBeCloseTo(dualMax, 4)

      controller.destroy()
    }
    finally {
      Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: originalDpr })
    }
  })
})
