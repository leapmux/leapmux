import type { StructuredPatchHunk } from '.'
import type { MarkdownRenderContext } from '../renderContext'
import type { ComputedDiff } from './diffCompute'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
} from '~/lib/highlightsEngine'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from '~/lib/pierreConstants'
import * as realPierreSurface from '~/lib/pierreSurface'
import {
  _setPierreSurfaceImporterForTests,
  _setPierreSurfaceModuleForTests,
  ensurePierreSurfaceLoaded,
} from '~/lib/pierreSurfaceLoader'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { extractSelectionExcerpt, formatSelectionExcerpt } from '~/lib/quoteUtils'
import { serializePierreNodeText } from '~/lib/shadowDomSelection'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { DiffView, queryDiffChangeElements } from '.'
import { createRenderReadinessScope } from '../renderReadiness'
import { DIFF_DRAWN_LINE_LIMIT } from './diffBuilder'
import { computedPatchDiff, replacedWholeHunks } from './diffCompute'
import {
  diffPlainAdded,
  diffPlainGutterBufferHidden,
  diffPlainGutterHidden,
  diffPlainRemoved,
} from './diffStyles.css'
import '~/test-support/preloadPierreSurface'

afterEach(() => {
  vi.unstubAllGlobals()
  resetPierreWorkerPoolForTests()
  _resetSyntaxThemeForTests()
  _resetHighlightsWasmForTest()
})

function patchDiff(hunks: StructuredPatchHunk[], drawnLineLimit?: number) {
  return computedPatchDiff(drawnLineLimit === undefined
    ? { kind: 'hunks', hunks }
    : { kind: 'hunks', hunks, drawnLineLimit })
}

