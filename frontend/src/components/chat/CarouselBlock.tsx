import type { JSX } from 'solid-js'
import type { MarkdownImageHydrationMode } from './markdownHtmlSegment'
import type { MarkdownRenderContext } from './renderContext'
import type {
  MarkdownCarouselSlide,
  MarkdownHtmlSegment,
  MarkdownMermaidSegment,
  MarkdownSegment,
} from '~/lib/markdownSegments'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import Maximize2 from 'lucide-solid/icons/maximize-2'
import Search from 'lucide-solid/icons/search'
import {
  batch,
  createEffect,
  createMemo,
  createRenderEffect,
  createSignal,
  For,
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
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './CarouselBlock.css'
import { markdownContent } from './markdownEditor/markdownContent.css'
import { MarkdownHtmlSegmentView } from './markdownHtmlSegment'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'
import { MermaidBlock } from './MermaidBlock'
import { withRenderReadiness } from './renderContext'
import { createRenderReadinessScope, useRenderReadiness, useReplacingReadiness } from './renderReadiness'

const MAX_SLIDE_HEIGHT_PX = 480
const MAX_DOT_INDICATORS = 12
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

function collectSegmentSearchText(segment: MarkdownSegment, parts: string[]): void {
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
  if (segment.kind === 'mermaid') {
    if (segment.source)
      parts.push(segment.source)
    return
  }
  for (const slide of segment.slides) {
    for (const child of slide.segments)
      collectSegmentSearchText(child, parts)
  }
}

function extractSlideSearchText(slide: MarkdownCarouselSlide): string {
  const parts: string[] = []
  for (const segment of slide.segments)
    collectSegmentSearchText(segment, parts)
  return parts.join('\n').toLowerCase()
}

interface CarouselSlideSegmentsProps {
  segments: readonly MarkdownSegment[]
  blockKeyPrefix: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  reportImageReadiness?: (() => boolean) | undefined
  mermaidDefer?: (() => boolean) | undefined
  reportMermaidReadiness?: (() => boolean) | undefined
}

function CarouselSlideSegments(props: CarouselSlideSegmentsProps): JSX.Element {
  return (
    <Index each={props.segments}>
      {(segment, segIdx) => (
        <Switch>
          <Match when={segment().kind === 'html'
            ? (segment() as MarkdownHtmlSegment)
            : undefined}
          >
            {htmlSeg => (
              <MarkdownHtmlSegmentView
                segment={htmlSeg()}
                context={props.context}
                disableLinkTooltips={props.disableLinkTooltips}
                nonInteractive={props.nonInteractive}
                imageHydrationMode={props.imageHydrationMode}
                reportImageReadiness={props.reportImageReadiness}
                blockKeyPrefix={`${props.blockKeyPrefix}h:${segIdx}:`}
                renderNestedSlot={(slot, nestedKey) => (
                  <Switch>
                    <Match when={slot().kind === 'mermaid'
                      ? (slot() as MarkdownMermaidSegment)
                      : undefined}
                    >
                      {mermaidSeg => (
                        <MermaidBlock
                          source={mermaidSeg().source}
                          sourceHtml={mermaidSeg().sourceHtml}
                          open={mermaidSeg().open}
                          blockKey={nestedKey}
                          context={props.context}
                          disableLinkTooltips={props.disableLinkTooltips}
                          nonInteractive={props.nonInteractive}
                          defer={props.mermaidDefer}
                          reportReadiness={props.reportMermaidReadiness}
                        />
                      )}
                    </Match>
                  </Switch>
                )}
              />
            )}
          </Match>
          <Match when={segment().kind === 'mermaid'
            ? (segment() as MarkdownMermaidSegment)
            : undefined}
          >
            {mermaidSeg => (
              <MermaidBlock
                source={mermaidSeg().source}
                sourceHtml={mermaidSeg().sourceHtml}
                open={mermaidSeg().open}
                blockKey={`${props.blockKeyPrefix}m:${segIdx}`}
                context={props.context}
                disableLinkTooltips={props.disableLinkTooltips}
                nonInteractive={props.nonInteractive}
                defer={props.mermaidDefer}
                reportReadiness={props.reportMermaidReadiness}
              />
            )}
          </Match>
        </Switch>
      )}
    </Index>
  )
}

interface CarouselExpandedDialogProps {
  slides: readonly MarkdownCarouselSlide[]
  blockKey: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  onClose: () => void
  onJumpToSlide: (slideIndex: number) => void
}

function CarouselExpandedDialog(props: CarouselExpandedDialogProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const localLinksActive = () => Boolean(localLinks?.workerId)
  const [searchQuery, setSearchQuery] = createSignal('')

  const dialogContext = createMemo(() => withRenderReadiness(props.context, undefined))

  const searchIndex = createMemo(() => props.slides.map(extractSlideSearchText))

  const matchingIndices = createMemo<number[]>(() => {
    const query = searchQuery().trim().toLowerCase()
    const indexed = searchIndex()
    if (!query)
      return indexed.map((_, idx) => idx)
    const matched: number[] = []
    for (let i = 0; i < indexed.length; i++) {
      if (indexed[i]!.includes(query))
        matched.push(i)
    }
    return matched
  })

  return (
    <Portal>
      <Dialog huge title="Slides" onClose={props.onClose} data-testid="carousel-expand-dialog">
        <div class={styles.expandedContainer}>
          <div class={styles.searchBar}>
            <div class={styles.searchField}>
              <span class={styles.searchIcon} aria-hidden="true">
                <Icon icon={Search} size="sm" />
              </span>
              <input
                type="search"
                class={styles.searchInput}
                placeholder="Search slides…"
                aria-label="Search slides"
                value={searchQuery()}
                onInput={e => setSearchQuery(e.currentTarget.value)}
              />
            </div>
            <span class={styles.searchCount} aria-live="polite">
              {`${matchingIndices().length} of ${props.slides.length} slides`}
            </span>
          </div>

          <div
            class={`${styles.expandedList} ${markdownContent}`}
            data-local-links-active={localLinksActive()
              ? ''
              : undefined}
          >
            <Show
              when={matchingIndices().length > 0}
              fallback={(
                <div class={styles.emptySearchState}>
                  No slides match your search.
                </div>
              )}
            >
              <For each={matchingIndices()}>
                {slideIndex => (
                  <section
                    class={styles.expandedSlideCard}
                    aria-label={`Slide ${slideIndex + 1} of ${props.slides.length}`}
                  >
                    <div class={styles.expandedSlideHeader}>
                      <span class={styles.expandedSlideTitle}>
                        {`Slide ${slideIndex + 1} / ${props.slides.length}`}
                      </span>
                      <button
                        type="button"
                        class={styles.goToSlideButton}
                        onClick={() => props.onJumpToSlide(slideIndex)}
                      >
                        Go to slide
                      </button>
                    </div>
                    <div class={styles.expandedSlideBody}>
                      <CarouselSlideSegments
                        segments={props.slides[slideIndex]!.segments}
                        blockKeyPrefix={`${props.blockKey}:s${slideIndex}:`}
                        context={dialogContext()}
                        disableLinkTooltips={props.disableLinkTooltips}
                        imageHydrationMode={() => 'full'}
                        reportImageReadiness={() => false}
                        mermaidDefer={() => false}
                        reportMermaidReadiness={() => false}
                      />
                    </div>
                  </section>
                )}
              </For>
            </Show>
          </div>
        </div>
      </Dialog>
    </Portal>
  )
}

export interface CarouselBlockProps {
  slides: readonly MarkdownCarouselSlide[]
  open: boolean
  blockKey: string
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
}

function CarouselDeck(props: CarouselBlockProps): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const isPremeasure = () => props.context?.premeasureMode === true
  const isNonInteractive = () => props.nonInteractive === true

  const initialActiveIndex = untrack(() =>
    clampSlideIndex(parseStoredSlideIndex(props.context?.getBlockUiState?.(props.blockKey)), props.slides.length),
  )
  const [localIndex, setLocalIndex] = createSignal(initialActiveIndex)

  createRenderEffect(on(
    () => props.context?.getBlockUiState?.(props.blockKey),
    (stored) => {
      if (stored !== undefined)
        setLocalIndex(parseStoredSlideIndex(stored))
    },
    { defer: true },
  ))

  const activeIndex = createMemo(() => clampSlideIndex(localIndex(), props.slides.length))

  const commitActiveIndex = (nextIndex: number) => {
    const clamped = clampSlideIndex(nextIndex, props.slides.length)
    setLocalIndex(clamped)
    props.context?.setBlockUiState?.(props.blockKey, String(clamped), { affectsHeight: true })
  }

  // Adaptive active-slide height & readiness latch (Decision 5).
  const hasParentReadiness = untrack(() => props.context?.readiness !== undefined)
  const [initialSettled, setInitialSettled] = createSignal(!hasParentReadiness)
  const initialSlideReadiness = hasParentReadiness
    ? createRenderReadinessScope()
    : undefined

  if (initialSlideReadiness) {
    useRenderReadiness(() => props.context, () => !initialSettled() && initialSlideReadiness.pending())
    useReplacingReadiness(() => props.context, initialSlideReadiness.replacing)
  }

  const initialSlideContext = createMemo(() =>
    hasParentReadiness
      ? withRenderReadiness(props.context, initialSlideReadiness)
      : withRenderReadiness(props.context, undefined),
  )
  const otherSlideContext = createMemo(() => withRenderReadiness(props.context, undefined))

  const [trackEl, setTrackEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [trackHeight, setTrackHeight] = createSignal<number | undefined>(undefined)
  const [expanded, setExpanded] = createSignal(false)

  const slideInnerEls = new Map<number, HTMLElement>()
  const [innerRefsVersion, setInnerRefsVersion] = createSignal(0)
  const slideOuterEls = new Map<number, HTMLElement>()
  const slideElementIndex = new WeakMap<Element, number>()
  const [outerRefsVersion, setOuterRefsVersion] = createSignal(0)

  const activeSlideInnerEl = createMemo(() => {
    innerRefsVersion()
    return slideInnerEls.get(activeIndex())
  })

  const applyMeasuredHeight = (rawHeight: number) => {
    if (rawHeight > 0)
      setTrackHeight(Math.min(Math.ceil(rawHeight), MAX_SLIDE_HEIGHT_PX))
    else
      setTrackHeight(undefined)
  }

  const collapseInactive = () => isPremeasure() || !initialSettled()

  const latchInitialSettled = () => {
    if (untrack(initialSettled))
      return
    batch(() => {
      if (!untrack(isPremeasure)) {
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
      if (activeIndex() !== initialActiveIndex) {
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
  createEffect(() => {
    const innerEl = activeSlideInnerEl()
    const collapsed = collapseInactive()
    if (!innerEl) {
      if (!collapsed)
        setTrackHeight(undefined)
      return
    }
    if (!collapsed)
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

  // Programmatic scroll-target lock & remount scrollLeft restoration.
  let ioWritesEnabled = false
  let lastTrackWidth = 0
  let pendingTargetIndex: number | null = null
  let settleTimer: ReturnType<typeof setTimeout> | undefined
  let ceilingTimer: ReturnType<typeof setTimeout> | undefined

  const clearScrollTimers = () => {
    if (settleTimer !== undefined) {
      clearTimeout(settleTimer)
      settleTimer = undefined
    }
    if (ceilingTimer !== undefined) {
      clearTimeout(ceilingTimer)
      ceilingTimer = undefined
    }
  }

  const reconcileFromScrollLeft = () => {
    const el = untrack(trackEl)
    const count = props.slides.length
    if (!el || count <= 0 || el.clientWidth <= 0)
      return
    const settledIndex = clampSlideIndex(Math.round(el.scrollLeft / el.clientWidth), count)
    if (settledIndex !== untrack(activeIndex))
      commitActiveIndex(settledIndex)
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
    const count = props.slides.length
    if (count <= 0)
      return
    const target = clampSlideIndex(rawIndex, count)
    clearScrollTimers()
    const previous = untrack(activeIndex)
    commitActiveIndex(target)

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
    settleTimer = setTimeout(() => {
      settleTimer = undefined
      releasePendingScrollLock(true)
    }, SCROLL_SETTLE_INITIAL_MS)
    ceilingTimer = setTimeout(() => {
      ceilingTimer = undefined
      releasePendingScrollLock(true)
    }, SCROLL_SETTLE_CEILING_MS)

    el.scrollTo({
      left: targetLeft,
      behavior: prefersReducedMotion()
        ? 'auto'
        : 'smooth',
    })
  }

  const handleTrackScroll = () => {
    if (pendingTargetIndex === null)
      return
    if (settleTimer !== undefined)
      clearTimeout(settleTimer)
    settleTimer = setTimeout(() => {
      settleTimer = undefined
      releasePendingScrollLock(true)
    }, SCROLL_SETTLE_DEBOUNCE_MS)
  }

  const handleTrackScrollEnd = () => {
    if (pendingTargetIndex !== null)
      releasePendingScrollLock(true)
  }

  // Restore scrollLeft on mount / first non-zero width / container resize BEFORE enabling IO writes.
  createEffect(() => {
    const el = trackEl()
    if (!el || isPremeasure())
      return

    const restoreForWidth = (width: number) => {
      if (width <= 0)
        return
      if (ioWritesEnabled && width === lastTrackWidth)
        return
      lastTrackWidth = width
      pendingTargetIndex = null
      clearScrollTimers()
      el.scrollLeft = untrack(activeIndex) * width
      ioWritesEnabled = true
    }

    if (el.clientWidth > 0)
      restoreForWidth(el.clientWidth)
    else if (untrack(activeIndex) === 0)
      ioWritesEnabled = true

    const widthObserver = createRafResizeObserver(() => {
      restoreForWidth(el.clientWidth)
    })
    widthObserver?.observe(el)
    onCleanup(() => widthObserver?.disconnect())
  })

  // Observe visible slides for native horizontal swipe / scroll updates.
  createEffect(() => {
    const el = trackEl()
    outerRefsVersion()
    if (!el || isPremeasure() || typeof IntersectionObserver === 'undefined')
      return

    // Ensure persisted activeIndex > 0 restores scrollLeft synchronously before IO begins observing.
    if (!ioWritesEnabled && el.clientWidth > 0) {
      lastTrackWidth = el.clientWidth
      el.scrollLeft = untrack(activeIndex) * el.clientWidth
      ioWritesEnabled = true
    }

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
      if (pendingTargetIndex === null && bestIndex !== undefined && bestIndex !== untrack(activeIndex))
        commitActiveIndex(bestIndex)
    }, {
      root: el,
      threshold: INTERSECTION_THRESHOLD,
    })

    for (const slideEl of slideOuterEls.values())
      observer.observe(slideEl)

    onCleanup(() => observer.disconnect())
  })

  const handleChromeKeyDown = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
      return
    const count = props.slides.length
    if (count === 0)
      return
    if (event.key === 'ArrowLeft') {
      event.preventDefault()
      goToSlide(activeIndex() - 1)
    }
    else if (event.key === 'ArrowRight') {
      event.preventDefault()
      goToSlide(activeIndex() + 1)
    }
    else if (event.key === 'Home') {
      event.preventDefault()
      goToSlide(0)
    }
    else if (event.key === 'End') {
      event.preventDefault()
      goToSlide(count - 1)
    }
  }

  const counterLabel = () =>
    props.slides.length === 0
      ? '0 / 0'
      : `${activeIndex() + 1} / ${props.slides.length}`

  const explicitTrackHeight = () =>
    !collapseInactive() && trackHeight() !== undefined
      ? `${trackHeight()}px`
      : undefined

  const openExpanded = () => setExpanded(true)
  const closeExpanded = () => setExpanded(false)
  const dialogLocalLinks = withMarkdownLocalLinkBeforeActivate(localLinks, closeExpanded)
  const handleJumpFromDialog = (slideIndex: number) => {
    closeExpanded()
    goToSlide(slideIndex)
  }

  const renderHeader = () => {
    if (isNonInteractive())
      return null

    if (isPremeasure()) {
      return (
        <div class={styles.header} aria-hidden="true">
          <span class={styles.counter}>{counterLabel()}</span>
        </div>
      )
    }

    return (
      <div class={styles.header} onKeyDown={handleChromeKeyDown}>
        <div class={styles.headerLeft}>
          <span class={styles.counter} aria-live="polite">{counterLabel()}</span>
          <Show when={props.slides.length > 0 && props.slides.length <= MAX_DOT_INDICATORS}>
            <div class={styles.dots} role="group" aria-label="Slide navigation">
              <Index each={props.slides}>
                {(_, index) => (
                  <Tooltip text={`Slide ${index + 1} of ${props.slides.length}`}>
                    <button
                      type="button"
                      class={styles.dot}
                      classList={{ [styles.dotActive]: index === activeIndex() }}
                      aria-label={`Go to slide ${index + 1}`}
                      aria-current={index === activeIndex()
                        ? 'true'
                        : undefined}
                      onClick={() => goToSlide(index)}
                    />
                  </Tooltip>
                )}
              </Index>
            </div>
          </Show>
        </div>
        <div class={styles.headerRight}>
          <IconButton
            icon={ChevronLeft}
            size="sm"
            title="Previous slide"
            state={props.slides.length === 0 || activeIndex() <= 0
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={() => goToSlide(activeIndex() - 1)}
          />
          <IconButton
            icon={ChevronRight}
            size="sm"
            title="Next slide"
            state={props.slides.length === 0 || activeIndex() >= props.slides.length - 1
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={() => goToSlide(activeIndex() + 1)}
          />
          <IconButton
            icon={Maximize2}
            size="sm"
            title="Expand slides"
            state={props.slides.length === 0
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={openExpanded}
          />
        </div>
      </div>
    )
  }

  return (
    <div
      class={styles.card}
      role="region"
      aria-roledescription="carousel"
      aria-label="Slide carousel"
      data-carousel-block=""
    >
      {renderHeader()}
      <div
        class={styles.track}
        data-carousel-track=""
        style={{
          height: explicitTrackHeight(),
        }}
        ref={(el) => {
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
        }}
      >
        <Index each={props.slides}>
          {(slide, index) => {
            const isInactive = () => isPremeasure() || index !== activeIndex()
            const isCollapsed = () => collapseInactive() && index !== activeIndex()
            const slideContext = () =>
              hasParentReadiness && index === initialActiveIndex
                ? initialSlideContext()
                : otherSlideContext()
            const imageHydrationMode = (): MarkdownImageHydrationMode => {
              if (isPremeasure()) {
                return index === activeIndex()
                  ? 'premeasure'
                  : 'defer'
              }
              return Math.abs(index - activeIndex()) <= 1
                ? 'full'
                : 'defer'
            }
            const reportReadiness = () => !initialSettled() && index === initialActiveIndex
            const mermaidDefer = () =>
              isPremeasure()
                ? index !== activeIndex()
                : Math.abs(index - activeIndex()) > 1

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
                ref={(el) => {
                  slideOuterEls.set(index, el)
                  slideElementIndex.set(el, index)
                  setOuterRefsVersion(v => v + 1)
                  createRenderEffect(() => {
                    const inactive = isInactive()
                    el.inert = inactive
                    if (inactive)
                      el.setAttribute('inert', '')
                    else
                      el.removeAttribute('inert')
                  })
                  onCleanup(() => {
                    if (slideOuterEls.get(index) === el) {
                      slideOuterEls.delete(index)
                      setOuterRefsVersion(v => v + 1)
                    }
                  })
                }}
              >
                <div
                  class={styles.slideInner}
                  data-carousel-slide-inner={String(index)}
                  ref={(el) => {
                    slideInnerEls.set(index, el)
                    setInnerRefsVersion(v => v + 1)
                    onCleanup(() => {
                      if (slideInnerEls.get(index) === el) {
                        slideInnerEls.delete(index)
                        setInnerRefsVersion(v => v + 1)
                      }
                    })
                  }}
                >
                  <div class={styles.slideBody}>
                    <CarouselSlideSegments
                      segments={slide().segments}
                      blockKeyPrefix={`${props.blockKey}:s${index}:`}
                      context={slideContext()}
                      disableLinkTooltips={props.disableLinkTooltips}
                      nonInteractive={props.nonInteractive}
                      imageHydrationMode={imageHydrationMode}
                      reportImageReadiness={reportReadiness}
                      mermaidDefer={mermaidDefer}
                      reportMermaidReadiness={reportReadiness}
                    />
                  </div>
                </div>
              </div>
            )
          }}
        </Index>
      </div>

      <Show when={expanded()}>
        <MarkdownLocalLinkProvider value={dialogLocalLinks}>
          <CarouselExpandedDialog
            slides={props.slides}
            blockKey={props.blockKey}
            context={props.context}
            disableLinkTooltips={props.disableLinkTooltips}
            onClose={closeExpanded}
            onJumpToSlide={handleJumpFromDialog}
          />
        </MarkdownLocalLinkProvider>
      </Show>
    </div>
  )
}

/**
 * Render a `carousel` fenced code block: drops finished 0-slide blocks, unwraps
 * finished 1-slide blocks without chrome, and renders streaming or multi-slide
 * decks as a Warm Precision scroll-snap carousel with adaptive active-slide
 * height, `inert` off-screen slides, `±1` lazy hydration, and an expanded
 * full-deck search dialog.
 */
export function CarouselBlock(props: CarouselBlockProps): JSX.Element {
  return (
    <Switch>
      <Match when={!props.open && props.slides.length === 0}>
        {null}
      </Match>
      <Match when={!props.open && props.slides.length === 1}>
        <CarouselSlideSegments
          segments={props.slides[0]!.segments}
          blockKeyPrefix={`${props.blockKey}:s0:`}
          context={props.context}
          disableLinkTooltips={props.disableLinkTooltips}
          nonInteractive={props.nonInteractive}
        />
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
