import type { Accessor, JSX } from 'solid-js'
import type {
  MarkdownTocHeading,
  MarkdownTocPlacement,
  MarkdownTocSurface,
} from './tocModel'
import ListTree from 'lucide-solid/icons/list-tree'
import Minus from 'lucide-solid/icons/minus'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show, untrack } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { focusWithoutTooltip, Tooltip } from '~/components/common/Tooltip'
import { joinClassNames } from '~/lib/classNames'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { MARKDOWN_ANCHOR_ATTRIBUTE } from '~/lib/linkFragments'
import { pluralize } from '~/lib/plural'
import * as styles from './MarkdownToc.css'
import {
  collectMarkdownHeadings,
  computeClampedTocOffsetPx,
  estimateTocPanelHeightPx,
  findActiveHeadingIndex,
  findScrollContainerForToc,
  isHeadingVisibleForScrollSpy,
  jumpToMarkdownHeading,
  shouldShowMarkdownToc,
  TOC_ACTIVE_SCROLL_OFFSET_PX,
  TOC_AUTO_EXPAND_MIN_WIDTH_PX,
  TOC_NARROW_AUTO_MINIMIZE_WIDTH_PX,
  TOC_PANEL_MAX_HEIGHT_PX,
} from './tocModel'
import {
  getMarkdownTocExpandedPreference,
  setMarkdownTocExpandedPreference,
} from './tocPreference'

export interface MarkdownTocProps {
  placement: MarkdownTocPlacement
  surface: MarkdownTocSurface
  contentEl: Accessor<HTMLElement | undefined>
  scrollEl?: Accessor<HTMLElement | undefined> | undefined
  viewportEl?: Accessor<HTMLElement | undefined> | undefined
  disabled?: boolean | undefined
  stickyTopPx?: number | undefined
  initialTopPx?: number | undefined
  bottomClearancePx?: number | undefined
  rightOffset?: string | undefined
  anchorScrollClearancePx?: number | undefined
  onAnchorJump?: ((anchor: string) => void) | undefined
}

const MINIMIZED_BUTTON_HEIGHT_PX = 28
const COARSE_MINIMIZED_BUTTON_HEIGHT_PX = 36

function readElementHeightPx(el: HTMLElement): number {
  if (el.offsetHeight > 0)
    return el.offsetHeight
  return Math.round(el.getBoundingClientRect().height)
}

function readViewportWidthPx(el: HTMLElement): number {
  if (el.clientWidth > 0)
    return el.clientWidth
  return Math.round(el.getBoundingClientRect().width)
}

function readViewportHeightPx(el: HTMLElement): number {
  if (el.clientHeight > 0)
    return el.clientHeight
  return Math.round(el.getBoundingClientRect().height)
}

function sameHeadingList(
  prev: readonly MarkdownTocHeading[],
  next: readonly MarkdownTocHeading[],
): boolean {
  if (prev.length !== next.length)
    return false
  for (let i = 0; i < prev.length; i++) {
    const a = prev[i]!
    const b = next[i]!
    if (
      a.id !== b.id
      || a.anchor !== b.anchor
      || a.level !== b.level
      || a.depth !== b.depth
      || a.text !== b.text
      || a.element !== b.element
    ) {
      return false
    }
  }
  return true
}

function scrollListItemIntoNearestView(listEl: HTMLElement, itemEl: HTMLElement): void {
  const listRect = listEl.getBoundingClientRect()
  const itemRect = itemEl.getBoundingClientRect()
  if (listRect.height <= 0 || itemRect.height <= 0) {
    if (typeof itemEl.scrollIntoView === 'function')
      itemEl.scrollIntoView({ block: 'nearest' })
    return
  }
  if (itemRect.top < listRect.top)
    listEl.scrollTop -= listRect.top - itemRect.top
  else if (itemRect.bottom > listRect.bottom)
    listEl.scrollTop += itemRect.bottom - listRect.bottom
}

/**
 * Floating table of contents panel for rendered Markdown documents.
 *
 * Supports two positioning modes:
 * - `'pinned'` inside a non-scrolling viewport stage (`MarkdownFileView`, `ArtifactTabView`)
 * - `'clamped'` inside an embedded document wrapper (`MarkdownTocHost`) using
 *   synchronous `getBoundingClientRect()`-clamped `translate3d` positioning so
 *   virtualized rows with `transform: translateY(...)` track scroll cleanly.
 */
