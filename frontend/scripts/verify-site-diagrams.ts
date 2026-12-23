/**
 * Playwright Chromium E2E verification for the built site in `site/public/`.
 * Covers Mermaid cards, PanZoom dialogs, the CLI replay, and the Browser tab scene.
 *
 * Run via `task test-site-e2e`. Serves `site/public/` locally over an ephemeral
 * `127.0.0.1` HTTP server with zero external network requests.
 */

import type { Browser, BrowserContext, Download, Locator, Page, Request, Route } from '@playwright/test'
import type { IncomingMessage, Server, ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'
import type { ParsedTransform } from '../src/test-support/panZoom'
import { ok as assert } from 'node:assert/strict'
import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { readFile, stat } from 'node:fs/promises'
import { createServer } from 'node:http'
import { createRequire } from 'node:module'
import { extname, join, relative, resolve, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect } from '@playwright/test'
import { parseTransformString } from '../src/test-support/panZoom'

const require = createRequire(import.meta.url)
const { chromium } = require('playwright-core') as typeof import('@playwright/test')

const SCRIPT_DIR = resolve(fileURLToPath(import.meta.url), '..')
const REPO_ROOT = resolve(SCRIPT_DIR, '../..')
const PUBLIC_DIR = resolve(REPO_ROOT, 'site/public')

const INTERACTIVE_ROUTES = [
  '/docs/reference/oauth-api/',
  '/docs/security/trust-model/',
  '/docs/security/cryptography/',
  '/docs/troubleshooting/',
] as const

const WIDE_DIAGRAM_ROUTE = '/docs/self-hosting/production-checklist/'
const TROUBLESHOOTING_ROUTE = '/docs/troubleshooting/'
const MAX_CONCURRENT_CHECKS = 4

const VIEWPORTS = [
  { name: 'desktop', width: 1280, height: 800 },
  { name: 'mobile', width: 390, height: 844 },
] as const

const THEMES = ['light', 'dark'] as const

// Tolerance between a card's pre-render reserved stage height and its final
// rendered stage height. Allows modest width variance between build-time Arial
// fallback metrics and system fonts while catching removed spacers or inverted
// aspect ratios.
const STAGE_RESERVATION_ABS_TOLERANCE_PX = 30
const STAGE_RESERVATION_REL_TOLERANCE = 0.12
// Tolerance for comparing measured stage height against the CSS aspect-ratio
// and max-height formula (subpixel layout rounding only).
const STAGE_FORMULA_TOLERANCE_PX = 2
// Observation window past microtasks, animation frames, and any debounced theme
// observer (the old jsDelivr loader used 150 ms) to verify no delayed re-render fires.
const THEME_TOGGLE_SETTLE_MS = 250
const TRANSFORM_WAIT_TIMEOUT_MS = 5_000
const WIDE_DIAGRAM_MIN_WIDTH_RATIO = 0.72
const WIDE_DIAGRAM_MIN_WIDTH_CAP_PX = 640

const MIME_TYPES: Readonly<Record<string, string>> = {
  '.html': 'text/html; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.js': 'application/javascript; charset=utf-8',
  '.mjs': 'application/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
  '.webp': 'image/webp',
  '.ico': 'image/x-icon',
  '.woff2': 'font/woff2',
  '.woff': 'font/woff',
  '.txt': 'text/plain; charset=utf-8',
  '.xml': 'application/xml; charset=utf-8',
  '.md': 'text/markdown; charset=utf-8',
  '.mp4': 'video/mp4',
  '.cast': 'application/json; charset=utf-8',
  '.wasm': 'application/wasm',
}

async function runPool<T>(items: readonly T[], concurrency: number, worker: (item: T) => Promise<void>): Promise<void> {
  let cursor = 0
  const workerCount = Math.min(concurrency, items.length)
  const workers = Array.from({ length: workerCount }, async () => {
    while (cursor < items.length) {
      const index = cursor++
      await worker(items[index]!)
    }
  })
  await Promise.all(workers)
}

function walkHtmlFiles(dir: string, out: string[] = []): string[] {
  for (const entry of readdirSync(dir, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
    const full = join(dir, entry.name)
    if (entry.isDirectory())
      walkHtmlFiles(full, out)
    else if (entry.isFile() && entry.name.endsWith('.html'))
      out.push(full)
  }
  return out
}

function findMermaidRoutes(publicDir: string): Array<{ route: string, cardCount: number }> {
  const routes: Array<{ route: string, cardCount: number }> = []
  for (const file of walkHtmlFiles(publicDir)) {
    const html = readFileSync(file, 'utf8')
    const matches = html.match(/data-lm-mermaid-card(?=[\s=>])/g)
    if (!matches || matches.length === 0)
      continue
    const rel = relative(publicDir, file).replace(/\\/g, '/')
    const route = rel === 'index.html'
      ? '/'
      : rel.endsWith('/index.html')
        ? `/${rel.slice(0, -'index.html'.length)}`
        : `/${rel}`
    routes.push({ route, cardCount: matches.length })
  }
  return routes
}

async function resolveStaticFile(publicDir: string, rawPathname: string): Promise<{ status: number, filePath?: string, contentType?: string }> {
  const resolvedRoot = resolve(publicDir)
  let pathname: string
  try {
    pathname = decodeURIComponent(rawPathname)
  }
  catch {
    return { status: 400 }
  }
  const relativePath = pathname.replace(/^\/+/, '')
  let candidate = resolve(resolvedRoot, relativePath)
  if (candidate !== resolvedRoot && !candidate.startsWith(`${resolvedRoot}${sep}`))
    return { status: 403 }
  try {
    let info = await stat(candidate)
    if (info.isDirectory()) {
      candidate = join(candidate, 'index.html')
      info = await stat(candidate)
    }
    if (!info.isFile())
      return { status: 404 }
  }
  catch {
    return { status: 404 }
  }
  return {
    status: 200,
    filePath: candidate,
    contentType: MIME_TYPES[extname(candidate).toLowerCase()] ?? 'application/octet-stream',
  }
}

function startStaticSiteServer(publicDir: string): Promise<{ server: Server, baseUrl: string }> {
  const server = createServer(async (req: IncomingMessage, res: ServerResponse) => {
    try {
      const reqUrl = new URL(req.url ?? '/', 'http://127.0.0.1')
      const resolved = await resolveStaticFile(publicDir, reqUrl.pathname)
      if (resolved.status !== 200 || !resolved.filePath) {
        res.writeHead(resolved.status)
        res.end(resolved.status === 404
          ? 'Not Found'
          : 'Error')
        return
      }
      const body = await readFile(resolved.filePath)
      res.writeHead(200, { 'Content-Type': resolved.contentType! })
      res.end(body)
    }
    catch {
      if (!res.headersSent)
        res.writeHead(500)
      res.end('Internal Server Error')
    }
  })

  return new Promise((resolveServer, rejectServer) => {
    server.once('error', rejectServer)
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address() as AddressInfo
      resolveServer({
        server,
        baseUrl: `http://127.0.0.1:${addr.port}`,
      })
    })
  })
}

