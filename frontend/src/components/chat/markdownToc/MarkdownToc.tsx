import type { Accessor, JSX } from 'solid-js'
import type { MarkdownTocHeading } from './tocModel'
import ListTree from 'lucide-solid/icons/list-tree'
import Minus from 'lucide-solid/icons/minus'
import { batch, createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, Show, untrack } from 'solid-js'
import { createStore, reconcile } from 'solid-js/store'
import { LAYOUT_PIVOT_IGNORE_ATTRIBUTE } from '~/components/chat/chatLayoutPivot'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { focusWithoutTooltip, Tooltip } from '~/components/common/Tooltip'
import { joinClassNames } from '~/lib/classNames'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { bindElementSignal } from '~/lib/keyedElementRefs'
import { MARKDOWN_ANCHOR_ATTRIBUTE } from '~/lib/linkFragments'
import { pluralize } from '~/lib/plural'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './MarkdownToc.css'
import {
  collectMarkdownHeadings,
  computeClampedTocOffsetPx,
  estimateTocPanelHeightPx,
  findActiveHeadingIndex,
  findScrollContainerForToc,
  isDocumentScrollElement,
  jumpToMarkdownHeading,
  measureVisibleHeadingRect,
  readScrollViewportRect,
  shouldShowMarkdownToc,
  TOC_ACTIVE_SCROLL_OFFSET_PX,
  TOC_AUTO_EXPAND_MIN_WIDTH_PX,
  TOC_COARSE_MIN_PANEL_HEIGHT_PX,
  TOC_COARSE_MINIMIZED_BUTTON_SIZE_PX,
  TOC_MIN_HEADINGS,
  TOC_MIN_PANEL_HEIGHT_PX,
  TOC_MINIMIZED_BUTTON_SIZE_PX,
  TOC_NARROW_AUTO_MINIMIZE_WIDTH_PX,
  TOC_PANEL_MAX_HEIGHT_PX,
} from './tocModel'
import {
  getMarkdownTocExpandedPreference,
  setMarkdownTocExpandedPreference,
} from './tocPreference'

export type MarkdownTocProps = {
  contentEl: Accessor<HTMLElement | undefined>
  scrollEl?: Accessor<HTMLElement | undefined> | undefined
  disabled?: boolean | undefined
  stickyTopPx?: number | undefined
  bottomClearancePx?: number | undefined
  rightOffset?: string | undefined
  anchorScrollClearancePx?: number | undefined
  onAnchorJump?: ((anchor: string) => void) | undefined
} & (
  | { mode: 'viewer', initialTopPx?: never }
  | { mode: 'embedded', initialTopPx?: number | undefined }
)

function readElementHeightPx(el: HTMLElement): number {
  if (el.offsetHeight > 0)
    return el.offsetHeight
  return Math.round(el.getBoundingClientRect().height)
}

function readViewportWidthPx(el: HTMLElement): number {
  if (isDocumentScrollElement(el)) {
    const win = el.ownerDocument.defaultView
    if (win && win.innerWidth > 0)
      return win.innerWidth
  }
  if (el.clientWidth > 0)
    return el.clientWidth
  return Math.round(el.getBoundingClientRect().width)
}

function readViewportHeightPx(el: HTMLElement): number {
  if (isDocumentScrollElement(el)) {
    const win = el.ownerDocument.defaultView
    if (win && win.innerHeight > 0)
      return win.innerHeight
  }
  if (el.clientHeight > 0)
    return el.clientHeight
  return Math.round(el.getBoundingClientRect().height)
}

