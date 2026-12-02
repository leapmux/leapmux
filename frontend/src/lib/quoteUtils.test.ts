import { afterEach, describe, expect, it, vi } from 'vitest'
import { createComposedSelectionStub, mountPierreShadow } from '~/test-support/shadowDomQueries'
import {
  extractLineRange,
  extractSelectionMarkdown,
  formatChatQuote,
  formatFileMention,
  formatFileQuote,
  nodeToMarkdown,
} from './quoteUtils'
import { selectionTextInContainer } from './shadowDomSelection'

/** Helper: parse an HTML string into a DocumentFragment for nodeToMarkdown tests. */
function html(str: string): DocumentFragment {
  const template = document.createElement('template')
  template.innerHTML = str
  return template.content
}

describe('formatFileQuote', () => {
  it('formats single-line selection with @mention and (Line N)', () => {
    expect(formatFileQuote('src/main.ts', 10, 10, 'const x = 1')).toBe(
      'From @src/main.ts (Line 10):\n\n> ```\n> const x = 1\n> ```',
    )
  })

  it('formats multi-line selection with @mention and (Line N-M)', () => {
    expect(formatFileQuote('src/main.ts', 10, 12, 'line1\nline2\nline3')).toBe(
      'From @src/main.ts (Line 10-12):\n\n> ```\n> line1\n> line2\n> line3\n> ```',
    )
  })

  it('preserves empty lines in selected text', () => {
    expect(formatFileQuote('test.ts', 1, 3, 'a\n\nb')).toBe(
      'From @test.ts (Line 1-3):\n\n> ```\n> a\n> \n> b\n> ```',
    )
  })
})

describe('formatChatQuote', () => {
  it('wraps single-line text as blockquote', () => {
    expect(formatChatQuote('hello')).toBe('> hello\n\n')
  })

  it('wraps multi-line text as blockquote', () => {
    expect(formatChatQuote('hello\nworld')).toBe('> hello\n> world\n\n')
  })

  it('handles empty lines', () => {
    expect(formatChatQuote('a\n\nb')).toBe('> a\n> \n> b\n\n')
  })
})

describe('formatFileMention', () => {
  it('prefixes path with @', () => {
    expect(formatFileMention('src/main.ts')).toBe('@src/main.ts')
  })

  it('works with simple filename', () => {
    expect(formatFileMention('package.json')).toBe('@package.json')
  })
})

