/**
 * Open Shadow DOM traversal, composed selection range resolution, and Pierre
 * `[data-line]` text serialization.
 *
 * `@pierre/diffs` renders code and diff views inside open `<diffs-container>`
 * shadow roots. Native `Selection` ranges either stop at the shadow boundary or
 * retarget to the host element, so selection reading, quoting, clipboard save,
 * and rect hit-testing resolve composed ranges here.
 */

/**
 * Elements inside a selection fragment that carry chrome or hidden content
 * rather than copyable text. Inline Mermaid diagrams opt in to text selection
 * via `data-selectable-svg` on their `<svg>` root while icon SVGs stay skipped.
 */
export const SKIPPED_SELECTION_SELECTOR = 'style, script, svg:not([data-selectable-svg]), [data-gutter], [data-separator], [data-no-newline], [aria-hidden="true"], [data-selection-skip], [inert]'

const BLOCK_TEXT_TAGS = new Set([
  'ADDRESS',
  'ARTICLE',
  'ASIDE',
  'BLOCKQUOTE',
  'DD',
  'DIV',
  'DL',
  'DT',
  'FIGCAPTION',
  'FIGURE',
  'FOOTER',
  'H1',
  'H2',
  'H3',
  'H4',
  'H5',
  'H6',
  'HEADER',
  'LI',
  'MAIN',
  'NAV',
  'OL',
  'P',
  'PRE',
  'SECTION',
  'TR',
  'UL',
])

interface SelectionWithComposedRanges {
  getComposedRanges: (options?: { shadowRoots?: ShadowRoot[] }) => StaticRange[]
}

function hasGetComposedRanges(selection: Selection): boolean {
  const candidate = selection as { getComposedRanges?: unknown }
  return typeof candidate.getComposedRanges === 'function'
}

/**
 * Invoke `Selection.getComposedRanges` safely across both the standardized
 * `{ shadowRoots }` dictionary and Safari 17 / early Safari 18's draft variadic
 * `(...shadowRoots)` signature. Returns `null` when unsupported or rejected.
 */
export function getSelectionComposedRanges(
  selection: Selection,
  shadowRoots: ShadowRoot[],
): StaticRange[] | null {
  if (!hasGetComposedRanges(selection))
    return null
  const fn = (selection as unknown as SelectionWithComposedRanges).getComposedRanges
  try {
    return fn.call(selection, { shadowRoots })
  }
  catch (err) {
    if (!(err instanceof TypeError))
      return null
    try {
      const variadic = fn as unknown as (...roots: ShadowRoot[]) => StaticRange[]
      return variadic.call(selection, ...shadowRoots)
    }
    catch {
      return null
    }
  }
}

/** Reports whether `node` is a `ShadowRoot` in runtimes that define `ShadowRoot`. */
export function isShadowRoot(node: Node | null | undefined): node is ShadowRoot {
  return Boolean(node && typeof ShadowRoot !== 'undefined' && node instanceof ShadowRoot)
}

function isParentNode(node: Node): node is ParentNode {
  return node instanceof Element || node instanceof Document || node instanceof DocumentFragment
}

/**
 * Reports whether `node` sits inside `container`, crossing open Shadow DOM
 * boundaries from each `ShadowRoot` to its host element.
 */
export function composedContains(container: Node, node: Node | null): boolean {
  let current: Node | null = node
  while (current) {
    if (current === container)
      return true
    if (current.parentNode)
      current = current.parentNode
    else if (isShadowRoot(current))
      current = current.host
    else
      return false
  }
  return false
}

const SKIP_SHADOW_WALK_TAGS = new Set(['SVG', 'STYLE', 'SCRIPT'])

