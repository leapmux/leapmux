/**
 * What the browser gives a mouse for free, expressed so a finger can have it
 * too: the word around a point, the paragraph around a point, and the test for
 * whether a point sits on the live selection.
 *
 * A double-click and a triple-click are the mouse's own defaults, and no engine
 * offers a touch equivalent — a finger gets long-press-and-drag handles or
 * nothing. ~/lib/tapSelect.ts supplies the gesture; this module supplies the two
 * ranges it needs, and states what "word" and "paragraph" mean here.
 *
 * ## The inline run
 *
 * Both ranges are computed over an INLINE RUN rather than over the caret's own
 * text node, because a text node is an accident of the markup. `**tap**select`
 * renders as one word in three nodes, and a word taken from one node alone would
 * stop at the `<strong>` boundary. The run is the text of the caret's nearest
 * block ancestor, in document order, with the nested blocks left out: exactly
 * the characters a reader sees as one paragraph.
 *
 * A forced line break — a `<br>`, or a newline inside preserved white space —
 * enters the run as a `\n` and is recorded as a BREAK. That is what makes a
 * triple tap inside a code block select one line: a `<pre>` is a single block,
 * and its newlines are the only paragraph boundaries it has. It is also why the
 * breaks are recorded rather than found by scanning the text for `\n`. A newline
 * that HTML collapses to a space (a source line wrap inside a `<p>`) is a
 * `\n` in the DOM and no boundary at all.
 */

/** A position inside a text node. Named apart from the DOM's own `CaretPosition`. */
export interface TextCaret {
  node: Text
  offset: number
}

/** A half-open character span `[start, end)` of an inline run. */
export interface TextBounds {
  start: number
  end: number
}

/** One text node's contribution to an inline run, or the newline a `<br>` stands for. */
interface RunPiece {
  /** The backing text node. `null` for the synthetic newline of a `<br>`. */
  node: Text | null
  /** Where this piece starts in the run's text. */
  start: number
  /** How many characters it contributes. */
  length: number
  /** Whether white space here is preserved, so the trim must leave it alone. */
  preserves: boolean
}

interface InlineRun {
  text: string
  pieces: RunPiece[]
  /** Indices in `text` that hold a forced line break. */
  breaks: number[]
}

/**
 * The white-space values that keep a newline as a newline.
 *
 * Read from the computed style rather than from the tag, because the app styles
 * its own code blocks and a `<div>` with `white-space: pre` must break the same
 * way a `<pre>` does.
 */
const NEWLINE_PRESERVING_WHITE_SPACE = new Set([
  'pre',
  'pre-wrap',
  'pre-line',
  'break-spaces',
])

/**
 * Word segmentation, built once.
 *
 * `Intl.Segmenter` is the only definition of "word" this module has, and it is
 * the right one: it knows that `foo_bar` is one word and `foo-bar` is two, and
 * it finds word boundaries in scripts that write no spaces at all, which a
 * character-class regex cannot do for Korean, Japanese or Chinese. Writing a
 * regex fallback beside it would be a SECOND definition of a word that disagrees
 * with the first on every one of those inputs.
 *
 * So there is no fallback. Where the constructor is absent the double tap finds
 * no word and does nothing, and the triple tap is unaffected because a paragraph
 * needs no segmentation.
 */
let wordSegmenter: Intl.Segmenter | null | undefined

function segmenter(): Intl.Segmenter | null {
  if (wordSegmenter === undefined) {
    wordSegmenter = typeof Intl.Segmenter === 'function'
      ? new Intl.Segmenter(undefined, { granularity: 'word' })
      : null
  }
  return wordSegmenter
}

/**
 * Whether `el` lays its children out in the line, so it is not a paragraph edge.
 *
 * `inline-block`, `inline-flex` and `inline-grid` all count as inline here. They
 * sit IN a line of prose — a badge or a chip beside the words — so a paragraph
 * that contains one does not end at it, which is also what a triple-click does.
 *
 * An empty value reads as inline, so the walk continues upwards. A style engine
 * reports one for a property it does not implement and for an element outside
 * the document; treating that as a block edge would cut every run at the first
 * element above the caret.
 */
function isInlineDisplay(el: Element): boolean {
  const display = getComputedStyle(el).display
  return display === '' || display === 'contents' || display.startsWith('inline') || display.startsWith('ruby')
}

