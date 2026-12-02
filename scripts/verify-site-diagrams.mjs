// Build-time validation of rendered Mermaid cards, Pele diagram types,
// pre-mount aspect-ratio hints, non-Mermaid page asset isolation, and diagram
// click links across site/public.

import {
  MERMAID_MAX_EDGES,
  MERMAID_SOURCE_LIMIT,
} from '../frontend/src/lib/mermaidRenderOptions.ts'
import { classifySiteDiagramHref } from '../frontend/src/lib/mermaidSanitizeCore.ts'
import { createSiteRouteIndex, normalizeSiteTargetRoute, ROOT, splitSiteHref, withDocument } from './built-site.mjs'
import { createSiteDiagramRenderer, hashMermaidSource } from './prepare-site-diagrams.mjs'

const JSDELIVR_MERMAID_RE = /cdn\.jsdelivr\.net\/npm\/mermaid/i
const POSITIVE_INT_RE = /^[1-9]\d*$/
const MERMAID_SCRIPT_SUBSTRING = '/js/generated/mermaid-card'
const REQUIRED_MERMAID_STYLESHEETS = [
  'diagram-palette',
  'mermaid-card',
  'panzoom-dialog',
]
const MERMAID_PAGE_MARKER_RE = /data-lm-mermaid-card|\/js\/generated\/mermaid-card|diagram-palette|mermaid-card|panzoom-dialog/i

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

function addNodeMapLinks(nodes, out) {
  if (!(nodes instanceof Map))
    return
  for (const node of nodes.values()) {
    if (node && typeof node.link === 'string')
      out.add(stripSurroundingQuotes(node.link))
  }
}

function collectStateDocClickUrls(stmts, out) {
  if (!Array.isArray(stmts))
    return
  for (const stmt of stmts) {
    if (!stmt || typeof stmt !== 'object')
      continue
    if (stmt.stmt === 'click' && typeof stmt.url === 'string')
      out.add(stripSurroundingQuotes(stmt.url))
    if (Array.isArray(stmt.doc))
      collectStateDocClickUrls(stmt.doc, out)
  }
}

function collectNestedLinkValues(value, out, seen = new WeakSet()) {
  if (typeof value === 'string') {
    out.add(stripSurroundingQuotes(value))
    return
  }
  if (!value || typeof value !== 'object')
    return
  if (seen.has(value))
    return
  seen.add(value)
  if (value instanceof Map) {
    for (const entry of value.values())
      collectNestedLinkValues(entry, out, seen)
    return
  }
  if (Array.isArray(value)) {
    for (const entry of value)
      collectNestedLinkValues(entry, out, seen)
    return
  }
  if (typeof value.url === 'string') {
    out.add(stripSurroundingQuotes(value.url))
    return
  }
  if (typeof value.href === 'string') {
    out.add(stripSurroundingQuotes(value.href))
    return
  }
  for (const entry of Object.values(value))
    collectNestedLinkValues(entry, out, seen)
}

function extractRenderedLinkHref(entry) {
  if (typeof entry === 'string')
    return stripSurroundingQuotes(entry)
  if (entry && typeof entry === 'object') {
    if (typeof entry.url === 'string')
      return stripSurroundingQuotes(entry.url)
    if (typeof entry.href === 'string')
      return stripSurroundingQuotes(entry.href)
  }
  return null
}

function collectAstDiagramLinks(ast, out) {
  if (!ast || typeof ast !== 'object')
    return
  switch (ast.type) {
    case 'flowchart':
      addNodeMapLinks(ast.nodes, out)
      break
    case 'agentflow':
      addNodeMapLinks(ast.nodes, out)
      addNodeMapLinks(ast.connectors, out)
      break
    case 'class':
      addNodeMapLinks(ast.classes, out)
      break
    case 'state':
      if (ast.links instanceof Map) {
        for (const entry of ast.links.values()) {
          if (entry && typeof entry.url === 'string')
            out.add(stripSurroundingQuotes(entry.url))
        }
      }
      collectStateDocClickUrls(ast.rootDoc, out)
      break
    case 'sequence':
      if (ast.actors instanceof Map) {
        for (const actor of ast.actors.values()) {
          if (actor?.links instanceof Map)
            collectNestedLinkValues(actor.links, out)
        }
      }
      break
    case 'gantt':
      if (ast.links instanceof Map) {
        for (const href of ast.links.values()) {
          if (typeof href === 'string')
            out.add(stripSurroundingQuotes(href))
        }
      }
      break
    case 'c4':
      for (const collection of [ast.shapes, ast.boundaries, ast.rels]) {
        if (!Array.isArray(collection))
          continue
        for (const entry of collection) {
          if (entry && typeof entry.link === 'string')
            out.add(stripSurroundingQuotes(entry.link))
        }
      }
      break
    default:
      break
  }
}

