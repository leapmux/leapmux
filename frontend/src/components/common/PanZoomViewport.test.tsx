// @vitest-environment jsdom
import type { Size2D, ZoomMode } from './panZoomMath'
import { fireEvent, render } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import * as reducedMotion from '~/lib/prefersReducedMotion'
import { pngBytes } from '~/test-support/imageBytes'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { pointerEvent, stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { PanZoomImage } from './PanZoomImage'
import { PanZoomViewport } from './PanZoomViewport'
import * as styles from './PanZoomViewport.css'
import * as tooltipModule from './Tooltip'

function emitResize(el: HTMLElement, width: number, height: number): void {
  stubBoundingRect(el, width, height)
  triggerResizeObserverForSync(el)
}

const originalResizeObserver = globalThis.ResizeObserver

describe('PanZoomViewport', () => {
  beforeEach(() => {
    vi.spyOn(reducedMotion, 'prefersReducedMotion').mockReturnValue(false)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    globalThis.ResizeObserver = originalResizeObserver
    vi.restoreAllMocks()
  })

  it('applies the last pinch after decode, caps the scale and never replays it after Fit', async () => {
    installControllableResizeObserver()
    vi.stubGlobal('devicePixelRatio', 2)
    const [size, setSize] = createSignal<Size2D | null>(null)
    const [factor, setFactor] = createSignal(2)
    const view = render(() => (
      <PanZoomViewport
        contentSize={size()}
        openingPinch={{ anchor: { x: 0.25, y: 0.5 }, center: { x: 166, y: 244 }, factor: factor() }}
      >
        <div />
      </PanZoomViewport>
    ))
    const viewport = view.container.firstElementChild as HTMLElement
    const surface = view.container.querySelector<HTMLElement>('[data-panzoom-surface]')!
    emitResize(viewport, 432, 460)
    setFactor(1000)
    setSize({ w: 5000, h: 5000 })
    await flushAnimationFrames()
    // At 2x DPR, 50% zoom on this square reaches the 25 MP limit.
    // Its left quarter should sit 50 px left of the stage center.
    expect(parseTransform(surface)).toEqual({ scale: 0.5, x: 1150, y: 0 })
    expect(view.getByTestId('panzoom-label')).toHaveTextContent('50%')
    fireEvent.click(view.getByRole('button', { name: 'Fit to View' }))
    emitResize(viewport, 332, 460)
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 0.06, x: 0, y: 0 })
  })

  it('restores pan after the viewport first becomes measurable', async () => {
    installControllableResizeObserver()
    const state = {
      point: { x: 28, y: 45 },
    }
    const view = render(() => <PanZoomViewport panState={state} contentSize={{ w: 800, h: 600 }}><div /></PanZoomViewport>)
    emitResize(view.container.firstElementChild as HTMLElement, 432, 460)
    await flushAnimationFrames()
    expect(parseTransform(view.container.querySelector<HTMLElement>('[data-panzoom-surface]')!)).toMatchObject({ x: 28, y: 45 })
  })

  it.each(['keyboard', 'toolbar'])('applies a new display limit on repeated %s Actual commands', async (input) => {
    vi.stubGlobal('devicePixelRatio', 1)
    const view = render(() => (
      <PanZoomViewport zoom="actual" contentSize={{ w: 2880, h: 1800 }}>
        <div />
      </PanZoomViewport>
    ))
    const surface = view.container.querySelector<HTMLElement>('[data-panzoom-surface]')!
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBe(1)
    vi.stubGlobal('devicePixelRatio', 3)
    if (input === 'keyboard')
      fireEvent.keyDown(view.container.firstElementChild!, { key: '1' })
    else
      fireEvent.click(view.getByRole('button', { name: 'Actual Size (100%)' }))
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(0.732, 3)
    expect(view.getByTestId('panzoom-label')).toHaveTextContent('73%')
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

    fireEvent.click(container.querySelector('button[aria-label="Zoom In"]')!)
    expect(untrack(zoom)).toBe(1.25)

    fireEvent.click(container.querySelector('button[aria-label="Zoom Out"]')!)
    expect(untrack(zoom)).toBe(1)

    fireEvent.click(container.querySelector('button[aria-label="Actual Size (100%)"]')!)
    expect(untrack(zoom)).toBe('actual')

    fireEvent.click(container.querySelector('button[aria-label="Fit to View"]')!)
    expect(untrack(zoom)).toBe('fit')

    fireEvent.click(container.querySelector(`.${styles.toolbarExtra} button`)!)
    expect(onExtra).toHaveBeenCalledOnce()
  })

  it('fits large content below 0.25 without clipping, recenters on resize, and toggles surfaceSized only when contentSize is non-null', async () => {
    installControllableResizeObserver()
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

    emitResize(viewport, 432, 460)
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
    emitResize(viewport, 832, 460)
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
    const dismissSpy = vi.spyOn(tooltipModule, 'dismissActiveTooltip')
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

    // Pan away a second time while still in 'fit' mode, then click the toolbar Fit button.
    fireEvent.wheel(viewport, { deltaX: -50, deltaY: 30 })
    await flushAnimationFrames()
    expect(parseTransform(surface).x).not.toBe(0)

    dismissSpy.mockClear()
    fireEvent.click(container.querySelector('button[aria-label="Fit to View"]')!)
    await flushAnimationFrames()
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })
    expect(dismissSpy).toHaveBeenCalledTimes(1)
  })

  it('handles Ctrl+wheel and keyboard shortcuts in uncontrolled mode without a zoom prop', async () => {
    installControllableResizeObserver()
    const onZoomChange = vi.fn()
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 400, h: 200 }} onZoomChange={onZoomChange}>
        <div>Uncontrolled content</div>
      </PanZoomViewport>
    ))

    const viewport = container.firstElementChild as HTMLElement
    const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    // 232x260 minus default padding (32 horizontal, 60 vertical) = 200x200 -> fitScale = 0.5 (50%).
    stubBoundingRect(stage, 232, 260)
    stubBoundingRect(surface, 232, 260)
    emitResize(viewport, 232, 260)
    await flushAnimationFrames()

    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('50%')
    expect(parseTransform(surface).scale).toBeCloseTo(0.5, 4)

    let panzoomZoomCount = 0
    const countPanzoomZoom = () => {
      panzoomZoomCount += 1
    }
    surface.addEventListener('panzoomzoom', countPanzoomZoom)

    fireEvent.wheel(viewport, {
      ctrlKey: true,
      deltaY: -40,
      deltaMode: 0,
      clientX: 116,
      clientY: 130,
    })
    await flushAnimationFrames()
    surface.removeEventListener('panzoomzoom', countPanzoomZoom)

    const expectedWheelScale = 0.5 * Math.exp(40 * 0.0025)
    expect(panzoomZoomCount).toBe(1)
    expect(surface.style.transition).toBe('none')
    expect(parseTransform(surface).scale).toBeCloseTo(expectedWheelScale, 4)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe(`${Math.round(expectedWheelScale * 100)}%`)
    expect(onZoomChange).toHaveBeenCalledTimes(1)
    expect(onZoomChange.mock.calls[0]![0]).toBeCloseTo(expectedWheelScale, 4)

    onZoomChange.mockClear()
    fireEvent.keyDown(viewport, { key: '1' })
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(1, 4)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('100%')
    expect(onZoomChange).toHaveBeenLastCalledWith('actual')

    fireEvent.keyDown(viewport, { key: '+' })
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(1.25, 4)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('125%')
    expect(onZoomChange).toHaveBeenLastCalledWith(1.25)

    fireEvent.keyDown(viewport, { key: '-' })
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(1, 4)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('100%')
    expect(onZoomChange).toHaveBeenLastCalledWith(1)

    fireEvent.keyDown(viewport, { key: '0' })
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(0.5, 4)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('50%')
    expect(onZoomChange).toHaveBeenLastCalledWith('fit')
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
    const expectedAfterZeroRect = Math.exp(50 * 0.0025)
    expect(Number.isFinite(afterZeroRect.scale)).toBe(true)
    expect(Number.isFinite(afterZeroRect.x)).toBe(true)
    expect(Number.isFinite(afterZeroRect.y)).toBe(true)
    expect(afterZeroRect.scale).toBeCloseTo(expectedAfterZeroRect, 4)
    expect(untrack(zoom)).toBeCloseTo(expectedAfterZeroRect, 4)
    expect(panzoomZoomCount).toBe(1)
    expect(surface.style.transition).toBe('none')

    // Stubbed non-zero rect: Meta+wheel zooms toward focal point and preserves focal pan without re-zooming.
    panzoomZoomCount = 0
    const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
    stubBoundingRect(viewport, 500, 400)
    stubBoundingRect(stage, 500, 400)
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
    expect(afterFocal.scale).toBeGreaterThan(expectedAfterZeroRect)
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
    const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    stubBoundingRect(viewport, 500, 400)
    stubBoundingRect(stage, 500, 400)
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
    const onTargetClick = vi.fn()
    const onZoomChange = vi.fn()
    const { container } = render(() => (
      <PanZoomViewport
        contentSize={{ w: 200, h: 200 }}
        zoom="actual"
        onZoomChange={onZoomChange}
      >
        <div data-testid="clickable" onClick={onTargetClick}>Link node</div>
      </PanZoomViewport>
    ))

    const target = container.querySelector('[data-testid="clickable"]') as HTMLElement
    const zoomInBtn = container.querySelector('button[aria-label="Zoom In"]') as HTMLButtonElement
    await flushAnimationFrames()

    // Small movement <= 4px does NOT suppress click.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 13, y: 12, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 13, y: 12, buttons: 0 }))
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onTargetClick).toHaveBeenCalledTimes(1)

    // Drag > 4px suppresses trailing pointer click (detail: 1).
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 30, y: 10, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 30, y: 10, buttons: 0 }))
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onTargetClick).toHaveBeenCalledTimes(1)

    // Drag ending outside via pointerleave does NOT swallow keyboard click (detail: 0),
    // toolbar click (.panzoom-exclude), or a subsequent fresh pointerdown + click.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 40, y: 10, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointerleave', { x: 40, y: 10, buttons: 0 }))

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

    // Mouse button released outside window: pointermove with buttons === 0 invokes shared teardown and suppresses trailing click.
    target.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, button: 0, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 10, buttons: 1 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 55, y: 10, buttons: 0 }))
    target.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
    expect(onTargetClick).toHaveBeenCalledTimes(3)
  })

  it('calls resetStyle and removes active document listeners on unmount', async () => {
    const removeDocListener = vi.spyOn(document, 'removeEventListener')
    const { container, unmount } = render(() => (
      <PanZoomViewport contentSize={{ w: 100, h: 100 }} zoom="fit" onZoomChange={() => {}}>
        <div>Content</div>
      </PanZoomViewport>
    ))
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()
    expect(surface.style.touchAction).toBe('none')

    // Start an active pointer session so document listeners are attached before unmount.
    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      x: 10,
      y: 10,
      button: 0,
      buttons: 1,
    }))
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
    globalThis.ResizeObserver = originalResizeObserver
    vi.restoreAllMocks()
  })

  it('sizes from onLoad natural dimensions, resets naturalSize and clears prior fitScale when swapping from a large PNG to a percentage-sized SVG, and revokes blob URLs', async () => {
    installControllableResizeObserver()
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
    emitResize(viewport, 432, 460)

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

    const replacement = container.querySelector('img')!
    expect(replacement).not.toBe(img)
    Object.defineProperty(replacement, 'naturalWidth', {
      configurable: true,
      get: () => 0,
    })
    Object.defineProperty(replacement, 'naturalHeight', {
      configurable: true,
      get: () => 0,
    })
    fireEvent.load(replacement)
    await flushAnimationFrames()

    expect(replacement.style.maxWidth).toBe('100%')
    expect(replacement.style.objectFit).toBe('contain')
    expect(surface.classList.contains(styles.surfaceSized)).toBe(false)
    expect(parseTransform(surface)).toEqual({ scale: 1, x: 0, y: 0 })

    unmount()
    expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:panzoom-img-2')
  })

  it('updates internal zoom when onZoomChange is provided without a controlled zoom prop', async () => {
    const onZoomChange = vi.fn()
    const { container } = render(() => (
      <PanZoomImage
        content={new Uint8Array(pngBytes(200, 100))}
        mimeType="image/png"
        name="uncontrolled"
        onZoomChange={onZoomChange}
      />
    ))
    await flushAnimationFrames()

    fireEvent.click(container.querySelector('button[aria-label="Zoom In"]')!)
    expect(onZoomChange).toHaveBeenCalledWith(1.25)
    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('125%')
  })
})

