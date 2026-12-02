import { join } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import {
  createSiteRouteIndex,
  htmlRelToRoute,
  normalizeSiteTargetRoute,
  splitSiteHref,
} from './built-site.mjs'
import { scratchDirectories, writeFiles } from './test-support.mjs'
import { verifySiteMermaidDiagrams } from './verify-site-diagrams.mjs'
import { verifyInternalAnchors } from './verify-site-pages.mjs'

describe('htmlRelToRoute', () => {
  it('maps index pages to directory routes and preserves non-index HTML filenames', () => {
    expect(htmlRelToRoute('index.html')).toBe('/')
    expect(htmlRelToRoute('docs/a/index.html')).toBe('/docs/a/')
    expect(htmlRelToRoute('404.html')).toBe('/404.html')
    expect(htmlRelToRoute('docs/page.html')).toBe('/docs/page.html')
    expect(htmlRelToRoute('subindex.html')).toBe('/subindex.html')
    expect(htmlRelToRoute('docs/subindex.html')).toBe('/docs/subindex.html')
  })
})

describe('normalizeSiteTargetRoute', () => {
  it('normalizes trailing slashes, empty paths, root, and file extensions against the current route', () => {
    expect(normalizeSiteTargetRoute('/docs/target', '/docs/a/')).toBe('/docs/target/')
    expect(normalizeSiteTargetRoute('/docs/target/', '/docs/a/')).toBe('/docs/target/')
    expect(normalizeSiteTargetRoute('', '/docs/a/')).toBe('/docs/a/')
    expect(normalizeSiteTargetRoute('/', '/docs/a/')).toBe('/')
    expect(normalizeSiteTargetRoute('/config-reference.json', '/docs/a/')).toBe('/config-reference.json')
    expect(normalizeSiteTargetRoute('/404.html', '/docs/a/')).toBe('/404.html')
  })
})

describe('splitSiteHref', () => {
  it('splits paths, queries, percent-encoded fragments, malformed escapes, and empty strings', () => {
    expect(splitSiteHref('/docs/p/#hello%20world')).toEqual({
      rawPath: '/docs/p/',
      rawFragment: 'hello%20world',
      fragment: 'hello world',
    })
    expect(splitSiteHref('/docs/p/#100%ZZ')).toEqual({
      rawPath: '/docs/p/',
      rawFragment: '100%ZZ',
      fragment: '100%ZZ',
    })
    expect(splitSiteHref('/docs/p/?tab=1')).toEqual({
      rawPath: '/docs/p/',
      rawFragment: '',
      fragment: '',
    })
    expect(splitSiteHref('/docs/p/#a?b=1')).toEqual({
      rawPath: '/docs/p/',
      rawFragment: 'a?b=1',
      fragment: 'a?b=1',
    })
    expect(splitSiteHref('/docs/p/?tab=1#sec%2B1')).toEqual({
      rawPath: '/docs/p/',
      rawFragment: 'sec%2B1',
      fragment: 'sec+1',
    })
    expect(splitSiteHref('')).toEqual({
      rawPath: '',
      rawFragment: '',
      fragment: '',
    })
  })
})