async function createIsolatedContext(
  browser: Browser,
  opts: { width: number, height: number, theme: 'light' | 'dark', javaScriptEnabled?: boolean, deviceScaleFactor?: number },
): Promise<BrowserContext> {
  const context = await browser.newContext({
    viewport: { width: opts.width, height: opts.height },
    colorScheme: opts.theme,
    deviceScaleFactor: opts.deviceScaleFactor ?? 1,
    acceptDownloads: true,
    javaScriptEnabled: opts.javaScriptEnabled ?? true,
  })
  await context.addInitScript((theme) => {
    try {
      window.localStorage.setItem('color-theme', theme)
    }
    catch {
      // Ignore storage errors in restricted contexts.
    }
    // Stub clipboard so Copy tests stay deterministic across headless Chromium profiles.
    ;(window as unknown as { __lmLastCopied?: string }).__lmLastCopied = ''
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async (text: string) => {
          ;(window as unknown as { __lmLastCopied?: string }).__lmLastCopied = text
        },
      },
    })
    // Record layout shifts for CLS measurement.
    ;(window as unknown as { __lmClsScore?: number }).__lmClsScore = 0
    if (typeof PerformanceObserver === 'function') {
      try {
        const obs = new PerformanceObserver((list) => {
          for (const entry of list.getEntries()) {
            const shift = entry as PerformanceEntry & { value?: number, hadRecentInput?: boolean }
            if (!shift.hadRecentInput && typeof shift.value === 'number')
              (window as unknown as { __lmClsScore?: number }).__lmClsScore = ((window as unknown as { __lmClsScore?: number }).__lmClsScore ?? 0) + shift.value
          }
        })
        obs.observe({ type: 'layout-shift', buffered: true })
      }
      catch {
        // Ignore if layout-shift entry type is unavailable.
      }
    }
  }, opts.theme)

  // Fulfill canonical production-origin links (such as Hextra's Markdown
  // alternate prefetch using Hugo's baseURL) from local PUBLIC_DIR, and block
  // every third-party origin so verification runs strictly offline.
  await context.route('**/*', async (route) => {
    const url = route.request().url()
    if (url.startsWith('http://127.0.0.1:') || url.startsWith('blob:') || url.startsWith('data:')) {
      await route.continue()
      return
    }
    if (url.startsWith('https://leapmux.dev/')) {
      const parsed = new URL(url)
      const resolved = await resolveStaticFile(PUBLIC_DIR, parsed.pathname)
      if (resolved.status === 200 && resolved.filePath) {
        await route.fulfill({
          status: 200,
          contentType: resolved.contentType!,
          body: await readFile(resolved.filePath),
        })
        return
      }
      await route.fulfill({ status: resolved.status, body: '' })
      return
    }
    await route.abort('blockedbyclient')
  })

  return context
}

interface PageTracker {
  consoleErrors: string[]
  pageErrors: string[]
  failedRequests: string[]
  jsDelivrRequests: string[]
  allRequests: string[]
  pendingNonMedia: Set<Request>
}

function attachPageTrackers(page: Page): PageTracker {
  const tracker: PageTracker = {
    consoleErrors: [],
    pageErrors: [],
    failedRequests: [],
    jsDelivrRequests: [],
    allRequests: [],
    pendingNonMedia: new Set(),
  }
  page.on('console', (msg) => {
    if (msg.type() === 'error')
      tracker.consoleErrors.push(msg.text())
  })
  page.on('pageerror', (err) => {
    tracker.pageErrors.push(err.message)
  })
  page.on('request', (req) => {
    const url = req.url()
    tracker.allRequests.push(url)
    if (req.resourceType() !== 'media')
      tracker.pendingNonMedia.add(req)
    if (url.includes('cdn.jsdelivr.net'))
      tracker.jsDelivrRequests.push(url)
  })
  page.on('requestfinished', (req) => {
    tracker.pendingNonMedia.delete(req)
  })
  page.on('requestfailed', (req) => {
    tracker.pendingNonMedia.delete(req)
    tracker.failedRequests.push(`${req.url()} (${req.failure()?.errorText ?? 'failed'})`)
  })
  page.on('response', (res) => {
    if (res.status() >= 400)
      tracker.failedRequests.push(`${res.url()} (HTTP ${res.status()})`)
  })
  return tracker
}

/**
 * Wait for web fonts and non-media network requests to settle after `load`.
 * Pages that embed auto-playing videos stream media ranges continuously, so
 * Playwright's `networkidle` can stall on them while non-media assets are idle.
 */
async function waitForPageAssetsSettled(page: Page, tracker: PageTracker, timeoutMs = 10_000): Promise<void> {
  await page.evaluate(() => document.fonts.ready)
  const deadline = Date.now() + timeoutMs
  let quietSince: number | null = null
  while (Date.now() < deadline) {
    if (tracker.pendingNonMedia.size === 0) {
      quietSince ??= Date.now()
      if (Date.now() - quietSince >= 250)
        return
    }
    else {
      quietSince = null
    }
    await new Promise(resolveDelay => setTimeout(resolveDelay, 50))
  }
}

function assertCleanTracker(tracker: PageTracker, contextLabel: string): void {
  assert(tracker.jsDelivrRequests.length === 0, `${contextLabel}: unexpected jsDelivr requests: ${tracker.jsDelivrRequests.join(', ')}`)
  assert(tracker.failedRequests.length === 0, `${contextLabel}: failed requests: ${tracker.failedRequests.join(', ')}`)
  assert(tracker.pageErrors.length === 0, `${contextLabel}: uncaught page errors: ${tracker.pageErrors.join(', ')}`)
  assert(tracker.consoleErrors.length === 0, `${contextLabel}: console errors: ${tracker.consoleErrors.join(', ')}`)
}

async function applyThemeClass(page: Page, theme: 'light' | 'dark'): Promise<void> {
  await page.evaluate((mode) => {
    document.documentElement.classList.toggle('dark', mode === 'dark')
  }, theme)
}

async function waitForAllCardsRendered(page: Page, expectedCount: number, contextLabel: string): Promise<void> {
  await page.waitForFunction(
    (count) => {
      const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
      return cards.length === count && cards.every(card => card.dataset.lmMermaidState === 'diagram' && Boolean(card.querySelector('[data-lm-mermaid-stage] svg')))
    },
    expectedCount,
    { timeout: 10_000 },
  ).catch((err: unknown) => {
    throw new Error(`${contextLabel}: cards did not finish rendering (${expectedCount} expected): ${err instanceof Error
      ? err.message
      : String(err)}`)
  })
}

async function checkSvgOverflows(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const specs = [
      {
        groupSelector: '.pele-edge-label',
        shapeSelector: 'rect',
        tolerance: 1.5,
        kind: 'edge label',
        targetName: 'backdrop',
      },
      {
        groupSelector: '.pele-node',
        shapeSelector: 'rect, polygon, circle, ellipse, path',
        tolerance: 2,
        kind: 'node',
        targetName: 'node shape',
      },
    ] as const

    const issues: string[] = []
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    cards.forEach((card, cardIndex) => {
      const svg = card.querySelector<SVGSVGElement>('[data-lm-mermaid-stage] svg')
      if (!svg) {
        issues.push(`card #${cardIndex + 1}: missing rendered <svg>`)
        return
      }
      const svgRect = svg.getBoundingClientRect()
      if (svgRect.width <= 0 || svgRect.height <= 0) {
        issues.push(`card #${cardIndex + 1}: zero-sized <svg> (${svgRect.width}x${svgRect.height})`)
        return
      }

      for (const spec of specs) {
        const groups = Array.from(svg.querySelectorAll<SVGGElement>(spec.groupSelector))
        groups.forEach((group, groupIdx) => {
          const shape = group.querySelector<SVGGraphicsElement>(spec.shapeSelector)
          const texts = Array.from(group.querySelectorAll<SVGTextElement>('text'))
          if (!shape || texts.length === 0)
            return
          const box = shape.getBoundingClientRect()
          if (box.width <= 0 || box.height <= 0)
            return
          for (const text of texts) {
            const tb = text.getBoundingClientRect()
            if (tb.width <= 0 || tb.height <= 0)
              continue
            const overflowX = Math.max(box.left - tb.left, tb.right - box.right)
            const overflowY = Math.max(box.top - tb.top, tb.bottom - box.bottom)
            if (overflowX > spec.tolerance || overflowY > spec.tolerance) {
              issues.push(
                `card #${cardIndex + 1} ${spec.kind} #${groupIdx + 1} (${JSON.stringify(text.textContent?.trim() ?? '')}): overflows ${spec.targetName} by (${overflowX.toFixed(1)}px, ${overflowY.toFixed(1)}px)`,
              )
            }
          }
        })
      }
    })
    return issues
  })
}