describe('PanZoomViewport interaction invariants', () => {
  beforeEach(() => {
    vi.spyOn(reducedMotion, 'prefersReducedMotion').mockReturnValue(false)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    globalThis.ResizeObserver = originalResizeObserver
    vi.restoreAllMocks()
  })

  it('keeps discrete mouse wheel zoom gradual, normalizes deltaMode, and snaps without animation on initial mount', async () => {
    const [zoom, setZoom] = createSignal<ZoomMode>('actual')
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 400, h: 200 }} zoom={zoom()} onZoomChange={setZoom}>
        <div>Content</div>
      </PanZoomViewport>
    ))
    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()

    // Initial mount in `'actual'` snaps without transition animation.
    expect(surface.style.transition).toBe('none')

    // Single discrete wheel notch down (deltaY = +100) must not collapse straight to ZOOM_MIN (0.25).
    fireEvent.wheel(viewport, { ctrlKey: true, deltaY: 100, deltaMode: 0 })
    await flushAnimationFrames()
    const afterNotch = parseTransform(surface).scale
    expect(afterNotch).toBeGreaterThan(0.6)
    expect(afterNotch).toBeLessThan(0.95)

    // Line-mode wheel notch (deltaMode = 1, deltaY = -3) zooms noticeably via line normalization.
    fireEvent.wheel(viewport, { ctrlKey: true, deltaY: -3, deltaMode: 1 })
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeGreaterThan(afterNotch * 1.08)
  })

  it('does not preventDefault or stopPropagation on pointerdown and attaches document pointer listeners only while active', async () => {
    const addDocListener = vi.spyOn(document, 'addEventListener')
    const removeDocListener = vi.spyOn(document, 'removeEventListener')
    const childPointerDown = vi.fn()
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 300, h: 200 }} zoom="actual" onZoomChange={() => {}}>
        <div data-testid="child" onPointerDown={childPointerDown}>Target</div>
      </PanZoomViewport>
    ))
    await flushAnimationFrames()

    // Idle viewport registers no permanent document pointermove listener.
    expect(addDocListener.mock.calls.some(([type]) => type === 'pointermove')).toBe(false)

    const child = container.querySelector('[data-testid="child"]') as HTMLElement
    const down = pointerEvent('pointerdown', {
      pointerId: 1,
      x: 20,
      y: 20,
      button: 0,
      buttons: 1,
    })
    child.dispatchEvent(down)
    expect(down.defaultPrevented).toBe(false)
    expect(childPointerDown).toHaveBeenCalledTimes(1)
    expect(addDocListener.mock.calls.some(([type]) => type === 'pointermove')).toBe(true)

    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      x: 20,
      y: 20,
      button: 0,
      buttons: 0,
    }))
    expect(removeDocListener.mock.calls.some(([type]) => type === 'pointermove')).toBe(true)
  })

  it('releases all tracked touch pointers on pointerleave, clamps extreme panning inside the viewport, and ignores resize in actual mode', async () => {
    installControllableResizeObserver()
    const [zoom, setZoom] = createSignal<ZoomMode>('actual')
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 400, h: 200 }} zoom={zoom()} onZoomChange={setZoom}>
        <div data-testid="stage-child">Content</div>
      </PanZoomViewport>
    ))
    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
    expect(stage).not.toBeNull()
    expect(stage?.contains(surface)).toBe(true)

    emitResize(viewport, 432, 460)
    await flushAnimationFrames()

    // Two-finger gesture cut short by pointerleave must clear BOTH pointers in Panzoom.
    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      pointerType: 'touch',
      x: 100,
      y: 100,
    }))
    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 2,
      pointerType: 'touch',
      isPrimary: false,
      x: 160,
      y: 100,
    }))
    document.dispatchEvent(pointerEvent('pointerleave', {
      pointerId: 1,
      pointerType: 'touch',
      x: 100,
      y: 100,
    }))

    // Subsequent single-finger drag must pan without pinching (scale stays 1).
    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 3,
      pointerType: 'touch',
      x: 100,
      y: 100,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 3,
      pointerType: 'touch',
      x: 150,
      y: 100,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 3,
      pointerType: 'touch',
      x: 150,
      y: 100,
    }))
    await flushAnimationFrames()
    expect(parseTransform(surface).scale).toBeCloseTo(1, 4)

    // Extreme wheel pan is clamped so the 400x200 content stays reachable inside the 432x460 viewport.
    fireEvent.wheel(viewport, { deltaX: 50_000, deltaY: 50_000 })
    await flushAnimationFrames()
    const clamped = parseTransform(surface)
    expect(Math.abs(clamped.x)).toBeLessThan(1000)
    expect(Math.abs(clamped.y)).toBeLessThan(1000)

    // Resizing while in `'actual'` mode must NOT refit (neither zoom nor reset/change).
    let zoomEvents = 0
    let resetEvents = 0
    let changeEvents = 0
    const onZoom = () => {
      zoomEvents += 1
    }
    const onReset = () => {
      resetEvents += 1
    }
    const onChange = () => {
      changeEvents += 1
    }
    surface.addEventListener('panzoomzoom', onZoom)
    surface.addEventListener('panzoomreset', onReset)
    surface.addEventListener('panzoomchange', onChange)
    emitResize(viewport, 700, 500)
    await flushAnimationFrames()
    surface.removeEventListener('panzoomzoom', onZoom)
    surface.removeEventListener('panzoomreset', onReset)
    surface.removeEventListener('panzoomchange', onChange)
    expect(zoomEvents).toBe(0)
    expect(resetEvents).toBe(0)
    expect(changeEvents).toBe(0)
  })

  it('dismisses any active anchored tooltip when panning or zooming', async () => {
    const dismissSpy = vi.spyOn(tooltipModule, 'dismissActiveTooltip')
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 300, h: 200 }}>
        <div>Content</div>
      </PanZoomViewport>
    ))
    const viewport = container.firstElementChild as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    await flushAnimationFrames()

    fireEvent.wheel(viewport, { deltaX: 10, deltaY: 10 })
    expect(dismissSpy).toHaveBeenCalledTimes(1)

    fireEvent.keyDown(viewport, { key: 'ArrowRight' })
    expect(dismissSpy).toHaveBeenCalledTimes(2)

    surface.dispatchEvent(pointerEvent('pointerdown', {
      pointerId: 1,
      x: 10,
      y: 10,
      button: 0,
      buttons: 1,
    }))
    document.dispatchEvent(pointerEvent('pointermove', {
      pointerId: 1,
      x: 30,
      y: 10,
      buttons: 1,
    }))
    document.dispatchEvent(pointerEvent('pointerup', {
      pointerId: 1,
      x: 30,
      y: 10,
      buttons: 0,
    }))
    expect(dismissSpy).toHaveBeenCalledTimes(3)
  })

  it('reads computed stage padding for fit-scale math instead of hardcoding default pixel literals', async () => {
    installControllableResizeObserver()
    const { container } = render(() => (
      <PanZoomViewport contentSize={{ w: 1000, h: 1000 }} zoom="fit">
        <div>Content</div>
      </PanZoomViewport>
    ))
    const viewport = container.firstElementChild as HTMLElement
    const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
    const surface = container.querySelector('[data-panzoom-surface]') as HTMLElement
    stage.style.padding = '80px 40px 20px 40px'

    emitResize(viewport, 580, 600)
    await flushAnimationFrames()

    expect(container.querySelector('[data-testid="panzoom-label"]')?.textContent).toBe('50%')
    expect(parseTransform(surface).scale).toBeCloseTo(0.5, 4)
  })

  it('caps toolbar zoom-in to the high-DPI backing-store limit and paints checkerboard on the unscaled stage', async () => {
    const originalDpr = window.devicePixelRatio
    Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: 3 })
    try {
      const [zoom, setZoom] = createSignal<ZoomMode>(0.6)
      const { container } = render(() => (
        <PanZoomViewport contentSize={{ w: 2880, h: 1800 }} zoom={zoom()} onZoomChange={setZoom} checkerboard>
          <div>Content</div>
        </PanZoomViewport>
      ))
      const stage = container.querySelector('[data-panzoom-stage]') as HTMLElement
      expect(stage).toHaveClass(styles.stageCheckerboard)

      fireEvent.click(container.querySelector('[aria-label="Zoom In"]')!)
      await flushAnimationFrames()
      expect(typeof untrack(zoom)).toBe('number')
      expect(untrack(zoom) as number).toBeLessThan(0.8)
      expect(untrack(zoom) as number).toBeGreaterThan(0.6)
    }
    finally {
      Object.defineProperty(window, 'devicePixelRatio', { configurable: true, value: originalDpr })
    }
  })
})
