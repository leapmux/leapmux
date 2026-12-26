import { describe, expect, it, vi } from 'vitest'
import {
  activateMarkdownAnchorTarget,
  clearMarkdownDocumentAttribute,
  createHeadingSlugger,
  decodeFragment,
  escapeCssSelector,
  findMarkdownAnchorElement,
  findMarkdownAnchorLine,
  findScrollContainerAncestor,
  findSourceLineBlocks,
  isFragmentOnlyHref,
  isHiddenByClosedDetails,
  MARKDOWN_ANCHOR_ATTRIBUTE,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_END_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
  MARKDOWN_LINE_START_ATTRIBUTE,
  markdownAnchorLookupKeys,
  openAncestorDetails,
  parseColonLineSuffix,
  parseLineFragment,
  resolveNavigationLineRange,
  scrollElementIntoViewWithClearance,
} from './linkFragments'

describe('isFragmentOnlyHref', () => {
  it('accepts non-empty fragment hrefs without control characters', () => {
    expect(isFragmentOnlyHref('#foo')).toBe(true)
    expect(isFragmentOnlyHref('  #foo  ')).toBe(true)
    expect(isFragmentOnlyHref('#L123-L125')).toBe(true)
    expect(isFragmentOnlyHref('#한글-제목')).toBe(true)
  })

  it.each([
    '',
    '   ',
    '#',
    '   #   ',
    '#foo\x00',
    '#foo\nbar',
    '#foo\x7F',
    '#foo%00bar',
    '#foo%0Abar',
    '#foo%7Fbar',
    'a.md#foo',
    'javascript:alert(1)',
    'https://example.com/#foo',
  ])('rejects empty, bare, control-char, or non-fragment href: %j', (href) => {
    expect(isFragmentOnlyHref(href)).toBe(false)
  })
})

describe('decodeFragment', () => {
  it('strips one leading hash and safely decodes percent-encoding', () => {
    expect(decodeFragment('#foo%20bar')).toBe('foo bar')
    expect(decodeFragment('foo%20bar')).toBe('foo bar')
    expect(decodeFragment('#')).toBe('')
    expect(decodeFragment('##nested')).toBe('#nested')
    expect(decodeFragment('#bad%ZZ')).toBe('bad%ZZ')
  })
})

describe('parseLineFragment', () => {
  it.each([
    ['L123', 123, 123],
    ['l123', 123, 123],
    ['L123-125', 123, 125],
    ['L123-L125', 123, 125],
    ['L123C5', 123, 123],
    ['l123c5-l125c10', 123, 125],
    ['L123:5', 123, 123],
    ['L123:5-125:10', 123, 125],
    ['L123:5-L125:10', 123, 125],
    ['lines-123', 123, 123],
    ['LINES-123:125', 123, 125],
    ['lines-123-125', 123, 125],
    ['line-123', 123, 123],
    ['line-123-125', 123, 125],
    ['line=123', 123, 123],
    ['line=123-125', 123, 125],
    ['line123', 123, 123],
    ['line123-125', 123, 125],
    ['line123-line125', 123, 125],
    ['l=123', 123, 123],
    ['l=123-125', 123, 125],
    ['123', 123, 123],
    ['123-125', 123, 125],
    ['L125-L123', 123, 125],
  ])('parses decoded unambiguous line fragment %j', (input, startLine, endLine) => {
    expect(parseLineFragment(input)).toEqual({ startLine, endLine })
    expect(resolveNavigationLineRange({ fragment: input })).toEqual({ startLine, endLine })
  })

  it.each([
    '',
    '#',
    '#L123',
    '#10-20',
    'L0',
    '0',
    'L-5',
    'L9007199254740993',
    '123,125',
    'line=123,125',
    'n123',
    'p1',
    's2',
    'foo-29',
    'L123-0',
    'L123-L0',
    'overview',
  ])('rejects invalid, ambiguous, or literal-hash fragment %j', (input) => {
    expect(parseLineFragment(input)).toBeNull()
  })
})