function parseXmlAttr(attrs: string, name: string): string | null {
  const match = new RegExp(`(?:^|\\s)${name}="([^"]*)"`, 'i').exec(attrs)
  return match?.[1] ?? null
}

async function verifyDownloadedSvg(download: Download, label: string): Promise<void> {
  const path = await download.path()
  assert(path, `${label}: download did not produce a file path`)
  const content = await readFile(path, 'utf8')
  assert(content.includes('<svg'), `${label}: downloaded file does not contain <svg`)
  assert((content.match(/xmlns="http:\/\/www\.w3\.org\/2000\/svg"/g) ?? []).length === 1, `${label}: expected single SVG xmlns`)
  assert(!content.includes('var(--pele-'), `${label}: downloaded SVG still contains unresolved var(--pele-*)`)
  assert(!content.includes('var(--_'), `${label}: downloaded SVG still contains unresolved var(--_*)`)

  const backdropMatch = /<svg\b([^>]*)>\s*<rect\b([^>]*)>/i.exec(content)
  assert(backdropMatch !== null, `${label}: downloaded SVG missing first-child backdrop <rect>`)
  const [, svgAttrs = '', rectAttrs = ''] = backdropMatch
  const backdropFill = parseXmlAttr(rectAttrs, 'fill')
  assert(
    backdropFill !== null && /^#[0-9a-f]{6}$/i.test(backdropFill),
    `${label}: downloaded SVG backdrop <rect> missing resolved 6-digit hex fill (got ${JSON.stringify(backdropFill)})`,
  )

  const viewBox = parseXmlAttr(svgAttrs, 'viewBox')
  assert(viewBox !== null, `${label}: downloaded SVG missing viewBox attribute`)
  const viewBoxParts = viewBox.trim().split(/[\s,]+/).map(Number)
  assert(
    viewBoxParts.length === 4 && viewBoxParts.every(Number.isFinite) && viewBoxParts[2]! > 0 && viewBoxParts[3]! > 0,
    `${label}: downloaded SVG has invalid viewBox (${JSON.stringify(viewBox)})`,
  )
  const rectBox = ['x', 'y', 'width', 'height'].map((attr) => {
    const raw = parseXmlAttr(rectAttrs, attr)
    return raw !== null && raw.trim().length > 0
      ? Number(raw)
      : Number.NaN
  })
  assert(
    rectBox.every((val, idx) => val === viewBoxParts[idx]),
    `${label}: downloaded SVG backdrop <rect> (${rectBox.join(', ')}) does not match viewBox (${viewBoxParts.join(', ')})`,
  )
}

async function clickAndVerifySvgDownload(page: Page, trigger: Locator, label: string): Promise<void> {
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    trigger.click(),
  ])
  await verifyDownloadedSvg(download, label)
}

async function assertExpandFocusRestored(page: Page, label: string, triggerName: string): Promise<void> {
  const restored = await page.evaluate(() => document.activeElement?.hasAttribute('data-lm-mermaid-expand') === true)
  assert(restored, `${label}: closing dialog via ${triggerName} did not restore focus to Expand button`)
}

async function readSurfaceTransform(dialog: Locator): Promise<ParsedTransform | null> {
  const raw = await dialog.locator('[data-lm-panzoom-surface]').evaluate(el => (el as HTMLElement).style.transform)
  if (!raw)
    return null
  try {
    return parseTransformString(raw)
  }
  catch {
    return null
  }
}

async function waitForSurfaceTransform(
  page: Page,
  dialog: Locator,
  predicate: (transform: ParsedTransform) => boolean,
  label: string,
): Promise<ParsedTransform> {
  const deadline = Date.now() + TRANSFORM_WAIT_TIMEOUT_MS
  while (true) {
    const latest = await readSurfaceTransform(dialog)
    if (latest !== null && predicate(latest))
      return latest
    if (Date.now() >= deadline)
      throw new Error(`${label}: surface transform did not settle (last: ${JSON.stringify(latest)})`)
    await page.evaluate(() => new Promise<void>(resolveFrame => requestAnimationFrame(() => resolveFrame())))
  }
}

async function verifyAllMermaidPages(
  browser: Browser,
  baseUrl: string,
  mermaidRoutes: ReadonlyArray<{ route: string, cardCount: number }>,
): Promise<void> {
  await Promise.all(THEMES.map(async (theme) => {
    const context = await createIsolatedContext(browser, { width: 1280, height: 800, theme })
    try {
      await runPool(mermaidRoutes, Math.max(1, Math.floor(MAX_CONCURRENT_CHECKS / THEMES.length)), async ({ route, cardCount }) => {
        const page = await context.newPage()
        try {
          const label = `${route} [desktop/${theme}]`
          const tracker = attachPageTrackers(page)
          // Wait for stylesheets, scripts, images, and fonts without blocking on streaming video ranges.
          await page.goto(`${baseUrl}${route}`, { waitUntil: 'load' })
          await applyThemeClass(page, theme)
          await waitForAllCardsRendered(page, cardCount, label)
          await waitForPageAssetsSettled(page, tracker)
          const overflows = await checkSvgOverflows(page)
          assert(overflows.length === 0, `${label}: SVG label overflows detected:\n  - ${overflows.join('\n  - ')}`)
          assertCleanTracker(tracker, label)
        }
        finally {
          await page.close()
        }
      })
    }
    finally {
      await context.close()
    }
  }))
}

interface PendingStageMeasurement {
  state: string | undefined
  childElementCount: number
  hintW: number | null
  hintH: number | null
  stageHeight: number
  contentWidth: number
  paddingY: number
  maxHeight: number
}

interface PendingPageSnapshot {
  hasJsClass: boolean
  stages: PendingStageMeasurement[]
}