function collectShadowRootsInto(root: ParentNode, out: ShadowRoot[]): void {
  if (root instanceof Element) {
    if (root.getAttribute('aria-hidden') === 'true')
      return
    if (root.shadowRoot) {
      out.push(root.shadowRoot)
      collectShadowRootsInto(root.shadowRoot, out)
    }
  }
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT, {
    acceptNode(node) {
      const el = node as Element
      // Syntax-highlighted `<pre>` trees, SVGs, and `aria-hidden="true"`
      // subtrees (including off-flow pre-paint `<diffs-container>` hosts) hold
      // no selectable nested shadow roots; skipping them avoids splicing hidden
      // hosts into selections and cuts hot-path walks.
      if (
        SKIP_SHADOW_WALK_TAGS.has(el.tagName)
        || el.getAttribute('aria-hidden') === 'true'
        || (el.tagName === 'PRE' && (
          el.hasAttribute('data-file')
          || el.hasAttribute('data-diff')
          || el.classList.contains('highlights')
        ))
      ) {
        return NodeFilter.FILTER_REJECT
      }
      return NodeFilter.FILTER_ACCEPT
    },
  })
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const shadowRoot = (node as Element).shadowRoot
    if (shadowRoot) {
      out.push(shadowRoot)
      collectShadowRootsInto(shadowRoot, out)
    }
  }
}

/** Collect every open `ShadowRoot` under `container` in document order. */
export function collectShadowRoots(container: ParentNode): ShadowRoot[] {
  const roots: ShadowRoot[] = []
  collectShadowRootsInto(container, roots)
  return roots
}

function createPointRange(node: Node, offset: number): Range | null {
  try {
    const range = document.createRange()
    range.setStart(node, offset)
    range.collapse(true)
    return range
  }
  catch {
    return null
  }
}

function createPointRangeBefore(node: Node): Range | null {
  try {
    const range = document.createRange()
    range.setStartBefore(node)
    range.collapse(true)
    return range
  }
  catch {
    return null
  }
}

function createPointRangeAfter(node: Node): Range | null {
  try {
    const range = document.createRange()
    range.setStartAfter(node)
    range.collapse(true)
    return range
  }
  catch {
    return null
  }
}

function createLiveRange(
  startContainer: Node,
  startOffset: number,
  endContainer: Node,
  endOffset: number,
): Range | null {
  try {
    const range = document.createRange()
    range.setStart(startContainer, startOffset)
    range.setEnd(endContainer, endOffset)
    return range.collapsed ? null : range
  }
  catch {
    return null
  }
}

/** Walk `ShadowRoot.host` upward to the host element in the outer document tree. */
function topLightHost(shadowRoot: ShadowRoot): Element {
  let host = shadowRoot.host
  while (isShadowRoot(host.getRootNode()))
    host = (host.getRootNode() as ShadowRoot).host
  return host
}

/**
 * Clamp a cross-root selection endpoint inside a `ShadowRoot` across its
 * `[data-content]` columns in DOM order (matching the browser's visual
 * highlight and native Cmd+C across split diffs). Non-content shadow chrome
 * (`<style>`, `<svg>`, `[data-gutter]`) never enters the resulting ranges.
 */
function clampShadowBoundaryRanges(
  shadowRoot: ShadowRoot,
  container: Node,
  offset: number,
  direction: 'exit' | 'enter',
): Range[] {
  const columns = [
    ...shadowRoot.querySelectorAll('[data-content]'),
  ]
  const targets: Node[] = columns.length > 0
    ? columns
    : [shadowRoot]

  const point = createPointRange(container, offset)
  if (!point)
    return []

  const results: Range[] = []
  for (const content of targets) {
    const colStart = createPointRange(content, 0)
    const colEnd = createPointRange(content, content.childNodes.length)
    if (!colStart || !colEnd)
      continue

    if (direction === 'exit') {
      // Skip columns that end at or before the start boundary.
      if (colEnd.compareBoundaryPoints(Range.START_TO_START, point) <= 0)
        continue
      const range = document.createRange()
      if (point.compareBoundaryPoints(Range.START_TO_START, colStart) <= 0)
        range.setStart(content, 0)
      else
        range.setStart(container, offset)
      range.setEnd(content, content.childNodes.length)
      if (!range.collapsed)
        results.push(range)
    }
    else {
      // Skip columns that start at or after the end boundary.
      if (colStart.compareBoundaryPoints(Range.START_TO_START, point) >= 0)
        continue
      const range = document.createRange()
      range.setStart(content, 0)
      if (point.compareBoundaryPoints(Range.START_TO_START, colEnd) >= 0)
        range.setEnd(content, content.childNodes.length)
      else
        range.setEnd(container, offset)
      if (!range.collapsed)
        results.push(range)
    }
  }
  return results
}