function collectSvgAnchorHrefs(cleanSvg) {
  const hrefs = new Set()
  if (!cleanSvg || !cleanSvg.includes('<a'))
    return hrefs
  withDocument(cleanSvg, (document) => {
    for (const anchor of document.querySelectorAll('a[href]')) {
      const href = anchor.getAttribute('href')
      if (href !== null)
        hrefs.add(href)
    }
  })
  return hrefs
}

/**
 * Extract every declared or rendered diagram link from Pele's typed AST,
 * `RenderResult.links`, and surviving `<a href>` elements in sanitized SVG.
 */
function collectAllDiagramLinks(ast, renderedLinks, svgAnchorHrefs) {
  const collected = new Set()
  collectAstDiagramLinks(ast, collected)
  if (Array.isArray(renderedLinks)) {
    for (const entry of renderedLinks) {
      const href = extractRenderedLinkHref(entry)
      if (href !== null)
        collected.add(href)
    }
  }
  if (svgAnchorHrefs) {
    for (const href of svgAnchorHrefs)
      collected.add(href)
  }
  return [...collected]
}

/**
 * Validate every Mermaid diagram card, diagram link, dimension hint, required
 * Mermaid page assets, and non-Mermaid page asset isolation across `publicDir`.
 */
export async function verifySiteMermaidDiagrams(publicDir, { registeredTypes = [], dimensions, siteIndex } = {}) {
  const index = siteIndex ?? createSiteRouteIndex(publicDir)
  const candidatePages = []
  const errors = []

  for (const { rel, route, html } of index.htmlPages) {
    if (JSDELIVR_MERMAID_RE.test(html))
      errors.push(`${rel}: must not load third-party jsDelivr Mermaid script`)
    if (MERMAID_PAGE_MARKER_RE.test(html))
      candidatePages.push({ rel, route, html })
  }

  const registeredSet = new Set(registeredTypes)
  const renderer = await createSiteDiagramRenderer({ repoRoot: ROOT })

  for (const { rel, route, html } of candidatePages) {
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
        el => (el.getAttribute('src') ?? '').includes(MERMAID_SCRIPT_SUBSTRING),
      )
      const stylesheetHrefs = Array.from(document.querySelectorAll('link[rel~="stylesheet"][href]')).map(
        el => el.getAttribute('href') ?? '',
      )
      return { cards, hasMermaidScript, stylesheetHrefs }
    })

    const hasStylesheet = token => inspected.stylesheetHrefs.some(href => href.includes(token))

    if (inspected.cards.length === 0) {
      if (inspected.hasMermaidScript)
        errors.push(`${rel}: non-Mermaid page must not load ${MERMAID_SCRIPT_SUBSTRING} script`)
      for (const token of REQUIRED_MERMAID_STYLESHEETS) {
        if (hasStylesheet(token))
          errors.push(`${rel}: non-Mermaid page must not load ${token} stylesheet`)
      }
      continue
    }

    if (!inspected.hasMermaidScript)
      errors.push(`${rel}: Mermaid page must load ${MERMAID_SCRIPT_SUBSTRING} script`)
    for (const token of REQUIRED_MERMAID_STYLESHEETS) {
      if (!hasStylesheet(token))
        errors.push(`${rel}: Mermaid page must load ${token} stylesheet`)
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

      let preprocessed
      let rendered
      let cleanSvg
      try {
        ;({ preprocessed, rendered, cleanSvg } = await renderer.renderAndSanitize(card.source))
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
        ast = renderer.peleLazy.parse(preprocessed, {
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

      const svgAnchorHrefs = collectSvgAnchorHrefs(cleanSvg)
      for (const entry of rendered.links ?? []) {
        const href = extractRenderedLinkHref(entry)
        if (href === null)
          continue
        const classified = classifySiteDiagramHref(href)
        if (classified !== null && !svgAnchorHrefs.has(classified.href)) {
          errors.push(
            `${label}: rendered diagram link ${JSON.stringify(classified.href)} did not survive SVG sanitization`,
          )
        }
      }

      const rawLinks = collectAllDiagramLinks(ast, rendered.links, svgAnchorHrefs)
      for (const rawHref of rawLinks) {
        const classified = classifySiteDiagramHref(rawHref)
        if (classified === null) {
          errors.push(`${label}: disallowed diagram link ${JSON.stringify(rawHref)}`)
          continue
        }
        if (classified.kind === 'external')
          continue

        const { rawPath, rawFragment, fragment } = splitSiteHref(classified.href)
        const targetRoute = normalizeSiteTargetRoute(rawPath, route)
        if (!index.hasTarget(targetRoute)) {
          errors.push(`${label}: broken diagram link ${JSON.stringify(classified.href)} (target page ${targetRoute} not found)`)
          continue
        }
        if (rawFragment) {
          const ids = index.getPageDomIds(targetRoute)
          if (!ids || !ids.has(fragment))
            errors.push(`${label}: broken diagram link ${JSON.stringify(classified.href)} (missing #${fragment} on ${targetRoute})`)
        }
      }
    }
  }

  return errors
}