async function loadPageAndMeasurePendingStages(
  page: Page,
  url: string,
  label: string,
): Promise<{ pendingSnapshot: PendingPageSnapshot, mermaidScriptRequested: boolean }> {
  const mermaidRoutePattern = '**/js/generated/mermaid-card*'
  let releaseMermaidScript!: () => void
  const mermaidScriptHold = new Promise<void>((resolveHold) => {
    releaseMermaidScript = resolveHold
  })
  let mermaidScriptRequested = false
  const mermaidRouteHandler = async (routeHandler: Route) => {
    mermaidScriptRequested = true
    await mermaidScriptHold
    await routeHandler.fallback()
  }
  await page.route(mermaidRoutePattern, mermaidRouteHandler)

  let navError: unknown
  const navigationSettled = page.goto(url, { waitUntil: 'networkidle' }).catch((err: unknown) => {
    navError = err
  })

  let pendingSnapshot: PendingPageSnapshot
  try {
    await page.waitForFunction(() => {
      if (document.readyState === 'loading')
        return false
      const stylesheets = Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel~="stylesheet"]'))
      if (stylesheets.length === 0 || !stylesheets.every(link => Boolean(link.sheet)))
        return false
      return document.querySelectorAll('[data-lm-mermaid-card]').length > 0
    }, undefined, { timeout: 10_000 }).catch((err: unknown) => {
      throw new Error(`${label}: pending Mermaid cards did not become measurable: ${err instanceof Error
        ? err.message
        : String(err)}`)
    })

    pendingSnapshot = await page.evaluate(() => {
      const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
      return {
        hasJsClass: document.documentElement.classList.contains('lm-mermaid-js'),
        stages: cards.map((card) => {
          const stage = card.querySelector<HTMLElement>('[data-lm-mermaid-stage]')
          if (!stage) {
            return {
              state: card.dataset.lmMermaidState,
              childElementCount: -1,
              hintW: null,
              hintH: null,
              stageHeight: 0,
              contentWidth: 0,
              paddingY: 0,
              maxHeight: Number.NaN,
            }
          }
          const styleText = stage.getAttribute('style') ?? ''
          const wMatch = /--lm-mermaid-w\s*:\s*([1-9]\d*)(?=\s*(?:;|$))/.exec(styleText)
          const hMatch = /--lm-mermaid-h\s*:\s*([1-9]\d*)(?=\s*(?:;|$))/.exec(styleText)
          const cs = getComputedStyle(stage)
          const paddingLeft = Number.parseFloat(cs.paddingLeft) || 0
          const paddingRight = Number.parseFloat(cs.paddingRight) || 0
          const paddingTop = Number.parseFloat(cs.paddingTop) || 0
          const paddingBottom = Number.parseFloat(cs.paddingBottom) || 0
          return {
            state: card.dataset.lmMermaidState,
            childElementCount: stage.childElementCount,
            hintW: wMatch?.[1] !== undefined
              ? Number(wMatch[1])
              : null,
            hintH: hMatch?.[1] !== undefined
              ? Number(hMatch[1])
              : null,
            stageHeight: stage.getBoundingClientRect().height,
            contentWidth: Math.max(0, stage.clientWidth - paddingLeft - paddingRight),
            paddingY: paddingTop + paddingBottom,
            maxHeight: Number.parseFloat(cs.maxHeight),
          }
        }),
      }
    })
  }
  catch (err) {
    releaseMermaidScript()
    await navigationSettled
    await page.unroute(mermaidRoutePattern, mermaidRouteHandler).catch(() => undefined)
    throw navError ?? err
  }

  releaseMermaidScript()
  await navigationSettled
  await page.unroute(mermaidRoutePattern, mermaidRouteHandler)
  if (navError !== undefined)
    throw navError

  return { pendingSnapshot, mermaidScriptRequested }
}

async function verifyStageReservationAndCls(
  page: Page,
  pendingSnapshot: PendingPageSnapshot,
  mermaidScriptRequested: boolean,
  cardCount: number,
  label: string,
): Promise<void> {
  // Let Chromium paint the rendered SVGs so PerformanceObserver records any layout shifts.
  await page.evaluate(() => new Promise<void>((resolveFrame) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolveFrame()))
  }))

  const renderedMetrics = await page.evaluate(() => {
    const cls = (window as unknown as { __lmClsScore?: number }).__lmClsScore ?? 0
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    const stages = cards.map((card) => {
      const stage = card.querySelector<HTMLElement>('[data-lm-mermaid-stage]')
      const svg = stage?.querySelector<SVGSVGElement>('svg')
      if (!stage || !svg) {
        return {
          stageHeight: 0,
          svgHeight: 0,
          paddingY: 0,
          maxHeight: Number.NaN,
        }
      }
      const cs = getComputedStyle(stage)
      const paddingTop = Number.parseFloat(cs.paddingTop) || 0
      const paddingBottom = Number.parseFloat(cs.paddingBottom) || 0
      return {
        stageHeight: stage.getBoundingClientRect().height,
        svgHeight: svg.getBoundingClientRect().height,
        paddingY: paddingTop + paddingBottom,
        maxHeight: Number.parseFloat(cs.maxHeight),
      }
    })
    return { cls, stages }
  })

  assert(mermaidScriptRequested, `${label}: expected page to request /js/generated/mermaid-card*.js`)
  assert(pendingSnapshot.hasJsClass, `${label}: html missing lm-mermaid-js class before mermaid-card.js ran`)
  assert(
    pendingSnapshot.stages.length === cardCount && renderedMetrics.stages.length === cardCount,
    `${label}: Mermaid card count changed between pending (${pendingSnapshot.stages.length}) and rendered (${renderedMetrics.stages.length})`,
  )

  for (let i = 0; i < cardCount; i++) {
    const cardLabel = `${label} card #${i + 1}`
    const pending = pendingSnapshot.stages[i]!
    const rendered = renderedMetrics.stages[i]!

    assert(pending.state === 'pending', `${cardLabel}: expected initial state "pending", got ${JSON.stringify(pending.state)}`)
    assert(pending.childElementCount === 0, `${cardLabel}: stage had ${pending.childElementCount} children before mermaid-card.js ran`)
    assert(pending.hintW !== null && pending.hintH !== null, `${cardLabel}: missing --lm-mermaid-w/--lm-mermaid-h inline hints`)
    assert(
      Number.isFinite(pending.maxHeight) && pending.maxHeight > pending.paddingY,
      `${cardLabel}: invalid pending stage max-height (${pending.maxHeight})`,
    )
    assert(
      pending.stageHeight > pending.paddingY,
      `${cardLabel}: pending stage collapsed to padding-only height (${pending.stageHeight.toFixed(2)}px <= ${pending.paddingY.toFixed(2)}px)`,
    )

    const minFloor = Math.min(pending.hintW * WIDE_DIAGRAM_MIN_WIDTH_RATIO, WIDE_DIAGRAM_MIN_WIDTH_CAP_PX)
    const spacerWidth = Math.max(Math.min(pending.contentWidth, pending.hintW), minFloor)
    const expectedPendingHeight = Math.min(
      spacerWidth * (pending.hintH / pending.hintW) + pending.paddingY,
      pending.maxHeight,
    )
    const formulaDiff = Math.abs(pending.stageHeight - expectedPendingHeight)
    assert(
      formulaDiff <= STAGE_FORMULA_TOLERANCE_PX,
      `${cardLabel}: pending stage height (${pending.stageHeight.toFixed(2)}px) diverged from CSS aspect-ratio reservation (${expectedPendingHeight.toFixed(2)}px, diff ${formulaDiff.toFixed(2)}px)`,
    )

    assert(
      Number.isFinite(rendered.maxHeight) && rendered.maxHeight > rendered.paddingY,
      `${cardLabel}: invalid rendered stage max-height (${rendered.maxHeight})`,
    )
    const expectedRenderedStageHeight = Math.min(rendered.svgHeight + rendered.paddingY, rendered.maxHeight)
    const renderedFormulaDiff = Math.abs(rendered.stageHeight - expectedRenderedStageHeight)
    assert(
      renderedFormulaDiff <= STAGE_FORMULA_TOLERANCE_PX,
      `${cardLabel}: rendered stage height (${rendered.stageHeight.toFixed(2)}px) diverged from clamped <svg> height (${expectedRenderedStageHeight.toFixed(2)}px)`,
    )

    const heightDiff = Math.abs(pending.stageHeight - rendered.stageHeight)
    const maxAllowedDiff = Math.max(STAGE_RESERVATION_ABS_TOLERANCE_PX, rendered.stageHeight * STAGE_RESERVATION_REL_TOLERANCE)
    assert(
      heightDiff <= maxAllowedDiff,
      `${cardLabel}: pre-render stage height (${pending.stageHeight.toFixed(2)}px) did not match rendered stage height (${rendered.stageHeight.toFixed(2)}px, svg ${rendered.svgHeight.toFixed(2)}px, diff ${heightDiff.toFixed(2)}px > ${maxAllowedDiff.toFixed(2)}px)`,
    )
  }
  assert(renderedMetrics.cls < 0.1, `${label}: CLS too high (${renderedMetrics.cls.toFixed(4)})`)
}

