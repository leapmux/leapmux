import type { Locator, Page, Route } from '@playwright/test'
import { rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { settleFrames } from './helpers/frames'
import { editToolCall, readToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { composerEditor, loginViaToken, messageBubbles, openFileInDiffMode, openWorkspace, readAttached, sendMessage, treeRow, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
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

interface HeightStabilityProbe {
  minHeight: number
  maxHeight: number
  samples: number[]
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

  const handler = async (route: Route): Promise<void> => {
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

function visibleCodeContainer(page: Page, rootKind: 'read' | 'diff'): Locator {
  const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
  return rootKind === 'diff'
    ? viewer.locator('[data-file-diff]')
    : viewer.locator('[data-code-view]')
}

async function waitForSettledLayout(page: Page): Promise<void> {
  await page.evaluate(() => document.fonts.ready)
  await settleFrames(page)
}

function readBackgroundPixel(locator: Locator): Promise<number[]> {
  return locator.evaluate((element) => {
    const canvas = document.createElement('canvas')
    canvas.width = 1
    canvas.height = 1
    const context = canvas.getContext('2d')!
    context.fillStyle = getComputedStyle(element).backgroundColor
    context.fillRect(0, 0, 1, 1)
    return Array.from(context.getImageData(0, 0, 1, 1).data)
  })
}

/**
 * Measure container dimensions, exact viewport text coordinates of `markerTexts`
 * (piercing open Shadow DOM and token span splits), hunk separator rects, and
 * gutter right edges inside the visible container identified by `rootKind`.
 */
async function measureCodeLayout(
  containerLocator: Locator,
  rootKind: 'read' | 'diff',
  markerTexts: readonly string[],
): Promise<LayoutSnapshot> {
  return containerLocator.evaluate((container, { kind, markers }) => {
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
        if (node.getAttribute('aria-hidden') === 'true')
          return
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

    // Group text nodes by line host once in O(N) so each marker lookup scans
    // line strings linearly even across syntax-highlighted <span> splits.
    const lineHostOf = (n: Text): Element | null =>
      n.parentElement?.closest('[data-line], [data-plain-line], [data-line-num], [data-plain-diff-change]') ?? n.parentElement

    interface LineTextGroup {
      combined: string
      run: { node: Text, start: number, end: number }[]
    }
    const lineGroups: LineTextGroup[] = []
    let currentHost: Element | null = null
    let currentGroup: LineTextGroup | null = null
    for (const n of textNodes) {
      const host = lineHostOf(n)
      if (currentGroup === null || host !== currentHost) {
        currentHost = host
        currentGroup = { combined: '', run: [] }
        lineGroups.push(currentGroup)
      }
      const start = currentGroup.combined.length
      currentGroup.combined += n.data
      currentGroup.run.push({ node: n, start, end: currentGroup.combined.length })
    }

    const findMarkerRect = (needle: string): RectSummary => {
      for (const group of lineGroups) {
        const idx = group.combined.indexOf(needle)
        if (idx === -1)
          continue
        const endIdx = idx + needle.length
        const startSeg = group.run.find(s => idx >= s.start && idx < s.end)!
        const endSeg = group.run.find(s => endIdx > s.start && endIdx <= s.end)!
        const range = document.createRange()
        range.setStart(startSeg.node, idx - startSeg.start)
        range.setEnd(endSeg.node, endIdx - endSeg.start)
        return toRect(range.getBoundingClientRect())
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
 * Start observing the target container (and for diffs, its parent
 * `VersionDiffView` wrapper) so any intermediate collapse (such as a 0px
 * `<diffs-container>` or `versionDiffMounting` `"Loading..."` flash) is caught.
 */
async function startHeightStabilityProbe(containerLocator: Locator, rootKind: 'read' | 'diff'): Promise<void> {
  await containerLocator.evaluate((container, kind) => {
    const w = window as unknown as Record<string, { minHeight: number, maxHeight: number, samples: number[], disconnect: () => void } | undefined>
    w.__layoutProbe?.disconnect()

    const wrapper = kind === 'diff'
      ? container.parentElement
      : null
    const sampleHeight = (): number => {
      const containerH = container.getBoundingClientRect().height
      const wrapperH = wrapper
        ? wrapper.getBoundingClientRect().height
        : containerH
      return Math.min(containerH, wrapperH)
    }
    const initial = sampleHeight()
    const state = {
      minHeight: initial,
      maxHeight: initial,
      samples: [initial],
      disconnect: () => {},
    }
    const record = (): void => {
      const h = sampleHeight()
      state.samples.push(h)
      if (h < state.minHeight)
        state.minHeight = h
      if (h > state.maxHeight)
        state.maxHeight = h
    }
    const observer = new ResizeObserver(record)
    observer.observe(container)
    if (wrapper)
      observer.observe(wrapper)
    state.disconnect = () => observer.disconnect()
    w.__layoutProbe = state
  }, rootKind)
}

async function stopHeightStabilityProbe(page: Page): Promise<HeightStabilityProbe | null> {
  return page.evaluate(() => {
    const w = window as unknown as Record<string, (HeightStabilityProbe & { disconnect: () => void }) | undefined>
    const probe = w.__layoutProbe
    if (!probe)
      return null
    probe.disconnect()
    delete w.__layoutProbe
    return { minHeight: probe.minHeight, maxHeight: probe.maxHeight, samples: probe.samples }
  })
}

function expectWithin(actual: number, expected: number, tolerance: number, message: string): void {
  expect(Math.abs(actual - expected), message).toBeLessThanOrEqual(tolerance)
}

function expectZeroDrift(
  label: string,
  before: LayoutSnapshot,
  after: LayoutSnapshot,
  probe: HeightStabilityProbe,
): void {
  // Layout boxes (container, ResizeObserver min/max, gutters, separators, line y/height)
  // must match identically. Inline text Range x/width allows Blink's 1/64px (0.015625px)
  // LayoutUnit rounding quantum when a single text node splits into inline token <span>s.
  const BOX_TOLERANCE = 0.01
  const INLINE_RUN_QUANTUM = 0.05

  expectWithin(after.container.width, before.container.width, BOX_TOLERANCE, `${label}: container width drifted (${before.container.width} -> ${after.container.width})`)
  expectWithin(after.container.height, before.container.height, BOX_TOLERANCE, `${label}: container height drifted (${before.container.height} -> ${after.container.height})`)
  expectWithin(probe.minHeight, before.container.height, BOX_TOLERANCE, `${label}: container height collapsed or shrank transiently (initial=${before.container.height}, min=${probe.minHeight}, samples=${JSON.stringify(probe.samples)})`)
  expectWithin(probe.maxHeight, before.container.height, BOX_TOLERANCE, `${label}: container height grew transiently (initial=${before.container.height}, max=${probe.maxHeight}, samples=${JSON.stringify(probe.samples)})`)

  for (const key of Object.keys(before.markers)) {
    const b = before.markers[key]!
    const a = after.markers[key]!
    expectWithin(a.x, b.x, INLINE_RUN_QUANTUM, `${label}: marker "${key}" x drifted (${b.x} -> ${a.x})`)
    expectWithin(a.y, b.y, BOX_TOLERANCE, `${label}: marker "${key}" y drifted (${b.y} -> ${a.y})`)
    expectWithin(a.width, b.width, INLINE_RUN_QUANTUM, `${label}: marker "${key}" width drifted (${b.width} -> ${a.width})`)
    expectWithin(a.height, b.height, BOX_TOLERANCE, `${label}: marker "${key}" height drifted (${b.height} -> ${a.height})`)
  }

  expect(
    after.separators.length,
    `${label}: separator count changed (${before.separators.length} -> ${after.separators.length})`,
  ).toBe(before.separators.length)
  for (let i = 0; i < before.separators.length; i++) {
    const b = before.separators[i]!
    const a = after.separators[i]!
    expectWithin(a.y, b.y, BOX_TOLERANCE, `${label}: separator[${i}] y drifted (${b.y} -> ${a.y})`)
    expectWithin(a.height, b.height, BOX_TOLERANCE, `${label}: separator[${i}] height drifted (${b.height} -> ${a.height})`)
  }

  expect(
    after.gutterRightEdges.length,
    `${label}: gutter column count changed (${JSON.stringify(before.gutterRightEdges)} -> ${JSON.stringify(after.gutterRightEdges)})`,
  ).toBe(before.gutterRightEdges.length)
  for (let i = 0; i < before.gutterRightEdges.length; i++) {
    const b = before.gutterRightEdges[i]!
    const a = after.gutterRightEdges[i]!
    expectWithin(a, b, BOX_TOLERANCE, `${label}: gutter[${i}] right edge drifted (${b} -> ${a})`)
  }
}

async function expectStableHighlightTransition(
  page: Page,
  rootKind: 'read' | 'diff',
  markers: readonly string[],
  releaseGate: () => Promise<void>,
  label: string,
): Promise<{ before: LayoutSnapshot, after: LayoutSnapshot }> {
  const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
  const container = visibleCodeContainer(page, rootKind)
  await waitForSettledLayout(page)

  await startHeightStabilityProbe(container, rootKind)
  let probe: HeightStabilityProbe | null = null
  try {
    const before = await measureCodeLayout(container, rootKind, markers)
    await releaseGate()
    await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
    await waitForSettledLayout(page)
    const after = await measureCodeLayout(container, rootKind, markers)
    probe = await stopHeightStabilityProbe(page)
    expectZeroDrift(label, before, after, probe!)
    return { before, after }
  }
  finally {
    if (probe === null)
      await stopHeightStabilityProbe(page).catch(() => {})
  }
}

test.describe('pierre syntax highlight layout stability', () => {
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

      await expectStableHighlightTransition(
        page,
        'read',
        [
          'MARKER_COMMENT',
          'computeSampleMetrics',
          'MARKER_TAB_1',
          'MARKER_TAB_2',
          'MARKER_WRAP_TAIL',
          'MARKER_AFTER_EMPTY',
          'LONG_LINE_HEAD',
          'MARKER_AFTER_LONG',
          'MARKER_FINAL',
        ],
        wasm.release,
        'ReadResultView',
      )

      const readStyle = await viewer.locator('[data-code-view]').evaluate((el) => {
        const containerStyle = getComputedStyle(el)
        const shadow = el.querySelector('diffs-container')?.shadowRoot
        const code = shadow?.querySelector<HTMLElement>('[data-code]')
        const expandLine = shadow?.querySelector<HTMLElement>('[data-expand-line]')
        const codeStyle = code
          ? getComputedStyle(code)
          : null
        return {
          containerPaddingBottom: containerStyle.paddingBottom,
          codePaddingTop: codeStyle?.paddingTop ?? null,
          codePaddingBottom: codeStyle?.paddingBottom ?? null,
          expandLineRadius: expandLine
            ? getComputedStyle(expandLine).borderRadius
            : null,
        }
      })
      expect(readStyle).toEqual({
        containerPaddingBottom: '0px',
        codePaddingTop: '8px',
        codePaddingBottom: '8px',
        expandLineRadius: '2px',
      })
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
      // 42 lines with edits at lines 5, 13, and 35 create:
      // - 1-line leading gap (line 1, auto-expanded by collapsedContextThreshold: 1)
      // - 1-line interior gap (line 9, auto-expanded)
      // - 15-line interior gap (lines 17..31, chunked multi-button separator with "Expand all")
      // - 4-line trailing gap (lines 39..42, single-button trailing separator)
      // - an overlong >1000-char line cut by Pierre LineCuts / cutPierrePlainLine
      const original = Array.from({ length: 42 }, (_, i) => {
        const n = i + 1
        if (n === 5)
          return '\tconst MARKER_OLD_5 = "original line five with enough words to test wrapping across a typical viewport width MARKER_WRAP_5";'
        if (n === 13)
          return '\tconst MARKER_OLD_13 = "original line thirteen";'
        if (n === 35)
          return '\t\tconst MARKER_OLD_35 = "original line thirty five";'
        return `const fillerLine${String(n).padStart(2, '0')} = ${n};`
      })
      const updated = [...original]
      updated[4] = '\tconst MARKER_NEW_5 = "updated line five with enough words to test wrapping across a typical viewport width MARKER_WRAP_5_NEW";'
      updated[12] = `\tconst MARKER_LONG_13 = "${'token_segment_'.repeat(85)}";`
      updated[34] = '\t\tconst MARKER_NEW_35 = "updated line thirty five";'

      commitFile(dir, 'diff-sample.ts', `${original.join('\n')}\n`, 'initial')
      writeFileSync(join(dir, 'diff-sample.ts'), `${updated.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Unified Diff Drift', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'diff-sample.ts')

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      const diff = viewer.locator('[data-file-diff]')
      await expect(diff).toContainText('MARKER_NEW_35')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)
      await page.emulateMedia({ colorScheme: 'light' })
      await expect(page.locator('html')).toHaveAttribute('data-code-variant', 'default-light')
      const plainSeparator = diff.locator('[data-plain-diff-separator]:visible > div').first()
      const plainBackground = await readBackgroundPixel(plainSeparator)
      const plainControlWidth = await plainSeparator.evaluate((label) => {
        const row = label.parentElement!
        const padding = Number.parseFloat(getComputedStyle(row).paddingLeft)
        return label.getBoundingClientRect().left - row.getBoundingClientRect().left - padding
      })

      await expectStableHighlightTransition(
        page,
        'diff',
        [
          'fillerLine01',
          'MARKER_OLD_5',
          'MARKER_NEW_5',
          'MARKER_WRAP_5_NEW',
          'fillerLine09',
          'MARKER_OLD_13',
          'MARKER_LONG_13',
          'MARKER_OLD_35',
          'MARKER_NEW_35',
        ],
        wasm.release,
        'DiffView unified',
      )

      const unifiedStyle = await diff.evaluate((el) => {
        const shadow = el.querySelector('diffs-container')?.shadowRoot
        const code = shadow?.querySelector<HTMLElement>('[data-code]')
        const expandLine = shadow?.querySelector<HTMLElement>('[data-expand-line]')
        const multiWrap = shadow?.querySelector<HTMLElement>('[data-gutter] [data-separator="line-info"] [data-separator-wrapper][data-separator-multi-button]')
        const singleWrap = shadow?.querySelector<HTMLElement>('[data-gutter] [data-separator="line-info"] [data-separator-wrapper]:not([data-separator-multi-button])')
        const corners = (node: HTMLElement | null | undefined) => {
          if (!node)
            return null
          const s = getComputedStyle(node)
          return [
            s.borderTopLeftRadius,
            s.borderTopRightRadius,
            s.borderBottomRightRadius,
            s.borderBottomLeftRadius,
          ]
        }
        const codeStyle = code
          ? getComputedStyle(code)
          : null
        const multiStyle = multiWrap
          ? getComputedStyle(multiWrap)
          : null
        return {
          codePaddingTop: codeStyle?.paddingTop ?? null,
          codePaddingBottom: codeStyle?.paddingBottom ?? null,
          separatorPaddingLeft: multiStyle?.paddingLeft ?? null,
          separatorPaddingRight: multiStyle?.paddingRight ?? null,
          expandLineRadius: expandLine
            ? getComputedStyle(expandLine).borderRadius
            : null,
          multiUpCorners: corners(multiWrap?.querySelector<HTMLElement>('[data-expand-up]')),
          multiDownCorners: corners(multiWrap?.querySelector<HTMLElement>('[data-expand-down]')),
          multiContentCorners: corners(multiWrap?.querySelector<HTMLElement>('[data-separator-content]')),
          multiExpandAllCorners: corners(multiWrap?.querySelector<HTMLElement>('[data-expand-all-button]')),
          singleBtnCorners: corners(singleWrap?.querySelector<HTMLElement>('[data-expand-up]')),
          singleContentCorners: corners(singleWrap?.querySelector<HTMLElement>('[data-separator-content]')),
        }
      })
      expect(unifiedStyle).toEqual({
        codePaddingTop: '8px',
        codePaddingBottom: '8px',
        separatorPaddingLeft: '8px',
        separatorPaddingRight: '8px',
        expandLineRadius: '2px',
        multiUpCorners: ['2px', '0px', '0px', '0px'],
        multiDownCorners: ['0px', '0px', '0px', '2px'],
        multiContentCorners: ['0px', '0px', '0px', '0px'],
        multiExpandAllCorners: ['0px', '2px', '2px', '0px'],
        singleBtnCorners: ['2px', '0px', '0px', '2px'],
        singleContentCorners: ['0px', '2px', '2px', '0px'],
      })

      const separator = diff.locator('[data-gutter] [data-separator="line-info"] [data-separator-content]:visible').first()
      const lightBackground = await readBackgroundPixel(separator)
      const expandControl = diff.locator('[data-gutter] [data-separator="line-info"] [data-expand-up]:visible').first()
      const highlightedControlWidth = await expandControl.evaluate(control => control.getBoundingClientRect().width)
      await page.emulateMedia({ colorScheme: 'dark' })
      await expect(page.locator('html')).toHaveAttribute('data-code-variant', 'default-dark')
      const darkBackground = await readBackgroundPixel(separator)

      expect(plainControlWidth).toBe(highlightedControlWidth)
      expect(plainBackground).toEqual([242, 241, 239, 255])
      expect(lightBackground).toEqual([242, 241, 239, 255])
      expect(darkBackground).toEqual([38, 37, 35, 255])
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps split DiffView dimensions, noEOFCR tint, and text positions identical from plain to highlighted', async ({ page, leapmuxServer }) => {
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
      // Omit trailing newline on original so Pierre emits a deletion `noEOFCR` marker row.
      commitFile(dir, 'split-sample.ts', original.join('\n'), 'initial')
      writeFileSync(join(dir, 'split-sample.ts'), `${updated.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'Split Diff Drift', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'split-sample.ts')
      await page.getByTestId('diff-mode-split').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer.locator('[data-file-diff]')).toContainText('MARKER_EOF_NEW')
      await expect(viewer.locator('diffs-container')).toHaveCount(0)

      // Verify plain `[data-no-newline]` carries deletion background tint (matching adjacent deletion line)
      // and single-line `white-space: pre` before upgrade.
      const plainNoNewline = await viewer.locator('[data-file-diff]').evaluate((el) => {
        const noNl = el.querySelector<HTMLElement>('[data-no-newline]')!
        const del = el.querySelector<HTMLElement>('[data-plain-diff-change="deletion"]')!
        const noNlStyle = getComputedStyle(noNl)
        const delStyle = getComputedStyle(del)
        return {
          bgMatchesDeletion: noNlStyle.backgroundColor === delStyle.backgroundColor,
          whiteSpace: noNlStyle.whiteSpace,
        }
      })
      expect(plainNoNewline).toEqual({
        bgMatchesDeletion: true,
        whiteSpace: 'pre',
      })

      await expectStableHighlightTransition(
        page,
        'diff',
        [
          'MARKER_SPLIT_DEL_1',
          'MARKER_SPLIT_DEL_2',
          'MARKER_SPLIT_ADD_1',
          'splitFiller07',
          'MARKER_EOF_OLD',
          'MARKER_EOF_NEW',
        ],
        wasm.release,
        'DiffView split',
      )

      const splitStyle = await viewer.locator('[data-file-diff]').evaluate((el) => {
        const shadow = el.querySelector('diffs-container')?.shadowRoot
        const leftWrap = shadow?.querySelector<HTMLElement>('[data-deletions] [data-gutter] [data-separator="line-info"] [data-separator-wrapper]')
        const leftContent = leftWrap?.querySelector<HTMLElement>('[data-separator-content]')
        const rightEndcap = shadow?.querySelector<HTMLElement>('[data-overflow="wrap"] [data-additions] [data-content] [data-separator="line-info"] [data-separator-wrapper]')
        const leftContentStyle = leftContent
          ? getComputedStyle(leftContent)
          : null
        const rightEndcapStyle = rightEndcap
          ? getComputedStyle(rightEndcap)
          : null
        return {
          leftPaddingLeft: leftWrap
            ? getComputedStyle(leftWrap).paddingLeft
            : null,
          leftContentRightCorners: leftContentStyle
            ? [leftContentStyle.borderTopRightRadius, leftContentStyle.borderBottomRightRadius]
            : null,
          rightMarginRight: rightEndcapStyle?.marginRight ?? null,
          rightEndcapCorners: rightEndcapStyle
            ? [rightEndcapStyle.borderTopRightRadius, rightEndcapStyle.borderBottomRightRadius]
            : null,
        }
      })
      expect(splitStyle).toEqual({
        leftPaddingLeft: '8px',
        leftContentRightCorners: ['0px', '0px'],
        rightMarginRight: '8px',
        rightEndcapCorners: ['2px', '2px'],
      })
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

      await expectStableHighlightTransition(
        page,
        'read',
        [
          'MARKER_AST_COMMENT',
          'AstSampleConfig',
          'enabled',
          'formatAstSample',
          'MARKER_AST_WRAP',
        ],
        workerGate.release,
        'Pierre plain AST -> highlighted AST',
      )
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

      await expectStableHighlightTransition(
        page,
        'diff',
        [
          'MARKER_NEW_COMMENT',
          'createGreeting',
          'MARKER_NEW_WRAP',
          'MARKER_NEW_END',
        ],
        wasm.release,
        'DiffView new file in split mode',
      )
    }
    finally {
      await wasm.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('keeps ANSI .log ReadResultView free of raw escapes and layout drift across worker highlight upgrade', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-pierre-ansi-drift-')
    const workerGate = await holdNetworkPattern(page, '**/pierreDiffsWorker*.js*')
    try {
      const esc = '\x1B'
      // Raw length > 1000 with visible length < 1000 exercises raw-length LineCuts parity.
      const denseAnsi = `${esc}[32m${'seg_'.repeat(3)}${esc}[0m`.repeat(55)
      const lines = [
        `${esc}[31mMARKER_ANSI_ERR${esc}[0m failed to bind socket`,
        `${esc}[33mMARKER_ANSI_WARN${esc}[0m retrying connection with long wrapped message across viewport width MARKER_ANSI_WRAP`,
        `${denseAnsi}MARKER_ANSI_DENSE_END`,
        `${esc}[36mMARKER_ANSI_DONE${esc}[0m shutdown complete`,
      ]
      writeFileSync(join(dir, 'service.log'), `${lines.join('\n')}\n`)

      await showWorkspaceWithAgents(page, leapmuxServer, 'ANSI Log Drift', { workingDir: dir })
      await treeRow(page, 'service.log').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer).toContainText('MARKER_ANSI_DONE')
      await expect(viewer.locator('diffs-container[aria-hidden="true"]')).toHaveCount(1)

      // While worker highlight is blocked, PlainReadBody must remain visible with no raw ESC
      // bytes and the pre-paint <diffs-container> host must stay aria-hidden="true".
      const preState = await viewer.evaluate((el) => {
        const host = el.querySelector('diffs-container')
        const plain = el.querySelector('[data-plain-read-grid]')
        const visibleText = plain?.textContent ?? ''
        return {
          hasPlainGrid: plain !== null,
          hostAriaHidden: host?.getAttribute('aria-hidden') ?? null,
          containsRawEsc: visibleText.includes('\x1B'),
        }
      })
      expect(preState).toEqual({
        hasPlainGrid: true,
        hostAriaHidden: 'true',
        containsRawEsc: false,
      })

      await expectStableHighlightTransition(
        page,
        'read',
        [
          'MARKER_ANSI_ERR',
          'MARKER_ANSI_WARN',
          'MARKER_ANSI_WRAP',
          'MARKER_ANSI_DENSE_END',
          'MARKER_ANSI_DONE',
        ],
        workerGate.release,
        'ANSI ReadResultView',
      )
    }
    finally {
      await workerGate.release()
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('applies 4px outer corners, 2px inner expand controls, and symmetric 8px padding on chat diff and read views', async ({ page, leapmuxServer, modelScript }) => {
    const dir = createTestDirectory('leapmux-pierre-chat-geometry-')
    try {
      const samplePath = join(dir, 'geometry.ts')
      const lines = Array.from({ length: 14 }, (_, i) => `export const line${i + 1} = ${i + 1}`)
      lines[1] = 'export const oldGeometryValue = 1'
      writeFileSync(samplePath, `${lines.join('\n')}\n`)

      const workspaceId = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Chat Geometry')
      await openAgentViaAPI(leapmuxServer, workspaceId, dir, {
        optionValues: { permissionMode: 'bypassPermissions' },
      })
      await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)

      await expect(composerEditor(page)).toBeVisible()

      await modelScript.queue({
        toolCalls: [
          readToolCall(AgentProvider.CLAUDE_CODE, 'chat-geom-read', samplePath),
          editToolCall(AgentProvider.CLAUDE_CODE, 'chat-geom-edit', {
            path: samplePath,
            before: 'export const oldGeometryValue = 1',
            after: 'export const newGeometryValue = 2',
          }),
        ],
      })
      const done = await modelScript.queue({ text: 'Read and edited geometry.ts.' })
      await sendMessage(page, modelScript.prompt('Read and edit geometry.ts.'))
      await modelScript.waitForSteps(done + 1)
      await waitForAgentIdle(page)

      const readPanel = messageBubbles(page).locator('[data-code-view]:visible').first()
      const diffPanel = messageBubbles(page).locator('[data-file-diff]:visible').first()
      await expect(readPanel.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)
      await expect(diffPanel.locator('diffs-container[data-pierre-highlighted="true"]')).toHaveCount(1)

      const chatReadGeometry = await readAttached(readPanel, 'chat ReadResultView geometry', (nodes) => {
        const el = nodes.find(node => node.isConnected)
        if (!el)
          return null
        const outer = getComputedStyle(el)
        const code = el.querySelector('diffs-container')?.shadowRoot?.querySelector<HTMLElement>('[data-code]')
        const codeStyle = code
          ? getComputedStyle(code)
          : null
        return {
          outerRadius: outer.borderRadius,
          codePaddingTop: codeStyle?.paddingTop ?? null,
          codePaddingBottom: codeStyle?.paddingBottom ?? null,
        }
      })
      expect(chatReadGeometry).toEqual({
        outerRadius: '4px',
        codePaddingTop: '8px',
        codePaddingBottom: '8px',
      })

      const chatDiffGeometry = await readAttached(diffPanel, 'chat DiffView geometry', (nodes) => {
        const el = nodes.find(node => node.isConnected)
        if (!el)
          return null
        const outer = getComputedStyle(el)
        const shadow = el.querySelector('diffs-container')?.shadowRoot
        const code = shadow?.querySelector<HTMLElement>('[data-code]')
        const sepWrap = shadow?.querySelector<HTMLElement>('[data-gutter] [data-separator="line-info"] [data-separator-wrapper]')
        const sepBtn = sepWrap?.querySelector<HTMLElement>('[data-expand-button]')
        const sepContent = sepWrap?.querySelector<HTMLElement>('[data-separator-content]')
        const codeStyle = code
          ? getComputedStyle(code)
          : null
        const wrapStyle = sepWrap
          ? getComputedStyle(sepWrap)
          : null
        const btnStyle = sepBtn
          ? getComputedStyle(sepBtn)
          : null
        const contentStyle = sepContent
          ? getComputedStyle(sepContent)
          : null
        return {
          outerRadius: outer.borderRadius,
          codePaddingTop: codeStyle?.paddingTop ?? null,
          codePaddingBottom: codeStyle?.paddingBottom ?? null,
          sepPaddingLeft: wrapStyle?.paddingLeft ?? null,
          sepPaddingRight: wrapStyle?.paddingRight ?? null,
          sepBtnLeftCorners: btnStyle
            ? [btnStyle.borderTopLeftRadius, btnStyle.borderBottomLeftRadius]
            : null,
          sepContentRightCorners: contentStyle
            ? [contentStyle.borderTopRightRadius, contentStyle.borderBottomRightRadius]
            : null,
        }
      })
      expect(chatDiffGeometry).toEqual({
        outerRadius: '4px',
        codePaddingTop: '8px',
        codePaddingBottom: '8px',
        sepPaddingLeft: '8px',
        sepPaddingRight: '8px',
        sepBtnLeftCorners: ['2px', '2px'],
        sepContentRightCorners: ['2px', '2px'],
      })
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
