import type { Accessor, JSX } from 'solid-js'
import type { MarkdownImageHydrationMode } from './markdownHtmlSegment'
import type { MarkdownRenderContext } from './renderContext'
import type { RenderReadinessScope } from './renderReadiness'
import type {
  MarkdownCarouselSlide,
  MarkdownSlideSegment,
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
import { createOwnedTimers } from '~/lib/ownedTimers'
import { prefersReducedMotion } from '~/lib/prefersReducedMotion'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './CarouselBlock.css'
import { markdownContent, markdownHtmlSegment } from './markdownEditor/markdownContent.css'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from './markdownLocalLinks'
import { MarkdownSegmentList } from './MarkdownSegmentList'
import { ISOLATED_DOCUMENT_CONTEXT_OVERRIDES, overlayRenderContext } from './renderContext'
import { createRenderReadinessScope, useRenderReadiness, useReplacingReadiness } from './renderReadiness'
import * as cardStyles from './richMarkdownCard.css'

const MAX_DOT_INDICATORS = 12
const INTERSECTION_THRESHOLD = 0.55
const SCROLL_SETTLE_INITIAL_MS = 500
const SCROLL_SETTLE_DEBOUNCE_MS = 150
const SCROLL_SETTLE_CEILING_MS = 2_500
const DIALOG_INITIAL_HYDRATED_SLIDES = 3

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
  return parts.join('\n').toLowerCase()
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
  syncExternalIndex: (targetIndex: number) => void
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
  commitActiveIndex: (nextIndex: number) => void
}): CarouselScrollSync {
  const timers = createOwnedTimers()
  const [trackEl, setTrackEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const slideOuterEls = new Map<number, HTMLElement>()
  const slideElementIndex = new WeakMap<Element, number>()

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
      opts.commitActiveIndex(settledIndex)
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
    opts.commitActiveIndex(target)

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

  const syncExternalIndex = (targetIndex: number) => {
    pendingTargetIndex = null
    clearScrollTimers()
    const el = untrack(trackEl)
    if (!el || el.clientWidth <= 0)
      return
    lastTrackWidth = el.clientWidth
    el.scrollLeft = clampSlideIndex(targetIndex, opts.slideCount()) * el.clientWidth
    ioWritesEnabled = true
  }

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
        opts.commitActiveIndex(bestIndex)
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
    syncExternalIndex,
  }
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
  const [listEl, setListEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [hydratedSlides, setHydratedSlides] = createSignal<ReadonlySet<number>>(
    new Set(Array.from({ length: DIALOG_INITIAL_HYDRATED_SLIDES }, (_, i) => i)),
  )

  // Strip parent row readiness, outer document fragment callbacks, and override
  // `rowOffscreen` to `false` so foreground modal diagrams always render at high
  // priority and slide fragment clicks stay isolated to their own slide.
  const dialogContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      ...ISOLATED_DOCUMENT_CONTEXT_OVERRIDES,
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

  // Lazily parse HTML search text only when a non-empty query is entered, and
  // cache by `props.slides` reference so subsequent keystrokes never re-parse.
  let cachedSlides: readonly MarkdownCarouselSlide[] | undefined
  let cachedSearchTexts: string[] | undefined
  const getSearchTexts = (): readonly string[] => {
    if (cachedSlides !== props.slides || cachedSearchTexts === undefined) {
      cachedSlides = props.slides
      cachedSearchTexts = props.slides.map(extractSlideSearchText)
    }
    return cachedSearchTexts
  }

  const normalizedQuery = createMemo(() => searchQuery().trim().toLowerCase())
  const matchFlags = createMemo<readonly boolean[]>(() => {
    const query = normalizedQuery()
    if (!query)
      return props.slides.map(() => true)
    const texts = getSearchTexts()
    return texts.map(text => text.includes(query))
  })

  const matchCount = createMemo(() => {
    let count = 0
    for (const matched of matchFlags()) {
      if (matched)
        count += 1
    }
    return count
  })

  const dialogCardEls = new Map<number, HTMLElement>()
  const dialogCardIndex = new WeakMap<Element, number>()
  let dialogObserver: IntersectionObserver | undefined

  createEffect(() => {
    const root = listEl()
    if (!root || typeof IntersectionObserver === 'undefined')
      return
    const observer = new IntersectionObserver((entries) => {
      let added: number[] | undefined
      for (const entry of entries) {
        if (!entry.isIntersecting)
          continue
        const idx = dialogCardIndex.get(entry.target)
        if (idx === undefined || untrack(hydratedSlides).has(idx))
          continue
        added ??= []
        added.push(idx)
      }
      if (added) {
        setHydratedSlides((prev) => {
          const next = new Set(prev)
          for (const idx of added!)
            next.add(idx)
          return next
        })
      }
    }, {
      root,
      rootMargin: '200px 0px',
    })
    dialogObserver = observer
    for (const card of dialogCardEls.values())
      observer.observe(card)
    onCleanup(() => {
      if (dialogObserver === observer)
        dialogObserver = undefined
      observer.disconnect()
    })
  })

  return (
    <Portal>
      <Dialog huge viewer title="Slides" onClose={props.onClose} data-testid="carousel-expand-dialog">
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
              {`${matchCount()} of ${props.slides.length} slides`}
            </span>
          </div>

          <div
            ref={el => setListEl(el)}
            class={`${styles.expandedList} ${markdownContent}`}
            data-local-links-active={localLinksActive()
              ? ''
              : undefined}
          >
            <Show when={matchCount() === 0}>
              <div class={styles.emptySearchState}>
                No slides match your search.
              </div>
            </Show>
            <Index each={props.slides}>
              {(slide, slideIndex) => {
                const isMatch = createMemo(() => matchFlags()[slideIndex] === true)
                const shouldHydrate = createMemo(
                  () => hydratedSlides().has(slideIndex) || (normalizedQuery() !== '' && isMatch()),
                )
                return (
                  <section
                    class={styles.expandedSlideCard}
                    aria-label={`Slide ${slideIndex + 1} of ${props.slides.length}`}
                    hidden={!isMatch()}
                    ref={(el) => {
                      dialogCardEls.set(slideIndex, el)
                      dialogCardIndex.set(el, slideIndex)
                      dialogObserver?.observe(el)
                      onCleanup(() => {
                        dialogObserver?.unobserve(el)
                        if (dialogCardEls.get(slideIndex) === el)
                          dialogCardEls.delete(slideIndex)
                      })
                    }}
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
                        Go to Slide
                      </button>
                    </div>
                    <div class={styles.slideBody} data-markdown-document="">
                      <MarkdownSegmentList
                        segments={slide().segments}
                        blockKeyPrefix={`${props.blockKey}:s${slideIndex}:`}
                        context={dialogContext()}
                        disableLinkTooltips={props.disableLinkTooltips}
                        imageHydrationMode={() => shouldHydrate()
                          ? 'full'
                          : 'defer'}
                        mermaidDefer={() => !shouldHydrate()}
                      />
                    </div>
                  </section>
                )
              }}
            </Index>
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
  const activeIndex = createMemo(() => clampSlideIndex(localIndex(), props.slides.length))

  const commitActiveIndex = (nextIndex: number) => {
    const clamped = clampSlideIndex(nextIndex, props.slides.length)
    setLocalIndex(clamped)
    props.context?.setBlockUiState?.(props.blockKey, String(clamped))
  }

  const heightLatch = createCarouselHeightLatch({
    context: () => props.context,
    isPremeasure,
    initialActiveIndex,
    activeIndex,
  })

  const scrollSync = createCarouselScrollSync({
    slideCount: () => props.slides.length,
    activeIndex,
    isPremeasure,
    commitActiveIndex,
  })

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
      scrollSync.syncExternalIndex(parsed)
    },
  ))

  const initialSlideContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      ...ISOLATED_DOCUMENT_CONTEXT_OVERRIDES,
      readiness: heightLatch.initialSlideReadiness,
    }),
  )
  const otherSlideContext = createMemo(() =>
    overlayRenderContext<MarkdownRenderContext>(props.context, {
      ...ISOLATED_DOCUMENT_CONTEXT_OVERRIDES,
      readiness: undefined,
    }),
  )

  const [expanded, setExpanded] = createSignal(false)

  const handleChromeKeyDown = (event: KeyboardEvent) => {
    if (event.altKey || event.ctrlKey || event.metaKey || event.shiftKey)
      return
    const count = props.slides.length
    if (count === 0)
      return
    if (event.key === 'ArrowLeft') {
      event.preventDefault()
      scrollSync.goToSlide(activeIndex() - 1)
    }
    else if (event.key === 'ArrowRight') {
      event.preventDefault()
      scrollSync.goToSlide(activeIndex() + 1)
    }
    else if (event.key === 'Home') {
      event.preventDefault()
      scrollSync.goToSlide(0)
    }
    else if (event.key === 'End') {
      event.preventDefault()
      scrollSync.goToSlide(count - 1)
    }
  }

  const counterLabel = () =>
    props.slides.length === 0
      ? '0 / 0'
      : `${activeIndex() + 1} / ${props.slides.length}`

  const openExpanded = () => setExpanded(true)
  const closeExpanded = () => setExpanded(false)
  const dialogLocalLinks = withMarkdownLocalLinkBeforeActivate(localLinks, closeExpanded)
  const handleJumpFromDialog = (slideIndex: number) => {
    closeExpanded()
    scrollSync.goToSlide(slideIndex)
  }

  return (
    <div
      class={cardStyles.card}
      role="region"
      aria-roledescription="carousel"
      aria-label="Slide carousel"
      data-carousel-block=""
    >
      <Show when={!isNonInteractive()}>
        <Show
          when={!isPremeasure()}
          fallback={(
            <div class={cardStyles.header} aria-hidden="true" data-selection-skip="">
              <span class={styles.counter}>{counterLabel()}</span>
            </div>
          )}
        >
          <div class={cardStyles.header} data-selection-skip="" onKeyDown={handleChromeKeyDown}>
            <div class={cardStyles.headerLeft}>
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
                          aria-label={`Go to Slide ${index + 1}`}
                          aria-current={index === activeIndex()
                            ? 'true'
                            : undefined}
                          onClick={() => scrollSync.goToSlide(index)}
                        />
                      </Tooltip>
                    )}
                  </Index>
                </div>
              </Show>
            </div>
            <div class={cardStyles.headerRight}>
              <IconButton
                icon={ChevronLeft}
                size="sm"
                title="Previous Slide"
                state={props.slides.length === 0 || activeIndex() <= 0
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
                onClick={() => scrollSync.goToSlide(activeIndex() - 1)}
              />
              <IconButton
                icon={ChevronRight}
                size="sm"
                title="Next Slide"
                state={props.slides.length === 0 || activeIndex() >= props.slides.length - 1
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
                onClick={() => scrollSync.goToSlide(activeIndex() + 1)}
              />
              <IconButton
                icon={Maximize2}
                size="sm"
                title="Expand Slides"
                state={props.slides.length === 0
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
                onClick={openExpanded}
              />
            </div>
          </div>
        </Show>
      </Show>
      <div
        class={styles.track}
        data-carousel-track=""
        style={{
          height: heightLatch.explicitTrackHeight(),
        }}
        ref={scrollSync.attachTrack}
      >
        <Index each={props.slides}>
          {(slide, index) => {
            const mountedBeforeSettle = !untrack(heightLatch.initialSettled)
            const usesInitialReadiness = heightLatch.hasParentReadiness
              && index === initialActiveIndex
              && mountedBeforeSettle
            const slideContext = () =>
              usesInitialReadiness
                ? initialSlideContext()
                : otherSlideContext()
            const isActive = createMemo(() => index === activeIndex())
            const isInactive = createMemo(() => isPremeasure() || !isActive())
            const isCollapsed = createMemo(() => heightLatch.collapseInactive() && !isActive())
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
                  ref={el => heightLatch.registerSlideInner(index, el)}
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
