import { describe, expect, it } from 'vitest'
import { sanitizePeleSvg } from './mermaidSanitize'
import { classifySiteDiagramHref, filterPeleCssValue, filterPeleStyle, sanitizePeleSvgForSite } from './mermaidSanitizeCore'

describe('filterPeleCssValue', () => {
  it('accepts safe Pele CSS values, var(--_*) / var(--pele-*), color-mix, and Unicode font names', () => {
    expect(filterPeleCssValue('var(--pele-surface, #f3f3f3)')).toBe('var(--pele-surface, #f3f3f3)')
    expect(filterPeleCssValue('var(--_fg)')).toBe('var(--_fg)')
    expect(filterPeleCssValue('color-mix(in oklab, var(--pele-accent) 20%, transparent)')).toBe(
      'color-mix(in oklab, var(--pele-accent) 20%, transparent)',
    )
    expect(filterPeleCssValue('var(--pele-font,"맑은 고딕", sans-serif)')).toBe(
      'var(--pele-font,"맑은 고딕", sans-serif)',
    )
    expect(filterPeleCssValue('calc(10px + 2px)')).toBe('calc(10px + 2px)')
    expect(filterPeleCssValue('calc(100% - (10px + 20px))')).toBe('calc(100% - (10px + 20px))')
  })

  it('rejects foreign custom properties, unsafe CSS functions, CSS escapes, unbalanced parens, and oversized values', () => {
    expect(filterPeleCssValue('var(--page-secret)')).toBeUndefined()
    expect(filterPeleCssValue('url(https://evil.test/x)')).toBeUndefined()
    expect(filterPeleCssValue('attr(data-x)')).toBeUndefined()
    expect(filterPeleCssValue('image(\'x.png\')')).toBeUndefined()
    expect(filterPeleCssValue('src(\'x\')')).toBeUndefined()
    expect(filterPeleCssValue('rgb(1, 2')).toBeUndefined()
    expect(filterPeleCssValue('\\75rl(x)')).toBeUndefined()
    expect(filterPeleCssValue('a'.repeat(2001))).toBeUndefined()
    expect(filterPeleCssValue('red;position:fixed')).toBeUndefined()
  })
})

describe('filterPeleStyle', () => {
  it('keeps Pele shape/text/root properties and private --_* custom properties while blocking --pele-series-* and disallowed declarations', () => {
    const raw = [
      'max-width:100%',
      'height:auto',
      '--_fg:var(--pele-fg,#1f1f1f)',
      '--_fm:var(--pele-font-mono,"맑은 고딕", monospace)',
      'font-family:var(--pele-font,"맑은 고딕", sans-serif)',
      '--pele-series-1:#ff0000',
      'stroke:var(--page-secret)',
      'fill:url(https://evil.test/x)',
      'background-image:image(\'x.png\')',
      'content:src(\'x\')',
      'position:fixed',
      'opacity:0.7',
    ].join(';')

    const clean = filterPeleStyle(raw)
    expect(clean).toContain('max-width:100%')
    expect(clean).toContain('height:auto')
    expect(clean).toContain('--_fg:var(--pele-fg,#1f1f1f)')
    expect(clean).toContain('--_fm:var(--pele-font-mono,"맑은 고딕", monospace)')
    expect(clean).toContain('font-family:var(--pele-font,"맑은 고딕", sans-serif)')
    expect(clean).toContain('opacity:0.7')
    expect(clean).not.toContain('--pele-series-1')
    expect(clean).not.toContain('--page-secret')
    expect(clean).not.toContain('url(')
    expect(clean).not.toContain('background-image')
    expect(clean).not.toContain('content:')
    expect(clean).not.toContain('position:')
  })
})

