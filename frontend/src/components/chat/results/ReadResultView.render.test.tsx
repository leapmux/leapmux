import type { WorkerRequest } from '@pierre/diffs/worker'
import type { NumberedFileLine } from '../model/readFileResult'
import type { LineRange } from '~/lib/linkFragments'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
} from '~/lib/highlightsEngine'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from '~/lib/pierreConstants'
import { ensurePierreSurfaceLoaded } from '~/lib/pierreSurfaceLoader'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { extractSelectionExcerpt, formatSelectionExcerpt } from '~/lib/quoteUtils'
import { serializePierreNodeText } from '~/lib/shadowDomSelection'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { createRenderReadinessScope } from '../renderReadiness'
import {
  EXPANDED_TEXT_DISPLAY_CHAR_LIMIT,
  EXPANDED_TEXT_DISPLAY_LINE_LIMIT,
  TEXT_DISPLAY_LINE_CHAR_LIMIT,
} from '../safeTextDisplay'
import {
  mapLineRangeToPierreRows,
  normalizePierreLineSelection,
  ReadResultView,
} from './ReadResultView'
import '~/test-support/preloadPierreSurface'

afterEach(() => {
  vi.unstubAllGlobals()
  resetPierreWorkerPoolForTests()
  _resetSyntaxThemeForTests()
  _resetHighlightsWasmForTest()
})

/** Count `'file'` highlight requests posted to the Pierre worker pool. */
function recordPierreFileRequests(): () => Array<Extract<WorkerRequest, { type: 'file' }>> {
  const requests = recordWorkerRequests('lib/pierreDiffsWorker.ts')
  return () => requests.filter(
    (req): req is Extract<WorkerRequest, { type: 'file' }> => req.type === 'file',
  )
}

/** Query the rendered `PlainReadBody` grid and its gutter/content cells via semantic attributes. */
function queryPlainReadGrid(container: HTMLElement) {
  const grid = container.querySelector<HTMLElement>('[data-plain-read-grid]')!
  const gutters = [
    ...grid.querySelectorAll<HTMLElement>('[data-gutter]'),
  ]
  const contents = [
    ...grid.querySelectorAll<HTMLElement>('[data-plain-line]'),
  ]
  return { grid, gutters, contents }
}