function collectShadowContentRanges(shadowRoot: ShadowRoot): Range[] {
  const out: Range[] = []
  const columns = shadowRoot.querySelectorAll('[data-content]')
  if (columns.length === 0) {
    if (shadowRoot.childNodes.length > 0) {
      const range = document.createRange()
      range.selectNodeContents(shadowRoot)
      if (!range.collapsed)
        out.push(range)
    }
    return out
  }
  for (const content of columns) {
    if (content.childNodes.length === 0)
      continue
    const range = document.createRange()
    range.selectNodeContents(content)
    if (!range.collapsed)
      out.push(range)
  }
  return out
}

/**
 * Split a light-DOM `Range` around every open shadow host it encloses in
 * document order, splicing live `[data-content]` ranges for each enclosed host.
 */
function expandLightRangeWithEnclosedShadowHosts(
  range: Range,
  shadowRoots: readonly ShadowRoot[],
): { ranges: Range[], touchesShadow: boolean } {
  if (shadowRoots.length === 0
    || typeof range.intersectsNode !== 'function'
    || !range.startContainer
    || !range.endContainer
    || !range.commonAncestorContainer
    || !isParentNode(range.commonAncestorContainer)) {
    return {
      ranges: [range],
      touchesShadow: false,
    }
  }

  const hosts: Element[] = []
  for (const sr of shadowRoots) {
    const el = sr.host
    if (isShadowRoot(el.getRootNode()))
      continue
    if (!range.intersectsNode(el))
      continue
    if (el.contains(range.startContainer) || el.contains(range.endContainer))
      continue
    if (hosts.some(parent => parent.contains(el)))
      continue
    hosts.push(el)
  }

  if (hosts.length === 0) {
    return {
      ranges: [range],
      touchesShadow: false,
    }
  }

  const out: Range[] = []
  let cursorContainer: Node = range.startContainer
  let cursorOffset: number = range.startOffset

  for (const host of hosts) {
    const before = createPointRangeBefore(host)
    const cursor = createPointRange(cursorContainer, cursorOffset)
    if (cursor && before && cursor.compareBoundaryPoints(Range.START_TO_START, before) < 0) {
      const seg = createLiveRange(cursorContainer, cursorOffset, before.startContainer, before.startOffset)
      if (seg)
        out.push(seg)
    }

    if (host.shadowRoot)
      out.push(...collectShadowContentRanges(host.shadowRoot))

    const after = createPointRangeAfter(host)
    if (after) {
      cursorContainer = after.startContainer
      cursorOffset = after.startOffset
    }
  }

  const tailCursor = createPointRange(cursorContainer, cursorOffset)
  const endPoint = createPointRange(range.endContainer, range.endOffset)
  if (tailCursor && endPoint && tailCursor.compareBoundaryPoints(Range.START_TO_START, endPoint) < 0) {
    const seg = createLiveRange(cursorContainer, cursorOffset, range.endContainer, range.endOffset)
    if (seg)
      out.push(seg)
  }

  return { ranges: out, touchesShadow: true }
}

function appendLightSegmentBetween(
  startContainer: Node,
  startOffset: number,
  endContainer: Node,
  endOffset: number,
  shadowRoots: readonly ShadowRoot[],
  out: Range[],
): void {
  const startPoint = createPointRange(startContainer, startOffset)
  const endPoint = createPointRange(endContainer, endOffset)
  if (!startPoint || !endPoint || startPoint.compareBoundaryPoints(Range.START_TO_START, endPoint) >= 0)
    return
  const seg = createLiveRange(startContainer, startOffset, endContainer, endOffset)
  if (!seg)
    return
  out.push(...expandLightRangeWithEnclosedShadowHosts(seg, shadowRoots).ranges)
}

export interface ResolvedSelection {
  ranges: Range[]
  touchesShadow: boolean
}