export function MarkdownToc(props: MarkdownTocProps): JSX.Element {
  const panelId = createUniqueId()
  const [headings, setHeadings] = createSignal<MarkdownTocHeading[]>([])
  const [contentHeightPx, setContentHeightPx] = createSignal(0)
  const [viewportWidthPx, setViewportWidthPx] = createSignal(0)
  const [viewportHeightPx, setViewportHeightPx] = createSignal(0)
  const [measuredPanelHeightPx, setMeasuredPanelHeightPx] = createSignal(0)
  const [activeHeadingId, setActiveHeadingId] = createSignal<string | undefined>(undefined)
  const [coarsePointer, setCoarsePointer] = createSignal(false)
  const [chatExpanded, setChatExpanded] = createSignal(false)
  const [narrowExpanded, setNarrowExpanded] = createSignal(false)
  const [panelEl, setPanelEl] = createSignal<HTMLElement | undefined>(undefined)
  const [clampedAnchorEl, setClampedAnchorEl] = createSignal<HTMLDivElement | undefined>(undefined)

  let listEl: HTMLUListElement | undefined
  let minimizeButtonEl: HTMLButtonElement | undefined
  let restoreButtonEl: HTMLButtonElement | undefined
  let resolvedScrollEl: HTMLElement | null = null
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const stickyTopPx = () => props.stickyTopPx ?? 8
  const initialTopPx = () => props.initialTopPx ?? 0
  const bottomClearancePx = () => props.bottomClearancePx ?? 12
  const rightOffset = () => props.rightOffset ?? '0px'
  const anchorScrollClearancePx = () => props.anchorScrollClearancePx ?? 0

  const maxPanelHeightPx = createMemo(() => {
    const vh = viewportHeightPx()
    const available = vh > 0
      ? Math.max(0, vh - stickyTopPx() - bottomClearancePx())
      : TOC_PANEL_MAX_HEIGHT_PX
    return Math.min(TOC_PANEL_MAX_HEIGHT_PX, available)
  })

  const estimatedPanelHeightPx = createMemo(() =>
    estimateTocPanelHeightPx(headings().length, {
      maxPanelHeightPx: maxPanelHeightPx(),
      coarsePointer: coarsePointer(),
    }),
  )

  const isWideViewer = createMemo(() =>
    props.surface === 'viewer' && viewportWidthPx() >= TOC_AUTO_EXPAND_MIN_WIDTH_PX,
  )

  const expanded = createMemo(() => {
    if (props.disabled)
      return false
    if (props.surface === 'chat')
      return chatExpanded()
    if (isWideViewer())
      return getMarkdownTocExpandedPreference() ?? true
    return narrowExpanded()
  })

  const effectivePanelHeightPx = createMemo(() => {
    const estimated = estimatedPanelHeightPx()
    if (expanded()) {
      const measured = measuredPanelHeightPx()
      if (measured > 0)
        return Math.min(estimated, measured)
    }
    return estimated
  })

  const visible = createMemo(() => {
    if (props.disabled)
      return false
    return shouldShowMarkdownToc({
      headingCount: headings().length,
      contentHeightPx: contentHeightPx(),
      tocPanelHeightPx: effectivePanelHeightPx(),
    })
  })

  const setExpandedState = (next: boolean) => {
    if (props.surface === 'chat') {
      setChatExpanded(next)
      return
    }
    if (isWideViewer()) {
      setMarkdownTocExpandedPreference(next)
      return
    }
    setNarrowExpanded(next)
  }

  const updateScrollSpy = (
    content: HTMLElement,
    scroll: HTMLElement | null,
    currentHeadings: readonly MarkdownTocHeading[],
    placement: MarkdownTocPlacement,
    clearancePx: number,
  ) => {
    if (currentHeadings.length === 0 || !scroll) {
      setActiveHeadingId(undefined)
      return
    }
    const scrollRect = scroll.getBoundingClientRect()
    const tops: Array<number | null> = currentHeadings.map((heading) => {
      if (!heading.element.isConnected || !isHeadingVisibleForScrollSpy(heading.element))
        return null
      return heading.element.getBoundingClientRect().top - scrollRect.top
    })
    const scrollAtBottom = scroll.scrollTop > 0
      && scroll.scrollHeight > scroll.clientHeight + 1
      && scroll.scrollTop + scroll.clientHeight >= scroll.scrollHeight - 1
    const atBottom = placement === 'clamped'
      ? scrollAtBottom && content.getBoundingClientRect().bottom <= scrollRect.bottom + 1
      : scrollAtBottom
    const threshold = clearancePx + TOC_ACTIVE_SCROLL_OFFSET_PX
    const index = findActiveHeadingIndex(tops, threshold, atBottom)
    setActiveHeadingId(index >= 0
      ? currentHeadings[index]?.id
      : undefined)
  }

  const updateClampedPosition = (
    content: HTMLElement,
    scroll: HTMLElement | null,
    placement: MarkdownTocPlacement,
  ) => {
    if (placement !== 'clamped')
      return
    const anchorEl = untrack(clampedAnchorEl)
    if (!anchorEl || !scroll)
      return
    const scrollRect = scroll.getBoundingClientRect()
    const hostRect = content.getBoundingClientRect()
    const hostHeight = readElementHeightPx(content)
    const isExpanded = untrack(expanded)
    const tocHeight = isExpanded
      ? (untrack(measuredPanelHeightPx) || untrack(estimatedPanelHeightPx))
      : (anchorEl.offsetHeight || (untrack(coarsePointer)
          ? COARSE_MINIMIZED_BUTTON_HEIGHT_PX
          : MINIMIZED_BUTTON_HEIGHT_PX))
    const offsetY = computeClampedTocOffsetPx({
      scrollTopEdgePx: scrollRect.top,
      hostTopPx: hostRect.top,
      hostHeightPx: hostHeight,
      tocHeightPx: tocHeight,
      initialTopPx: untrack(initialTopPx),
      stickyTopPx: untrack(stickyTopPx),
      bottomPaddingPx: untrack(bottomClearancePx),
    })
    anchorEl.style.transform = `translate3d(0, ${offsetY}px, 0)`
  }

  // Track coarse pointer media query only when enabled.
  createEffect(() => {
    if (props.disabled)
      return
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function')
      return
    const mq = window.matchMedia('(pointer: coarse)')
    setCoarsePointer(mq.matches)
    const onChange = (event: MediaQueryListEvent) => {
      setCoarsePointer(event.matches)
    }
    mq.addEventListener('change', onChange)
    onCleanup(() => {
      mq.removeEventListener('change', onChange)
    })
  })

  // Measure live expanded panel height via ResizeObserver so font-metric
  // variance never flickers a newly expanded panel out of visibility.
  createEffect(() => {
    if (props.disabled) {
      setMeasuredPanelHeightPx(0)
      return
    }
    const el = panelEl()
    if (!el) {
      setMeasuredPanelHeightPx(0)
      return
    }
    const placement = props.placement
    const measurePanel = () => {
      setMeasuredPanelHeightPx(readElementHeightPx(el))
      const content = untrack(props.contentEl)
      if (content)
        updateClampedPosition(content, resolvedScrollEl, placement)
    }
    measurePanel()
    if (typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(measurePanel)
      ro.observe(el)
      onCleanup(() => {
        ro.disconnect()
      })
    }
  })

  // Re-apply clamped offset immediately whenever anchor mounts or layout props change.
  createEffect(() => {
    if (props.disabled || props.placement !== 'clamped')
      return
    const content = props.contentEl()
    const anchor = clampedAnchorEl()
    // Track reactive geometry inputs.
    expanded()
    measuredPanelHeightPx()
    estimatedPanelHeightPx()
    contentHeightPx()
    initialTopPx()
    stickyTopPx()
    bottomClearancePx()
    if (!content || !anchor)
      return
    const scroll = props.scrollEl?.() ?? resolvedScrollEl ?? findScrollContainerForToc(content)
    updateClampedPosition(content, scroll, 'clamped')
  })

  // Main observation effect: scans headings, measures content & viewport, listens
  // to passive scroll events, and tracks virtualizer transform updates in clamped mode.
  createEffect(() => {
    if (props.disabled) {
      resolvedScrollEl = null
      return
    }
    const content = props.contentEl()
    if (!content) {
      resolvedScrollEl = null
      setHeadings([])
      setContentHeightPx(0)
      return
    }

    const placement = props.placement
    const clearancePx = anchorScrollClearancePx()
    const explicitScroll = props.scrollEl?.()
    const scroll = explicitScroll ?? findScrollContainerForToc(content)
    resolvedScrollEl = scroll
    const explicitViewport = props.viewportEl?.()
    const viewport = explicitViewport ?? scroll ?? content

    let effectDisposed = false
    let pendingMutationRefresh = false
    let pendingTransformRefresh = false

    const measureDimensions = () => {
      setContentHeightPx(readElementHeightPx(content))
      if (viewport) {
        setViewportWidthPx(readViewportWidthPx(viewport))
        setViewportHeightPx(readViewportHeightPx(viewport))
      }
    }

    const refreshHeadingsAndLayout = () => {
      if (effectDisposed || disposed)
        return
      const next = collectMarkdownHeadings(content)
      setHeadings(prev => (sameHeadingList(prev, next)
        ? prev
        : next))
      measureDimensions()
      updateScrollSpy(content, scroll, next, placement, clearancePx)
      updateClampedPosition(content, scroll, placement)
    }

    const handlePositionAndSpy = () => {
      if (effectDisposed || disposed)
        return
      updateClampedPosition(content, scroll, placement)
      updateScrollSpy(content, scroll, untrack(headings), placement, clearancePx)
    }

    const scheduleMutationRefresh = () => {
      if (pendingMutationRefresh)
        return
      pendingMutationRefresh = true
      queueMicrotask(() => {
        pendingMutationRefresh = false
        refreshHeadingsAndLayout()
      })
    }

    const scheduleTransformRefresh = () => {
      if (pendingTransformRefresh)
        return
      pendingTransformRefresh = true
      queueMicrotask(() => {
        pendingTransformRefresh = false
        handlePositionAndSpy()
      })
    }

    refreshHeadingsAndLayout()

    const mutationObserver = typeof MutationObserver !== 'undefined'
      ? new MutationObserver(scheduleMutationRefresh)
      : undefined
    mutationObserver?.observe(content, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: [MARKDOWN_ANCHOR_ATTRIBUTE],
    })

    let transformObserver: MutationObserver | undefined
    if (props.placement === 'clamped' && typeof MutationObserver !== 'undefined') {
      const chatRow = content.closest('[data-chat-row-id]')
      if (chatRow) {
        transformObserver = new MutationObserver(scheduleTransformRefresh)
        transformObserver.observe(chatRow, {
          attributes: true,
          attributeFilter: ['style'],
        })
        if (chatRow.parentElement) {
          transformObserver.observe(chatRow.parentElement, {
            attributes: true,
            attributeFilter: ['style'],
          })
        }
      }
    }

    const resizeObserver = typeof ResizeObserver !== 'undefined'
      ? new ResizeObserver(() => {
          if (effectDisposed || disposed)
            return
          measureDimensions()
          handlePositionAndSpy()
        })
      : undefined
    resizeObserver?.observe(content)
    if (viewport && viewport !== content)
      resizeObserver?.observe(viewport)
    if (scroll && scroll !== content && scroll !== viewport)
      resizeObserver?.observe(scroll)

    const scrollTarget: EventTarget | null = scroll === document.documentElement || scroll === document.body
      ? window
      : scroll
    scrollTarget?.addEventListener('scroll', handlePositionAndSpy, { passive: true })

    onCleanup(() => {
      effectDisposed = true
      mutationObserver?.disconnect()
      transformObserver?.disconnect()
      resizeObserver?.disconnect()
      scrollTarget?.removeEventListener('scroll', handlePositionAndSpy)
    })
  })

  const handleMinimize = (restoreFocus: boolean) => {
    setExpandedState(false)
    if (!restoreFocus)
      return
    queueMicrotask(() => {
      if (!disposed && restoreButtonEl?.isConnected)
        focusWithoutTooltip(restoreButtonEl, { preventScroll: true })
    })
  }

  const handleRestore = () => {
    setExpandedState(true)
    queueMicrotask(() => {
      if (!disposed && minimizeButtonEl?.isConnected)
        focusWithoutTooltip(minimizeButtonEl, { preventScroll: true })
    })
  }

  const handleHeadingClick = (heading: MarkdownTocHeading, buttonEl: HTMLButtonElement) => {
    const content = props.contentEl()
    jumpToMarkdownHeading(heading, {
      container: content ?? null,
      clearancePx: anchorScrollClearancePx(),
      onAnchorJump: props.onAnchorJump,
    })
    setActiveHeadingId(heading.id)
    if (listEl)
      scrollListItemIntoNearestView(listEl, buttonEl)
    if (viewportWidthPx() > 0 && viewportWidthPx() < TOC_NARROW_AUTO_MINIMIZE_WIDTH_PX)
      handleMinimize(true)
  }

  const handlePanelKeyDown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || isImeKeyEvent(event))
      return
    event.preventDefault()
    event.stopPropagation()
    handleMinimize(true)
  }

  const renderContent = (): JSX.Element => (
    <Show
      when={expanded()}
      fallback={(
        <Tooltip text="Show Table of Contents" ariaLabel>
          <button
            ref={(el) => {
              restoreButtonEl = el
            }}
            type="button"
            class={styles.minimizedButton}
            data-testid="markdown-toc-restore"
            aria-expanded={false}
            aria-controls={panelId}
            onClick={handleRestore}
          >
            <Icon icon={ListTree} size="xs" />
          </button>
        </Tooltip>
      )}
    >
      <nav
        ref={(el) => {
          setPanelEl(el)
          onCleanup(() => {
            setPanelEl(prev => (prev === el
              ? undefined
              : prev))
          })
        }}
        id={panelId}
        class={styles.panel}
        style={{ 'max-height': `${maxPanelHeightPx()}px` }}
        aria-label="Table of Contents"
        data-testid="markdown-toc-panel"
        on:keydown={handlePanelKeyDown}
      >
        <div class={styles.header}>
          <div class={styles.headerHeading}>
            <span class={styles.title}>Contents</span>
            <span class={styles.count}>{pluralize(headings().length, 'heading')}</span>
          </div>
          <IconButton
            ref={(el) => {
              minimizeButtonEl = el
            }}
            icon={Minus}
            iconSize="xs"
            size="sm"
            title="Minimize Table of Contents"
            aria-expanded={true}
            aria-controls={panelId}
            data-testid="markdown-toc-minimize"
            onClick={() => handleMinimize(true)}
          />
        </div>
        <ul
          ref={(el) => {
            listEl = el
          }}
          class={styles.list}
        >
          <For each={headings()}>
            {(heading) => {
              const isActive = () => activeHeadingId() === heading.id
              return (
                <li class={styles.listItem}>
                  <Tooltip text={heading.text} showWhen="clipped">
                    <button
                      type="button"
                      class={joinClassNames(
                        styles.itemButton,
                        isActive() && styles.itemButtonActive,
                      )}
                      style={{ '--toc-depth': String(heading.depth) }}
                      data-testid="markdown-toc-item"
                      aria-current={isActive()
                        ? 'location'
                        : undefined}
                      onClick={event => handleHeadingClick(heading, event.currentTarget)}
                    >
                      <span class={styles.itemLabel}>{heading.text}</span>
                    </button>
                  </Tooltip>
                </li>
              )
            }}
          </For>
        </ul>
      </nav>
    </Show>
  )

  return (
    <Show when={visible()}>
      <Show
        when={props.placement === 'clamped'}
        fallback={(
          <div
            class={styles.pinnedAnchor}
            style={{
              'top': `${stickyTopPx()}px`,
              '--toc-right-offset': rightOffset(),
            }}
            data-selection-skip=""
            data-testid="markdown-toc"
            data-toc-state={expanded()
              ? 'expanded'
              : 'minimized'}
          >
            {renderContent()}
          </div>
        )}
      >
        <div
          class={styles.clampedOverlay}
          data-selection-skip=""
        >
          <div
            ref={(el) => {
              setClampedAnchorEl(el)
              onCleanup(() => {
                setClampedAnchorEl(prev => (prev === el
                  ? undefined
                  : prev))
              })
            }}
            class={styles.clampedAnchor}
            style={{ '--toc-right-offset': rightOffset() }}
            data-testid="markdown-toc"
            data-toc-state={expanded()
              ? 'expanded'
              : 'minimized'}
          >
            {renderContent()}
          </div>
        </div>
      </Show>
    </Show>
  )
}
