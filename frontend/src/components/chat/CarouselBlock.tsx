import type { Accessor, JSX } from 'solid-js'
import type { MarkdownImageHydrationMode } from './markdownHtmlSegment'
import type { MarkdownRenderContext } from './renderContext'
import type { RenderReadinessScope } from './renderReadiness'
import type {
  MarkdownCarouselSlide,
  MarkdownSlideSegment,
} from '~/lib/markdownSegments'
import {
  batch,
  createEffect,
  createMemo,
  createRenderEffect,
  createSignal,
  Index,
  Match,
  on,
  onCleanup,
  onMount,
  Show,
  Switch,
  untrack,
} from 'solid-js'
import { Portal } from 'solid-js/web'
import { Dialog } from '~/components/common/Dialog'
import { viewerStep } from '~/components/common/viewerStep'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './CarouselBlock.css'
import { CarouselNavigation, positionLabel } from './CarouselNavigation'
import { markdownContent, markdownHtmlSegment } from './markdownEditor/markdownContent.css'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'
import { MarkdownSegmentList } from './MarkdownSegmentList'
import { ISOLATED_DOCUMENT_CONTEXT_OVERRIDES, overlayRenderContext } from './renderContext'
import { createRenderReadinessScope, useRenderReadiness, useReplacingReadiness } from './renderReadiness'
import * as cardStyles from './richMarkdownCard.css'
import { useCarouselGestures } from './useCarouselGestures'

const INTERSECTION_THRESHOLD = 0.55
const SCROLL_SETTLE_INITIAL_MS = 500
const SCROLL_SETTLE_DEBOUNCE_MS = 150
const SCROLL_SETTLE_CEILING_MS = 2_500

function clampSlideIndex(index: number, slideCount: number): number {
  if (slideCount <= 0)
    return 0
  return Math.max(0, Math.min(index, slideCount - 1))
}

function parseStoredSlideIndex(raw: string | undefined): number {
  if (raw === undefined)
    return 0
  const parsed = Number.parseInt(raw, 10)
  return Number.isFinite(parsed) && parsed >= 0
    ? parsed
    : 0
}

function measureInnerHeight(el: HTMLElement): number {
  const rectHeight = el.getBoundingClientRect().height
  if (rectHeight > 0)
    return rectHeight
  if (el.offsetHeight > 0)
    return el.offsetHeight
  return el.scrollHeight
}

function measureObserverHeight(entry: ResizeObserverEntry, el: HTMLElement): number {
  const borderBox = entry.borderBoxSize?.[0]?.blockSize
  if (borderBox !== undefined && borderBox > 0)
    return borderBox
  if (entry.contentRect.height > 0)
    return entry.contentRect.height
  return measureInnerHeight(el)
}

function extractHtmlText(html: string): string {
  if (!html)
    return ''
  const template = document.createElement('template')
  template.innerHTML = html
  return template.content.textContent ?? ''
}

function collectSegmentSearchText(segment: MarkdownSlideSegment, parts: string[]): void {
  if (segment.kind === 'html') {
    const text = extractHtmlText(segment.html)
    if (text)
      parts.push(text)
    if (segment.nestedSlots) {
      for (const nested of Object.values(segment.nestedSlots))
        collectSegmentSearchText(nested, parts)
    }
    return
  }
  if (segment.source)
    parts.push(segment.source)
}

function extractSlideSearchText(slide: MarkdownCarouselSlide): string {
  const parts: string[] = []
  for (const segment of slide.segments)
    collectSegmentSearchText(segment, parts)
  return parts.join('\n')
}

interface CarouselHeightLatch {
  hasParentReadiness: boolean
  initialSettled: Accessor<boolean>
  initialSlideReadiness: RenderReadinessScope | undefined
  collapseInactive: Accessor<boolean>
  explicitTrackHeight: Accessor<string | undefined>
  registerSlideInner: (index: number, el: HTMLElement) => void
}

