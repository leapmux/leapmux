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

const VALID_MERMAID_HEAD = '<link rel="stylesheet" href="/css/page/diagram-palette-mermaid-card-panzoom-dialog.min.abc.css"><script defer src="/js/generated/mermaid-card.min.abc.js"></script>'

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
        VALID_MERMAID_HEAD,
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
        VALID_MERMAID_HEAD,
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toHaveLength(4)
    expect(errors[0]).toMatch(/^docs\/broken\/index\.html \(diagram #1\): Mermaid render or sanitization failed: /)
    expect(errors.slice(1)).toEqual([
      'docs/broken/index.html (diagram #2): missing or empty [data-lm-mermaid-source-text]',
      'docs/broken/index.html (diagram #3): missing or empty [data-lm-mermaid-source-text]',
      'docs/broken/index.html (diagram #4): diagram type "pie" is absent from registeredTypes [flowchart]',
    ])
  })

  it('reports broken page-only routes and broken #fragment targets in diagram links', async () => {
    const missingPage = 'flowchart LR\n  A --> B\n  click A "/docs/missing/"'
    const missingHash = 'flowchart LR\n  A --> B\n  click A "/docs/target/#missing"'
    const publicDir = scratch.create('verify-diagrams-broken-links')
    writeFiles(publicDir, {
      'docs/target/index.html': makePage('<h1 id="present">Target</h1>'),
      'docs/links/index.html': makePage(makeCard(missingPage) + makeCard(missingHash), VALID_MERMAID_HEAD),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toEqual([
      'docs/links/index.html (diagram #1): broken diagram link "/docs/missing/" (target page /docs/missing/ not found)',
      'docs/links/index.html (diagram #2): broken diagram link "/docs/target/#missing" (missing #missing on /docs/target/)',
    ])
  })

  it('preserves literal # in fragments, accepts static non-HTML targets, rejects phantom non-DOM ids, and verifies Mermaid stylesheets', async () => {
    const hashMissing = 'flowchart LR\n  A --> B\n  click A "/docs/target/#sec#missing"'
    const hashValid = 'flowchart LR\n  A --> B\n  click A "/docs/target/#x#y"'
    const staticAsset = 'flowchart LR\n  A --> B\n  click A "/config-reference.json"'
    const phantomId = 'flowchart LR\n  A --> B\n  click A "/docs/target/#phantom"'
    const publicDir = scratch.create('verify-diagrams-edge-cases')
    writeFiles(publicDir, {
      'config-reference.json': '{"keys":[]}',
      'docs/target/index.html': makePage([
        '<h1 id="sec">Section</h1>',
        '<h2 id="x#y">Literal Hash</h2>',
        '<div data-hextra-search-id="phantom"></div>',
        '<pre><code>id="phantom"</code></pre>',
        '<script>const s = "id=phantom";</script>',
      ].join('')),
      'docs/check/index.html': makePage(
        makeCard(hashMissing) + makeCard(hashValid) + makeCard(staticAsset) + makeCard(phantomId),
        '<link rel="stylesheet" href="/css/page/diagram-palette.min.abc.css">',
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toEqual([
      'docs/check/index.html: Mermaid page must load /js/generated/mermaid-card script',
      'docs/check/index.html: Mermaid page must load mermaid-card stylesheet',
      'docs/check/index.html: Mermaid page must load panzoom-dialog stylesheet',
      'docs/check/index.html (diagram #1): broken diagram link "/docs/target/#sec#missing" (missing #sec#missing on /docs/target/)',
      'docs/check/index.html (diagram #4): broken diagram link "/docs/target/#phantom" (missing #phantom on /docs/target/)',
    ])
  })

  it('inspects overwritten stateDiagram-v2 rootDoc click statements, ignores non-link sequence properties, and verifies class/gantt/c4/internal-link targets', async () => {
    const overwrittenStateClick = [
      'stateDiagram-v2',
      '  [*] --> Ready',
      '  click Ready "javascript:alert(1)" "First"',
      '  click Ready "/docs/target/" "Second"',
    ].join('\n')
    const seqPropertiesWithLinkKey = [
      'sequenceDiagram',
      '  Client->>Hub: Hi',
      '  properties Client: {"meta": {"link": "not-a-url"}}',
    ].join('\n')
    const brokenClassLink = [
      'classDiagram',
      '  class Foo',
      '  click Foo href "/docs/missing-class/"',
    ].join('\n')
    const brokenGanttLink = [
      'gantt',
      '  dateFormat YYYY-MM-DD',
      '  section S',
      '  Task1 :t1, 2024-01-01, 2d',
      '  click t1 href "/docs/missing-gantt/"',
    ].join('\n')
    const brokenC4Link = [
      'C4Context',
      '  Person(p, "User", $link="/docs/missing-c4/")',
    ].join('\n')
    const brokenInternalLink = [
      'flowchart LR',
      '  A["/docs/missing-internal/"]:::internal-link --> B',
    ].join('\n')

    const publicDir = scratch.create('verify-diagrams-ast-dispatch')
    writeFiles(publicDir, {
      'docs/target/index.html': makePage('<h1>Target</h1>'),
      'docs/seq-props/index.html': makePage(makeCard(seqPropertiesWithLinkKey), VALID_MERMAID_HEAD),
      'docs/links/index.html': makePage(
        makeCard(overwrittenStateClick)
        + makeCard(brokenClassLink)
        + makeCard(brokenGanttLink)
        + makeCard(brokenC4Link)
        + makeCard(brokenInternalLink),
        VALID_MERMAID_HEAD,
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: [
        'flowchart',
        'sequence',
        'state',
        'class',
        'gantt',
        'c4',
      ],
    })
    expect(errors).toEqual([
      'docs/links/index.html (diagram #1): disallowed diagram link "javascript:alert(1)"',
      'docs/links/index.html (diagram #2): broken diagram link "/docs/missing-class/" (target page /docs/missing-class/ not found)',
      'docs/links/index.html (diagram #3): broken diagram link "/docs/missing-gantt/" (target page /docs/missing-gantt/ not found)',
      'docs/links/index.html (diagram #4): broken diagram link "/docs/missing-c4/" (target page /docs/missing-c4/ not found)',
      'docs/links/index.html (diagram #5): broken diagram link "/docs/missing-internal/" (target page /docs/missing-internal/ not found)',
    ])
  })

  it('rejects disallowed diagram links across flowchart click, sequence link, and stateDiagram-v2 click', async () => {
    const cases = [
      ['relative path', 'flowchart LR\n  A --> B\n  click A "install-and-desktop/"', 'install-and-desktop/'],
      ['bare fragment', 'flowchart LR\n  A --> B\n  click A "#sec"', '#sec'],
      ['protocol-relative', 'flowchart LR\n  A --> B\n  click A "//evil.example/x"', '//evil.example/x'],
      ['backslash path', 'flowchart LR\n  A --> B\n  click A "/\\\\evil.example/x"', '/\\\\evil.example/x'],
      // Pele's flowchart parser sanitizes javascript: URLs to about:blank before AST inspection; verifySiteMermaidDiagrams rejects about:blank too.
      ['javascript scheme in flowchart', 'flowchart LR\n  A --> B\n  click A "javascript:alert(1)"', 'about:blank'],
      ['disallowed sequence link', 'sequenceDiagram\n  Client->>Hub: Hi\n  link Client: Bad @ //evil.example/seq', '//evil.example/seq'],
      ['disallowed state click', 'stateDiagram-v2\n  [*] --> Ready\n  click Ready "javascript:alert(1)" "Bad"', 'javascript:alert(1)'],
    ]

    for (const [label, source, expectedHref] of cases) {
      const publicDir = scratch.create('verify-diagrams-disallowed')
      writeFiles(publicDir, {
        'docs/page/index.html': makePage(makeCard(source), VALID_MERMAID_HEAD),
      })
      const errors = await verifySiteMermaidDiagrams(publicDir, {
        registeredTypes: ['flowchart', 'sequence', 'state'],
      })
      expect(errors, label).toEqual([
        `docs/page/index.html (diagram #1): disallowed diagram link ${JSON.stringify(expectedHref)}`,
      ])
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
        VALID_MERMAID_HEAD,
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
    expect(errors).toEqual([
      'docs/bad-card/index.html (diagram #1): .lm-mermaid-header must carry data-pagefind-ignore',
      'docs/bad-card/index.html (diagram #1): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/bad-card/index.html (diagram #2): stage dimensions (420x180) do not match mermaid_diagrams.json (500x220)',
      'index.html: non-Mermaid page must not load /js/generated/mermaid-card script',
      'index.html: non-Mermaid page must not load diagram-palette stylesheet',
    ])
  })

  it('verifies agentflow-beta, composite stateDiagram-v2, multi-link sequenceDiagram JSON, C4 System_Boundary/Rel links, and sankey-beta default AST branch', async () => {
    const agentflow = [
      'agentflow-beta',
      '  A["Agent"] --> B["Tool"]',
      '  click A "/docs/missing-agentflow/"',
    ].join('\n')
    const compositeState = [
      'stateDiagram-v2',
      '  state Outer {',
      '    [*] --> Inner',
      '  }',
      '  click Inner href "/docs/missing-nested-state/"',
    ].join('\n')
    const seqMultiLinks = [
      'sequenceDiagram',
      '  Client->>Hub: Hi',
      '  links Client: {"Docs": "/docs/target/", "Missing": "/docs/missing-seq/"}',
    ].join('\n')
    const c4BoundaryAndRel = [
      'C4Context',
      '  System_Boundary(b1, "Boundary", $link="/docs/missing-boundary/") {',
      '    System(s1, "Sys1")',
      '    System(s2, "Sys2")',
      '  }',
      '  Rel(s1, s2, "Calls", $link="/docs/missing-rel/")',
    ].join('\n')
    const sankey = [
      'sankey-beta',
      'A,B,10',
      'B,C,5',
    ].join('\n')

    const publicDir = scratch.create('verify-diagrams-more-ast')
    writeFiles(publicDir, {
      'docs/target/index.html': makePage('<h1>Target</h1>'),
      'docs/sankey/index.html': makePage(makeCard(sankey), VALID_MERMAID_HEAD),
      'docs/typed/index.html': makePage(
        makeCard(agentflow)
        + makeCard(compositeState)
        + makeCard(seqMultiLinks)
        + makeCard(c4BoundaryAndRel),
        VALID_MERMAID_HEAD,
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: [
        'agentflow',
        'state',
        'sequence',
        'c4',
        'sankey',
      ],
    })
    expect(errors).toEqual([
      'docs/typed/index.html (diagram #1): broken diagram link "/docs/missing-agentflow/" (target page /docs/missing-agentflow/ not found)',
      'docs/typed/index.html (diagram #2): broken diagram link "/docs/missing-nested-state/" (target page /docs/missing-nested-state/ not found)',
      'docs/typed/index.html (diagram #3): broken diagram link "/docs/missing-seq/" (target page /docs/missing-seq/ not found)',
      'docs/typed/index.html (diagram #4): broken diagram link "/docs/missing-boundary/" (target page /docs/missing-boundary/ not found)',
      'docs/typed/index.html (diagram #4): broken diagram link "/docs/missing-rel/" (target page /docs/missing-rel/ not found)',
    ])
  })

  it('checks missing Mermaid script, non-Mermaid pages loading mermaid-card or panzoom-dialog CSS, and body prose mentioning asset names', async () => {
    const flow = 'flowchart LR\n  A --> B'
    const publicDir = scratch.create('verify-diagrams-assets')
    writeFiles(publicDir, {
      'docs/no-script/index.html': makePage(
        makeCard(flow),
        '<link rel="stylesheet" href="/css/page/diagram-palette-mermaid-card-panzoom-dialog.min.abc.css">',
      ),
      'docs/leaked-css/index.html': makePage(
        '<p>No diagram here.</p>',
        '<link rel="stylesheet" href="/css/page/mermaid-card.min.abc.css"><link rel="stylesheet" href="/css/page/panzoom-dialog.min.abc.css">',
      ),
      'docs/prose-only/index.html': makePage(
        '<p>The diagram-palette, mermaid-card, and panzoom-dialog assets plus /js/generated/mermaid-card are only loaded on Mermaid pages.</p>',
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
    })
    expect(errors).toEqual([
      'docs/leaked-css/index.html: non-Mermaid page must not load mermaid-card stylesheet',
      'docs/leaked-css/index.html: non-Mermaid page must not load panzoom-dialog stylesheet',
      'docs/no-script/index.html: Mermaid page must load /js/generated/mermaid-card script',
    ])
  })

  it('validates missing dimension hashes and boundary stageStyle declarations', async () => {
    const flow = 'flowchart LR\n  A --> B'
    const flowHash = hashMermaidSource(flow)
    const publicDir = scratch.create('verify-diagrams-dims')
    writeFiles(publicDir, {
      'docs/missing-hash/index.html': makePage(makeCard(flow), VALID_MERMAID_HEAD),
      'docs/styles/index.html': makePage(
        makeCard(flow, { stageStyle: '--lm-mermaid-w:0;--lm-mermaid-h:180' })
        + makeCard(flow, { stageStyle: '--lm-mermaid-w:-10;--lm-mermaid-h:180' })
        + makeCard(flow, { stageStyle: '--lm-mermaid-w:420.5;--lm-mermaid-h:180' })
        + makeCard(flow, { stageStyle: '--lm-mermaid-w:auto;--lm-mermaid-h:180' })
        + makeCard(flow, { stageStyle: '--lm-mermaid-w:420' })
        + makeCard(flow, { stageStyle: 'color: red; --lm-mermaid-w : 420 ; --lm-mermaid-h : 180 ; border: 1px solid' }),
        VALID_MERMAID_HEAD,
      ),
    })

    const missingHashErrors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
      dimensions: {},
    })
    expect(missingHashErrors).toEqual([
      `docs/missing-hash/index.html (diagram #1): missing dimension entry in mermaid_diagrams.json for hash ${flowHash}`,
      'docs/styles/index.html (diagram #1): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #2): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #3): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #4): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #5): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      `docs/styles/index.html (diagram #6): missing dimension entry in mermaid_diagrams.json for hash ${flowHash}`,
    ])

    const validDimErrors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
      dimensions: {
        [flowHash]: { width: 420, height: 180 },
      },
    })
    expect(validDimErrors).toEqual([
      'docs/styles/index.html (diagram #1): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #2): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #3): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #4): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
      'docs/styles/index.html (diagram #5): [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles',
    ])
  })

  it('handles static asset fragments, trailing-slash omission, root routes, percent-encoded fragments, meta-refresh targets, and case-sensitive external schemes', async () => {
    const validTargets = [
      'flowchart LR',
      '  A["NoSlash"] --> B["NoSlashFrag"] --> C["Root"] --> D["RootFrag"] --> E["Encoded"] --> F["Http"]',
      '  click A "/docs/target"',
      '  click B "/docs/target#sec"',
      '  click C "/"',
      '  click D "/#top"',
      '  click E "/docs/target/#my%20sec"',
      '  click F "http://example.com"',
    ].join('\n')
    const staticFragment = 'flowchart LR\n  A --> B\n  click A "/config-reference.json#sec"'
    const metaRefreshTarget = 'flowchart LR\n  A --> B\n  click A "/docs/old/"'
    // Use sequenceDiagram so Pele preserves the raw uppercase scheme in the AST (flowchart lowercases URLs via URL()).
    const uppercaseScheme = 'sequenceDiagram\n  Client->>Hub: Hi\n  link Client: Upper @ HTTPS://example.com'

    const publicDir = scratch.create('verify-diagrams-link-edges')
    writeFiles(publicDir, {
      'index.html': makePage('<h1 id="top">Home</h1>'),
      'config-reference.json': '{"keys":[]}',
      'docs/target/index.html': makePage('<h1 id="sec">Sec</h1><h2 id="my sec">Encoded</h2>'),
      'docs/old/index.html': makePage('', '<meta http-equiv="refresh" content="0; url=/docs/target/">'),
      'docs/valid/index.html': makePage(makeCard(validTargets), VALID_MERMAID_HEAD),
      'docs/invalid/index.html': makePage(
        makeCard(staticFragment) + makeCard(metaRefreshTarget) + makeCard(uppercaseScheme),
        VALID_MERMAID_HEAD,
      ),
    })

    const errors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart', 'sequence'],
    })
    expect(errors).toEqual([
      'docs/invalid/index.html (diagram #1): broken diagram link "/config-reference.json#sec" (missing #sec on /config-reference.json)',
      'docs/invalid/index.html (diagram #2): broken diagram link "/docs/old/" (target page /docs/old/ not found)',
      'docs/invalid/index.html (diagram #3): disallowed diagram link "HTTPS://example.com"',
    ])
  })
})
