import type { MarkdownRenderContext } from './renderContext'
import type { LocalMarkdownImageLease } from '~/lib/localMarkdownImages'
import type { MarkdownCarouselSlide } from '~/lib/markdownSegments'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { dismissActiveTooltip } from '~/components/common/Tooltip'
import {
  LOCAL_IMAGE_ALT_ATTRIBUTE,
  LOCAL_IMAGE_ATTRIBUTE,
  LOCAL_IMAGE_CLASS,
  LOCAL_IMAGE_FALLBACK_CLASS,
  LOCAL_LINK_ATTRIBUTE,
} from '~/lib/localLinks'
import * as localImages from '~/lib/localMarkdownImages'
import { RICH_SLOT_ATTRIBUTE } from '~/lib/markdownSegments'
import * as reducedMotion from '~/lib/prefersReducedMotion'
import { _resetMermaidCache } from '~/lib/renderMermaid'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import {
  installControllableIntersectionObserver,
  removeControllableIntersectionObserver,
  triggerIntersectionEntries,
} from '~/test-support/intersectionObserverStub'
import { makeLocalLinkContext } from '~/test-support/markdownTestHelpers'
import { stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { CarouselBlock } from './CarouselBlock'
import * as carouselStyles from './CarouselBlock.css'
import { markdownHtmlSegment } from './markdownEditor/markdownContent.css'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'
import { createRenderReadinessScope } from './renderReadiness'

function htmlSlide(html: string): MarkdownCarouselSlide {
  return {
    segments: [
      { kind: 'html', html },
    ],
  }
}

function localImageHtml(src: string, alt: string): string {
  return `<p><span class="${LOCAL_IMAGE_CLASS}" ${LOCAL_IMAGE_ATTRIBUTE}="${src}" ${LOCAL_IMAGE_ALT_ATTRIBUTE}="${alt}"><span class="${LOCAL_IMAGE_FALLBACK_CLASS}">${alt}</span></span></p>`
}

function mermaidSlide(source: string): MarkdownCarouselSlide {
  return {
    segments: [
      {
        kind: 'mermaid',
        source,
        sourceHtml: `<pre class="highlights"><code>${source}</code></pre>`,
        open: false,
      },
    ],
  }
}

function stubClientWidth(el: HTMLElement, getWidth: () => number): void {
  Object.defineProperty(el, 'clientWidth', {
    configurable: true,
    get: getWidth,
  })
}

describe('CarouselBlock', () => {
  let originalResizeObserver: typeof ResizeObserver

  beforeEach(() => {
    originalResizeObserver = globalThis.ResizeObserver
    _resetMermaidCache()
    vi.spyOn(reducedMotion, 'prefersReducedMotion').mockReturnValue(false)
  })

  afterEach(() => {
    dismissActiveTooltip()
    vi.useRealTimers()
    removeControllableIntersectionObserver()
    vi.unstubAllGlobals()
    globalThis.ResizeObserver = originalResizeObserver
    vi.restoreAllMocks()
  })

  it('renders nothing for an empty finished carousel, unwraps a finished 1-slide carousel, and keeps frame while streaming 0 or 1 slides', () => {
    const emptyDone = render(() => (
      <CarouselBlock slides={[]} open={false} blockKey="c:empty" />
    ))
    expect(emptyDone.container.innerHTML).toBe('')
    emptyDone.unmount()

    const singleDone = render(() => (
      <CarouselBlock
        slides={[
          htmlSlide('<p>Only slide</p>'),
        ]}
        open={false}
        blockKey="c:single"
      />
    ))
    expect(singleDone.container.querySelector('[role="region"]')).toBeNull()
    expect(singleDone.container.textContent).toContain('Only slide')
    singleDone.unmount()

    // Open streaming 0-slide -> 1-slide -> 2-slide resizes cleanly via inner-wrapper ResizeObserver.
    installControllableResizeObserver()
    const [slides, setSlides] = createSignal<MarkdownCarouselSlide[]>([])
    const streaming = render(() => (
      <CarouselBlock slides={slides()} open={true} blockKey="c:stream" />
    ))
    expect(streaming.container.querySelector('[role="region"]')).not.toBeNull()
    expect(streaming.container.textContent).toContain('0 / 0')
    const track = streaming.container.querySelector('[data-carousel-track]') as HTMLElement
    expect(track.style.height).toBe('')

    setSlides([
      htmlSlide('<p>Slide one streaming</p>'),
    ])
    expect(streaming.container.textContent).toContain('1 / 1')
    const slide0 = streaming.container.querySelector('[data-carousel-slide="0"]') as HTMLElement
    expect(slide0.inert).toBe(false)
    expect(slide0.getAttribute('aria-hidden')).toBeNull()

    const inner0 = streaming.container.querySelector('[data-carousel-slide-inner="0"]') as HTMLElement
    stubBoundingRect(inner0, 400, 145)
    triggerResizeObserverForSync(inner0)
    expect(track.style.height).toBe('145px')

    setSlides([
      htmlSlide('<p>Slide one streaming</p>'),
      htmlSlide('<p>Slide two streaming</p>'),
    ])
    expect(streaming.container.textContent).toContain('1 / 2')
    const slide1 = streaming.container.querySelector('[data-carousel-slide="1"]') as HTMLElement
    expect(slide1.inert).toBe(true)
    expect(slide1.getAttribute('aria-hidden')).toBe('true')
    stubBoundingRect(inner0, 400, 210)
    triggerResizeObserverForSync(inner0)
    expect(track.style.height).toBe('210px')
  })

  it('navigates via Prev/Next/dots using scrollTo (never scrollIntoView), manages inert, persists state, clamps on shrink, hides dots > 12, handles chrome keys, and respects prefersReducedMotion', () => {
    const setBlockUiState = vi.fn()
    const [slides, setSlides] = createSignal<MarkdownCarouselSlide[]>([
      htmlSlide('<p>Slide 1 <input data-testid="slide-input" /></p>'),
      htmlSlide('<p>Slide 2</p>'),
      htmlSlide('<p>Slide 3</p>'),
    ])
    const { container } = render(() => (
      <CarouselBlock
        slides={slides()}
        open={false}
        blockKey="c:nav"
        context={{ setBlockUiState }}
      />
    ))

    const track = container.querySelector('[data-carousel-track]') as HTMLElement
    stubClientWidth(track, () => 400)
    const scrollToSpy = vi.fn()
    track.scrollTo = scrollToSpy
    const scrollIntoViewSpy = vi.fn()
    for (const slideEl of container.querySelectorAll<HTMLElement>('[data-carousel-slide]'))
      slideEl.scrollIntoView = scrollIntoViewSpy

    expect(container.querySelector('[title]')).toBeNull()
    expect(container.textContent).toContain('1 / 3')
    expect((container.querySelector('[data-carousel-slide="0"]') as HTMLElement).inert).toBe(false)
    expect((container.querySelector('[data-carousel-slide="1"]') as HTMLElement).inert).toBe(true)

    fireEvent.click(container.querySelector('button[aria-label="Next Slide"]')!)
    expect(container.textContent).toContain('2 / 3')
    expect(setBlockUiState).toHaveBeenCalledWith('c:nav', '1')
    expect(scrollToSpy).toHaveBeenLastCalledWith({ left: 400, behavior: 'smooth' })
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()
    expect((container.querySelector('[data-carousel-slide="0"]') as HTMLElement).inert).toBe(true)
    expect((container.querySelector('[data-carousel-slide="1"]') as HTMLElement).inert).toBe(false)

    fireEvent.click(container.querySelector('button[aria-label="Previous Slide"]')!)
    expect(container.textContent).toContain('1 / 3')
    expect(setBlockUiState).toHaveBeenLastCalledWith('c:nav', '0')
    expect(scrollToSpy).toHaveBeenLastCalledWith({ left: 0, behavior: 'smooth' })
    expect(scrollIntoViewSpy).not.toHaveBeenCalled()
    expect((container.querySelector('[data-carousel-slide="0"]') as HTMLElement).inert).toBe(false)
    expect((container.querySelector('[data-carousel-slide="1"]') as HTMLElement).inert).toBe(true)

    // Keyboard ArrowRight/ArrowLeft/End/Home work on chrome controls, never inside slide content.
    const nextBtn = container.querySelector('button[aria-label="Next Slide"]')!
    fireEvent.keyDown(nextBtn, { key: 'ArrowRight' })
    expect(container.textContent).toContain('2 / 3')
    expect(scrollToSpy).toHaveBeenLastCalledWith({ left: 400, behavior: 'smooth' })
    fireEvent.keyDown(nextBtn, { key: 'ArrowLeft' })
    expect(container.textContent).toContain('1 / 3')
    expect(scrollToSpy).toHaveBeenLastCalledWith({ left: 0, behavior: 'smooth' })
    fireEvent.keyDown(nextBtn, { key: 'End' })
    expect(container.textContent).toContain('3 / 3')
    fireEvent.keyDown(nextBtn, { key: 'Home' })
    expect(container.textContent).toContain('1 / 3')

    const slideInput = container.querySelector('[data-testid="slide-input"]')!
    fireEvent.keyDown(slideInput, { key: 'ArrowRight' })
    expect(container.textContent).toContain('1 / 3')

    // prefersReducedMotion() switches scrollTo behavior to 'auto'.
    vi.mocked(reducedMotion.prefersReducedMotion).mockReturnValue(true)
    fireEvent.click(container.querySelector('button[aria-label="Go to Slide 3"]')!)
    expect(scrollToSpy).toHaveBeenLastCalledWith({ left: 800, behavior: 'auto' })
    expect(container.textContent).toContain('3 / 3')

    // Shrinking slides clamps activeIndex cleanly.
    setSlides([
      htmlSlide('<p>Only 1</p>'),
      htmlSlide('<p>Only 2</p>'),
    ])
    expect(container.textContent).toContain('2 / 2')

    // > 12 slides hides dot indicators.
    const thirteenSlides = Array.from({ length: 13 }, (_, idx) => htmlSlide(`<p>Item ${idx + 1}</p>`))
    const many = render(() => (
      <CarouselBlock slides={thirteenSlides} open={false} blockKey="c:many" />
    ))
    expect(many.container.querySelector('[aria-label="Slide navigation"]')).toBeNull()
    expect(many.container.textContent).toContain('1 / 13')
  })

  it('restores scrollLeft on virtualized remount before enabling IntersectionObserver writes, holds scroll lock with debounced settle and ceiling, reconciles interrupted scrolls, and cancels stale timers', () => {
    vi.useFakeTimers()
    installControllableResizeObserver()
    installControllableIntersectionObserver()
    const setBlockUiState = vi.fn()
    let width = 0

    const slides = [
      htmlSlide('<p>S0</p>'),
      htmlSlide('<p>S1</p>'),
      htmlSlide('<p>S2</p>'),
      htmlSlide('<p>S3</p>'),
    ]

    const { container, unmount } = render(() => (
      <CarouselBlock
        slides={slides}
        open={false}
        blockKey="c:remount"
        context={{
          getBlockUiState: () => '2',
          setBlockUiState,
        }}
      />
    ))

    const track = container.querySelector('[data-carousel-track]') as HTMLElement
    stubClientWidth(track, () => width)
    const scrollToSpy = vi.fn()
    track.scrollTo = scrollToSpy

    const slide0 = container.querySelector('[data-carousel-slide="0"]') as HTMLElement
    const slide1 = container.querySelector('[data-carousel-slide="1"]') as HTMLElement

    // Before first non-zero width restoration, premature IO for slide 0 must NOT clobber persisted index 2.
    triggerIntersectionEntries([
      { target: slide0, isIntersecting: true, intersectionRatio: 0.9 },
    ])
    expect(container.textContent).toContain('3 / 4')

    // First non-zero width restores scrollLeft = 2 * 400 = 800 and enables IO writes.
    width = 400
    stubBoundingRect(track, 400, 200)
    triggerResizeObserverForSync(track)
    vi.advanceTimersToNextFrame()
    expect(track.scrollLeft).toBe(800)

    // Jump from slide 2 -> slide 0 (programmatic lock held across intermediate slide 1).
    fireEvent.click(container.querySelector('button[aria-label="Go to Slide 1"]')!)
    expect(container.textContent).toContain('1 / 4')
    triggerIntersectionEntries([
      { target: slide1, isIntersecting: true, intersectionRatio: 0.85 },
    ])
    expect(container.textContent).toContain('1 / 4')

    // Scroll events re-arm the 150ms settle debounce past the initial 500ms window, up to the 2500ms ceiling.
    for (let t = 0; t < 10; t++) {
      vi.advanceTimersByTime(100)
      track.dispatchEvent(new Event('scroll'))
    }
    // Still locked at 1000ms: intermediate slide 1 intersection is still ignored.
    triggerIntersectionEntries([
      { target: slide1, isIntersecting: true, intersectionRatio: 0.85 },
    ])
    expect(container.textContent).toContain('1 / 4')

    // User interrupts scroll and stops on slide 1 (scrollLeft = 400): after 150ms quiet settle, activeIndex reconciles to 1.
    track.scrollLeft = 400
    vi.advanceTimersByTime(150)
    expect(container.textContent).toContain('2 / 4')
    expect(slide1.inert).toBe(false)
    expect(setBlockUiState).toHaveBeenLastCalledWith('c:remount', '1')

    // Consecutive jumps cancel prior timers, and ceiling releases at 2500ms even if scroll keeps firing.
    fireEvent.click(container.querySelector('button[aria-label="Go to Slide 4"]')!)
    expect(container.textContent).toContain('4 / 4')
    fireEvent.click(container.querySelector('button[aria-label="Go to Slide 3"]')!)
    expect(container.textContent).toContain('3 / 4')
    track.scrollLeft = 1200 // landed on slide 3
    for (let t = 0; t < 24; t++) {
      vi.advanceTimersByTime(100)
      track.dispatchEvent(new Event('scroll'))
    }
    // Still locked at 2400ms.
    expect(container.textContent).toContain('3 / 4')
    // 2500ms ceiling fires and reconciles to slide 3 (1200 / 400 = 3).
    vi.advanceTimersByTime(100)
    expect(container.textContent).toContain('4 / 4')

    // Unmount while locked cancels pending timers without reconciling after teardown.
    fireEvent.click(container.querySelector('button[aria-label="Go to Slide 1"]')!)
    const callsBeforeUnmount = setBlockUiState.mock.calls.length
    expect(vi.getTimerCount()).toBeGreaterThan(0)
    unmount()
    expect(vi.getTimerCount()).toBe(0)
    vi.advanceTimersByTime(3000)
    expect(setBlockUiState).toHaveBeenCalledTimes(callsBeforeUnmount)
  })

  it('pages once per horizontal wheel gesture and leaves vertical scroll, zoom, and nested scrollers alone', () => {
    vi.useFakeTimers()
    const { container } = render(() => (
      <CarouselBlock
        slides={[htmlSlide('<pre>Wide</pre>'), htmlSlide('Two'), htmlSlide('Three')]}
        open={false}
        blockKey="wheel"
      />
    ))
    const track = container.querySelector<HTMLElement>('[data-carousel-track]')!
    const wide = container.querySelector('pre')!
    wide.style.overflowX = 'auto'
    Object.defineProperty(wide, 'scrollWidth', { value: 600 })
    stubClientWidth(wide, () => 200)
    const wheel = (target: HTMLElement, deltaX: number, deltaY = 0, ctrlKey = false) => {
      const event = new WheelEvent('wheel', { bubbles: true, cancelable: true, deltaX, deltaY })
      // The happy-dom WheelEvent constructor discards modifier keys.
      Object.defineProperty(event, 'ctrlKey', { value: ctrlKey })
      target.dispatchEvent(event)
      return event.defaultPrevented
    }
    expect(wheel(wide, 120)).toBe(false)
    expect(wheel(track, 100, 200)).toBe(false)
    expect(wheel(track, 120, 0, true)).toBe(false)
    expect(wheel(track, 30)).toBe(true)
    expect(container).toHaveTextContent('1 / 3')
    wheel(track, 75)
    wheel(track, 200)
    expect(container).toHaveTextContent('2 / 3')
    vi.advanceTimersByTime(300)
    wheel(track, 120)
    expect(container).toHaveTextContent('3 / 3')
    vi.advanceTimersByTime(300)
    wheel(track, -120)
    expect(container).toHaveTextContent('2 / 3')
  })

  it('locks active-slide height immediately in standalone views, collapses inactive slides until initialSettled on chat rows, handles async Slide 0 readiness, resizes deferred slides, and permanently latches initialSettled', async () => {
    installControllableResizeObserver()

    // 1. Standalone view (no readiness): initialSettled starts true, height locks immediately (capped at 480px).
    const standalone = render(() => (
      <CarouselBlock
        slides={[
          htmlSlide('<p>Short</p>'),
          htmlSlide('<p>Very tall</p>'),
        ]}
        open={false}
        blockKey="c:standalone"
      />
    ))
    const stInner0 = standalone.container.querySelector('[data-carousel-slide-inner="0"]') as HTMLElement
    const stTrack = standalone.container.querySelector('[data-carousel-track]') as HTMLElement
    const stSlide1 = standalone.container.querySelector('[data-carousel-slide="1"]') as HTMLElement
    expect(stSlide1.classList.contains(carouselStyles.slideCollapsed)).toBe(false)
    stubBoundingRect(stInner0, 400, 620)
    triggerResizeObserverForSync(stInner0)
    expect(stTrack.style.height).toBe('480px')
    standalone.unmount()

    // 2. Chat row with synchronously ready plain-text Slide 0 and taller Slide 1:
    //    Before post-mount microtask, inactive Slide 1 is collapsed and trackEl height is unset;
    //    after microtask, batch() measures Slide 0 and unlocks Slide 1 in one commit.
    const { readiness: syncReadiness, dispose: disposeSync } = createRoot(dispose => ({
      readiness: createRenderReadinessScope(),
      dispose,
    }))
    try {
      const syncRow = render(() => (
        <CarouselBlock
          slides={[
            htmlSlide('<p>Sync slide 0</p>'),
            htmlSlide('<p>Taller slide 1</p>'),
          ]}
          open={false}
          blockKey="c:sync-row"
          context={{ readiness: syncReadiness }}
        />
      ))
      const syncInner0 = syncRow.container.querySelector('[data-carousel-slide-inner="0"]') as HTMLElement
      stubBoundingRect(syncInner0, 400, 130)
      const syncTrack = syncRow.container.querySelector('[data-carousel-track]') as HTMLElement
      const syncSlide1 = syncRow.container.querySelector('[data-carousel-slide="1"]') as HTMLElement

      expect(syncReadiness.pending()).toBe(false)
      expect(syncSlide1.classList.contains(carouselStyles.slideCollapsed)).toBe(true)
      expect(syncTrack.style.height).toBe('')

      await Promise.resolve()
      expect(syncSlide1.classList.contains(carouselStyles.slideCollapsed)).toBe(false)
      expect(syncTrack.style.height).toBe('130px')
      syncRow.unmount()
    }
    finally {
      disposeSync()
    }

    // 3. Chat row with async Slide 0 local image + deferred Slide 2 + 0 -> 3 -> 1 evicted Slide 0 re-entry.
    const pendingResolvers = new Map<string, Array<(lease: LocalMarkdownImageLease) => void>>()
    const acquireSpy = vi.spyOn(localImages, 'acquireLocalMarkdownImage').mockImplementation((req) => {
      return new Promise<LocalMarkdownImageLease>((resolve) => {
        const list = pendingResolvers.get(req.rawSrc) ?? []
        list.push(resolve)
        pendingResolvers.set(req.rawSrc, list)
      })
    })
    vi.spyOn(localImages, 'peekLocalMarkdownImage').mockReturnValue(undefined)

    const { readiness: asyncReadiness, dispose: disposeAsync } = createRoot(dispose => ({
      readiness: createRenderReadinessScope(),
      dispose,
    }))
    const localCtx = makeLocalLinkContext()
    try {
      const asyncSlides = [
        htmlSlide(localImageHtml('./img0.png', 'Img 0')),
        htmlSlide(localImageHtml('./img1.png', 'Img 1')),
        htmlSlide(localImageHtml('./img2.png', 'Img 2')),
        htmlSlide(localImageHtml('./img3.png', 'Img 3')),
      ]

      const asyncRow = render(() => (
        <MarkdownLocalLinkProvider value={localCtx}>
          <CarouselBlock
            slides={asyncSlides}
            open={false}
            blockKey="c:async-row"
            context={{ readiness: asyncReadiness }}
          />
        </MarkdownLocalLinkProvider>
      ))

      const inner0 = asyncRow.container.querySelector('[data-carousel-slide-inner="0"]') as HTMLElement
      const inner2 = asyncRow.container.querySelector('[data-carousel-slide-inner="2"]') as HTMLElement
      stubBoundingRect(inner0, 400, 220)
      const track = asyncRow.container.querySelector('[data-carousel-track]') as HTMLElement
      const slide1 = asyncRow.container.querySelector('[data-carousel-slide="1"]') as HTMLElement

      // Only ±1 neighbors (slides 0 and 1) hydrate; slides 2 and 3 remain deferred.
      expect(pendingResolvers.has('./img0.png')).toBe(true)
      expect(pendingResolvers.has('./img1.png')).toBe(true)
      expect(pendingResolvers.has('./img2.png')).toBe(false)
      expect(pendingResolvers.has('./img3.png')).toBe(false)

      // Only Slide 0 reports readiness; post-mount microtask must NOT latch while Slide 0 is pending.
      expect(asyncReadiness.pending()).toBe(true)
      await Promise.resolve()
      expect(asyncReadiness.pending()).toBe(true)
      expect(slide1.classList.contains(carouselStyles.slideCollapsed)).toBe(true)

      // Resolving Slide 0 makes readiness measurable and latches initialSettled (even while Slide 1 is still pending).
      const resolve0 = pendingResolvers.get('./img0.png')!.shift()!
      resolve0({
        result: {
          kind: 'ok',
          url: 'blob:img0',
          resolvedPath: '/repo/docs/img0.png',
          width: 200,
          height: 150,
        },
        release: vi.fn(),
      })
      await vi.waitFor(() => expect(asyncReadiness.measurable()).toBe(true))
      expect(slide1.classList.contains(carouselStyles.slideCollapsed)).toBe(false)
      expect(track.style.height).toBe('220px')

      // Navigating 0 -> 3 transitions Slide 0 from full -> defer; navigating 3 -> 1 re-enters Slide 0
      // with uncached image (peek returns undefined) and MUST NEVER flip parent readiness.pending() back to true.
      fireEvent.click(asyncRow.container.querySelector('button[aria-label="Go to Slide 4"]')!)
      expect(pendingResolvers.has('./img2.png')).toBe(true)
      expect(pendingResolvers.has('./img3.png')).toBe(true)

      const callsBeforeReentry = acquireSpy.mock.calls.filter(([req]) => req.rawSrc === './img0.png').length
      fireEvent.click(asyncRow.container.querySelector('button[aria-label="Go to Slide 2"]')!)
      const callsAfterReentry = acquireSpy.mock.calls.filter(([req]) => req.rawSrc === './img0.png').length
      expect(callsAfterReentry).toBeGreaterThan(callsBeforeReentry)
      expect(asyncReadiness.pending()).toBe(false)

      // Navigating to deferred slide 2 and resizing its inner wrapper updates trackHeight.
      fireEvent.click(asyncRow.container.querySelector('button[aria-label="Go to Slide 3"]')!)
      stubBoundingRect(inner2, 400, 310)
      triggerResizeObserverForSync(inner2)
      expect(track.style.height).toBe('310px')
      asyncRow.unmount()
    }
    finally {
      disposeAsync()
    }
  })

  it('scopes Mermaid defer/readiness across slides, renders nested Mermaid in nestedSlots, preserves live context getters via withRenderReadiness, and obeys premeasureMode and nonInteractive', async () => {
    const requests = recordWorkerRequests('lib/mermaidWorker.ts')
    const peekSpy = vi.spyOn(localImages, 'peekLocalMarkdownImage').mockReturnValue({
      result: { kind: 'ok', url: 'blob:cached', resolvedPath: '/repo/docs/cached.png' },
      release: vi.fn(),
    })
    const probeSpy = vi.spyOn(localImages, 'probeLocalMarkdownImageDimensions').mockResolvedValue({ width: 100, height: 80 })
    const localCtx = makeLocalLinkContext()

    const slides: MarkdownCarouselSlide[] = [
      htmlSlide(localImageHtml('./s0.png', 'S0')),
      {
        segments: [
          {
            kind: 'html',
            html: `<blockquote><div ${RICH_SLOT_ATTRIBUTE}="0"></div></blockquote>`,
            nestedSlots: {
              0: {
                kind: 'mermaid',
                source: 'flowchart LR\n  NestedA --> NestedB',
                sourceHtml: '<pre><code>flowchart LR\n  NestedA --&gt; NestedB</code></pre>',
                open: false,
              },
            },
          },
        ],
      },
      mermaidSlide('flowchart LR\n  Slide2A --> Slide2B'),
      htmlSlide(localImageHtml('./s3.png', 'S3')),
    ]

    // premeasureMode: zero buttons, only active slide hydrates/probes, and deferred slides skip peekLocalMarkdownImage <img> injection.
    const pre = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <CarouselBlock
          slides={slides}
          open={false}
          blockKey="c:pre"
          context={{ premeasureMode: true }}
        />
      </MarkdownLocalLinkProvider>
    ))
    await settleWorkerReplies()
    expect(pre.container.querySelectorAll('button')).toHaveLength(0)
    expect(requests).toHaveLength(0) // slide 1 and slide 2 Mermaid are deferred in premeasureMode when activeIndex === 0
    const slide0Img = pre.container.querySelector('[data-carousel-slide="0"] img') as HTMLImageElement | null
    expect(slide0Img).not.toBeNull()
    expect(slide0Img?.getAttribute('src')).toBe('blob:cached')
    expect(peekSpy).toHaveBeenCalledWith(expect.objectContaining({ rawSrc: './s0.png' }))
    expect(peekSpy).not.toHaveBeenCalledWith(expect.objectContaining({ rawSrc: './s3.png' }))
    expect(probeSpy).not.toHaveBeenCalled()
    expect(pre.container.querySelector('[data-carousel-slide="3"] img')).toBeNull()
    expect(pre.container.querySelector(`[data-carousel-slide="3"] .${LOCAL_IMAGE_FALLBACK_CLASS}`)).not.toBeNull()
    pre.unmount()

    // premeasureMode cache miss probes dimensions only for the active slide (./s0.png), never deferred slides (./s3.png).
    peekSpy.mockReturnValue(undefined)
    probeSpy.mockClear()
    const preMiss = render(() => (
      <MarkdownLocalLinkProvider value={localCtx}>
        <CarouselBlock
          slides={slides}
          open={false}
          blockKey="c:pre-miss"
          context={{ premeasureMode: true }}
        />
      </MarkdownLocalLinkProvider>
    ))
    await vi.waitFor(() =>
      expect(preMiss.container.querySelector('[data-carousel-slide="0"] [data-local-image-premeasure-box]')).not.toBeNull(),
    )
    expect(probeSpy).toHaveBeenCalledWith(expect.objectContaining({ rawSrc: './s0.png' }), expect.any(AbortSignal))
    expect(probeSpy).not.toHaveBeenCalledWith(expect.objectContaining({ rawSrc: './s3.png' }), expect.any(AbortSignal))
    expect(preMiss.container.querySelector('[data-carousel-slide="3"] [data-local-image-premeasure-box]')).toBeNull()
    expect(preMiss.container.querySelector('[data-carousel-slide="3"] img')).toBeNull()
    expect(preMiss.container.querySelector(`[data-carousel-slide="3"] .${LOCAL_IMAGE_FALLBACK_CLASS}`)).not.toBeNull()
    preMiss.unmount()

    // nonInteractive omits header toolbar completely.
    const nonInt = render(() => (
      <CarouselBlock slides={slides} open={false} blockKey="c:nonint" nonInteractive />
    ))
    expect(nonInt.container.querySelector('button')).toBeNull()
    expect(nonInt.container.textContent).not.toContain('1 / 4')
    nonInt.unmount()

    // Live context getters stay reactive via withRenderReadiness (never spread) and nested Mermaid on slide 1 renders while slide 2 stays deferred.
    const [createdAt, setCreatedAt] = createSignal('2026-05-01T00:00:00Z')
    let createdAtReads = 0
    const liveContext: MarkdownRenderContext = {}
    Object.defineProperty(liveContext, 'createdAt', {
      enumerable: true,
      configurable: true,
      get() {
        createdAtReads++
        return createdAt()
      },
    })

    const hold = holdWorkerReplies('lib/mermaidWorker.ts')
    const visible = render(() => (
      <CarouselBlock slides={slides} open={false} blockKey="c:live" context={liveContext} />
    ))
    await settleWorkerReplies()
    // Slide 1 (neighbor) nested Mermaid dispatched; Slide 2 (index 2 > activeIndex + 1) deferred.
    expect(requests).toHaveLength(1)
    await hold.release()
    expect(visible.container.querySelector('[data-carousel-slide="1"] [data-mermaid-block] svg')).not.toBeNull()
    expect(visible.container.querySelector('[data-carousel-slide="2"] [data-mermaid-block] svg')).toBeNull()

    const readsBeforeUpdate = createdAtReads
    setCreatedAt('2026-06-01T00:00:00Z')
    expect(createdAtReads).toBeGreaterThan(readsBeforeUpdate)
    visible.unmount()
  })

  it('shares one slide across expansion, finds HTML and Mermaid slides, and dismisses on local links', async () => {
    const onLocalActivate = vi.fn()
    const localCtx = makeLocalLinkContext({ onActivate: onLocalActivate })
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))

    const slides: MarkdownCarouselSlide[] = [
      htmlSlide(`<p>Alpha overview <span ${LOCAL_LINK_ATTRIBUTE}="./guide.md">Guide</span></p>`),
      htmlSlide('<p>Beta details</p>'),
      mermaidSlide('flowchart LR\n  Start --> UNIQUE_MERMAID_TOKEN'),
    ]

    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider value={localCtx}>
          <CarouselBlock
            slides={slides}
            open={false}
            blockKey="c:expand"
            context={{ readiness }}
          />
        </MarkdownLocalLinkProvider>
      ))
      await Promise.resolve()
      expect(readiness.pending()).toBe(false)

      const hold = holdWorkerReplies('lib/mermaidWorker.ts')
      const next = container.querySelector('button[aria-label="Next Slide"]')!
      fireEvent.click(next)
      fireEvent.click(container.querySelector('button[aria-label="Expand Slides"]')!)
      const dialog = screen.getByTestId('carousel-expand-dialog')
      expect(container.contains(dialog)).toBe(false)
      expect(readiness.pending()).toBe(false)
      await hold.release()
      const active = () => dialog.querySelector('[data-carousel-slide]:not([inert])')
      expect(active()).toHaveTextContent('Beta details')
      fireEvent.keyDown(dialog, { key: ']' })
      expect(active()).toHaveAttribute('data-carousel-slide', '2')
      fireEvent.keyDown(dialog, { key: '[' })
      expect(active()).toHaveTextContent('Beta details')
      expect(dialog.querySelector('button[aria-label="Expand Slides"]')).toBeNull()
      expect(dialog.querySelector('input')).toBeNull()
      expect(dialog.querySelectorAll('[aria-label="Slide navigation"] button')).toHaveLength(3)
      fireEvent.click(dialog.querySelector('button[aria-label="Previous Slide"]')!)
      expect(active()).toHaveTextContent('Alpha overview')
      expect(container.textContent).toContain('1 / 3')
      fireEvent.click(dialog.querySelector('button[aria-label="Search Slides"]')!)
      const searchInput = dialog.querySelector('input[type="search"]')!
      fireEvent.input(searchInput, { target: { value: 'Beta details' } })
      expect(dialog.textContent).toContain('1 of 3 slides')
      expect(active()).toHaveTextContent('Beta details')
      fireEvent.input(searchInput, { target: { value: 'NO_SUCH_TERM_XYZ' } })
      expect(dialog.textContent).toContain('0 of 3 slides')
      expect(active()).toHaveTextContent('Beta details')
      fireEvent.input(searchInput, { target: { value: 'unique_mermaid_token' } })
      expect(dialog.textContent).toContain('1 of 3 slides')
      expect(active()).toHaveAttribute('data-carousel-slide', '2')
      fireEvent.input(searchInput, { target: { value: 'a' } })
      fireEvent.keyDown(searchInput, { key: 'Enter' })
      expect(active()).toHaveTextContent('Alpha overview')
      fireEvent.keyDown(searchInput, { key: 'Enter', shiftKey: true })
      expect(active()).toHaveAttribute('data-carousel-slide', '2')
      fireEvent.keyDown(searchInput, { key: 'Escape' })
      expect(dialog.querySelector('input')).toBeNull()
      expect(container.textContent).toContain('3 / 3')
      fireEvent.click(dialog.querySelector('button[aria-label="Go to Slide 1"]')!)
      const localLink = dialog.querySelector(`[${LOCAL_LINK_ATTRIBUTE}="./guide.md"]`)!
      fireEvent.click(localLink)
      expect(onLocalActivate).toHaveBeenCalledWith('./guide.md')
      expect(screen.queryByTestId('carousel-expand-dialog')).toBeNull()
    }
    finally {
      dispose()
    }
  })

  it('syncs track scrollLeft on external getBlockUiState updates, shows Mermaid skeletons on non-initial slides, overrides rowOffscreen in Expand dialog, and styles unwrapped single slides', async () => {
    // 1. RIPPLE-7: finished 1-slide CarouselBlock wraps HTML with markdownHtmlSegment class.
    const single = render(() => (
      <CarouselBlock
        slides={[
          htmlSlide('<p>Only slide</p>'),
        ]}
        open={false}
        blockKey="c:single-class"
      />
    ))
    expect(single.container.querySelector(`.${markdownHtmlSegment}`)).not.toBeNull()
    single.unmount()

    // 2. TRAPS-13: external getBlockUiState update syncs trackEl.scrollLeft.
    const [stored, setStored] = createSignal<string | undefined>('0')
    const syncView = render(() => (
      <CarouselBlock
        slides={[
          htmlSlide('<p>S0</p>'),
          htmlSlide('<p>S1</p>'),
          htmlSlide('<p>S2</p>'),
        ]}
        open={false}
        blockKey="c:ext-sync"
        context={{
          getBlockUiState: () => stored(),
        }}
      />
    ))
    const track = syncView.container.querySelector('[data-carousel-track]') as HTMLElement
    Object.defineProperty(track, 'clientWidth', { configurable: true, value: 400 })
    setStored('2')
    expect(track.scrollLeft).toBe(800)
    // Clearing external stored state (e.g. switching to a revision with no stored slide) resets back to slide 0.
    setStored(undefined)
    expect(track.scrollLeft).toBe(0)
    syncView.unmount()

    // 3. WRAPPERS-2 + WRAPPERS-3: non-initial slide draws its own Mermaid skeleton (not blank),
    // and Expand dialog overrides rowOffscreen to false so modal diagrams do not get deprioritized.
    const hold = holdWorkerReplies('lib/mermaidWorker.ts')
    const { readiness, dispose } = createRoot(disposeRoot => ({
      readiness: createRenderReadinessScope(),
      dispose: disposeRoot,
    }))
    try {
      const view = render(() => (
        <CarouselBlock
          slides={[
            htmlSlide('<p>Slide 0</p>'),
            mermaidSlide('flowchart LR\n  SlowA --> SlowB'),
          ]}
          open={false}
          blockKey="c:skel-dialog"
          context={{
            readiness,
            rowOffscreen: () => true,
          }}
        />
      ))
      await Promise.resolve()
      // Slide 1 (non-initial) has no parent readiness scope, so it shows its own pending skeleton!
      expect(view.container.querySelector('[data-carousel-slide="1"] [data-testid="mermaid-pending"]')).not.toBeNull()

      // Expand dialog overrides rowOffscreen so it is never throttled by background row offscreen state.
      fireEvent.click(view.container.querySelector('button[aria-label="Expand Slides"]')!)
      const dialog = screen.getByTestId('carousel-expand-dialog')
      expect(dialog.querySelector('[data-testid="mermaid-pending"]')).not.toBeNull()
      await hold.release()
      expect(dialog.querySelector('[data-mermaid-block] svg')).not.toBeNull()
      view.unmount()
    }
    finally {
      dispose()
    }
  })

  it('keeps the current slide when the context changes and stores no slide', () => {
    // A context without `getBlockUiState`, as of a preview, holds no slide. A new context object is then no request for slide 0.
    const [context, setContext] = createSignal<MarkdownRenderContext>({
      rowOffscreen: () => false,
    })
    const view = render(() => (
      <CarouselBlock
        slides={[
          htmlSlide('<p>S0</p>'),
          htmlSlide('<p>S1</p>'),
          htmlSlide('<p>S2</p>'),
        ]}
        open={false}
        blockKey="c:no-store"
        context={context()}
      />
    ))
    fireEvent.keyDown(view.getByRole('button', { name: 'Expand Slides' }), { key: 'End' })
    expect(view.container.textContent).toContain('3 / 3')
    for (let change = 1; change <= 2; change++) {
      setContext({
        rowOffscreen: () => false,
      })
      expect(view.container.textContent, `after context change ${change}`).toContain('3 / 3')
    }
  })
})