async function verifyThemeTogglePreservesSvgs(page: Page, cardCount: number, label: string): Promise<void> {
  const themeToggleStart = await page.evaluate(() => {
    const svgs = Array.from(document.querySelectorAll<SVGSVGElement>('[data-lm-mermaid-stage] svg'))
    const allHaveChildren = svgs.every(svg => svg.firstElementChild !== null)
    svgs.forEach((svg, idx) => {
      const markedSvg = svg as SVGSVGElement & { __lmSvgMarker?: string }
      markedSvg.__lmSvgMarker = `svg-${idx}`
      const firstChild = svg.firstElementChild as (Element & { __lmSvgChildMarker?: string }) | null
      if (firstChild)
        firstChild.__lmSvgChildMarker = `child-${idx}`
    })
    const originalDark = document.documentElement.classList.contains('dark')
    const beforeBg = getComputedStyle(document.documentElement).getPropertyValue('--pele-bg').trim()
    const beforeFg = getComputedStyle(document.documentElement).getPropertyValue('--pele-fg').trim()
    document.documentElement.classList.toggle('dark', !originalDark)
    const afterBg = getComputedStyle(document.documentElement).getPropertyValue('--pele-bg').trim()
    const afterFg = getComputedStyle(document.documentElement).getPropertyValue('--pele-fg').trim()
    return {
      svgCount: svgs.length,
      allHaveChildren,
      originalDark,
      beforeBg,
      afterBg,
      beforeFg,
      afterFg,
    }
  })

  assert(
    themeToggleStart.svgCount === cardCount,
    `${label}: expected ${cardCount} rendered SVGs for theme toggle check, found ${themeToggleStart.svgCount}`,
  )
  assert(themeToggleStart.allHaveChildren, `${label}: rendered <svg> had no child elements before theme toggle`)
  assert(
    themeToggleStart.beforeBg.length > 0 && themeToggleStart.afterBg.length > 0 && themeToggleStart.beforeBg !== themeToggleStart.afterBg,
    `${label}: --pele-bg did not change immediately on theme toggle (${themeToggleStart.beforeBg} -> ${themeToggleStart.afterBg})`,
  )
  assert(
    themeToggleStart.beforeFg.length > 0 && themeToggleStart.afterFg.length > 0 && themeToggleStart.beforeFg !== themeToggleStart.afterFg,
    `${label}: --pele-fg did not change immediately on theme toggle (${themeToggleStart.beforeFg} -> ${themeToggleStart.afterFg})`,
  )

  // Keep `.dark` toggled past microtasks and any debounced observer window before verifying node identity.
  await page.waitForTimeout(THEME_TOGGLE_SETTLE_MS)

  const themeToggleSettled = await page.evaluate((originalDark) => {
    const svgs = Array.from(document.querySelectorAll<SVGSVGElement>('[data-lm-mermaid-stage] svg'))
    const preservedAll = svgs.every((svg, idx) => {
      const sameSvg = (svg as SVGSVGElement & { __lmSvgMarker?: string }).__lmSvgMarker === `svg-${idx}`
      const sameFirstChild = (svg.firstElementChild as (Element & { __lmSvgChildMarker?: string }) | null)?.__lmSvgChildMarker === `child-${idx}`
      return sameSvg && sameFirstChild
    })
    const settledBg = getComputedStyle(document.documentElement).getPropertyValue('--pele-bg').trim()
    const settledFg = getComputedStyle(document.documentElement).getPropertyValue('--pele-fg').trim()
    document.documentElement.classList.toggle('dark', originalDark)
    const restoredBg = getComputedStyle(document.documentElement).getPropertyValue('--pele-bg').trim()
    const restoredFg = getComputedStyle(document.documentElement).getPropertyValue('--pele-fg').trim()
    return {
      svgCount: svgs.length,
      preservedAll,
      settledBg,
      settledFg,
      restoredBg,
      restoredFg,
    }
  }, themeToggleStart.originalDark)

  assert(
    themeToggleSettled.svgCount === cardCount && themeToggleSettled.preservedAll,
    `${label}: theme toggle destroyed or re-rendered <svg> after ${THEME_TOGGLE_SETTLE_MS}ms`,
  )
  assert(
    themeToggleSettled.settledBg === themeToggleStart.afterBg && themeToggleSettled.settledFg === themeToggleStart.afterFg,
    `${label}: --pele-bg/--pele-fg drifted while theme stayed toggled`,
  )
  assert(
    themeToggleSettled.restoredBg === themeToggleStart.beforeBg && themeToggleSettled.restoredFg === themeToggleStart.beforeFg,
    `${label}: --pele-bg/--pele-fg did not restore after toggling theme back`,
  )
}

async function verifyCardControlsAndProseIsolation(page: Page, firstCard: Locator, label: string): Promise<string> {
  const hasNotProse = await firstCard.evaluate(el => el.classList.contains('not-prose'))
  assert(hasNotProse, `${label}: Mermaid card figure must carry not-prose to block Hextra prose leakage`)

  const rawSource = (await firstCard.locator('[data-lm-mermaid-source-text]').textContent()) ?? ''
  assert(rawSource.trim().length > 0, `${label}: empty card source`)

  await firstCard.locator('[data-lm-mermaid-copy]').click()
  const copied = await page.evaluate(() => (window as unknown as { __lmLastCopied?: string }).__lmLastCopied ?? '')
  assert(copied === rawSource, `${label}: inline Copy did not copy raw Mermaid source`)

  await clickAndVerifySvgDownload(page, firstCard.locator('[data-lm-mermaid-download]'), `${label} inline diagram download`)

  await firstCard.locator('[data-lm-mermaid-view="source"]').click()
  assert(await firstCard.getAttribute('data-lm-mermaid-state') === 'source', `${label}: failed to switch to Source view`)
  assert(await firstCard.locator('[data-lm-mermaid-source]').isVisible(), `${label}: Source panel not visible`)
  assert(!(await firstCard.locator('[data-lm-mermaid-stage]').isVisible()), `${label}: Stage should hide in Source view`)
  const preFontWeight = await firstCard.locator('.lm-mermaid-source pre').evaluate(el => getComputedStyle(el).fontWeight)
  assert(preFontWeight === '400', `${label}: Source <pre> font-weight leaked prose style (got ${preFontWeight})`)

  await clickAndVerifySvgDownload(page, firstCard.locator('[data-lm-mermaid-download]'), `${label} source-view download`)

  await firstCard.locator('[data-lm-mermaid-view="diagram"]').click()
  assert(await firstCard.getAttribute('data-lm-mermaid-state') === 'diagram', `${label}: failed to switch back to Diagram view`)

  return rawSource
}

