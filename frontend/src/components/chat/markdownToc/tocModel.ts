import {
  clearMarkdownDocumentAttribute,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
  scrollElementIntoViewWithClearance,
} from '~/lib/linkFragments'

export interface MarkdownTocHeading {
  id: string
  anchor: string
  level: number
  depth: number
  text: string
  element: HTMLElement
}

export type MarkdownTocPlacement = 'pinned' | 'clamped'
export type MarkdownTocSurface = 'viewer' | 'chat'

export const TOC_MIN_HEADINGS = 2
export const TOC_PANEL_WIDTH_PX = 224
export const TOC_AUTO_EXPAND_MIN_WIDTH_PX = 720
export const TOC_NARROW_AUTO_MINIMIZE_WIDTH_PX = 560
export const TOC_PANEL_MAX_HEIGHT_PX = 360
export const TOC_CHROME_HEIGHT_PX = 50
export const TOC_ROW_HEIGHT_PX = 26
export const TOC_COARSE_ROW_HEIGHT_PX = 36
export const TOC_ROW_GAP_PX = 2
export const TOC_INDENT_STEP_PX = 12
export const TOC_MAX_DEPTH = 4
export const TOC_ACTIVE_SCROLL_OFFSET_PX = 24

const HEADING_SELECTOR = [
  `h1[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
  `h2[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
  `h3[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
  `h4[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
  `h5[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
  `h6[${MARKDOWN_ANCHOR_ATTRIBUTE}]`,
].join(', ')

const COLLAPSED_WHITESPACE_RE = /\s+/g

/**
 * Normalize heading levels (`1..6`) into zero-based visual indentation depths
 * capped at {@link TOC_MAX_DEPTH}, so documents starting at `h3` still render
 * their top-level headings flush left.
 */
export function normalizeHeadingDepths(levels: readonly number[]): number[] {
  if (levels.length === 0)
    return []
  let minLevel = levels[0]!
  for (let i = 1; i < levels.length; i++) {
    const level = levels[i]!
    if (level < minLevel)
      minLevel = level
  }
  return levels.map(level => Math.min(TOC_MAX_DEPTH, Math.max(0, level - minLevel)))
}

/**
 * Estimate the rendered height of the expanded table of contents panel from
 * CSS-coupled layout constants so minimized panels can still evaluate the
 * document-height suppression threshold deterministically.
 */
export function estimateTocPanelHeightPx(
  headingCount: number,
  options: { maxPanelHeightPx: number, coarsePointer: boolean },
): number {
  if (headingCount <= 0 || options.maxPanelHeightPx <= 0)
    return 0
  const rowHeight = options.coarsePointer
    ? TOC_COARSE_ROW_HEIGHT_PX
    : TOC_ROW_HEIGHT_PX
  const contentHeight = TOC_CHROME_HEIGHT_PX
    + headingCount * rowHeight
    + Math.max(0, headingCount - 1) * TOC_ROW_GAP_PX
  return Math.min(options.maxPanelHeightPx, contentHeight)
}

/**
 * Return `true` only when the document has at least {@link TOC_MIN_HEADINGS}
 * headings and its natural content height strictly exceeds the ToC panel height.
 */
export function shouldShowMarkdownToc(input: {
  headingCount: number
  contentHeightPx: number
  tocPanelHeightPx: number
}): boolean {
  return (
    input.headingCount >= TOC_MIN_HEADINGS
    && input.tocPanelHeightPx > 0
    && input.contentHeightPx > input.tocPanelHeightPx
  )
}

/**
 * Compute the vertical `translate3d` offset (px) for a clamped ToC inside an
 * embedded document host so it clears top-right header controls at rest, tracks
 * the scroll viewport while scrolling through the host, and stops above the
 * host's bottom edge.
 */
export function computeClampedTocOffsetPx(input: {
  scrollTopEdgePx: number
  hostTopPx: number
  hostHeightPx: number
  tocHeightPx: number
  initialTopPx: number
  stickyTopPx: number
  bottomPaddingPx: number
}): number {
  const desired = input.scrollTopEdgePx + input.stickyTopPx - input.hostTopPx
  const minOffset = input.initialTopPx
  const maxOffset = Math.max(
    minOffset,
    input.hostHeightPx - input.tocHeightPx - input.bottomPaddingPx,
  )
  return Math.min(maxOffset, Math.max(minOffset, desired))
}

/**
 * Pick the active heading index for scroll-spy from each heading's `top`
 * relative to the scroll container's top edge. `null` slots mark headings that
 * are hidden (for example inside a closed `<details>`) and are skipped while
 * preserving original indices.
 */
export function findActiveHeadingIndex(
  topsRelativeToScrollTop: readonly (number | null)[],
  thresholdPx: number,
  atBottom: boolean,
): number {
  let firstVisible = -1
  let lastVisible = -1
  let lastAtOrAbove = -1
  for (let i = 0; i < topsRelativeToScrollTop.length; i++) {
    const top = topsRelativeToScrollTop[i]
    if (top === null || top === undefined || !Number.isFinite(top))
      continue
    if (firstVisible === -1)
      firstVisible = i
    lastVisible = i
    if (top <= thresholdPx)
      lastAtOrAbove = i
  }
  if (firstVisible === -1)
    return -1
  if (atBottom)
    return lastVisible
  return lastAtOrAbove !== -1
    ? lastAtOrAbove
    : firstVisible
}

function isNestedDocumentRoot(container: HTMLElement, docRoot: Element): boolean {
  if (docRoot.getAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE) === 'unwrapped')
    return true
  const parentDoc = docRoot.parentElement?.closest(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`) ?? null
  return parentDoc !== null && container.contains(parentDoc)
}

function isOwnedByContainer(container: HTMLElement, candidate: Element, containerIsDoc: boolean): boolean {
  const ownerDoc = candidate.closest(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)
  if (containerIsDoc)
    return ownerDoc === container
  if (ownerDoc === null || !container.contains(ownerDoc))
    return true
  return !isNestedDocumentRoot(container, ownerDoc)
}

function topLevelMarkdownDocuments(container: HTMLElement): Element[] {
  if (container.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE))
    return [container]
  const roots: Element[] = []
  for (const doc of container.querySelectorAll(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`)) {
    if (!isNestedDocumentRoot(container, doc))
      roots.push(doc)
  }
  return roots
}

/**
 * Extract readable heading text while skipping decorative `aria-hidden="true"`
 * elements and `.blocked-remote-image-chip` placeholders, preserving `<img alt>`.
 */
export function extractHeadingLabel(el: HTMLElement): string {
  const parts: string[] = []
  let skipped = false
  const walk = (node: Node): void => {
    if (node.nodeType === 3 || node.nodeType === 4) {
      if (node.nodeValue)
        parts.push(node.nodeValue)
      return
    }
    if (node.nodeType !== 1)
      return
    const element = node as Element
    if (
      element.getAttribute('aria-hidden') === 'true'
      || element.classList.contains('blocked-remote-image-chip')
    ) {
      skipped = true
      return
    }
    if (element.tagName === 'IMG') {
      const alt = (element as HTMLImageElement).alt
      if (alt)
        parts.push(alt)
      return
    }
    for (let child = element.firstChild; child !== null; child = child.nextSibling)
      walk(child)
  }
  for (let child = el.firstChild; child !== null; child = child.nextSibling)
    walk(child)
  const collapsed = parts.join('').replace(COLLAPSED_WHITESPACE_RE, ' ').trim()
  if (collapsed.length > 0 || skipped)
    return collapsed
  return (el.textContent ?? '').replace(COLLAPSED_WHITESPACE_RE, ' ').trim()
}

/**
 * Return `false` when `el` is hidden inside a closed ancestor `<details>`
 * (outside that `<details>` element's direct `<summary>`) or has no rendered
 * layout box.
 */
export function isHeadingVisibleForScrollSpy(el: HTMLElement): boolean {
  let prev: Element = el
  let current: Element | null = el.parentElement
  while (current !== null) {
    if (
      current.tagName === 'DETAILS'
      && !(prev.tagName === 'SUMMARY' && prev.parentElement === current)
    ) {
      if (!(current as HTMLDetailsElement).open)
        return false
    }
    prev = current
    current = current.parentElement
  }
  if (typeof el.getClientRects === 'function' && el.getClientRects().length === 0)
    return false
  const rect = el.getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0)
    return false
  return true
}

/**
 * Collect anchored headings (`h1[data-md-anchor]`–`h6[data-md-anchor]`) owned
 * by `container`, excluding headings inside nested `[data-markdown-document]`
 * subtrees (such as carousel slides and unwrapped 1-slide carousels).
 */
export function collectMarkdownHeadings(container: HTMLElement): MarkdownTocHeading[] {
  const containerIsDoc = container.hasAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE)
  const nodes = container.querySelectorAll<HTMLElement>(HEADING_SELECTOR)
  const raw: Array<{ anchor: string, level: number, text: string, element: HTMLElement }> = []
  for (const el of nodes) {
    if (!isOwnedByContainer(container, el, containerIsDoc))
      continue
    const anchor = el.getAttribute(MARKDOWN_ANCHOR_ATTRIBUTE)?.trim() ?? ''
    if (anchor === '')
      continue
    const text = extractHeadingLabel(el)
    if (text === '')
      continue
    const level = Number(el.tagName.slice(1))
    if (!Number.isInteger(level) || level < 1 || level > 6)
      continue
    raw.push({ anchor, level, text, element: el })
  }
  if (raw.length === 0)
    return []
  const depths = normalizeHeadingDepths(raw.map(item => item.level))
  const usedIds = new Set<string>()
  return raw.map((item, index) => {
    let id = item.anchor
    if (usedIds.has(id)) {
      let suffix = 2
      while (usedIds.has(`${item.anchor}#${suffix}`))
        suffix++
      id = `${item.anchor}#${suffix}`
    }
    usedIds.add(id)
    return {
      id,
      anchor: item.anchor,
      level: item.level,
      depth: depths[index]!,
      text: item.text,
      element: item.element,
    }
  })
}