/**
 * Own the adaptive active-slide height measurement and initial-slide readiness
 * latch so only Slide `initialActiveIndex` holds the parent chat row's initial
 * reveal while off-screen slides collapse to `height: 0` until it settles.
 */
function createCarouselHeightLatch(opts: {
  context: Accessor<MarkdownRenderContext | undefined>
  isPremeasure: Accessor<boolean>
  initialActiveIndex: number
  activeIndex: Accessor<number>
}): CarouselHeightLatch {
  const hasParentReadiness = untrack(() => opts.context()?.readiness !== undefined)
  const [initialSettled, setInitialSettled] = createSignal(!hasParentReadiness)
  const initialSlideReadiness = hasParentReadiness
    ? createRenderReadinessScope()
    : undefined

  if (initialSlideReadiness) {
    useRenderReadiness(opts.context, () => !initialSettled() && initialSlideReadiness.pending())
    useReplacingReadiness(opts.context, initialSlideReadiness.replacing)
  }

  const [trackHeight, setTrackHeight] = createSignal<number | undefined>(undefined)
  const slideInnerEls = new Map<number, HTMLElement>()
  const [innerRefsVersion, setInnerRefsVersion] = createSignal(0)

  const activeSlideInnerEl = createMemo(() => {
    innerRefsVersion()
    return slideInnerEls.get(opts.activeIndex())
  })

  const applyMeasuredHeight = (rawHeight: number) => {
    if (rawHeight > 0)
      setTrackHeight(Math.min(Math.ceil(rawHeight), cardStyles.MAX_RICH_BLOCK_HEIGHT_PX))
    else
      setTrackHeight(undefined)
  }

  const collapseInactive = () => opts.isPremeasure() || !initialSettled()

  const latchInitialSettled = () => {
    if (untrack(initialSettled))
      return
    batch(() => {
      if (!untrack(opts.isPremeasure)) {
        const innerEl = untrack(activeSlideInnerEl)
        applyMeasuredHeight(innerEl
          ? measureInnerHeight(innerEl)
          : 0)
      }
      setInitialSettled(true)
    })
  }

  if (initialSlideReadiness) {
    let sawInitialPending = false
    let disposed = false
    onCleanup(() => {
      disposed = true
    })

    createEffect(() => {
      if (initialSettled())
        return
      if (opts.activeIndex() !== opts.initialActiveIndex) {
        latchInitialSettled()
        return
      }
      const isPending = initialSlideReadiness.pending()
      if (isPending)
        sawInitialPending = true
      else if (sawInitialPending)
        latchInitialSettled()
    })

    onMount(() => {
      queueMicrotask(() => {
        if (disposed || untrack(initialSettled))
          return
        if (!initialSlideReadiness.pending())
          latchInitialSettled()
      })
    })
  }

  // Track the active slide's inner content wrapper height separately from track width.
  // Skip observer allocation entirely while inactive slides are collapsed (premeasure or
  // before `initialSettled` latches) so no dead ResizeObserver or duplicate read runs.
  createEffect(() => {
    if (collapseInactive())
      return
    const innerEl = activeSlideInnerEl()
    if (!innerEl) {
      setTrackHeight(undefined)
      return
    }
    applyMeasuredHeight(measureInnerHeight(innerEl))

    const ro = createRafResizeObserver((entries) => {
      if (untrack(collapseInactive))
        return
      const entry = entries.find(item => item.target === innerEl)
      if (!entry)
        return
      applyMeasuredHeight(measureObserverHeight(entry, innerEl))
    })
    ro?.observe(innerEl)
    onCleanup(() => ro?.disconnect())
  })

  const explicitTrackHeight = () =>
    !collapseInactive() && trackHeight() !== undefined
      ? `${trackHeight()}px`
      : undefined

  const registerSlideInner = (index: number, el: HTMLElement) => {
    slideInnerEls.set(index, el)
    setInnerRefsVersion(v => v + 1)
    onCleanup(() => {
      if (slideInnerEls.get(index) === el) {
        slideInnerEls.delete(index)
        setInnerRefsVersion(v => v + 1)
      }
    })
  }

  return {
    hasParentReadiness,
    initialSettled,
    initialSlideReadiness,
    collapseInactive,
    explicitTrackHeight,
    registerSlideInner,
  }
}