describe('parseColonLineSuffix', () => {
  it('parses single-line, column, and range suffixes and normalizes reversed ranges', () => {
    expect(parseColonLineSuffix(':42')).toEqual({ startLine: 42, endLine: 42 })
    expect(parseColonLineSuffix(':10:5')).toEqual({ startLine: 10, endLine: 10 })
    expect(parseColonLineSuffix(':10-20')).toEqual({ startLine: 10, endLine: 20 })
    expect(parseColonLineSuffix(':10:5-20:8')).toEqual({ startLine: 10, endLine: 20 })
    expect(parseColonLineSuffix(':20-10')).toEqual({ startLine: 10, endLine: 20 })
  })

  it('rejects zero, negative, non-numeric, and unsafe-integer suffixes', () => {
    expect(parseColonLineSuffix(':0')).toBeNull()
    expect(parseColonLineSuffix(':-1')).toBeNull()
    expect(parseColonLineSuffix(':abc')).toBeNull()
    expect(parseColonLineSuffix(':10-0')).toBeNull()
    expect(parseColonLineSuffix(':9007199254740993')).toBeNull()
  })
})

describe('createHeadingSlugger', () => {
  it('produces GitHub-compatible slugs preserving underscores, combining marks, and duplicates', () => {
    const slugger = createHeadingSlugger()
    expect(slugger.slug('Overview')).toBe('overview')
    expect(slugger.slug('Overview')).toBe('overview-1')
    expect(slugger.slug('Overview')).toBe('overview-2')
    expect(slugger.slug('L123')).toBe('l123')
    expect(slugger.slug('123-125')).toBe('123-125')
    expect(slugger.slug('FILE_READ_LIMIT_BYTES')).toBe('file_read_limit_bytes')
    expect(slugger.slug('read_file')).toBe('read_file')
    expect(slugger.slug('Cafe\u0301')).toBe('café')
    expect(slugger.slug('한글 제목')).toBe('한글-제목')
    expect(slugger.slug('!!!')).toBe('')
  })
})

describe('markdownAnchorLookupKeys', () => {
  it('orders exact, lowercased, user-content prefixed, and slugged keys without double-decoding', () => {
    expect(markdownAnchorLookupKeys('My Heading')).toEqual([
      'My Heading',
      'my heading',
      'user-content-my heading',
      'my-heading',
    ])
    expect(markdownAnchorLookupKeys('user-content-fn-1')).toEqual([
      'user-content-fn-1',
    ])
    expect(markdownAnchorLookupKeys('a%20b')).toEqual([
      'a%20b',
      'user-content-a%20b',
      'a20b',
    ])
    expect(markdownAnchorLookupKeys('#nested')).toEqual([
      '#nested',
      'user-content-#nested',
      'nested',
    ])
    expect(markdownAnchorLookupKeys('')).toEqual([])
  })
})

