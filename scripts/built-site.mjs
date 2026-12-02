// What every check of the built site reads: the parsed page, the text helpers, and the files of site/public.

import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { join, relative, resolve } from 'node:path'

export const ROOT = resolve(import.meta.dirname, '..')

const require = createRequire(new URL('../frontend/package.json', import.meta.url))

const { JSDOM } = require('jsdom')

/**
 * Run `check` on the document of `html`, and return its result. The window closes when `check` returns or throws, so
 * no check keeps the timers and the memory of a parsed page.
 */
export function withDocument(html, check) {
  const { window } = new JSDOM(html)
  try {
    return check(window.document, window)
  }
  finally {
    window.close()
  }
}

/** Compare text the way a reader sees it: one space between words, plain quotes and dashes. */
export function normalizeText(value) {
  return value
    .replace(/[‘’]/g, '\'')
    .replace(/[“”]/g, '"')
    .replace(/[–—]/g, '-')
    .trim()
    .replace(/\s+/g, ' ')
}

export function sameText(actual, expected) {
  return normalizeText(actual) === normalizeText(expected)
}

export function renderedText(node) {
  if (node.nodeType === 3)
    return node.textContent ?? ''
  return Array.from(node.childNodes).map(renderedText).join(' ')
}

/** Walk a directory tree and return all files ending with the given extension. */
export function walkFilesByExtension(dir, extension) {
  const out = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name)
    if (entry.isDirectory())
      out.push(...walkFilesByExtension(full, extension))
    else if (entry.name.endsWith(extension))
      out.push(full)
  }
  return out
}

/**
 * A pattern of an element whose `class` attribute holds `name`. Minified HTML writes a value with no space without
 * quotes, so the pattern takes both forms.
 */
export function elementWithClass(name) {
  return new RegExp(`<[^>]*\\sclass=(?:"(?:[^"]*\\s)?${name}(?:\\s[^"]*)?"|${name}(?=[\\s>]))`)
}

const META_REFRESH_RE = /<meta\s+http-equiv=["']?refresh["']?\b/i

/** Convert a built HTML file's relative path under `site/public` into its canonical site route. */
export function htmlRelToRoute(rel) {
  if (rel === 'index.html')
    return '/'
  if (rel.endsWith('/index.html'))
    return `/${rel.slice(0, -'index.html'.length)}`
  return `/${rel}`
}

/** Normalize a site-internal path (with optional missing trailing slash) against `currentRoute`. */
export function normalizeSiteTargetRoute(rawPath, currentRoute) {
  if (rawPath === '')
    return currentRoute
  if (rawPath.endsWith('/') || /\.[a-z0-9]+$/i.test(rawPath))
    return rawPath
  return `${rawPath}/`
}

/** Split an internal href into query-stripped path, raw fragment, and percent-decoded fragment. */
export function splitSiteHref(href) {
  const hashIndex = href.indexOf('#')
  const rawPathAndQuery = hashIndex === -1
    ? href
    : href.slice(0, hashIndex)
  const rawFragment = hashIndex === -1
    ? ''
    : href.slice(hashIndex + 1)
  const queryIndex = rawPathAndQuery.indexOf('?')
  const rawPath = queryIndex === -1
    ? rawPathAndQuery
    : rawPathAndQuery.slice(0, queryIndex)
  let fragment = rawFragment
  if (rawFragment) {
    try {
      fragment = decodeURIComponent(rawFragment)
    }
    catch {
      // Keep raw fragment when percent-decoding fails.
    }
  }
  return { rawPath, rawFragment, fragment }
}

function walkAllFilesSorted(dir, out = []) {
  if (!existsSync(dir))
    return out
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = resolve(dir, entry.name)
    if (entry.isDirectory())
      walkAllFilesSorted(full, out)
    else if (entry.isFile())
      out.push(full)
  }
  return out
}

/**
 * Walk `publicDir` once to index non-redirect HTML routes, non-HTML static routes,
 * and lazy real-DOM `[id]` sets shared across `verify-site-pages.mjs` and
 * `verify-site-diagrams.mjs`.
 */
export function createSiteRouteIndex(publicDir) {
  const htmlPages = []
  const htmlByRoute = new Map()
  const staticRoutes = new Set()
  const domIdsCache = new Map()

  for (const file of walkAllFilesSorted(publicDir)) {
    const rel = relative(publicDir, file).replace(/\\/g, '/')
    if (!rel.endsWith('.html')) {
      staticRoutes.add(`/${rel}`)
      continue
    }
    const html = readFileSync(file, 'utf8')
    const route = htmlRelToRoute(rel)
    const isMetaRefresh = META_REFRESH_RE.test(html)
    const entry = { rel, route, html, isMetaRefresh }
    htmlPages.push(entry)
    if (!isMetaRefresh)
      htmlByRoute.set(route, html)
  }

  const getPageDomIds = (targetRoute) => {
    let ids = domIdsCache.get(targetRoute)
    if (ids)
      return ids
    const html = htmlByRoute.get(targetRoute)
    if (html === undefined)
      return null
    ids = withDocument(html, (document) => {
      const found = new Set()
      for (const el of document.querySelectorAll('[id]')) {
        const id = el.getAttribute('id')
        if (id)
          found.add(id)
      }
      return found
    })
    domIdsCache.set(targetRoute, ids)
    return ids
  }

  return {
    htmlPages,
    staticRoutes,
    hasHtmlRoute: route => htmlByRoute.has(route),
    hasTarget: route => htmlByRoute.has(route) || staticRoutes.has(route),
    getPageDomIds,
  }
}
