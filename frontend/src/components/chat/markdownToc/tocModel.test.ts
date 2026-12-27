import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  collectMarkdownHeadings,
  computeClampedTocOffsetPx,
  estimateTocPanelHeightPx,
  extractHeadingLabel,
  findActiveHeadingIndex,
  findScrollContainerForToc,
  isHeadingVisibleForScrollSpy,
  jumpToMarkdownHeading,
  measureVisibleHeadingRect,
  normalizeHeadingDepths,
  shouldShowMarkdownToc,
  TOC_CHROME_HEIGHT_PX,
  TOC_COARSE_ROW_HEIGHT_PX,
  TOC_MAX_DEPTH,
  TOC_ROW_GAP_PX,
  TOC_ROW_HEIGHT_PX,
} from '~/components/chat/markdownToc/tocModel'
import {
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
} from '~/lib/linkFragments'

afterEach(() => {
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

describe('normalizeHeadingDepths', () => {
  it('returns an empty list for no headings', () => {
    expect(normalizeHeadingDepths([])).toEqual([])
  })

  it('normalizes documents starting at h3 so the top level sits flush left', () => {
    expect(normalizeHeadingDepths([3, 4, 5, 3])).toEqual([0, 1, 2, 0])
  })

  it('clamps deep h1 through h6 hierarchies at TOC_MAX_DEPTH', () => {
    expect(TOC_MAX_DEPTH).toBe(4)
    expect(normalizeHeadingDepths([1, 2, 3, 4, 5, 6])).toEqual([0, 1, 2, 3, 4, 4])
  })
})

describe('estimateTocPanelHeightPx', () => {
  it('returns zero for zero or negative headings or non-positive max height', () => {
    expect(estimateTocPanelHeightPx(0, { maxPanelHeightPx: 360, coarsePointer: false })).toBe(0)
    expect(estimateTocPanelHeightPx(-3, { maxPanelHeightPx: 360, coarsePointer: false })).toBe(0)
    expect(estimateTocPanelHeightPx(5, { maxPanelHeightPx: 0, coarsePointer: false })).toBe(0)
    expect(estimateTocPanelHeightPx(5, { maxPanelHeightPx: -10, coarsePointer: false })).toBe(0)
  })

  it('computes exact height for fine and coarse pointers and caps very large lists', () => {
    const expectedFine = TOC_CHROME_HEIGHT_PX + 5 * TOC_ROW_HEIGHT_PX + 4 * TOC_ROW_GAP_PX
    const expectedCoarse = TOC_CHROME_HEIGHT_PX + 5 * TOC_COARSE_ROW_HEIGHT_PX + 4 * TOC_ROW_GAP_PX
    expect(estimateTocPanelHeightPx(5, { maxPanelHeightPx: 360, coarsePointer: false })).toBe(expectedFine)
    expect(estimateTocPanelHeightPx(5, { maxPanelHeightPx: 360, coarsePointer: true })).toBe(expectedCoarse)
    expect(estimateTocPanelHeightPx(200, { maxPanelHeightPx: 360, coarsePointer: false })).toBe(360)
    expect(estimateTocPanelHeightPx(200, { maxPanelHeightPx: 180, coarsePointer: true })).toBe(180)
  })

  it('scales estimated panel height with document root font-size and falls back to 16px on invalid values', () => {
    const baseline = estimateTocPanelHeightPx(3, { maxPanelHeightPx: 360, coarsePointer: false, rootFontSizePx: 16 })
    expect(baseline).toBe(TOC_CHROME_HEIGHT_PX + 3 * TOC_ROW_HEIGHT_PX + 2 * TOC_ROW_GAP_PX)
    expect(estimateTocPanelHeightPx(3, { maxPanelHeightPx: 360, coarsePointer: false, rootFontSizePx: 0 })).toBe(baseline)
    expect(estimateTocPanelHeightPx(3, { maxPanelHeightPx: 360, coarsePointer: false, rootFontSizePx: Number.NaN })).toBe(baseline)

    const scaled = estimateTocPanelHeightPx(3, { maxPanelHeightPx: 360, coarsePointer: false, rootFontSizePx: 24 })
    expect(scaled).toBeGreaterThan(150)
    expect(scaled).toBeLessThanOrEqual(360)
  })
})

describe('shouldShowMarkdownToc', () => {
  it('requires at least two headings and content strictly taller than the panel', () => {
    expect(shouldShowMarkdownToc({ headingCount: 0, contentHeightPx: 800, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 1, contentHeightPx: 800, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: 120, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: 119, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: 0, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: -10, tocPanelHeightPx: 120 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: 200, tocPanelHeightPx: 0 })).toBe(false)
    expect(shouldShowMarkdownToc({ headingCount: 2, contentHeightPx: 121, tocPanelHeightPx: 120 })).toBe(true)
  })
})

describe('computeClampedTocOffsetPx', () => {
  it('clamps to initialTopPx at the top, tracks scroll mid-row, and stops above the bottom edge', () => {
    const base = {
      scrollTopEdgePx: 100,
      hostHeightPx: 1000,
      tocHeightPx: 200,
      initialTopPx: 28,
      stickyTopPx: 8,
      bottomPaddingPx: 12,
    }
    // Row top visible below viewport top: pins to initialTopPx.
    expect(computeClampedTocOffsetPx({ ...base, hostTopPx: 160 })).toBe(28)
    // Row scrolled partway past viewport top: tracks scrollTopEdgePx + stickyTopPx - hostTopPx.
    expect(computeClampedTocOffsetPx({ ...base, hostTopPx: -120 })).toBe(228)
    // Row near bottom edge: clamps to hostHeightPx - tocHeightPx - bottomPaddingPx = 788.
    expect(computeClampedTocOffsetPx({ ...base, hostTopPx: -850 })).toBe(788)
    // Host shorter than ToC: clamps to initialTopPx.
    expect(computeClampedTocOffsetPx({ ...base, hostHeightPx: 150, hostTopPx: -400 })).toBe(28)
  })
})

describe('findActiveHeadingIndex', () => {
  it('handles empty, all-null, above-threshold, mid-scroll, null-slot, and at-bottom states', () => {
    expect(findActiveHeadingIndex([], 24, false)).toBe(-1)
    expect(findActiveHeadingIndex([null, null], 24, false)).toBe(-1)
    expect(findActiveHeadingIndex([null, null], 24, true)).toBe(-1)
    // All visible headings sit below threshold: picks first visible heading.
    expect(findActiveHeadingIndex([null, 120, 340], 24, false)).toBe(1)
    // Mid-scroll with toolbar-clearance threshold (44 + 24 = 68) and hidden collapsed <details> heading at index 2.
    expect(findActiveHeadingIndex([-200, 60, null, 68, 220], 68, false)).toBe(3)
    expect(findActiveHeadingIndex([-200, 60, null, 95, 220], 68, false)).toBe(1)
    // Scrolled to bottom picks the last visible heading, ignoring trailing null and non-finite entries.
    expect(findActiveHeadingIndex([-200, 60, 220, null], 68, true)).toBe(2)
    expect(findActiveHeadingIndex([Number.NaN, 120, Number.POSITIVE_INFINITY], 68, false)).toBe(1)
  })
})

describe('isHeadingVisibleForScrollSpy', () => {
  it('rejects headings inside closed details or with empty geometry while allowing summary headings', () => {
    const details = document.createElement('details')
    const summary = document.createElement('summary')
    const summaryHeading = document.createElement('h2')
    summaryHeading.textContent = 'Summary heading'
    summary.appendChild(summaryHeading)
    const bodyHeading = document.createElement('h3')
    bodyHeading.textContent = 'Hidden inside details'
    details.append(summary, bodyHeading)
    document.body.appendChild(details)

    for (const heading of [summaryHeading, bodyHeading]) {
      heading.getBoundingClientRect = () => new DOMRect(0, 40, 200, 24)
      heading.getClientRects = () => [new DOMRect(0, 40, 200, 24)] as unknown as DOMRectList
    }

    expect(isHeadingVisibleForScrollSpy(summaryHeading)).toBe(true)
    expect(isHeadingVisibleForScrollSpy(bodyHeading)).toBe(false)

    details.open = true
    expect(isHeadingVisibleForScrollSpy(bodyHeading)).toBe(true)

    // Zero-size bounding rect and empty getClientRects both report invisible.
    bodyHeading.getBoundingClientRect = () => new DOMRect(0, 0, 0, 0)
    expect(isHeadingVisibleForScrollSpy(bodyHeading)).toBe(false)

    bodyHeading.getBoundingClientRect = () => new DOMRect(0, 40, 200, 24)
    bodyHeading.getClientRects = () => [] as unknown as DOMRectList
    expect(isHeadingVisibleForScrollSpy(bodyHeading)).toBe(false)
  })
})

describe('collectMarkdownHeadings', () => {
  it('excludes carousel subtrees, unanchored headings, strips hidden/blocked chips, preserves img alt, and deduplicates sibling IDs', () => {
    const host = document.createElement('div')
    host.innerHTML = `
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="intro"><svg aria-hidden="true">icon</svg> Intro <span class="blocked-remote-image-chip">Blocked</span></h2>
        <h3>Symbol-only without anchor</h3>
        <h3 ${MARKDOWN_ANCHOR_ATTRIBUTE}="diagram"><img alt="Diagram" src="about:blank"></h3>
        <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
          <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="slide-heading">Slide Heading</h2>
        </div>
      </div>
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="unwrapped">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="unwrapped-heading">Unwrapped Slide</h2>
      </div>
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="intro">Intro Again</h2>
      </div>
    `
    document.body.appendChild(host)

    const headings = collectMarkdownHeadings(host)
    expect(headings.map(h => ({ id: h.id, anchor: h.anchor, depth: h.depth, text: h.text }))).toEqual([
      { id: 'intro', anchor: 'intro', depth: 0, text: 'Intro' },
      { id: 'diagram', anchor: 'diagram', depth: 1, text: 'Diagram' },
      { id: 'intro#2', anchor: 'intro', depth: 0, text: 'Intro Again' },
    ])
    expect(extractHeadingLabel(host.querySelector('h2[data-md-anchor="intro"]')!)).toBe('Intro')
  })

  it('filters out headings whose only text is aria-hidden or blocked-image chips and handles a document-root container directly', () => {
    const doc = document.createElement('div')
    doc.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    doc.innerHTML = `
      <h1 ${MARKDOWN_ANCHOR_ATTRIBUTE}="hidden-only"><svg aria-hidden="true">icon</svg></h1>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="blocked-only"><span class="blocked-remote-image-chip">Blocked</span></h2>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="top-level">Top Level</h2>
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="nested">Nested Slide</h2>
      </div>
    `
    document.body.appendChild(doc)

    expect(extractHeadingLabel(doc.querySelector('h1[data-md-anchor="hidden-only"]')!)).toBe('')
    expect(extractHeadingLabel(doc.querySelector('h2[data-md-anchor="blocked-only"]')!)).toBe('')
    expect(collectMarkdownHeadings(doc).map(h => h.anchor)).toEqual(['top-level'])
  })
})

describe('findScrollContainerForToc', () => {
  it('skips overflow-y clip ancestors, picks auto/scroll/overlay ancestors, and falls back to scrollingElement', () => {
    const scrollAuto = document.createElement('div')
    const clipBox = document.createElement('div')
    const content = document.createElement('div')
    clipBox.appendChild(content)
    scrollAuto.appendChild(clipBox)
    document.body.appendChild(scrollAuto)

    const overflowByEl = new Map<Element, string>([
      [clipBox, 'clip'],
      [scrollAuto, 'auto'],
    ])
    vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
      overflowY: overflowByEl.get(el) ?? 'visible',
    }) as CSSStyleDeclaration)

    expect(findScrollContainerForToc(content)).toBe(scrollAuto)

    overflowByEl.set(scrollAuto, 'scroll')
    expect(findScrollContainerForToc(content)).toBe(scrollAuto)

    overflowByEl.set(scrollAuto, 'overlay')
    expect(findScrollContainerForToc(content)).toBe(scrollAuto)

    overflowByEl.set(scrollAuto, 'visible')
    expect(findScrollContainerForToc(content)).toBe(document.scrollingElement)

    // Prefers an actually vertically overflowing outer scroller over a non-overflowing inner overflow-x wrapper.
    const outerScroller = document.createElement('div')
    const innerHorizWrapper = document.createElement('div')
    const nestedContent = document.createElement('div')
    innerHorizWrapper.appendChild(nestedContent)
    outerScroller.appendChild(innerHorizWrapper)
    document.body.appendChild(outerScroller)
    Object.defineProperty(innerHorizWrapper, 'scrollHeight', { value: 200, configurable: true })
    Object.defineProperty(innerHorizWrapper, 'clientHeight', { value: 200, configurable: true })
    Object.defineProperty(outerScroller, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(outerScroller, 'clientHeight', { value: 400, configurable: true })
    overflowByEl.set(innerHorizWrapper, 'auto')
    overflowByEl.set(outerScroller, 'auto')
    expect(findScrollContainerForToc(nestedContent)).toBe(outerScroller)

    // Crosses ShadowRoot boundaries to reach an outer vertical scroller.
    const shadowOuter = document.createElement('div')
    const shadowHost = document.createElement('div')
    const shadowRoot = shadowHost.attachShadow({ mode: 'open' })
    const shadowContent = document.createElement('div')
    shadowRoot.appendChild(shadowContent)
    shadowOuter.appendChild(shadowHost)
    document.body.appendChild(shadowOuter)
    Object.defineProperty(shadowOuter, 'scrollHeight', { value: 900, configurable: true })
    Object.defineProperty(shadowOuter, 'clientHeight', { value: 300, configurable: true })
    overflowByEl.set(shadowOuter, 'auto')
    expect(findScrollContainerForToc(shadowContent)).toBe(shadowOuter)
  })
})

