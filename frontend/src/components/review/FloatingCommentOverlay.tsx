import type { Accessor, JSX } from 'solid-js'
import type { ResolvedQuoteAnchor, TextQuoteAnchor } from './textQuoteMatcher'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack, useContext } from 'solid-js'
import { Portal } from 'solid-js/web'
import { IconButton } from '~/components/common/IconButton'
import { Tooltip } from '~/components/common/Tooltip'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { DraftCommentEditor } from './DraftCommentEditor'
import * as styles from './FloatingCommentOverlay.css'
import { formatTargetRangeLabel, InlineCommentCard } from './InlineCommentAnnotation'
import { anchorFromDraftComment, anchorFromReviewCommentAnchor, createTextQuoteResolver, resolveTextQuote } from './textQuoteMatcher'

const HIGHLIGHT_NAME = 'leapmux-draft-comment'
const PIN_HEIGHT_PX = 20
const PIN_RIGHT_INSET_PX = 6
const PIN_VERTICAL_GAP_PX = 22
const PIN_HORIZONTAL_STEP_PX = 26
const POPOVER_GAP_PX = 8

const activeHighlightGroups = new Map<symbol, Range[]>()
let nextOverlayKey = 0

function hasLocatableQuoteAnchor(anchor: TextQuoteAnchor | null): boolean {
  if (!anchor)
    return false
  return Boolean(
    anchor.elementId
    || (anchor.quoteExact && anchor.quoteExact.trim().length > 0)
    || (anchor.startLine !== undefined && anchor.startLine >= 1),
  )
}

function supportsCssHighlights(): boolean {
  return typeof CSS !== 'undefined'
    && 'highlights' in CSS
    && CSS.highlights != null
    && typeof Highlight !== 'undefined'
}

function supportsTopLayerPopover(): boolean {
  return typeof HTMLElement !== 'undefined'
    && typeof HTMLElement.prototype.showPopover === 'function'
}

function syncCssHighlights(): void {
  if (!supportsCssHighlights())
    return
  const allRanges: Range[] = []
  for (const ranges of activeHighlightGroups.values()) {
    for (const r of ranges)
      allRanges.push(r)
  }
  if (allRanges.length === 0) {
    CSS.highlights.delete(HIGHLIGHT_NAME)
  }
  else {
    CSS.highlights.set(HIGHLIGHT_NAME, new Highlight(...allRanges))
  }
}

interface PositionedRect {
  top: number
  left: number
  width: number
  height: number
}

interface ResolvedCommentPin {
  comment: ReviewDraftComment
  hasQuoteAnchor: boolean
  resolved: ResolvedQuoteAnchor | null
  fallbackRects: PositionedRect[]
  pinTop: number
  pinRight: number
  viewportAnchorRect: DOMRect | null
}

function measurePopoverSize(el: HTMLElement | undefined): { width: number, height: number } {
  if (el) {
    const rect = el.getBoundingClientRect()
    const width = rect.width > 0 ? rect.width : el.offsetWidth
    const height = rect.height > 0 ? rect.height : el.offsetHeight
    if (width > 0 && height > 0)
      return { width, height }
  }
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  return { width: Math.min(420, Math.max(240, vw - 24)), height: 140 }
}