async function verifyDialogPanZoom(page: Page, firstCard: Locator, rawSource: string, label: string): Promise<void> {
  const expandBtn = firstCard.locator('[data-lm-mermaid-expand]')
  await expandBtn.click()
  const dialog = page.locator('dialog.lm-panzoom-dialog')
  await dialog.waitFor({ state: 'visible' })
  const isModal = await dialog.evaluate(el => el.matches(':modal'))
  assert(isModal, `${label}: expanded dialog is not modal`)

  await dialog.locator('[data-lm-panzoom-actual]').click()
  const atActual = await waitForSurfaceTransform(page, dialog, t => Math.abs(t.scale - 1) < 0.001, `${label}: 100% scale`)
  assert(await dialog.locator('[data-lm-panzoom-label]').textContent() === '100%', `${label}: 100% button did not set label to 100%`)

  await dialog.locator('[data-lm-panzoom-in]').click()
  const afterIn = await waitForSurfaceTransform(page, dialog, t => t.scale > atActual.scale + 0.1, `${label}: Zoom in`)

  await dialog.locator('[data-lm-panzoom-out]').click()
  await waitForSurfaceTransform(page, dialog, t => t.scale < afterIn.scale - 0.1, `${label}: Zoom out`)

  // Wheel pan and Ctrl+wheel zoom on the viewport.
  const vpBox = await dialog.locator('[data-lm-panzoom-viewport]').boundingBox()
  assert(vpBox !== null && vpBox.width > 0 && vpBox.height > 0, `${label}: dialog viewport has no box`)
  await page.mouse.move(vpBox.x + vpBox.width / 2, vpBox.y + vpBox.height / 2)
  const beforePan = await readSurfaceTransform(dialog)
  assert(beforePan !== null, `${label}: missing surface transform before wheel pan`)
  await page.mouse.wheel(40, 30)
  const afterPan = await waitForSurfaceTransform(
    page,
    dialog,
    t => t.x !== beforePan.x || t.y !== beforePan.y,
    `${label}: wheel pan`,
  )

  await page.keyboard.down('Control')
  await page.mouse.wheel(0, -100)
  await page.keyboard.up('Control')
  await waitForSurfaceTransform(page, dialog, t => t.scale > afterPan.scale + 0.005, `${label}: Ctrl+wheel zoom`)

  // Fit button recenters pan to (0, 0).
  await dialog.locator('[data-lm-panzoom-fit]').click()
  await waitForSurfaceTransform(page, dialog, t => Math.abs(t.x) < 1 && Math.abs(t.y) < 1, `${label}: Fit recenter`)

  // Dialog Copy & Download.
  await page.evaluate(() => {
    ;(window as unknown as { __lmLastCopied?: string }).__lmLastCopied = ''
  })
  await dialog.locator('[data-lm-panzoom-copy]').click()
  const dialogCopied = await page.evaluate(() => (window as unknown as { __lmLastCopied?: string }).__lmLastCopied ?? '')
  assert(dialogCopied === rawSource, `${label}: dialog Copy did not copy raw Mermaid source`)

  await clickAndVerifySvgDownload(page, dialog.locator('[data-lm-panzoom-download]'), `${label} dialog SVG download`)

  // Close via [X] restores focus to Expand button.
  await dialog.locator('[data-lm-panzoom-close]').click()
  await dialog.waitFor({ state: 'hidden' })
  await assertExpandFocusRestored(page, label, '[X]')

  // Re-open and close via Escape restores focus to Expand button.
  await expandBtn.click()
  await dialog.waitFor({ state: 'visible' })
  await page.keyboard.press('Escape')
  await dialog.waitFor({ state: 'hidden' })
  await assertExpandFocusRestored(page, label, 'Escape')
}

async function verifyInteractivePage(
  browser: Browser,
  baseUrl: string,
  route: string,
  viewport: { name: string, width: number, height: number },
  theme: 'light' | 'dark',
): Promise<void> {
  const label = `${route} [${viewport.name}/${theme}]`
  const context = await createIsolatedContext(browser, {
    width: viewport.width,
    height: viewport.height,
    theme,
  })
  try {
    const page = await context.newPage()
    const tracker = attachPageTrackers(page)

    const { pendingSnapshot, mermaidScriptRequested } = await loadPageAndMeasurePendingStages(page, `${baseUrl}${route}`, label)
    await applyThemeClass(page, theme)

    const cardCount = await page.locator('[data-lm-mermaid-card]').count()
    assert(cardCount > 0, `${label}: expected at least one Mermaid card`)
    await waitForAllCardsRendered(page, cardCount, label)

    await verifyStageReservationAndCls(page, pendingSnapshot, mermaidScriptRequested, cardCount, label)
    await verifyThemeTogglePreservesSvgs(page, cardCount, label)

    const firstCard = page.locator('[data-lm-mermaid-card]').first()
    const rawSource = await verifyCardControlsAndProseIsolation(page, firstCard, label)
    await verifyDialogPanZoom(page, firstCard, rawSource, label)

    assertCleanTracker(tracker, label)
  }
  finally {
    await context.close()
  }
}

async function clickDiagramLinkAndVerifyNavigation(page: Page, link: Locator, baseUrl: string, label: string): Promise<void> {
  const expectedHref = await link.getAttribute('href')
  assert(expectedHref, `${label}: missing /docs/troubleshooting/ link`)
  const expectedUrl = new URL(expectedHref, baseUrl)
  await Promise.all([
    page.waitForURL(
      url => url.pathname === expectedUrl.pathname && url.search === expectedUrl.search && url.hash === expectedUrl.hash,
      { waitUntil: 'networkidle' },
    ),
    link.click(),
  ])
}

async function verifyTroubleshootingDiagramLinks(browser: Browser, baseUrl: string): Promise<void> {
  const label = `${TROUBLESHOOTING_ROUTE} [links]`
  const context = await createIsolatedContext(browser, { width: 1280, height: 800, theme: 'light' })
  try {
    const page = await context.newPage()
    const tracker = attachPageTrackers(page)

    await page.goto(`${baseUrl}${TROUBLESHOOTING_ROUTE}`, { waitUntil: 'networkidle' })
    const cardCount = await page.locator('[data-lm-mermaid-card]').count()
    assert(cardCount > 0, `${label}: expected at least one Mermaid card`)
    await waitForAllCardsRendered(page, cardCount, label)

    const firstCard = page.locator('[data-lm-mermaid-card]').first()
    const inlineLink = firstCard.locator('[data-lm-mermaid-stage] svg a[href^="/docs/troubleshooting/"]').first()
    const inlineDecoration = await inlineLink.evaluate(el => getComputedStyle(el).textDecorationLine)
    assert(inlineDecoration === 'none', `${label}: inline SVG link inherited prose underline (got ${inlineDecoration})`)
    await clickDiagramLinkAndVerifyNavigation(page, inlineLink, baseUrl, `${label} inline`)

    await page.goto(`${baseUrl}${TROUBLESHOOTING_ROUTE}`, { waitUntil: 'networkidle' })
    await waitForAllCardsRendered(page, cardCount, `${label} (return)`)
    const dialog = page.locator('dialog.lm-panzoom-dialog')
    await page.locator('[data-lm-mermaid-card]').first().locator('[data-lm-mermaid-expand]').click()
    await dialog.waitFor({ state: 'visible' })
    const dialogLink = dialog.locator('[data-lm-panzoom-surface] svg a[href^="/docs/troubleshooting/"]').first()
    const dialogDecoration = await dialogLink.evaluate(el => getComputedStyle(el).textDecorationLine)
    assert(dialogDecoration === 'none', `${label}: dialog SVG link inherited prose underline (got ${dialogDecoration})`)
    await clickDiagramLinkAndVerifyNavigation(page, dialogLink, baseUrl, `${label} dialog`)

    assertCleanTracker(tracker, label)
  }
  finally {
    await context.close()
  }
}