describe('jumpToMarkdownHeading', () => {
  it('clears sibling document highlights, invokes onAnchorJump before scrolling with clearance, and ignores disconnected headings', () => {
    const scrollBox = document.createElement('div')
    Object.defineProperty(scrollBox, 'scrollHeight', { value: 1200, configurable: true })
    Object.defineProperty(scrollBox, 'clientHeight', { value: 300, configurable: true })
    scrollBox.getBoundingClientRect = () => new DOMRect(0, 0, 600, 300)

    const host = document.createElement('div')
    host.innerHTML = `
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="first" ${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}="">First</h2>
        <p ${MARKDOWN_LINE_SELECTED_ATTRIBUTE}="">Selected line</p>
        <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
          <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="slide" ${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}="">Slide Target</h2>
        </div>
      </div>
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="second">Second</h2>
      </div>
    `
    scrollBox.appendChild(host)
    document.body.appendChild(scrollBox)

    vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
      overflowY: el === scrollBox ? 'auto' : 'visible',
    }) as CSSStyleDeclaration)

    const secondEl = host.querySelector<HTMLElement>('h2[data-md-anchor="second"]')!
    secondEl.getBoundingClientRect = () => new DOMRect(0, 444, 500, 28)

    const callOrder: string[] = []
    let scrollTopAtCallback = -1
    const onAnchorJump = vi.fn((anchor: string) => {
      callOrder.push(`jump:${anchor}`)
      scrollTopAtCallback = scrollBox.scrollTop
    })

    const headings = collectMarkdownHeadings(host)
    expect(headings).toHaveLength(2)

    jumpToMarkdownHeading(headings[1]!, {
      container: host,
      clearancePx: 44,
      onAnchorJump,
    })

    // Clears sibling top-level documents without disturbing nested carousel slide highlights.
    expect(host.querySelector('h2[data-md-anchor="first"]')?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(false)
    expect(host.querySelector('p')?.hasAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE)).toBe(false)
    expect(host.querySelector('h2[data-md-anchor="slide"]')?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(secondEl.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
    expect(onAnchorJump).toHaveBeenCalledWith('second')
    // onAnchorJump ran BEFORE scrollElementIntoViewWithClearance mutated scrollTop.
    expect(scrollTopAtCallback).toBe(0)
    expect(scrollBox.scrollTop).toBe(400)
    expect(callOrder).toEqual(['jump:second'])

    // Disconnected heading no-ops cleanly.
    onAnchorJump.mockClear()
    secondEl.remove()
    jumpToMarkdownHeading(headings[1]!, { container: host, clearancePx: 44, onAnchorJump })
    expect(onAnchorJump).not.toHaveBeenCalled()
  })

  it('clears prior highlight on a document-root container and works when options are omitted', () => {
    const doc = document.createElement('div')
    doc.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    doc.innerHTML = `
      <h1 ${MARKDOWN_ANCHOR_ATTRIBUTE}="one" ${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}="">One</h1>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="two">Two</h2>
    `
    document.body.appendChild(doc)

    const headings = collectMarkdownHeadings(doc)
    jumpToMarkdownHeading(headings[1]!)

    expect(doc.querySelector('h1')?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(false)
    expect(doc.querySelector('h2')?.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
  })

  it('omits local-markdown-image-error spans from extracted heading labels', () => {
    const doc = document.createElement('div')
    doc.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    doc.innerHTML = `<h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="diagram">Diagram <span class="local-markdown-image-error"> — File not found</span></h2>`
    const headings = collectMarkdownHeadings(doc)
    expect(headings).toHaveLength(1)
    expect(headings[0]?.text).toBe('Diagram')
  })

  it('disambiguates repeated identical anchors sequentially and returns null rect inside closed details', () => {
    const host = document.createElement('div')
    host.innerHTML = Array.from({ length: 4 }, (_, i) => (
      `<div ${MARKDOWN_DOCUMENT_ATTRIBUTE}=""><h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="dup">Section ${i + 1}</h2></div>`
    )).join('')
    const headings = collectMarkdownHeadings(host)
    expect(headings.map(h => h.id)).toEqual(['dup', 'dup#2', 'dup#3', 'dup#4'])

    const details = document.createElement('details')
    const hidden = document.createElement('h2')
    hidden.getBoundingClientRect = () => new DOMRect(0, 50, 200, 24)
    hidden.getClientRects = () => [new DOMRect(0, 50, 200, 24)] as unknown as DOMRectList
    details.appendChild(hidden)
    expect(measureVisibleHeadingRect(hidden)).toBeNull()
    details.open = true
    expect(measureVisibleHeadingRect(hidden)?.top).toBe(50)
  })
})