describe('createSiteRouteIndex', () => {
  const scratch = scratchDirectories()
  afterEach(scratch.cleanup)

  it('returns an empty index for a missing or empty publicDir', () => {
    const emptyDir = scratch.create('built-site-empty')
    const missingDir = join(emptyDir, 'does-not-exist')

    for (const dir of [missingDir, emptyDir]) {
      const index = createSiteRouteIndex(dir)
      expect(index.htmlPages).toEqual([])
      expect([...index.staticRoutes]).toEqual([])
      expect(index.hasHtmlRoute('/')).toBe(false)
      expect(index.hasTarget('/')).toBe(false)
      expect(index.getPageDomIds('/')).toBeNull()
    }
  })

  it('indexes normal HTML routes and static assets while excluding meta-refresh redirects from targets and DOM IDs', () => {
    const publicDir = scratch.create('built-site-meta-refresh')
    writeFiles(publicDir, {
      'index.html': '<!doctype html><html><body><h1 id="home">Home</h1></body></html>',
      '404.html': '<!doctype html><html><body><h1 id="not-found">404</h1></body></html>',
      'config-reference.json': '{"schema_version":1}',
      'docs/page/index.html': '<!doctype html><html><body><div id=""></div><h1 id="sec">Section</h1><span id="note">Note</span></body></html>',
      'redir/double/index.html': '<!doctype html><html><head><meta http-equiv="refresh" content="0; url=/docs/page/"></head><body id="redir-d"></body></html>',
      'redir/single/index.html': '<!doctype html><html><head><meta http-equiv=\'refresh\' content=\'0; url=/docs/page/\'></head><body id="redir-s"></body></html>',
      'redir/unquoted/index.html': '<!doctype html><html><head><meta http-equiv=refresh content="0; url=/docs/page/"></head><body id="redir-u"></body></html>',
      'redir/mixed/index.html': '<!doctype html><html><head><meta HTTP-EQUIV=refresh content="0; url=/docs/page/"></head><body id="redir-m"></body></html>',
    })

    const index = createSiteRouteIndex(publicDir)

    // Normal HTML routes are both HTML routes and targets.
    expect(index.hasHtmlRoute('/')).toBe(true)
    expect(index.hasHtmlRoute('/404.html')).toBe(true)
    expect(index.hasHtmlRoute('/docs/page/')).toBe(true)
    expect(index.hasTarget('/')).toBe(true)
    expect(index.hasTarget('/404.html')).toBe(true)
    expect(index.hasTarget('/docs/page/')).toBe(true)

    // Static assets are targets, not HTML routes, and have no DOM IDs.
    expect(index.staticRoutes.has('/config-reference.json')).toBe(true)
    expect(index.hasHtmlRoute('/config-reference.json')).toBe(false)
    expect(index.hasTarget('/config-reference.json')).toBe(true)
    expect(index.getPageDomIds('/config-reference.json')).toBeNull()

    // Meta-refresh pages appear in htmlPages with isMetaRefresh: true, but are excluded from routes/targets/DOM IDs.
    for (const route of [
      '/redir/double/',
      '/redir/single/',
      '/redir/unquoted/',
      '/redir/mixed/',
    ]) {
      const page = index.htmlPages.find(entry => entry.route === route)
      expect(page, route).toBeDefined()
      expect(page.isMetaRefresh, route).toBe(true)
      expect(index.hasHtmlRoute(route), route).toBe(false)
      expect(index.hasTarget(route), route).toBe(false)
      expect(index.getPageDomIds(route), route).toBeNull()
    }

    // getPageDomIds skips empty id="" and caches the Set instance across calls.
    const firstIds = index.getPageDomIds('/docs/page/')
    expect(firstIds).toEqual(new Set(['sec', 'note']))
    expect(index.getPageDomIds('/docs/page/')).toBe(firstIds)
    expect(index.getPageDomIds('/docs/missing/')).toBeNull()
  })

  it('orders htmlPages deterministically regardless of write order', () => {
    const publicDir = scratch.create('built-site-sorted')
    writeFiles(publicDir, {
      'zebra.html': '<h1>Z</h1>',
      'docs/beta/index.html': '<h1>Beta</h1>',
      'docs/alpha/index.html': '<h1>Alpha</h1>',
      'index.html': '<h1>Home</h1>',
      'alpha.html': '<h1>A</h1>',
    })

    const index = createSiteRouteIndex(publicDir)
    expect(index.htmlPages.map(entry => entry.rel)).toEqual([
      'alpha.html',
      'docs/alpha/index.html',
      'docs/beta/index.html',
      'index.html',
      'zebra.html',
    ])
  })

  it('shares one route index across verifyInternalAnchors and verifySiteMermaidDiagrams', async () => {
    const publicDir = scratch.create('built-site-shared-index')
    const head = '<link rel="stylesheet" href="/css/page/diagram-palette-mermaid-card-panzoom-dialog.min.abc.css"><script defer src="/js/generated/mermaid-card.min.abc.js"></script>'
    const validFlow = [
      'flowchart LR',
      '  A["Good"] --> B["Bad"]',
      '  click A "/docs/target/#sec"',
      '  click B "/docs/target/#missing-diagram"',
    ].join('\n')
    const card = [
      '<figure class="lm-mermaid-card" data-lm-mermaid-card data-lm-mermaid-state="pending">',
      '  <div class="lm-mermaid-header" data-pagefind-ignore></div>',
      '  <div class="lm-mermaid-stage" data-lm-mermaid-stage data-pagefind-ignore style="--lm-mermaid-w:420;--lm-mermaid-h:180"></div>',
      `  <div class="lm-mermaid-source"><pre data-lm-mermaid-source-text><code>${validFlow}</code></pre></div>`,
      '</figure>',
    ].join('\n')

    writeFiles(publicDir, {
      'docs/target/index.html': '<!doctype html><html><body><h1 id="sec">Target</h1></body></html>',
      'docs/source/index.html': `<!doctype html><html><head>${head}</head><body><a href="/docs/target/#sec">good</a><a href="/docs/target/#missing-anchor">bad</a>${card}</body></html>`,
    })

    const siteIndex = createSiteRouteIndex(publicDir)
    const anchorErrors = verifyInternalAnchors(publicDir, { siteIndex })
    const cachedTargetIds = siteIndex.getPageDomIds('/docs/target/')
    const diagramErrors = await verifySiteMermaidDiagrams(publicDir, {
      registeredTypes: ['flowchart'],
      siteIndex,
    })

    expect(anchorErrors).toEqual([
      '/docs/source/: broken internal anchor link "/docs/target/#missing-anchor" (missing #missing-anchor on /docs/target/)',
    ])
    expect(diagramErrors).toEqual([
      'docs/source/index.html (diagram #1): broken diagram link "/docs/target/#missing-diagram" (missing #missing-diagram on /docs/target/)',
    ])
    expect(siteIndex.getPageDomIds('/docs/target/')).toBe(cachedTargetIds)
  })
})
