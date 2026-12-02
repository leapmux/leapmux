import { afterEach, describe, expect, it } from 'bun:test'
import { hashMermaidSource } from './prepare-site-diagrams.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { verifySiteMermaidDiagrams } from './verify-site-diagrams.mjs'

function makeCard(source, { headerIgnore = true, stageStyle = '--lm-mermaid-w:420;--lm-mermaid-h:180', includeSourceEl = true } = {}) {
  const escaped = source
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
  const ignoreAttr = headerIgnore
    ? ' data-pagefind-ignore'
    : ''
  const styleAttr = stageStyle
    ? ` style="${stageStyle}"`
    : ''
  const sourceBlock = includeSourceEl
    ? `<pre data-lm-mermaid-source-text><code>${escaped}</code></pre>`
    : '<pre><code>missing marker</code></pre>'
  return [
    '<figure class="lm-mermaid-card" data-lm-mermaid-card data-lm-mermaid-state="pending">',
    `  <div class="lm-mermaid-header"${ignoreAttr}></div>`,
    `  <div class="lm-mermaid-stage" data-lm-mermaid-stage data-pagefind-ignore${styleAttr}></div>`,
    `  <div class="lm-mermaid-source">${sourceBlock}</div>`,
    '</figure>',
  ].join('\n')
}

function makePage(body, headExtra = '') {
  return `<!doctype html><html><head>${headExtra}</head><body>${body}</body></html>`
}