interface CarouselScrollSync {
  attachTrack: (el: HTMLDivElement) => void
  registerSlideOuter: (index: number, el: HTMLElement) => void
  goToSlide: (rawIndex: number) => void
}

/**
 * Own programmatic scroll-target locking, remount `scrollLeft` restoration,
 * container resize snapping, and incremental `IntersectionObserver` tracking
 * for native horizontal swipes.
 */
function createCarouselScrollSync(opts: {
  slideCount: Accessor<number>
  activeIndex: Accessor<number>
  isPremeasure: Accessor<boolean>
  interactive: Accessor<boolean>
  commitActiveIndex: (nextIndex: number) => void
}): CarouselScrollSync {
  const timers = createOwnedTimers()
  const [trackEl, setTrackEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const slideOuterEls = new Map<number, HTMLElement>()
  const slideElementIndex = new WeakMap<Element, number>()

  // The other viewport and the stored block state can also change the slide.
  // Only external changes should reposition this track during a smooth scroll.
  let trackIndex = untrack(opts.activeIndex)
  const select = (index: number) => {
    trackIndex = index
    opts.commitActiveIndex(index)
  }

  let slideObserver: IntersectionObserver | undefined
  let ioWritesEnabled = false
  let lastTrackWidth = 0
  let pendingTargetIndex: number | null = null
  let cancelSettleTimer: (() => void) | undefined
  let cancelCeilingTimer: (() => void) | undefined

  const clearScrollTimers = () => {
    cancelSettleTimer?.()
    cancelSettleTimer = undefined
    cancelCeilingTimer?.()
    cancelCeilingTimer = undefined
  }

  const restoreForWidth = (el: HTMLDivElement, width: number) => {
    if (width <= 0)
      return
    if (ioWritesEnabled && width === lastTrackWidth)
      return
    lastTrackWidth = width
    pendingTargetIndex = null
    clearScrollTimers()
    el.scrollLeft = untrack(opts.activeIndex) * width
    ioWritesEnabled = true
  }

  const reconcileFromScrollLeft = () => {
    const el = untrack(trackEl)
    const count = opts.slideCount()
    if (!el || count <= 0 || el.clientWidth <= 0)
      return
    const settledIndex = clampSlideIndex(Math.round(el.scrollLeft / el.clientWidth), count)
    if (settledIndex !== untrack(opts.activeIndex))
      select(settledIndex)
  }

  const releasePendingScrollLock = (reconcile: boolean) => {
    if (pendingTargetIndex === null)
      return
    pendingTargetIndex = null
    clearScrollTimers()
    if (reconcile)
      reconcileFromScrollLeft()
  }

  onCleanup(() => {
    pendingTargetIndex = null
    clearScrollTimers()
  })

  const goToSlide = (rawIndex: number) => {
    const count = opts.slideCount()
    if (count <= 0)
      return
    const target = clampSlideIndex(rawIndex, count)
    clearScrollTimers()
    const previous = untrack(opts.activeIndex)
    select(target)

    const el = untrack(trackEl)
    if (!el || el.clientWidth <= 0) {
      pendingTargetIndex = null
      return
    }

    const targetLeft = target * el.clientWidth
    if (target === previous && el.scrollLeft === targetLeft) {
      pendingTargetIndex = null
      return
    }

    if (typeof el.scrollTo !== 'function') {
      pendingTargetIndex = null
      el.scrollLeft = targetLeft
      return
    }

    pendingTargetIndex = target
    cancelSettleTimer = timers.after(SCROLL_SETTLE_INITIAL_MS, () => {
      cancelSettleTimer = undefined
      releasePendingScrollLock(true)
    })
    cancelCeilingTimer = timers.after(SCROLL_SETTLE_CEILING_MS, () => {
      cancelCeilingTimer = undefined
      releasePendingScrollLock(true)
    })

    el.scrollTo({
      left: targetLeft,
      behavior: prefersReducedMotion()
        ? 'auto'
        : 'smooth',
    })
  }

  createRenderEffect(on(opts.activeIndex, (targetIndex) => {
    if (targetIndex === trackIndex)
      return
    trackIndex = targetIndex
    pendingTargetIndex = null
    clearScrollTimers()
    const el = untrack(trackEl)
    if (!el || el.clientWidth <= 0)
      return
    lastTrackWidth = el.clientWidth
    el.scrollLeft = clampSlideIndex(targetIndex, opts.slideCount()) * el.clientWidth
    ioWritesEnabled = true
  }))

  const handleTrackScroll = () => {
    if (pendingTargetIndex === null)
      return
    cancelSettleTimer?.()
    cancelSettleTimer = timers.after(SCROLL_SETTLE_DEBOUNCE_MS, () => {
      cancelSettleTimer = undefined
      releasePendingScrollLock(true)
    })
  }

  const handleTrackScrollEnd = () => {
    if (pendingTargetIndex !== null)
      releasePendingScrollLock(true)
  }

  // Restore scrollLeft on mount / first non-zero width / container resize BEFORE enabling IO writes.
  createEffect(() => {
    const el = trackEl()
    if (!el || opts.isPremeasure())
      return

    if (el.clientWidth > 0)
      restoreForWidth(el, el.clientWidth)
    else if (untrack(opts.activeIndex) === 0)
      ioWritesEnabled = true

    const widthObserver = createRafResizeObserver(() => {
      restoreForWidth(el, el.clientWidth)
    })
    widthObserver?.observe(el)
    onCleanup(() => widthObserver?.disconnect())
  })

  // One persistent IntersectionObserver per mounted track; individual slides
  // call `observe`/`unobserve` incrementally as they mount or unmount.
  createEffect(() => {
    const el = trackEl()
    if (!el || opts.isPremeasure() || typeof IntersectionObserver === 'undefined')
      return

    if (!ioWritesEnabled && el.clientWidth > 0)
      restoreForWidth(el, el.clientWidth)

    const observer = new IntersectionObserver((entries) => {
      if (!ioWritesEnabled)
        return
      let bestIndex: number | undefined
      let bestRatio = 0
      for (const entry of entries) {
        if (!entry.isIntersecting || entry.intersectionRatio < INTERSECTION_THRESHOLD)
          continue
        const idx = slideElementIndex.get(entry.target)
        if (idx === undefined)
          continue
        if (pendingTargetIndex !== null) {
          if (idx === pendingTargetIndex) {
            releasePendingScrollLock(false)
            return
          }
          continue
        }
        if (entry.intersectionRatio > bestRatio) {
          bestRatio = entry.intersectionRatio
          bestIndex = idx
        }
      }
      if (pendingTargetIndex === null && bestIndex !== undefined && bestIndex !== untrack(opts.activeIndex))
        select(bestIndex)
    }, {
      root: el,
      threshold: INTERSECTION_THRESHOLD,
    })

    slideObserver = observer
    for (const slideEl of slideOuterEls.values())
      observer.observe(slideEl)

    onCleanup(() => {
      if (slideObserver === observer)
        slideObserver = undefined
      observer.disconnect()
    })
  })

  const step = (distance: number) => {
    const current = opts.activeIndex()
    const target = clampSlideIndex(current + distance, opts.slideCount())
    if (target !== current)
      goToSlide(target)
  }

  useCarouselGestures(trackEl, () => !opts.isPremeasure() && opts.interactive() && opts.slideCount() > 1, step)

  const attachTrack = (el: HTMLDivElement) => {
    setTrackEl(el)
    el.addEventListener('scroll', handleTrackScroll, { passive: true })
    el.addEventListener('scrollend', handleTrackScrollEnd)
    onCleanup(() => {
      el.removeEventListener('scroll', handleTrackScroll)
      el.removeEventListener('scrollend', handleTrackScrollEnd)
      setTrackEl(prev => (prev === el
        ? undefined
        : prev))
    })
  }

  const registerSlideOuter = (index: number, el: HTMLElement) => {
    slideOuterEls.set(index, el)
    slideElementIndex.set(el, index)
    slideObserver?.observe(el)
    onCleanup(() => {
      slideObserver?.unobserve(el)
      if (slideOuterEls.get(index) === el)
        slideOuterEls.delete(index)
    })
  }

  return {
    attachTrack,
    registerSlideOuter,
    goToSlide,
  }
}

export interface CarouselBlockProps {
  slides: readonly MarkdownCarouselSlide[]
  open: boolean
  blockKey: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
}

type CarouselViewProps = Omit<CarouselBlockProps, 'open'> & {
  activeIndex: number
  onSelect: (index: number) => void
}

function CarouselDeck(props: CarouselBlockProps): JSX.Element {
  const [expanded, setExpanded] = createSignal(false)
  const initialActiveIndex = untrack(() =>
    clampSlideIndex(parseStoredSlideIndex(props.context?.getBlockUiState?.(props.blockKey)), props.slides.length),
  )
  const [localIndex, setLocalIndex] = createSignal(initialActiveIndex)
  const activeIndex = createMemo(() => clampSlideIndex(localIndex(), props.slides.length))

  const commitActiveIndex = (nextIndex: number) => {
    const clamped = clampSlideIndex(nextIndex, props.slides.length)
    setLocalIndex(clamped)
    props.context?.setBlockUiState?.(props.blockKey, String(clamped))
  }

  createRenderEffect(on(
    () => [
      props.blockKey,
      props.context?.getBlockUiState?.(props.blockKey),
    ] as const,
    ([blockKey, stored], previous) => {
      // The creation run sets only the baseline, because `localIndex` already holds the stored slide. `defer: true` would
      // lose that baseline: `on` gives the first change after a deferred creation no previous value, and a context change
      // with no stored slide then looks like a request for slide 0.
      if (previous === undefined)
        return
      if (stored === undefined && previous[1] === undefined && previous[0] === blockKey)
        return
      const parsed = parseStoredSlideIndex(stored)
      if (parsed === untrack(localIndex))
        return
      setLocalIndex(parsed)
    },
  ))

  return (
    <>
      <CarouselViewport
        {...props}
        activeIndex={activeIndex()}
        onSelect={commitActiveIndex}
        onExpand={() => setExpanded(true)}
      />
      <Show when={expanded()}>
        <CarouselExpandedDialog
          {...props}
          activeIndex={activeIndex()}
          onSelect={commitActiveIndex}
          onClose={() => setExpanded(false)}
        />
      </Show>
    </>
  )
}

function CarouselExpandedDialog(props: CarouselViewProps & { onClose: () => void }): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const dialogLocalLinks = withMarkdownLocalLinkBeforeActivate(localLinks, untrack(() => props.onClose))
  const dialogContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      readiness: undefined,
      rowOffscreen: () => false,
      // Opening a diagram tab must dismiss the slide deck above the new tab.
      openMermaidInTab: props.context?.openMermaidInTab
        ? (diagram) => {
            const open = props.context?.openMermaidInTab
            props.onClose()
            open?.(diagram)
          }
        : undefined,
    }),
  )

  let navigation: HTMLDivElement | undefined
  return (
    <Portal>
      <MarkdownLocalLinkProvider value={dialogLocalLinks}>
        <Dialog
          huge
          viewer
          title="Slides"
          onClose={props.onClose}
          initialFocus={() => navigation}
          onKeyDown={(event) => {
            const by = viewerStep(event)
            if (!by)
              return
            event.preventDefault()
            props.onSelect(clampSlideIndex(props.activeIndex + by, props.slides.length))
          }}
          data-testid="carousel-expand-dialog"
        >
          <CarouselViewport
            {...props}
            context={dialogContext()}
            navigationRef={el => navigation = el}
          />
        </Dialog>
      </MarkdownLocalLinkProvider>
    </Portal>
  )
}