describe('findMarkdownAnchorElement', () => {
  it('resolves exact, case-folded, slugged, and CSS-special anchors while skipping nested markdown documents', () => {
    const root = document.createElement('div')
    root.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    root.innerHTML = `
      <div ${MARKDOWN_DOCUMENT_ATTRIBUTE}="">
        <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="sec" ${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}="">Slide Section</h2>
      </div>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="sec" ${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}="">Outer Section</h2>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="l123">L123</h2>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="my-heading">My Heading</h2>
      <li ${MARKDOWN_ANCHOR_ATTRIBUTE}="user-content-fn-1">Footnote 1</li>
      <h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="a[b]">Bracketed</h2>
    `

    expect(findMarkdownAnchorElement(root, 'sec')?.textContent).toBe('Outer Section')
    expect(findMarkdownAnchorElement(root, 'L123')?.textContent).toBe('L123')
    expect(findMarkdownAnchorElement(root, 'My Heading')?.textContent).toBe('My Heading')
    expect(findMarkdownAnchorElement(root, 'user-content-fn-1')?.textContent).toBe('Footnote 1')
    expect(findMarkdownAnchorElement(root, 'fn-1')?.textContent).toBe('Footnote 1')
    expect(findMarkdownAnchorElement(root, 'a[b]')?.textContent).toBe('Bracketed')
    expect(findMarkdownAnchorElement(root, 'missing')).toBeNull()

    clearMarkdownDocumentAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    const remainingTargets = root.querySelectorAll(`[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)
    expect(remainingTargets).toHaveLength(1)
    expect(remainingTargets[0]?.textContent).toBe('Slide Section')
  })

  it('escapes selector characters when CSS.escape is unavailable', () => {
    const origCss = globalThis.CSS
    vi.stubGlobal('CSS', undefined)
    try {
      expect(escapeCssSelector('a[b]"c')).toBe('a\\[b\\]\\"c')
      expect(escapeCssSelector('123-125')).toBe('\\31 23-125')
    }
    finally {
      vi.stubGlobal('CSS', origCss)
    }
  })
})

describe('findMarkdownAnchorLine', () => {
  it('resolves source lines in lookup order and ignores prototype keys', () => {
    const anchors = Object.assign(Object.create(null) as Record<string, number>, {
      'l123': 10,
      'my-heading': 25,
      'user-content-fn-1': 40,
      'constructor': 55,
    })
    expect(findMarkdownAnchorLine(anchors, 'L123')).toBe(10)
    expect(findMarkdownAnchorLine(anchors, 'My Heading')).toBe(25)
    expect(findMarkdownAnchorLine(anchors, 'fn-1')).toBe(40)
    expect(findMarkdownAnchorLine(anchors, 'constructor')).toBe(55)
    expect(findMarkdownAnchorLine(anchors, '__proto__')).toBeNull()
    expect(findMarkdownAnchorLine(undefined, 'L123')).toBeNull()
  })
})

describe('findSourceLineBlocks', () => {
  it('returns only the deepest overlapping source-mapped blocks', () => {
    const root = document.createElement('div')
    root.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    root.innerHTML = `
      <ul ${MARKDOWN_LINE_START_ATTRIBUTE}="1" ${MARKDOWN_LINE_END_ATTRIBUTE}="10">
        <li id="li1" ${MARKDOWN_LINE_START_ATTRIBUTE}="3" ${MARKDOWN_LINE_END_ATTRIBUTE}="5">First</li>
        <li id="li2" ${MARKDOWN_LINE_START_ATTRIBUTE}="6" ${MARKDOWN_LINE_END_ATTRIBUTE}="8">Second</li>
      </ul>
    `
    const matched = findSourceLineBlocks(root, { startLine: 4, endLine: 4 })
    expect(matched.map(el => el.id)).toEqual(['li1'])
  })
})

describe('scrollElementIntoViewWithClearance', () => {
  it('skips 1px overflow wrappers, crosses ShadowRoot boundaries, and applies clearancePx', () => {
    const outer = document.createElement('div')
    outer.style.overflowY = 'auto'
    outer.scrollTop = 100
    Object.defineProperty(outer, 'scrollHeight', { value: 1000, configurable: true })
    Object.defineProperty(outer, 'clientHeight', { value: 300, configurable: true })
    outer.getBoundingClientRect = () => new DOMRect(0, 50, 400, 300)

    const onePxWrapper = document.createElement('div')
    onePxWrapper.style.overflowY = 'auto'
    Object.defineProperty(onePxWrapper, 'scrollHeight', { value: 301, configurable: true })
    Object.defineProperty(onePxWrapper, 'clientHeight', { value: 300, configurable: true })
    outer.appendChild(onePxWrapper)

    const host = document.createElement('div')
    onePxWrapper.appendChild(host)
    const shadow = host.attachShadow({ mode: 'open' })
    const target = document.createElement('div')
    target.getBoundingClientRect = () => new DOMRect(0, 450, 200, 20)
    shadow.appendChild(target)

    document.body.appendChild(outer)
    try {
      scrollElementIntoViewWithClearance(target, 48)
      // 100 + (450 - 50) - 48 = 452
      expect(outer.scrollTop).toBe(452)
      expect(onePxWrapper.scrollTop).toBe(0)
    }
    finally {
      outer.remove()
    }
  })
})

describe('openAncestorDetails', () => {
  it('opens closed ancestor <details> while leaving already-open or direct-<summary> enclosures unchanged', () => {
    const outer = document.createElement('details')
    const outerSummary = document.createElement('summary')
    outerSummary.textContent = 'Outer'
    const inner = document.createElement('details')
    const innerSummary = document.createElement('summary')
    const summarySpan = document.createElement('span')
    summarySpan.textContent = 'Inner'
    innerSummary.appendChild(summarySpan)
    const bodyTarget = document.createElement('p')
    bodyTarget.textContent = 'Hidden'
    inner.append(innerSummary, bodyTarget)
    outer.append(outerSummary, inner)

    // Target inside `inner`'s direct `<summary>` opens `outer` (which hid `inner`) but keeps `inner` closed.
    expect(openAncestorDetails(summarySpan)).toBe(true)
    expect(outer.open).toBe(true)
    expect(inner.open).toBe(false)

    // Second call on the same summary target makes no further changes.
    expect(openAncestorDetails(summarySpan)).toBe(false)

    // Target inside `inner`'s body opens `inner`.
    expect(openAncestorDetails(bodyTarget)).toBe(true)
    expect(inner.open).toBe(true)
    expect(openAncestorDetails(bodyTarget)).toBe(false)
  })
})

describe('isHiddenByClosedDetails', () => {
  it('returns true for body descendants of a closed details and false for its direct summary or open details', () => {
    const details = document.createElement('details')
    const summary = document.createElement('summary')
    const summaryHeading = document.createElement('h2')
    summary.appendChild(summaryHeading)
    const bodyHeading = document.createElement('h2')
    details.append(summary, bodyHeading)

    expect(isHiddenByClosedDetails(summaryHeading)).toBe(false)
    expect(isHiddenByClosedDetails(bodyHeading)).toBe(true)

    details.open = true
    expect(isHiddenByClosedDetails(bodyHeading)).toBe(false)
  })
})

describe('findScrollContainerAncestor', () => {
  it('prefers an overflowing vertical ancestor over an inner non-overflowing box and falls back to the potential container', () => {
    const outer = document.createElement('div')
    outer.style.overflowY = 'auto'
    Object.defineProperty(outer, 'scrollHeight', { value: 900, configurable: true })
    Object.defineProperty(outer, 'clientHeight', { value: 300, configurable: true })

    const inner = document.createElement('div')
    inner.style.overflowY = 'auto'
    Object.defineProperty(inner, 'scrollHeight', { value: 300, configurable: true })
    Object.defineProperty(inner, 'clientHeight', { value: 300, configurable: true })

    const leaf = document.createElement('div')
    inner.appendChild(leaf)
    outer.appendChild(inner)
    document.body.appendChild(outer)
    try {
      expect(findScrollContainerAncestor(leaf)).toBe(outer)

      // When outer is no longer overflowing, falls back to the nearest potential vertical container (`inner`).
      Object.defineProperty(outer, 'scrollHeight', { value: 300, configurable: true })
      expect(findScrollContainerAncestor(leaf)).toBe(inner)
    }
    finally {
      outer.remove()
    }
  })
})

describe('activateMarkdownAnchorTarget', () => {
  it('clears prior anchor and line highlights across docRoots, stamps the target, invokes beforeScroll before scrolling, and scrolls with clearance', () => {
    const scroller = document.createElement('div')
    scroller.style.overflowY = 'auto'
    scroller.scrollTop = 50
    Object.defineProperty(scroller, 'scrollHeight', { value: 1200, configurable: true })
    Object.defineProperty(scroller, 'clientHeight', { value: 400, configurable: true })
    scroller.getBoundingClientRect = () => new DOMRect(0, 0, 600, 400)

    const doc1 = document.createElement('div')
    doc1.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    const staleAnchor = document.createElement('h1')
    staleAnchor.setAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE, '')
    const staleLine = document.createElement('p')
    staleLine.setAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE, '')
    doc1.append(staleAnchor, staleLine)

    const doc2 = document.createElement('div')
    doc2.setAttribute(MARKDOWN_DOCUMENT_ATTRIBUTE, '')
    const target = document.createElement('h2')
    target.getBoundingClientRect = () => new DOMRect(0, 348, 400, 28)
    doc2.appendChild(target)

    scroller.append(doc1, doc2)
    document.body.appendChild(scroller)

    const events: string[] = []
    try {
      activateMarkdownAnchorTarget(target, {
        docRoots: [doc1, doc2],
        clearancePx: 48,
        beforeScroll: () => {
          events.push(`before:${scroller.scrollTop}:${target.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)}`)
        },
      })
      events.push(`after:${scroller.scrollTop}`)

      expect(staleAnchor.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(false)
      expect(staleLine.hasAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE)).toBe(false)
      expect(target.hasAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)).toBe(true)
      expect(events).toEqual(['before:50:true', 'after:350'])
    }
    finally {
      scroller.remove()
    }
  })
})
