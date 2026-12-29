import { describe, expect, it } from 'vitest'
import { parseArtifactHtml, toPreviewTreePayload } from './artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, projectionUpdateTargets } from './artifactHtmlProtocol'
import { readPreviewTree, readProjectionPatches } from './artifactHtmlValidation'

describe('parseArtifactHtml', () => {
  it('keeps forward CSS aliases, relative colors and composed shadows in the cascade', () => {
    const parsed = parseArtifactHtml(`
      <style>
        :root {
          --overlay-shadow: var(--shadow),inset 0 .5px 0 #ffffffbf;
          --shadow: 0 10px 26px -4px rgb(from var(--ink) r g b / 0.14), 0 2px 6px rgb(from var(--ink) r g b / 0.08);
          --surface: color-mix(in oklab,var(--base) 84%,transparent);
          --border: rgb(from var(--ink) r g b/.12);
          --ink: var(--base);
        }
        :root { --base: rgb(20 40 60) }
        .card { box-shadow: var(--overlay-shadow); background: var(--surface) }
      </style>
      <div style="--label:var(--base); color:rgb(from var(--label) r g b / 50%)"></div>`)
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))!
    expect(tree.style[0]?.declarations).toHaveLength(5)
    expect(tree.nodes.find(node => node.tag === 'div')?.declarations).toContainEqual({ property: '--label', value: 'var(--base)' })
  })

  it('caps variable depth and repeated expansion and rejects cycles across scopes at both checks', () => {
    const chain = (count: number) => Array.from({ length: count }, (_, i) => `--c${i + 1}:var(--c${i});`).join('')
    const atLimit = parseArtifactHtml(`<style>:root { --c0: teal; ${chain(8)} }</style>`)
    expect(atLimit.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(atLimit))).toBeDefined()
    const branch = (n: number) => `--s${n}:var(--s${n - 1}),var(--s${n - 1}),var(--s${n - 1});`
    for (const markup of [
      ':root { --a:var(--a) }',
      ':root { --a:var(--b) } @media screen { .other { --b:var(--a) } }',
      ':root { --a:var(--absent) }',
      ':root { --color:rgb(from var(--ink) r g b / 101%); --ink:red }',
      ':root { --base:teal; --alias:var(--base, url(picture.png)) }',
    ]) {
      const page = parseArtifactHtml(`<style>${markup}</style><p>Still visible</p>`)
      expect(page.diagnostics.some(item => !item.warning), markup).toBe(true)
      expect(readPreviewTree(toPreviewTreePayload(page)), markup).toBeDefined()
    }
    const tooDeep = parseArtifactHtml(`<style>:root { --c0:red; ${chain(9)} }</style>`)
    expect(tooDeep.diagnostics[0]?.reason).toContain('8 levels')
    const tooLarge = parseArtifactHtml(`<style>:root { --s0:0 0 1px red; ${[1, 2, 3, 4, 5].map(branch).join('')} }</style>`)
    expect(tooLarge.diagnostics[0]?.reason).toContain('expansion limit')
    const payload = toPreviewTreePayload(atLimit)
    const loop = [{ property: '--c0', value: 'var(--c8)' }]
    expect(readPreviewTree({ ...payload, bodyDeclarations: loop })).toBeUndefined()
    expect(readPreviewTree({ ...payload, style: [...payload.style, { selector: 'p', declarations: loop }] })).toBeUndefined()
    expect(readPreviewTree({ ...payload, keyframes: [{ name: 'ink', steps: [{ percent: 0, declarations: loop }] }] })).toBeUndefined()
    expect(readPreviewTree({ ...payload, bodyDeclarations: [{ property: '--c9', value: 'var(--c8)' }] })).toBeUndefined()
  })

  it('accepts forward fill and stroke references to gradients defined inside the same SVG', () => {
    const parsed = parseArtifactHtml(`
      <svg viewBox="0 0 24 24">
        <path fill="url(#ink)" stroke="url(#halo)" d="M0 0L1 1"/>
        <defs>
          <linearGradient gradientUnits="userSpaceOnUse" id="ink" x1="12" x2="12" y1="3" y2="21">
            <stop stop-color="#B1A7FF"/><stop offset=".5" stop-color="#7A9DFF"/><stop offset="1" stop-color="#3941FF"/>
          </linearGradient>
          <radialGradient id="halo" cx="50%" cy="50%" r="50%" fx=".1" fy=".2">
            <stop offset="0%" stop-color="teal" stop-opacity=".25"/><stop offset="100%" stop-opacity="1"/>
          </radialGradient>
        </defs>
      </svg>`)
    expect(parsed.diagnostics).toEqual([])
    const payload = toPreviewTreePayload(parsed)
    const tree = readPreviewTree(payload)!
    const path = tree.nodes.find(node => node.tag === 'path')!
    const gradient = tree.nodes.find(node => node.tag === 'linearGradient')!
    const stop = tree.nodes.find(node => node.tag === 'stop')!
    const targets = projectionUpdateTargets(tree.nodes)
    expect(readProjectionPatches([{ nodeId: path.id, attribute: 'fill', value: 'url(#ink)' }], targets)).toBeUndefined()
    expect(readProjectionPatches([{ nodeId: gradient.id, attribute: 'x1', value: '2' }], targets)).toBeUndefined()
    expect(readProjectionPatches([{ nodeId: stop.id, text: 'text' }], targets)).toBeUndefined()
    expect(readProjectionPatches([{ nodeId: path.id, attribute: 'fill', value: 'red' }], targets)).toHaveLength(1)
    const second = { ...tree.nodes.find(node => node.tag === 'svg')!, id: 'n9000' }
    const moved = tree.nodes.map(node => node.tag === 'defs' ? { ...node, parentId: second.id } : node)
    expect(readPreviewTree({ ...payload, nodes: [second, ...moved] })).toBeUndefined()
    expect(readPreviewTree({ ...payload, nodes: [second, ...tree.nodes.map(node => node === gradient ? { ...node, parentId: second.id } : node)] })).toBeUndefined()
    for (const value of ['url(#missing)', 'url(https://example.test/icon.svg#ink)', 'url(#ink) red']) {
      const nodes = tree.nodes.map(node => node === path ? { ...node, attributes: [{ name: 'fill', value }] } : node)
      expect(readPreviewTree({ ...payload, nodes }), value).toBeUndefined()
    }
  })

  it('checks the stop count, IDs and attributes again before rendering a gradient', () => {
    const stops = '<stop offset=".25" stop-color="blue"/>'.repeat(32)
    const svg = (more = '') => `<svg><defs><linearGradient id="g">${stops}${more}</linearGradient></defs></svg>`
    const full = parseArtifactHtml(svg())
    expect(full.diagnostics).toEqual([])
    const payload = toPreviewTreePayload(full)
    const nodes = full.nodes
    expect(readPreviewTree(payload)).toBeDefined()
    const extra = parseArtifactHtml(svg('<stop/>'))
    expect(extra.diagnostics[0]?.reason).toContain('32-stop limit')
    expect(readPreviewTree(toPreviewTreePayload(extra))).toBeDefined()
    expect(readPreviewTree({ ...payload, nodes: [...nodes, { ...nodes.at(-1), id: 'n99' }] })).toBeUndefined()
    const gradient = nodes.find(node => node.tag === 'linearGradient')!
    expect(readPreviewTree({ ...payload, nodes: [...nodes, { ...gradient, id: 'n99' }] })).toBeUndefined()
    for (const change of [
      { attributes: [{ name: 'href', value: '#g' }] },
      { attributes: [{ name: 'offset', value: '125%' }] },
      { attributes: [{ name: 'stop-color', value: 'url(#g)' }] },
      { declarations: [{ property: 'color', value: 'red' }] },
    ]) {
      const updated = [...nodes.slice(0, -1), { ...nodes.at(-1), ...change }]
      expect(readPreviewTree({ ...payload, nodes: updated })).toBeUndefined()
    }
  })

  it('omits invalid SVG paint and diagnoses unsupported gradient markup without losing other content', () => {
    const defs = '<defs><linearGradient id="g"><stop stop-color="red"/></linearGradient></defs>'
    for (const svg of [
      '<defs><path d="M0 0"/></defs>',
      '<linearGradient id="g"/>',
      '<stop offset="1"/>',
      '<defs><linearGradient id="g" href="#other"/></defs>',
      '<defs><radialGradient id="g" r="-1"/></defs>',
      '<defs><linearGradient id="g"><stop offset="101%"/></linearGradient></defs>',
      '<defs><linearGradient id="g"><stop stop-color="url(#g)"/></linearGradient></defs>',
      '<defs><linearGradient id="g"><stop stop-opacity="-1"/></linearGradient></defs>',
      '<path id="other"/><rect fill="url(#other)"/>',
      `${defs}<svg><rect fill="url(#g)"/></svg>`,
      `${defs}</svg><svg><rect stroke="url(#g)"/>`,
      `${defs}${defs}`,
    ]) {
      const page = parseArtifactHtml(`<svg>${svg}</svg><p>Caption</p>`)
      expect(page.diagnostics.some(item => !item.warning), svg).toBe(true)
      const tree = readPreviewTree(toPreviewTreePayload(page))
      expect(tree?.nodes.at(-1)?.text, svg).toBe('Caption')
      expect(tree?.nodes.flatMap(node => node.attributes).some(attr => String(attr.value).includes('url(')), svg).toBe(false)
    }
  })

  it('allows larger root rules without expanding the stylesheet or inline budgets', () => {
    const tokens = (n: number) => Array.from({ length: n }, (_, i) => `--c${i}: teal;`).join('')
    const rule = `:root {${tokens(128)}}`
    const parsed = parseArtifactHtml(`<style>${rule.repeat(125)}</style>`)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.style.at(-1)?.declarations).toHaveLength(128)
    const payload = toPreviewTreePayload(parsed)
    expect(readPreviewTree(payload)).toBeDefined()
    const overflow = parseArtifactHtml(`<style>${rule.repeat(125)}p, b {color:red}</style>`)
    expect(overflow.diagnostics[0]?.reason).toContain('stylesheet')
    expect(readPreviewTree(toPreviewTreePayload(overflow))).toBeDefined()
    const first = parsed.style[0]!
    expect(readPreviewTree({ ...payload, style: [...parsed.style, first] })).toBeUndefined()
    expect(readPreviewTree({ ...payload, style: [{ ...first, selector: '.card' }] })).toBeUndefined()
    expect(readPreviewTree({ ...payload, style: [{ ...first, declarations: [...first.declarations, first.declarations[0]] }] })).toBeUndefined()
    for (const [selector, limit] of [[':root', 128], [':root .card', 32], ['p', 32]] as const) {
      const page = parseArtifactHtml(`<style>${selector}{${tokens(limit + 1)}}</style>`)
      expect(page.diagnostics[0]?.reason).toContain(`${limit}-declaration limit`)
      expect(page.style[0]?.declarations).toHaveLength(limit)
    }
    expect(parseArtifactHtml(`<p style="${tokens(33)}">`).diagnostics[0]?.reason).toContain('32-declaration')
  })

  it('reserves the larger node limit for documents without scripts, including scripts at the end', () => {
    const full = '<br>'.repeat(4000)
    const parsed = parseArtifactHtml(full)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.nodes).toHaveLength(4000)
    const payload = toPreviewTreePayload(parsed)
    expect(readPreviewTree(payload)).toBeDefined()
    expect(readPreviewTree({ ...payload, scripts: true })).toBeUndefined()
    expect(readPreviewTree({ ...payload, nodes: [...payload.nodes, { ...payload.nodes[0], id: 'n4000' }] })).toBeUndefined()
    const extra = parseArtifactHtml(`${full}<br>`)
    expect(extra.nodes).toHaveLength(4000)
    expect(extra.diagnostics[0]?.reason).toContain('structure limit')
    const script = '<script>console.log(1)</script>'
    const active = '<br>'.repeat(2000)
    expect(parseArtifactHtml(active + script).diagnostics).toEqual([])
    for (const markup of [`${script}${active}<br>`, `${active}<br>${script}`]) {
      const over = parseArtifactHtml(markup)
      expect(over.nodes).toHaveLength(2000)
      expect(over.diagnostics[0]?.reason).toContain('structure limit')
    }
  })

  it('projects accessible menus and validates their states and selectors', () => {
    const parsed = parseArtifactHtml(`
      <style>[aria-haspopup="menu"] [aria-disabled] {color: gray}</style>
      <button aria-haspopup="menu">Open</button>
      <div role="menuitemradio" aria-disabled="true">Sort</div>
      <div role="menuitemcheckbox" aria-checked="false">Wrap</div>
      <span role="button">Toggle</span><div role="tooltip">Tip</div>`)
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))!
    expect(tree.nodes.find(node => node.tag === 'button')?.attributes).toContainEqual({ name: 'aria-haspopup', value: 'menu' })
    const target = projectionUpdateTargets(tree.nodes)
    const radio = tree.nodes.find(node => node.tag === 'div')!
    const patch = { nodeId: radio.id, attribute: 'aria-disabled', value: 'false' }
    expect(readProjectionPatches([patch], target)).toEqual([patch])
    expect(readProjectionPatches([{ ...patch, value: 'mixed' }], target)).toBeUndefined()
    expect(readProjectionPatches([{ ...patch, attribute: 'role', value: 'button' }], target)).toBeUndefined()
    radio.attributes.push({ name: 'aria-haspopup', value: 'unknown' })
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeUndefined()
  })

  it('validates container widths, line clamping, empty decorations and body styles on both sides', () => {
    const parsed = parseArtifactHtml(`
      <style>
        :root { --weight: 500; --mix: 20% }
        .card { container-type: inline-size; border-inline-start-color: teal; vertical-align: -2px }
        .sw::after, .sw:hover::before { content: ""; background: color-mix(in srgb, var(--accent) var(--mix), transparent) }
        @container (min-width: 3.6em) { .label { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; font-weight: var(--weight, 400) } }
      </style>
      <body style="max-width: 412px"><div class="card">Test</div></body>`)
    expect(parsed.diagnostics).toEqual([])
    const payload = toPreviewTreePayload(parsed)
    const tree = readPreviewTree(payload)!
    expect(tree).toMatchObject({ bodyDeclarations: [{ property: 'max-width', value: '412px' }] })
    const decoration = tree.style.find(entry => entry.selector === '.sw::after')!
    expect(decoration.declarations[0]).toEqual({ property: 'content', value: '""' })
    expect(readPreviewTree({ ...payload, style: [{ ...decoration, selector: '.sw' }] })).toBeUndefined()
    const rule = tree.style.at(-1)!
    expect(rule).toMatchObject({ container: '(min-width:3.6em)', selector: '.label' })
    expect(rule.declarations).toHaveLength(4)
    for (const query of ['(max-width: 320px)', '(width >= 5em)', '(10px < width < 20rem)']) {
      expect(parseArtifactHtml(`<style>@container ${query} {p{color:red}}</style>`).diagnostics).toEqual([])
    }
    for (const container of ['', 'app (width > 10px)', 'style(--flag)', '(height:2em)', '(min-width:var(--w))', '(width:1px){}']) {
      expect(readPreviewTree({ ...payload, style: [{ ...rule, container }] }), container).toBeUndefined()
    }
    expect(readPreviewTree({ ...payload, style: [{ ...rule, media: 'screen' }] })).toBeUndefined()
    for (const selector of ['.sw::after a', '.sw::before:hover', ':host::after', '.sw::part(item)', '.sw:is(a::after)']) {
      expect(readPreviewTree({ ...payload, style: [{ ...rule, selector }] }), selector).toBeUndefined()
    }
    for (const [property, value] of [
      ['content', 'attr(title)'],
      ['content', 'url(example.png)'],
      ['-webkit-line-clamp', '0'],
      ['-webkit-line-clamp', '-1'],
      ['-webkit-line-clamp', '9999999'],
      ['-webkit-box-orient', 'invalid'],
      ['container-type', 'size'],
      ['container-name', 'app'],
      ['font-weight', 'var(--w, 2000)'],
      ['color', 'color-mix(in srgb, red var(--mix, url(example)), blue)'],
      ['vertical-align', '1fr'],
    ]) {
      const declarations = [{ property, value }]
      expect(readPreviewTree({ ...payload, style: [{ ...decoration, declarations }] }), property).toBeUndefined()
      expect(readPreviewTree({ ...payload, bodyDeclarations: declarations }), property).toBeUndefined()
    }
  })

  it('ignores the standard inline SVG namespace and omits a broad reset without applying it', () => {
    const page = parseArtifactHtml('<svg xmlns="http://www.w3.org/2000/svg"></svg><button style="all:unset;color:teal">Show</button>')
    expect(page.diagnostics).toEqual([{ line: 1, reason: 'Unsupported style property "all".', warning: true }])
    expect(page.nodes[0]?.attributes).toEqual([])
    expect(page.nodes[1]?.declarations).toEqual([{ property: 'color', value: 'teal' }])
    for (const markup of ['<svg xmlns="other"/>', '<svg><path fill="url(#gradient)"/></svg>', '<button style="all:inherit">']) {
      expect(parseArtifactHtml(markup).diagnostics.some(item => !item.warning), markup).toBe(true)
    }
  })

  it('omits print layout and cosmetic effects with warnings while preserving resource checks', () => {
    const parsed = parseArtifactHtml(`
      <style>@page { size: 13.3333in 7.5in; margin: 0 }
        .slide { page-break-after: always; break-after: page; print-color-adjust: exact; -webkit-print-color-adjust: exact }
        button { backdrop-filter: blur(24px) saturate(180%) }
      </style><button>Save</button><script>console.log(1)</script>`)
    expect(parsed.diagnostics).toHaveLength(6)
    expect(parsed.diagnostics.every(item => item.warning)).toBe(true)
    expect(parsed.style.flatMap(rule => rule.declarations)).toEqual([])
    for (const markup of [
      '<style>@page { background: url(example.png) }</style>',
      '<style>@container style(--foo) { .x{color:teal} }</style>',
      '<style>@container (width:4em) { @media print {p{color:red}} }</style>',
      '<style>.sw::after { content: url(example.png) }</style>',
      '<body style="background: url(example.png)">',
      '<body style="backdrop-filter: blur(2px) url(example)">',
    ]) {
      expect(parseArtifactHtml(markup).diagnostics.some(item => !item.warning), markup).toBe(true)
    }
  })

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

  it('validates attributes on transparent wrappers at their source lines and forwards body class and data-* attributes', () => {
    const rejected = parseArtifactHtml('<!doctype html>\n<html lang="en">\n<head><title>Report</title></head>\n<body\n  role="main"><p>Summary</p></body></html>')
    expect(rejected.diagnostics).toEqual([
      { line: 5, reason: 'Unsupported role attribute on <body>.' },
    ])
    expect(rejected.nodes.slice(-2)).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])

    const forwarded = parseArtifactHtml('<!doctype html>\n<html lang="en">\n<head><title>Report</title></head>\n<body class="dark show-guide" data-layout="compact"><p>Summary</p></body></html>')
    expect(forwarded.diagnostics).toEqual([])
    expect(forwarded.bodyAttributes).toEqual([
      { name: 'class', value: 'dark show-guide' },
      { name: 'data-layout', value: 'compact' },
    ])
    expect(toPreviewTreePayload(forwarded).bodyAttributes).toEqual([
      { name: 'class', value: 'dark show-guide' },
      { name: 'data-layout', value: 'compact' },
    ])
    expect(readPreviewTree(toPreviewTreePayload(forwarded))?.bodyAttributes).toEqual([
      { name: 'class', value: 'dark show-guide' },
      { name: 'data-layout', value: 'compact' },
    ])

    const invalidBodyData = parseArtifactHtml('<body class="bad@class" data-1bad="x"><p>Hi</p></body>')
    expect(invalidBodyData.diagnostics).toEqual([
      { line: 1, reason: 'Unsupported class attribute on <body>.' },
      { line: 1, reason: 'Unsupported data-1bad attribute on <body>.' },
    ])
    expect(invalidBodyData.bodyAttributes).toEqual([])

    const htmlRejected = parseArtifactHtml('<html class="dark"><head></head><body><p>Hi</p></body></html>')
    expect(htmlRejected.diagnostics).toEqual([
      { line: 1, reason: 'Unsupported class attribute on <html>.' },
    ])
  })

  it('accepts exactly the projection limit with trailing comments and a stylesheet', () => {
    const markup = '<p>Row</p>'.repeat(HTML_PREVIEW_LIMITS.staticNodes / 2)
    const parsed = parseArtifactHtml(`${markup}<!-- report footer --><style>p {color: teal}</style>`)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.nodes).toHaveLength(HTML_PREVIEW_LIMITS.staticNodes)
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

  it('stops projecting a scripted page at its node limit', () => {
    const document = parseArtifactHtml(`<script></script>${'<p>x</p>'.repeat(HTML_PREVIEW_LIMITS.nodes)}`)
    expect(document.diagnostics[0]?.reason).toContain('structure limit')
    expect(document.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
  })

  it('rejects resource and style mutations in the host patch reader', () => {
    const tree = parseArtifactHtml('<img><svg><circle></circle></svg>')
    const targets = projectionUpdateTargets(tree.nodes)
    const circleId = tree.nodes.find(node => node.tag === 'circle')!.id
    expect(readProjectionPatches([
      { nodeId: 'n0', attribute: 'src', value: 'https://example.test/example.png' },
    ], targets)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'style', value: 'opacity: 1' },
    ], targets)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: circleId, attribute: 'r', value: 8 },
    ], targets)).toEqual([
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
      '<style>:root { --a: var(--b); --b: var(--a); }</style>',
      '<style>.x { color: var(--a, var(--b)); }</style><div class="x"></div>',
      '<style>.x { z-index: 99999; }</style><div class="x"></div>',
      '<style>a[href="https://evil.test"] { color: red; }</style>',
    ]
    for (const markup of rejected)
      expect(parseArtifactHtml(markup).diagnostics.length, markup).toBeGreaterThan(0)
  })

  it('allows safe state and SVG patches while still blocking protected attributes', () => {
    const tree = parseArtifactHtml('<button id="tab" aria-pressed="false" data-open="false">Tab</button><svg><path id="line" d="M 0 0 L 10 10"></path></svg>')
    const targets = projectionUpdateTargets(tree.nodes)
    const buttonId = tree.nodes.find(node => node.tag === 'button')!.id
    const pathId = tree.nodes.find(node => node.tag === 'path')!.id

    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'aria-pressed', value: 'true' },
      { nodeId: buttonId, attribute: 'data-open', value: 'true' },
      { nodeId: buttonId, attribute: 'hidden', value: true },
      { nodeId: buttonId, attribute: 'hidden', value: null },
      { nodeId: pathId, attribute: 'd', value: 'M 0 0 L 20 5' },
      { nodeId: pathId, attribute: 'stroke', value: '#146b62' },
    ], targets)).toHaveLength(6)

    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'onclick', value: 'alert(1)' },
    ], targets)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: buttonId, attribute: 'id', value: 'hijacked' },
    ], targets)).toBeUndefined()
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
    const targets = projectionUpdateTargets(parsed.nodes)
    expect(readProjectionPatches([
      { nodeId: anchorId, attribute: 'href', value: 'https://evil.test' },
    ], targets)).toBeUndefined()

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

    const targets = projectionUpdateTargets(parsed.nodes)
    const selectId = parsed.nodes.find(node => node.tag === 'select')!.id
    const optionId = parsed.nodes.find(node => node.tag === 'option')!.id
    const textareaId = parsed.nodes.find(node => node.tag === 'textarea')!.id
    expect(targets.elements.get(selectId)?.acceptsText).toBe(false)
    expect(targets.elements.get(textareaId)?.acceptsText).toBe(false)

    expect(readProjectionPatches([
      { nodeId: optionId, attribute: 'selected', value: true },
      { nodeId: textareaId, attribute: 'readonly', value: true },
    ], targets)).toHaveLength(2)
    expect(readProjectionPatches([
      { nodeId: selectId, attribute: 'readonly', value: true },
    ], targets)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: textareaId, attribute: 'selected', value: true },
    ], targets)).toBeUndefined()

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
        body.dark { color: #eee; }
        body.dark .card { background: #222; }
        body[data-theme="dark"] > .card { border-color: #444; }
        body:not(.dark) .title { color: #222; }
        html > body.dark .card { padding: 4px; }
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
      ':host > div.dark',
      ':host > div.dark .card',
      ':host > div[data-theme="dark"] > .card',
      ':host > div:not(.dark) .title',
      ':host > div.dark .card',
      ':host > div > .Upper',
      '.kept',
    ])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    // Non-root unsupported selectors still emit a diagnostic.
    const invalidNonRoot = parseArtifactHtml('<style>div::marker { color: red; }</style><div>Hi</div>')
    expect(invalidNonRoot.diagnostics).toEqual([
      {
        line: 1,
        reason: 'Unsupported CSS selector "div::marker".',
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
      '.c::marker { color: red; }',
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
      { line: 6, warning: true, reason: 'Unsupported style property "backdrop-filter".' },
      { line: 7, reason: 'Unsupported value for "position": "fixed".' },
      { line: 8, reason: 'Unsupported CSS selector ".c::marker".' },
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
      { line: 5, reason: 'Unsupported keyframe step "150%" in @keyframes "spin". Use percentages from 0% to 100%, "from", or "to".' },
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

  it('preserves watch typography, scrolling and detailed SVG shapes in the host tree', () => {
    const path = 'M0 0h1v1h-1z'.repeat(400)
    const parsed = parseArtifactHtml(`
      <style>
        body { -webkit-font-smoothing: auto; -moz-osx-font-smoothing: grayscale }
        button { font: inherit; scrollbar-width: none; scrollbar-gutter: stable }
        .title { font: italic 600 14px/1.5 "Segoe UI", sans-serif }
        .label { font: 1rem var(--sans); shape-rendering: geometricPrecision }
        .caption { font: normal italic 12px serif; font-optical-sizing: auto }
      </style>
      <svg shape-rendering="crispEdges"><path d="${path}" fill-opacity=".5" stroke-opacity="1" vector-effect="non-scaling-stroke"/></svg>
    `)
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))!
    expect(tree.nodes.find(n => n.tag === 'path')?.attributes).toContainEqual({ name: 'd', value: path })
    expect(tree.style[1]?.declarations).toContainEqual({ property: 'font', value: 'inherit' })
    expect(tree.style[2]?.declarations[0]?.value).toBe('italic 600 14px / 1.5 "Segoe UI", sans-serif')
  })

  it('preserves SVG rendering hints as attributes and styles without allowing script writes', () => {
    for (const hint of [
      'auto',
      'optimizeSpeed',
      'crispEdges',
      'geometricPrecision',
    ]) {
      const parsed = parseArtifactHtml(`<svg shape-rendering="${hint}">
        <path style="shape-rendering: ${hint}" clip-rule="evenodd"/>
        <text font-family="system-ui" font-style="italic" text-rendering="optimizeLegibility">Label</text>
      </svg>`)
      expect(parsed.diagnostics).toEqual([])
      const tree = readPreviewTree(toPreviewTreePayload(parsed))!
      const svg = tree.nodes[0]!
      const path = tree.nodes.find(node => node.tag === 'path')!
      expect(svg.attributes).toContainEqual({ name: 'shape-rendering', value: hint })
      expect(path.declarations).toContainEqual({ property: 'shape-rendering', value: hint })
      expect(path.attributes).toContainEqual({ name: 'clip-rule', value: 'evenodd' })
      const targets = projectionUpdateTargets(tree.nodes)
      expect(readProjectionPatches([
        { nodeId: svg.id, attribute: 'shape-rendering', value: hint },
      ], targets)).toBeUndefined()
    }
  })

  it('accepts a weight before style, zero font size and a normal line height', () => {
    const parsed = parseArtifactHtml('<button style="font: 600 italic 0/normal var(--sans, system-ui); scrollbar-gutter: stable both-edges; scrollbar-width: thin">Label</button>')
    expect(parsed.diagnostics).toEqual([])
    const tree = readPreviewTree(toPreviewTreePayload(parsed))!
    expect(tree.nodes[0]?.declarations).toEqual([
      { property: 'font', value: '600 italic 0 / normal var(--sans, system-ui)' },
      { property: 'scrollbar-gutter', value: 'stable both-edges' },
      { property: 'scrollbar-width', value: 'thin' },
    ])
  })

  it('rejects malformed font components and untrusted presentation values in worker output', () => {
    const tree = toPreviewTreePayload(parseArtifactHtml('<svg><text>Label</text></svg>'))
    for (const value of [
      'italic italic 12px serif',
      '700 600 12px serif',
      '12px',
      '-1em serif',
      '16px / -1 serif',
      '16px / 2deg serif',
      '14px var(--fonts, url(example))',
      '14px serif; position: fixed',
    ]) {
      expect(readPreviewTree({
        ...tree,
        style: [
          {
            selector: 'text',
            declarations: [
              { property: 'font', value },
            ],
          },
        ],
      }), value).toBeUndefined()
    }
    const svg = tree.nodes[0]!
    svg.attributes.push({ name: 'shape-rendering', value: 'url(example)' })
    expect(readPreviewTree(tree)).toBeUndefined()
  })

  it('omits cosmetic declarations and attributes while keeping resource and structure failures blocking', () => {
    const parsed = parseArtifactHtml('<p style="color: teal; backdrop-filter: blur(2px); font-weight: 1001">Hi</p><svg paint-order="stroke"/>')
    expect(parsed.diagnostics).toHaveLength(3)
    const tree = readPreviewTree(toPreviewTreePayload(parsed))!
    expect(tree.diagnostics?.items.every(item => item.warning)).toBe(true)
    expect(tree.nodes[0]?.declarations).toEqual([
      { property: 'color', value: 'teal' },
    ])
    expect(tree.nodes.at(-1)?.attributes).toEqual([])
    expect(readPreviewTree({
      ...tree,
      diagnostics: {
        items: [
          { reason: 'blocked', warning: 'yes' },
        ],
        omitted: 0,
      },
    })).toBeUndefined()
    for (const markup of [
      '<div style="position: fixed"></div>',
      '<div style="font: 16px url(bad)"></div>',
      '<div style="backdrop-filter: url(bad)"></div>',
      '<div style="unknown-property: inherit"></div>',
      '<svg shape-rendering="url(bad)"/>',
      '<svg onload="alert(1)"/>',
      '<svg><path d="bad!"/></svg>',
      '<script src="remote.js"></script>',
      '<style>@import "remote.css";</style>',
    ]) {
      expect(parseArtifactHtml(markup).diagnostics.some(item => !item.warning), markup).toBe(true)
    }
  })

  it('keeps a blocked resource distinct from a matching warning on the same line', () => {
    for (const values of [
      ['blur(2px)', 'url(remote)'],
      ['url(remote)', 'blur(2px)'],
    ]) {
      const declarations = values.map(value => `backdrop-filter: ${value};`).join(' ')
      const parsed = parseArtifactHtml(`<button style="${declarations} color: teal">Toggle</button>`)
      const tree = readPreviewTree(toPreviewTreePayload(parsed))!
      const message = { line: 1, reason: 'Unsupported style property "backdrop-filter".' }
      expect(tree.diagnostics?.items).toHaveLength(2)
      expect(tree.diagnostics?.items).toContainEqual(message)
      expect(tree.diagnostics?.items).toContainEqual({ ...message, warning: true })
      expect(tree.nodes[0]?.declarations).toEqual([
        { property: 'color', value: 'teal' },
      ])
    }
  })

  it('retains the first blocking error after the warning list fills', () => {
    const warnings = '<p style="backdrop-filter: blur(4px)">Text</p>\n'.repeat(HTML_PREVIEW_LIMITS.maxDiagnostics + 1)
    const parsed = parseArtifactHtml(`${warnings}<script src="remote.js"></script>`)
    expect(parsed.omittedDiagnostics).toBe(2)
    expect(parsed.diagnostics).toHaveLength(HTML_PREVIEW_LIMITS.maxDiagnostics)
    expect(parsed.diagnostics.find(item => !item.warning)?.reason).toContain('Only inline')
  })

  it('checks individual geometry limits independently of the document total in worker responses', () => {
    const tree = toPreviewTreePayload(parseArtifactHtml('<svg><path/><polyline/></svg>'))
    const path = tree.nodes[1]!
    const line = tree.nodes[2]!
    const targets = projectionUpdateTargets(tree.nodes)
    const { svgGeometryLength, stringLength } = HTML_PREVIEW_LIMITS
    for (const [node, attribute, value] of [
      [
        path,
        'd',
        'M'.padEnd(svgGeometryLength + 1, '0'),
      ],
      [
        line,
        'points',
        '1'.repeat(svgGeometryLength + 1),
      ],
      [
        line,
        'title',
        'a'.repeat(stringLength + 1),
      ],
    ] as const) {
      node.attributes = [
        { name: attribute, value },
      ]
      expect(readPreviewTree(tree), attribute).toBeUndefined()
      node.attributes = []
      expect(readProjectionPatches([
        { nodeId: node.id, attribute, value },
      ], targets), attribute).toBeUndefined()
    }
    for (const [node, attribute] of [
      [path, 'points'],
      [line, 'd'],
    ] as const) {
      expect(readProjectionPatches([
        { nodeId: node.id, attribute, value: null },
      ], targets), attribute).toBeUndefined()
    }
  })

  it('limits individual and combined SVG geometry in static trees and live updates', () => {
    const path = 'M0 0'.repeat(16384)
    const points = '0,0 '.repeat(16384)
    const shape = `<path d="${path}"/>`
    const parsed = parseArtifactHtml(`<svg>${shape.repeat(7)}<polygon points="${points}"/><path/></svg>`)
    expect(parsed.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()
    const last = parsed.nodes.at(-1)!
    const targets = projectionUpdateTargets(parsed.nodes)
    const change = { nodeId: last.id, attribute: 'd', value: 'M1 1' }
    expect(readProjectionPatches([change], targets)).toBeUndefined()
    expect(readProjectionPatches([
      { nodeId: parsed.nodes[1]!.id, attribute: 'd', value: null },
      change,
    ], targets)).toHaveLength(2)
    expect(readProjectionPatches([
      { ...change, value: path },
    ], targets)).toHaveLength(1)
    expect(readProjectionPatches([
      { ...change, value: `${path}0` },
    ], targets)).toBeUndefined()
    const fresh = projectionUpdateTargets(parsed.nodes)
    expect(readProjectionPatches(Array.from({ length: 9 }, () => ({ ...change, nodeId: parsed.nodes[1]!.id, value: path })), fresh)).toBeUndefined()
    last.attributes.push({ name: 'd', value: 'M1 1' })
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeUndefined()
    for (const markup of [
      `${shape.repeat(8)}<path d="M1 1"/>`,
      `<path d="${path}0"/>`,
      `<polyline points="${points}0"/>`,
      '<path d=""/>',
      '<path d="0,0!"/>',
      `<path title="${path}"/>`,
    ]) {
      expect(parseArtifactHtml(`<svg>${markup}</svg>`).diagnostics.some(item => !item.warning)).toBe(true)
    }
  })

  it('expands comma-separated @keyframes step lists and enforces the 12-step limit', () => {
    const valid = parseArtifactHtml(`
      <style>
        @keyframes pulse {
          0%, 100% { opacity: 1; }
          50% { opacity: 0.35; }
        }
        @keyframes ends {
          FROM, 50%, TO { transform: scale(1); }
        }
      </style>
      <div class="dot"></div>
    `)
    expect(valid.diagnostics).toEqual([])
    expect(valid.keyframes).toEqual([
      {
        name: 'pulse',
        steps: [
          {
            percent: 0,
            declarations: [
              { property: 'opacity', value: '1' },
            ],
          },
          {
            percent: 100,
            declarations: [
              { property: 'opacity', value: '1' },
            ],
          },
          {
            percent: 50,
            declarations: [
              { property: 'opacity', value: '0.35' },
            ],
          },
        ],
      },
      {
        name: 'ends',
        steps: [
          {
            percent: 0,
            declarations: [
              { property: 'transform', value: 'scale(1)' },
            ],
          },
          {
            percent: 50,
            declarations: [
              { property: 'transform', value: 'scale(1)' },
            ],
          },
          {
            percent: 100,
            declarations: [
              { property: 'transform', value: 'scale(1)' },
            ],
          },
        ],
      },
    ])
    expect(readPreviewTree(toPreviewTreePayload(valid))).toBeDefined()

    const invalidStep = parseArtifactHtml('<style>@keyframes bad { 0%, 150% { opacity: 1; } 50% { opacity: 0.5; } }</style>')
    expect(invalidStep.diagnostics).toEqual([
      { line: 1, reason: 'Unsupported keyframe step "0%,150%" in @keyframes "bad". Use percentages from 0% to 100%, "from", or "to".' },
    ])
    expect(invalidStep.keyframes[0]?.steps.map(step => step.percent)).toEqual([50])

    for (const badStep of [
      '0%, ',
      ', 100%',
      '0%, , 100%',
      '-10%, 50%',
      '12.5%, 50%',
    ]) {
      const parsedBad = parseArtifactHtml(`<style>@keyframes b { ${badStep} { opacity: 1; } }</style>`)
      expect(parsedBad.diagnostics.length, badStep).toBeGreaterThan(0)
      expect(parsedBad.keyframes[0]?.steps ?? [], badStep).toEqual([])
    }

    // Declaration diagnostics inside a comma-separated step are reported once, not per percentage.
    const singleDeclDiag = parseArtifactHtml('<style>@keyframes once { 0%, 100% { position: fixed; } }</style>')
    expect(singleDeclDiag.diagnostics).toEqual([
      { line: 1, reason: 'Unsupported value for "position": "fixed".' },
    ])

    // Exactly 12 expanded steps succeeds; 13 expanded steps trips the limit.
    const atLimit = parseArtifactHtml(`
      <style>
        @keyframes exact12 {
          0%, 10%, 20%, 30%, 40%, 50% { opacity: 1; }
          60%, 70%, 80%, 90%, 95%, 100% { opacity: 0; }
        }
      </style>
    `)
    expect(atLimit.diagnostics).toEqual([])
    expect(atLimit.keyframes[0]?.steps).toHaveLength(12)
    expect(readPreviewTree(toPreviewTreePayload(atLimit))).toBeDefined()

    const tooMany = parseArtifactHtml(`
      <style>
        @keyframes overflow {
          0%, 10%, 20%, 30%, 40%, 50%, 60% { opacity: 1; }
          70%, 80%, 90%, 95%, 98%, 100% { opacity: 0; }
        }
      </style>
    `)
    expect(tooMany.diagnostics).toEqual([
      { line: 3, reason: '@keyframes "overflow" exceeds the 12-step limit.' },
    ])
    expect(tooMany.keyframes).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(tooMany))).toBeDefined()
  })

  it('accepts embedded PNG, JPEG, GIF, and WebP data URIs up to maxImageCharacters and reports a size diagnostic when exceeded', () => {
    const mediumPayload = 'A'.repeat(150_000)
    for (const mime of [
      'image/png',
      'image/jpeg',
      'image/gif',
      'image/webp',
    ]) {
      const uri = `data:${mime};base64,${mediumPayload}`
      const parsed = parseArtifactHtml(`<img src="${uri}" alt="shot" />`)
      expect(parsed.diagnostics, mime).toEqual([])
      const tree = readPreviewTree(toPreviewTreePayload(parsed))
      expect(tree?.nodes[0]?.attributes, mime).toContainEqual({ name: 'src', value: uri })
    }

    const prefix = 'data:image/png;base64,'
    const exactLimit = `${prefix}${'A'.repeat(HTML_PREVIEW_LIMITS.maxImageCharacters - prefix.length)}`
    const parsedExact = parseArtifactHtml(`<img src="${exactLimit}" alt="exact" />`)
    expect(parsedExact.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsedExact))?.nodes[0]?.attributes).toContainEqual({ name: 'src', value: exactLimit })

    const oversized = `${exactLimit}A`
    const parsedOversized = parseArtifactHtml(`<img src="${oversized}" alt="huge" />`)
    expect(parsedOversized.diagnostics).toEqual([
      {
        line: 1,
        reason: `The embedded image src attribute on <img> exceeds the ${HTML_PREVIEW_LIMITS.maxImageCharacters}-character limit.`,
      },
    ])
    expect(parsedOversized.nodes[0]?.attributes).toEqual([
      { name: 'alt', value: 'huge' },
    ])

    // Worker output with an oversized image src is also rejected by the host protocol validator.
    const tamperedTree = toPreviewTreePayload(parsedExact)
    tamperedTree.nodes[0]!.attributes = [
      { name: 'src', value: oversized },
    ]
    expect(readPreviewTree(tamperedTree)).toBeUndefined()

    // Disallowed schemes and MIME types still report the unsupported-attribute diagnostic even when long.
    for (const badSrc of [
      `data:image/svg+xml;base64,${'A'.repeat(HTML_PREVIEW_LIMITS.maxImageCharacters)}`,
      `data:image/bmp;base64,${mediumPayload}`,
      'https://example.com/shot.png',
    ]) {
      const parsedBad = parseArtifactHtml(`<img src="${badSrc}" />`)
      expect(parsedBad.diagnostics[0]?.reason, badSrc.slice(0, 32)).toContain('Unsupported src attribute')
    }
  })

  it('allows CSS custom properties and color-mix on SVG fill/stroke attributes while blocking url() and nested var()', () => {
    const markup = `
      <style>:root { --primary: #0f766e; --border: #d6d3cd; }</style>
      <svg viewBox="0 0 100 40">
        <line x1="0" y1="20" x2="100" y2="20" stroke="var(--border)" />
        <rect id="bar" x="4" y="4" width="20" height="12" fill="var(--primary)" stroke="var(--border, #999)" />
        <text x="4" y="34" fill="color-mix(in srgb, var(--primary) 60%, #000)">Label</text>
      </svg>
    `
    const parsed = parseArtifactHtml(markup)
    expect(parsed.diagnostics).toEqual([])
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const rectId = parsed.nodes.find(node => node.tag === 'rect')!.id
    const targets = projectionUpdateTargets(parsed.nodes)
    expect(readProjectionPatches([
      { nodeId: rectId, attribute: 'fill', value: 'var(--accent, #0f766e)' },
      { nodeId: rectId, attribute: 'stroke', value: 'var(--border)' },
    ], targets)).toHaveLength(2)
    expect(readProjectionPatches([
      { nodeId: rectId, attribute: 'fill', value: 'url(#evil)' },
    ], targets)).toBeUndefined()

    for (const badSvg of [
      '<svg><rect fill="url(#evil)"></rect></svg>',
      '<svg><line stroke="url(https://evil.test/s.svg)"></line></svg>',
      '<svg><rect fill="var(--a, var(--b))"></rect></svg>',
      '<svg><rect fill="var(--1bad)"></rect></svg>',
      '<svg><rect fill="fixed"></rect></svg>',
      '<div fill="var(--primary)">No</div>',
      '<div stroke="var(--border)">No</div>',
    ]) {
      expect(parseArtifactHtml(badSvg).diagnostics.length, badSvg).toBeGreaterThan(0)
    }
  })

  it('allows ARIA radiogroup, radio, and aria-checked attributes, selectors, and patches', () => {
    const markup = `
      <style>[role="radio"][aria-checked="true"] { font-weight: 600; }</style>
      <div role="radiogroup" aria-label="Range">
        <button id="r1" type="button" role="radio" aria-checked="true">7d</button>
        <button id="r2" type="button" role="radio" aria-checked="false">30d</button>
        <button id="r3" type="button" role="radio" aria-checked="mixed">Custom</button>
      </div>
    `
    const parsed = parseArtifactHtml(markup)
    expect(parsed.diagnostics).toEqual([])
    expect(parsed.style[0]?.selector).toBe('[role="radio"][aria-checked="true"]')
    expect(readPreviewTree(toPreviewTreePayload(parsed))).toBeDefined()

    const r2Id = parsed.nodes.find(node => node.attributes.some(attr => attr.name === 'id' && attr.value === 'r2'))!.id
    const targets = projectionUpdateTargets(parsed.nodes)
    expect(readProjectionPatches([
      { nodeId: r2Id, attribute: 'aria-checked', value: 'true' },
      { nodeId: r2Id, attribute: 'aria-checked', value: 'mixed' },
      { nodeId: r2Id, attribute: 'aria-checked', value: null },
    ], targets)).toHaveLength(3)
    expect(readProjectionPatches([
      { nodeId: r2Id, attribute: 'aria-checked', value: 'yes' },
    ], targets)).toBeUndefined()

    expect(parseArtifactHtml('<div role="application">No</div>').diagnostics.length).toBeGreaterThan(0)
    expect(parseArtifactHtml('<button role="radio" aria-checked="yes">No</button>').diagnostics.length).toBeGreaterThan(0)
  })

  it('counts merged parse5 text nodes accurately and drops inter-element formatting whitespace while preserving inline and preformatted spaces', () => {
    // Many entity/newline chunks inside `<style>`, `<p>`, and foster-parented `<table>`
    // text trigger >8,000 parse5 `insertText` / `insertTextBefore` callbacks while
    // creating only a handful of DOM nodes.
    const manyChunks = `<style>p { color: teal; }\n${'/* x */\n'.repeat(1500)}</style><p>${'a&amp;'.repeat(4500)}</p><table>${'b&amp;'.repeat(100)}<tr><td>ok</td></tr></table>`
    const chunked = parseArtifactHtml(manyChunks)
    expect(chunked.diagnostics).toEqual([])
    expect(chunked.nodes.some(node => node.tag === '#text' && node.text?.startsWith('b&b&'))).toBe(true)

    // Pretty-printed SVG/table/block indentation does not exhaust the 2,000-node budget.
    const prettyRows = Array.from({ length: 400 }, (_, i) => `      <tr>\n        <td>${i}</td>\n      </tr>`).join('\n')
    const prettyDoc = parseArtifactHtml(`<div>\n  <table>\n    <tbody>\n${prettyRows}\n    </tbody>\n  </table>\n</div>`)
    expect(prettyDoc.diagnostics).toEqual([])
    // 1 div + 1 table + 1 tbody + 400 * (tr + td + #text) = 1203 (well under 2000).
    expect(prettyDoc.nodes).toHaveLength(1203)

    // Inline spaces between sibling inline elements and whitespace inside `<pre>`, `<code>`, `<textarea>`, `<text>`, and `<tspan>` stay intact,
    // while formatting whitespace directly under `<svg>` and `<g>` is dropped.
    const preserved = parseArtifactHtml(`
      <p><strong>Hello</strong> <span>world</span></p>
      <div>
        <button>One</button>
        <button>Two</button>
      </div>
      <pre>\n  line 1\n  line 2\n</pre>
      <code>  code  </code>
      <textarea>  note\n  two</textarea>
      <svg>
        <g>
          <text>  spaced  <tspan>  inner  </tspan></text>
        </g>
      </svg>
    `)
    expect(preserved.diagnostics).toEqual([])
    const texts = preserved.nodes.filter(node => node.tag === '#text').map(node => node.text)
    expect(texts).toContain(' ')
    expect(texts.some(t => t !== undefined && t.includes('\n') && t.trim() === '')).toBe(true)
    expect(texts).toContain('  line 1\n  line 2\n')
    expect(texts).toContain('  code  ')
    expect(texts).toContain('  note\n  two')
    expect(texts).toContain('  spaced  ')
    expect(texts).toContain('  inner  ')
    const svgId = preserved.nodes.find(node => node.tag === 'svg')!.id
    const gId = preserved.nodes.find(node => node.tag === 'g')!.id
    expect(preserved.nodes.filter(node => node.tag === '#text' && (node.parentId === svgId || node.parentId === gId))).toEqual([])
  })
})
