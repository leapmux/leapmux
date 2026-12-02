import type { Size2D, ZoomMode } from './panZoomMath'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as reducedMotion from '~/lib/prefersReducedMotion'
import { pngBytes } from '~/test-support/imageBytes'
import { pointerEvent, stubBoundingRect } from '~/test-support/pointer'
import { PanZoomImage } from './PanZoomImage'
import { PanZoomViewport } from './PanZoomViewport'
import * as styles from './PanZoomViewport.css'

/** Flush two animation frames so Panzoom's rAF transform writes settle. */
async function flushAnimationFrames(): Promise<void> {
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
  await new Promise<void>(resolve => requestAnimationFrame(() => resolve()))
}

/** Parse `scale(s) translate(xpx[, ypx])` from Panzoom's inline transform (CSSOM omits trailing `, 0px`). */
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

/** Stub a controllable ResizeObserver so resize callbacks can be fired on demand. */
function installControlledResizeObserver() {
  const callbacks: Array<{ el: Element, cb: ResizeObserverCallback }> = []
  class FakeResizeObserver {
    private cb: ResizeObserverCallback
    constructor(cb: ResizeObserverCallback) {
      this.cb = cb
    }

    observe(el: Element) {
      callbacks.push({ el, cb: this.cb })
    }

    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal('ResizeObserver', FakeResizeObserver)
  return {
    emit(el: Element, width: number, height: number) {
      for (const entry of callbacks) {
        if (entry.el === el) {
          entry.cb([
            {
              target: el,
              contentRect: new DOMRectReadOnly(0, 0, width, height),
            } as ResizeObserverEntry,
          ], {} as ResizeObserver)
        }
      }
    },
  }
}

describe('PanZoomViewport', () => {
  beforeEach(() => {
    vi.spyOn(reducedMotion, 'prefersReducedMotion').mockReturnValue(false)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('handles toolbar zoom controls, renders extraActions with divider, and emits zero bare title attributes', async () => {
    const [zoom, setZoom] = createSignal<ZoomMode>('fit')
    const onExtra = vi.fn()
    const { container } = render(() => (
      <PanZoomViewport
        contentSize={{ w: 400, h: 200 }}
        zoom={zoom()}
        onZoomChange={setZoom}
        extraActions={<button type="button" onClick={onExtra}>Export</button>}
      >
        <div data-testid="stage-child">Content</div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    stubBoundingRect(viewport, 432, 260)
    await flushAnimationFrames()

    expect(container.querySelector('[title]')).toBeNull()
    expect(container.querySelector(`.${styles.toolbarDivider}`)).not.toBeNull()

    fireEvent.click(container.querySelector('button[aria-label="Zoom in"]')!)
    expect(untrack(zoom)).toBe(1.25)

    fireEvent.click(container.querySelector('button[aria-label="Zoom out"]')!)
    expect(untrack(zoom)).toBe(1)

    fireEvent.click(container.querySelector('button[aria-label="Actual size (100%)"]')!)
    expect(untrack(zoom)).toBe('actual')

    fireEvent.click(container.querySelector('button[aria-label="Fit to view"]')!)
    expect(untrack(zoom)).toBe('fit')

    fireEvent.click(container.querySelector(`.${styles.toolbarExtra} button`)!)
    expect(onExtra).toHaveBeenCalledOnce()
  })

  it('fits large content below 0.25 without clipping, recenters on resize, and toggles surfaceSized only when contentSize is non-null', async () => {
    const ro = installControlledResizeObserver()
    const [contentSize, setContentSize] = createSignal<Size2D | null>({ w: 2000, h: 1000 })
    const [zoom, setZoom] = createSignal<ZoomMode>('fit')
    const { container } = render(() => (
      <PanZoomViewport contentSize={contentSize()} zoom={zoom()} onZoomChange={setZoom}>
        <div>
          <svg style={{ 'max-width': '100%', 'height': 'auto' }} width="2000" height="1000">
            <rect width="2000" height="1000" />
          </svg>
        </div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    expect(surface.classList.contains(styles.surfaceSized)).toBe(true)

    ro.emit(viewport, 432, 460)
    await flushAnimationFrames()

    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('20%')
    expect(parseTransform(surface).scale).toBeCloseTo(0.2, 4)

    // Pan away from the origin before resizing so the resize check proves recentering.
    fireEvent.wheel(viewport, { deltaX: 40, deltaY: 20 })
    await flushAnimationFrames()
    const beforeResize = parseTransform(surface)
    expect(beforeResize.x).not.toBe(0)
    expect(beforeResize.y).not.toBe(0)

    // Resizing viewport recenters to (0, 0) and recomputes fitScale.
    ro.emit(viewport, 832, 460)
    await flushAnimationFrames()
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('40%')
    const afterResize = parseTransform(surface)
    expect(afterResize.scale).toBeCloseTo(0.4, 4)
    expect(afterResize.x).toBe(0)
    expect(afterResize.y).toBe(0)

    // Clearing contentSize removes surfaceSized and resets fit scale to 1 and pan to (0, 0).
    setContentSize(null)
    await flushAnimationFrames()
    expect(surface.classList.contains(styles.surfaceSized)).toBe(false)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('Fit')
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })
  })

  it('resets pan to (0, 0) and scale to 1 when Fit or 0 is activated with contentSize === null', async () => {
    const [zoom, setZoom] = createSignal<ZoomMode>('fit')
    const { container } = render(() => (
      <PanZoomViewport contentSize={null} zoom={zoom()} onZoomChange={setZoom}>
        <div>SVG without intrinsic dimensions</div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()

    // Plain wheel pans away from origin while zoom stays 'fit'.
    fireEvent.wheel(viewport, { deltaX: 40, deltaY: 20 })
    await flushAnimationFrames()
    expect(parseTransform(surface).x).not.toBe(0)

    // Pressing '0' resets back to scale 1, pan (0, 0) even though zoom is already 'fit'.
    fireEvent.keyDown(viewport, { key: '0' })
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })
  })

  it('handles ctrl/meta wheel zoom (including 0x0 rect fallback without NaN), plain wheel pan, and keyboard shortcuts', async () => {
    const [zoom, setZoom] = createSignal<ZoomMode>('actual')
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 400, h: 200 }} zoom={zoom()} onZoomChange={setZoom}>
        <div>Content</div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()

    let panzoomZoomCount = 0
    const countPanzoomZoom = () => {
      panzoomZoomCount += 1
    }
    surface.addEventListener('panzoomzoom', countPanzoomZoom)

    // Unstubbed 0x0 viewport rect: Ctrl+wheel falls back to pz.zoom without NaN or a redundant controlled re-zoom.
    fireEvent.wheel(viewport, {
      ctrlKey: true,
      deltaY: -50,
      clientX: 100,
      clientY: 50,
    })
    await flushAnimationFrames()
    const afterZeroRect = parseTransform(surface)
    expect(Number.isFinite(afterZeroRect.scale)).toBe(true)
    expect(Number.isFinite(afterZeroRect.x)).toBe(true)
    expect(Number.isFinite(afterZeroRect.y)).toBe(true)
    expect(afterZeroRect.scale).toBeCloseTo(1.5, 4)
    expect(untrack(zoom)).toBeCloseTo(1.5, 4)
    expect(panzoomZoomCount).toBe(1)
    expect(surface.style.transition).toBe('none')

    // Stubbed non-zero rect: Meta+wheel zooms toward focal point and preserves focal pan without re-zooming.
    panzoomZoomCount = 0
    stubBoundingRect(viewport, 500, 400)
    stubBoundingRect(surface, 500, 400)
    fireEvent.wheel(viewport, {
      metaKey: true,
      deltaY: -20,
      clientX: 400,
      clientY: 300,
    })
    await flushAnimationFrames()
    surface.removeEventListener('panzoomzoom', countPanzoomZoom)
    const afterFocal = parseTransform(surface)
    expect(afterFocal.scale).toBeGreaterThan(1.5)
    expect(afterFocal.x).not.toBe(0)
    expect(untrack(zoom)).toBeCloseTo(afterFocal.scale, 4)
    expect(panzoomZoomCount).toBe(1)
    expect(surface.style.transition).toBe('none')

    // Keyboard shortcuts: +, -, 1, arrow pan.
    fireEvent.keyDown(viewport, { key: '1' })
    expect(untrack(zoom)).toBe('actual')
    fireEvent.keyDown(viewport, { key: '+' })
    expect(untrack(zoom)).toBe(1.25)
    fireEvent.keyDown(viewport, { key: '-' })
    expect(untrack(zoom)).toBe(1)

    await flushAnimationFrames()
    const beforeArrow = parseTransform(surface)
    fireEvent.keyDown(viewport, { key: 'ArrowRight' })
    await flushAnimationFrames()
    expect(parseTransform(surface).x).toBeLessThan(beforeArrow.x)
  })

  it('respects prefersReducedMotion() by disabling CSS transition animations', async () => {
    vi.mocked(reducedMotion.prefersReducedMotion).mockReturnValue(true)
    const [zoom, setZoom] = createSignal<ZoomMode>('actual')
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 200, h: 100 }} zoom={zoom()} onZoomChange={setZoom}>
        <div>Content</div>
      </PanZoomViewport>
    ))

    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()
    setZoom(2)
    await flushAnimationFrames()
    expect(surface.style.transition).toBe('none')
  })

  it('syncs touch panzoomzoom events to controlled zoom without re-zooming while ignoring stale snapshots', async () => {
    const [zoom, setZoom] = createSignal<ZoomMode>('actual')
    const onZoomChange = vi.fn((mode: ZoomMode) => setZoom(mode))
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 200, h: 100 }} zoom={zoom()} onZoomChange={onZoomChange}>
        <div>Content</div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    stubBoundingRect(viewport, 500, 400)
    stubBoundingRect(surface, 500, 400)
    await flushAnimationFrames()

    // Stale rAF event whose scale disagrees with panzoom.getScale() (currently 1) is ignored.
    surface.dispatchEvent(new CustomEvent('panzoomzoom', {
      detail: {
        x: 0,
        y: 0,
        scale: 2.5,
        isSVG: false,
        originalEvent: new PointerEvent('pointermove'),
      },
    }))
    expect(onZoomChange).not.toHaveBeenCalled()
    expect(untrack(zoom)).toBe('actual')

    // Real two-finger touch pinch emits panzoomzoom with originalEvent, syncs the live scale
    // into controlled props.zoom, and does not trigger a redundant animated pz.zoom().
    let panzoomZoomCount = 0
    const countPanzoomZoom = () => {
      panzoomZoomCount += 1
    }
    surface.addEventListener('panzoomzoom', countPanzoomZoom)

    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      pointerType: 'touch',
      x: 180,
      y: 200,
    }))
    surface.dispatchEvent(pointerEvent('pointerdown', {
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
    surface.removeEventListener('panzoomzoom', countPanzoomZoom)

    expect(onZoomChange).toHaveBeenCalledTimes(1)
    expect(onZoomChange).toHaveBeenCalledWith(1.25)
    expect(untrack(zoom)).toBe(1.25)
    expect(panzoomZoomCount).toBe(1)
    expect(surface.style.transition).toBe('none')
    const afterPinch = parseTransform(surface)
    expect(afterPinch.scale).toBeCloseTo(1.25, 4)
    expect(afterPinch.x).not.toBe(0)
  })

  it('allows native SVG text selection without panning while dragging outside text pans, and ignores middle/right mouse buttons', async () => {
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 300, h: 200 }} zoom="actual" onZoomChange={() => {}} allowTextSelection>
        <svg width="300" height="200">
          <rect width="300" height="200" />
          <text x="10" y="20">Selectable label</text>
        </svg>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    const textEl = container.querySelector('svg text')!
    const rectEl = container.querySelector('svg rect')!
    await flushAnimationFrames()

    expect(surface.classList.contains(styles.surfaceSelectable)).toBe(true)
    expect(surface.style.userSelect).toBe('')
    expect(viewport.style.userSelect).toBe('')

    // Dragging across SVG <text> does not pan.
    textEl.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 20, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 80, y: 50, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 80, y: 50, buttons: 0 }))
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })

    // Middle-click and right-click never pan.
    for (const button of [1, 2]) {
      rectEl.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 20, button, buttons: 2 }))
      document.dispatchEvent(pointerEvent('pointermove', { x: 90, y: 60, buttons: 2 }))
      document.dispatchEvent(pointerEvent('pointerup', { x: 90, y: 60, button, buttons: 0 }))
    }
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })

    // Primary drag on background <rect> DOES pan.
    rectEl.dispatchEvent(pointerEvent('pointerdown', { x: 20, y: 20, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 50, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 70, y: 50, buttons: 0 }))
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 50, y: 30 })
  })

  it('tracks drag threshold, suppresses only trailing pointer clicks after >4px drag, handles pointerleave/buttons===0 teardown, and never swallows keyboard or toolbar clicks', async () => {
    const onDragStateChange = vi.fn()
    const onTargetClick = vi.fn()
    const onZoomChange = vi.fn()
    const { container } = render(() => (
      <PanZoomViewport
        contentSize={{ w: 200, h: 200 }}
        zoom="actual"
        onZoomChange={onZoomChange}
        onDragStateChange={onDragStateChange}
      >
        <div data-testid="clickable" onClick={onTargetClick}>Link node</div>
      </PanZoomViewport>
    ))

    const target = container.querySelector('[data-testid="clickable"]') as HTMLElement
    const zoomInBtn = container.querySelector('button[aria-label="Zoom in"]') as HTMLButtonElement
    await flushAnimationFrames()

    // Small movement <= 4px does NOT suppress click or report drag.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 13, y: 12, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 13, y: 12, buttons: 0 }))
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onDragStateChange).not.toHaveBeenCalled()
    expect(onTargetClick).toHaveBeenCalledTimes(1)

    // Drag > 4px suppresses trailing pointer click (detail: 1).
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 30, y: 10, buttons: 1 }))
    expect(onDragStateChange).toHaveBeenLastCalledWith(true)
    document.dispatchEvent(pointerEvent('pointerup', { x: 30, y: 10, buttons: 0 }))
    expect(onDragStateChange).toHaveBeenLastCalledWith(false)
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onTargetClick).toHaveBeenCalledTimes(1)

    // Drag ending outside via pointerleave does NOT swallow keyboard click (detail: 0),
    // toolbar click (.panzoom-exclude), or a subsequent fresh pointerdown + click.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 40, y: 10, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerleave', { x: 40, y: 10, buttons: 0 }))
    expect(onDragStateChange).toHaveBeenLastCalledWith(false)

    // Keyboard click (detail === 0) on a non-excluded child inside the surface succeeds independently of .panzoom-exclude.
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 0 }))
    expect(onTargetClick).toHaveBeenCalledTimes(2)

    // Keyboard click (detail === 0) on toolbar button immediately succeeds.
    zoomInBtn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 0 }))
    expect(onZoomChange).toHaveBeenCalledWith(1.25)

    // Subsequent fresh click resets suppressNextClick on capture-phase pointerdown.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 15, y: 15, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 15, y: 15, buttons: 0 }))
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onTargetClick).toHaveBeenCalledTimes(3)

    // Mouse button released outside window: pointermove with buttons === 0 invokes shared teardown.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 10, buttons: 1 }))
    expect(onDragStateChange).toHaveBeenLastCalledWith(true)
    document.dispatchEvent(pointerEvent('pointermove', { x: 55, y: 10, buttons: 0 }))
    expect(onDragStateChange).toHaveBeenLastCalledWith(false)
  })

  it('calls resetStyle and removes document listeners on unmount', async () => {
    const removeDocListener = vi.spyOn(document, 'removeEventListener')
    const { container, unmount } = render(() => (
      <PanZoomViewport contentSize={{ w: 100, h: 100 }} zoom="fit" onZoomChange={() => {}}>
        <div>Content</div>
      </PanZoomViewport>
    ))
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()
    expect(surface.style.touchAction).toBe('none')

    unmount()
    expect(surface.style.touchAction).toBe('')
    expect(removeDocListener).toHaveBeenCalledWith('pointermove', expect.any(Function))
    expect(removeDocListener).toHaveBeenCalledWith('pointerup', expect.any(Function))
    expect(removeDocListener).toHaveBeenCalledWith('pointerleave', expect.any(Function))
    expect(removeDocListener).toHaveBeenCalledWith('pointercancel', expect.any(Function))
  })
})

