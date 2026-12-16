import { describe, expect, it } from 'vitest'
import { parseArtifactHtml, toPreviewTreePayload } from './artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, projectionUpdateTargets } from './artifactHtmlProtocol'
import { readPreviewTree, readProjectionPatches } from './artifactHtmlValidation'

describe('parseArtifactHtml', () => {
  it('separates inert markup, typed style rules, SVG, and classic scripts', () => {
    const document = parseArtifactHtml(`
      <style>.badge {color: teal; animation-name: pulse} @keyframes pulse {from {opacity: 0} to {opacity: 1}}</style>
      <p class="badge">Queued</p><svg viewBox="0 0 10 10"><circle id="dot" r="3"></circle></svg>
      <script>document.getElementById('dot').setAttribute('r', 5)</script>
    `)
    expect(document.diagnostics).toEqual([])
    expect(document.scripts).toMatchObject([
      { line: 4 },
    ])
    expect(document.nodes.find(node => node.tag === 'circle')?.attributes).toContainEqual({ name: 'r', value: '3' })
    expect(document.style[0]?.selector).toBe('.badge')
    expect(document.keyframes[0]?.steps.map(step => step.percent)).toEqual([0, 100])
    expect(readPreviewTree(toPreviewTreePayload(document))).toBeDefined()
  })

  it('reports an unsupported external resource at its source line and preserves safe content', () => {
    const document = parseArtifactHtml('<h1>Safe view</h1>\n<link rel="stylesheet" href="https://example.test/style.css">\n<p>Still here</p>')
    expect(document.diagnostics[0]).toMatchObject({ line: 2 })
    expect(document.nodes.flatMap(node => node.text ?? [])).toEqual(expect.arrayContaining(['Safe view', 'Still here']))
    expect(document.nodes.some(node => node.attributes.some(attribute => attribute.name === 'href'))).toBe(false)
  })

  it('validates attributes on transparent wrappers at their source lines', () => {
    const parsed = parseArtifactHtml('<!doctype html>\n<html lang="en">\n<head><title>Report</title></head>\n<body\n  data-layout="compact"><p>Summary</p></body></html>')
    expect(parsed.diagnostics).toEqual([
      { line: 5, reason: 'Unsupported data-layout attribute on <body>.' },
    ])
    expect(parsed.nodes.slice(-2)).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('accepts exactly the projection limit with trailing comments and a stylesheet', () => {
    const markup = '<p>Row</p>'.repeat(HTML_PREVIEW_LIMITS.nodes / 2)
    const parsed = parseArtifactHtml(`${markup}<!-- report footer --><style>p {color: teal}</style>`)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
    expect(parsed.style).toHaveLength(1)
  })

  it('caps HTML tree construction even for comments that never enter the projection', () => {
    const parsed = parseArtifactHtml(`<p>Summary</p>${'<!-- note -->'.repeat(HTML_PREVIEW_LIMITS.nodes * 4)}`)
    expect(parsed.diagnostics[0]?.reason).toContain('HTML tree exceeds')
    expect(parsed.nodes).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('reports the number of nodes beyond the projection limit without returning them', () => {
    const document = parseArtifactHtml('<p>x</p>'.repeat(HTML_PREVIEW_LIMITS.nodes))
    expect(document.diagnostics[0]?.reason).toContain('structure limit')
    expect(document.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
  })

  it('rejects resource and style mutations in the host patch reader', () => {
    const tree = parseArtifactHtml('<img><svg><circle></circle></svg>')
    const elements = projectionUpdateTargets(tree.nodes)
    const circleId = tree.nodes.find(node => node.tag === 'circle')!.id
    expect(readProjectionPatches([
      { nodeId: 'n0', attribute: 'src', value: 'https://example.test/example.png' },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'style', value: 'opacity: 1' },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'r', value: 8 },
    ], elements)).toEqual([
      { nodeId: circleId, attribute: 'r', value: 8 },
    ])
  })

  it('allows scoped custom properties, everyday CSS shorthands, pseudo-classes, and state attribute selectors', () => {
    const parsed = parseArtifactHtml(`
      <!doctype html>
      <html lang="en">
      <head>
        <style>
          :root {
            --bg: #faf9f6;
            --fg: #1f1e1b;
            --border: #e2ded4;
            --radius-lg: 10px;
            --shadow: 0 4px 12px rgba(0, 0, 0, 0.08);
          }
          * { box-sizing: border-box; }
          body { margin: 0; padding: 16px; background: var(--bg); color: var(--fg); font-family: system-ui, -apple-system, sans-serif; }
          .grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; }
          .card { border: 1px solid var(--border); border-radius: var(--radius-lg) var(--radius-lg) 0 0; box-shadow: var(--shadow); background: linear-gradient(135deg, #fff 0%, #f3f1ec 100%); margin-top: 8px; z-index: 10; }
          svg.ic { stroke-linecap: round; stroke-linejoin: round; }
          .card:hover { border-color: #146b62; cursor: pointer; }
          .tab[aria-pressed="true"] { background-color: #146b62; color: #fff; }
          .popover[data-open="false"] { display: none; top: calc(100% + 6px); }
          tr:last-child td { border-bottom: none; }
          .chip:not(.muted) { transition: background-color 150ms ease, color 150ms ease; }
        </style>
      </head>
      <body>
        <main class="grid">
          <section class="card" data-card="a">
            <button type="button" class="tab" aria-pressed="true">Compare</button>
            <div class="popover" data-open="false" hidden>Menu</div>
          </section>
        </main>
      </body>
      </html>
    `)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.style.map(rule => rule.selector)).toEqual(expect.arrayContaining([
      ':host',
      '*',
      '.card:hover',
      '.tab[aria-pressed="true"]',
      '.popover[data-open="false"]',
      'tr:last-child td',
      '.chip:not(.muted)',
    ]))
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()
  })

  it('still rejects url(), position: fixed, nested var() chains, oversized z-index, and unsafe selectors', () => {
    const rejected = [
      '<style>.x { background: url(https://evil.test/leak.png); }</style><div class="x"></div>',
      '<style>:root { --leak: url(https://evil.test/leak.png); }</style>',
      '<style>.x { position: fixed; top: 0; }</style><div class="x"></div>',
      '<style>:root { --a: #fff; --b: var(--a); }</style>',
      '<style>.x { color: var(--a, var(--b)); }</style><div class="x"></div>',
      '<style>.x { z-index: 99999; }</style><div class="x"></div>',
      '<style>a[href="https://evil.test"] { color: red; }</style>',
    ]
    for (const markup of rejected)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)
  })

  it('allows safe state and SVG patches while still blocking protected attributes', () => {
    const tree = parseArtifactHtml('<button id="tab" aria-pressed="false" data-open="false">Tab</button><svg><path id="line" d="M 0 0 L 10 10"></path></svg>')
    const elements = projectionUpdateTargets(tree.nodes)
    const buttonId = tree.nodes.find(node => node.tag === 'button')!.id
    const pathId = tree.nodes.find(node => node.tag === 'path')!.id

    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'aria-pressed', value: 'true' },
      { nodeId: buttonId, attribute: 'data-open', value: 'true' },
      { nodeId: buttonId, attribute: 'hidden', value: true },
      { nodeId: buttonId, attribute: 'hidden', value: null },
      { nodeId: pathId, attribute: 'd', value: 'M 0 0 L 20 5' },
      { nodeId: pathId, attribute: 'stroke', value: '#146b62' },
    ], elements)).toHaveLength(6)

    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'onclick', value: 'alert(1)' },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'id', value: 'hijacked' },
    ], elements)).toBeUndefined()
  })

  it('allows safe external, local file, and fragment anchors while rejecting unsafe hrefs and form tags', () => {
    const markup = `
      <nav>
        <a id="ext" href="  https://example.test/docs?v=1#top  " target="_blank" rel="NOOPENER   noreferrer">Docs</a>
        <a id="http" href="http://localhost:3000/page">Local dev</a>
        <a id="rel" href="./src/app.ts#L42">app.ts</a>
        <a id="colon" href="src/app.ts:42:5">app.ts:42:5</a>
        <a id="abs" href="/repo/backend/main.go#L10-L20">main.go</a>
        <a id="tilde" href="~/notes.md">notes.md</a>
        <a id="win" href="C:\\repo\\main.go">win main.go</a>
        <a id="fileuri" href="file:///repo/README.md#install">README</a>
        <a id="frag" href="#summary">Summary</a>
      </nav>
      <section id="summary">Done</section>
    `
    const parsed = parseArtifactHtml(markup)
    expect(parsed.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const anchorId = parsed.nodes.find(node => node.tag === 'a')!.id
    const elements = projectionUpdateTargets(parsed.nodes)
    expect(readProjectionPatches([
      { nodeId: anchorId, attribute: 'href', value: 'https://evil.test' },
    ], elements)).toBeUndefined()

    const rejected = [
      '<a href="javascript:alert(1)">bad</a>',
      '<a href="javascript%3aalert(1)">bad</a>',
      '<a href="data:text/html,<script>alert(1)</script>">bad</a>',
      '<a href="HttPs://example.test">bad</a>',
      '<a href="https://example.test/a b">bad</a>',
      `<a href="https://example.test/${'a'.repeat(4100)}">bad</a>`,
      '<a href="//evil.test/path">bad</a>',
      '<a href="file://evil.test/share/a.txt">bad</a>',
      '<a href="file:////host/share/a.txt">bad</a>',
      '<a href="mailto:user@example.test">bad</a>',
      '<a href="">bad</a>',
      '<a href="#">bad</a>',
      '<a href="#123bad">bad</a>',
      '<a href="#a/b">bad</a>',
      '<a href="https://example.test" target="_top">bad</a>',
      '<a href="https://example.test" rel="opener">bad</a>',
      '<a href="https://example.test" download="evil.sh">bad</a>',
      '<form><button>Submit</button></form>',
    ]
    for (const candidate of rejected)
      expect(parseArtifactHtml(candidate).diagnostics.length, candidate).toBeGreaterThan(0)
  })

  it('allows textarea, select, option, and optgroup mockup controls and enforces attribute boundaries', () => {
    const markup = `
      <label for="env">Environment</label>
      <select id="env" name="env" size="1">
        <optgroup label="Deploy">
          <option value="staging">Staging</option>
          <option value="prod" selected>Production</option>
        </optgroup>
        <option disabled>Locked</option>
      </select>
      <textarea id="notes" name="notes" rows="4" cols="40" maxlength="500" placeholder="Add notes" readonly>Line 1\nLine 2</textarea>
    `
    const parsed = parseArtifactHtml(markup)
    expect(parsed.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const elements = projectionUpdateTargets(parsed.nodes)
    const selectId = parsed.nodes.find(node => node.tag === 'select')!.id
    const optionId = parsed.nodes.find(node => node.tag === 'option')!.id
    const textareaId = parsed.nodes.find(node => node.tag === 'textarea')!.id
    expect(elements.get(selectId)?.acceptsText).toBe(false)
    expect(elements.get(textareaId)?.acceptsText).toBe(false)

    expect(readProjectionPatches([
      { nodeId: optionId, attribute: 'selected', value: true },
      { nodeId: textareaId, attribute: 'readonly', value: true },
    ], elements)).toHaveLength(2)
    expect(readProjectionPatches([
      { nodeId: selectId, attribute: 'readonly', value: true },
    ], elements)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: textareaId, attribute: 'selected', value: true },
    ], elements)).toBeUndefined()

    const rejectedControls = [
      '<textarea rows="0"></textarea>',
      '<textarea rows="100"></textarea>',
      '<textarea cols="0"></textarea>',
      '<textarea cols="1000"></textarea>',
      '<textarea maxlength="0"></textarea>',
      '<textarea maxlength="10000"></textarea>',
      '<select size="0"><option>A</option></select>',
      '<select size="100"><option>A</option></select>',
      '<input selected>',
      '<div readonly>nope</div>',
      '<div label="nope">nope</div>',
    ]
    for (const candidate of rejectedControls)
      expect(parseArtifactHtml(candidate).diagnostics.length, candidate).toBeGreaterThan(0)
  })

  it('normalizes root selector chains to :host, maps child combinators across the surface wrapper, and drops qualified root rules without blocking preview', () => {
    const markup = `
      <style>
        html { font-size: 16px; }
        body { color: #111; }
        :root { --accent: #09f; }
        html body { line-height: 1.5; }
        html > body { margin: 0; }
        :root > body { padding: 8px; }
        body .card { padding: 12px; }
        html > body .title { font-weight: bold; }
        body > .card { border-radius: 6px; }
        html > body > .card { opacity: 0.9; }
        html.dark { background: #000; }
        body.dark .card { background: #222; }
        :root.dark { --accent: #f90; }
        html[data-theme="dark"] > body { color: #fff; }
        body + .sibling { display: none; }
        body ~ .sibling { display: none; }
        :root:not(.light) .card { opacity: 0.5; }
        body:hover .card { opacity: 0.8; }
        HTML > BODY > .Upper { font-weight: bold; }
        html.dark, .kept { color: #333; }
      </style>
      <div class="card"><span class="title">Hello</span></div>
    `
    const parsed = parseArtifactHtml(markup)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.style.map(rule => rule.selector)).toEqual([
      ':host',
      ':host',
      ':host',
      ':host',
      ':host',
      ':host',
      ':host .card',
      ':host .title',
      ':host > div > .card',
      ':host > div > .card',
      ':host > div > .Upper',
      '.kept',
    ])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    // Non-root unsupported selectors still emit a diagnostic.
    const invalidNonRoot = parseArtifactHtml('<style>div::before { color: red; }</style><div>Hi</div>')
    expect(invalidNonRoot.diagnostics).toEqual([
      {
        line: 1,
        reason: 'Unsupported CSS selector "div::before".',
      },
    ])
  })

  it('allows !important on non-motion properties while rejecting it on motion properties and inside @keyframes', () => {
    const allowed = parseArtifactHtml(`
      <style>
        [hidden] { display: none !important; }
        .badge { color: var(--accent, #0f766e) !important; }
      </style>
      <p style="visibility: hidden !important" hidden>Hidden</p>
    `)
    expect(allowed.diagnostics).toEqual([])
    expect(allowed.style).toEqual([
      {
        selector: '[hidden]',
        declarations: [
          { property: 'display', value: 'none', important: true },
        ],
      },
      {
        selector: '.badge',
        declarations: [
          { property: 'color', value: 'var(--accent, #0f766e)', important: true },
        ],
      },
    ])
    expect(allowed.nodes.find(node => node.tag === 'p')?.declarations).toEqual([
      { property: 'visibility', value: 'hidden', important: true },
    ])
    expect(readPreviewTree(toPreviewTreePayload(allowed))).toBeDefined()

    const blocked = parseArtifactHtml([
      '<!doctype html>',
      '<style>',
      '.a { transition: opacity 200ms ease !important; }',
      '.b { animation: pulse 1s infinite !important; }',
      '@keyframes pulse {',
      '  from { opacity: 0 !important; }',
      '  to { opacity: 1; }',
      '}',
      '</style>',
    ].join('\n'))
    expect(blocked.diagnostics).toEqual([
      { line: 3, reason: '!important is not supported on "transition" ("transition: opacity 200ms ease !important").' },
      { line: 4, reason: '!important is not supported on "animation" ("animation: pulse 1s infinite !important").' },
      { line: 6, reason: '!important is not allowed inside @keyframes ("opacity: 0 !important").' },
    ])

    // Host tree validation independently rejects tampered motion/keyframe !important flags.
    expect(readPreviewTree({
      nodes: [],
      style: [
        {
          selector: '.a',
          declarations: [
            { property: 'transition', value: 'opacity 200ms ease', important: true },
          ],
        },
      ],
      keyframes: [],
      scripts: false,
    })).toBeUndefined()
    expect(readPreviewTree({
      nodes: [],
      style: [],
      keyframes: [
        {
          name: 'pulse',
          steps: [
            {
              percent: 0,
              declarations: [
                { property: 'opacity', value: '0', important: true },
              ],
            },
          ],
        },
      ],
      scripts: false,
    })).toBeUndefined()
  })

  it('supports safe @media queries while preserving cascade order and rejecting unsafe media rules', () => {
    const parsed = parseArtifactHtml(`
      <style>
        .grid { display: grid; grid-template-columns: repeat(3, 1fr); }
        @media (max-width: 768px) {
          .grid { grid-template-columns: 1fr; }
        }
        @media screen and (min-width: 600px) and (max-width: 1024px) {
          body > .grid { gap: 8px; }
        }
        @media (600px <= width <= 1024px), (prefers-color-scheme: dark) {
          .grid { background-color: oklab(0.3 0 0); }
        }
        @media (prefers-reduced-motion: reduce) {
          .grid { scroll-behavior: auto; }
        }
        .footer { padding-inline-start: 12px; }
      </style>
      <div class="grid"></div>
    `)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.style.map(rule => ({ selector: rule.selector, media: rule.media }))).toEqual([
      { selector: '.grid', media: undefined },
      { selector: '.grid', media: '(max-width:768px)' },
      { selector: ':host > div > .grid', media: 'screen and (min-width:600px) and (max-width:1024px)' },
      { selector: '.grid', media: '(600px<=width<=1024px),(prefers-color-scheme:dark)' },
      { selector: '.grid', media: '(prefers-reduced-motion:reduce)' },
      { selector: '.footer', media: undefined },
    ])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const unsafeMedia = parseArtifactHtml([
      '<style>',
      '@media (color) { .a { color: red; } }',
      '@media (max-width: 768px) { @media (min-width: 300px) { .a { color: blue; } } }',
      '@media (max-width: 768px) { @import "https://evil.test/x.css"; }',
      '@media (max-width: -10px) { .a { color: green; } }',
      '</style>',
    ].join('\n'))
    expect(unsafeMedia.diagnostics).toEqual([
      { line: 2, reason: 'Unsupported @media query "(color)".' },
      { line: 3, reason: 'Unsupported nested "@media" rule inside @media.' },
      { line: 4, reason: 'Unsupported nested "@import" rule inside @media.' },
      { line: 5, reason: 'Unsupported @media query "(max-width:-10px)".' },
    ])
    expect(readPreviewTree({
      nodes: [],
      style: [
        {
          selector: '.a',
          media: '(color)',
          declarations: [
            { property: 'color', value: 'red' },
          ],
        },
      ],
      keyframes: [],
      scripts: false,
    })).toBeUndefined()
  })

  it('supports relaxed safe CSS math functions, color-mix, selectors, and mockup properties while blocking unsafe forms', () => {
    const parsed = parseArtifactHtml(`
      <style>
        :root {
          --gap: 8px;
          --fg: oklab(0.25 0.01 0.01);
          --mixed: color-mix(in oklab, #0f766e 20%, transparent);
          --card-w: calc(100% - 16px);
        }
        .a .b .c .d .e .f .g .h { color: color-mix(in oklab, var(--fg) 50%, transparent); }
        :is(h1, h2, h3):not(:last-child) {
          margin-block-end: calc(var(--gap) * 2);
          font-size: clamp(1rem, 2vw + 0.5rem, 2rem);
          text-wrap: balance;
          text-shadow: 0 1px 2px rgba(0, 0, 0, 0.2);
        }
        :where(button, input):not(:nth-child(2)):placeholder-shown {
          appearance: none;
          outline-style: solid;
          outline-width: 2px;
          outline-color: var(--fg);
          width: min(100%, 480px);
          min-height: max(24px, var(--gap));
        }
        textarea:read-only {
          resize: vertical;
          inset-inline: 0;
          place-self: center auto;
        }
        .panel {
          display: flow-root;
          place-items: center start;
          flex-flow: row wrap;
          grid-auto-rows: minmax(40px, auto);
          fill-opacity: 0.8;
          stroke-opacity: 0.5;
        }
      </style>
      <div class="panel"></div>
    `)
    expect(parsed.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const rejected = [
      '<style>.x { width: calc(10px / 0); }</style>',
      '<style>.x { width: calc(calc(10px + 2px) + 4px); }</style>',
      '<style>.x { width: calc(var(--a, var(--b)) + 2px); }</style>',
      '<style>:root { --bad: calc(100% - var(--gap)); }</style>',
      '<style>.x { color: color-mix(in srgb, color-mix(in srgb, red 50%, blue) 50%, white); }</style>',
      '<style>.x { color: color-mix(in srgb, url(https://evil.test/x) 50%, white); }</style>',
      '<style>.a .b .c .d .e .f .g .h .i { color: red; }</style>',
      '<style>:is(:where(div)) { color: red; }</style>',
    ]
    for (const markup of rejected)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)
  })

  it('reports exact lines, specific snippets, and capped overflow for multiple diagnostics', () => {
    const markup = [
      '<!doctype html>',
      '<html>',
      '<head>',
      '<style>',
      '.ok { color: #111; }',
      '.a { backdrop-filter: blur(8px); }',
      '.b { position: fixed; }',
      '.c::before { color: red; }',
      '.d { .nested { color: blue; } }',
      '@font-face { font-family: Bad; }',
      '</style>',
      '</head>',
      '<body>',
      '<div id="dup">One</div>',
      '<div id="dup">Two</div>',
      '<a href="javascript:alert(1)">Link</a>',
      '</body>',
      '</html>',
    ].join('\n')
    const parsed = parseArtifactHtml(markup)
    expect(parsed.omittedDiagnostics).toBe(0)
    expect(parsed.diagnostics).toEqual([
      { line: 6, reason: 'Unsupported style property "backdrop-filter".' },
      { line: 7, reason: 'Unsupported value for "position": "fixed".' },
      { line: 8, reason: 'Unsupported CSS selector ".c::before".' },
      { line: 9, reason: 'Unsupported CSS declaration ".nested { color: blue; }".' },
      { line: 10, reason: 'Unsupported CSS at-rule "@font-face".' },
      { line: 15, reason: 'Duplicate id attribute "dup" on <div>.' },
      { line: 16, reason: 'Unsupported href attribute "javascript:alert(1)" on <a>.' },
    ])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const overflowLines = Array.from(
      { length: HTML_PREVIEW_LIMITS.maxDiagnostics + 5 },
      (_, idx) => `.r${idx} { backdrop-filter: blur(${idx}px); }`,
    ).join('\n')
    const overflow = parseArtifactHtml(`<style>\n${overflowLines}\n</style>`)
    expect(overflow.diagnostics).toHaveLength(HTML_PREVIEW_LIMITS.maxDiagnostics)
    expect(overflow.omittedDiagnostics).toBe(5)
    expect(readPreviewTree(toPreviewTreePayload(overflow))).toBeDefined()
  })

  it('enforces edge-case boundaries for media queries, math/color functions, selectors, keyframes, and tree validation', () => {
    const valid = parseArtifactHtml(`
      <style>
        @media not print { .a { place-self: center auto; flex-flow: wrap row; } }
        @media (600px <= width) { .a { text-shadow: none; } }
        @media (min-width: 0) {
          .a {
            width: calc(10px + 20px - 4px * 2);
            height: calc(var(--h, 16px) / 2);
            margin-top: calc(10px + -4px);
            color: color-mix(in oklch longer hue, 40% #0f766e, #14b8a6);
            text-shadow: 0 1px 2px #000, 1px 2px #111, 2px 3px 4px #222;
          }
        }
        li:not(:first-child, :last-child) { color: #111; }
      </style>
      <ul><li>One</li></ul>
    `)
    expect(valid.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(valid))).toBeDefined()

    const rejected = [
      '<style>@media (600px <= width >= 400px) { .a { color: red; } }</style>',
      '<style>@media ((width <= 600px)) { .a { color: red; } }</style>',
      '<style>@media (min-width: 1px), (min-width: 2px), (min-width: 3px), (min-width: 4px), (min-width: 5px) { .a { color: red; } }</style>',
      '<style>.a { width: calc(); }</style>',
      '<style>.a { width: calc(10px / 0.0); }</style>',
      '<style>.a { width: calc(1px + 2px + 3px + 4px + 5px); }</style>',
      '<style>.a { width: clamp(1px, 2px); }</style>',
      '<style>.a { width: min(1px); }</style>',
      '<style>.a { width: min(1px, 2px, 3px, 4px, 5px); }</style>',
      '<style>.a { color: color-mix(in bogus, red 50%, blue); }</style>',
      '<style>.a { color: color-mix(in srgb, red 50%); }</style>',
      '<style>.a { text-shadow: inset 0 1px 2px #000; }</style>',
      '<style>.a { text-shadow: 0 1px 2px 3px #000; }</style>',
      '<style>.a { text-shadow: 0 1px #000, 0 2px #111, 0 3px #222, 0 4px #333; }</style>',
      '<style>.a { place-items: auto; }</style>',
      '<style>.a { flex-flow: row column; }</style>',
      '<style>.a { flex-flow: wrap nowrap; }</style>',
      '<style>:is() { color: red; }</style>',
      '<style>:is(.a, .b, .c, .d, .e, .f, .g) { color: red; }</style>',
      '<style>:not(.a .b) { color: red; }</style>',
    ]
    for (const markup of rejected)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)

    // Multi-line <style> opening tag, inline motion !important, deduplication, and @keyframes errors.
    const multilineAndKeyframes = parseArtifactHtml([
      '<style',
      '>',
      '.dup { position: fixed; position: fixed; }',
      '@keyframes 1bad { from { opacity: 0; } }',
      '@keyframes spin { from { opacity: 0; } 150% { opacity: 1; } }',
      '@keyframes spin { to { opacity: 1; } }',
      '</style>',
      '<p style="transition: opacity 1s !important">Hi</p>',
    ].join('\n'))
    expect(multilineAndKeyframes.diagnostics).toEqual([
      { line: 3, reason: 'Unsupported value for "position": "fixed".' },
      { line: 4, reason: 'Unsupported @keyframes name "1bad".' },
      { line: 5, reason: 'Unsupported keyframe step "150%" in @keyframes "spin". Use one percentage for each step.' },
      { line: 6, reason: 'Duplicate @keyframes "spin".' },
      { line: 8, reason: '!important is not supported on "transition" ("transition: opacity 1s !important").' },
    ])

    // Host tree validator rejects malformed diagnostic arrays, orphan omitted counts, and non-boolean important flags.
    const baseTree = {
      nodes: [],
      style: [],
      keyframes: [],
      scripts: false,
    }
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: [
        { reason: 'x' },
      ],
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: { items: [], omitted: 0 },
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: { items: [], omitted: 2 },
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: {
        items: [
          { reason: 'x' },
        ],
        omitted: -1,
      },
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: {
        items: [
          { reason: 'x' },
        ],
        omitted: 1.5,
      },
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: {
        items: Array.from({ length: HTML_PREVIEW_LIMITS.maxDiagnostics + 1 }, (_, i) => ({ reason: `e${i}` })),
        omitted: 0,
      },
    })).toBeUndefined()
    expect(readPreviewTree({
      ...baseTree,
      diagnostics: {
        items: [
          { reason: '' },
        ],
        omitted: 0,
      },
    })).toBeUndefined()
    expect(readPreviewTree({
      nodes: [],
      style: [
        {
          selector: '.a',
          declarations: [
            { property: 'color', value: 'red', important: 'yes' },
          ],
        },
      ],
      keyframes: [],
      scripts: false,
    })).toBeUndefined()
  })

  it('reproduces deep-review CSS parser, selector, color, math, and tree-validation edge cases', () => {
    // RIPPLE-2 + ALTITUDE-7: signed oklab channels & oklch angle units
    // RIPPLE-1 + TRAPS-3 + RIPPLE-4: nth-* An+B with +, omitted 1/-1 coefficient, quoted spaces in :is/:not
    // RIPPLE-3 + ALTITUDE-1: css-tree stripped spaces (0#fff, 0-4px, 10%0, 16/9, 1/3)
    // RIPPLE-5 + ALTITUDE-8: literal color-mix inside custom-property shadows/gradients and var() fallbacks
    // TRAPS-8: lowercase text-rendering keywords
    // TRAPS-9: leading-dot opacity and color-mix percentages
    // RIPPLE-6: 8-segment authored selector with leading body >
    const valid = parseArtifactHtml(`
      <style>
        :root {
          --ok: oklab(0.65 -0.15 -0.08 / 0.9);
          --oklch-deg: oklch(0.7 0.15 180deg);
          --shadow: 0 1px 2px color-mix(in srgb, #000 20%, transparent);
          --grad: linear-gradient(color-mix(in oklab, #0f766e 30%, white), #fff);
        }
        li:nth-child(2n+1) { color: oklab(0.5 -0.1 -0.1); }
        li:nth-last-child(-n+3) { opacity: .8; fill-opacity: .5; stroke-opacity: .25; }
        li:nth-child(n+2) { color: color-mix(in srgb, red .5%, blue); }
        li:not(:nth-child(2n+1)) { text-rendering: optimizelegibility; }
        :is([data-status="in progress"], [data-status="queued"]) {
          text-shadow: 0 1px 0 #fff, 0 -2px 4px rgba(0, 0, 0, 0.25);
          inset-inline: 0 -4px;
          padding: 10% 0;
          aspect-ratio: 16 / 9;
          grid-column: 1 / 3;
        }
        .fallback { text-shadow: var(--shadow, 0 1px 2px color-mix(in srgb, #000 20%, transparent)); }
        body > .s1 > .s2 > .s3 > .s4 > .s5 > .s6 > .s7 { color: #111; }
      </style>
      <ul><li>One</li></ul>
    `)
    expect(valid.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(valid))).toBeDefined()

    // REMOVALS-1: invalid !foo priority must be rejected, while uppercase !IMPORTANT is accepted
    const badPriority = parseArtifactHtml('<style>.a { color: red !foo; } .b { color: teal !IMPORTANT; }</style>')
    expect(badPriority.diagnostics).toHaveLength(1)
    expect(badPriority.style[0]?.declarations).toEqual([])
    expect(badPriority.style[1]?.declarations).toEqual([
      { property: 'color', value: 'teal', important: true },
    ])

    // Surrogate-pair-safe truncation in diagnostic snippets never emits an unpaired surrogate.
    const emojiAttr = parseArtifactHtml(`<div data-1bad="${'a'.repeat(62)}😀tail">x</div>`)
    expect(emojiAttr.diagnostics).toEqual([
      { line: 1, reason: `Unsupported data-1bad attribute "${'a'.repeat(62)}…" on <div>.` },
    ])

    // REMOVALS-2: empty comma-separated items must be rejected across all comma validators
    const emptyCommaCases = [
      '<style>:not(.a,) { color: red; }</style>',
      '<style>:is(.a, , .b) { color: red; }</style>',
      '<style>.a { width: min(1px, , 2px); }</style>',
      '<style>.a { color: color-mix(in srgb, , red 50%, blue); }</style>',
      '<style>@media (min-width: 600px), { .a { color: red; } }</style>',
    ]
    for (const markup of emptyCommaCases)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)

    // TRAPS-5: all syntactic forms of zero divisor must be rejected
    const zeroDivisors = [
      '<style>.a { width: calc(10px / .0); }</style>',
      '<style>.a { width: calc(10px / -.0); }</style>',
      '<style>.a { width: calc(10px / 00); }</style>',
      '<style>.a { width: calc(10px / 00.0); }</style>',
      '<style>.a { width: calc(10px / 0px); }</style>',
      '<style>.a { width: calc(10px / var(--d, 0)); }</style>',
    ]
    for (const markup of zeroDivisors)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)

    // SWEEP-2: incomplete @media and @keyframes give specific diagnostics instead of "Unsupported CSS at-rule"
    const incompleteAtRules = parseArtifactHtml([
      '<style>',
      '@media { .a { color: red; } }',
      '@media (max-width: 768px);',
      '@keyframes { from { opacity: 0; } }',
      '@keyframes fade;',
      '</style>',
    ].join('\n'))
    expect(incompleteAtRules.diagnostics.every(d => !d.reason.startsWith('Unsupported CSS at-rule'))).toBe(true)
    expect(incompleteAtRules.diagnostics).toHaveLength(4)

    // SCAN-10: omitted > 0 requires items.length === maxDiagnostics
    expect(readPreviewTree({
      nodes: [],
      style: [],
      keyframes: [],
      scripts: false,
      diagnostics: {
        items: [
          { reason: 'Only one' },
        ],
        omitted: 5,
      },
    })).toBeUndefined()
  })
})