describe('verifySiteMermaidDiagrams', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('accepts valid flowchart, sequence, and stateDiagram-v2 cards with matching dimensions, verified site/query/fragment/external links, and isolated non-Mermaid pages', async () => {
    const flow = [
      'flowchart LR',
      '  A["Target"] --> B["Query"]',
      '  B --> C["External"]',
      '  click A "/docs/target/"',
      '  click B "/docs/target/?q=1#sec"',
      '  click C "https://example.com"',
    ].join('\n')
    const seq = [
      'sequenceDiagram',
      '  Client->>Hub: Connect',
      '  link Client: Docs @ /docs/target/',
    ].join('\n')
    const state = [
      'stateDiagram-v2',
      '  [*] --> Ready',
      '  click Ready "/docs/target/" "Open target"',
    ].join('\n')

    const dimensions = {
      [hashMermaidSource(flow)]: { width: 420, height: 180 },
      [hashMermaidSource(seq)]: { width: 420, height: 180 },
      [hashMermaidSource(state)]: { width: 420, height: 180 },
    }

    const publicDir = scratch.create('verify-diagrams-valid')
    writeFiles(publicDir, {
      'index.html': makePage('<h1>Home</h1>'),
      'docs/target/index.html': makePage('<h1 id="sec">Target Section</h1>'),
      'docs/arch/index.html': makePage(
        makeCard(flow) + makeCard(seq) + makeCard(state),
        '<link rel="stylesheet" href="/css/page/diagram-palette.min.abc.css"><script defer src="/js/generated/mermaid-card.min.abc.js"></script>',
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart', 'sequence', 'state'],
      dimensions,
    })
    expect(errors).toEqual([])
  })

  it('rejects third-party jsDelivr Mermaid scripts', async () => {
    const publicDir = scratch.create('verify-diagrams-jsdelivr')
    writeFiles(publicDir, {
      'docs/page/index.html': makePage(
        '<p>Legacy</p>',
        '<script defer src="https://cdn.jsdelivr.net/npm/mermaid@11.12.2/dist/mermaid.min.js"></script>',
      ),
    })
    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toEqual(['docs/page/index.html: must not load third-party jsDelivr Mermaid script'])
  })

  it('reports broken Mermaid syntax, missing/empty source, and unregistered diagram types', async () => {
    const publicDir = scratch.create('verify-diagrams-invalid-content')
    writeFiles(publicDir, {
      'docs/broken/index.html': makePage(
        makeCard('not-a-valid-diagram @@@')
        + makeCard('   ')
        + makeCard('flowchart LR\n  A --> B', { includeSourceEl: false })
        + makeCard('pie title Pets\n  "Cats": 60\n  "Dogs": 40'),
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors.some(e => e.includes('diagram #1') && e.includes('render or sanitization failed'))).toBe(true)
    expect(errors.some(e => e.includes('diagram #2') && e.includes('missing or empty [data-lm-mermaid-source-text]'))).toBe(true)
    expect(errors.some(e => e.includes('diagram #3') && e.includes('missing or empty [data-lm-mermaid-source-text]'))).toBe(true)
    expect(errors.some(e => e.includes('diagram #4') && e.includes('"pie"') && e.includes('absent from registeredTypes'))).toBe(true)
  })

  it('reports broken page-only routes and broken #fragment targets in diagram links', async () => {
    const missingPage = 'flowchart LR\n  A --> B\n  click A "/docs/missing/"'
    const missingHash = 'flowchart LR\n  A --> B\n  click A "/docs/target/#missing"'
    const publicDir = scratch.create('verify-diagrams-broken-links')
    writeFiles(publicDir, {
      'docs/target/index.html': makePage('<h1 id="present">Target</h1>'),
      'docs/links/index.html': makePage(makeCard(missingPage) + makeCard(missingHash)),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toContain('docs/links/index.html (diagram #1): broken diagram link "/docs/missing/" (target page /docs/missing/ not found)')
    expect(errors).toContain('docs/links/index.html (diagram #2): broken diagram link "/docs/target/#missing" (missing #missing on /docs/target/)')
  })

  it('rejects disallowed diagram links across flowchart click, sequence link, and stateDiagram-v2 click', async () => {
    const cases = [
      ['relative path', 'flowchart LR\n  A --> B\n  click A "install-and-desktop/"'],
      ['bare fragment', 'flowchart LR\n  A --> B\n  click A "#sec"'],
      ['protocol-relative', 'flowchart LR\n  A --> B\n  click A "//evil.example/x"'],
      ['backslash path', 'flowchart LR\n  A --> B\n  click A "/\\\\evil.example/x"'],
      ['javascript scheme in flowchart', 'flowchart LR\n  A --> B\n  click A "javascript:alert(1)"'],
      ['disallowed sequence link', 'sequenceDiagram\n  Client->>Hub: Hi\n  link Client: Bad @ //evil.example/seq'],
      ['disallowed state click', 'stateDiagram-v2\n  [*] --> Ready\n  click Ready "javascript:alert(1)" "Bad"'],
    ]

    for (const [label, source] of cases) {
      const publicDir = scratch.create('verify-diagrams-disallowed')
      writeFiles(publicDir, {
        'docs/page/index.html': makePage(makeCard(source)),
      })
      const errors = await verifySiteMermaidDiagrams(publicDir, {
        registeredTypes: ['flowchart', 'sequence', 'state'],
      })
      expect(errors.some(e => e.includes('disallowed diagram link')), `${label}: ${JSON.stringify(errors)}`).toBe(true)
    }
  })

  it('reports missing header data-pagefind-ignore, missing/mismatched dimension hints, and non-Mermaid pages loading Mermaid assets', async () => {
    const source = 'flowchart LR\n  A --> B'
    const dimensions = {
      [hashMermaidSource(source)]: { width: 500, height: 220 },
    }
    const publicDir = scratch.create('verify-diagrams-attrs-isolation')
    writeFiles(publicDir, {
      'docs/bad-card/index.html': makePage(
        makeCard(source, { headerIgnore: false, stageStyle: '' })
        + makeCard(source, { stageStyle: '--lm-mermaid-w:420;--lm-mermaid-h:180' }),
      ),
      'index.html': makePage(
        '<h1>Home</h1>',
        '<link rel="stylesheet" href="/css/page/diagram-palette.min.abc.css"><script defer src="/js/generated/mermaid-card.min.abc.js"></script>',
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
      dimensions,
    })
    expect(errors).toContain('docs/bad-card/index.html (diagram #1): .lm-mermaid-header must carry data-pagefind-ignore')
    expect(errors).toContain('docs/bad-card/index.html (diagram #1): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles')
    expect(errors).toContain('docs/bad-card/index.html (diagram #2): stage dimensions (420x180) do not match mermaid_diagrams.json (500x220)')
    expect(errors).toContain('index.html: non-Mermaid page must not load /js/generated/mermaid-card script')
    expect(errors).toContain('index.html: non-Mermaid page must not load diagram-palette stylesheet')
  })
})