describe('nodeToMarkdown', () => {
  it('returns plain text from a text node', () => {
    expect(nodeToMarkdown(html('hello world'))).toBe('hello world')
  })

  it('converts <strong> to **bold**', () => {
    expect(nodeToMarkdown(html('<strong>bold</strong>'))).toBe('**bold**')
  })

  it('converts <b> to **bold**', () => {
    expect(nodeToMarkdown(html('<b>bold</b>'))).toBe('**bold**')
  })

  it('converts <em> to *italic*', () => {
    expect(nodeToMarkdown(html('<em>italic</em>'))).toBe('*italic*')
  })

  it('converts <i> to *italic*', () => {
    expect(nodeToMarkdown(html('<i>italic</i>'))).toBe('*italic*')
  })

  it('converts inline <code> to backticks', () => {
    expect(nodeToMarkdown(html('<code>foo()</code>'))).toBe('`foo()`')
  })

  it('converts <del> / <s> to ~~strikethrough~~', () => {
    expect(nodeToMarkdown(html('<del>removed</del>'))).toBe('~~removed~~')
    expect(nodeToMarkdown(html('<s>removed</s>'))).toBe('~~removed~~')
  })

  it('converts <a> to [text](href)', () => {
    expect(nodeToMarkdown(html('<a href="https://example.com">link</a>')))
      .toBe('[link](https://example.com)')
  })

  it('converts local link spans to [text](href)', () => {
    expect(nodeToMarkdown(html('<span data-local-link="./src/app.ts" role="button"><code>app.ts</code></span>')))
      .toBe('[`app.ts`](./src/app.ts)')
  })

  it('ignores prepended decorative link icon svgs inside anchors and local link spans', () => {
    expect(nodeToMarkdown(html(
      '<a href="https://example.com"><svg class="markdown-link-icon" aria-hidden="true"><path d="M0 0"></path></svg>docs</a>',
    ))).toBe('[docs](https://example.com)')
    expect(nodeToMarkdown(html(
      '<span data-local-link="./src/app.ts"><svg class="markdown-link-icon" aria-hidden="true"><path d="M0 0"></path></svg><code>app.ts</code></span>',
    ))).toBe('[`app.ts`](./src/app.ts)')
  })

  it('converts local image spans (hydrated and fallback) to ![alt](src)', () => {
    expect(nodeToMarkdown(html(
      '<span class="local-markdown-image" data-local-image="./img/chart.png" data-local-image-alt="Chart"><img src="blob:https://app/1" alt="Chart"></span>',
    ))).toBe('![Chart](./img/chart.png)')
    expect(nodeToMarkdown(html(
      '<span class="local-markdown-image" data-local-image="./img/missing.png" data-local-image-alt="Missing"><span class="local-markdown-image-fallback">Missing</span><span class="local-markdown-image-error">(Not found)</span></span>',
    ))).toBe('![Missing](./img/missing.png)')
  })

  it('handles <a> without href', () => {
    expect(nodeToMarkdown(html('<a>text</a>'))).toBe('text')
  })

  it('converts <br> to newline', () => {
    expect(nodeToMarkdown(html('a<br>b'))).toBe('a\nb')
  })

  it('converts <p> to paragraph with trailing double newline', () => {
    expect(nodeToMarkdown(html('<p>first</p><p>second</p>')))
      .toBe('first\n\nsecond\n\n')
  })

  it('converts headings to # prefixed lines', () => {
    expect(nodeToMarkdown(html('<h1>Title</h1>'))).toBe('# Title\n\n')
    expect(nodeToMarkdown(html('<h2>Sub</h2>'))).toBe('## Sub\n\n')
    expect(nodeToMarkdown(html('<h3>H3</h3>'))).toBe('### H3\n\n')
  })

  it('converts <hr> to ---', () => {
    expect(nodeToMarkdown(html('<hr>'))).toBe('\n---\n')
  })

  it('converts unordered list', () => {
    expect(nodeToMarkdown(html('<ul><li>a</li><li>b</li></ul>')))
      .toBe('- a\n- b\n\n')
  })

  it('converts ordered list', () => {
    expect(nodeToMarkdown(html('<ol><li>first</li><li>second</li></ol>')))
      .toBe('1. first\n2. second\n\n')
  })

  it('converts <pre><code> to fenced code block', () => {
    expect(nodeToMarkdown(html('<pre><code>x = 1</code></pre>')))
      .toBe('\n```\nx = 1\n```\n')
  })

  it('extracts language from code class in <pre>', () => {
    expect(nodeToMarkdown(html('<pre><code class="language-ts">const x = 1</code></pre>')))
      .toBe('\n```ts\nconst x = 1\n```\n')
  })

  it('converts <blockquote> to > prefixed lines', () => {
    expect(nodeToMarkdown(html('<blockquote><p>quoted text</p></blockquote>')))
      .toBe('> quoted text\n')
  })

  it('converts nested blockquote content', () => {
    expect(nodeToMarkdown(html('<blockquote><p>line 1</p><p>line 2</p></blockquote>')))
      .toBe('> line 1\n> \n> line 2\n')
  })

  it('handles nested inline formatting', () => {
    expect(nodeToMarkdown(html('<p>This is <strong>bold and <em>italic</em></strong> text</p>')))
      .toBe('This is **bold and *italic*** text\n\n')
  })

  it('converts <div> with trailing newline', () => {
    expect(nodeToMarkdown(html('<div>line</div>'))).toBe('line\n')
  })

  it('passes through unknown tags by rendering children', () => {
    expect(nodeToMarkdown(html('<span>inner</span>'))).toBe('inner')
  })

  it('converts blockquote containing a list', () => {
    expect(nodeToMarkdown(html('<blockquote><ul><li>a</li><li>b</li></ul></blockquote>')))
      .toBe('> - a\n> - b\n')
  })

  it('converts blockquote containing a code block', () => {
    expect(nodeToMarkdown(html('<blockquote><pre><code>x = 1</code></pre></blockquote>')))
      .toBe('> \n> ```\n> x = 1\n> ```\n')
  })

  it('converts nested blockquotes', () => {
    expect(nodeToMarkdown(html('<blockquote><blockquote><p>deep</p></blockquote></blockquote>')))
      .toBe('> > deep\n')
  })

  it('converts paragraph with inline code and bold mixed', () => {
    expect(nodeToMarkdown(html('<p>Use <code>foo()</code> with <strong>caution</strong></p>')))
      .toBe('Use `foo()` with **caution**\n\n')
  })

  it('converts list items with inline formatting', () => {
    expect(nodeToMarkdown(html('<ul><li><strong>bold</strong> item</li><li><em>italic</em> item</li></ul>')))
      .toBe('- **bold** item\n- *italic* item\n\n')
  })

  it('converts ordered list with code and links', () => {
    expect(nodeToMarkdown(html('<ol><li>Run <code>npm install</code></li><li>See <a href="https://example.com">docs</a></li></ol>')))
      .toBe('1. Run `npm install`\n2. See [docs](https://example.com)\n\n')
  })

  it('converts mixed paragraphs, code block, and list', () => {
    expect(nodeToMarkdown(html(
      '<p>Intro text</p>'
      + '<pre><code class="language-js">const x = 1</code></pre>'
      + '<ul><li>note 1</li><li>note 2</li></ul>',
    ))).toBe('Intro text\n\n\n```js\nconst x = 1\n```\n- note 1\n- note 2\n\n')
  })

  it('converts blockquote with paragraphs and a nested list', () => {
    expect(nodeToMarkdown(html(
      '<blockquote><p>Quote intro</p><ul><li>point A</li><li>point B</li></ul></blockquote>',
    ))).toBe('> Quote intro\n> \n> - point A\n> - point B\n')
  })

  it('skips style, svg, gutter, separator, and no-newline nodes inside Pierre fragments', () => {
    expect(nodeToMarkdown(html(
      '<style data-theme-css>.tok { color: red; }</style>'
      + '<svg><title>expand</title><path d="M0 0"></path></svg>'
      + '<code data-code>'
      + '<div data-gutter><div>1</div><div>2</div><div>3</div></div>'
      + '<div data-content>'
      + '<div data-line>const a = 1</div>'
      + '<div data-line>\n</div>'
      + '<div data-separator="line-info"><div data-separator-content>9 unmodified lines</div><div data-expand-button>Expand all</div></div>'
      + '<div data-line>const b = 2</div>'
      + '<div data-no-newline>No newline at end of file</div>'
      + '</div></code>',
    ))).toBe('const a = 1\n\nconst b = 2')

    expect(nodeToMarkdown(html(
      '<pre data-diff><code data-code>'
      + '<div data-gutter>1</div>'
      + '<div data-content><div data-line>alpha</div><div data-line>\n</div><div data-line>beta</div></div>'
      + '</code></pre>',
    ))).toBe('\n```\nalpha\n\nbeta\n```\n')
  })
})