export function resolveSelectionInContainer(
  selection: Selection,
  container: Node,
): ResolvedSelection {
  const canCompose = hasGetComposedRanges(selection)
  if (!canCompose) {
    if (selection.type === 'None' || selection.isCollapsed || selection.rangeCount === 0)
      return { ranges: [], touchesShadow: false }
  }
  else if (selection.type === 'None') {
    // Per WHATWG Selection, `getComposedRanges({ shadowRoots: [] })` returns
    // `[]` iff no selection exists anywhere, whereas an active Shadow DOM
    // selection still yields a retargeted StaticRange. This keeps empty
    // `selectionchange` events O(1) without breaking WebKit engines that report
    // `type === 'None'` for shadow-only selections.
    const probe = getSelectionComposedRanges(selection, [])
    if (!probe || probe.length === 0)
      return { ranges: [], touchesShadow: false }
  }

  const shadowRoots = isParentNode(container)
    ? collectShadowRoots(container)
    : []
  const containerRoot = container.getRootNode()
  if (isShadowRoot(containerRoot) && !shadowRoots.includes(containerRoot))
    shadowRoots.unshift(containerRoot)

  if (canCompose) {
    const staticRanges = getSelectionComposedRanges(selection, shadowRoots)
    if (staticRanges && staticRanges.length > 0) {
      const ranges: Range[] = []
      let touchesShadow = false

      for (const sr of staticRanges) {
        if (!sr || sr.collapsed || !sr.startContainer || !sr.endContainer)
          continue
        if (!composedContains(container, sr.startContainer) || !composedContains(container, sr.endContainer))
          return { ranges: [], touchesShadow: false }

        const startRoot = sr.startContainer.getRootNode()
        const endRoot = sr.endContainer.getRootNode()

        if (startRoot === endRoot) {
          const live = createLiveRange(sr.startContainer, sr.startOffset, sr.endContainer, sr.endOffset)
          if (!live)
            continue
          if (isShadowRoot(startRoot)) {
            touchesShadow = true
            ranges.push(live)
          }
          else {
            const expanded = expandLightRangeWithEnclosedShadowHosts(live, shadowRoots)
            if (expanded.touchesShadow)
              touchesShadow = true
            ranges.push(...expanded.ranges)
          }
          continue
        }

        // Cross-root StaticRange: split into per-root live Range segments in document order.
        touchesShadow = true
        if (!isShadowRoot(startRoot) && isShadowRoot(endRoot)) {
          const endHost = topLightHost(endRoot)
          const beforeEnd = createPointRangeBefore(endHost)
          if (beforeEnd)
            appendLightSegmentBetween(sr.startContainer, sr.startOffset, beforeEnd.startContainer, beforeEnd.startOffset, shadowRoots, ranges)
          ranges.push(...clampShadowBoundaryRanges(endRoot, sr.endContainer, sr.endOffset, 'enter'))
        }
        else if (isShadowRoot(startRoot) && !isShadowRoot(endRoot)) {
          const startHost = topLightHost(startRoot)
          ranges.push(...clampShadowBoundaryRanges(startRoot, sr.startContainer, sr.startOffset, 'exit'))
          const afterStart = createPointRangeAfter(startHost)
          if (afterStart)
            appendLightSegmentBetween(afterStart.startContainer, afterStart.startOffset, sr.endContainer, sr.endOffset, shadowRoots, ranges)
        }
        else if (isShadowRoot(startRoot) && isShadowRoot(endRoot)) {
          const startHost = topLightHost(startRoot)
          const endHost = topLightHost(endRoot)
          ranges.push(...clampShadowBoundaryRanges(startRoot, sr.startContainer, sr.startOffset, 'exit'))
          if (startHost !== endHost) {
            const afterStart = createPointRangeAfter(startHost)
            const beforeEnd = createPointRangeBefore(endHost)
            if (afterStart && beforeEnd)
              appendLightSegmentBetween(afterStart.startContainer, afterStart.startOffset, beforeEnd.startContainer, beforeEnd.startOffset, shadowRoots, ranges)
          }
          ranges.push(...clampShadowBoundaryRanges(endRoot, sr.endContainer, sr.endOffset, 'enter'))
        }
      }

      return { ranges, touchesShadow }
    }
  }

  // Fallback when `getComposedRanges` is absent, unsupported, or returns empty.
  if (selection.isCollapsed || selection.rangeCount === 0)
    return { ranges: [], touchesShadow: false }
  if (selection.anchorNode && !composedContains(container, selection.anchorNode))
    return { ranges: [], touchesShadow: false }
  if (selection.focusNode && !composedContains(container, selection.focusNode))
    return { ranges: [], touchesShadow: false }

  const ranges: Range[] = []
  let touchesShadow = false
  for (let i = 0; i < selection.rangeCount; i++) {
    const range = selection.getRangeAt(i)
    if (!range || range.collapsed)
      continue
    const startNode = range.startContainer ?? selection.anchorNode
    const endNode = range.endContainer ?? selection.focusNode
    if (!startNode || !endNode) {
      if (container === document)
        ranges.push(range)
      continue
    }
    if (!composedContains(container, startNode) || !composedContains(container, endNode))
      return { ranges: [], touchesShadow: false }
    if (isShadowRoot(startNode.getRootNode()) || isShadowRoot(endNode.getRootNode())) {
      touchesShadow = true
      ranges.push(range)
    }
    else {
      const expanded = expandLightRangeWithEnclosedShadowHosts(range, shadowRoots)
      if (expanded.touchesShadow)
        touchesShadow = true
      ranges.push(...expanded.ranges)
    }
  }
  return { ranges, touchesShadow }
}