function clampPopoverPosition(anchor: DOMRect | null, width = 420, height = 140): { top: number, left: number } {
  const vw = typeof window !== 'undefined' ? window.innerWidth : 1024
  const vh = typeof window !== 'undefined' ? window.innerHeight : 768
  const pad = 12
  const effectiveWidth = Math.min(width, Math.max(0, vw - pad * 2))
  if (!anchor)
    return { top: Math.max(pad, Math.round((vh - height) / 3)), left: Math.max(pad, Math.round((vw - effectiveWidth) / 2)) }
  // Right-align narrow pin anchors so popovers stay inside the content column beside the right-edge pin.
  let left = anchor.width <= 64
    ? anchor.right - effectiveWidth
    : anchor.left
  if (left + effectiveWidth > vw - pad)
    left = vw - effectiveWidth - pad
  if (left < pad)
    left = pad

  const spaceBelow = vh - pad - (anchor.bottom + POPOVER_GAP_PX)
  const spaceAbove = anchor.top - POPOVER_GAP_PX - pad
  let top: number
  if (height <= spaceBelow) {
    top = anchor.bottom + POPOVER_GAP_PX
  }
  else if (height <= spaceAbove) {
    top = anchor.top - height - POPOVER_GAP_PX
  }
  else if (spaceAbove >= spaceBelow) {
    top = Math.max(pad, anchor.top - height - POPOVER_GAP_PX)
  }
  else {
    top = Math.max(pad, Math.min(anchor.bottom + POPOVER_GAP_PX, vh - height - pad))
  }
  if (top < pad)
    top = pad
  return { top: Math.round(top), left: Math.round(left) }
}

export interface FloatingCommentOverlayProps {
  container: Accessor<HTMLElement | undefined>
  workerId: Accessor<string>
  comments: Accessor<readonly ReviewDraftComment[]>
  /** Incrementing signal to re-resolve anchors after async renders or ShadowRoot remounts. */
  contentVersion?: Accessor<number> | undefined
  /** Whether the host surface's async content has finished rendering and is ready for anchor resolution. */
  contentReady?: Accessor<boolean> | undefined
  /** Active selection target for creating a new comment in a floating popover. */
  pendingTarget?: Accessor<SelectionCommentTarget | undefined> | undefined
  onSavePending?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  onCancelPending?: (() => void) | undefined
  /** Comment ID to open and highlight when jumping from the Review Drawer. */
  focusedCommentId?: Accessor<string | undefined> | undefined
  onFocusedCommentHandled?: (() => void) | undefined
  disabled?: boolean | undefined
}