describe('extractLineRange and extractSelectionMarkdown', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    document.body.innerHTML = ''
    window.getSelection()?.removeAllRanges()
  })

  const composedSelection = (sr: StaticRange): Selection => createComposedSelectionStub([sr])

  it('extracts line ranges across [data-content] endpoints and elision rows without leaking later lines', () => {
    const root = document.createElement('div')
    document.body.append(root)
    const { shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code>'
      + '<div data-gutter><div>9</div><div>…</div><div>120</div><div>…</div></div>'
      + '<div data-content>'
      + '<div data-line data-line-num="9">first</div>'
      + '<div data-line data-elision-row="true">...</div>'
      + '<div data-line data-line-num="120">later</div>'
      + '<div data-line data-elision-row="true">...</div>'
      + '</div></code></pre>',
    )
    const code = shadow.querySelector('[data-code]')!
    const content = shadow.querySelector('[data-content]')!

    // (0, 2) covers [line 9, elision] and must never leak line 120.
    expect(extractLineRange(composedSelection({
      startContainer: content,
      startOffset: 0,
      endContainer: content,
      endOffset: 2,
      collapsed: false,
    } as StaticRange), root)).toEqual({ startLine: 9, endLine: 9 })

    // (1, 2) covers only the elision row -> null.
    expect(extractLineRange(composedSelection({
      startContainer: content,
      startOffset: 1,
      endContainer: content,
      endOffset: 2,
      collapsed: false,
    } as StaticRange), root)).toBeNull()

    // (0, 4) covers [line 9, elision, line 120, elision] -> 9..120.
    expect(extractLineRange(composedSelection({
      startContainer: content,
      startOffset: 0,
      endContainer: content,
      endOffset: 4,
      collapsed: false,
    } as StaticRange), root)).toEqual({ startLine: 9, endLine: 120 })

    // endOffset = 0 on [data-content] -> null.
    expect(extractLineRange(composedSelection({
      startContainer: code,
      startOffset: 0,
      endContainer: content,
      endOffset: 0,
      collapsed: false,
    } as StaticRange), root)).toBeNull()

    // <code data-code> endpoints descend into [data-content].
    expect(extractLineRange(composedSelection({
      startContainer: code,
      startOffset: 0,
      endContainer: code,
      endOffset: 2,
      collapsed: false,
    } as StaticRange), root)).toEqual({ startLine: 9, endLine: 120 })
  })

  it('extracts file quote line range and text from numbered shadow lines', () => {
    const root = document.createElement('div')
    document.body.append(root)
    const { shadow } = mountPierreShadow(
      root,
      '<pre data-file><code data-code>'
      + '<div data-gutter><div>10</div><div>11</div><div>12</div></div>'
      + '<div data-content>'
      + '<div data-line data-line-num="10">line 10</div>'
      + '<div data-line data-line-num="11">\n</div>'
      + '<div data-line data-line-num="12">line 12</div>'
      + '</div></code></pre>',
    )
    const content = shadow.querySelector('[data-content]')!
    const sel = composedSelection({
      startContainer: content,
      startOffset: 0,
      endContainer: content,
      endOffset: 3,
      collapsed: false,
    } as StaticRange)

    const range = extractLineRange(sel, root)
    expect(range).toEqual({ startLine: 10, endLine: 12 })
    const text = selectionTextInContainer(sel, root)
    expect(formatFileQuote('file', range!.startLine, range!.endLine, text)).toBe(
      'From @file (Line 10-12):\n\n> ```\n> line 10\n> \n> line 12\n> ```',
    )
  })

  it('returns null from extractLineRange for mixed prose and ReadResultView selections', () => {
    const root = document.createElement('div')
    root.innerHTML = '<p>Summary prose</p><div id="read-slot"></div>'
    document.body.append(root)
    const { shadow } = mountPierreShadow(
      root.querySelector('#read-slot')!,
      '<pre data-file><code data-code><div data-content><div data-line data-line-num="10">code line</div></div></code></pre>',
    )
    const proseText = root.querySelector('p')!.firstChild as Text
    const codeText = shadow.querySelector('[data-line]')!.firstChild as Text
    const sel = composedSelection({
      startContainer: proseText,
      startOffset: 0,
      endContainer: codeText,
      endOffset: codeText.data.length,
      collapsed: false,
    } as StaticRange)

    expect(extractLineRange(sel, root)).toBeNull()
    expect(extractSelectionMarkdown(sel, root)).toBe('Summary prose\n\ncode line')
  })

  it('preserves enclosed diffs-container code and skips chrome in extractSelectionMarkdown', () => {
    const root = document.createElement('div')
    root.innerHTML = '<p>Before <strong>bold</strong></p><div id="diff-slot"></div><p>After</p>'
    document.body.append(root)
    mountPierreShadow(
      root.querySelector('#diff-slot')!,
      '<style data-theme-css>.x{color:red}</style>'
      + '<pre data-diff><code data-code>'
      + '<div data-gutter><div>1</div><div>2</div></div>'
      + '<div data-content>'
      + '<div data-line>const a = 1</div>'
      + '<div data-separator="line-info"><div data-separator-content>5 unmodified lines</div></div>'
      + '<div data-line>\n</div>'
      + '<div data-line>const b = 2</div>'
      + '<div data-no-newline>No newline at end of file</div>'
      + '</div></code></pre>',
    )
    const range = document.createRange()
    range.setStart(root.querySelector('p')!.firstChild!, 0)
    range.setEnd(root.querySelectorAll('p')[1]!.firstChild!, 5)
    const selection = window.getSelection()!
    selection.removeAllRanges()
    selection.addRange(range)

    expect(extractSelectionMarkdown(selection, root)).toBe(
      'Before **bold**\n\nconst a = 1\n\nconst b = 2\n\nAfter',
    )
  })

  it('ignores aria-hidden pre-paint diffs-container shadow roots during markdown and line-range extraction', () => {
    const root = document.createElement('div')
    root.innerHTML = '<div data-line-num="1"><div data-gutter=""><span>1</span></div><div data-plain-line="">first line</div></div>'
      + '<div data-line-num="2"><div data-gutter=""><span>2</span></div><div data-plain-line="">second line</div></div>'
    const { host } = mountPierreShadow(root, '<svg></svg><pre></pre>')
    host.setAttribute('aria-hidden', 'true')
    document.body.append(root)

    const range = document.createRange()
    range.selectNodeContents(root)
    const selection = window.getSelection()!
    selection.removeAllRanges()
    selection.addRange(range)

    expect(extractLineRange(selection, root)).toEqual({ startLine: 1, endLine: 2 })
    expect(extractSelectionMarkdown(selection, root)).toBe('first line\nsecond line')
  })
})