describe('DiffView', () => {
  describe('whitespace preservation and indicators', () => {
    it.each([
      { name: 'indent decrease', oldLine: '        return value;', newLine: '    return newValue;' },
      { name: 'indent increase', oldLine: '    const x = 1;', newLine: '        const y = 2;' },
      { name: 'old indented, new not', oldLine: '    return value', newLine: 'return newValue' },
    ])('preserves indentation in unified view for $name', async ({ oldLine, newLine }) => {
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: [`-${oldLine}`, `+${newLine}`],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view="unified" />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff][data-diff-type="single"]')).not.toBeNull()
      })
      const pre = queryComposed(container, 'pre[data-diff]')!
      expect(pre.getAttribute('data-indicators')).toBe('bars')

      const deletions = queryAllComposed(container, '[data-line][data-line-type="change-deletion"]')
      const additions = queryAllComposed(container, '[data-line][data-line-type="change-addition"]')
      expect(deletions).toHaveLength(1)
      expect(additions).toHaveLength(1)
      expect(deletions[0]!.textContent).toBe(oldLine)
      expect(additions[0]!.textContent).toBe(newLine)
    })

    it('preserves indentation and renders word-alt highlights in split view', async () => {
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-        return value;', '+    return newValue;'],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view="split" />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff][data-diff-type="split"]')).not.toBeNull()
      })
      expect(queryAllComposed(container, '[data-diff-span]').length).toBeGreaterThan(0)
      expect(queryComposed(container, '[data-line][data-line-type="change-deletion"]')?.textContent).toBe('        return value;')
      expect(queryComposed(container, '[data-line][data-line-type="change-addition"]')?.textContent).toBe('    return newValue;')
    })
  })

  describe('in-place layout switching and line numbers', () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 1,
        lines: ['-const before = 1', '+const after = 2'],
      },
    ]

    it.each(['unified', 'split'] as const)('hides line numbers when showLineNumbers is false in %s view', async (view) => {
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view={view} showLineNumbers={false} />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(queryComposed(container, 'pre[data-diff]')!.hasAttribute('data-disable-line-numbers')).toBe(true)
    })

    it.each(['unified', 'split'] as const)('shows line numbers by default in %s view', async (view) => {
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view={view} />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(queryComposed(container, 'pre[data-diff]')!.hasAttribute('data-disable-line-numbers')).toBe(false)
      expect(queryAllComposed(container, '[data-column-number]').length).toBeGreaterThan(0)
    })

    it('switches between unified and split in place while keeping line numbers hidden', async () => {
      const [view, setView] = createSignal<'unified' | 'split'>('unified')
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view={view()} showLineNumbers={false} />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')?.getAttribute('data-diff-type')).toBe('single')
      })
      const initialHost = container.querySelector('diffs-container')

      setView('split')
      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')?.getAttribute('data-diff-type')).toBe('split')
      })

      expect(container.querySelectorAll('[data-file-diff]')).toHaveLength(1)
      expect(container.querySelector('diffs-container')).toBe(initialHost)
      expect(queryComposed(container, 'pre[data-diff]')!.hasAttribute('data-disable-line-numbers')).toBe(true)
    })
  })

  describe('hunk context gaps', () => {
    it.each(['unified', 'split'] as const)('expands hidden context lines when originalFile is present in %s view', async (view) => {
      const originalFile = Array.from({ length: 12 }, (_, i) => `line ${i + 1}`).join('\n')
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 10,
          oldLines: 1,
          newStart: 10,
          newLines: 1,
          lines: ['-line 10', '+LINE 10'],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(hunks)} view={view} />
      ))

      await waitFor(() => {
        expect(queryAllComposed(container, '[data-expand-button]').length).toBeGreaterThan(0)
      })
      expect(composedTextContent(container)).not.toContain('line 1\n')

      fireEvent.click(queryAllComposed(container, '[data-expand-button]')[0]!)
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('line 1')
        expect(composedTextContent(container)).toContain('line 9')
      })
    })

    it.each(['unified', 'split'] as const)('renders non-expandable separator without originalFile in %s view', async (view) => {
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 4,
          oldLines: 2,
          newStart: 4,
          newLines: 2,
          lines: [' line 4', '-line 5', '+line 5 mod'],
        },
        {
          oldStart: 9,
          oldLines: 1,
          newStart: 9,
          newLines: 1,
          lines: ['-line 9', '+line 9 mod'],
        },
      ]
      const { container } = render(() => (
        <DiffView diff={patchDiff(hunks)} view={view} />
      ))

      await waitFor(() => {
        expect(queryAllComposed(container, '[data-separator]').length).toBeGreaterThan(0)
      })
      expect(composedTextContent(container)).toContain('3 unmodified lines')
      expect(queryAllComposed(container, '[data-expand-button]')).toHaveLength(0)
    })

    describe('with lines that must show', () => {
      /** The change adds a line, so each unchanged line after it has another number in each version. */
      const originalFile = Array.from({ length: 300 }, (_, i) => `line ${i + 1}`).join('\n')
      const hunks: StructuredPatchHunk[] = [
        { oldStart: 100, oldLines: 1, newStart: 100, newLines: 2, lines: ['-line 100', '+LINE 100', '+added'] },
        { oldStart: 200, oldLines: 1, newStart: 201, newLines: 1, lines: ['-line 200', '+LINE 200'] },
      ]
      const pierreNumbers = (container: HTMLElement) =>
        queryAllComposed(container, '[data-column-number]').map(cell => cell.getAttribute('data-column-number'))
      const plainNumbers = (container: HTMLElement) =>
        [...container.querySelectorAll('[data-plain-line]')].map(cell => cell.getAttribute('data-line-num'))

      it.each([
        ['near the start of the first gap', [{ side: 'additions', lineNumber: 20 }]],
        ['near the end of the first gap', [{ side: 'deletions', lineNumber: 90 }]],
        ['at both ends of a gap', [{ side: 'additions', lineNumber: 20 }, { side: 'additions', lineNumber: 90 }]],
        ['in a gap between two changes', [{ side: 'deletions', lineNumber: 130 }]],
        ['in the gap at the end of the file', [{ side: 'additions', lineNumber: 290 }]],
        ['in each gap', [{ side: 'deletions', lineNumber: 1 }, { side: 'additions', lineNumber: 150 }, { side: 'deletions', lineNumber: 300 }]],
      ] as const)('opens a gap as Pierre does also in the plain rows, for a line %s', async (_name, revealLines) => {
        for (const view of ['unified', 'split'] as const) {
          const body = () => <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(hunks)} view={view} revealLines={revealLines} />
          const pierre = render(body)
          await settleWorkerReplies()
          const shown = pierreNumbers(pierre.container)
          pierre.unmount()
          vi.stubGlobal('Worker', undefined)
          const plain = render(body)
          expect(plain.container.querySelector('diffs-container')).toBeNull()
          // Pierre draws the two columns of a split view one after the other.
          expect(plainNumbers(plain.container).sort()).toEqual(shown.sort())
          for (const { lineNumber } of revealLines)
            expect(shown).toContain(String(lineNumber))
          expect(plain.container.querySelector('[data-plain-diff-separator]')).not.toBeNull()
          plain.unmount()
          vi.unstubAllGlobals()
        }
      })

      it('opens a gap when a line must show later, and leaves the rows alone when the line shows already', async () => {
        const [lines, setLines] = createSignal<readonly { side: 'additions' | 'deletions', lineNumber: number }[]>([])
        const { container } = render(() => (
          <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(hunks)} view="unified" revealLines={lines()} />
        ))
        await settleWorkerReplies()
        expect(pierreNumbers(container)).not.toContain('20')
        setLines([{ side: 'additions', lineNumber: 20 }])
        expect(pierreNumbers(container)).toContain('20')
        const opened = pierreNumbers(container)
        setLines([{ side: 'additions', lineNumber: 20 }, { side: 'deletions', lineNumber: 15 }, { side: 'additions', lineNumber: 101 }])
        expect(pierreNumbers(container)).toEqual(opened)
        // The gap stays open, because nothing closes a gap of Pierre.
        setLines([])
        expect(pierreNumbers(container)).toEqual(opened)
      })

      it('opens a gap after the selection ends, and ignores a line that the diff does not have', async () => {
        const [selecting, setSelecting] = createSignal(false)
        const [lines, setLines] = createSignal<readonly { side: 'additions' | 'deletions', lineNumber: number }[]>([])
        const context: MarkdownRenderContext = { textSelectionActive: selecting }
        const { container } = render(() => (
          <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(hunks)} view="unified" revealLines={lines()} context={context} />
        ))
        await settleWorkerReplies()
        const before = pierreNumbers(container)
        setSelecting(true)
        setLines([{ side: 'additions', lineNumber: 20 }])
        expect(pierreNumbers(container)).toEqual(before)
        setSelecting(false)
        const opened = pierreNumbers(container)
        expect(opened).toContain('20')
        setLines([{ side: 'additions', lineNumber: 9999 }])
        expect(pierreNumbers(container)).toEqual(opened)
      })

      it('keeps the gaps of a diff without its original file', async () => {
        const { container } = render(() => (
          <DiffView diff={patchDiff(hunks)} view="unified" revealLines={[{ side: 'additions', lineNumber: 20 }]} />
        ))
        await settleWorkerReplies()
        expect(pierreNumbers(container)).not.toContain('20')
        expect(queryAllComposed(container, '[data-separator]').length).toBeGreaterThan(0)
      })
    })
  })

  describe('ANSI (.log) highlighting', () => {
    const ESC = String.fromCharCode(27)

    it('highlights `.log` diffs without markRow errors or word-diff spans', async () => {
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 2,
          lines: [
            `-${ESC}[31mold red${ESC}[0m`,
            `-${ESC}[32m${ESC}[0m`,
            `+${ESC}[32mnew green${ESC}[0m`,
            `+${ESC}[33m${ESC}[0m`,
          ],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="out.log" diff={patchDiff(hunks)} view="unified" />
      ))

      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
      })

      const text = composedTextContent(container)
      expect(text).toContain('old red')
      expect(text).toContain('new green')
      expect(text).not.toContain(ESC)
      // ANSI diffs emit unpaired ChangeContent blocks so Pierre never runs inline word-diff slicing on ANSI escapes.
      expect(queryAllComposed(container, '[data-diff-span]')).toHaveLength(0)
      expect(queryAllComposed(container, '[data-line] span[style*="--diffs-token-"]').length).toBeGreaterThan(0)
    })
  })

  describe('line limit and truncation notice', () => {
    function addedRows(count: number, oldStart = 1): StructuredPatchHunk[] {
      return [
        {
          oldStart,
          oldLines: 0,
          newStart: oldStart,
          newLines: count,
          lines: Array.from({ length: count }, (_, i) => `+row ${i}`),
        },
      ]
    }

    it('draws every line at the limit with no notice', async () => {
      const { container, queryByTestId } = render(() => (
        <DiffView diff={patchDiff(addedRows(DIFF_DRAWN_LINE_LIMIT))} view="unified" />
      ))

      await waitFor(() => {
        expect(composedTextContent(container)).toContain(`row ${DIFF_DRAWN_LINE_LIMIT - 1}`)
      })
      expect(queryByTestId('diff-truncation-notice')).not.toBeInTheDocument()
    })

    it('draws the first lines of a longer diff and states how many more are not shown', async () => {
      const { container, getByTestId } = render(() => (
        <DiffView diff={patchDiff(addedRows(DIFF_DRAWN_LINE_LIMIT + 5))} view="unified" />
      ))

      await waitFor(() => {
        expect(composedTextContent(container)).toContain(`row ${DIFF_DRAWN_LINE_LIMIT - 1}`)
      })
      expect(composedTextContent(container)).not.toContain(`row ${DIFF_DRAWN_LINE_LIMIT}`)
      expect(getByTestId('diff-truncation-notice')).toHaveTextContent('5 more lines of this diff are not shown.')
    })

    it('states one left-out line in the singular in split view', () => {
      const { getByTestId } = render(() => (
        <DiffView diff={patchDiff(addedRows(DIFF_DRAWN_LINE_LIMIT + 1))} view="split" />
      ))

      expect(getByTestId('diff-truncation-notice')).toHaveTextContent('1 more line of this diff is not shown.')
    })

    it('draws at most a custom drawnLineLimit and draws all lines at Infinity', async () => {
      const limited = render(() => (
        <DiffView diff={patchDiff(addedRows(15), 10)} view="unified" />
      ))
      await waitFor(() => {
        expect(composedTextContent(limited.container)).toContain('row 9')
      })
      expect(composedTextContent(limited.container)).not.toContain('row 10')
      expect(limited.getByTestId('diff-truncation-notice')).toHaveTextContent('5 more lines of this diff are not shown.')
      limited.unmount()

      const unlimited = render(() => (
        <DiffView diff={patchDiff(addedRows(DIFF_DRAWN_LINE_LIMIT + 5), Number.POSITIVE_INFINITY)} view="split" />
      ))
      await waitFor(() => {
        expect(composedTextContent(unlimited.container)).toContain(`row ${DIFF_DRAWN_LINE_LIMIT + 4}`)
      })
      expect(unlimited.queryByTestId('diff-truncation-notice')).not.toBeInTheDocument()
    })
  })

  describe('whole replacement', () => {
    const hunks = replacedWholeHunks('const a = 1\nconst b = 2\n', 'const c = 3\nconst d = 4\n')

    it('shows the too-many-edits notice and emits zero word-diff spans', async () => {
      const { container, getByTestId } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={{
            hunks,
            wholeReplacement: 'too-many-edits',
            drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
          }}
          view="unified"
        />
      ))

      expect(getByTestId('diff-replacement-notice')).toHaveTextContent(
        'Too many lines changed to compare them one by one. This diff removes every old line and adds every new line.',
      )
      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(queryAllComposed(container, '[data-diff-span]')).toHaveLength(0)
    })

    it('shows the not-computed notice in split view', () => {
      const { getByTestId } = render(() => (
        <DiffView
          diff={{
            hunks,
            wholeReplacement: 'not-computed',
            drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
          }}
          view="split"
        />
      ))

      expect(getByTestId('diff-replacement-notice')).toHaveTextContent(
        'The line-by-line comparison did not finish. This diff removes every old line and adds every new line.',
      )
    })

    it('shows no replacement notice for a normal diff', () => {
      const { queryByTestId } = render(() => (
        <DiffView diff={patchDiff(hunks)} view="unified" />
      ))

      expect(queryByTestId('diff-replacement-notice')).not.toBeInTheDocument()
    })
  })

  describe('premeasureMode, WASM fallback, polarity, deferral, readiness, and change queries', () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 2,
        newStart: 1,
        newLines: 2,
        lines: [' const unchanged = 0', '-const before = 1', '+const after = 2'],
      },
    ]

    it('renders plain light-DOM rows with line numbers and zero worker dispatches in premeasureMode', async () => {
      const recorded = recordWorkerRequests('lib/pierreDiffsWorker.ts')
      const context: MarkdownRenderContext = { premeasureMode: true }
      const offsetHunks: StructuredPatchHunk[] = [
        {
          oldStart: 7,
          oldLines: 2,
          newStart: 7,
          newLines: 2,
          lines: ['-const before = 1', '+const after = 2', ' const unchanged = 0'],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(offsetHunks)} view="unified" context={context} />
      ))

      await settleWorkerReplies()
      expect(container.querySelector('diffs-container')).toBeNull()
      expect(container.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('const before = 1')
      expect(container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('const after = 2')
      expect(Array.from(container.querySelectorAll('[data-gutter]')).map(el => el.textContent)).toEqual(['7', '7', '8'])
      expect(recorded).toHaveLength(0)

      const { container: hiddenNumbers } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(offsetHunks)} view="unified" showLineNumbers={false} context={context} />
      ))
      expect(hiddenNumbers.querySelectorAll('[data-gutter]')).toHaveLength(0)
      // Keeps the bar-indicator gutter slot even when line numbers are hidden so text x matches Pierre.
      expect(hiddenNumbers.querySelectorAll('[data-plain-diff-type="unified"] [aria-hidden="true"]')).toHaveLength(3)
    })

    it('falls back to plain light-DOM rows when WASM is unavailable and upgrades once ready', async () => {
      _setHighlightsWasmAvailableForTest(false)
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view="unified" />
      ))

      expect(container.querySelector('diffs-container')).toBeNull()
      expect(container.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('const before = 1')
      expect(queryDiffChangeElements(container)).toHaveLength(2)

      _setHighlightsWasmAvailableForTest(null)
      await ensureHighlightsWasm()

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(queryDiffChangeElements(container)).toHaveLength(2)
      expect(queryDiffChangeElements(container).every(el => el.hasAttribute('data-line'))).toBe(true)
    })

    it('returns split-mode change elements in visual row order rather than column order', async () => {
      const originalFile = Array.from({ length: 20 }, (_, i) => `line ${i + 1}\n`).join('')
      const multiHunk: StructuredPatchHunk[] = [
        {
          oldStart: 2,
          oldLines: 2,
          newStart: 2,
          newLines: 3,
          lines: [' line 2', '+added early', ' line 3'],
        },
        {
          oldStart: 10,
          oldLines: 1,
          newStart: 11,
          newLines: 1,
          lines: ['-line 10', '+line 10 edited'],
        },
        {
          oldStart: 18,
          oldLines: 3,
          newStart: 19,
          newLines: 2,
          lines: [' line 18', '-line 19', ' line 20'],
        },
      ]
      const { container, unmount } = render(() => (
        <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(multiHunk)} view="split" />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff][data-diff-type="split"]')).not.toBeNull()
      })

      expect(
        queryDiffChangeElements(container).map(el => ({
          type: el.getAttribute('data-line-type'),
          text: el.textContent,
        })),
      ).toEqual([
        { type: 'change-addition', text: 'added early' },
        { type: 'change-deletion', text: 'line 10' },
        { type: 'change-addition', text: 'line 10 edited' },
        { type: 'change-deletion', text: 'line 19' },
      ])
      unmount()

      // When a paired hunk deletes more lines than it adds, the trailing
      // deletion sits on a later visual row than the paired addition.
      const asymmetricHunk: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 1,
          lines: ['-old first', '-old second', '+new first'],
        },
      ]
      const asymmetric = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(asymmetricHunk)} view="split" />
      ))

      await waitFor(() => {
        expect(queryComposed(asymmetric.container, 'pre[data-diff][data-diff-type="split"]')).not.toBeNull()
      })

      expect(
        queryDiffChangeElements(asymmetric.container).map(el => ({
          type: el.getAttribute('data-line-type'),
          text: el.textContent,
        })),
      ).toEqual([
        { type: 'change-deletion', text: 'old first' },
        { type: 'change-addition', text: 'new first' },
        { type: 'change-deletion', text: 'old second' },
      ])
      asymmetric.unmount()

      // Falls back to DOM order when split change lines omit `data-line-index`.
      const syntheticWrapper = document.createElement('div')
      const syntheticHost = document.createElement('diffs-container')
      const shadow = syntheticHost.shadowRoot ?? syntheticHost.attachShadow({ mode: 'open' })
      shadow.innerHTML = [
        '<pre data-diff data-diff-type="split">',
        '<code data-deletions><div data-line="1" data-line-type="change-deletion">del</div></code>',
        '<code data-additions><div data-line="1" data-line-type="change-addition">add</div></code>',
        '</pre>',
      ].join('')
      syntheticWrapper.appendChild(syntheticHost)
      expect(queryDiffChangeElements(syntheticWrapper).map(el => el.textContent)).toEqual(['del', 'add'])
    })

    it('updates themeType reactively when syntaxCodePolarity changes', async () => {
      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={patchDiff(hunks)} view="unified" />
      ))

      await waitFor(() => {
        expect(queryComposed(container, 'style[data-theme-css]')).not.toBeNull()
      })

      await setSyntaxTheme({
        pair: { light: 'github-light', dark: 'github-dark' },
        variant: { id: 'default-dark', polarity: 'dark' },
      })
      await waitFor(() => {
        expect(queryComposed(container, 'style[data-theme-css]')?.textContent).toContain('color-scheme: dark')
      })

      await setSyntaxTheme({
        pair: { light: 'github-light', dark: 'github-dark' },
        variant: { id: 'default-light', polarity: 'light' },
      })
      await waitFor(() => {
        expect(queryComposed(container, 'style[data-theme-css]')?.textContent).toContain('color-scheme: light')
      })
    })

    it('defers in-place diff updates while paused or selecting and flushes on resume', async () => {
      const [paused, setPaused] = createSignal(false)
      const [selecting, setSelecting] = createSignal(false)
      const [diff, setDiff] = createSignal(patchDiff(hunks))
      const context: MarkdownRenderContext = {
        syntaxHighlightingPaused: paused,
        textSelectionActive: selecting,
      }

      const { container } = render(() => (
        <DiffView filePath="example.ts" diff={diff()} view="unified" context={context} />
      ))

      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const after = 2')
      })

      // Pause alone defers in-place updates until resumed.
      setPaused(true)
      setDiff(patchDiff([
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-const before = 1', '+const flushedAfterPause = 99'],
        },
      ]))
      await settleWorkerReplies()
      expect(composedTextContent(container)).not.toContain('const flushedAfterPause = 99')

      setPaused(false)
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const flushedAfterPause = 99')
      })

      // Active text selection alone defers in-place updates until cleared.
      setSelecting(true)
      setDiff(patchDiff([
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-const before = 1', '+const flushedAfterSelection = 100'],
        },
      ]))
      await settleWorkerReplies()
      expect(composedTextContent(container)).toContain('const flushedAfterPause = 99')
      expect(composedTextContent(container)).not.toContain('const flushedAfterSelection = 100')

      setSelecting(false)
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const flushedAfterSelection = 100')
      })

      // When both holds are active, lifting pause alone keeps the update deferred until selection ends.
      setPaused(true)
      setSelecting(true)
      setDiff(patchDiff([
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-const before = 1', '+const flushedAfterBoth = 101'],
        },
      ]))
      setPaused(false)
      await settleWorkerReplies()
      expect(composedTextContent(container)).not.toContain('const flushedAfterBoth = 101')

      setSelecting(false)
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const flushedAfterBoth = 101')
      })
    })

    it('settles readiness immediately for an empty diff and after initial Pierre paint', async () => {
      const emptyScope = createRenderReadinessScope()
      render(() => (
        <DiffView
          diff={patchDiff([])}
          view="unified"
          context={{ readiness: emptyScope }}
        />
      ))
      expect(emptyScope.pending()).toBe(false)
      expect(emptyScope.measurable()).toBe(true)

      const nonEmptyScope = createRenderReadinessScope()
      render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: nonEmptyScope }}
        />
      ))
      await waitFor(() => {
        expect(nonEmptyScope.pending()).toBe(false)
        expect(nonEmptyScope.measurable()).toBe(true)
      })
    })

    it('stays in plain light-DOM fallback without holding readiness when Worker is unavailable', () => {
      vi.stubGlobal('Worker', undefined)
      const scope = createRenderReadinessScope()
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: scope }}
        />
      ))

      expect(container.querySelector('diffs-container')).toBeNull()
      expect(container.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('const before = 1')
      expect(scope.pending()).toBe(false)
      expect(scope.measurable()).toBe(true)
    })

    it('defers entering Pierre on initial mount while paused or selecting and enters once cleared', async () => {
      const recorded = recordWorkerRequests('lib/pierreDiffsWorker.ts')
      const [paused, setPaused] = createSignal(true)
      const [selecting, setSelecting] = createSignal(true)
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{
            syntaxHighlightingPaused: paused,
            textSelectionActive: selecting,
          }}
        />
      ))

      await settleWorkerReplies()
      expect(container.querySelector('diffs-container')).toBeNull()
      expect(recorded).toHaveLength(0)

      setPaused(false)
      await settleWorkerReplies()
      expect(container.querySelector('diffs-container')).toBeNull()
      expect(recorded).toHaveLength(0)

      setSelecting(false)
      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(recorded.length).toBeGreaterThan(0)
    })

    it('expands 10 lines per directional step on gaps larger than 10 lines', async () => {
      const originalFile = Array.from({ length: 30 }, (_, i) => `line ${i + 1}`).join('\n')
      const bigGapHunks: StructuredPatchHunk[] = [
        {
          oldStart: 26,
          oldLines: 1,
          newStart: 26,
          newLines: 1,
          lines: ['-line 26', '+LINE 26'],
        },
      ]
      const { container } = render(() => (
        <DiffView filePath="example.ts" originalFile={originalFile} diff={patchDiff(bigGapHunks)} view="unified" />
      ))

      await waitFor(() => {
        expect(queryAllComposed(container, '[data-expand-button]').length).toBeGreaterThan(0)
      })
      fireEvent.click(queryAllComposed(container, '[data-expand-button]')[0]!)
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('line 16')
      })
      expect(composedTextContent(container)).not.toContain('line 15')
      expect(queryAllComposed(container, '[data-expand-button]').length).toBeGreaterThan(0)
    })

    it('reports replacing readiness without flipping pending when diff changes in place until Pierre commits', async () => {
      const scope = createRenderReadinessScope()
      let measurableCount = 0
      const [diff, setDiff] = createSignal(patchDiff(hunks))
      const { container } = render(() => {
        scope.onMeasurable(() => {
          measurableCount += 1
        })
        return (
          <DiffView
            filePath="example.ts"
            diff={diff()}
            view="unified"
            context={{ readiness: scope }}
          />
        )
      })

      await settleWorkerReplies()
      await waitFor(() => {
        expect(scope.pending()).toBe(false)
        expect(scope.replacing()).toBe(false)
        expect(scope.measurable()).toBe(true)
        expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
      })
      const beforeReplaceCount = measurableCount

      const held = holdWorkerReplies('lib/pierreDiffsWorker.ts')
      setDiff(patchDiff([
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-const before = 1', '+const replacedInPlace = 999'],
        },
      ]))
      expect(scope.pending()).toBe(false)
      expect(scope.replacing()).toBe(true)
      expect(scope.measurable()).toBe(false)

      await held.release()
      await settleWorkerReplies()
      await waitFor(() => {
        expect(composedTextContent(container)).toContain('const replacedInPlace = 999')
        expect(scope.pending()).toBe(false)
        expect(scope.replacing()).toBe(false)
        expect(scope.measurable()).toBe(true)
      })
      expect(measurableCount).toBeGreaterThan(beforeReplaceCount)
    })

    it('skips non-diff metadata lines and strips ANSI escapes in PlainDiffBody', () => {
      const esc = String.fromCharCode(27)
      const ansiAndMetaHunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 2,
          lines: [
            `-${esc}[31mold red${esc}[0m`,
            '\\ No newline at end of file',
            `+${esc}[32mnew green${esc}[0m`,
            '\\ No newline at end of file',
            ' tail',
          ],
        },
      ]
      const { container } = render(() => (
        <DiffView
          filePath="out.log"
          diff={patchDiff(ansiAndMetaHunks)}
          view="unified"
          context={{ premeasureMode: true }}
        />
      ))

      expect(Array.from(container.querySelectorAll('[data-gutter]')).map(el => el.textContent)).toEqual(['1', '1', '2'])
      expect(container.textContent).not.toContain('No newline at end of file')
      expect(container.textContent).not.toContain(esc)
      expect(container.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('old red')
      expect(container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('new green')
    })

    it('renders split rows in PlainDiffBody when view is split and preserves visual change order', () => {
      const splitHunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 2,
          newStart: 1,
          newLines: 2,
          lines: ['-old 1', '-old 2', '+new 1', '+new 2'],
        },
      ]
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(splitHunks)}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))

      expect(container.querySelector('[data-plain-diff-type="split"]')).not.toBeNull()
      const splitRows = Array.from(container.querySelectorAll('[data-plain-split-row]'))
      expect(splitRows).toHaveLength(2)
      expect(splitRows[0]!.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('old 1')
      expect(splitRows[0]!.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('new 1')
      expect(splitRows[1]!.querySelector('[data-plain-diff-change="deletion"]')?.textContent).toBe('old 2')
      expect(splitRows[1]!.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('new 2')
      expect(queryDiffChangeElements(container).map(el => el.textContent)).toEqual([
        'old 1',
        'new 1',
        'old 2',
        'new 2',
      ])
    })

    it('renders leading, interior, and trailing hunk gap separators in PlainDiffBody and omits bogus leading separator on new files', () => {
      const originalFile = Array.from({ length: 20 }, (_, i) => `line ${i + 1}`).join('\n')
      const multiHunks: StructuredPatchHunk[] = [
        {
          oldStart: 5,
          oldLines: 1,
          newStart: 5,
          newLines: 1,
          lines: ['-line 5', '+line 5 edited'],
        },
        {
          oldStart: 14,
          oldLines: 1,
          newStart: 14,
          newLines: 1,
          lines: ['-line 14', '+line 14 edited'],
        },
      ]

      for (const view of ['unified', 'split'] as const) {
        const rendered = render(() => (
          <DiffView
            filePath="example.ts"
            diff={patchDiff(multiHunks)}
            originalFile={originalFile}
            view={view}
            context={{ premeasureMode: true }}
          />
        ))
        const separators = Array.from(
          rendered.container.querySelectorAll('[data-plain-diff-separator][data-separator]'),
        )
        expect(separators.map(el => el.textContent)).toEqual([
          '4 unmodified lines',
          '8 unmodified lines',
          '6 unmodified lines',
        ])
        rendered.unmount()
      }

      const addedOnly = render(() => (
        <DiffView
          filePath="new.ts"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 0,
              newStart: 1,
              newLines: 2,
              lines: ['+first', '+second'],
            },
          ])}
          originalFile=""
          view="split"
          context={{ premeasureMode: true }}
        />
      ))
      expect(addedOnly.container.querySelectorAll('[data-plain-diff-separator]')).toHaveLength(0)
      addedOnly.unmount()
    })

    it('keeps wholeReplacement deletions and additions unpaired in PlainDiffBody split view', () => {
      const wholeDiff: ComputedDiff = {
        hunks: [
          {
            oldStart: 1,
            oldLines: 2,
            newStart: 1,
            newLines: 2,
            lines: ['-old 1', '-old 2', '+new 1', '+new 2'],
          },
        ],
        wholeReplacement: 'too-many-edits',
        drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
      }
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={wholeDiff}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))

      const splitRows = Array.from(container.querySelectorAll('[data-plain-split-row]'))
      expect(splitRows).toHaveLength(4)
      expect(splitRows[0]!.querySelectorAll('[data-plain-diff-change]')).toHaveLength(1)
      expect(splitRows[0]!.querySelector('[data-plain-diff-change="deletion"]')).not.toBeNull()
      expect(splitRows[2]!.querySelector('[data-plain-diff-change="addition"]')).not.toBeNull()
    })

    it('keeps readiness pending while the lazy Pierre surface chunk loads and degrades cleanly on load failure', async () => {
      _setPierreSurfaceModuleForTests(undefined)
      let resolveChunk!: (mod: typeof realPierreSurface) => void
      _setPierreSurfaceImporterForTests(() => new Promise((resolve) => {
        resolveChunk = resolve
      }))

      const scope = createRenderReadinessScope()
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: scope }}
        />
      ))

      expect(container.querySelector('diffs-container')).toBeNull()
      expect(scope.pending()).toBe(true)

      resolveChunk(realPierreSurface)
      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
        expect(scope.pending()).toBe(false)
      })

      // Chunk failure settles readiness to false and leaves plain fallback readable.
      _setPierreSurfaceModuleForTests(undefined)
      _setPierreSurfaceImporterForTests(() => Promise.reject(new Error('offline')))
      const failedScope = createRenderReadinessScope()
      const failed = render(() => (
        <DiffView
          filePath="example.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: failedScope }}
        />
      ))
      await waitFor(() => {
        expect(failedScope.pending()).toBe(false)
      })
      expect(failed.container.querySelector('diffs-container')).toBeNull()
      expect(failed.container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('const after = 2')
      failed.unmount()
    })

    it('keeps PlainDiffBody mounted in-flow while PierreDiffBody waits for initial paint', async () => {
      const paints = holdPierrePostRender()
      const { container } = render(() => (
        <DiffView filePath="cold.ts" diff={patchDiff(hunks)} view="unified" />
      ))
      await settleWorkerReplies()

      const host = container.querySelector<HTMLElement>('diffs-container')
      expect(host).not.toBeNull()
      expect(paints.pending()).toBeGreaterThanOrEqual(1)
      expect(host!.getAttribute('aria-hidden')).toBe('true')
      expect(host!.className).not.toBe('')
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()
      expect(container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('const after = 2')

      paints.release()
      await waitFor(() => {
        expect(host!.hasAttribute('aria-hidden')).toBe(false)
        expect(host!.className).toBe('')
        expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
    })

    it('mirrors Pierre gutter width, single-line expansion, noEOFCR rows, and long-line cuts in PlainDiffBody', () => {
      const longBody = 'x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 25)
      const origLines = Array.from({ length: 12 }, (_, i) => `line ${i + 1}`)
      const eofHunks: StructuredPatchHunk[] = [
        {
          oldStart: 2,
          oldLines: 1,
          newStart: 2,
          newLines: 1,
          lines: [`-${origLines[1]}`, `+${longBody}`],
        },
        {
          oldStart: 12,
          oldLines: 1,
          newStart: 12,
          newLines: 1,
          lines: ['-line 12', '+LINE 12'],
        },
      ]
      // Omit trailing newline on originalFile so Pierre emits a deletion noEOFCR marker row.
      const { container } = render(() => (
        <DiffView
          filePath="example.ts"
          originalFile={origLines.join('\n')}
          diff={patchDiff(eofHunks)}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))

      const grid = container.querySelector<HTMLElement>('[data-plain-diff-type="split"]')!
      expect(grid).not.toBeNull()
      expect(grid.style.getPropertyValue('--diffs-min-number-column-width')).toBe('2ch')
      // Leading 1-line gap (line 1) auto-expands instead of drawing a separator; interior 9-line gap draws one separator.
      const separators = Array.from(container.querySelectorAll('[data-plain-diff-separator]'))
      expect(separators.map(el => el.textContent)).toEqual(['9 unmodified lines'])
      expect(container.textContent).toContain('line 1')
      // Overlong added line is cut at PIERRE_TOKENIZE_MAX_LINE_LENGTH with an inline expand marker.
      const additions = Array.from(container.querySelectorAll('[data-plain-diff-change="addition"]'))
      expect(additions[0]!.textContent).toBe('x'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH))
      expect(additions[0]!.querySelector('[aria-hidden="true"]')).not.toBeNull()
      // Deletion noEOFCR marker row is present.
      const noNewlines = Array.from(container.querySelectorAll('[data-no-newline]'))
      expect(noNewlines).toHaveLength(1)
      expect(noNewlines[0]!.textContent).toBe('No newline at end of file')
    })

    it('uses single-column layout for new files and split layout for prepended edits in split PlainDiffBody', () => {
      const created = render(() => (
        <DiffView
          filePath="new.ts"
          originalFile=""
          diff={patchDiff(replacedWholeHunks('', 'first\nsecond\n'))}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))
      expect(created.container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()
      created.unmount()

      const prepended = render(() => (
        <DiffView
          filePath="existing.ts"
          originalFile={'existing 1\nexisting 2\n'}
          diff={patchDiff([
            {
              oldStart: 0,
              oldLines: 0,
              newStart: 1,
              newLines: 1,
              lines: ['+prepended'],
            },
          ])}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))
      expect(prepended.container.querySelector('[data-plain-diff-type="split"]')).not.toBeNull()
      expect(prepended.container.querySelectorAll('[data-plain-split-row]')).toHaveLength(1)
      prepended.unmount()
    })

    it('renders unified noEOFCR rows, blank line height placeholders, and hidden-number split bar slots in PlainDiffBody', () => {
      const unifiedEof = render(() => (
        <DiffView
          filePath="eof.ts"
          originalFile={'old\n'}
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 2,
              lines: ['-old', '+', ' tail'],
            },
          ])}
          view="unified"
          context={{ premeasureMode: true }}
        />
      ))
      // Blank added line keeps a `'\n'` placeholder so its row does not collapse to 0px.
      expect(unifiedEof.container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('\n')
      unifiedEof.unmount()

      const unifiedNoNewline = render(() => (
        <DiffView
          filePath="eof.ts"
          originalFile="old line"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 1,
              newStart: 1,
              newLines: 1,
              lines: ['-old line', '+new line'],
            },
          ])}
          view="unified"
          context={{ premeasureMode: true }}
        />
      ))
      const markers = Array.from(unifiedNoNewline.container.querySelectorAll('[data-no-newline]'))
      expect(markers).toHaveLength(1)
      expect(markers[0]!.textContent).toBe('No newline at end of file')
      unifiedNoNewline.unmount()

      // Split mode with showLineNumbers={false} keeps bar gutter slots on both sides and buffer rows without [data-gutter].
      const hiddenSplit = render(() => (
        <DiffView
          filePath="split.ts"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 1,
              lines: ['-del 1', '-del 2', '+add 1'],
            },
          ])}
          view="split"
          showLineNumbers={false}
          context={{ premeasureMode: true }}
        />
      ))
      expect(hiddenSplit.container.querySelectorAll('[data-gutter]')).toHaveLength(0)
      const splitRows = Array.from(hiddenSplit.container.querySelectorAll('[data-plain-split-row]'))
      expect(splitRows).toHaveLength(2)
      // Each split row has 4 grid cells (left gutter, left content, right gutter, right content).
      expect(splitRows[0]!.children).toHaveLength(4)
      expect(splitRows[1]!.children).toHaveLength(4)
      hiddenSplit.unmount()
    })

    it('resets pre-paint state when diff clears and repopulates so PlainDiffBody holds layout until the next paint', async () => {
      const [diff, setDiff] = createSignal(patchDiff(hunks))
      const { container } = render(() => (
        <DiffView filePath="reenter.ts" diff={diff()} view="unified" />
      ))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(container.querySelector('[data-plain-diff-type]')).toBeNull()

      setDiff(patchDiff([]))
      expect(container.querySelector('diffs-container')).toBeNull()

      const paints = holdPierrePostRender()
      setDiff(patchDiff([
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-old', '+repopulated'],
        },
      ]))
      await settleWorkerReplies()

      const remountedHost = container.querySelector<HTMLElement>('diffs-container')!
      expect(remountedHost).not.toBeNull()
      expect(remountedHost.getAttribute('aria-hidden')).toBe('true')
      expect(container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('repopulated')

      paints.release()
      await waitFor(() => {
        expect(remountedHost.hasAttribute('aria-hidden')).toBe(false)
        expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
      })
    })

    it('keeps readiness non-pending when upgrading from visible PlainDiffBody after WASM settles', async () => {
      _setHighlightsWasmAvailableForTest(false)
      const scope = createRenderReadinessScope()
      const pendingHistory: boolean[] = []
      const { container } = render(() => (
        <DiffView
          filePath="upgrade.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: scope }}
        />
      ))
      pendingHistory.push(scope.pending())
      expect(scope.pending()).toBe(false)
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      const paints = holdPierrePostRender()
      _setHighlightsWasmAvailableForTest(null)
      await ensureHighlightsWasm()
      await settleWorkerReplies()
      // While Pierre awaits its first paint after PlainDiffBody was already shown,
      // readiness must stay non-pending so VersionDiffView never flashes Loading....
      pendingHistory.push(scope.pending())
      expect(scope.pending()).toBe(false)
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      paints.release()
      await waitFor(() => {
        expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
      })
      expect(pendingHistory.every(v => v === false)).toBe(true)
    })

    it('keeps readiness non-pending when upgrading from PlainDiffBody after a chunk-load failure retries and succeeds', async () => {
      _setPierreSurfaceModuleForTests(undefined)
      _setPierreSurfaceImporterForTests(() => Promise.reject(new Error('offline')))
      const scope = createRenderReadinessScope()
      const { container } = render(() => (
        <DiffView
          filePath="chunk-retry.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ readiness: scope }}
        />
      ))

      await waitFor(() => {
        expect(scope.pending()).toBe(false)
        expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()
      })

      // Simulate a later retry succeeding while Pierre's first paint is still held.
      const heldPaints: Array<() => void> = []
      _setPierreSurfaceImporterForTests(async () => ({
        ...realPierreSurface,
        createPierreDiffSurface: params => realPierreSurface.createPierreDiffSurface({
          ...params,
          onPostRender: (el, inst, phase) => {
            heldPaints.push(() => params.onPostRender?.(el, inst, phase))
          },
        }),
      }))
      await ensurePierreSurfaceLoaded()
      await settleWorkerReplies()

      expect(scope.pending()).toBe(false)
      expect(scope.replacing()).toBe(false)
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      while (heldPaints.length > 0)
        heldPaints.shift()!()
      await waitFor(() => {
        expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
        expect(queryComposed(container, 'pre[data-diff]')).not.toBeNull()
      })
      expect(scope.pending()).toBe(false)
    })

    it('defers pre-paint reveal while selecting and keeps PlainDiffBody visible if initial Pierre paint fails', async () => {
      const paints = holdPierrePostRender()
      const [selecting, setSelecting] = createSignal(false)
      const { container } = render(() => (
        <DiffView
          filePath="select.ts"
          diff={patchDiff(hunks)}
          view="unified"
          context={{ textSelectionActive: selecting }}
        />
      ))
      await settleWorkerReplies()

      const host = container.querySelector<HTMLElement>('diffs-container')!
      expect(host.getAttribute('aria-hidden')).toBe('true')
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      // A failed paint (renderedTarget() === undefined) must not unmask the broken host.
      paints.emitError()
      expect(host.getAttribute('aria-hidden')).toBe('true')
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      // While selecting, a real paint must wait to unmask until selection clears.
      setSelecting(true)
      paints.release()
      await Promise.resolve()
      expect(host.getAttribute('aria-hidden')).toBe('true')
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()

      setSelecting(false)
      await waitFor(() => {
        expect(host.hasAttribute('aria-hidden')).toBe(false)
        expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
      })
    })

    it('reveals Pierre atomically before notifying onMeasurable readiness subscribers', async () => {
      const paints = holdPierrePostRender()
      const scope = createRenderReadinessScope()
      let hostHiddenAtMeasurable: boolean | undefined
      let plainPresentAtMeasurable: boolean | undefined
      const { container } = render(() => {
        scope.onMeasurable(() => {
          const h = container.querySelector<HTMLElement>('diffs-container')
          hostHiddenAtMeasurable = h?.hasAttribute('aria-hidden')
          plainPresentAtMeasurable = container.querySelector('[data-plain-diff-type]') !== null
        })
        return (
          <DiffView
            filePath="atomic.ts"
            diff={patchDiff(hunks)}
            view="unified"
            context={{ readiness: scope }}
          />
        )
      })
      await settleWorkerReplies()
      expect(scope.pending()).toBe(true)

      paints.release()
      await waitFor(() => {
        expect(scope.measurable()).toBe(true)
      })
      expect(hostHiddenAtMeasurable).toBe(false)
      expect(plainPresentAtMeasurable).toBe(false)
    })

    it('keeps PlainDiffBody in-flow for ANSI diffs with escapes until Pierre finishes highlighting', async () => {
      const esc = String.fromCharCode(27)
      const warmup = render(() => (
        <DiffView filePath="warm.ts" diff={patchDiff(hunks)} view="unified" />
      ))
      await settleWorkerReplies()
      warmup.unmount()

      const held = holdWorkerReplies('lib/pierreDiffsWorker.ts')
      const { container } = render(() => (
        <DiffView
          filePath="run.log"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 1,
              newStart: 1,
              newLines: 1,
              lines: [`-${esc}[31mold${esc}[0m`, `+${esc}[32mnew${esc}[0m`],
            },
          ])}
          view="unified"
        />
      ))
      await waitFor(() => {
        expect(container.querySelector('diffs-container')).not.toBeNull()
      })
      const host = container.querySelector<HTMLElement>('diffs-container')!
      expect(host.getAttribute('aria-hidden')).toBe('true')
      expect(container.querySelector('[data-plain-diff-type="unified"]')).not.toBeNull()
      expect(container.textContent).not.toContain(esc)

      await held.release()
      await settleWorkerReplies()
      await waitFor(() => {
        expect(host.hasAttribute('aria-hidden')).toBe(false)
        expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
      })
      expect(container.querySelector('[data-plain-diff-type]')).toBeNull()
    })

    it('leaves long diff lines untruncated when Pierre is permanently unavailable', () => {
      _setHighlightsWasmAvailableForTest(false)
      const longLine = `HEAD_${'q'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 200)}_TAIL`
      const { container } = render(() => (
        <DiffView
          filePath="long.ts"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 1,
              newStart: 1,
              newLines: 1,
              lines: ['-short', `+${longLine}`],
            },
          ])}
          view="unified"
        />
      ))
      expect(container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe(longLine)
      expect(container.querySelector('[data-plain-diff-change="addition"] [aria-hidden="true"]')).toBeNull()
    })

    it('quotes and serializes PlainDiffBody without extra blank lines across hidden gutters, empty lines, and noEOFCR', () => {
      const { container } = render(() => (
        <DiffView
          filePath="quote.ts"
          originalFile={'old\n'}
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 3,
              lines: ['-old', '+alpha', '+', '+beta'],
            },
          ])}
          view="unified"
          showLineNumbers={false}
          context={{ premeasureMode: true }}
        />
      ))
      const range = document.createRange()
      range.selectNodeContents(container)
      const sel = window.getSelection()!
      sel.removeAllRanges()
      sel.addRange(range)

      expect(formatSelectionExcerpt(extractSelectionExcerpt(sel, container), false)).toBe('From @quote.ts:\n\n```diff\n-old\n+alpha\n+\n+beta\n```')
      expect(serializePierreNodeText(container)).toBe('old\nalpha\n\nbeta')
      sel.removeAllRanges()
    })

    it('applies distinct buffer-gutter and noEOFCR tint classes in PlainDiffBody', () => {
      // Hidden-number split diff: code row gutters use `diffPlainGutterHidden`,
      // empty split buffer side uses `diffPlainGutterBufferHidden` (`border-box`, 4px).
      const hiddenSplit = render(() => (
        <DiffView
          filePath="split-hidden.ts"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 1,
              lines: ['-del 1', '-del 2', '+add 1'],
            },
          ])}
          view="split"
          showLineNumbers={false}
          context={{ premeasureMode: true }}
        />
      ))
      const rows = Array.from(hiddenSplit.container.querySelectorAll('[data-plain-split-row]'))
      expect(rows).toHaveLength(2)
      // Row 0 has deletion on left and addition on right -> both gutters are real code gutters.
      expect(rows[0]!.children[0]!.classList.contains(diffPlainGutterHidden)).toBe(true)
      expect(rows[0]!.children[2]!.classList.contains(diffPlainGutterHidden)).toBe(true)
      // Row 1 has deletion on left and buffer on right -> right gutter uses buffer-hidden class.
      expect(rows[1]!.children[0]!.classList.contains(diffPlainGutterHidden)).toBe(true)
      expect(rows[1]!.children[2]!.classList.contains(diffPlainGutterBufferHidden)).toBe(true)
      expect(rows[1]!.children[2]!.classList.contains(diffPlainGutterHidden)).toBe(false)
      hiddenSplit.unmount()

      // Split diff with deletion-only noEOFCR carries deletion tint (`diffPlainRemoved`) on left.
      const noEofDeletion = render(() => (
        <DiffView
          filePath="eof-del.ts"
          originalFile="old"
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 1,
              newStart: 1,
              newLines: 1,
              lines: ['-old', '+new'],
            },
          ])}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))
      const delMarkers = Array.from(noEofDeletion.container.querySelectorAll('[data-no-newline]'))
      expect(delMarkers).toHaveLength(1)
      expect(delMarkers[0]!.classList.contains(diffPlainRemoved)).toBe(true)
      expect(delMarkers[0]!.classList.contains(diffPlainAdded)).toBe(false)
      noEofDeletion.unmount()

      // Split diff ending on a context line without trailing newline emits neutral markers on both sides.
      const noEofContext = render(() => (
        <DiffView
          filePath="eof-ctx.ts"
          originalFile={'a\nb'}
          diff={patchDiff([
            {
              oldStart: 1,
              oldLines: 2,
              newStart: 1,
              newLines: 2,
              lines: ['-a', '+x', ' b'],
            },
          ])}
          view="split"
          context={{ premeasureMode: true }}
        />
      ))
      const ctxMarkers = Array.from(noEofContext.container.querySelectorAll('[data-no-newline]'))
      expect(ctxMarkers).toHaveLength(2)
      expect(ctxMarkers[0]!.classList.contains(diffPlainRemoved)).toBe(false)
      expect(ctxMarkers[1]!.classList.contains(diffPlainAdded)).toBe(false)
      noEofContext.unmount()
    })

    it('skips mounting PlainDiffBody on a warm Pierre mount and keeps Pierre unmounted after clear and repopulate while paused', async () => {
      const warmup = render(() => (
        <DiffView filePath="warm.ts" diff={patchDiff(hunks)} view="unified" />
      ))
      await settleWorkerReplies()
      warmup.unmount()

      let sawPlainDiff = false
      const observer = new MutationObserver((records) => {
        for (const r of records) {
          for (const node of r.addedNodes) {
            if (node instanceof Element && (node.matches('[data-plain-diff-type]') || node.querySelector('[data-plain-diff-type]') !== null))
              sawPlainDiff = true
          }
        }
      })
      const hostRoot = document.createElement('div')
      document.body.appendChild(hostRoot)
      observer.observe(hostRoot, { childList: true, subtree: true })
      try {
        const [diff, setDiff] = createSignal(patchDiff(hunks))
        const [paused, setPaused] = createSignal(false)
        const view = render(() => (
          <DiffView
            filePath="warm-repop.ts"
            diff={diff()}
            view="unified"
            context={{ syntaxHighlightingPaused: paused }}
          />
        ), { container: hostRoot })
        await settleWorkerReplies()
        await waitFor(() => {
          expect(view.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
        })
        expect(sawPlainDiff).toBe(false)
        expect(view.container.querySelector('[data-plain-diff-type]')).toBeNull()

        // Clearing diff and repopulating while paused must re-hold Pierre unmounted and show PlainDiffBody.
        setDiff(patchDiff([]))
        setPaused(true)
        setDiff(patchDiff([
          {
            oldStart: 1,
            oldLines: 1,
            newStart: 1,
            newLines: 1,
            lines: ['-before', '+paused again'],
          },
        ]))
        await settleWorkerReplies()
        expect(view.container.querySelector('diffs-container')).toBeNull()
        expect(view.container.querySelector('[data-plain-diff-change="addition"]')?.textContent).toBe('paused again')
        view.unmount()
      }
      finally {
        observer.disconnect()
        hostRoot.remove()
      }
    })

    it('renders the file name inside Pierre and plain headers when showFileHeader is true', async () => {
      const hunks: StructuredPatchHunk[] = [
        {
          oldStart: 1,
          oldLines: 1,
          newStart: 1,
          newLines: 1,
          lines: ['-before', '+after'],
        },
      ]
      const pierreView = render(() => (
        <DiffView
          filePath="SKILL.md"
          diff={patchDiff(hunks)}
          view="unified"
          showFileHeader
        />
      ))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryComposed(pierreView.container, '[data-diffs-header]')).not.toBeNull()
      })
      expect(queryComposed(pierreView.container, '[data-diffs-header]')?.textContent).toContain('SKILL.md')
      pierreView.unmount()

      const plainView = render(() => (
        <DiffView
          filePath="SKILL.md"
          diff={patchDiff(hunks)}
          view="unified"
          showFileHeader
          context={{
            syntaxHighlightingPaused: () => true,
          }}
        />
      ))
      expect(plainView.container.querySelector('[data-plain-diff-header]')?.textContent).toBe('SKILL.md')
      plainView.unmount()
    })
  })
})