export function FloatingCommentOverlay(props: FloatingCommentOverlayProps): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const highlightKey = Symbol('floating-comment-overlay')
  const overlayKey = `floating-comment-overlay-${++nextOverlayKey}`
  const [measureTick, setMeasureTick] = createSignal(0)
  const [openCommentId, setOpenCommentId] = createSignal<string | undefined>(undefined)
  const [highlightedCommentId, setHighlightedCommentId] = createSignal<string | undefined>(undefined)
  const [popoverCoords, setPopoverCoords] = createSignal<{ top: number, left: number }>({ top: 64, left: 64 })
  const [popoverAnchorRect, setPopoverAnchorRect] = createSignal<DOMRect | null>(null)
  const [activeAnchorEl, setActiveAnchorEl] = createSignal<HTMLElement | undefined>(undefined)
  const [pendingSaving, setPendingSaving] = createSignal(false)
  const [pendingError, setPendingError] = createSignal<string | undefined>(undefined)
  const [popoverEl, setPopoverEl] = createSignal<HTMLDivElement | undefined>(undefined)

  const syncPopoverCoords = (explicitAnchor?: DOMRect | null) => {
    untrack(() => {
      const liveAnchorEl = activeAnchorEl()
      const anchor = explicitAnchor !== undefined
        ? explicitAnchor
        : (liveAnchorEl?.isConnected ? liveAnchorEl.getBoundingClientRect() : popoverAnchorRect())
      const { width, height } = measurePopoverSize(popoverEl())
      setPopoverCoords(clampPopoverPosition(anchor, width, height))
    })
  }

  onCleanup(() => {
    activeHighlightGroups.delete(highlightKey)
    syncCssHighlights()
    draftComments?.clearOverlayAnchors?.(overlayKey)
  })

  // Re-resolve when the host container resizes or the window resizes.
  createEffect(() => {
    const el = props.container()
    if (!el)
      return
    const bump = () => setMeasureTick(t => t + 1)
    let ro: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(bump)
      ro.observe(el)
    }
    window.addEventListener('resize', bump)
    onCleanup(() => {
      ro?.disconnect()
      window.removeEventListener('resize', bump)
    })
  })

  const resolvedPins = createMemo<ResolvedCommentPin[]>(() => {
    void measureTick()
    void props.contentVersion?.()
    const el = props.container()
    const list = props.comments()
    if (!el || list.length === 0)
      return []

    const containerRect = el.getBoundingClientRect()
    const scrollTop = el.scrollTop
    const scrollLeft = el.scrollLeft
    const cssHighlightSupported = supportsCssHighlights()
    const resolveQuote = createTextQuoteResolver(el)
    const pins: ResolvedCommentPin[] = []

    for (let idx = 0; idx < list.length; idx++) {
      const comment = list[idx]!
      const quoteAnchor = anchorFromDraftComment(comment)
      const hasQuoteAnchor = hasLocatableQuoteAnchor(quoteAnchor)
      const resolved = quoteAnchor ? resolveQuote(quoteAnchor) : null
      const rects = resolved?.rects ?? []
      const needsFallbackRects = resolved !== null
        && (!cssHighlightSupported || resolved.inShadowRoot || resolved.kind === 'element')
      const fallbackRects: PositionedRect[] = needsFallbackRects
        ? rects.map(r => ({
            top: r.top - containerRect.top + scrollTop,
            left: r.left - containerRect.left + scrollLeft,
            width: Math.max(r.width, 4),
            height: Math.max(r.height, 14),
          }))
        : []

      const firstRect = rects[0] ?? null
      let pinTop = firstRect
        ? Math.max(
            4,
            Math.round(
              firstRect.top - containerRect.top + scrollTop
              + Math.max(0, (Math.min(firstRect.height, 24) - PIN_HEIGHT_PX) / 2),
            ),
          )
        : 6 + idx * 24
      let pinRight = PIN_RIGHT_INSET_PX
      const maxHorizontalRight = Math.max(PIN_RIGHT_INSET_PX, containerRect.width - 32)
      while (pins.some(other =>
        Math.abs(other.pinTop - pinTop) < PIN_VERTICAL_GAP_PX
        && Math.abs(other.pinRight - pinRight) < PIN_HORIZONTAL_STEP_PX,
      )) {
        if (pinRight + PIN_HORIZONTAL_STEP_PX <= maxHorizontalRight) {
          pinRight += PIN_HORIZONTAL_STEP_PX
        }
        else {
          pinRight = PIN_RIGHT_INSET_PX
          pinTop += PIN_VERTICAL_GAP_PX
        }
      }

      pins.push({
        comment,
        hasQuoteAnchor,
        resolved,
        fallbackRects,
        pinTop,
        pinRight,
        viewportAnchorRect: firstRect,
      })
    }
    return pins
  })

  const pinIds = createMemo<string[]>((prev) => {
    const next = resolvedPins().map(p => p.comment.id)
    if (prev && prev.length === next.length && prev.every((id, idx) => id === next[idx]))
      return prev
    return next
  })

  const pinById = createMemo(() => {
    const map = new Map<string, ResolvedCommentPin>()
    for (const pin of resolvedPins())
      map.set(pin.comment.id, pin)
    return map
  })

  // Keep `CSS.highlights` synchronized with Light-DOM Range highlights.
  createEffect(() => {
    const pins = resolvedPins()
    if (!supportsCssHighlights())
      return
    const lightDomRanges: Range[] = []
    for (const pin of pins) {
      if (pin.resolved && pin.resolved.kind === 'range' && !pin.resolved.inShadowRoot) {
        for (const r of pin.resolved.ranges)
          lightDomRanges.push(r)
      }
    }
    if (lightDomRanges.length > 0)
      activeHighlightGroups.set(highlightKey, lightDomRanges)
    else
      activeHighlightGroups.delete(highlightKey)
    syncCssHighlights()
  })

  // If the open comment was deleted, close the popover.
  createEffect(() => {
    const id = openCommentId()
    if (id && !props.comments().some(c => c.id === id))
      setOpenCommentId(undefined)
  })

  // Clear local jump highlight once the highlighted comment closes or another comment opens.
  createEffect(() => {
    const highlightId = highlightedCommentId()
    if (highlightId && openCommentId() !== highlightId)
      setHighlightedCommentId(undefined)
  })

  // Report unresolved quote anchors to DraftCommentsStore once async content is ready.
  createEffect(() => {
    if (!draftComments)
      return
    const el = props.container()
    if (!el || props.contentReady?.() === false) {
      draftComments.clearOverlayAnchors?.(overlayKey)
      return
    }
    const pins = resolvedPins()
    const states = new Map<string, boolean>()
    for (const pin of pins) {
      if (pin.hasQuoteAnchor)
        states.set(pin.comment.id, pin.resolved === null)
    }
    draftComments.reportOverlayAnchors?.(overlayKey, states)
  })

  // Open & scroll to a comment when jumping from the Review Drawer.
  createEffect(() => {
    const focusId = props.focusedCommentId?.()
    if (!focusId)
      return
    const match = resolvedPins().find(p => p.comment.id === focusId)
    if (!match)
      return
    if (match.resolved === null && props.contentReady?.() === false)
      return
    const targetNode = match.resolved?.element ?? match.resolved?.ranges[0]?.startContainer.parentElement
    targetNode?.scrollIntoView?.({ block: 'center', behavior: 'auto' })
    const escapedFocusId = typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
      ? CSS.escape(focusId)
      : focusId
    const pinButton = props.container()?.querySelector<HTMLElement>(
      `[data-testid="floating-comment-pin"][data-comment-id="${escapedFocusId}"]`,
    ) ?? undefined
    const postScrollRect = pinButton?.getBoundingClientRect()
      ?? match.resolved?.element?.getBoundingClientRect()
      ?? match.resolved?.ranges[0]?.getClientRects()[0]
      ?? match.viewportAnchorRect
      ?? props.container()?.getBoundingClientRect()
      ?? null
    setActiveAnchorEl(pinButton)
    setPopoverAnchorRect(postScrollRect)
    syncPopoverCoords(postScrollRect)
    setHighlightedCommentId(focusId)
    setOpenCommentId(focusId)
    props.onFocusedCommentHandled?.()
    if (typeof requestAnimationFrame === 'function' && targetNode) {
      const rafId = requestAnimationFrame(() => {
        if (openCommentId() !== focusId)
          return
        const settledRect = pinButton?.isConnected
          ? pinButton.getBoundingClientRect()
          : (match.resolved?.element?.getBoundingClientRect()
            ?? match.resolved?.ranges[0]?.getClientRects()[0]
            ?? props.container()?.getBoundingClientRect()
            ?? null)
        if (settledRect) {
          setPopoverAnchorRect(settledRect)
          syncPopoverCoords(settledRect)
        }
      })
      onCleanup(() => cancelAnimationFrame(rafId))
    }
  })

  // Position the popover when a new pending comment target arrives.
  createEffect(() => {
    const pending = props.pendingTarget?.()
    if (!pending)
      return
    setOpenCommentId(undefined)
    setPendingError(undefined)
    const el = props.container()
    const anchor = el ? anchorFromReviewCommentAnchor(pending.anchor) : null
    const resolved = el && anchor ? resolveTextQuote(el, anchor) : null
    const anchorRect = resolved?.rects[0] ?? el?.getBoundingClientRect() ?? null
    setActiveAnchorEl(undefined)
    setPopoverAnchorRect(anchorRect)
    syncPopoverCoords(anchorRect)
  })

  const openPin = createMemo(() => {
    const id = openCommentId()
    return id ? pinById().get(id) : undefined
  })

  const popoverVisible = () => Boolean(props.pendingTarget?.() || openPin())

  // Clear stale popover DOM ref whenever the portal unmounts.
  createEffect(() => {
    if (!popoverVisible()) {
      setPopoverEl(undefined)
      setActiveAnchorEl(undefined)
    }
  })

  // Enter the browser top layer when supported so `overflow: clip` on cards never clips the popover,
  // and re-clamp against the actual rendered popover dimensions once laid out or resized.
  createEffect(() => {
    const visible = popoverVisible()
    const el = popoverEl()
    if (!el)
      return
    if (supportsTopLayerPopover()) {
      if (visible) {
        try {
          if (!el.matches(':popover-open'))
            el.showPopover()
        }
        catch {
          // Fallback to fixed positioning if showPopover is unavailable in this environment.
        }
      }
      else {
        try {
          if (el.matches(':popover-open'))
            el.hidePopover()
        }
        catch {
          // Ignore already-closed popover.
        }
      }
    }
    if (!visible)
      return
    syncPopoverCoords()
    let rafId: number | undefined
    if (typeof requestAnimationFrame === 'function')
      rafId = requestAnimationFrame(() => syncPopoverCoords())
    let ro: ResizeObserver | undefined
    if (typeof ResizeObserver !== 'undefined') {
      ro = new ResizeObserver(() => syncPopoverCoords())
      ro.observe(el)
    }
    onCleanup(() => {
      if (rafId !== undefined)
        cancelAnimationFrame(rafId)
      ro?.disconnect()
    })
  })

  // Dismiss view-only popover on outside click or Escape.
  createEffect(() => {
    if (!openPin() || props.pendingTarget?.())
      return
    const handleMouseDown = (event: MouseEvent) => {
      const path = typeof event.composedPath === 'function' ? event.composedPath() : [event.target]
      const currentPopoverEl = popoverEl()
      if (currentPopoverEl && path.includes(currentPopoverEl))
        return
      for (const item of path) {
        if (item instanceof Element && item.getAttribute('data-testid') === 'floating-comment-pin')
          return
      }
      setOpenCommentId(undefined)
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented)
        return
      setOpenCommentId(undefined)
    }
    document.addEventListener('mousedown', handleMouseDown, true)
    document.addEventListener('keydown', handleKeyDown)
    onCleanup(() => {
      document.removeEventListener('mousedown', handleMouseDown, true)
      document.removeEventListener('keydown', handleKeyDown)
    })
  })

  const pendingQuotePreview = createMemo(() => {
    const pending = props.pendingTarget?.()
    if (!pending)
      return ''
    const target = pending.anchor.target
    if (target.case === 'fileQuote' || target.case === 'artifact' || target.case === 'chatMessage')
      return target.value.quoteExact || pending.quotedHunk
    return ''
  })

  const handlePendingSubmit = async (result: { body: string, newAttachments: readonly FileAttachment[] }): Promise<boolean> => {
    if (!props.onSavePending || pendingSaving())
      return false
    setPendingSaving(true)
    setPendingError(undefined)
    try {
      const ok = await props.onSavePending(result.body, result.newAttachments)
      if (ok)
        props.onCancelPending?.()
      return ok
    }
    catch (err) {
      setPendingError(err instanceof Error ? err.message : 'Failed to save comment.')
      return false
    }
    finally {
      setPendingSaving(false)
    }
  }

  return (
    <>
      <Show when={pinIds().length > 0}>
        <div
          class={styles.overlayLayer}
          data-inline-comment-overlay=""
          data-selection-skip=""
          data-no-tap-select=""
          data-testid="floating-comment-overlay-layer"
        >
          <For each={pinIds()}>
            {(commentId, index) => {
              const pin = () => pinById().get(commentId)
              return (
                <Show when={pin()}>
                  {currentPin => (
                    <>
                      <For each={currentPin().fallbackRects}>
                        {rect => (
                          <div
                            class={styles.highlightRect}
                            classList={{
                              [styles.highlightRectActive]: openCommentId() === commentId || highlightedCommentId() === commentId,
                            }}
                            data-testid="floating-comment-rect"
                            aria-hidden="true"
                            style={{
                              top: `${rect.top}px`,
                              left: `${rect.left}px`,
                              width: `${rect.width}px`,
                              height: `${rect.height}px`,
                            }}
                          />
                        )}
                      </For>
                      <Tooltip text={`View Comment ${index() + 1}`}>
                        <button
                          type="button"
                          class={styles.pinButton}
                          data-inline-comment-overlay=""
                          data-selection-skip=""
                          data-no-tap-select=""
                          data-testid="floating-comment-pin"
                          data-comment-id={commentId}
                          aria-label={`Comment ${index() + 1}`}
                          aria-expanded={openCommentId() === commentId}
                          style={{
                            top: `${currentPin().pinTop}px`,
                            right: `${currentPin().pinRight}px`,
                          }}
                          onClick={(event) => {
                            event.stopPropagation()
                            if (openCommentId() === commentId) {
                              setOpenCommentId(undefined)
                              return
                            }
                            const pinButton = event.currentTarget
                            const rect = pinButton.getBoundingClientRect()
                            setActiveAnchorEl(pinButton)
                            setPopoverAnchorRect(rect)
                            syncPopoverCoords(rect)
                            setOpenCommentId(commentId)
                          }}
                        >
                          {index() + 1}
                        </button>
                      </Tooltip>
                    </>
                  )}
                </Show>
              )
            }}
          </For>
        </div>
      </Show>

      <Show when={popoverVisible()}>
        <Portal>
          <div
            ref={setPopoverEl}
            class={styles.popoverSurface}
            popover={supportsTopLayerPopover() ? 'manual' : undefined}
            data-inline-comment-overlay=""
            data-selection-skip=""
            data-no-tap-select=""
            data-testid="floating-comment-popover"
            role="dialog"
            aria-label={props.pendingTarget?.() ? 'New Draft Comment' : 'Draft Comment'}
            style={{
              top: `${popoverCoords().top}px`,
              left: `${popoverCoords().left}px`,
            }}
          >
            <Show
              when={props.pendingTarget?.()}
              fallback={(
                <Show when={openPin()}>
                  {pin => (
                    <InlineCommentCard
                      workerId={props.workerId()}
                      comment={pin().comment}
                      highlighted={highlightedCommentId() === pin().comment.id}
                      disabled={props.disabled}
                      onClose={() => setOpenCommentId(undefined)}
                    />
                  )}
                </Show>
              )}
            >
              {pending => (
                <>
                  <div class={styles.popoverHeader}>
                    <span class={styles.popoverTitle}>{formatTargetRangeLabel(pending())}</span>
                    <IconButton
                      icon={X}
                      size="sm"
                      title="Close Comment"
                      aria-label="Close Comment"
                      data-testid="floating-comment-close"
                      onClick={() => props.onCancelPending?.()}
                    />
                  </div>
                  <Show when={pendingQuotePreview()}>
                    {quote => <blockquote class={styles.popoverQuote}>{quote()}</blockquote>}
                  </Show>
                  <Show when={pendingError()}>
                    {msg => <p class={styles.popoverError} role="alert">{msg()}</p>}
                  </Show>
                  <DraftCommentEditor
                    mode="create"
                    submitting={pendingSaving()}
                    completionTarget={() => {
                      const t = pending().anchor.target
                      const workingDir = t.case === 'fileDiff' || t.case === 'fileLines' || t.case === 'fileQuote'
                        ? (t.value.workingDir || undefined)
                        : undefined
                      const agentId = t.case === 'chatMessage' ? (t.value.agentId || undefined) : undefined
                      return {
                        workerId: props.workerId() || undefined,
                        workingDir,
                        agentId,
                      }
                    }}
                    onCancel={() => props.onCancelPending?.()}
                    onSubmit={result => handlePendingSubmit(result)}
                  />
                </>
              )}
            </Show>
          </div>
        </Portal>
      </Show>
    </>
  )
}