type CarouselViewportProps = CarouselViewProps & (
  | { onExpand: () => void, navigationRef?: never }
  | { navigationRef: (el: HTMLDivElement) => void, onExpand?: never }
)

function CarouselViewport(props: CarouselViewportProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const expanded = 'navigationRef' in props
  const activeIndex = () => props.activeIndex
  const initialActiveIndex = untrack(activeIndex)
  const isPremeasure = () => props.context?.premeasureMode === true
  const heightLatch = expanded
    ? undefined
    : createCarouselHeightLatch({
        context: () => props.context,
        isPremeasure,
        initialActiveIndex,
        activeIndex,
      })
  const scrollSync = createCarouselScrollSync({
    slideCount: () => props.slides.length,
    activeIndex,
    isPremeasure,
    interactive: () => !props.nonInteractive,
    commitActiveIndex: index => props.onSelect(index),
  })

  const initialSlideContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      ...ISOLATED_DOCUMENT_CONTEXT_OVERRIDES,
      readiness: heightLatch?.initialSlideReadiness,
    }),
  )
  const otherSlideContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      ...ISOLATED_DOCUMENT_CONTEXT_OVERRIDES,
      readiness: undefined,
    }),
  )

  let container!: HTMLDivElement
  // Standalone carousel tabs can receive a key while the tab strip or the document has focus.
  createEffect(() => {
    if (expanded || !props.context?.carouselTabActive || isPremeasure() || props.nonInteractive)
      return
    const handleKey = (event: KeyboardEvent) => {
      const by = viewerStep(event)
      if (!by || document.querySelector('dialog[open]'))
        return
      const target = event.target
      if (target !== document.body && !(target instanceof Element && (container.closest('[data-tile-id]') ?? container).contains(target)))
        return
      event.preventDefault()
      scrollSync.goToSlide(activeIndex() + by)
    }
    document.addEventListener('keydown', handleKey)
    onCleanup(() => document.removeEventListener('keydown', handleKey))
  })

  return (
    <div
      ref={container}
      class={expanded ? `${styles.expandedContainer} ${markdownContent}` : cardStyles.card}
      role="region"
      aria-roledescription="carousel"
      aria-label="Slide carousel"
      data-carousel-block=""
      onKeyDown={(event) => {
        const by = viewerStep(event)
        if (!by || props.nonInteractive || isPremeasure())
          return
        event.preventDefault()
        scrollSync.goToSlide(activeIndex() + by)
      }}
      data-local-links-active={expanded && localLinks?.workerId ? '' : undefined}
    >
      <Show when={!props.nonInteractive}>
        <Show
          when={!isPremeasure()}
          fallback={(
            <div class={cardStyles.header} aria-hidden="true" data-selection-skip="">
              <span class={styles.counter}>{positionLabel(activeIndex(), props.slides.length)}</span>
            </div>
          )}
        >
          <CarouselNavigation
            noun="Slide"
            count={props.slides.length}
            activeIndex={activeIndex()}
            onSelect={scrollSync.goToSlide}
            searchTexts={props.slides.map(extractSlideSearchText)}
            navigationRef={props.navigationRef}
            onExpand={props.onExpand}
          />
        </Show>
      </Show>
      <div
        class={styles.track}
        data-carousel-track=""
        style={{
          height: heightLatch?.explicitTrackHeight(),
        }}
        ref={scrollSync.attachTrack}
      >
        <Index each={props.slides}>
          {(slide, index) => {
            const usesInitialReadiness = heightLatch?.hasParentReadiness
              && index === initialActiveIndex
              && !untrack(heightLatch.initialSettled)
            const slideContext = () =>
              usesInitialReadiness
                ? initialSlideContext()
                : otherSlideContext()
            const isActive = createMemo(() => index === activeIndex())
            const isInactive = createMemo(() => isPremeasure() || !isActive())
            const isCollapsed = createMemo(() => heightLatch?.collapseInactive() && !isActive())
            const imageHydrationMode = createMemo<MarkdownImageHydrationMode>(() => {
              if (isPremeasure()) {
                return isActive()
                  ? 'premeasure'
                  : 'defer'
              }
              return Math.abs(index - activeIndex()) <= 1
                ? 'full'
                : 'defer'
            })
            const mermaidDefer = createMemo(() =>
              isPremeasure()
                ? !isActive()
                : Math.abs(index - activeIndex()) > 1,
            )

            return (
              <div
                class={styles.slide}
                classList={{
                  [styles.slideCollapsed]: isCollapsed(),
                }}
                role="group"
                aria-roledescription="slide"
                aria-label={`Slide ${index + 1} of ${props.slides.length}`}
                aria-hidden={isInactive()
                  ? 'true'
                  : undefined}
                data-carousel-slide={String(index)}
                data-artifact-element={`slide ${index + 1}`}
                ref={(el) => {
                  scrollSync.registerSlideOuter(index, el)
                  createRenderEffect(() => {
                    const inactive = isInactive()
                    el.inert = inactive
                    if (inactive)
                      el.setAttribute('inert', '')
                    else
                      el.removeAttribute('inert')
                  })
                }}
              >
                <div
                  class={styles.slideInner}
                  data-carousel-slide-inner={String(index)}
                  ref={el => heightLatch?.registerSlideInner(index, el)}
                >
                  <div class={styles.slideBody} data-markdown-document="">
                    <MarkdownSegmentList
                      segments={slide().segments}
                      blockKeyPrefix={`${props.blockKey}:s${index}:`}
                      context={slideContext()}
                      disableLinkTooltips={props.disableLinkTooltips}
                      nonInteractive={props.nonInteractive}
                      imageHydrationMode={imageHydrationMode}
                      mermaidDefer={mermaidDefer}
                    />
                  </div>
                </div>
              </div>
            )
          }}
        </Index>
      </div>
    </div>
  )
}

