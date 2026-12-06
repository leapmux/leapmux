import { describe, expect, it } from 'vitest'
import { parseArtifactHtml } from './artifactHtmlParser'
import { HTML_PREVIEW_LIMITS, projectionUpdateTargets } from './artifactHtmlProtocol'
import { readPreviewTree, readProjectionPatches } from './artifactHtmlValidation'

describe('parseArtifactHtml', () => {
  it('separates inert markup, typed style rules, SVG, and classic scripts', () => {
    const document = parseArtifactHtml(`
      <style>.badge {color: teal; animation-name: pulse} @keyframes pulse {from {opacity: 0} to {opacity: 1}}</style>
      <p class="badge">Queued</p><svg viewBox="0 0 10 10"><circle id="dot" r="3"></circle></svg>
      <script>document.getElementById('dot').setAttribute('r', 5)</script>
    `)
    expect(document.diagnostic).toBeUndefined()
    expect(document.scripts).toMatchObject([
      { line: 4 },
    ])
    expect(document.nodes.find(node => node.tag === 'circle')?.attributes).toContainEqual({ name: 'r', value: '3' })
    expect(document.style[0]?.selector).toBe('.badge')
    expect(document.keyframes[0]?.steps.map(step => step.percent)).toEqual([0, 100])
    expect(readPreviewTree({ ...document, scripts: true })).toBeDefined()
  })

  it('reports an unsupported external resource at its source line and preserves safe content', () => {
    const document = parseArtifactHtml('<h1>Safe view</h1>\n<link rel="stylesheet" href="https://example.test/style.css">\n<p>Still here</p>')
    expect(document.diagnostic).toMatchObject({ line: 2 })
    expect(document.nodes.flatMap(node => node.text ?? [])).toEqual(expect.arrayContaining(['Safe view', 'Still here']))
    expect(document.nodes.some(node => node.attributes.some(attribute => attribute.name === 'href'))).toBe(false)
  })

  it('validates attributes on transparent wrappers at their source lines', () => {
    const parsed = parseArtifactHtml('<!doctype html>\n<html lang="en">\n<head><title>Report</title></head>\n<body\n  data-layout="compact"><p>Summary</p></body></html>')
    expect(parsed.diagnostic).toEqual({ line: 5, reason: 'Unsupported data-layout attribute on <body>.' })
    expect(parsed.nodes.slice(-2)).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('accepts exactly the projection limit with trailing comments and a stylesheet', () => {
    const markup = '<p>Row</p>'.repeat(HTML_PREVIEW_LIMITS.nodes / 2)
    const parsed = parseArtifactHtml(`${markup}<!-- report footer --><style>p {color: teal}</style>`)
    expect(parsed.diagnostic).toBeUndefined()
    expect(parsed.nodes).toHaveLength(HTML_PREVIEW_LIMITS.nodes)
    expect(parsed.style).toHaveLength(1)
  })

  it('caps HTML tree construction even for comments that never enter the projection', () => {
    const parsed = parseArtifactHtml(`<p>Summary</p>${'<!-- note -->'.repeat(HTML_PREVIEW_LIMITS.nodes * 4)}`)
    expect(parsed.diagnostic?.reason).toContain('HTML tree exceeds')
    expect(parsed.nodes).toMatchObject([
      { tag: 'p' },
      { tag: '#text', text: 'Summary' },
    ])
  })

  it('reports the number of nodes beyond the projection limit without returning them', () => {
    const document = parseArtifactHtml('<p>x</p>'.repeat(HTML_PREVIEW_LIMITS.nodes))
    expect(document.diagnostic?.reason).toContain('structure limit')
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
    expect(parsed.diagnostic).toBeUndefined()
    expect(parsed.style.map(rule => rule.selector)).toEqual(expect.arrayContaining([
      ':host',
      '*',
      '.card:hover',
      '.tab[aria-pressed="true"]',
      '.popover[data-open="false"]',
      'tr:last-child td',
      '.chip:not(.muted)',
    ]))
    expect(readPreviewTree({ ...parsed, scripts: false })).toBeDefined()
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
      expect(parseArtifactHtml(markup).diagnostic, markup).toBeDefined()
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
})