async function verifyWideMobileDiagramScroll(browser: Browser, baseUrl: string): Promise<void> {
  const label = `${WIDE_DIAGRAM_ROUTE} [mobile-wide-scroll]`
  const context = await createIsolatedContext(browser, { width: 390, height: 844, theme: 'light' })
  try {
    const page = await context.newPage()
    const tracker = attachPageTrackers(page)
    await page.goto(`${baseUrl}${WIDE_DIAGRAM_ROUTE}`, { waitUntil: 'networkidle' })
    const cardCount = await page.locator('[data-lm-mermaid-card]').count()
    assert(cardCount > 0, `${label}: expected Mermaid cards`)
    await waitForAllCardsRendered(page, cardCount, label)

    const metrics = await page.evaluate(() => {
      const stages = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-stage]')).map((stage) => {
        const svg = stage.querySelector<SVGSVGElement>('svg')
        return {
          minW: stage.style.getPropertyValue('--lm-mermaid-min-w').trim(),
          scrollWidth: stage.scrollWidth,
          clientWidth: stage.clientWidth,
          svgWidth: svg?.getBoundingClientRect().width ?? 0,
        }
      })
      return {
        docOverflow: document.documentElement.scrollWidth - window.innerWidth,
        stages,
      }
    })

    assert(metrics.docOverflow <= 1, `${label}: wide diagram caused document-level horizontal overflow (${metrics.docOverflow}px)`)
    const wideStages = metrics.stages.filter(s => s.minW.length > 0)
    assert(wideStages.length > 0, `${label}: expected at least one wide diagram with --lm-mermaid-min-w`)
    for (const stage of wideStages) {
      assert(
        stage.scrollWidth > stage.clientWidth && stage.svgWidth > stage.clientWidth,
        `${label}: wide diagram did not preserve legible horizontal scroll on 390px viewport (${JSON.stringify(stage)})`,
      )
    }
    assertCleanTracker(tracker, label)
  }
  finally {
    await context.close()
  }
}

async function verifySourceFallbackState(page: Page, contextLabel: string): Promise<void> {
  const fallbackState = await page.evaluate(() => {
    const cards = Array.from(document.querySelectorAll<HTMLElement>('[data-lm-mermaid-card]'))
    return {
      hasJsClass: document.documentElement.classList.contains('lm-mermaid-js'),
      cardCount: cards.length,
      cards: cards.map(card => ({
        headerDisplay: getComputedStyle(card.querySelector('.lm-mermaid-header')!).display,
        stageDisplay: getComputedStyle(card.querySelector('.lm-mermaid-stage')!).display,
        sourceDisplay: getComputedStyle(card.querySelector('.lm-mermaid-source')!).display,
        sourceTextLength: (card.querySelector('[data-lm-mermaid-source-text]')?.textContent ?? '').trim().length,
      })),
    }
  })

  assert(!fallbackState.hasJsClass, `${contextLabel}: html should not carry lm-mermaid-js`)
  assert(fallbackState.cardCount > 0, `${contextLabel}: expected Mermaid cards`)
  for (const [idx, card] of fallbackState.cards.entries()) {
    assert(card.headerDisplay === 'none', `${contextLabel} card #${idx + 1}: header should be hidden`)
    assert(card.stageDisplay === 'none', `${contextLabel} card #${idx + 1}: stage should be hidden`)
    assert(card.sourceDisplay !== 'none', `${contextLabel} card #${idx + 1}: source should be visible`)
    assert(card.sourceTextLength > 0, `${contextLabel} card #${idx + 1}: source text should be non-empty`)
  }
}

async function verifyNoJsFallback(browser: Browser, baseUrl: string): Promise<void> {
  const context = await createIsolatedContext(browser, {
    width: 1280,
    height: 800,
    theme: 'light',
    javaScriptEnabled: false,
  })
  try {
    const page = await context.newPage()
    const tracker = attachPageTrackers(page)
    await page.goto(`${baseUrl}/docs/reference/oauth-api/`, { waitUntil: 'networkidle' })
    await verifySourceFallbackState(page, 'no-JS /docs/reference/oauth-api/')
    assertCleanTracker(tracker, 'no-JS /docs/reference/oauth-api/')
  }
  finally {
    await context.close()
  }
}

async function verifyBrokenScriptFallback(browser: Browser, baseUrl: string): Promise<void> {
  const context = await createIsolatedContext(browser, {
    width: 1280,
    height: 800,
    theme: 'light',
  })
  try {
    const page = await context.newPage()
    const pageErrors: string[] = []
    page.on('pageerror', (err) => {
      pageErrors.push(err.message)
    })
    await page.route('**/js/generated/mermaid-card*', route => route.fulfill({ status: 500, body: 'Internal Server Error' }))
    await page.goto(`${baseUrl}/docs/reference/oauth-api/`, { waitUntil: 'networkidle' })
    await verifySourceFallbackState(page, 'broken-script /docs/reference/oauth-api/')
    assert(pageErrors.length === 0, `broken-script /docs/reference/oauth-api/: uncaught page errors: ${pageErrors.join(', ')}`)
  }
  finally {
    await context.close()
  }
}

async function verifyNonMermaidHomePage(browser: Browser, baseUrl: string): Promise<void> {
  const context = await createIsolatedContext(browser, { width: 1280, height: 800, theme: 'light' })
  try {
    const page = await context.newPage()
    const tracker = attachPageTrackers(page)
    await page.goto(`${baseUrl}/`, { waitUntil: 'load' })
    await waitForPageAssetsSettled(page, tracker)

    const homeCheck = await page.evaluate(() => ({
      hasJsClass: document.documentElement.classList.contains('lm-mermaid-js'),
      mermaidScripts: Array.from(document.querySelectorAll('script[src]'))
        .map(el => el.getAttribute('src') ?? '')
        .filter(src => src.includes('mermaid-card') || src.includes('mermaid')),
      mermaidInlineScripts: Array.from(document.querySelectorAll('script:not([src])'))
        .map(el => el.textContent ?? '')
        .filter(text => text.includes('lm-mermaid-js')),
      mermaidStyles: Array.from(document.querySelectorAll('link[rel~="stylesheet"][href]'))
        .map(el => el.getAttribute('href') ?? '')
        .filter(href => href.includes('diagram-palette') || href.includes('mermaid-card') || href.includes('panzoom-dialog')),
    }))

    assert(!homeCheck.hasJsClass, 'home page (/): html must not carry lm-mermaid-js')
    assert(homeCheck.mermaidScripts.length === 0, `home page (/): unexpected Mermaid scripts: ${homeCheck.mermaidScripts.join(', ')}`)
    assert(homeCheck.mermaidInlineScripts.length === 0, 'home page (/): unexpected inline lm-mermaid-js script')
    assert(homeCheck.mermaidStyles.length === 0, `home page (/): unexpected Mermaid stylesheets: ${homeCheck.mermaidStyles.join(', ')}`)
    const mermaidRequests = tracker.allRequests.filter(url => url.includes('mermaid-card') || url.includes('diagram-palette'))
    assert(mermaidRequests.length === 0, `home page (/): requested Mermaid assets: ${mermaidRequests.join(', ')}`)
    assertCleanTracker(tracker, 'home page (/)')
  }
  finally {
    await context.close()
  }
}