/**
 * Render a `carousel` fenced code block: drops finished 0-slide blocks, unwraps
 * finished 1-slide blocks without chrome, and renders streaming or multi-slide
 * decks as a Warm Precision scroll-snap carousel with adaptive active-slide
 * height, `inert` off-screen slides, `±1` lazy hydration, and the same
 * navigation in the expanded viewer.
 */
export function CarouselBlock(props: CarouselBlockProps): JSX.Element {
  const singleSlideContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, ISOLATED_DOCUMENT_CONTEXT_OVERRIDES),
  )

  return (
    <Switch>
      <Match when={!props.open && props.slides.length === 0}>
        {null}
      </Match>
      <Match when={!props.open && props.slides.length === 1}>
        <div data-markdown-document="unwrapped">
          <MarkdownSegmentList
            segments={props.slides[0]!.segments}
            blockKeyPrefix={`${props.blockKey}:s0:`}
            htmlSegmentClass={markdownHtmlSegment}
            context={singleSlideContext()}
            disableLinkTooltips={props.disableLinkTooltips}
            nonInteractive={props.nonInteractive}
          />
        </div>
      </Match>
      <Match when={props.open || props.slides.length >= 2}>
        <CarouselDeck
          slides={props.slides}
          open={props.open}
          blockKey={props.blockKey}
          context={props.context}
          disableLinkTooltips={props.disableLinkTooltips}
          nonInteractive={props.nonInteractive}
        />
      </Match>
    </Switch>
  )
}