describe('ReadResultView', () => {
  it('reports readiness for the current viewer paint and releases it for empty input or disposal', async () => {
    await ensureHighlightsWasm()
    await ensurePierreSurfaceLoaded()
    const paints = holdPierrePostRender()
    const [lines, change] = createSignal([
      { num: 1, text: 'const initial = 1' },
    ])
    const [paused, setPaused] = createSignal(false)
    const scope = createRenderReadinessScope({ drawsOwnSkeleton: true })
    const view = render(() => (
      <ReadResultView lines={lines()} filePath="readiness.ts" viewerReadiness={scope} context={{ syntaxHighlightingPaused: paused }} />
    ))
    await settleWorkerReplies()
    expect(paints.pending()).toBeGreaterThan(0)
    expect(view.container.querySelector('[data-plain-read-grid]')).not.toBeNull()
    expect(scope.measurable()).toBe(true)
    paints.releasePending()
    expect(view.container.querySelector('[data-plain-read-grid]')).toBeNull()

    change([
      { num: 1, text: 'const older = 2' },
    ])
    await settleWorkerReplies()
    expect(paints.pending()).toBeGreaterThan(0)
    setPaused(true)
    change([
      { num: 1, text: 'const current = 3' },
    ])
    expect(scope.replacing()).toBe(true)
    paints.releaseNext()
    expect(scope.replacing()).toBe(true)
    expect(composedTextContent(view.container)).toContain('const older = 2')
    paints.releasePending()
    expect(scope.measurable()).toBe(false)

    setPaused(false)
    await settleWorkerReplies()
    expect(paints.pending()).toBeGreaterThan(0)
    expect(scope.measurable()).toBe(false)
    paints.releasePending()
    expect(scope.measurable()).toBe(true)
    expect(composedTextContent(view.container)).toContain('const current = 3')

    change([
      { num: 1, text: 'const pending = 4' },
    ])
    expect(scope.replacing()).toBe(true)
    change([])
    expect(scope.measurable()).toBe(true)
    expect(queryAllComposed(view.container, '[data-line]')).toHaveLength(0)
    paints.releasePending()
    expect(scope.measurable()).toBe(true)

    change([
      { num: 1, text: 'const repopulated = 5' },
    ])
    await settleWorkerReplies()
    paints.releasePending()
    change([
      { num: 1, text: 'const disposal = 6' },
    ])
    expect(scope.replacing()).toBe(true)
    view.unmount()
    expect(scope.measurable()).toBe(true)
  })

  it('shows current plain lines when a replacement paint fails and recovers on the next paint', async () => {
    await ensureHighlightsWasm()
    await ensurePierreSurfaceLoaded()
    const paints = holdPierrePostRender()
    const [lines, change] = createSignal([
      { num: 1, text: 'old' },
    ])
    const scope = createRenderReadinessScope()
    const { container } = render(() => <ReadResultView lines={lines()} viewerReadiness={scope} />)
    await settleWorkerReplies()
    paints.releasePending()
    expect(container.querySelector('[data-plain-read-grid]')).toBeNull()
    change([
      { num: 1, text: 'replacement' },
    ])
    await settleWorkerReplies()
    expect(scope.replacing()).toBe(true)
    paints.emitError()
    expect(scope.measurable()).toBe(true)
    expect(queryPlainReadGrid(container).grid).toHaveTextContent('replacement')
    change([
      { num: 1, text: 'latest' },
    ])
    await settleWorkerReplies()
    paints.release()
    expect(scope.measurable()).toBe(true)
    expect(container.querySelector('[data-plain-read-grid]')).toBeNull()
    expect(composedTextContent(container)).toContain('latest')
  })

  it('renders zero rows for an empty lines array and one row for a single empty line', async () => {
    const empty = render(() => <ReadResultView lines={[]} filePath="empty.ts" />)
    await settleWorkerReplies()
    expect(empty.container.querySelector('diffs-container')).toBeNull()
    expect(queryAllComposed(empty.container, '[data-line]')).toHaveLength(0)
    empty.unmount()

    const single = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: '' },
        ]}
        filePath="single.ts"
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(single.container, '[data-line]')).toHaveLength(1)
    })
    expect(queryComposed(single.container, '[data-line]')?.getAttribute('data-line-num')).toBe('1')
  })

  it('reconciles custom offsets, zero line numbers, elision rows, and cleans stale attributes on reuse', async () => {
    const [lines, setLines] = createSignal<NumberedFileLine[]>([
      { num: 0, text: 'zero' },
      { num: null, text: '…' },
      { num: 120, text: 'hundredTwenty' },
      { num: null, text: '…' },
    ])
    const { container } = render(() => <ReadResultView lines={lines()} filePath="example.ts" />)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(container, '[data-line]')).toHaveLength(4)
    })
    const host = container.querySelector<HTMLElement>('diffs-container')!
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('3ch')

    const codeLines = queryAllComposed(container, '[data-line]')
    const gutters = queryAllComposed(container, '[data-column-number]')
    expect(codeLines.map(el => el.getAttribute('data-line-num'))).toEqual(['0', null, '120', null])
    expect(codeLines.map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false, true])
    expect(gutters.map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false, true])
    expect(gutters.map(el => el.querySelector('[data-line-number-content]')?.textContent ?? '')).toEqual(['0', '', '120', ''])

    // Reuse the same lines in place with all numbered rows (no elision rows).
    setLines([
      { num: 10, text: 'zero' },
      { num: 11, text: 'middle' },
      { num: 12, text: 'hundredTwenty' },
      { num: 13, text: 'end' },
    ])
    await settleWorkerReplies()

    await waitFor(() => {
      const updated = queryAllComposed(container, '[data-line]')
      expect(updated.map(el => el.getAttribute('data-line-num'))).toEqual(['10', '11', '12', '13'])
    })
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('2ch')
  })

  it('draws elision rows and gutter sizing in premeasureMode without dispatching worker jobs', async () => {
    const fileRequests = recordPierreFileRequests()
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 9, text: 'function f() {' },
          { num: null, text: '…' },
          { num: 120, text: '}' },
          { num: null, text: '…' },
        ]}
        filePath="example.ts"
        context={{ premeasureMode: true }}
      />
    ))
    await settleWorkerReplies()

    expect(container.querySelector('diffs-container')).toBeNull()
    expect(fileRequests()).toHaveLength(0)
    const { grid, gutters, contents } = queryPlainReadGrid(container)
    expect(grid.style.getPropertyValue('--diffs-min-number-column-width')).toBe('3ch')
    expect(gutters.map(el => el.textContent)).toEqual(['9', '', '120', ''])
    expect(gutters.map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false, true])
    expect(contents.map(el => el.dataset.lineNum ?? null)).toEqual(['9', null, '120', null])
    expect(contents.map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false, true])
  })

  it('stamps data-tool-output-preview strictly on shadow [data-line] elements and never on the host', async () => {
    const lines: NumberedFileLine[] = [
      { num: 1, text: 'first' },
      { num: 2, text: 'second' },
    ]
    const output = render(() => <ReadResultView lines={lines} filePath="sample.ts" outputPreview />)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(output.container, '[data-tool-output-preview]')).toHaveLength(2)
    })
    expect(output.container.querySelector('[data-tool-output-preview]')).toBeNull()
    expect(queryAllComposed(output.container, '[data-tool-output-preview]').map(el => el.textContent)).toEqual(['first', 'second'])
    expect(queryAllComposed(output.container, '[data-column-number][data-tool-output-preview]')).toHaveLength(0)
    output.unmount()

    const viewer = render(() => <ReadResultView lines={lines} filePath="sample.ts" />)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(composedTextContent(viewer.container)).toContain('first')
    })
    expect(queryAllComposed(viewer.container, '[data-tool-output-preview]')).toHaveLength(0)
  })

  it('defers entering Pierre while initially paused or selecting and enters when cleared', async () => {
    const fileRequests = recordPierreFileRequests()
    const [paused, setPaused] = createSignal(true)
    const [selecting, setSelecting] = createSignal(true)

    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const x = 1' },
        ]}
        filePath="example.ts"
        context={{
          syntaxHighlightingPaused: paused,
          textSelectionActive: selecting,
        }}
      />
    ))
    await settleWorkerReplies()

    expect(container.querySelector('diffs-container')).toBeNull()
    expect(fileRequests()).toHaveLength(0)
    expect(container.textContent).toContain('const x = 1')

    setPaused(false)
    await settleWorkerReplies()
    expect(container.querySelector('diffs-container')).toBeNull()
    expect(fileRequests()).toHaveLength(0)

    setSelecting(false)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(fileRequests().length).toBeGreaterThanOrEqual(1)
  })

  it('defers entering Pierre while initially paused alone and enters when pause clears', async () => {
    const fileRequests = recordPierreFileRequests()
    const [paused, setPaused] = createSignal(true)

    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const pausedOnly = 1' },
        ]}
        filePath="example.ts"
        context={{ syntaxHighlightingPaused: paused }}
      />
    ))
    await settleWorkerReplies()

    expect(container.querySelector('diffs-container')).toBeNull()
    expect(fileRequests()).toHaveLength(0)
    expect(container.textContent).toContain('const pausedOnly = 1')

    setPaused(false)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(fileRequests().length).toBeGreaterThanOrEqual(1)
  })

  it('preserves highlighted tokens and avoids duplicate dispatches when pausing mid-flight or post-highlight', async () => {
    // Warm up worker initialization before holding file replies.
    const warmup = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const warm = 0' },
        ]}
        filePath="warm.ts"
      />
    ))
    await settleWorkerReplies()
    warmup.unmount()

    const fileRequests = recordPierreFileRequests()
    const replies = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    const [paused, setPaused] = createSignal(false)
    const [selecting, setSelecting] = createSignal(false)

    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const deferred = 42' },
        ]}
        filePath="example.ts"
        context={{
          syntaxHighlightingPaused: paused,
          textSelectionActive: selecting,
        }}
      />
    ))

    await waitFor(() => {
      expect(fileRequests()).toHaveLength(1)
    })

    // Pause before the worker reply arrives.
    setPaused(true)
    await replies.release()

    // While paused, Shadow DOM mutation is held.
    expect(container.querySelector('diffs-container')?.getAttribute('data-pierre-highlighted')).toBeNull()

    // Resume: flush cached highlight with zero duplicate worker dispatch.
    setPaused(false)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(fileRequests()).toHaveLength(1)

    // Toggling selecting after highlight keeps tokens intact without downgrading.
    setSelecting(true)
    await settleWorkerReplies()
    expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    expect(queryAllComposed(container, '[data-line] span[style*="--diffs-token-"]').length).toBeGreaterThan(0)
  })

  it('highlights files above the light-DOM cap using Pierre default limits', async () => {
    const fileRequests = recordPierreFileRequests()
    // 250 lines x ~100 chars = ~25 KB: above the light-DOM 20 KB cap, under
    // EXPANDED_TEXT_DISPLAY_CHAR_LIMIT (1 MiB), and well inside Pierre's defaults.
    const bigLines: NumberedFileLine[] = Array.from({ length: 250 }, (_, i) => ({
      num: i + 1,
      text: `const line${i} = "${'a'.repeat(80)}"`,
    }))
    const { container } = render(() => (
      <ReadResultView lines={bigLines} filePath="large.ts" />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(fileRequests()).toHaveLength(1)
    expect(composedTextContent(container)).toContain('const line0 =')
    expect(queryAllComposed(container, '[data-line] span[style*="--diffs-token-"]').length).toBeGreaterThan(0)
  })

  it('truncates a single oversized line before highlighting or rendering', async () => {
    const fileRequests = recordPierreFileRequests()
    const hugeLine = `READ_HEAD${'x'.repeat(100_000)}READ_TAIL`
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: hugeLine },
        ]}
        filePath="example.ts"
      />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(composedTextContent(container)).toContain('READ_HEAD')
    })
    const text = composedTextContent(container)
    expect(text.length).toBeLessThan(hugeLine.length)
    expect(text).toContain('Display limited')
    expect(fileRequests()).toHaveLength(1)
    const sentContents = (fileRequests()[0]!.file as { contents: string }).contents
    expect(sentContents).toContain('READ_HEAD')
    expect(sentContents).toContain('READ_TAIL')
    expect(sentContents).not.toContain('x'.repeat(10_000))
  })

  it('limits total rows and total characters for large structured reads', async () => {
    const maxLines = 200
    const manyLines = Array.from({ length: maxLines + 50 }, (_, index) => ({
      num: index + 1,
      text: `line ${index + 1}`,
    }))
    const rowsView = render(() => <ReadResultView lines={manyLines} displayLimits={{ maxLines }} />)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(rowsView.container, '[data-line-num]').length).toBeGreaterThan(0)
    })
    expect(queryAllComposed(rowsView.container, '[data-line-num]').length).toBeLessThanOrEqual(maxLines)
    expect(rowsView.container.textContent).toContain('Display limited')
    expect(composedTextContent(rowsView.container)).not.toContain(`line ${manyLines.length}`)
    rowsView.unmount()

    const lineText = 'x'.repeat(TEXT_DISPLAY_LINE_CHAR_LIMIT)
    const charLineCount = Math.ceil(EXPANDED_TEXT_DISPLAY_CHAR_LIMIT / TEXT_DISPLAY_LINE_CHAR_LIMIT) + 10
    const manyChars = Array.from({ length: charLineCount }, (_, index) => ({ num: index + 1, text: lineText }))
    const charsView = render(() => <ReadResultView lines={manyChars} />)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(charsView.container, '[data-line-num]').length).toBeGreaterThan(0)
    })
    expect(composedTextContent(charsView.container).length).toBeLessThan(EXPANDED_TEXT_DISPLAY_CHAR_LIMIT + 5_000)
    expect(charsView.container.textContent).toContain('Display limited')
    expect(queryAllComposed(charsView.container, '[data-line-num]').length).toBeLessThan(manyChars.length)
    charsView.unmount()

    // Exercise the default EXPANDED_TEXT_DISPLAY_LINE_LIMIT cap in premeasure mode
    // (synchronous PlainReadBody render without spinning up Pierre tokenization for 16K lines).
    const defaultCapLines = Array.from({ length: EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 1 }, (_, index) => ({
      num: index + 1,
      text: 'x',
    }))
    const defaultCapView = render(() => (
      <ReadResultView lines={defaultCapLines} context={{ premeasureMode: true }} />
    ))
    expect(defaultCapView.container.querySelectorAll('[data-line-num]')).toHaveLength(EXPANDED_TEXT_DISPLAY_LINE_LIMIT)
    expect(defaultCapView.container.textContent).toContain('Display limited')
    defaultCapView.unmount()
  })

  it('highlights `.log` ANSI files in Pierre Shadow DOM and strips escape bytes', async () => {
    const ESC = String.fromCharCode(27)
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: `${ESC}[31mred${ESC}[0m plain` },
        ]}
        filePath="server.log"
      />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    const text = composedTextContent(container)
    expect(text).toContain('red')
    expect(text).toContain('plain')
    expect(text).not.toContain(ESC)
    expect(queryAllComposed(container, '[data-line] span[style*="--diffs-token-"]').length).toBeGreaterThan(0)
  })

  it('updates themeType reactively when syntaxCodePolarity changes', async () => {
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const themeTest = 1' },
        ]}
        filePath="example.ts"
      />
    ))
    await settleWorkerReplies()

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
  })

  it('falls back to plain light-DOM rows when WASM is unavailable and upgrades once ready', async () => {
    _setHighlightsWasmAvailableForTest(false)
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 5, text: 'const fallback = true' },
        ]}
        filePath="example.ts"
      />
    ))

    expect(container.querySelector('diffs-container')).toBeNull()
    expect(container.querySelector('[data-line-num="5"]')).not.toBeNull()
    expect(container.textContent).toContain('const fallback = true')

    _setHighlightsWasmAvailableForTest(null)
    await ensureHighlightsWasm()
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(queryComposed(container, '[data-line-num="5"]')).not.toBeNull()
  })

  it('holds Shadow DOM metadata mutations while selecting or paused after mount and reconciles on release', async () => {
    const [lines, setLines] = createSignal<NumberedFileLine[]>([
      { num: 10, text: 'const alpha = 1' },
      { num: 11, text: 'const beta = 2' },
    ])
    const [outputPreview, setOutputPreview] = createSignal(false)
    const [paused, setPaused] = createSignal(false)
    const [selecting, setSelecting] = createSignal(false)

    const { container } = render(() => (
      <ReadResultView
        lines={lines()}
        filePath="example.ts"
        outputPreview={outputPreview()}
        context={{
          syntaxHighlightingPaused: paused,
          textSelectionActive: selecting,
        }}
      />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    const host = container.querySelector<HTMLElement>('diffs-container')!
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('2ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['10', '11'])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['10', '11'])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(0)

    // Hold under active text selection and mutate lines + outputPreview.
    setSelecting(true)
    setLines([
      { num: 100, text: 'const gamma = 3' },
      { num: null, text: '…' },
    ])
    setOutputPreview(true)
    await settleWorkerReplies()

    expect(composedTextContent(container)).toContain('const alpha = 1')
    expect(composedTextContent(container)).not.toContain('const gamma = 3')
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('2ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['10', '11'])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['10', '11'])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(0)

    // Releasing selection flushes both the deferred file render and metadata reconciliation.
    setSelecting(false)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(composedTextContent(container)).toContain('const gamma = 3')
    })
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('3ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['100', null])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['100', ''])
    expect(queryAllComposed(container, '[data-line]').map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true])
    expect(queryAllComposed(container, '[data-column-number]').map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true])
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(2)

    // Hold under both paused and selecting; releasing only paused must keep the hold intact.
    setPaused(true)
    setSelecting(true)
    setLines([
      { num: 1000, text: 'const gamma = 3' },
      { num: 1001, text: '…' },
    ])
    setOutputPreview(false)
    await settleWorkerReplies()

    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('3ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['100', null])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['100', ''])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(2)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(2)

    setPaused(false)
    await settleWorkerReplies()

    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('3ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['100', null])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['100', ''])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(2)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(2)

    // Releasing the remaining hold reconciles the metadata-only change.
    setSelecting(false)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1000', '1001'])
    })
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('4ch')
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['1000', '1001'])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(0)

    // Hold under paused alone (selecting is false) and mutate metadata.
    setPaused(true)
    setLines([
      { num: 10000, text: 'const gamma = 3' },
      { num: null, text: '…' },
    ])
    setOutputPreview(true)
    await settleWorkerReplies()

    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('4ch')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1000', '1001'])
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['1000', '1001'])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(0)

    setPaused(false)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['10000', null])
    })
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('5ch')
    expect(queryAllComposed(container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['10000', ''])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(2)
    expect(queryAllComposed(container, '[data-tool-output-preview]')).toHaveLength(2)
  })

  it('keeps exact row counts and line metadata for CRLF lines and embedded carriage returns or newlines', async () => {
    const crlf = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const a = 1\r' },
          { num: 2, text: 'const b = 2\r' },
        ]}
        filePath="windows.ts"
        outputPreview
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(crlf.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(queryAllComposed(crlf.container, '[data-line]')).toHaveLength(2)
    expect(queryAllComposed(crlf.container, '[data-column-number]')).toHaveLength(2)
    expect(queryAllComposed(crlf.container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1', '2'])
    expect(queryAllComposed(crlf.container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['1', '2'])
    expect(queryAllComposed(crlf.container, '[data-tool-output-preview]')).toHaveLength(2)
    crlf.unmount()

    const embedded = render(() => (
      <ReadResultView
        lines={[
          { num: 10, text: '10%\r50%' },
          { num: null, text: '…\r' },
          { num: 20, text: 'part1\npart2' },
        ]}
        filePath="progress.log"
        outputPreview
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(embedded.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(queryAllComposed(embedded.container, '[data-line]')).toHaveLength(3)
    expect(queryAllComposed(embedded.container, '[data-column-number]')).toHaveLength(3)
    expect(queryAllComposed(embedded.container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['10', null, '20'])
    expect(queryAllComposed(embedded.container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['10', '', '20'])
    expect(queryAllComposed(embedded.container, '[data-line]').map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false])
    expect(queryAllComposed(embedded.container, '[data-column-number]').map(el => el.hasAttribute('data-elision-row'))).toEqual([false, true, false])
    expect(queryAllComposed(embedded.container, '[data-tool-output-preview]')).toHaveLength(3)
    embedded.unmount()

    const singleBlankCr = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: '\r' },
        ]}
        filePath="blank.ts"
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(singleBlankCr.container, '[data-line]')).toHaveLength(1)
    })
    expect(queryAllComposed(singleBlankCr.container, '[data-column-number]')).toHaveLength(1)
    expect(queryComposed(singleBlankCr.container, '[data-line]')?.getAttribute('data-line-num')).toBe('1')
    singleBlankCr.unmount()

    const plainCrlf = render(() => (
      <ReadResultView
        lines={[
          { num: 5, text: 'first line\r' },
          { num: 6, text: 'second\rline\r' },
        ]}
        filePath="notes.txt"
        outputPreview
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(plainCrlf.container, '[data-line]')).toHaveLength(2)
    })
    expect(queryAllComposed(plainCrlf.container, '[data-column-number]')).toHaveLength(2)
    expect(queryAllComposed(plainCrlf.container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['5', '6'])
    expect(queryAllComposed(plainCrlf.container, '[data-tool-output-preview]')).toHaveLength(2)
    plainCrlf.unmount()

    const trailingBlankCrlf = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const a = 1\r' },
          { num: 2, text: '\r' },
        ]}
        filePath="trailing-blank.ts"
        outputPreview
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(trailingBlankCrlf.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(queryAllComposed(trailingBlankCrlf.container, '[data-line]')).toHaveLength(2)
    expect(queryAllComposed(trailingBlankCrlf.container, '[data-column-number]')).toHaveLength(2)
    expect(queryAllComposed(trailingBlankCrlf.container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1', '2'])
    expect(queryAllComposed(trailingBlankCrlf.container, '[data-tool-output-preview]')).toHaveLength(2)
    trailingBlankCrlf.unmount()
  })

  it('sizes the gutter to one column when no row has a number', async () => {
    const premeasured = render(() => (
      <ReadResultView
        lines={[
          { num: null, text: '…' },
          { num: null, text: '…' },
        ]}
        context={{ premeasureMode: true }}
      />
    ))
    const { grid: plainGrid, contents: plainContents } = queryPlainReadGrid(premeasured.container)
    expect(plainGrid.style.getPropertyValue('--diffs-min-number-column-width')).toBe('1ch')
    expect(plainContents.map(el => el.dataset.lineNum ?? null)).toEqual([null, null])
    expect(plainContents.map(el => el.hasAttribute('data-elision-row'))).toEqual([true, true])
    premeasured.unmount()

    const mounted = render(() => (
      <ReadResultView
        lines={[
          { num: null, text: '…' },
          { num: null, text: '…' },
        ]}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(mounted.container, '[data-line]')).toHaveLength(2)
    })
    const host = mounted.container.querySelector<HTMLElement>('diffs-container')!
    expect(host.style.getPropertyValue('--diffs-min-number-column-width')).toBe('1ch')
    expect(queryAllComposed(mounted.container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual([null, null])
    expect(queryAllComposed(mounted.container, '[data-column-number] [data-line-number-content]').map(el => el.textContent)).toEqual(['', ''])
    mounted.unmount()
  })

  it('keeps a final short line that fits the remaining character budget', async () => {
    const fullLineCount = Math.floor((EXPANDED_TEXT_DISPLAY_CHAR_LIMIT - 2) / (TEXT_DISPLAY_LINE_CHAR_LIMIT + 1))
    const usedByFullLines = fullLineCount * (TEXT_DISPLAY_LINE_CHAR_LIMIT + 1) - 1
    // Leave exact budget for one separator + penultimate line + one separator + final 1-char line.
    const penultimateLength = EXPANDED_TEXT_DISPLAY_CHAR_LIMIT - usedByFullLines - 3
    const lines = [
      ...Array.from({ length: fullLineCount }, (_, index) => ({
        num: index + 1,
        text: 'x'.repeat(TEXT_DISPLAY_LINE_CHAR_LIMIT),
      })),
      {
        num: fullLineCount + 1,
        text: 'y'.repeat(penultimateLength),
      },
      { num: fullLineCount + 2, text: 'z' },
    ]
    const { container } = render(() => <ReadResultView lines={lines} />)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(container, '[data-line-num]')).toHaveLength(lines.length)
    })
    expect(composedTextContent(container)).toContain('z')
  })

  it('stays in PlainReadBody with data-gutter attributes when Worker is unavailable', () => {
    vi.stubGlobal('Worker', undefined)
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 4, text: 'const x = 1' },
          { num: 5, text: 'const y = 2' },
        ]}
        filePath="example.ts"
      />
    ))

    expect(container.querySelector('diffs-container')).toBeNull()
    expect(Array.from(container.querySelectorAll('[data-gutter]')).map(el => el.textContent)).toEqual(['4', '5'])
    expect(container.textContent).toContain('const x = 1')
  })

  it('does not overwrite displayed Shadow DOM gutter numbers while a replacement file is still highlighting', async () => {
    const [lines, setLines] = createSignal<NumberedFileLine[]>([
      { num: 1, text: 'const first = 1' },
      { num: 2, text: 'const second = 2' },
    ])
    const { container } = render(() => <ReadResultView lines={lines()} filePath="example.ts" outputPreview />)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1', '2'])

    const held = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    setLines([
      { num: 90, text: 'const replacedA = 90' },
      { num: null, text: '…' },
      { num: 99, text: 'const replacedB = 99' },
    ])
    await Promise.resolve()

    // While the replacement file's worker highlight is in flight, Pierre still
    // displays the first file's code rows, so their line numbers must remain 1..2.
    expect(composedTextContent(container)).toContain('const first = 1')
    expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['1', '2'])
    expect(queryAllComposed(container, '[data-elision-row]')).toHaveLength(0)

    await held.release()
    await settleWorkerReplies()
    await waitFor(() => {
      expect(composedTextContent(container)).toContain('const replacedB = 99')
      expect(queryAllComposed(container, '[data-line]').map(el => el.getAttribute('data-line-num'))).toEqual(['90', null, '99'])
    })
  })

  it('strips ANSI escapes from `.log` files in PlainReadBody fallback and overlong Pierre lines', async () => {
    const esc = String.fromCharCode(27)
    const plain = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: `${esc}[31merror line${esc}[0m` },
        ]}
        filePath="run.log"
        context={{ premeasureMode: true }}
      />
    ))
    expect(plain.container.textContent).toContain('error line')
    expect(plain.container.textContent).not.toContain(esc)
    plain.unmount()

    // Overlong `.log` line exceeds Pierre's 1,000-char tokenizeMaxLineLength;
    // `@pierre/highlights` still strips ANSI escapes rather than displaying raw CSI codes.
    const bigLine = `${esc}[32m${'ok '.repeat(25_000)}${esc}[0m`
    const oversized = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: bigLine },
        ]}
        filePath="huge.log"
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(oversized.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
      expect(queryAllComposed(oversized.container, '[data-line]')).toHaveLength(1)
    })
    expect(composedTextContent(oversized.container)).toContain('ok ok')
    expect(composedTextContent(oversized.container)).not.toContain(esc)
    oversized.unmount()
  })

  it('keeps PlainReadBody mounted in-flow while PierreReadBody waits for initial paint', async () => {
    const paints = holdPierrePostRender()
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const coldPool = 1' },
          { num: 2, text: 'const secondLine = 2' },
        ]}
        filePath="cold.ts"
      />
    ))
    await settleWorkerReplies()

    const host = container.querySelector<HTMLElement>('diffs-container')
    expect(host).not.toBeNull()
    expect(paints.pending()).toBeGreaterThanOrEqual(1)
    // Before Pierre's first onPostRender settles, the host stays hidden off-flow
    // while PlainReadBody holds the exact box dimensions and text in-flow.
    expect(host!.getAttribute('aria-hidden')).toBe('true')
    expect(host!.className).not.toBe('')
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(2)
    expect(container.querySelector('[data-line-num="1"]')?.textContent).toBe('const coldPool = 1')

    paints.release()
    await waitFor(() => {
      expect(host!.hasAttribute('aria-hidden')).toBe(false)
      expect(host!.className).toBe('')
      expect(container.querySelectorAll('[data-gutter]')).toHaveLength(0)
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(composedTextContent(container)).toContain('const coldPool = 1')
  })

  it('sanitizes line breaks, preserves empty-line height placeholder, stamps outputPreview, and cuts overlong lines in PlainReadBody', () => {
    const longLine = 'a'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 40)
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'part1\r\npart2' },
          { num: 2, text: '' },
          { num: null, text: '' },
          { num: 4, text: longLine },
        ]}
        filePath="edge.ts"
        outputPreview
        context={{ premeasureMode: true }}
      />
    ))

    const { contents } = queryPlainReadGrid(container)
    expect(contents).toHaveLength(4)
    expect(contents[0]!.textContent).toBe('part1part2')
    expect(contents[1]!.textContent).toBe('\n')
    expect(contents[2]!.textContent).toBe('\n')
    expect(contents[2]!.hasAttribute('data-elision-row')).toBe(true)
    expect(contents[3]!.textContent).toBe('a'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH))
    expect(contents[3]!.querySelector('[aria-hidden="true"]')).not.toBeNull()
    expect(container.querySelectorAll('[data-tool-output-preview]')).toHaveLength(4)
    expect(container.querySelectorAll('[data-gutter][data-tool-output-preview]')).toHaveLength(0)
  })

  it('resets pre-paint state when lines clear and repopulate so PlainReadBody holds layout until the next paint', async () => {
    const [lines, setLines] = createSignal<NumberedFileLine[]>([
      { num: 1, text: 'const first = 1' },
    ])
    const { container } = render(() => <ReadResultView lines={lines()} filePath="reenter.ts" />)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(0)

    // Clearing lines tears down Pierre; repopulating while the next paint is held
    // must keep PlainReadBody in-flow and the new host hidden until onPostRender fires.
    setLines([])
    expect(container.querySelector('diffs-container')).toBeNull()

    const paints = holdPierrePostRender()
    setLines([
      { num: 10, text: 'const second = 2' },
    ])
    await settleWorkerReplies()

    const remountedHost = container.querySelector<HTMLElement>('diffs-container')!
    expect(remountedHost).not.toBeNull()
    expect(remountedHost.getAttribute('aria-hidden')).toBe('true')
    expect(container.querySelector('[data-line-num="10"]')?.textContent).toBe('const second = 2')

    paints.release()
    await waitFor(() => {
      expect(remountedHost.hasAttribute('aria-hidden')).toBe(false)
      expect(container.querySelectorAll('[data-gutter]')).toHaveLength(0)
    })
  })

  it('updates PlainReadBody ANSI stripping reactively when filePath changes without replacing line objects', () => {
    const esc = String.fromCharCode(27)
    const sharedLines: NumberedFileLine[] = [
      { num: 1, text: `${esc}[31mcolored${esc}[0m` },
    ]
    const [filePath, setFilePath] = createSignal('notes.txt')
    const { container } = render(() => (
      <ReadResultView lines={sharedLines} filePath={filePath()} context={{ premeasureMode: true }} />
    ))
    expect(container.textContent).toContain(`${esc}[31m`)

    setFilePath('notes.log')
    expect(container.textContent).toContain('colored')
    expect(container.textContent).not.toContain(esc)
  })

  it('matches Pierre raw-length ANSI cutting in premeasureMode and leaves long lines untruncated when Pierre is permanently unavailable', () => {
    const esc = String.fromCharCode(27)
    const rawOverVisibleUnder = `${esc}[31m${'a'.repeat(10)}${esc}[0m`.repeat(70)
    const premeasured = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: rawOverVisibleUnder },
        ]}
        filePath="run.log"
        context={{ premeasureMode: true }}
      />
    ))
    expect(premeasured.container.querySelector('[aria-hidden="true"]')).not.toBeNull()
    premeasured.unmount()

    _setHighlightsWasmAvailableForTest(false)
    const longLine = `HEAD_${'b'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 200)}_TAIL`
    const fallback = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: longLine },
        ]}
        filePath="long.ts"
      />
    ))
    expect(fallback.container.textContent).toContain('_TAIL')
    expect(fallback.container.querySelector('[aria-hidden="true"]')).toBeNull()
    fallback.unmount()
  })

  it('keeps PlainReadBody in-flow for ANSI files with escapes until Pierre finishes highlighting', async () => {
    const esc = String.fromCharCode(27)
    // Warm up pool so plain-AST paints immediately while worker highlight is held.
    const warmup = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const warm = 1' },
        ]}
        filePath="warm.ts"
      />
    ))
    await settleWorkerReplies()
    warmup.unmount()

    const held = holdWorkerReplies('lib/pierreDiffsWorker.ts')
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: `${esc}[31malert${esc}[0m` },
        ]}
        filePath="server.log"
      />
    ))

    await waitFor(() => {
      expect(container.querySelector('diffs-container')).not.toBeNull()
    })
    const host = container.querySelector<HTMLElement>('diffs-container')!
    // While worker highlight is pending, Pierre's plain-AST contains raw ESC bytes;
    // keep the host hidden off-flow and PlainReadBody visible with stripped text.
    expect(host.getAttribute('aria-hidden')).toBe('true')
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(1)
    expect(container.textContent).not.toContain(esc)

    await held.release()
    await settleWorkerReplies()
    await waitFor(() => {
      expect(host.hasAttribute('aria-hidden')).toBe(false)
      expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
    })
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(0)
  })

  it('defers pre-paint reveal while selecting or paused and re-holds Pierre after clear and repopulate', async () => {
    const paints = holdPierrePostRender()
    const [selecting, setSelecting] = createSignal(false)
    const [paused, setPaused] = createSignal(false)
    const [lines, setLines] = createSignal<NumberedFileLine[]>([
      { num: 1, text: 'const selectable = 1' },
    ])
    const { container } = render(() => (
      <ReadResultView
        lines={lines()}
        filePath="select.ts"
        context={{ textSelectionActive: selecting, syntaxHighlightingPaused: paused }}
      />
    ))
    await settleWorkerReplies()

    const host = container.querySelector<HTMLElement>('diffs-container')!
    expect(host.getAttribute('aria-hidden')).toBe('true')
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(1)

    // User starts selecting in PlainReadBody before Pierre's first paint finishes.
    setSelecting(true)
    paints.release()
    await Promise.resolve()

    // PlainReadBody must remain mounted and host must remain hidden while selecting.
    expect(host.getAttribute('aria-hidden')).toBe('true')
    expect(container.querySelectorAll('[data-gutter]')).toHaveLength(1)

    // Releasing selection unmasks the already-painted Pierre host.
    setSelecting(false)
    await waitFor(() => {
      expect(host.hasAttribute('aria-hidden')).toBe(false)
      expect(container.querySelectorAll('[data-gutter]')).toHaveLength(0)
    })

    // Clearing lines and repopulating while paused must keep Pierre unmounted.
    setLines([])
    setPaused(true)
    setLines([
      { num: 2, text: 'const pausedAgain = 2' },
    ])
    await settleWorkerReplies()
    expect(container.querySelector('diffs-container')).toBeNull()
    expect(container.textContent).toContain('const pausedAgain = 2')
  })

  it('quotes and serializes PlainReadBody lines without doubling newlines and resolves gutter/row boundaries in the selection excerpt', () => {
    const { container } = render(() => (
      <ReadResultView
        lines={[
          { num: 10, text: 'alpha' },
          { num: 11, text: '' },
          { num: 12, text: 'beta' },
        ]}
        filePath="quote.ts"
        context={{ premeasureMode: true }}
      />
    ))

    const range = document.createRange()
    range.selectNodeContents(container)
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)

    expect(formatSelectionExcerpt(extractSelectionExcerpt(sel, container), false)).toBe('From @quote.ts (Line 10-12):\n\n```\nalpha\n\nbeta\n```')
    expect(serializePierreNodeText(container)).toBe('alpha\n\nbeta')

    // Selection starting inside gutter of line 10 and ending at (row 12, offset 1) between gutter and content.
    const gutters = container.querySelectorAll('[data-gutter]')
    const rows = Array.from(gutters, g => g.parentElement!)
    const boundaryRange = document.createRange()
    boundaryRange.setStart(gutters[0]!, 0)
    boundaryRange.setEnd(rows[2]!, 1)
    sel.removeAllRanges()
    sel.addRange(boundaryRange)
    expect(extractSelectionExcerpt(sel, container)[0]?.source?.lines).toEqual({ startLine: 10, endLine: 12 })
    sel.removeAllRanges()
  })

  it('skips mounting PlainReadBody on a warm Pierre mount and keeps long lines intact when Worker is unavailable', async () => {
    // Warm up the worker pool and synchronously paint Pierre.
    const warmup = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: 'const warm = 1' },
        ]}
        filePath="warm.ts"
      />
    ))
    await settleWorkerReplies()
    warmup.unmount()

    let sawPlainGrid = false
    const observer = new MutationObserver((records) => {
      for (const r of records) {
        for (const node of r.addedNodes) {
          if (node instanceof Element && (node.matches('[data-plain-read-grid]') || node.querySelector('[data-plain-read-grid]') !== null))
            sawPlainGrid = true
        }
      }
    })
    const hostRoot = document.createElement('div')
    document.body.appendChild(hostRoot)
    observer.observe(hostRoot, { childList: true, subtree: true })
    try {
      const warmView = render(() => (
        <ReadResultView
          lines={[
            { num: 1, text: 'const alreadyWarm = true' },
          ]}
          filePath="warm2.ts"
        />
      ), { container: hostRoot })
      await settleWorkerReplies()
      await waitFor(() => {
        expect(warmView.container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
      })
      expect(sawPlainGrid).toBe(false)
      expect(warmView.container.querySelector('[data-plain-read-grid]')).toBeNull()
      warmView.unmount()
    }
    finally {
      observer.disconnect()
      hostRoot.remove()
    }

    // When Web Workers are unavailable, Pierre cannot run so long lines must stay untruncated.
    vi.stubGlobal('Worker', undefined)
    const longLine = `HEAD_${'w'.repeat(PIERRE_TOKENIZE_MAX_LINE_LENGTH + 150)}_TAIL`
    const noWorker = render(() => (
      <ReadResultView
        lines={[
          { num: 1, text: longLine },
        ]}
        filePath="noworker.ts"
      />
    ))
    expect(noWorker.container.querySelector('diffs-container')).toBeNull()
    expect(noWorker.container.querySelector('[data-line-num="1"]')?.textContent).toBe(longLine)
    expect(noWorker.container.querySelector('[aria-hidden="true"]')).toBeNull()
    noWorker.unmount()
  })

  describe('line selection and scroll', () => {
    it('marks programmatic selectedLines in Plain and Pierre including past line 1,000', async () => {
      const lines = Array.from({ length: 2_500 }, (_, index) => ({
        num: index + 1,
        text: `const line_${index + 1} = ${index + 1}`,
      }))
      const [selected, setSelected] = createSignal<LineRange | null>({ startLine: 1500, endLine: 1505 })

      // Plain fallback (Worker unavailable).
      vi.stubGlobal('Worker', undefined)
      const plainView = render(() => (
        <ReadResultView
          lines={lines}
          filePath="big.ts"
          selectedLines={selected()}
        />
      ))
      const plainSelected = plainView.container.querySelectorAll('[data-plain-line][data-selected-line]')
      expect(plainSelected).toHaveLength(6)
      expect(plainSelected[0]?.getAttribute('data-line-num')).toBe('1500')
      expect(plainSelected[5]?.getAttribute('data-line-num')).toBe('1505')
      expect(plainView.container.querySelectorAll('[data-gutter][data-selected-line]')).toHaveLength(6)
      setSelected(null)
      expect(plainView.container.querySelectorAll('[data-selected-line]')).toHaveLength(0)
      plainView.unmount()
      vi.unstubAllGlobals()

      // Pierre Shadow DOM.
      setSelected({ startLine: 3, endLine: 5 })
      const smallLines = lines.slice(0, 10)
      const pierreView = render(() => (
        <ReadResultView
          lines={smallLines}
          filePath="small.ts"
          selectedLines={selected()}
        />
      ))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(queryAllComposed(pierreView.container, '[data-line][data-selected-line]')).toHaveLength(3)
      })
      expect(queryAllComposed(pierreView.container, '[data-column-number][data-selected-line]')).toHaveLength(3)
      setSelected(null)
      await waitFor(() => {
        expect(queryAllComposed(pierreView.container, '[data-line][data-selected-line]')).toHaveLength(0)
      })
      pierreView.unmount()
    })

    it('handles gutter click, Shift+click range extension, re-click clear, and dynamic anchorRect surviving Plain -> Pierre swap', async () => {
      const paints = holdPierrePostRender()
      const lines = [
        { num: 1, text: 'line one' },
        { num: 2, text: 'line two' },
        { num: 3, text: 'line three' },
        { num: 4, text: 'line four' },
      ]
      const [selected, setSelected] = createSignal<LineRange | null>(null)
      let latestAnchorRect: (() => DOMRect | null) | undefined
      const onUserSelectLines = vi.fn((range: LineRange | null, anchorRect: () => DOMRect | null) => {
        setSelected(range)
        latestAnchorRect = anchorRect
      })

      const view = render(() => (
        <ReadResultView
          lines={lines}
          filePath="demo.ts"
          selectableLines={true}
          selectedLines={selected()}
          onUserSelectLines={onUserSelectLines}
        />
      ))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(view.container.querySelector('[data-plain-read-grid][data-selectable-gutter]')).not.toBeNull()
        expect(view.container.querySelectorAll('[data-gutter]')).toHaveLength(4)
      })

      // The toolbar anchors at the line number where the gesture ended. The box of the whole line ends
      // at the right edge of the view, far from the pointer.
      const gutters = view.container.querySelectorAll<HTMLElement>('[data-gutter]')
      gutters[1]!.getBoundingClientRect = () => new DOMRect(10, 40, 24, 20)
      gutters[3]!.getBoundingClientRect = () => new DOMRect(10, 80, 24, 20)
      const plainLine4 = view.container.querySelector<HTMLElement>('[data-plain-line][data-line-num="4"]')!
      plainLine4.getBoundingClientRect = () => new DOMRect(10, 80, 200, 20)

      // Click line 2.
      fireEvent.click(gutters[1]!)
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 2, endLine: 2 }, expect.any(Function))
      expect(latestAnchorRect?.()).toMatchObject({ top: 40, right: 34 })
      expect(window.getSelection()?.isCollapsed ?? true).toBe(true)

      // Shift+click line 4 extends range to 2..4.
      fireEvent.click(gutters[3]!, { shiftKey: true })
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 2, endLine: 4 }, expect.any(Function))
      expect(latestAnchorRect?.()).toMatchObject({ top: 80, right: 34 })

      // Shift+click line 2 shrinks the range to 2..2 from the anchor, and anchors at the clicked line.
      fireEvent.click(gutters[3]!)
      fireEvent.click(gutters[1]!, { shiftKey: true })
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 2, endLine: 4 }, expect.any(Function))
      expect(latestAnchorRect?.()?.top).toBe(40)

      // Release Pierre postRender so Plain swaps out for Shadow DOM Pierre; dynamic anchorRect stays live.
      fireEvent.click(gutters[1]!)
      fireEvent.click(gutters[3]!, { shiftKey: true })
      paints.release()
      await settleWorkerReplies()
      await waitFor(() => {
        expect(view.container.querySelector('[data-plain-read-grid]')).toBeNull()
        expect(queryComposed(view.container, '[data-line][data-line-num="4"]')).not.toBeNull()
      })
      const pierreLine4 = queryComposed(view.container, '[data-line][data-line-num="4"]') as HTMLElement
      pierreLine4.getBoundingClientRect = () => new DOMRect(12, 92, 220, 20)
      const pierreGutter4 = queryComposed(view.container, '[data-column-number="4"]') as HTMLElement | null
      if (pierreGutter4)
        pierreGutter4.getBoundingClientRect = () => new DOMRect(12, 92, 24, 20)
      expect(latestAnchorRect?.()?.top).toBe(92)

      // Re-click sole selected line in Plain clears to null.
      view.unmount()
      vi.stubGlobal('Worker', undefined)
      setSelected(null)
      const plainOnly = render(() => (
        <ReadResultView
          lines={lines}
          filePath="demo.ts"
          selectableLines={true}
          selectedLines={selected()}
          onUserSelectLines={onUserSelectLines}
        />
      ))
      const plainGutters = plainOnly.container.querySelectorAll<HTMLElement>('[data-gutter]')
      fireEvent.click(plainGutters[0]!)
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 1, endLine: 1 }, expect.any(Function))
      fireEvent.click(plainGutters[0]!)
      expect(onUserSelectLines).toHaveBeenLastCalledWith(null, expect.any(Function))

      // Clearing selection externally resets plainAnchorLine so a subsequent Shift+click does not span from the old anchor.
      fireEvent.click(plainGutters[0]!)
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 1, endLine: 1 }, expect.any(Function))
      setSelected(null)
      fireEvent.click(plainGutters[3]!, { shiftKey: true })
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 4, endLine: 4 }, expect.any(Function))
      plainOnly.unmount()
    })

    it('normalizes Pierre row selections (reversed, non-positive, null) and maps offset/elided line numbers accurately', () => {
      const slice: NumberedFileLine[] = [
        { num: 50, text: 'a' },
        { num: null, text: '…' },
        { num: 60, text: 'b' },
        { num: 61, text: 'c' },
      ]
      expect(normalizePierreLineSelection(slice, null)).toBeNull()
      expect(normalizePierreLineSelection(slice, { start: 0, end: 2 })).toBeNull()
      expect(normalizePierreLineSelection(slice, { start: 2, end: 2 })).toBeNull()
      expect(normalizePierreLineSelection(slice, { start: 4, end: 1 })).toEqual({ startLine: 50, endLine: 61 })
      expect(normalizePierreLineSelection(slice, { start: 3, end: 4 })).toEqual({ startLine: 60, endLine: 61 })
      expect(mapLineRangeToPierreRows(slice, { startLine: 60, endLine: 61 })).toEqual({ start: 3, end: 4 })
      expect(mapLineRangeToPierreRows(slice, { startLine: 50, endLine: 60 })).toEqual({ start: 1, end: 3 })
      expect(mapLineRangeToPierreRows(slice, { startLine: 99, endLine: 100 })).toBeNull()
    })

    it('scrolls on ready-WASM initial mount, invokes onProgrammaticScroll, and preserves Plain -> Pierre reveal re-scroll unless user scrolled away', async () => {
      await ensureHighlightsWasm()
      await ensurePierreSurfaceLoaded()
      const lines = Array.from({ length: 30 }, (_, index) => ({
        num: index + 1,
        text: `const row_${index + 1} = ${index + 1}`,
      }))

      const scroller = document.createElement('div')
      scroller.style.overflowY = 'auto'
      Object.defineProperty(scroller, 'scrollHeight', { value: 2000, configurable: true })
      Object.defineProperty(scroller, 'clientHeight', { value: 300, configurable: true })
      scroller.getBoundingClientRect = () => new DOMRect(0, 0, 400, 300)
      document.body.appendChild(scroller)

      const onProgrammaticScroll = vi.fn()
      try {
        // 1. Ready-WASM initial mount: Pierre paints synchronously & scrolls once revealed.
        const view1 = render(() => (
          <ReadResultView
            lines={lines}
            filePath="ready.ts"
            scrollToLine={{ line: 10, nonce: 1 }}
            scrollClearancePx={40}
            onProgrammaticScroll={onProgrammaticScroll}
          />
        ), { container: scroller })
        await settleWorkerReplies()
        await waitFor(() => {
          expect(queryComposed(view1.container, '[data-line][data-line-num="10"]')).not.toBeNull()
        })
        expect(onProgrammaticScroll).toHaveBeenCalled()
        view1.unmount()

        // 2. Plain -> Pierre reveal handoff survives a programmatic scroll event at afterTop.
        const paints2 = holdPierrePostRender()
        const [scrollReq, setScrollReq] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
        const view2 = render(() => (
          <ReadResultView
            lines={lines}
            filePath="handoff.ts"
            scrollToLine={scrollReq()}
            scrollClearancePx={40}
            onProgrammaticScroll={onProgrammaticScroll}
          />
        ), { container: scroller })
        await settleWorkerReplies()
        await waitFor(() => {
          expect(view2.container.querySelector('[data-plain-line][data-line-num="10"]')).not.toBeNull()
        })
        const plain10 = view2.container.querySelector<HTMLElement>('[data-plain-line][data-line-num="10"]')!
        plain10.getBoundingClientRect = () => new DOMRect(0, 500, 400, 20)
        onProgrammaticScroll.mockClear()
        scroller.scrollTop = 0

        // Defer rAF to match real browser ordering (programmatic `scroll` fires before the next rAF callback).
        const pendingRafs = new Map<number, FrameRequestCallback>()
        let nextRafId = 1
        const rafSpy = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
          const id = nextRafId++
          pendingRafs.set(id, cb)
          return id
        })
        const cancelRafSpy = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation((id) => {
          pendingRafs.delete(id)
        })
        try {
          setScrollReq({ line: 10, nonce: 2 })
          expect(onProgrammaticScroll).toHaveBeenCalledTimes(1)
          expect(scroller.scrollTop).toBe(460)

          // Browser fires async programmatic scroll event at afterTop (460): must NOT count as user scroll.
          scroller.dispatchEvent(new Event('scroll'))
          pendingRafs.forEach(cb => cb(16))
          pendingRafs.clear()
        }
        finally {
          rafSpy.mockRestore()
          cancelRafSpy.mockRestore()
        }

        // Release Pierre: reveals and re-scrolls once on Pierre Shadow DOM element.
        paints2.release()
        await settleWorkerReplies()
        await waitFor(() => {
          expect(view2.container.querySelector('[data-plain-read-grid]')).toBeNull()
          expect(onProgrammaticScroll).toHaveBeenCalledTimes(2)
        })
        view2.unmount()

        // 3. If user scrolls elsewhere before Pierre reveals, reveal must NOT overwrite user scroll.
        const paints3 = holdPierrePostRender()
        const [scrollReq3, setScrollReq3] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
        const view3 = render(() => (
          <ReadResultView
            lines={lines}
            filePath="user-scrolled.ts"
            scrollToLine={scrollReq3()}
            scrollClearancePx={40}
            onProgrammaticScroll={onProgrammaticScroll}
          />
        ), { container: scroller })
        await settleWorkerReplies()
        await waitFor(() => {
          expect(view3.container.querySelector('[data-plain-line][data-line-num="10"]')).not.toBeNull()
        })
        const plain10b = view3.container.querySelector<HTMLElement>('[data-plain-line][data-line-num="10"]')!
        plain10b.getBoundingClientRect = () => new DOMRect(0, 500, 400, 20)
        scroller.scrollTop = 0
        onProgrammaticScroll.mockClear()

        setScrollReq3({ line: 10, nonce: 3 })
        expect(scroller.scrollTop).toBe(460)
        // User scrolls manually to 120.
        scroller.scrollTop = 120
        scroller.dispatchEvent(new Event('scroll'))

        paints3.release()
        await settleWorkerReplies()
        await waitFor(() => {
          expect(view3.container.querySelector('[data-plain-read-grid]')).toBeNull()
        })
        expect(scroller.scrollTop).toBe(120)
        expect(onProgrammaticScroll).toHaveBeenCalledTimes(1)
        view3.unmount()
      }
      finally {
        scroller.remove()
      }
    })

    it('stamps and clears data-gutter-line-num on non-1-based windows 45380..45440 and elision rows and anchors resolveGutterElement', async () => {
      await ensureHighlightsWasm()
      await ensurePierreSurfaceLoaded()
      const windowLines: NumberedFileLine[] = Array.from({ length: 61 }, (_, i) => ({
        num: 45_380 + i,
        text: `const line_${45_380 + i} = ${i}`,
      }))
      const [lines, setLines] = createSignal<NumberedFileLine[]>(windowLines)
      const [selected, setSelected] = createSignal<LineRange | null>(null)
      let latestAnchorRect: (() => DOMRect | null) | undefined
      const onUserSelectLines = vi.fn((range: LineRange | null, anchorRect: () => DOMRect | null) => {
        setSelected(range)
        latestAnchorRect = anchorRect
      })

      const paints = holdPierrePostRender()
      const view = render(() => (
        <ReadResultView
          lines={lines()}
          filePath="retry_large.ts"
          selectableLines={true}
          selectedLines={selected()}
          onUserSelectLines={onUserSelectLines}
        />
      ))
      await settleWorkerReplies()

      // Plain gutter cells stamp data-gutter-line-num on non-1-based lines 45380..45440.
      const plainGutter45400 = view.container.querySelector<HTMLElement>('[data-gutter][data-gutter-line-num="45400"]')!
      expect(plainGutter45400).not.toBeNull()
      plainGutter45400.getBoundingClientRect = () => new DOMRect(10, 420, 48, 20)
      fireEvent.click(plainGutter45400)
      expect(onUserSelectLines).toHaveBeenLastCalledWith({ startLine: 45_400, endLine: 45_400 }, expect.any(Function))
      expect(latestAnchorRect?.()).toMatchObject({ left: 10, top: 420, width: 48, height: 20 })

      // Release Pierre: Shadow DOM [data-column-number] stamps data-gutter-line-num for 45380..45440
      // and resolveGutterElement resolves the exact Shadow DOM gutter cell for line 45400.
      paints.release()
      await settleWorkerReplies()
      await waitFor(() => {
        expect(view.container.querySelector('[data-plain-read-grid]')).toBeNull()
        expect(queryComposed(view.container, '[data-column-number][data-gutter-line-num="45400"]')).not.toBeNull()
      })
      const shadowGutters = queryAllComposed(view.container, '[data-column-number]')
      expect(shadowGutters).toHaveLength(61)
      expect(shadowGutters[0]!.getAttribute('data-gutter-line-num')).toBe('45380')
      expect(shadowGutters.at(-1)!.getAttribute('data-gutter-line-num')).toBe('45440')

      const shadowGutter45400 = queryComposed(view.container, '[data-column-number][data-gutter-line-num="45400"]') as HTMLElement
      shadowGutter45400.getBoundingClientRect = () => new DOMRect(16, 512, 52, 20)
      expect(latestAnchorRect?.()).toMatchObject({ left: 16, top: 512, width: 52, height: 20 })

      // Transition to a shorter slice containing an elision row (line.num === null) so recycled
      // Pierre DOM rows exercise both the line.num === null and line === undefined cleanup branches.
      setLines([
        { num: 45_399, text: 'const before = 1' },
        { num: null, text: '…' },
        { num: 45_410, text: 'const after = 2' },
      ])
      await settleWorkerReplies()
      await waitFor(() => {
        const updated = queryAllComposed(view.container, '[data-column-number]')
        expect(updated.map(el => el.getAttribute('data-gutter-line-num'))).toEqual(['45399', null, '45410'])
      })
      const updatedGutters = queryAllComposed(view.container, '[data-column-number]')
      expect(updatedGutters[1]!.hasAttribute('data-gutter-line-num')).toBe(false)
      expect(updatedGutters[1]!.hasAttribute('data-elision-row')).toBe(true)
      view.unmount()
    })
  })
})