function readScrollAtBottom(scroll: HTMLElement): boolean {
  if (isDocumentScrollElement(scroll)) {
    const win = scroll.ownerDocument.defaultView
    const scrollTop = win?.scrollY ?? scroll.scrollTop
    const clientHeight = win && win.innerHeight > 0
      ? win.innerHeight
      : scroll.clientHeight
    return scrollTop > 0
      && scroll.scrollHeight > clientHeight + 1
      && scrollTop + clientHeight >= scroll.scrollHeight - 1
  }
  return scroll.scrollTop > 0
    && scroll.scrollHeight > scroll.clientHeight + 1
    && scroll.scrollTop + scroll.clientHeight >= scroll.scrollHeight - 1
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
 * Supports two modes:
 * - `'viewer'`: pinned inside a non-scrolling viewport stage (`MarkdownFileView`,
 *   `ArtifactTabView`) with persisted wide-pane expand state.
 * - `'embedded'`: clamped inside an embedded document wrapper (`MarkdownTocHost`)
 *   using synchronous `getBoundingClientRect()`-clamped `translate3d` positioning
 *   so virtualized rows with `transform: translateY(...)` track scroll cleanly.
 */
export function MarkdownToc(props: MarkdownTocProps): JSX.Element {
  const panelId = createUniqueId()
  const [headingStore, setHeadingStore] = createStore<{ items: MarkdownTocHeading[] }>({ items: [] })
  const [contentHeightPx, setContentHeightPx] = createSignal(0)
  const [viewportWidthPx, setViewportWidthPx] = createSignal(0)
  const [viewportHeightPx, setViewportHeightPx] = createSignal(0)
  const [measuredPanelHeightPx, setMeasuredPanelHeightPx] = createSignal(0)
  const [activeHeadingId, setActiveHeadingId] = createSignal<string | undefined>(undefined)
  const [coarsePointer, setCoarsePointer] = createSignal(false)
  const [localExpanded, setLocalExpanded] = createSignal(false)
  const [panelEl, setPanelEl] = createSignal<HTMLElement | undefined>(undefined)
  const [clampedAnchorEl, setClampedAnchorEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [resolvedScrollEl, setResolvedScrollEl] = createSignal<HTMLElement | null>(null)

  let overlayRootEl: HTMLDivElement | undefined
  let listEl: HTMLUListElement | undefined
  let minimizeButtonEl: HTMLButtonElement | undefined
  let restoreButtonEl: HTMLButtonElement | undefined
  let disposed = false
  onCleanup(() => {
    disposed = true
  })

  const stickyTopPx = () => props.stickyTopPx ?? 8
  const initialTopPx = () => (props.mode === 'embedded'
    ? (props.initialTopPx ?? 0)
    : 0)
  const bottomClearancePx = () => props.bottomClearancePx ?? 12
  const rightOffset = () => props.rightOffset ?? '0px'
  const anchorScrollClearancePx = () => props.anchorScrollClearancePx ?? 0

  const hasEnoughHeadings = createMemo(() => headingStore.items.length >= TOC_MIN_HEADINGS)

  const minPanelHeightPx = () => (coarsePointer()
    ? TOC_COARSE_MIN_PANEL_HEIGHT_PX
    : TOC_MIN_PANEL_HEIGHT_PX)

  const maxPanelHeightPx = createMemo(() => {
    const vh = viewportHeightPx()
    const available = vh > 0
      ? Math.max(0, vh - stickyTopPx() - bottomClearancePx())
      : TOC_PANEL_MAX_HEIGHT_PX
    if (available < minPanelHeightPx())
      return 0
    return Math.min(TOC_PANEL_MAX_HEIGHT_PX, available)
  })

  const estimatedPanelHeightPx = createMemo(() =>
    estimateTocPanelHeightPx(headingStore.items.length, {
      maxPanelHeightPx: maxPanelHeightPx(),
      coarsePointer: coarsePointer(),
    }),
  )

  const isWideViewer = createMemo(() =>
    props.mode === 'viewer' && viewportWidthPx() >= TOC_AUTO_EXPAND_MIN_WIDTH_PX,
  )

  const expanded = createMemo(() => {
    if (props.disabled)
      return false
    if (isWideViewer())
      return getMarkdownTocExpandedPreference() ?? true
    return localExpanded()
  })

  const visible = createMemo(() => {
    if (props.disabled)
      return false
    const availableContentHeight = props.mode === 'embedded'
      ? Math.max(0, contentHeightPx() - initialTopPx())
      : contentHeightPx()
    return shouldShowMarkdownToc({
      headingCount: headingStore.items.length,
      contentHeightPx: availableContentHeight,
      tocPanelHeightPx: estimatedPanelHeightPx(),
    })
  })

  const setExpandedState = (next: boolean) => {
    if (isWideViewer()) {
      setMarkdownTocExpandedPreference(next)
      return
    }
    setLocalExpanded(next)
  }

  const updateScrollSpy = (
    content: HTMLElement,
    scroll: HTMLElement | null,
    currentHeadings: readonly MarkdownTocHeading[],
    mode: MarkdownTocProps['mode'],
    clearancePx: number,
    precomputed?: { scrollRect: { top: number, bottom: number }, hostRect?: DOMRect | undefined },
  ) => {
    if (!untrack(visible) || !untrack(expanded))
      return
    if (currentHeadings.length === 0 || !scroll) {
      setActiveHeadingId(undefined)
      return
    }
    const scrollRect = precomputed?.scrollRect ?? readScrollViewportRect(scroll)
    const tops: Array<number | null> = currentHeadings.map((heading) => {
      if (!heading.element.isConnected)
        return null
      const rect = measureVisibleHeadingRect(heading.element)
      if (!rect)
        return null
      return rect.top - scrollRect.top
    })
    const scrollAtBottom = readScrollAtBottom(scroll)
    const atBottom = mode === 'embedded'
      ? scrollAtBottom && (precomputed?.hostRect ?? content.getBoundingClientRect()).bottom <= scrollRect.bottom + 1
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
    mode: MarkdownTocProps['mode'],
    precomputed?: { scrollRect: { top: number, bottom: number }, hostRect: DOMRect },
  ) => {
    if (mode !== 'embedded')
      return
    const anchorEl = untrack(clampedAnchorEl)
    if (!anchorEl || !scroll)
      return
    const scrollRect = precomputed?.scrollRect ?? readScrollViewportRect(scroll)
    const hostRect = precomputed?.hostRect ?? content.getBoundingClientRect()
    const hostHeight = readElementHeightPx(content)
    const isExpanded = untrack(expanded)
    const tocHeight = isExpanded
      ? (untrack(measuredPanelHeightPx) || untrack(estimatedPanelHeightPx))
      : (anchorEl.offsetHeight || (untrack(coarsePointer)
          ? TOC_COARSE_MINIMIZED_BUTTON_SIZE_PX
          : TOC_MINIMIZED_BUTTON_SIZE_PX))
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

  const updatePositionAndSpy = (
    content: HTMLElement,
    scroll: HTMLElement | null,
    mode: MarkdownTocProps['mode'],
    clearancePx: number,
  ) => {
    if (!scroll)
      return
    const needsClamping = mode === 'embedded' && untrack(clampedAnchorEl) !== undefined
    const needsSpy = untrack(visible) && untrack(expanded)
    if (!needsClamping && !needsSpy)
      return
    const scrollRect = readScrollViewportRect(scroll)
    const hostRect = needsClamping
      ? content.getBoundingClientRect()
      : undefined
    if (needsClamping && hostRect)
      updateClampedPosition(content, scroll, mode, { scrollRect, hostRect })
    if (needsSpy)
      updateScrollSpy(content, scroll, untrack(() => headingStore.items), mode, clearancePx, { scrollRect, hostRect })
  }

  // Effect A: Lightweight heading collection and DOM mutation watch.
  // Clears state immediately when disabled or unmounted so stale headings never
  // flash or retain detached DOM nodes.
  createEffect(() => {
    const content = props.disabled
      ? undefined
      : props.contentEl()
    if (!content) {
      batch(() => {
        setHeadingStore('items', [])
        setContentHeightPx(0)
        setActiveHeadingId(undefined)
        setMeasuredPanelHeightPx(0)
        setResolvedScrollEl(null)
      })
      return
    }

    let effectDisposed = false
    let pendingMutationRefresh = false

    const syncHeadings = () => {
      if (effectDisposed || disposed)
        return
      const next = collectMarkdownHeadings(content)
      if (!sameHeadingList(untrack(() => headingStore.items), next))
        setHeadingStore('items', reconcile(next, { key: 'id' }))
    }

    syncHeadings()

    const mutationObserver = typeof MutationObserver !== 'undefined'
      ? new MutationObserver((records) => {
          // Ignore self-mutations caused by mounting/toggling the ToC overlay
          // inside `MarkdownTocHost`'s outer wrapper element.
          const overlay = overlayRootEl
          if (overlay && records.every(record => overlay.contains(record.target)))
            return
          if (pendingMutationRefresh)
            return
          pendingMutationRefresh = true
          queueMicrotask(() => {
            pendingMutationRefresh = false
            syncHeadings()
          })
        })
      : undefined
    mutationObserver?.observe(content, {
      childList: true,
      subtree: true,
      attributes: true,
      attributeFilter: [MARKDOWN_ANCHOR_ATTRIBUTE],
    })

    onCleanup(() => {
      effectDisposed = true
      mutationObserver?.disconnect()
    })
  })

  // Effect B: Dimension observation and coarse-pointer tracking. Runs only
  // once the host has at least TOC_MIN_HEADINGS headings, avoiding per-row
  // `getComputedStyle` walks, `matchMedia`, and `ResizeObserver` overhead on
  // 0- and 1-heading chat rows.
  createEffect(() => {
    if (props.disabled || !hasEnoughHeadings()) {
      setResolvedScrollEl(null)
      return
    }
    const content = props.contentEl()
    if (!content) {
      setResolvedScrollEl(null)
      return
    }

    const explicitScroll = props.scrollEl?.()
    const scroll = explicitScroll ?? findScrollContainerForToc(content)
    const viewport = scroll ?? content

    let effectDisposed = false

    const measureDimensions = () => {
      if (effectDisposed || disposed)
        return
      batch(() => {
        setContentHeightPx(readElementHeightPx(content))
        setViewportWidthPx(readViewportWidthPx(viewport))
        setViewportHeightPx(readViewportHeightPx(viewport))
      })
    }

    batch(() => {
      setResolvedScrollEl(scroll)
      measureDimensions()
    })

    if (typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
      const mq = window.matchMedia('(pointer: coarse)')
      setCoarsePointer(mq.matches)
      const onChange = (event: MediaQueryListEvent) => {
        setCoarsePointer(event.matches)
      }
      mq.addEventListener('change', onChange)
      onCleanup(() => {
        mq.removeEventListener('change', onChange)
      })
    }

    const resizeObserver = createRafResizeObserver(() => {
      if (effectDisposed || disposed)
        return
      measureDimensions()
      updateScrollSpy(content, scroll, untrack(() => headingStore.items), props.mode, untrack(anchorScrollClearancePx))
    })
    resizeObserver?.observe(content)
    if (viewport !== content)
      resizeObserver?.observe(viewport)

    onCleanup(() => {
      effectDisposed = true
      resizeObserver?.disconnect()
    })
  })

  // Effect C: Active scroll and virtualizer-transform listeners. Runs only when
  // the ToC is actually visible so off-threshold chat rows attach zero scroll
  // or style-mutation listeners.
  createEffect(() => {
    if (props.disabled || !visible())
      return
    const content = props.contentEl()
    const scroll = resolvedScrollEl()
    if (!content || !scroll)
      return

    const mode = props.mode
    const clearancePx = anchorScrollClearancePx()
    let effectDisposed = false
    let pendingTransformRefresh = false

    const handleScrollOrTransform = () => {
      if (effectDisposed || disposed)
        return
      updatePositionAndSpy(content, scroll, mode, clearancePx)
    }

    let transformObserver: MutationObserver | undefined
    if (mode === 'embedded' && typeof MutationObserver !== 'undefined') {
      const chatRow = content.closest('[data-chat-row-id]')
      if (chatRow) {
        transformObserver = new MutationObserver(() => {
          if (pendingTransformRefresh)
            return
          pendingTransformRefresh = true
          queueMicrotask(() => {
            pendingTransformRefresh = false
            handleScrollOrTransform()
          })
        })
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

    const scrollTarget: EventTarget = isDocumentScrollElement(scroll)
      ? window
      : scroll
    scrollTarget.addEventListener('scroll', handleScrollOrTransform, { passive: true })

    onCleanup(() => {
      effectDisposed = true
      transformObserver?.disconnect()
      scrollTarget.removeEventListener('scroll', handleScrollOrTransform)
    })
  })

  // Effect D: Measure live expanded panel height for embedded clamping.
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
    const measurePanel = () => {
      setMeasuredPanelHeightPx(readElementHeightPx(el))
    }
    measurePanel()
    const ro = createRafResizeObserver(measurePanel)
    ro?.observe(el)
    onCleanup(() => {
      ro?.disconnect()
    })
  })

  // Effect E: Single reactive owner for clamped offset when anchor mounts or
  // layout/size signals change (scroll and transform events call
  // `updatePositionAndSpy` directly).
  createEffect(() => {
    if (props.disabled || props.mode !== 'embedded' || !visible())
      return
    const content = props.contentEl()
    const anchor = clampedAnchorEl()
    const scroll = resolvedScrollEl()
    // Track reactive geometry inputs.
    expanded()
    measuredPanelHeightPx()
    estimatedPanelHeightPx()
    contentHeightPx()
    coarsePointer()
    initialTopPx()
    stickyTopPx()
    bottomClearancePx()
    if (!content || !anchor || !scroll)
      return
    updateClampedPosition(content, scroll, 'embedded')
  })

  // Effect F: Refresh scroll-spy whenever the panel becomes visible & expanded
  // or its headings/clearance change.
  createEffect(() => {
    if (props.disabled || !visible() || !expanded())
      return
    const content = props.contentEl()
    const scroll = resolvedScrollEl()
    const items = headingStore.items
    // Track length so appends refresh active heading immediately.
    void items.length
    const clearancePx = anchorScrollClearancePx()
    if (!content || !scroll)
      return
    updateScrollSpy(content, scroll, items, props.mode, clearancePx)
  })

  const handleMinimize = () => {
    setExpandedState(false)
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
      handleMinimize()
  }

  const handlePanelKeyDown = (event: KeyboardEvent) => {
    if (event.key !== 'Escape' || isImeKeyEvent(event))
      return
    event.preventDefault()
    event.stopPropagation()
    handleMinimize()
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
        ref={bindElementSignal(setPanelEl)}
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
            <span class={styles.count}>{pluralize(headingStore.items.length, 'heading')}</span>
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
            onClick={handleMinimize}
          />
        </div>
        <ul
          ref={(el) => {
            listEl = el
          }}
          class={styles.list}
        >
          <For each={headingStore.items}>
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
        when={props.mode === 'embedded'}
        fallback={(
          <div
            ref={(el) => {
              overlayRootEl = el
              onCleanup(() => {
                if (overlayRootEl === el)
                  overlayRootEl = undefined
              })
            }}
            class={styles.pinnedAnchor}
            style={{
              'top': `${stickyTopPx()}px`,
              '--toc-right-offset': rightOffset(),
            }}
            data-selection-skip=""
            {...{ [LAYOUT_PIVOT_IGNORE_ATTRIBUTE]: '' }}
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
          ref={(el) => {
            overlayRootEl = el
            onCleanup(() => {
              if (overlayRootEl === el)
                overlayRootEl = undefined
            })
          }}
          class={styles.clampedOverlay}
          data-selection-skip=""
          {...{ [LAYOUT_PIVOT_IGNORE_ATTRIBUTE]: '' }}
        >
          <div
            ref={bindElementSignal(setClampedAnchorEl)}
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