/**
 * Find the nearest vertically scrollable ancestor of `el`, skipping
 * `overflow-y: clip` boxes and falling back to `document.scrollingElement`
 * only when no scrollable ancestor exists.
 */
export function findScrollContainerForToc(el: HTMLElement): HTMLElement | null {
  let current: HTMLElement | null = el.parentElement
  while (current !== null) {
    const overflowY = getComputedStyle(current).overflowY
    if (overflowY === 'auto' || overflowY === 'scroll' || overflowY === 'overlay')
      return current
    current = current.parentElement
  }
  const scrolling = el.ownerDocument?.scrollingElement
  return scrolling instanceof HTMLElement
    ? scrolling
    : null
}

/**
 * Jump to a heading from the table of contents: clear prior anchor/line-selection
 * highlights across top-level owned documents, highlight the target heading,
 * invoke `onAnchorJump` before scrolling (so split-pane scroll sync pauses
 * before scroll events fire), and scroll the heading into view with clearance.
 */
export function jumpToMarkdownHeading(
  heading: MarkdownTocHeading,
  options?: {
    container?: HTMLElement | null | undefined
    clearancePx?: number | undefined
    onAnchorJump?: ((anchor: string) => void) | undefined
  },
): void {
  if (!heading.element.isConnected)
    return
  const container = options?.container ?? null
  const docs = container
    ? topLevelMarkdownDocuments(container)
    : []
  if (docs.length > 0) {
    for (const doc of docs) {
      clearMarkdownDocumentAttribute(doc, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
      clearMarkdownDocumentAttribute(doc, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
    }
  }
  else {
    const fallbackRoot = heading.element.closest(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`) ?? container
    clearMarkdownDocumentAttribute(fallbackRoot, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    clearMarkdownDocumentAttribute(fallbackRoot, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
  }
  heading.element.setAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE, '')
  options?.onAnchorJump?.(heading.anchor)
  scrollElementIntoViewWithClearance(heading.element, options?.clearancePx ?? 0)
}