async function verifyCliReplay(browser: Browser, baseUrl: string): Promise<void> {
  const context = await createIsolatedContext(browser, { width: 1280, height: 800, theme: 'light' })
  try {
    const page = await context.newPage()
    // Deliver the script first. The player measures character width only at mount.
    await page.route('**/asciinema-player.css', async (route) => {
      await page.waitForFunction(() => 'AsciinemaPlayer' in window)
      await route.continue()
    })
    await page.goto(baseUrl, { waitUntil: 'domcontentloaded' })
    const frame = page.locator('.lm-cli-cast-frame')
    await frame.scrollIntoViewIfNeeded()
    const playback = frame.locator('.ap-playback-button')
    await expect(playback).toHaveAttribute('aria-label', 'Pause')
    // Pause and seek to 40% of the recording, where the command and its output are visible.
    const wrapper = frame.locator('.ap-wrapper')
    await wrapper.press('Space')
    await expect(playback).toHaveAttribute('aria-label', 'Play')
    await wrapper.press('4')
    const command = frame.locator('.ap-row span').filter({ hasText: 'leapmux agent list' })
    await expect(command).toBeVisible()
    const playerWidth = await frame.locator('.ap-player').evaluate(el => el.clientWidth)
    await expect.poll(() => frame.locator('.ap-term').evaluate(el => el.clientWidth)).toBeGreaterThanOrEqual(playerWidth - 1)
    const terminal = frame.locator('.ap-term-text')
    const pausedText = await terminal.textContent()
    assert(pausedText, 'The paused CLI replay has no text.')
    for (const theme of THEMES) {
      await applyThemeClass(page, theme)
      // The player parses these values as hex even when CSS accepts other formats.
      for (const channel of ['foreground', 'background']) {
        await expect(terminal).toHaveCSS(`--term-color-${channel}`, /^#(?:[\da-f]{3}){1,2}$/iu)
      }
      const background = await frame.evaluate(el => getComputedStyle(el).backgroundColor)
      // The player paints the background on a canvas and renders text in HTML.
      // A CSS check alone misses a black canvas underneath dark command text.
      await expect.poll(() => frame.locator('.ap-term canvas').evaluate((canvas: HTMLCanvasElement) => {
        const [r, g, b, a] = canvas.getContext('2d')!.getImageData(1, 1, 1, 1).data
        return a === 255
          ? `rgb(${r}, ${g}, ${b})`
          : 'transparent'
      }), { message: `CLI replay canvas in ${theme} mode` }).toBe(background)
      const foreground = await frame.locator('.lm-cli-cast-title').evaluate(el => getComputedStyle(el).color)
      await expect(command).toHaveCSS('color', foreground)
      await expect(terminal).toHaveText(pausedText)
      await expect(frame.locator('.ap-overlay-start')).toBeHidden()
      await expect(playback).toHaveAttribute('aria-label', 'Play')
      await expect(frame.locator('.ap-control-bar')).toHaveCSS('opacity', '1')
    }
    await playback.click()
    await expect(playback).toHaveAttribute('aria-label', 'Pause')
    await applyThemeClass(page, 'light')
    await expect(playback).toHaveAttribute('aria-label', 'Pause')
    await expect(command).toBeVisible()
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.reload({ waitUntil: 'domcontentloaded' })
    await frame.scrollIntoViewIfNeeded()
    await expect(terminal).toContainText('payments-api')
    await expect(frame.locator('.ap-overlay-start')).toBeVisible()
    await expect(playback).toHaveAttribute('aria-label', 'Play')
    await playback.click()
    await expect(playback).toHaveAttribute('aria-label', 'Pause')
    await applyThemeClass(page, 'dark')
    await expect(playback).toHaveAttribute('aria-label', 'Pause')
  }
  finally {
    await context.close()
  }
}

async function verifyBrowserTabScene(browser: Browser, baseUrl: string): Promise<void> {
  for (const scenario of [
    {
      theme: 'light',
      width: 1440,
      height: 900,
      rowSizes: [3, 3],
      filename: 'browser-tab-workflow-light-2x.mp4',
    },
    {
      theme: 'dark',
      width: 390,
      height: 844,
      rowSizes: [2, 2, 2],
      filename: 'browser-tab-workflow-dark.mp4',
    },
  ] as const) {
    const { theme, width, height, rowSizes, filename } = scenario
    const context = await createIsolatedContext(browser, {
      width,
      height,
      theme,
      deviceScaleFactor: 2,
    })
    try {
      const page = await context.newPage()
      await page.goto(`${baseUrl}/`, { waitUntil: 'domcontentloaded' })
      const scenes = page.getByRole('tablist', { name: 'Scenes' })
      const layout = scenes.getByRole('tab', { name: 'Tiles, floating windows, drop-down terminal' })
      await layout.click()
      await layout.press('ArrowRight')
      const tab = scenes.getByRole('tab', { name: 'Browser tabs' })
      await expect(tab).toBeFocused()
      await expect(tab).toHaveAttribute('aria-selected', 'true')

      const panel = page.getByRole('tabpanel', { name: 'Browser tabs' })
      const video = panel.locator(`video[data-theme-variant="${theme}"]`)
      await video.scrollIntoViewIfNeeded()
      await expect.poll(() => video.evaluate((element: HTMLVideoElement) => element.currentTime)).toBeGreaterThan(0.4)
      const source = await video.evaluate((element: HTMLVideoElement) => new URL(element.currentSrc).pathname)
      assert(source.endsWith(`/videos/docs/${filename}`), `Browser tab scene (${theme}): unexpected video source ${source}`)
      const inactiveVideo = panel.locator(`video:not([data-theme-variant="${theme}"])`)
      assert(await inactiveVideo.locator('source').count() === 0, `Browser tab scene (${theme}): assigned a source to the inactive video`)

      const displayedRows = await scenes.getByRole('tab').evaluateAll((tabs) => {
        const tops = tabs
          .map(tab => tab.getBoundingClientRect().top)
          .sort((a, b) => a - b)
        const rows: Array<{ top: number, count: number }> = []
        for (const top of tops) {
          const current = rows.at(-1)
          if (current && Math.abs(top - current.top) <= 2)
            current.count++
          else
            rows.push({ top, count: 1 })
        }
        return rows.map(row => row.count)
      })
      assert(displayedRows.join(',') === rowSizes.join(','), `Browser tab scene (${theme}): expected rows of ${rowSizes.join(',')}, got ${displayedRows.join(',')}`)
    }
    finally {
      await context.close()
    }
  }
}

async function main(): Promise<void> {
  assert(existsSync(PUBLIC_DIR), `Missing built site directory: ${PUBLIC_DIR}. Run \`task site\` first.`)
  const mermaidRoutes = findMermaidRoutes(PUBLIC_DIR)
  const totalDiagrams = mermaidRoutes.reduce((sum, entry) => sum + entry.cardCount, 0)
  // The check of each card proves nothing when the build renders no card, so state the number of diagrams that exist.
  assert(mermaidRoutes.length >= 7, `Expected at least 7 Mermaid docs pages, found ${mermaidRoutes.length}`)
  assert(totalDiagrams >= 7, `Expected at least 7 Mermaid diagrams, found ${totalDiagrams}`)

  const { server, baseUrl } = await startStaticSiteServer(PUBLIC_DIR)
  let browser: Browser | undefined
  try {
    browser = await chromium.launch({ headless: true })
    await verifyAllMermaidPages(browser, baseUrl, mermaidRoutes)

    const interactiveTasks: Array<() => Promise<void>> = []
    for (const route of INTERACTIVE_ROUTES) {
      for (const viewport of VIEWPORTS) {
        for (const theme of THEMES)
          interactiveTasks.push(() => verifyInteractivePage(browser!, baseUrl, route, viewport, theme))
      }
    }
    interactiveTasks.push(
      () => verifyTroubleshootingDiagramLinks(browser!, baseUrl),
      () => verifyWideMobileDiagramScroll(browser!, baseUrl),
      () => verifyNoJsFallback(browser!, baseUrl),
      () => verifyBrokenScriptFallback(browser!, baseUrl),
      () => verifyNonMermaidHomePage(browser!, baseUrl),
      () => verifyCliReplay(browser!, baseUrl),
      () => verifyBrowserTabScene(browser!, baseUrl),
    )

    await runPool(interactiveTasks, MAX_CONCURRENT_CHECKS, task => task())

    console.log(
      `Verified ${mermaidRoutes.length} Mermaid docs pages (${totalDiagrams} diagrams, 0 label overflows), ${INTERACTIVE_ROUTES.length} interactive pages across desktop/mobile light/dark, troubleshooting diagram links, wide mobile scroll, no-JS & failed-script fallbacks, home page isolation, CLI replay colors and playback, and Browser tab scene playback.`,
    )
  }
  finally {
    await browser?.close()
    server.closeAllConnections()
    await new Promise<void>(resolveClose => server.close(() => resolveClose()))
  }
}

await main()