describe('sanitizePeleSvg', () => {
  it('preserves valid Pele SVG, nested architecture-beta pele-icon attributes, and Unicode font stacks', () => {
    const input = [
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 200 100" width="200" height="100" role="graphics-document document" aria-roledescription="architecture" style="max-width:100%;height:auto;--_fg:var(--pele-fg);--_fm:var(--pele-font-mono,&quot;맑은 고딕&quot;, monospace);font-family:var(--pele-font,&quot;맑은 고딕&quot;, sans-serif)">',
      '<g class="pele-node" transform="translate(10, 20)" opacity="0.7">',
      '<rect x="0" y="0" width="80" height="40" fill="var(--pele-surface)" stroke="var(--_fg)"/>',
      '<path d="M0,0 L10,10" stroke-opacity="0.8"/>',
      '<text x="40" y="20" xml:space="preserve"><tspan baseline-shift="super" text-decoration="underline">Hi &amp; bye</tspan></text>',
      '<svg class="pele-icon" data-icon="database" x="-12" y="12" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" preserveAspectRatio="xMidYMid meet"><circle cx="12" cy="12" r="6"/></svg>',
      '</g>',
      '</svg>',
    ].join('')

    const out = sanitizePeleSvg(input)
    expect(out).toContain('class="pele-icon"')
    expect(out).toContain('data-icon="database"')
    expect(out).toContain('x="-12"')
    expect(out).toContain('y="12"')
    expect(out).toContain('stroke="currentColor"')
    expect(out).toContain('stroke-width="2"')
    expect(out).toContain('stroke-linecap="round"')
    expect(out).toContain('stroke-linejoin="round"')
    expect(out).toContain('preserveAspectRatio="xMidYMid meet"')
    expect(out).toContain('baseline-shift="super"')
    expect(out).toContain('text-decoration="underline"')
    expect(out).toContain('opacity="0.7"')
    expect(out).toContain('stroke-opacity="0.8"')
    expect(out).toContain('xml:space="preserve"')
    expect(out).toContain('맑은 고딕')
    expect(out).toContain('Hi &amp; bye')
  })

  it('promotes root <title> to aria-label with 500-char limit and strips <title>, <desc>, id, aria-labelledby, and aria-describedby', () => {
    const promoted = sanitizePeleSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" aria-labelledby="t1" aria-describedby="d1"><title id="t1">  My Chart  </title><desc id="d1">Secret</desc><g id="g1"><title>Ignored Nested</title></g></svg>',
    )
    expect(promoted).toContain('aria-label="My Chart"')
    expect(promoted).not.toContain('<title')
    expect(promoted).not.toContain('<desc')
    expect(promoted).not.toContain('id=')
    expect(promoted).not.toContain('aria-labelledby')
    expect(promoted).not.toContain('aria-describedby')

    const longTitle = `  ${'A'.repeat(250)}&#x07;${'B'.repeat(350)}  `
    const truncated = sanitizePeleSvg(
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><title>${longTitle}</title></svg>`,
    )
    const match = /aria-label="([^"]*)"/.exec(truncated)
    expect(match?.[1]).toBe(`${'A'.repeat(250)}${'B'.repeat(250)}`)

    const existingLabel = sanitizePeleSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10" aria-label="Keep Me"><title>Do Not Overwrite</title></svg>',
    )
    expect(existingLabel).toContain('aria-label="Keep Me"')

    const nestedTitleOnly = sanitizePeleSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><g><title>Nested Only</title></g></svg>',
    )
    expect(nestedTitleOnly).not.toContain('aria-label')
    expect(nestedTitleOnly).not.toContain('<title')

    const multiLineTitle = sanitizePeleSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><title>Line 1\nLine 2\tEnd</title></svg>',
    )
    expect(multiLineTitle).toContain('aria-label="Line 1 Line 2 End"')

    const emojiBoundary = sanitizePeleSvg(
      `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><title>${'A'.repeat(499)}🚀</title></svg>`,
    )
    const emojiMatch = /aria-label="([^"]*)"/.exec(emojiBoundary)
    expect(emojiMatch?.[1]).toBe('A'.repeat(499))
    // No unpaired UTF-16 surrogate code units.
    expect(emojiMatch?.[1]).not.toMatch(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])|(?<![\uD800-\uDBFF])[\uDC00-\uDFFF]/)

    const forbiddenTextChars = sanitizePeleSvg(
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><text>hi&#x07;bye&#xFFFE;end</text></svg>',
    )
    expect(forbiddenTextChars).toContain('<text>hibyeend</text>')
  })

  it('converts verified external and local <a> links into <g data-diagram-*> and neutralizes every unsafe or forged link', () => {
    const input = [
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">',
      '<a href="https://example.com/docs" target="_blank" rel="noopener"><text x="1" y="1">ext-https</text></a>',
      '<a href="http://localhost:3000"><text x="1" y="2">ext-http</text></a>',
      '<a href="./src/app.ts:42"><text x="1" y="3">local-rel</text></a>',
      '<a href="C:/repo/app.ts"><text x="1" y="4">local-win</text></a>',
      '<a href="file:///repo/README.md"><text x="1" y="5">local-file</text></a>',
      '<a href="https://example.com/&#x07;bad"><text x="1" y="6">ctrl-char</text></a>',
      '<a href="javascript:alert(1)"><text x="1" y="7">js</text></a>',
      '<a href="mailto:a@b.com"><text x="1" y="8">mailto</text></a>',
      '<a href="tel:555-1234"><text x="1" y="9">tel</text></a>',
      '<a href="data:text/html,hi"><text x="1" y="10">data</text></a>',
      '<a href="x://evil.example/a"><text x="1" y="11">x-scheme</text></a>',
      '<a href="c:relative.txt"><text x="1" y="12">drive-rel</text></a>',
      '<a href="//evil.example/x"><text x="1" y="13">proto-rel</text></a>',
      '<a href="file://evil.example/share"><text x="1" y="14">remote-file</text></a>',
      '<a href="HTTPS://example.com"><text x="1" y="15">upper-http</text></a>',
      '<a xlink:href="https://example.com"><text x="1" y="16">xlink</text></a>',
      '<g data-href="https://evil.example"><text x="1" y="17">data-href</text></g>',
      '<g data-diagram-link="https://evil.example" data-diagram-local-link="/etc/passwd"><text x="1" y="18">forged</text></g>',
      '</svg>',
    ].join('')

    const out = sanitizePeleSvg(input)
    expect(out).not.toContain('<a')
    expect(out).not.toContain('href=')
    expect(out).not.toContain('xlink:href')
    expect(out).not.toContain('target=')
    expect(out).not.toContain('rel=')
    expect(out).not.toContain('data-href=')

    expect(out).toContain('<g data-diagram-link="https://example.com/docs"><text x="1" y="1">ext-https</text></g>')
    expect(out).toContain('<g data-diagram-link="http://localhost:3000"><text x="1" y="2">ext-http</text></g>')
    expect(out).toContain('<g data-diagram-local-link="./src/app.ts:42"><text x="1" y="3">local-rel</text></g>')
    expect(out).toContain('<g data-diagram-local-link="C:/repo/app.ts"><text x="1" y="4">local-win</text></g>')
    expect(out).toContain('<g data-diagram-local-link="file:///repo/README.md"><text x="1" y="5">local-file</text></g>')

    const inertCases: Array<[number, string]> = [
      [6, 'ctrl-char'],
      [7, 'js'],
      [8, 'mailto'],
      [9, 'tel'],
      [10, 'data'],
      [11, 'x-scheme'],
      [12, 'drive-rel'],
      [13, 'proto-rel'],
      [14, 'remote-file'],
      [15, 'upper-http'],
      [16, 'xlink'],
      [17, 'data-href'],
      [18, 'forged'],
    ]
    for (const [y, inertLabel] of inertCases) {
      expect(out, `expected plain <g> for ${inertLabel}`).toContain(`<g><text x="1" y="${y}">${inertLabel}</text></g>`)
    }
    expect(out).not.toContain('evil.example')
    expect(out).not.toContain('/etc/passwd')
    expect(out).not.toContain('javascript:')
    expect(out).not.toContain('mailto:')
    expect(out).not.toContain('tel:')
    expect(out).not.toContain('HTTPS://')
  })

  it('drops disallowed elements and dangerous attributes and unwraps url(#id) fallbacks', () => {
    const input = [
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" onload="alert(1)">',
      '<script>alert(1)</script>',
      '<style>body{display:none}</style>',
      '<image href="https://evil.test/x.png"/>',
      '<foreignObject><div>hi</div></foreignObject>',
      '<use href="#x"/>',
      '<rect id="grad-1" x="0" y="0" width="10" height="10" fill="url(#g1) #336699" stroke="url(#g2)" style="fill:url(https://evil.test/x);--pele-series-1:#f00;stroke:var(--page-secret);fill:attr(data-x);position:fixed"/>',
      '</svg>',
    ].join('')

    const out = sanitizePeleSvg(input)
    expect(out).not.toContain('<script')
    expect(out).not.toContain('<style')
    expect(out).not.toContain('<image')
    expect(out).not.toContain('<foreignObject')
    expect(out).not.toContain('<use')
    expect(out).not.toContain('onload')
    expect(out).not.toContain('id=')
    expect(out).not.toContain('url(')
    expect(out).not.toContain('--pele-series-1')
    expect(out).not.toContain('--page-secret')
    expect(out).not.toContain('attr(')
    expect(out).not.toContain('position:')
    expect(out).toContain('fill="#336699"')
    expect(out).not.toContain('stroke="')
  })

  it('rejects every malformed or non-subset XML construct', () => {
    const badCases: Array<[string, RegExp]> = [
      ['<!-- comment --><svg xmlns="http://www.w3.org/2000/svg"/>', /^Malformed XML: disallowed construct "<!"/],
      ['<svg xmlns="http://www.w3.org/2000/svg"><![CDATA[x]]></svg>', /^Malformed XML: disallowed construct "<!"/],
      ['<!DOCTYPE svg><svg xmlns="http://www.w3.org/2000/svg"/>', /^Malformed XML: disallowed construct "<!"/],
      ['<?xml-stylesheet type="text/css" href="x.css"?><svg xmlns="http://www.w3.org/2000/svg"/>', /^Malformed XML: disallowed construct "<\?"/],
      ['<svg xmlns=\'http://www.w3.org/2000/svg\'/>', /^Malformed XML: attribute "xmlns" must use double quotes$/],
      ['<svg xmlns="http://www.w3.org/2000/svg"><rect width=10/></svg>', /^Malformed XML: attribute "width" must use double quotes$/],
      ['<svg xmlns="http://www.w3.org/2000/svg" width="10" width="20"/>', /^Malformed XML: duplicate attribute "width" on <svg>$/],
      ['<svg xmlns="http://www.w3.org/2000/svg"><text>a & b</text></svg>', /^Malformed XML: bare ampersand$/],
      ['<svg xmlns="http://www.w3.org/2000/svg"><g></rect></svg>', /^Malformed XML: mismatched closing tag <\/rect> for <g>$/],
      ['<svg xmlns="http://www.w3.org/2000/svg"><g></svg>', /^Malformed XML: mismatched closing tag <\/svg> for <g>$/],
      ['<div></div>', /^Malformed XML: root element must be <svg>, got <div>$/],
      ['<svg xmlns="http://www.w3.org/2000/svg"/><svg xmlns="http://www.w3.org/2000/svg"/>', /^Malformed XML: trailing content after root element$/],
    ]

    for (const [input, expectedError] of badCases)
      expect(() => sanitizePeleSvg(input), `expected throw for ${input}`).toThrow(expectedError)
  })
})

describe('sanitizePeleSvgForSite', () => {
  it('classifies site-relative and external hrefs strictly and rejects every disallowed href', () => {
    expect(classifySiteDiagramHref('/docs/reference/troubleshooting/install-and-desktop/')).toEqual({
      kind: 'site',
      href: '/docs/reference/troubleshooting/install-and-desktop/',
    })
    expect(classifySiteDiagramHref('/docs/admin/configuration/#hub')).toEqual({
      kind: 'site',
      href: '/docs/admin/configuration/#hub',
    })
    expect(classifySiteDiagramHref('https://example.com/a')).toEqual({
      kind: 'external',
      href: 'https://example.com/a',
    })
    expect(classifySiteDiagramHref('http://example.com/b')).toEqual({
      kind: 'external',
      href: 'http://example.com/b',
    })

    const rejected = [
      'HTTPS://example.com/c',
      'https://',
      'javascript:alert(1)',
      'data:text/html,hi',
      'file:///etc/passwd',
      '//evil.example/x',
      '/\\evil.example/x',
      '../escape',
      '#local',
      'relative/path/',
      'C:/repo/app.ts',
      '/docs/\x07bad',
      '',
      '   ',
    ]
    for (const href of rejected)
      expect(classifySiteDiagramHref(href), `expected null for ${href}`).toBeNull()
  })

  it('keeps verified site and hardened external <a> anchors while converting all unsafe links to inert <g>', () => {
    const input = [
      '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100">',
      '<a href="/docs/reference/troubleshooting/install-and-desktop/"><text x="1" y="1">site-route</text></a>',
      '<a href="/docs/admin/configuration/#hub"><text x="1" y="2">site-hash</text></a>',
      '<a href="/docs/a" target="_blank" rel="evil" onclick="alert(1)" data-diagram-link="https://evil.example"><text x="1" y="3">site-strip</text></a>',
      '<a href="https://example.com/a" target="_self" rel="opener" onclick="alert(2)"><text x="1" y="4">ext-https</text></a>',
      '<a href="http://example.com/b"><text x="1" y="5">ext-http</text></a>',
      '<a href="HTTPS://example.com/c"><text x="1" y="6">upper-https</text></a>',
      '<a href="https://"><text x="1" y="7">empty-host</text></a>',
      '<a href="javascript:alert(1)"><text x="1" y="8">js</text></a>',
      '<a href="data:text/html,hi"><text x="1" y="9">data</text></a>',
      '<a href="file:///etc/passwd"><text x="1" y="10">file</text></a>',
      '<a href="//evil.example/x"><text x="1" y="11">proto-rel</text></a>',
      '<a href="/\\evil.example/x"><text x="1" y="12">backslash</text></a>',
      '<a href="../escape"><text x="1" y="13">dotdot</text></a>',
      '<a href="#local"><text x="1" y="14">hash-only</text></a>',
      '<a href="relative/path/"><text x="1" y="15">rel-path</text></a>',
      '<a href="C:/repo/app.ts"><text x="1" y="16">win-drive</text></a>',
      '<a href="/docs/&#x07;bad"><text x="1" y="17">ctrl-char</text></a>',
      '<a href=""><text x="1" y="18">empty-href</text></a>',
      '<a><text x="1" y="19">no-href</text></a>',
      '<a xlink:href="https://example.com"><text x="1" y="20">xlink</text></a>',
      '<g data-diagram-link="https://evil.example" data-diagram-local-link="/etc/passwd"><text x="1" y="21">forged</text></g>',
      '</svg>',
    ].join('')

    const out = sanitizePeleSvgForSite(input)

    expect(out).toContain('<a href="/docs/reference/troubleshooting/install-and-desktop/"><text x="1" y="1">site-route</text></a>')
    expect(out).toContain('<a href="/docs/admin/configuration/#hub"><text x="1" y="2">site-hash</text></a>')
    expect(out).toContain('<a href="/docs/a"><text x="1" y="3">site-strip</text></a>')
    expect(out).toContain('<a href="https://example.com/a" target="_blank" rel="noopener noreferrer"><text x="1" y="4">ext-https</text></a>')
    expect(out).toContain('<a href="http://example.com/b" target="_blank" rel="noopener noreferrer"><text x="1" y="5">ext-http</text></a>')

    const inertCases: Array<[number, string]> = [
      [6, 'upper-https'],
      [7, 'empty-host'],
      [8, 'js'],
      [9, 'data'],
      [10, 'file'],
      [11, 'proto-rel'],
      [12, 'backslash'],
      [13, 'dotdot'],
      [14, 'hash-only'],
      [15, 'rel-path'],
      [16, 'win-drive'],
      [17, 'ctrl-char'],
      [18, 'empty-href'],
      [19, 'no-href'],
      [20, 'xlink'],
      [21, 'forged'],
    ]
    for (const [y, label] of inertCases)
      expect(out, `expected plain <g> for ${label}`).toContain(`<g><text x="1" y="${y}">${label}</text></g>`)

    expect(out).not.toContain('onclick=')
    expect(out).not.toContain('data-diagram-link')
    expect(out).not.toContain('data-diagram-local-link')
    expect(out).not.toContain('xlink:href')
    expect(out).not.toContain('rel="evil"')
    expect(out).not.toContain('rel="opener"')
    expect(out).not.toContain('target="_self"')
    expect(out).not.toContain('evil.example')
    expect(out).not.toContain('javascript:')
    expect(out).not.toContain('/etc/passwd')
  })

  it('rejects malformed XML in site mode', () => {
    expect(() => sanitizePeleSvgForSite('<!-- x --><svg xmlns="http://www.w3.org/2000/svg"/>')).toThrow(
      /^Malformed XML: disallowed construct "<!"/,
    )
    expect(() => sanitizePeleSvgForSite('<svg xmlns="http://www.w3.org/2000/svg"><g></svg>')).toThrow(
      /^Malformed XML: mismatched closing tag <\/svg> for <g>$/,
    )
  })
})