function preservesNewlines(el: Element | null): boolean {
  return el
    ? NEWLINE_PRESERVING_WHITE_SPACE.has(getComputedStyle(el).whiteSpace)
    : false
}

/** Elements inside a selection fragment that carry chrome rather than copyable text. */
export const SKIPPED_SELECTION_SELECTOR = 'style, script, svg, [data-gutter], [data-separator], [data-no-newline]'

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

interface SelectionWithComposedRanges extends Selection {
  getComposedRanges: (options?: { shadowRoots?: ShadowRoot[] }) => StaticRange[]
}

function hasGetComposedRanges(selection: Selection): selection is SelectionWithComposedRanges {
  const candidate = selection as { getComposedRanges?: unknown }
  return typeof candidate.getComposedRanges === 'function'
}

function isShadowRoot(node: Node | null | undefined): node is ShadowRoot {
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

function collectShadowRootsInto(root: ParentNode, out: ShadowRoot[]): void {
  if (root instanceof Element && root.shadowRoot) {
    out.push(root.shadowRoot)
    collectShadowRootsInto(root.shadowRoot, out)
  }
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_ELEMENT)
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
 * Clamp a cross-root selection endpoint inside a `ShadowRoot` to its target
 * `[data-content]` columns. Non-content shadow chrome (`<style>`, `<svg>`,
 * `[data-gutter]`) never enters the resulting ranges.
 */
function clampShadowBoundaryRanges(
  shadowRoot: ShadowRoot,
  container: Node,
  offset: number,
  direction: 'exit' | 'enter',
): Range[] {
  const endpointEl = container instanceof Element
    ? container
    : container.parentElement
  const owningContent = endpointEl?.closest('[data-code]')?.querySelector('[data-content]') ?? null
  const columns = owningContent
    ? [owningContent]
    : [
        ...shadowRoot.querySelectorAll('[data-content]'),
      ]

  if (columns.length === 0)
    return []

  const point = createPointRange(container, offset)
  if (!point)
    return []

  const results: Range[] = []
  for (const content of columns) {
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
  for (const content of shadowRoot.querySelectorAll('[data-content]')) {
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
function expandLightRangeWithEnclosedShadowHosts(range: Range): { ranges: Range[], touchesShadow: boolean } {
  if (typeof range.intersectsNode !== 'function'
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
  const walker = document.createTreeWalker(range.commonAncestorContainer, NodeFilter.SHOW_ELEMENT)
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const el = node as Element
    if (!el.shadowRoot)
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
  out: Range[],
): void {
  const startPoint = createPointRange(startContainer, startOffset)
  const endPoint = createPointRange(endContainer, endOffset)
  if (!startPoint || !endPoint || startPoint.compareBoundaryPoints(Range.START_TO_START, endPoint) >= 0)
    return
  const seg = createLiveRange(startContainer, startOffset, endContainer, endOffset)
  if (!seg)
    return
  out.push(...expandLightRangeWithEnclosedShadowHosts(seg).ranges)
}

function resolveSelectionRanges(
  selection: Selection,
  container: Node,
): { ranges: Range[], touchesShadow: boolean } {
  const shadowRoots = isParentNode(container)
    ? collectShadowRoots(container)
    : []
  const containerRoot = container.getRootNode()
  if (isShadowRoot(containerRoot) && !shadowRoots.includes(containerRoot))
    shadowRoots.unshift(containerRoot)

  if (hasGetComposedRanges(selection)) {
    const staticRanges = selection.getComposedRanges({ shadowRoots })
    if (staticRanges.length > 0) {
      const ranges: Range[] = []
      let touchesShadow = false

      for (const sr of staticRanges) {
        if (!sr || sr.collapsed || !sr.startContainer || !sr.endContainer)
          continue
        if (!composedContains(container, sr.startContainer) || !composedContains(container, sr.endContainer))
          continue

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
            const expanded = expandLightRangeWithEnclosedShadowHosts(live)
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
            appendLightSegmentBetween(sr.startContainer, sr.startOffset, beforeEnd.startContainer, beforeEnd.startOffset, ranges)
          ranges.push(...clampShadowBoundaryRanges(endRoot, sr.endContainer, sr.endOffset, 'enter'))
        }
        else if (isShadowRoot(startRoot) && !isShadowRoot(endRoot)) {
          const startHost = topLightHost(startRoot)
          ranges.push(...clampShadowBoundaryRanges(startRoot, sr.startContainer, sr.startOffset, 'exit'))
          const afterStart = createPointRangeAfter(startHost)
          if (afterStart)
            appendLightSegmentBetween(afterStart.startContainer, afterStart.startOffset, sr.endContainer, sr.endOffset, ranges)
        }
        else if (isShadowRoot(startRoot) && isShadowRoot(endRoot)) {
          const startHost = topLightHost(startRoot)
          const endHost = topLightHost(endRoot)
          ranges.push(...clampShadowBoundaryRanges(startRoot, sr.startContainer, sr.startOffset, 'exit'))
          if (startHost !== endHost) {
            const afterStart = createPointRangeAfter(startHost)
            const beforeEnd = createPointRangeBefore(endHost)
            if (afterStart && beforeEnd)
              appendLightSegmentBetween(afterStart.startContainer, afterStart.startOffset, beforeEnd.startContainer, beforeEnd.startOffset, ranges)
          }
          ranges.push(...clampShadowBoundaryRanges(endRoot, sr.endContainer, sr.endOffset, 'enter'))
        }
      }

      return { ranges, touchesShadow }
    }
  }

  // Fallback when `getComposedRanges` is absent or returns empty.
  if (selection.isCollapsed || selection.rangeCount === 0)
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
      continue
    if (isShadowRoot(startNode.getRootNode()) || isShadowRoot(endNode.getRootNode())) {
      touchesShadow = true
      ranges.push(range)
    }
    else {
      const expanded = expandLightRangeWithEnclosedShadowHosts(range)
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
  return resolveSelectionRanges(selection, container).ranges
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
    if (node.hasAttribute('data-line')) {
      if (state.prevEndedLine) {
        state.out += '\n'
        state.prevEndedLine = false
      }
      const inner = { out: '', prevEndedLine: false }
      for (const child of node.childNodes)
        appendSerializedText(child, inner)
      // Pierre inserts a single "\n" text node inside empty `[data-line]` divs.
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

/**
 * Serialize the text of `selection` inside `container`.
 *
 * Pure light-DOM selections return `selection.toString()` when non-empty so
 * CSS `user-select: none` exclusions (such as light-DOM fallback line numbers)
 * stay intact. Shadow DOM selections and cross-root selections serialize each
 * live range while skipping shadow chrome and joining `[data-line]` rows with
 * a single newline.
 */
export function selectionTextInContainer(selection: Selection, container: Node): string {
  const { ranges, touchesShadow } = resolveSelectionRanges(selection, container)
  if (ranges.length === 0)
    return ''
  if (!touchesShadow) {
    const native = selection.toString()
    if (native)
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

/** Collect every client rect across all resolved ranges of `selection` inside `container`. */
export function selectionClientRectsInContainer(selection: Selection, container: Node): DOMRect[] {
  const rects: DOMRect[] = []
  for (const range of selectionRangesInContainer(selection, container)) {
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

/**
 * The nearest ancestor of `node` that ends a paragraph, never above `root`.
 *
 * `root` is the fallback rather than an exclusion: a caret in a bare text node
 * directly under the region still belongs to a paragraph, and that paragraph is
 * the region. Inside an open `ShadowRoot`, the walk stays within that shadow
 * tree and falls back to its highest `Element` rather than light-DOM `root`.
 */
function blockAncestor(node: Node, root: Element): Element | ShadowRoot {
  const treeRoot = node.getRootNode()
  if (isShadowRoot(treeRoot)) {
    let highest: Element | null = null
    for (let el = node.parentElement; el; el = el.parentElement) {
      highest = el
      if (!isInlineDisplay(el))
        return el
    }
    return highest ?? treeRoot
  }
  for (let el = node.parentElement; el && el !== root; el = el.parentElement) {
    if (!isInlineDisplay(el))
      return el
  }
  return root
}

/**
 * Read `block` into one run of text.
 *
 * `FILTER_REJECT` on a nested block is what keeps a list item out of the
 * paragraph of the item above it: it drops the element AND its subtree, where
 * `FILTER_SKIP` would drop the element and keep walking into its children.
 * `display: none` takes the same path, so a hidden subtree contributes nothing.
 */
function buildInlineRun(block: Element | ShadowRoot): InlineRun {
  const pieces: RunPiece[] = []
  const breaks: number[] = []
  let text = ''

  const walker = document.createTreeWalker(block, NodeFilter.SHOW_ELEMENT | NodeFilter.SHOW_TEXT, {
    acceptNode(node) {
      if (node.nodeType === Node.TEXT_NODE)
        return NodeFilter.FILTER_ACCEPT
      const el = node as Element
      if (el.tagName === 'BR')
        return NodeFilter.FILTER_ACCEPT
      return isInlineDisplay(el)
        ? NodeFilter.FILTER_SKIP
        : NodeFilter.FILTER_REJECT
    },
  })

  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node.nodeType !== Node.TEXT_NODE) {
      // A `<br>`. It has no characters of its own, so the run borrows one.
      breaks.push(text.length)
      pieces.push({
        node: null,
        start: text.length,
        length: 1,
        preserves: true,
      })
      text += '\n'
      continue
    }
    const textNode = node as Text
    const preserves = preservesNewlines(textNode.parentElement)
    if (preserves) {
      for (let i = textNode.data.indexOf('\n'); i >= 0; i = textNode.data.indexOf('\n', i + 1))
        breaks.push(text.length + i)
    }
    pieces.push({
      node: textNode,
      start: text.length,
      length: textNode.data.length,
      preserves,
    })
    text += textNode.data
  }

  return { text, pieces, breaks }
}

/** The run around `caret`, and where the caret sits in it. */
function resolveRun(caret: TextCaret, root: Element): { run: InlineRun, index: number } | null {
  if (!composedContains(root, caret.node))
    return null
  const run = buildInlineRun(blockAncestor(caret.node, root))
  const piece = run.pieces.find(p => p.node === caret.node)
  if (!piece)
    return null
  // Not clamped here. An engine can report an offset past the end of the node
  // it names, and {@link wordBounds} and `paragraphBounds` each clamp against
  // the run's own length -- which is the length that matters, and the only one
  // either of them can be wrong about.
  return { run, index: piece.start + caret.offset }
}

/**
 * The word around `index` in `text`, or `null` when there is no word to take.
 *
 * A tap lands on a character boundary, so the index just past the last letter of
 * a word is the common case for a finger aimed at that word's right half — and
 * that index belongs to the SPACE after it. The preceding word wins whenever the
 * segment the index falls in is not a word, which is what makes the near miss
 * select what the reader pointed at.
 */
export function wordBounds(text: string, index: number): TextBounds | null {
  const segment = segmenter()
  if (!segment || text === '')
    return null
  const at = Math.max(0, Math.min(index, text.length))
  const segments = [
    ...segment.segment(text),
  ]
  if (segments.length === 0)
    return null

  let hit = segments.find(s => at >= s.index && at < s.index + s.segment.length)
  if (!hit?.isWordLike) {
    const before = segments.find(s => s.index + s.segment.length === at)
    if (before?.isWordLike)
      hit = before
  }
  hit ??= segments[segments.length - 1]
  if (!hit)
    return null
  return { start: hit.index, end: hit.index + hit.segment.length }
}

/**
 * The paragraph around `index`, trimmed of the white space that does not show.
 *
 * A caret exactly ON a break takes the paragraph BEFORE it. That index is the
 * end of the line the finger tapped, not the start of the next one.
 *
 * The trim skips preserved white space, so the indentation of a code line stays
 * in the selection. Trimming it would copy a line that no longer lines up.
 */
function paragraphBounds(run: InlineRun, index: number): TextBounds | null {
  // `index` is used only to compare against the break positions, so an
  // out-of-range one needs no clamp: past the end it lands after every break
  // and takes the last paragraph, and below zero it lands before every break
  // and takes the first. Nothing here indexes `run.text` with it.
  const at = index
  let start = 0
  let end = run.text.length
  for (const position of run.breaks) {
    if (position >= at) {
      end = position
      break
    }
    start = position + 1
  }

  const preservedAt = (i: number) => run.pieces.some(p => p.preserves && i >= p.start && i < p.start + p.length)
  while (start < end && /\s/.test(run.text[start] ?? '') && !preservedAt(start))
    start++
  while (end > start && /\s/.test(run.text[end - 1] ?? '') && !preservedAt(end - 1))
    end--
  return start < end
    ? { start, end }
    : null
}

/** The DOM position for a run index, entering a piece from its left edge. */
function startPosition(run: InlineRun, index: number): TextCaret | null {
  for (const piece of run.pieces) {
    if (!piece.node)
      continue
    if (index <= piece.start)
      return { node: piece.node, offset: 0 }
    if (index < piece.start + piece.length)
      return { node: piece.node, offset: index - piece.start }
  }
  return null
}

/** The DOM position for a run index, closing the last piece that starts before it. */
function endPosition(run: InlineRun, index: number): TextCaret | null {
  let last: TextCaret | null = null
  for (const piece of run.pieces) {
    if (!piece.node || piece.start >= index)
      continue
    last = {
      node: piece.node,
      offset: Math.min(index - piece.start, piece.length),
    }
  }
  return last
}

function rangeFor(run: InlineRun, bounds: TextBounds): Range | null {
  const from = startPosition(run, bounds.start)
  const to = endPosition(run, bounds.end)
  if (!from || !to)
    return null
  const range = document.createRange()
  range.setStart(from.node, from.offset)
  range.setEnd(to.node, to.offset)
  return range.collapsed ? null : range
}

/** The word around `caret`, as a range. `null` when the caret sits on no word. */
export function wordRangeAt(caret: TextCaret, root: Element): Range | null {
  const resolved = resolveRun(caret, root)
  if (!resolved)
    return null
  const bounds = wordBounds(resolved.run.text, resolved.index)
  return bounds
    ? rangeFor(resolved.run, bounds)
    : null
}

/**
 * The paragraph around `caret`, as a range — one line inside preserved white
 * space, because a newline there is a paragraph boundary.
 */
export function paragraphRangeAt(caret: TextCaret, root: Element): Range | null {
  const resolved = resolveRun(caret, root)
  if (!resolved)
    return null
  const bounds = paragraphBounds(resolved.run, resolved.index)
  return bounds
    ? rangeFor(resolved.run, bounds)
    : null
}

/**
 * The live selection, when it holds text and sits wholly inside `container`.
 *
 * The Selection itself rather than a boolean, because two of the three callers
 * go on to read its ranges and asking the platform twice invites the two answers
 * to disagree.
 *
 * Blank counts as nothing. A range over white space alone is what a stray drag
 * leaves behind: there is no text to copy, no handle worth adjusting, and no
 * reason for any caller to change what it does.
 *
 * The text comes from the RANGES and never from `Selection.toString()`, which is
 * layout-aware and therefore answers differently depending on a CSS property
 * that this app changes at run time. Measured in Chromium, over the same
 * unchanged range: with `user-select: none` on the wrapper the selection
 * serializes as the empty string while `Range.toString()` still reads the word,
 * and the selection is not collapsed either way. ~/lib/tapSelect.ts puts that
 * suppression back the moment a finger lands away from the highlight, so a
 * predicate built on `Selection.toString()` reported "nothing is selected" to
 * every gesture that asked after it -- which is how a swipe over a live
 * selection opened a drawer.
 */
export function selectionInside(container: Node): Selection | null {
  const selection = window.getSelection()
  if (!selection)
    return null
  return selectionTextInContainer(selection, container).trim()
    ? selection
    : null
}

/**
 * Whether a point sits on live selected text, within `tolerancePx` of it.
 *
 * The test is the POINT against the selection's rects, not the event target
 * against the selected nodes. `Selection.containsNode` answers the wrong
 * question here: a row that holds the selection is not itself contained by it,
 * so a press over a highlighted word inside that row would read as "outside".
 * Rects also give the correct answer for the reverse case — a press on the row's
 * padding, beside the highlight, reads as outside.
 *
 * `~/components/common/contextMenuGesture.ts` asks it of a right-click with no
 * tolerance, to leave the native Copy menu alone; a mouse points at what it
 * means. `~/lib/tapSelect.ts` asks it of a finger with a fingertip's worth,
 * because the platform draws its selection handles at the edges of the highlight
 * and below its last line — so a finger reaching for one lands outside every
 * rect the selection reports.
 */
export function pointIsInsideSelection(clientX: number, clientY: number, tolerancePx = 0): boolean {
  const selection = window.getSelection()
  if (!selection)
    return false
  for (const rect of selectionClientRectsInContainer(selection, document)) {
    if (clientX >= rect.left - tolerancePx && clientX <= rect.right + tolerancePx
      && clientY >= rect.top - tolerancePx && clientY <= rect.bottom + tolerancePx) {
      return true
    }
  }
  return false
}
