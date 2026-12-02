/**
 * Test helpers for querying, mounting, and reading composed text across light
 * DOM and open Shadow DOM boundaries (such as `@pierre/diffs`'s `<diffs-container>`).
 */

const SVG_NS = 'http://www.w3.org/2000/svg'

function isNonVisibleTextElement(el: Element): boolean {
  const tag = el.tagName.toUpperCase()
  return tag === 'STYLE' || tag === 'SCRIPT' || el.namespaceURI === SVG_NS
}

/**
 * Mount a synthetic `<diffs-container>` host with open Shadow DOM inside
 * `parent`, reusing the custom element's existing shadow root when already
 * attached by `@pierre/diffs`.
 */
export function mountPierreShadow(
  parent: Element,
  shadowHtml: string,
): { host: HTMLElement, shadow: ShadowRoot } {
  const host = document.createElement('diffs-container')
  const shadow = host.shadowRoot ?? host.attachShadow({ mode: 'open' })
  shadow.innerHTML = shadowHtml
  parent.append(host)
  return { host, shadow }
}

/**
 * Create a Selection stub whose `getComposedRanges` returns `staticRanges`,
 * defaulting light-DOM fields to the collapsed/empty shape WebKit reports for
 * Shadow DOM selections.
 */
export function createComposedSelectionStub(
  staticRanges: StaticRange[],
  overrides: Partial<Selection> = {},
): Selection {
  return {
    isCollapsed: true,
    rangeCount: 0,
    anchorNode: null,
    focusNode: null,
    toString: () => '',
    getComposedRanges: () => staticRanges,
    ...overrides,
  } as unknown as Selection
}

/**
 * Collect text across `root` and every open descendant `shadowRoot` in
 * composed tree order, skipping `<style>`, `<script>`, and `<svg>` elements.
 */
export function composedTextContent(root: Node): string {
  if (root.nodeType === Node.TEXT_NODE)
    return root.textContent ?? ''

  if (root instanceof Element) {
    if (isNonVisibleTextElement(root))
      return ''
    if (root.tagName.toUpperCase() === 'SLOT' && 'assignedNodes' in root) {
      const assigned = (root as HTMLSlotElement).assignedNodes({ flatten: true })
      const nodes = assigned.length > 0
        ? assigned
        : Array.from(root.childNodes)
      return nodes.map(composedTextContent).join('')
    }
    if (root.shadowRoot !== null)
      return composedTextContent(root.shadowRoot)
  }

  let out = ''
  for (const child of Array.from(root.childNodes))
    out += composedTextContent(child)
  return out
}

/**
 * Find the first element matching `selector` in `root` or any open descendant
 * `shadowRoot` in depth-first composed tree order (matching
 * `queryAllComposed(root, selector)[0]`).
 */
export function queryComposed<T extends Element = HTMLElement>(root: ParentNode, selector: string): T | null {
  if (root instanceof Element && root.shadowRoot !== null) {
    const insideOwn = queryComposed<T>(root.shadowRoot, selector)
    if (insideOwn !== null)
      return insideOwn
  }

  for (const child of Array.from(root.children)) {
    if (child.matches(selector))
      return child as T
    const insideChild = queryComposed<T>(child, selector)
    if (insideChild !== null)
      return insideChild
  }
  return null
}

/**
 * Collect every element matching `selector` in `root` and all open descendant
 * `shadowRoot`s in depth-first composed tree order.
 */
export function queryAllComposed<T extends Element = HTMLElement>(root: ParentNode, selector: string): T[] {
  const results: T[] = []
  const seen = new Set<Element>()

  const visit = (node: ParentNode): void => {
    if (node instanceof Element && node.shadowRoot !== null)
      visit(node.shadowRoot)
    for (const child of Array.from(node.children)) {
      if (child.matches(selector) && !seen.has(child)) {
        seen.add(child)
        results.push(child as T)
      }
      visit(child)
    }
  }

  visit(root)
  return results
}

const ADDED_DIFF_LINE_SELECTOR
  = '[data-line][data-line-type="change-addition"], [data-plain-diff-change="addition"]'
const REMOVED_DIFF_LINE_SELECTOR
  = '[data-line][data-line-type="change-deletion"], [data-plain-diff-change="deletion"]'

/** Collect added diff line elements across Pierre Shadow DOM and plain fallback light DOM. */
export function queryAddedDiffLines(root: ParentNode): HTMLElement[] {
  return queryAllComposed<HTMLElement>(root, ADDED_DIFF_LINE_SELECTOR)
}

/** Collect removed diff line elements across Pierre Shadow DOM and plain fallback light DOM. */
export function queryRemovedDiffLines(root: ParentNode): HTMLElement[] {
  return queryAllComposed<HTMLElement>(root, REMOVED_DIFF_LINE_SELECTOR)
}