describe('PanZoomImage', () => {
  let blobSeq = 0
  let createObjectUrlSpy: ReturnType<typeof vi.spyOn>
  let revokeObjectUrlSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    blobSeq = 0
    createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:panzoom-img-${++blobSeq}`)
    revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('sizes from onLoad natural dimensions, resets naturalSize and clears prior fitScale when swapping from a large PNG to a percentage-sized SVG, and revokes blob URLs', async () => {
    const ro = installControlledResizeObserver()
    const [source, setSource] = createSignal<{ bytes: Uint8Array, mime: string }>({
      bytes: new Uint8Array(pngBytes(2000, 1000)),
      mime: 'image/png',
    })
    const { container, unmount } = render(() => (
      <PanZoomImage content={source().bytes} mimeType={source().mime} name="preview" />
    ))

    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    const img = container.querySelector('img') as HTMLImageElement
    ro.emit(viewport, 432, 460)

    // Simulate large PNG load.
    Object.defineProperty(img, 'naturalWidth', {
      configurable: true,
      get: () => 2000,
    })
    Object.defineProperty(img, 'naturalHeight', {
      configurable: true,
      get: () => 1000,
    })
    fireEvent.load(img)
    await flushAnimationFrames()

    expect(img.style.width).toBe('2000px')
    expect(img.style.height).toBe('1000px')
    expect(surface.classList.contains(styles.surfaceSized)).toBe(true)
    expect(parseTransform(surface).scale).toBeCloseTo(0.2, 4)

    // Swap to a percentage-sized SVG whose naturalWidth/Height report 0.
    setSource({
      bytes: new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="100%" height="100%"></svg>'),
      mime: 'image/svg+xml',
    })
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:panzoom-img-1')
    expect(createObjectUrlSpy).toHaveBeenCalledTimes(2)

    Object.defineProperty(img, 'naturalWidth', {
      configurable: true,
      get: () => 0,
    })
    Object.defineProperty(img, 'naturalHeight', {
      configurable: true,
      get: () => 0,
    })
    fireEvent.load(img)
    await flushAnimationFrames()

    expect(img.style.maxWidth).toBe('100%')
    expect(img.style.objectFit).toBe('contain')
    expect(surface.classList.contains(styles.surfaceSized)).toBe(false)
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })

    unmount()
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:panzoom-img-2')
  })
})
