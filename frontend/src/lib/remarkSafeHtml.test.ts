import { describe, expect, it } from 'vitest'
import { FRAGMENT_LINK_ATTRIBUTE, MARKDOWN_ANCHOR_ATTRIBUTE, MARKDOWN_LINE_END_ATTRIBUTE, MARKDOWN_LINE_START_ATTRIBUTE } from '~/lib/linkFragments'
import { LOCAL_IMAGE_ALT_ATTRIBUTE, LOCAL_IMAGE_ATTRIBUTE, LOCAL_IMAGE_HEIGHT_ATTRIBUTE, LOCAL_IMAGE_WIDTH_ATTRIBUTE, LOCAL_LINK_ATTRIBUTE } from '~/lib/localLinks'
import { renderPlainOrSource } from '~/lib/markdownProcessor'
import { BLOCKED_IMAGE_CHIP_TEXT } from '~/lib/rehypeBlockRemoteImages'
import { UNTRUSTED_LINK_ATTRIBUTE } from '~/lib/untrustedLinkAttribute'
import { expectHtmlDoc } from '~/test-support/markdownTestHelpers'

function render(md: string, opts?: { sourceLines?: boolean, artifactBlocks?: boolean }) {
  return expectHtmlDoc(renderPlainOrSource(md, opts))
}