/**
 * Return every live `Range` segment of `selection` contained inside `container`,
 * including open Shadow DOM ranges and shadow segments spliced from cross-root
 * or enclosing selections.
 */
export function selectionRangesInContainer(selection: Selection, container: Node): Range[] {
  return resolveSelectionInContainer(selection, container).ranges
}

function appendSerializedText(node: Node, state: { out: string, prevEndedLine: boolean }): void {
  if (node.nodeType === Node.TEXT_NODE) {
    const text = node.textContent ?? ''
    if (text.length === 0)
      return
    if (state.prevEndedLine) {
      // Skip insignificant HTML indentation between block siblings.
      if (text.trim() === '')
        return
      state.out += '\n'
      state.prevEndedLine = false
    }
    state.out += text
    return
  }

  if (node instanceof Element) {
    if (node.matches(SKIPPED_SELECTION_SELECTOR))
      return
    if (node.tagName === 'BR') {
      state.out += '\n'
      state.prevEndedLine = false
      return
    }
    if (node.hasAttribute('data-line') || node.hasAttribute('data-plain-line')) {
      if (state.prevEndedLine) {
        state.out += '\n'
        state.prevEndedLine = false
      }
      const inner = { out: '', prevEndedLine: false }
      for (const child of node.childNodes)
        appendSerializedText(child, inner)
      // Pierre and plain fallbacks insert a single "\n" text node inside empty line divs.
      const lineText = inner.out.endsWith('\n')
        ? inner.out.slice(0, -1)
        : inner.out
      state.out += lineText
      state.prevEndedLine = true
      return
    }
    const beforeLen = state.out.length
    for (const child of node.childNodes)
      appendSerializedText(child, state)
    if (BLOCK_TEXT_TAGS.has(node.tagName) && state.out.length > beforeLen)
      state.prevEndedLine = true
    return
  }

  if (node instanceof DocumentFragment) {
    for (const child of node.childNodes)
      appendSerializedText(child, state)
  }
}

/**
 * Serialize a Pierre DOM node (such as `<pre data-diff>`, `<pre data-file>`,
 * `<code data-code>`, `<div data-content>`, or `<div data-line>`) to plain
 * multi-line text while skipping shadow chrome and preserving single newlines
 * between `[data-line]` elements without doubling empty lines.
 */
export function serializePierreNodeText(node: Node): string {
  const state = { out: '', prevEndedLine: false }
  appendSerializedText(node, state)
  return state.out
}

function serializeRangeText(range: Range, selection: Selection): string {
  if (typeof range.cloneContents === 'function')
    return serializePierreNodeText(range.cloneContents())
  if (Object.hasOwn(range, 'toString') || range instanceof Range)
    return range.toString()
  return selection.toString()
}

