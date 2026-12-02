// Build-time validation of rendered Mermaid cards, Pele diagram types,
// pre-mount aspect-ratio hints, non-Mermaid page asset isolation, and diagram
// click links across site/public.

import { readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { relative, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { stripMermaidSeriesOverrides } from '../frontend/src/lib/mermaidPreprocess.ts'
import {
  buildSitePeleRenderOptions,
  MERMAID_MAX_EDGES,
  MERMAID_SOURCE_LIMIT,
} from '../frontend/src/lib/mermaidRenderOptions.ts'
import { classifySiteDiagramHref, sanitizePeleSvgForSite } from '../frontend/src/lib/mermaidSanitizeCore.ts'
import { ROOT, walkFilesByExtension, withDocument } from './built-site.mjs'
import { hashMermaidSource } from './prepare-site-diagrams.mjs'

const JSDELIVR_MERMAID_RE = /cdn\.jsdelivr\.net\/npm\/mermaid/i
const POSITIVE_INT_RE = /^[1-9]\d*$/

let cachedPeleLazyPromise = null

async function loadPeleLazy() {
  if (!cachedPeleLazyPromise) {
    const requireFromFrontend = createRequire(new URL('../frontend/package.json', import.meta.url))
    const peleLazyPath = requireFromFrontend.resolve('pele/lazy')
    cachedPeleLazyPromise = import(pathToFileURL(peleLazyPath).href)
  }
  return cachedPeleLazyPromise
}

function collectHtmlIds(html) {
  const ids = new Set()
  const pattern = /\bid=(?:"([^"]+)"|'([^']+)'|([^\s"'=<>`/]+))/gi
  let match = pattern.exec(html)
  while (match !== null) {
    ids.add(match[1] ?? match[2] ?? match[3])
    match = pattern.exec(html)
  }
  return ids
}

function htmlRelToRoute(rel) {
  if (rel === 'index.html')
    return '/'
  if (rel.endsWith('/index.html'))
    return `/${rel.slice(0, -'index.html'.length)}`
  return `/${rel}`
}

function parseStyleCustomProperty(styleText, propertyName) {
  if (!styleText)
    return null
  const escaped = propertyName.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const match = new RegExp(`(?:^|;|\\s)${escaped}\\s*:\\s*([^;]+)`).exec(styleText)
  return match
    ? match[1].trim()
    : null
}

function stripSurroundingQuotes(raw) {
  const trimmed = raw.trim()
  if (trimmed.length >= 2 && trimmed.startsWith('"') && trimmed.endsWith('"'))
    return trimmed.slice(1, -1)
  return trimmed
}

function collectLinksFromMapOrObject(container, out, walk) {
  const values = container instanceof Map
    ? container.values()
    : Object.values(container)
  for (const entry of values) {
    if (typeof entry === 'string') {
      out.add(stripSurroundingQuotes(entry))
    }
    else if (entry && typeof entry === 'object') {
      if (typeof entry.url === 'string')
        out.add(stripSurroundingQuotes(entry.url))
      else
        walk(entry)
    }
  }
}

/**
 * Extract every declared diagram link from both Pele's parsed AST and
 * `RenderResult.links`. Skips array-valued `links` properties (which hold graph
 * edges in `sankey` and `wardley`) and unquotes `StateLink.url` entries.
 */
function collectAllDiagramLinks(ast, renderedLinks) {
  const collected = new Set()
  const seen = new WeakSet()

  const walk = (value) => {
    if (!value || typeof value !== 'object')
      return
    if (seen.has(value))
      return
    seen.add(value)

    if (value instanceof Map) {
      for (const entry of value.values())
        walk(entry)
      return
    }
    if (Array.isArray(value)) {
      for (const item of value)
        walk(item)
      return
    }
    for (const [key, propValue] of Object.entries(value)) {
      if (key === 'link' && typeof propValue === 'string') {
        collected.add(stripSurroundingQuotes(propValue))
        continue
      }
      if (key === 'links') {
        if (Array.isArray(propValue))
          continue
        if (propValue && typeof propValue === 'object')
          collectLinksFromMapOrObject(propValue, collected, walk)
        continue
      }
      walk(propValue)
    }
  }

  walk(ast)

  if (Array.isArray(renderedLinks)) {
    for (const entry of renderedLinks) {
      if (typeof entry === 'string')
        collected.add(stripSurroundingQuotes(entry))
      else if (entry && typeof entry === 'object' && typeof entry.url === 'string')
        collected.add(stripSurroundingQuotes(entry.url))
      else if (entry && typeof entry === 'object' && typeof entry.href === 'string')
        collected.add(stripSurroundingQuotes(entry.href))
    }
  }

  return [...collected]
}

function normalizeSiteTargetRoute(rawPath, currentRoute) {
  if (rawPath === '')
    return currentRoute
  if (rawPath.endsWith('/') || /\.[a-z0-9]+$/i.test(rawPath))
    return rawPath
  return `${rawPath}/`
}

/**
 * Validate every Mermaid diagram card, diagram link, dimension hint, and
 * non-Mermaid page asset boundary across built HTML files in `publicDir`.
 */
export async function verifySiteMermaidDiagrams(publicDir, { registeredTypes = [], dimensions } = {}) {
  const htmlFiles = walkFilesByExtension(publicDir, '.html').sort()
  const pageIds = new Map()
  const pages = []

  for (const file of htmlFiles) {
    const rel = relative(publicDir, file).replace(/\\/g, '/')
    const html = readFileSync(file, 'utf8')
    const route = htmlRelToRoute(rel)
    if (!/<meta\s+http-equiv=["']?refresh["']?\b/i.test(html))
      pageIds.set(route, collectHtmlIds(html))
    pages.push({ rel, route, html })
  }

  const designTokens = JSON.parse(readFileSync(resolve(ROOT, 'contracts/design-tokens.json'), 'utf8'))
  const renderOptions = buildSitePeleRenderOptions({
    fontFamily: designTokens.typography.sansStack,
    fontFamilyMono: designTokens.typography.monoFallbackStack,
  })
  const registeredSet = new Set(registeredTypes)
  const peleLazy = await loadPeleLazy()
  const errors = []

  for (const { rel, route, html } of pages) {
    if (JSDELIVR_MERMAID_RE.test(html))
      errors.push(`${rel}: must not load third-party jsDelivr Mermaid script`)

    const inspected = withDocument(html, (document) => {
      const cards = Array.from(document.querySelectorAll('[data-lm-mermaid-card]')).map((card) => {
        const header = card.querySelector('.lm-mermaid-header')
        const sourceEl = card.querySelector('[data-lm-mermaid-source-text]')
        const stageEl = card.querySelector('[data-lm-mermaid-stage]')
        return {
          hasHeaderIgnore: Boolean(header?.hasAttribute('data-pagefind-ignore')),
          hasSourceEl: Boolean(sourceEl),
          source: sourceEl?.textContent ?? '',
          stageStyle: stageEl?.getAttribute('style') ?? '',
        }
      })
      const hasMermaidScript = Array.from(document.querySelectorAll('script[src]')).some(
        el => (el.getAttribute('src') ?? '').includes('/js/generated/mermaid-card'),
      )
      const hasDiagramPaletteCss = Array.from(document.querySelectorAll('link[rel~="stylesheet"][href]')).some(
        el => (el.getAttribute('href') ?? '').includes('diagram-palette'),
      )
      return { cards, hasMermaidScript, hasDiagramPaletteCss }
    })

    if (inspected.cards.length === 0) {
      if (inspected.hasMermaidScript)
        errors.push(`${rel}: non-Mermaid page must not load /js/generated/mermaid-card script`)
      if (inspected.hasDiagramPaletteCss)
        errors.push(`${rel}: non-Mermaid page must not load diagram-palette stylesheet`)
      continue
    }

    for (let i = 0; i < inspected.cards.length; i++) {
      const card = inspected.cards[i]
      const label = `${rel} (diagram #${i + 1})`

      if (!card.hasHeaderIgnore)
        errors.push(`${label}: .lm-mermaid-header must carry data-pagefind-ignore`)

      if (!card.hasSourceEl || !card.source.trim()) {
        errors.push(`${label}: missing or empty [data-lm-mermaid-source-text]`)
        continue
      }

      const rawW = parseStyleCustomProperty(card.stageStyle, '--lm-mermaid-w')
      const rawH = parseStyleCustomProperty(card.stageStyle, '--lm-mermaid-h')
      if (!rawW || !POSITIVE_INT_RE.test(rawW) || !rawH || !POSITIVE_INT_RE.test(rawH)) {
        errors.push(`${label}: [data-lm-mermaid-stage] must carry positive integer --lm-mermaid-w and --lm-mermaid-h inline styles`)
      }
      else if (dimensions) {
        const hash = hashMermaidSource(card.source)
        const expected = dimensions[hash]
        if (!expected) {
          errors.push(`${label}: missing dimension entry in mermaid_diagrams.json for hash ${hash}`)
        }
        else if (Number(rawW) !== expected.width || Number(rawH) !== expected.height) {
          errors.push(
            `${label}: stage dimensions (${rawW}x${rawH}) do not match mermaid_diagrams.json (${expected.width}x${expected.height})`,
          )
        }
      }

      const preprocessed = stripMermaidSeriesOverrides(card.source)
      let rendered
      try {
        rendered = await peleLazy.renderAsync(preprocessed, renderOptions)
        sanitizePeleSvgForSite(rendered.svg)
      }
      catch (err) {
        const detail = err instanceof Error
          ? err.message
          : String(err)
        errors.push(`${label}: Mermaid render or sanitization failed: ${detail}`)
        continue
      }

      if (!registeredSet.has(rendered.type)) {
        errors.push(
          `${label}: diagram type ${JSON.stringify(rendered.type)} is absent from registeredTypes [${[...registeredSet].join(', ')}]`,
        )
      }

      let ast = null
      try {
        ast = peleLazy.parse(preprocessed, {
          limit: MERMAID_SOURCE_LIMIT,
          maxEdges: MERMAID_MAX_EDGES,
        })
      }
      catch (err) {
        const detail = err instanceof Error
          ? err.message
          : String(err)
        errors.push(`${label}: Pele AST parse failed after render: ${detail}`)
        continue
      }

      const rawLinks = collectAllDiagramLinks(ast, rendered.links)
      for (const rawHref of rawLinks) {
        const classified = classifySiteDiagramHref(rawHref)
        if (classified === null) {
          errors.push(`${label}: disallowed diagram link ${JSON.stringify(rawHref)}`)
          continue
        }
        if (classified.kind === 'external')
          continue

        const [rawPathAndQuery, rawFragment] = classified.href.split('#', 2)
        const rawPath = rawPathAndQuery.split('?', 1)[0]
        const targetRoute = normalizeSiteTargetRoute(rawPath, route)
        const ids = pageIds.get(targetRoute)
        if (!ids) {
          errors.push(`${label}: broken diagram link ${JSON.stringify(classified.href)} (target page ${targetRoute} not found)`)
          continue
        }
        if (rawFragment) {
          let fragment = rawFragment
          try {
            fragment = decodeURIComponent(rawFragment)
          }
          catch {
            // Keep raw fragment if percent-decoding fails.
          }
          if (!ids.has(fragment))
            errors.push(`${label}: broken diagram link ${JSON.stringify(classified.href)} (missing #${fragment} on ${targetRoute})`)
        }
      }
    }
  }

  return errors
}
