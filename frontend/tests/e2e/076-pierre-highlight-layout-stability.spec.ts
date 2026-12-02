import type { Page } from '@playwright/test'
import { rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { settleFrames } from './helpers/frames'
import { createTestDirectory } from './helpers/runDirectory'
import { openFileInDiffMode, treeRow } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { commitFile, initGitRepo } from './helpers/worktree'

interface RectSummary {
  x: number
  y: number
  width: number
  height: number
}

interface LayoutSnapshot {
  container: RectSummary
  markers: Record<string, RectSummary>
  separators: RectSummary[]
  gutterRightEdges: number[]
}

/**
 * Intercept requests matching `urlPattern` across both the page and its Web
 * Workers so a test can measure an intermediate phase deterministically and
 * then release the network gate cleanly.
 */
async function holdNetworkPattern(page: Page, urlPattern: string): Promise<{ release: () => Promise<void> }> {
  let released = false
  let resolveGate!: () => void
  const gate = new Promise<void>((resolve) => {
    resolveGate = resolve
  })
  const inFlight = new Set<Promise<void>>()

  const handler = async (route: Parameters<Parameters<Page['route']>[1]>[0]): Promise<void> => {
    const task = (async () => {
      if (!released)
        await gate
      await route.continue().catch(() => {})
    })()
    inFlight.add(task)
    try {
      await task
    }
    finally {
      inFlight.delete(task)
    }
  }

  await page.context().route(urlPattern, handler)

  return {
    release: async () => {
      if (released)
        return
      released = true
      resolveGate()
      await Promise.all([...inFlight])
      await page.context().unroute(urlPattern, handler)
    },
  }
}

async function holdHighlightsWasm(page: Page): Promise<{ release: () => Promise<void> }> {
  return holdNetworkPattern(page, '**/highlights-*.wasm*')
}

/**
 * Measure container dimensions, exact viewport text coordinates of `markerTexts`
 * (piercing open Shadow DOM and token span splits), hunk separator rects, and
 * gutter right edges inside `rootSelector`.
 */
async function measureCodeLayout(
  page: Page,
  rootKind: 'read' | 'diff',
  markerTexts: readonly string[],
): Promise<LayoutSnapshot> {
  return page.evaluate(({ kind, markers }) => {
    const content = document.querySelector<HTMLElement>('[data-testid="file-viewer-content"]')
    if (!content)
      throw new Error('Missing visible file-viewer-content')

    const container = kind === 'diff'
      ? content.querySelector<HTMLElement>('[data-file-diff]')
      : (content.firstElementChild?.firstElementChild?.firstElementChild as HTMLElement | null)
    if (!container)
      throw new Error(`Missing ${kind} container`)

    const toRect = (r: DOMRect): RectSummary => ({
      x: r.left,
      y: r.top,
      width: r.width,
      height: r.height,
    })

    // Collect text nodes inside code content (skipping gutter, separators, style, svg).
    const textNodes: Text[] = []
    const separators: RectSummary[] = []
    const gutterRightEdges: number[] = []

    const walk = (node: Node, inSkippedChrome: boolean): void => {
      if (node instanceof Element) {
        const tag = node.tagName.toLowerCase()
        if (tag === 'style' || tag === 'script' || tag === 'svg')
          return
        if (node.hasAttribute('data-separator')) {
          const r = node.getBoundingClientRect()
          if (r.width > 0 && r.height > 0)
            separators.push(toRect(r))
        }
        if (
          node.hasAttribute('data-column-number')
          || (node.hasAttribute('data-gutter') && node.querySelector('[data-column-number]') === null)
        ) {
          const r = node.getBoundingClientRect()
          if (r.width > 0 && r.height > 0)
            gutterRightEdges.push(r.right)
        }
        const skip = inSkippedChrome
          || node.hasAttribute('data-gutter')
          || node.hasAttribute('data-column-number')
          || node.hasAttribute('data-separator')
        if (node.shadowRoot) {
          for (const child of node.shadowRoot.childNodes)
            walk(child, skip)
          return
        }
        for (const child of node.childNodes)
          walk(child, skip)
        return
      }
      if (node.nodeType === Node.TEXT_NODE && !inSkippedChrome)
        textNodes.push(node as Text)
    }

    walk(container, false)

    // Group adjacent text nodes within each line container so a marker split
    // across multiple syntax-highlighted <span> elements still resolves cleanly.
    const findMarkerRect = (needle: string): RectSummary => {
      for (let i = 0; i < textNodes.length; i++) {
        let combined = ''
        const run: { node: Text, start: number, end: number }[] = []
        const lineHost = textNodes[i]!.parentElement?.closest('[data-line], [data-line-num], [data-plain-diff-change]') ?? textNodes[i]!.parentElement
        for (let j = i; j < textNodes.length; j++) {
          const n = textNodes[j]!
          const host = n.parentElement?.closest('[data-line], [data-line-num], [data-plain-diff-change]') ?? n.parentElement
          if (j > i && host !== lineHost)
            break
          const start = combined.length
          combined += n.data
          run.push({ node: n, start, end: combined.length })
          const idx = combined.indexOf(needle)
          if (idx !== -1) {
            const endIdx = idx + needle.length
            const startSeg = run.find(s => idx >= s.start && idx < s.end)!
            const endSeg = run.find(s => endIdx > s.start && endIdx <= s.end)!
            const range = document.createRange()
            range.setStart(startSeg.node, idx - startSeg.start)
            range.setEnd(endSeg.node, endIdx - endSeg.start)
            return toRect(range.getBoundingClientRect())
          }
        }
      }
      throw new Error(`Marker not found in ${kind} view: ${needle}`)
    }

    const markerRects: Record<string, RectSummary> = {}
    for (const m of markers)
      markerRects[m] = findMarkerRect(m)

    // Deduplicate separators at identical coordinates (Pierre renders matching
    // separator elements across gutter/content/split columns).
    const uniqueSeparators: RectSummary[] = []
    for (const sep of separators) {
      if (!uniqueSeparators.some(existing => Math.abs(existing.y - sep.y) < 0.5 && Math.abs(existing.height - sep.height) < 0.5))
        uniqueSeparators.push(sep)
    }

    return {
      container: toRect(container.getBoundingClientRect()),
      markers: markerRects,
      separators: uniqueSeparators,
      gutterRightEdges: Array.from(new Set(gutterRightEdges.map(v => Math.round(v * 100) / 100))).sort((a, b) => a - b),
    }
  }, {
    kind: rootKind,
    markers: [...markerTexts],
  })
}

/**
 * Start observing the target container's height so any intermediate collapse
 * (such as an empty 0px `<diffs-container>` before Pierre's first paint) or
 * transient height drift is caught.
 */
async function startHeightStabilityProbe(page: Page, rootKind: 'read' | 'diff'): Promise<void> {
  await page.evaluate((kind) => {
    const content = document.querySelector<HTMLElement>('[data-testid="file-viewer-content"]')!
    const container = kind === 'diff'
      ? content.querySelector<HTMLElement>('[data-file-diff]')!
      : (content.firstElementChild!.firstElementChild!.firstElementChild as HTMLElement)
    const initial = container.getBoundingClientRect().height
    const state = {
      minHeight: initial,
      maxHeight: initial,
      samples: [initial],
      disconnect: () => {},
    }
    const observer = new ResizeObserver(() => {
      const h = container.getBoundingClientRect().height
      state.samples.push(h)
      if (h < state.minHeight)
        state.minHeight = h
      if (h > state.maxHeight)
        state.maxHeight = h
    })
    observer.observe(container)
    state.disconnect = () => observer.disconnect()
    ;(window as unknown as Record<string, unknown>).__layoutProbe = state
  }, rootKind)
}

async function stopHeightStabilityProbe(page: Page): Promise<{ minHeight: number, maxHeight: number, samples: number[] }> {
  return page.evaluate(() => {
    const w = window as unknown as Record<string, { minHeight: number, maxHeight: number, samples: number[], disconnect: () => void }>
    const probe = w.__layoutProbe!
    probe.disconnect()
    delete w.__layoutProbe
    return { minHeight: probe.minHeight, maxHeight: probe.maxHeight, samples: probe.samples }
  })
}

function expectZeroDrift(
  label: string,
  before: LayoutSnapshot,
  after: LayoutSnapshot,
  probe: { minHeight: number, maxHeight: number, samples: number[] },
): void {
  // Layout boxes (container, ResizeObserver min/max, gutters, separators, line y/height)
  // must match identically. Inline text Range x/width allows Blink's 1/64px (0.015625px)
  // LayoutUnit rounding quantum when a single text node splits into inline token <span>s.
  const BOX_TOLERANCE = 0.01
  const INLINE_RUN_QUANTUM = 0.05
  expect(
    Math.abs(after.container.width - before.container.width),
    `${label}: container width drifted (${before.container.width} -> ${after.container.width})`,
  ).toBeLessThanOrEqual(BOX_TOLERANCE)
  expect(
    Math.abs(after.container.height - before.container.height),
    `${label}: container height drifted (${before.container.height} -> ${after.container.height})`,
  ).toBeLessThanOrEqual(BOX_TOLERANCE)
  expect(
    Math.abs(probe.minHeight - before.container.height),
    `${label}: container height collapsed or shrank transiently (initial=${before.container.height}, min=${probe.minHeight}, samples=${JSON.stringify(probe.samples)})`,
  ).toBeLessThanOrEqual(BOX_TOLERANCE)
  expect(
    Math.abs(probe.maxHeight - before.container.height),
    `${label}: container height grew transiently (initial=${before.container.height}, max=${probe.maxHeight}, samples=${JSON.stringify(probe.samples)})`,
  ).toBeLessThanOrEqual(BOX_TOLERANCE)

  for (const key of Object.keys(before.markers)) {
    const b = before.markers[key]!
    const a = after.markers[key]!
    expect(
      Math.abs(a.x - b.x),
      `${label}: marker "${key}" x drifted (${b.x} -> ${a.x})`,
    ).toBeLessThanOrEqual(INLINE_RUN_QUANTUM)
    expect(
      Math.abs(a.y - b.y),
      `${label}: marker "${key}" y drifted (${b.y} -> ${a.y})`,
    ).toBeLessThanOrEqual(BOX_TOLERANCE)
    expect(
      Math.abs(a.width - b.width),
      `${label}: marker "${key}" width drifted (${b.width} -> ${a.width})`,
    ).toBeLessThanOrEqual(INLINE_RUN_QUANTUM)
    expect(
      Math.abs(a.height - b.height),
      `${label}: marker "${key}" height drifted (${b.height} -> ${a.height})`,
    ).toBeLessThanOrEqual(BOX_TOLERANCE)
  }

  expect(
    after.separators.length,
    `${label}: separator count changed (${before.separators.length} -> ${after.separators.length})`,
  ).toBe(before.separators.length)
  for (let i = 0; i < before.separators.length; i++) {
    const b = before.separators[i]!
    const a = after.separators[i]!
    expect(
      Math.abs(a.y - b.y),
      `${label}: separator[${i}] y drifted (${b.y} -> ${a.y})`,
    ).toBeLessThanOrEqual(BOX_TOLERANCE)
    expect(
      Math.abs(a.height - b.height),
      `${label}: separator[${i}] height drifted (${b.height} -> ${a.height})`,
    ).toBeLessThanOrEqual(BOX_TOLERANCE)
  }

  expect(
    after.gutterRightEdges.length,
    `${label}: gutter column count changed (${JSON.stringify(before.gutterRightEdges)} -> ${JSON.stringify(after.gutterRightEdges)})`,
  ).toBe(before.gutterRightEdges.length)
  for (let i = 0; i < before.gutterRightEdges.length; i++) {
    const b = before.gutterRightEdges[i]!
    const a = after.gutterRightEdges[i]!
    expect(
      Math.abs(a - b),
      `${label}: gutter[${i}] right edge drifted (${b} -> ${a})`,
    ).toBeLessThanOrEqual(BOX_TOLERANCE)
  }
}

test.describe('Pierre syntax highlight layout stability', () => {
  test('keeps ReadResultView dimensions and code text positions identical from plain to highlighted', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-read-drift-')
    const wasm = await holdHighlightsWasm(page)
    try {
      const longLine = `const LONG_LINE_HEAD = "${'alpha_beta_gamma_'.repeat(70)}";`
      const lines = [
        '// MARKER_COMMENT italic comment line',
        'export function computeSampleMetrics(input: string): string {',
        '\tconst MARKER_TAB_1 = input.trim();',
        '\t\tconst MARKER_TAB_2 = "wrapped sentence with multiple words so break-word versus break-all wraps at a very distinct boundary inside the file viewer pane MARKER_WRAP_TAIL";',
        '',
        'const MARKER_AFTER_EMPTY = 42;',
        longLine,
        'const MARKER_AFTER_LONG = true;',
        'const line09 = 9;',
        'const line10 = 10;',
        'const line11 = 11;',
        'const MARKER_FINAL = MARKER_TAB_1 + MARKER_TAB_2;',
      ]
      writeFileSync(join(dir, 'sample.ts'), `${lines.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Read Drift', { workingDir: dir })
      await treeRow(page, 'sample.ts').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer).toContainText('MARKER_FINAL')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const markers = [
        'MARKER_COMMENT',
        'computeSampleMetrics',
        'MARKER_TAB_1',
        'MARKER_TAB_2',
        'MARKER_WRAP_TAIL',
        'MARKER_AFTER_EMPTY',
        'LONG_LINE_HEAD',
        'MARKER_AFTER_LONG',
        'MARKER_FINAL',
      ]
      await startHeightStabilityProbe(page, 'read')
      const before = await measureCodeLayout(page, 'read', markers)

      await wasm.release()
      await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const after = await measureCodeLayout(page, 'read', markers)
      const probe = await stopHeightStabilityProbe(page)

      expectZeroDrift('ReadResultView', before, after, probe)
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps unified DiffView dimensions and code text positions identical from plain to highlighted', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-unified-drift-')
    const wasm = await holdHighlightsWasm(page)
    try {
      initGitRepo(dir)
      // 35 lines with edits at lines 5, 13, and 28 create:
      // - 1-line leading gap (line 1, auto-expanded by collapsedContextThreshold: 1)
      // - 1-line interior gap (line 9, auto-expanded)
      // - 8-line interior gap (lines 17..24, separator) and 4-line trailing gap (lines 32..35, separator)
      // - an overlong >1000-char line cut by Pierre LineCuts / cutPierrePlainLine
      const original = Array.from({ length: 35 }, (_, i) => {
        const n = i + 1
        if (n === 5)
          return '\tconst MARKER_OLD_5 = "original line five with enough words to test wrapping across a typical viewport width MARKER_WRAP_5";'
        if (n === 13)
          return '\tconst MARKER_OLD_13 = "original line thirteen";'
        if (n === 28)
          return '\t\tconst MARKER_OLD_28 = "original line twenty eight";'
        return `const fillerLine${String(n).padStart(2, '0')} = ${n};`
      })
      const updated = [...original]
      updated[4] = '\tconst MARKER_NEW_5 = "updated line five with enough words to test wrapping across a typical viewport width MARKER_WRAP_5_NEW";'
      updated[12] = `\tconst MARKER_LONG_13 = "${'token_segment_'.repeat(85)}";`
      updated[27] = '\t\tconst MARKER_NEW_28 = "updated line twenty eight";'

      commitFile(dir, 'diff-sample.ts', `${original.join('\n')}\n`, 'initial')
      writeFileSync(join(dir, 'diff-sample.ts'), `${updated.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Unified Diff Drift', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'diff-sample.ts')

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer.locator('[data-file-diff]')).toContainText('MARKER_NEW_28')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const markers = [
        'fillerLine01',
        'MARKER_OLD_5',
        'MARKER_NEW_5',
        'MARKER_WRAP_5_NEW',
        'fillerLine09',
        'MARKER_OLD_13',
        'MARKER_LONG_13',
        'MARKER_OLD_28',
        'MARKER_NEW_28',
      ]
      await startHeightStabilityProbe(page, 'diff')
      const before = await measureCodeLayout(page, 'diff', markers)

      await wasm.release()
      await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const after = await measureCodeLayout(page, 'diff', markers)
      const probe = await stopHeightStabilityProbe(page)

      expectZeroDrift('DiffView unified', before, after, probe)
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps split DiffView dimensions and code text positions identical from plain to highlighted', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-split-drift-')
    const wasm = await holdHighlightsWasm(page)
    try {
      initGitRepo(dir)
      const original = Array.from({ length: 24 }, (_, i) => {
        const n = i + 1
        if (n === 5)
          return '\tconst MARKER_SPLIT_DEL_1 = "deleted line one with several words to check split column wrapping behavior";'
        if (n === 6)
          return '\tconst MARKER_SPLIT_DEL_2 = "second deleted line creating an asymmetric buffer";'
        if (n === 24)
          return 'const MARKER_EOF_OLD = 24;'
        return `const splitFiller${String(n).padStart(2, '0')} = ${n};`
      })
      const updated = [
        ...original.slice(0, 4),
        '\tconst MARKER_SPLIT_ADD_1 = "single added replacement line with several words to check split column wrapping behavior";',
        ...original.slice(6, 23),
        'const MARKER_EOF_NEW = 240;',
      ]
      // Omit trailing newline on original so Pierre emits a `noEOFCR` marker row.
      commitFile(dir, 'split-sample.ts', original.join('\n'), 'initial')
      writeFileSync(join(dir, 'split-sample.ts'), `${updated.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Split Diff Drift', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'split-sample.ts')
      await page.getByTestId('diff-mode-split').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer.locator('[data-file-diff]')).toContainText('MARKER_EOF_NEW')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const markers = [
        'MARKER_SPLIT_DEL_1',
        'MARKER_SPLIT_DEL_2',
        'MARKER_SPLIT_ADD_1',
        'splitFiller07',
        'MARKER_EOF_OLD',
        'MARKER_EOF_NEW',
      ]
      await startHeightStabilityProbe(page, 'diff')
      const before = await measureCodeLayout(page, 'diff', markers)

      await wasm.release()
      await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const after = await measureCodeLayout(page, 'diff', markers)
      const probe = await stopHeightStabilityProbe(page)

      expectZeroDrift('DiffView split', before, after, probe)
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps Pierre plain AST and worker highlighted AST dimensions and positions identical', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-ast-drift-')
    const workerGate = await holdNetworkPattern(page, '**/pierreDiffsWorker*.js*')
    try {
      const lines = [
        '// MARKER_AST_COMMENT italic comment line',
        'export interface AstSampleConfig {',
        '\treadonly enabled: boolean;',
        '\treadonly description: string;',
        '}',
        '',
        'export function formatAstSample(config: AstSampleConfig): string {',
        '\treturn config.enabled ? "long sentence that wraps across the file viewer pane to verify zero wrap drift MARKER_AST_WRAP" : config.description;',
        '}',
      ]
      writeFileSync(join(dir, 'ast-sample.ts'), `${lines.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Pierre AST Drift', { workingDir: dir })
      await treeRow(page, 'ast-sample.ts').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      const host = viewer.locator('diffs-container')
      await expect(host).toHaveCount(1)
      await expect(host.locator('[data-line]').first()).toBeVisible()
      await expect(host).not.toHaveAttribute('data-pierre-highlighted', 'true')
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const markers = [
        'MARKER_AST_COMMENT',
        'AstSampleConfig',
        'enabled',
        'formatAstSample',
        'MARKER_AST_WRAP',
      ]
      await startHeightStabilityProbe(page, 'read')
      const before = await measureCodeLayout(page, 'read', markers)

      await workerGate.release()
      await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const after = await measureCodeLayout(page, 'read', markers)
      const probe = await stopHeightStabilityProbe(page)

      expectZeroDrift('Pierre plain AST -> highlighted AST', before, after, probe)
    }
    finally {
      await workerGate.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps new-file split DiffView dimensions and code text positions identical from plain to highlighted', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-new-split-drift-')
    const wasm = await holdHighlightsWasm(page)
    try {
      initGitRepo(dir)
      commitFile(dir, 'seed.ts', 'export const seed = 1;\n', 'initial')
      writeFileSync(join(dir, 'created-sample.ts'), [
        '// MARKER_NEW_COMMENT newly created file opened in split diff mode',
        'export function createGreeting(name: string): string {',
        '\treturn "Hello " + name + ", welcome to a long wrapped greeting line MARKER_NEW_WRAP";',
        '}',
        '',
        'export const MARKER_NEW_END = createGreeting("world");',
      ].join('\n'))

      await showWorkspaceWithAgents(page, leapmuxServer, 'New Split Diff Drift', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'created-sample.ts')
      await page.getByTestId('diff-mode-split').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer.locator('[data-file-diff]')).toContainText('MARKER_NEW_END')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const markers = [
        'MARKER_NEW_COMMENT',
        'createGreeting',
        'MARKER_NEW_WRAP',
        'MARKER_NEW_END',
      ]
      await startHeightStabilityProbe(page, 'diff')
      const before = await measureCodeLayout(page, 'diff', markers)

      await wasm.release()
      await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await page.evaluate(() => document.fonts.ready)
      await settleFrames(page)

      const after = await measureCodeLayout(page, 'diff', markers)
      const probe = await stopHeightStabilityProbe(page)

      expectZeroDrift('DiffView new file in split mode', before, after, probe)
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