function hasSkippedAncestor(node: Node): boolean {
  let el: Element | null = node instanceof Element
    ? node
    : node.parentElement
  while (el) {
    if (el.matches(SKIPPED_SELECTION_SELECTOR))
      return true
    el = el.parentElement
  }
  return false
}

/**
 * Read-only check for non-whitespace selectable text inside `range`, skipping
 * shadow chrome without cloning DOM fragments via `cloneContents()`.
 */
function rangeHasNonWhitespaceText(range: Range, selection: Selection): boolean {
  if (range.collapsed)
    return false
  if (range.startContainer === range.endContainer && range.startContainer?.nodeType === Node.TEXT_NODE) {
    if (hasSkippedAncestor(range.startContainer))
      return false
    return /\S/.test((range.startContainer as Text).data.slice(range.startOffset, range.endOffset))
  }
  if (typeof range.intersectsNode !== 'function' || !range.commonAncestorContainer)
    return serializeRangeText(range, selection).trim().length > 0
  if (hasSkippedAncestor(range.commonAncestorContainer))
    return false

  const walker = document.createTreeWalker(
    range.commonAncestorContainer,
    NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT,
    {
      acceptNode(node) {
        if (node.nodeType === Node.TEXT_NODE)
          return NodeFilter.FILTER_ACCEPT
        return (node as Element).matches(SKIPPED_SELECTION_SELECTOR)
          ? NodeFilter.FILTER_REJECT
          : NodeFilter.FILTER_SKIP
      },
    },
  )
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const textNode = node as Text
    if (!range.intersectsNode(textNode))
      continue
    const start = textNode === range.startContainer
      ? range.startOffset
      : 0
    const end = textNode === range.endContainer
      ? range.endOffset
      : textNode.data.length
    if (end > start && /\S/.test(textNode.data.slice(start, end)))
      return true
  }
  return false
}

/** Whether a pre-resolved selection contains any non-whitespace selectable text. */
export function resolvedSelectionHasText(selection: Selection, resolved: ResolvedSelection): boolean {
  return resolved.ranges.some(range => rangeHasNonWhitespaceText(range, selection))
}

/** Serialize text from an already-resolved selection inside a container. */
export function textFromResolvedSelection(selection: Selection, resolved: ResolvedSelection): string {
  const { ranges, touchesShadow } = resolved
  if (ranges.length === 0)
    return ''
  if (!touchesShadow && ranges.length === 1) {
    const native = selection.toString()
    if (native.trim().length > 0)
      return native
  }
  if (ranges.length === 1)
    return serializeRangeText(ranges[0]!, selection)

  const parts: string[] = []
  for (const range of ranges) {
    const part = serializeRangeText(range, selection)
    const inShadow = Boolean(range.startContainer && isShadowRoot(range.startContainer.getRootNode()))
    if (!inShadow && part.trim() === '')
      continue
    if (part.length > 0)
      parts.push(part)
  }
  return parts.join('\n')
}

/**
 * Serialize the text of `selection` inside `container`.
 *
 * Pure single-range light-DOM selections return `selection.toString()` when
 * non-blank so CSS `user-select: none` exclusions stay intact. Shadow DOM,
 * cross-root, and multi-range selections serialize each live range while
 * skipping shadow chrome and joining `[data-line]` rows with a single newline.
 */
export function selectionTextInContainer(selection: Selection, container: Node): string {
  return textFromResolvedSelection(selection, resolveSelectionInContainer(selection, container))
}

/** Collect every client rect across `ranges`. */
export function clientRectsFromRanges(ranges: readonly Range[]): DOMRect[] {
  const rects: DOMRect[] = []
  for (const range of ranges) {
    const rangeRects = range.getClientRects?.()
    if (!rangeRects)
      continue
    for (let i = 0; i < rangeRects.length; i++) {
      const rect = rangeRects[i]
      if (rect !== undefined)
        rects.push(rect)
    }
  }
  return rects
}

/** Collect every client rect across all resolved ranges of `selection` inside `container`. */
export function selectionClientRectsInContainer(selection: Selection, container: Node): DOMRect[] {
  return clientRectsFromRanges(selectionRangesInContainer(selection, container))
}