describe('remarkSafeHtml', () => {
  it('renders void breaks (<br>, <wbr>) in prose, GFM tables, and standalone lines', () => {
    expect(render('Line 1<br>Line 2<br/>Line 3<br />Line 4'))
      .toBe('<p>Line 1<br>Line 2<br>Line 3<br>Line 4</p>')
    expect(render('super<wbr>long<wbr/>word'))
      .toBe('<p>super<wbr>long<wbr>word</p>')
    expect(render('| Col |\n| --- |\n| First<br>Second |'))
      .toContain('<td>First<br>Second</td>')
    expect(render('First\n\n<br>\n\nSecond'))
      .toBe('<p>First</p>\n<br>\n<p>Second</p>')
    // Attributes on <br> and <wbr> are dropped.
    expect(render('a<br class="x" onclick="alert(1)" style="color:red">b'))
      .toBe('<p>a<br>b</p>')
  })

  it('renders block <hr> while keeping inline mentions of <hr> literal', () => {
    expect(render('Above\n\n<hr>\n\nBelow'))
      .toBe('<p>Above</p>\n<hr>\n<p>Below</p>')
    expect(render('Above\n\n<hr class="x" onclick="alert(1)" />\n\nBelow'))
      .toBe('<p>Above</p>\n<hr>\n<p>Below</p>')
    expect(render('<hr>\nNext **paragraph**'))
      .toBe('<hr>\n<p>Next <strong>paragraph</strong></p>')
    expect(render('Use <hr> to separate sections.'))
      .toBe('<p>Use &#x3C;hr> to separate sections.</p>')
  })

  it('renders Tier 1 inline formatting tags and preserves nested Markdown', () => {
    const html = render([
      '<b>b</b> <strong>s</strong> <i>i</i> <em>e</em> <u>u</u> <s>st</s>',
      '<del>d</del> <ins>in</ins> <mark>m</mark> H<sub>2</sub>O x<sup>2</sup>',
      '<small>sm</small> <kbd>Cmd</kbd>+<kbd>K</kbd> <code>c</code> <samp>sa</samp>',
      '<var>v</var> <q>q</q> <cite>ci</cite> <dfn>df</dfn> <span>sp</span>',
      '<bdi>bi</bdi> <bdo dir="rtl">bo</bdo>',
      '<ruby>漢<rp>(</rp><rt>かん</rt><rp>)</rp></ruby>',
      '<mark>**bold** `code`</mark>',
    ].join(' '))

    for (const expected of [
      '<b>b</b>',
      '<strong>s</strong>',
      '<i>i</i>',
      '<em>e</em>',
      '<u>u</u>',
      '<s>st</s>',
      '<del>d</del>',
      '<ins>in</ins>',
      '<mark>m</mark>',
      'H<sub>2</sub>O',
      'x<sup>2</sup>',
      '<small>sm</small>',
      '<kbd>Cmd</kbd>+<kbd>K</kbd>',
      '<code>c</code>',
      '<samp>sa</samp>',
      '<var>v</var>',
      '<q>q</q>',
      '<cite>ci</cite>',
      '<dfn>df</dfn>',
      '<span>sp</span>',
      '<bdi>bi</bdi>',
      '<bdo dir="rtl">bo</bdo>',
      '<ruby>漢<rp>(</rp><rt>かん</rt><rp>)</rp></ruby>',
      '<mark><strong>bold</strong> <code>code</code></mark>',
    ]) {
      expect(html).toContain(expected)
    }

    // Stray ruby children outside <ruby> stay literal.
    expect(render('<rt>orphan</rt><rp>(</rp>'))
      .toContain('&#x3C;rt>orphan&#x3C;/rt>&#x3C;rp>(&#x3C;/rp>')
  })

  it('renders Tier 2 structural blocks, <center>, alignment, lists, <dl>, <figure>, and <pre>', () => {
    const aligned = render([
      '<div align="center" onclick="alert(1)" style="color:red">',
      '  <h2 align="center">Title</h2>',
      '  <p align="right">Right **text**</p>',
      '</div>',
      '',
      '<center>Centered **content**</center>',
    ].join('\n'))
    expect(aligned).toContain('<div align="center">')
    expect(aligned).toContain(`<h2 align="center" ${MARKDOWN_ANCHOR_ATTRIBUTE}="title">Title</h2>`)
    expect(aligned).toContain('<p align="right">Right <strong>text</strong></p>')
    expect(aligned).toContain('<div align="center"><p>Centered <strong>content</strong></p></div>')
    expect(aligned).not.toContain('<center')
    expect(aligned).not.toMatch(/onclick|style=/i)

    // Invalid align / dir values are stripped.
    expect(render('<div align="justify" dir="sideways">Safe</div>'))
      .toBe('<div><p>Safe</p></div>')

    // Definition lists, figures, and ordered lists with validated attributes.
    const structured = render([
      '<dl>',
      '  <dt>Term</dt>',
      '  <dd>Definition with **bold**.</dd>',
      '</dl>',
      '',
      '<figure align="center">',
      '  <img src="./arch.png" width="320" alt="Arch">',
      '  <figcaption>Figure **1**</figcaption>',
      '</figure>',
      '',
      '<ol start="3" reversed type="a">',
      '  <li value="5">Five</li>',
      '</ol>',
    ].join('\n'))
    expect(structured).toContain('<dl><dt>Term</dt><dd><p>Definition with <strong>bold</strong>.</p></dd></dl>')
    expect(structured).toContain('<figure align="center">')
    expect(structured).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./arch.png"`)
    expect(structured).toContain(`${LOCAL_IMAGE_WIDTH_ATTRIBUTE}="320"`)
    expect(structured).toContain('<figcaption><p>Figure <strong>1</strong></p></figcaption>')
    expect(structured).toContain('<ol start="3" reversed type="a"><li value="5"><p>Five</p></li></ol>')

    // `<pre>` keeps whitespace and Markdown markers verbatim, decodes entities, and allows safe inline tags.
    const preHtml = render([
      '<pre onclick="alert(1)">',
      '<code>const a = *1* &amp; &lt;script&gt;;</code><br>next',
      '<div>not a block</div>',
      '</pre>',
    ].join('\n'))
    expect(preHtml).toContain('<pre><code>const a = *1* &#x26; &#x3C;script>;</code><br>next\n&#x3C;div>not a block&#x3C;/div>\n</pre>')
    expect(preHtml).not.toContain('onclick')
    expect(preHtml).not.toContain('<script>')
  })

  it('renders HTML tables with capped colspan/rowspan and validated scope/align', () => {
    const table = render([
      '<table>',
      '  <caption align="center">Metrics</caption>',
      '  <thead>',
      '    <tr>',
      '      <th scope="col" colspan="2" align="center">Combined</th>',
      '      <th scope="invalid" colspan="999" rowspan="0">Clamped</th>',
      '    </tr>',
      '  </thead>',
      '  <tbody>',
      '    <tr>',
      '      <td rowspan="2">**Left**</td>',
      '      <td>A<br>B</td>',
      '      <td>C</td>',
      '    </tr>',
      '  </tbody>',
      '</table>',
    ].join('\n'))
    expect(table).toContain('<caption align="center">Metrics</caption>')
    expect(table).toContain('<th align="center" colspan="2" scope="col">Combined</th>')
    expect(table).toContain('<th>Clamped</th>')
    expect(table).toContain('<td rowspan="2"><strong>Left</strong></td>')
    expect(table).toContain('<td>A<br>B</td>')
    expect(table).not.toContain('colspan="999"')
    expect(table).not.toContain('rowspan="0"')
    expect(table).not.toContain('scope="invalid"')

    // Parent-restricted table/list/dl/figure children stay literal outside their parent container.
    expect(render('<td>Orphan cell</td>\n\n<li>Orphan item</li>\n\n<dt>Orphan dt</dt>'))
      .toContain('&#x3C;td>Orphan cell&#x3C;/td>')
  })

  it('routes raw <a> and <img> through link hardening and remote-image blocking', () => {
    const externalLink = render('<a href="https://example.com?a=1&amp;b=2" onclick="alert(1)" target="_self" title="spoof">Docs</a>')
    expect(externalLink).toContain('href="https://example.com?a=1&#x26;b=2"')
    expect(externalLink).toContain('target="_blank"')
    expect(externalLink).toContain('rel="noopener noreferrer nofollow"')
    expect(externalLink).toContain(`${UNTRUSTED_LINK_ATTRIBUTE}=""`)
    expect(externalLink).not.toMatch(/onclick|title=|target="_self"/i)

    const localLink = render('<a href="./src/app.ts"><code>app.ts</code></a>')
    expect(localLink).toContain(`<span ${LOCAL_LINK_ATTRIBUTE}="./src/app.ts"><code>app.ts</code></span>`)
    expect(localLink).not.toContain('<a')

    const fragmentLink = render('<a href="#intro">Intro</a>')
    expect(fragmentLink).toContain(`<span ${FRAGMENT_LINK_ATTRIBUTE}="#intro">Intro</span>`)

    const jsLink = render('<a href="&#106;avascript:alert(1)">Click</a>')
    expect(jsLink).not.toContain('<a')
    expect(jsLink).not.toContain('javascript:')
    expect(jsLink).toContain('Click')

    // Nested `<a>` is forbidden and never creates a nested anchor element.
    const nestedLink = render('<a href="https://outer.example">outer <a href="https://inner.example">inner</a></a>')
    expect(nestedLink).toContain('href="https://outer.example"')
    expect(nestedLink).not.toContain('<a href="https://inner.example"')
    expect(nestedLink).toContain('&#x3C;a href="https://inner.example">inner')

    // Remote `<img>` is blocked through `rehypeBlockRemoteImages`.
    const remoteImg = render('<img src="https://evil.example/p.png" alt="Leak" onerror="alert(1)" width="200">')
    expect(remoteImg).not.toContain('<img')
    expect(remoteImg).not.toContain('src=')
    expect(remoteImg).not.toContain('onerror')
    expect(remoteImg).toContain(BLOCKED_IMAGE_CHIP_TEXT)
    expect(remoteImg).toContain('>Leak<')

    // Local `<img>` becomes a local-image placeholder with capped width/height.
    const localImg = render('<img src="./shot.png" alt="Shot &amp; demo" width="320px" height="180" style="width:9999px">')
    expect(localImg).not.toContain('<img')
    expect(localImg).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./shot.png"`)
    expect(localImg).toContain(`${LOCAL_IMAGE_ALT_ATTRIBUTE}="Shot &#x26; demo"`)
    expect(localImg).toContain(`${LOCAL_IMAGE_WIDTH_ATTRIBUTE}="320"`)
    expect(localImg).toContain(`${LOCAL_IMAGE_HEIGHT_ATTRIBUTE}="180"`)
    expect(localImg).not.toContain('9999')

    // Out-of-range dimensions are dropped.
    const hugeImg = render('<img src="./shot.png" width="99999" height="0">')
    expect(hugeImg).not.toContain(LOCAL_IMAGE_WIDTH_ATTRIBUTE)
    expect(hugeImg).not.toContain(LOCAL_IMAGE_HEIGHT_ATTRIBUTE)

    // Inline `data:` image keeps validated dimensions and strips event handlers.
    const dataImg = render('<img src="data:image/png;base64,iVBORw0KGgo=" alt="Inline" width="120" onerror="alert(1)">')
    expect(dataImg).toContain('<img src="data:image/png;base64,iVBORw0KGgo=" alt="Inline" width="120">')
    expect(dataImg).not.toContain('onerror')

    // Standalone README header pattern: `<p align="center"><a href="..."><img ...></a></p>`.
    const readmeHeader = render([
      '<p align="center">',
      '  <a href="https://example.com">',
      '    <img src="./logo.png" width="200" alt="Logo">',
      '  </a>',
      '</p>',
    ].join('\n'))
    expect(readmeHeader).toContain('<p align="center"><a href="https://example.com"')
    expect(readmeHeader).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="./logo.png"`)
    expect(readmeHeader).toContain(`${LOCAL_IMAGE_WIDTH_ATTRIBUTE}="200"`)
    // Must not nest `<p>` inside `<p>`.
    expect(readmeHeader).not.toContain('<p align="center"><p>')

    // Bare `<img>` and `<a>` without src/href stay literal prose.
    expect(render('Use <img> and <a>tags</a> in HTML.'))
      .toBe('<p>Use &#x3C;img> and &#x3C;a>tags&#x3C;/a> in HTML.</p>')
  })

  it('keeps HTML comments, unclosed/streaming tags, self-closing non-void tags, and disallowed tags as literal text', () => {
    expect(render('<!-- hidden? <b>no</b> -->\n\nVisible'))
      .toContain('&#x3C;!-- hidden? &#x3C;b>no&#x3C;/b> -->')
    expect(render('Inline <!-- comment <i>x</i> --> text'))
      .toContain('&#x3C;!-- comment &#x3C;i>x&#x3C;/i> -->')

    // Streaming unclosed tags stay literal until closed.
    expect(render('Streaming <b>bold without close')).toBe('<p>Streaming &#x3C;b>bold without close</p>')
    expect(render('<div align="center">\nUnclosed **block**'))
      .toContain('&#x3C;div align="center">')

    // Self-closing non-void tags stay literal.
    const selfClosing = render('<div/> <b/> <a href="https://example.com"/>')
    expect(selfClosing).toBe('&#x3C;div/> &#x3C;b/> &#x3C;a href="https://example.com"/>')
    expect(selfClosing).not.toMatch(/<(?:div|b|a)\b/i)

    // Mismatched nesting unwinds unclosed inner tag instead of losing text.
    expect(render('<b><i>text</b></i>'))
      .toBe('<p><b>&#x3C;i>text</b>&#x3C;/i></p>')

    // Disallowed tags stay escaped even when matched or nested inside allowed blocks.
    const hostile = render([
      '<div>',
      '<script>alert(1)</script>',
      '<iframe src="https://evil.example"></iframe>',
      '<style>body{display:none}</style>',
      '<svg><image href="https://evil.example/a.png"/></svg>',
      '<form action="https://evil.example"><input name="x"></form>',
      '</div>',
    ].join('\n'))
    expect(hostile).not.toMatch(/<(?:script|iframe|style|svg|image|form|input)\b/i)
    expect(hostile).toContain('&#x3C;script>alert(1)&#x3C;/script>')
    expect(hostile).toContain('&#x3C;iframe')
  })

  it('ignores tags inside code fences and inline code spans, caps nesting depth, and preserves source lines', () => {
    const codeHtml = render([
      '<div>',
      'Inline `</div>` and `<br>`.',
      '```html',
      '</div><hr><b>raw</b>',
      '```',
      '</div>',
    ].join('\n'))
    expect(codeHtml).toContain('<div>')
    expect(codeHtml).toContain('<code>&#x3C;/div></code>')
    expect(codeHtml).toContain('<code>&#x3C;br></code>')
    expect(codeHtml).toContain('&#x3C;/div>&#x3C;hr>&#x3C;b>raw&#x3C;/b>')

    const deep = `${'<div>\n'.repeat(40)}leaf\n${'</div>\n'.repeat(40)}`
    const deepHtml = render(deep)
    expect(deepHtml).toContain('<div>')
    expect(deepHtml).toContain('leaf')

    const withLines = render('Intro\n\n<hr>\n\n<dl>\n  <dt>A</dt>\n  <dd>B</dd>\n</dl>', { sourceLines: true })
    expect(withLines).toContain(`<hr ${MARKDOWN_LINE_START_ATTRIBUTE}="3" ${MARKDOWN_LINE_END_ATTRIBUTE}="3">`)
    expect(withLines).toContain(`<dl ${MARKDOWN_LINE_START_ATTRIBUTE}="5" ${MARKDOWN_LINE_END_ATTRIBUTE}="8">`)
  })

  it('handles attribute quoting, duplicate first-wins, entity decoding boundaries, and numeric bounds', () => {
    // Single-quoted, unquoted, uppercase, multi-line attributes, and first-wins duplicates.
    const quoted = render('<A HREF=\'https://first.example\' href="javascript:alert(1)">First</A>')
    expect(quoted).toContain('href="https://first.example"')
    expect(quoted).toContain('target="_blank"')

    const firstWinsBad = render('<a href="javascript:alert(1)" href="https://second.example">Blocked</a>')
    expect(firstWinsBad).not.toContain('<a')
    expect(firstWinsBad).not.toContain('second.example')
    expect(firstWinsBad).toContain('Blocked')

    const unquotedImg = render('<img src=shot.png width=1 height=4096 />')
    expect(unquotedImg).toContain(`${LOCAL_IMAGE_ATTRIBUTE}="shot.png"`)
    expect(unquotedImg).toContain(`${LOCAL_IMAGE_WIDTH_ATTRIBUTE}="1"`)
    expect(unquotedImg).toContain(`${LOCAL_IMAGE_HEIGHT_ATTRIBUTE}="4096"`)

    // Out-of-range numeric boundaries (`0`, negative, `> 4096`, `> 100`, `> 1_000_000`) are dropped.
    const outOfRange = render([
      '<img src="./shot.png" width="4097" height="-10">',
      '',
      '<table><tr><th colspan="100" rowspan="1">Max</th><td colspan="101" rowspan="-1">Over</td></tr></table>',
      '',
      '<ol start="1000000" type="I"><li value="-1000000">Edge</li></ol>',
      '<ol start="1000001" type="z"><li value="1000001">Drop</li></ol>',
    ].join('\n'))
    expect(outOfRange).not.toContain(LOCAL_IMAGE_WIDTH_ATTRIBUTE)
    expect(outOfRange).not.toContain(LOCAL_IMAGE_HEIGHT_ATTRIBUTE)
    expect(outOfRange).toContain('<th colspan="100" rowspan="1">Max</th>')
    expect(outOfRange).toContain('<td>Over</td>')
    expect(outOfRange).toContain('<ol start="1000000" type="I"><li value="-1000000"><p>Edge</p></li></ol>')
    expect(outOfRange).toContain('<ol><li><p>Drop</p></li></ol>')

    // Empty / whitespace-only `src` and `href` stay literal text.
    expect(render('<img src=""> <img src="   "> <a href="">empty</a> <a href="  ">space</a>'))
      .toBe('<p>&#x3C;img src=""> &#x3C;img src="   "> &#x3C;a href="">empty&#x3C;/a> &#x3C;a href="  ">space&#x3C;/a></p>')

    // Invalid surrogate/zero/huge numeric entities become U+FFFD, unknown named entities stay verbatim.
    const entities = render('<img src="./shot.png" alt="A&#0;B&#xD800;C&#x110000;D&notreal;E&#x26;F">')
    expect(entities).toContain(`${LOCAL_IMAGE_ALT_ATTRIBUTE}="A\uFFFDB\uFFFDC\uFFFDD&#x26;notreal;E&#x26;F"`)

    // Unterminated quote makes the tag malformed and literal.
    expect(render('<div align="center>bad</div>')).toContain('&#x3C;div align="center>bad&#x3C;/div>')
  })

  it('composes safely with <details>, blank-line blocks, Type-7 spacing, unclosed comments, and Markdown links', () => {
    const withDetails = render([
      '<div align="center">',
      '<details>',
      '<summary>Press <kbd>K</kbd><br>now</summary>',
      '<div align="right">Inner **body**</div>',
      '</details>',
      '</div>',
    ].join('\n'))
    expect(withDetails).toContain('<div align="center">')
    expect(withDetails).toContain('<summary>Press <kbd>K</kbd><br>now</summary>')
    expect(withDetails).toContain('<div align="right"><p>Inner <strong>body</strong></p></div>')

    // Blank-line separated block HTML wraps Markdown blocks directly.
    const blankLines = render('<div align="center">\n\n## Section\n\n- item\n\n</div>')
    expect(blankLines).toContain(`<div align="center"><h2 ${MARKDOWN_ANCHOR_ATTRIBUTE}="section">Section</h2><ul>\n<li>item</li>\n</ul></div>`)

    // Type-7 inline block preserves spacing between text and nested inline tag.
    const type7 = render('<b>\nhello <i>world</i>\n</b>')
    expect(type7).toBe('<p><b>hello <i>world</i>\n</b></p>')

    // Unclosed HTML comment keeps tags inside it literal.
    expect(render('<!-- unclosed <b>not bold</b>')).toContain('&#x3C;!-- unclosed &#x3C;b>not bold&#x3C;/b>')

    // Unclosed outer block unwinds while preserving closed inner block.
    const partial = render('<div>\n<p align="center">Inner</p>')
    expect(partial).toContain('&#x3C;div>')
    expect(partial).toContain('<p align="center">Inner</p>')

    // Inline formatting works inside a Markdown link while nested `<a>` stays literal.
    const inMdLink = render('[<kbd>K</kbd> <a href="https://inner.example">nope</a>](https://outer.example)')
    expect(inMdLink).toContain('href="https://outer.example"')
    expect(inMdLink).toContain('<kbd>K</kbd>')
    expect(inMdLink).not.toContain('<a href="https://inner.example"')
    expect(inMdLink).toContain('&#x3C;a href="https://inner.example">nope&#x3C;/a>')
  })
})
