import type { WorkerRequest } from '@pierre/diffs/worker'
import type { NumberedFileLine } from '../model/readFileResult'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  _resetHighlightsWasmForTest,
  _setHighlightsWasmAvailableForTest,
  ensureHighlightsWasm,
} from '~/lib/highlightsEngine'
import { PIERRE_TOKENIZE_MAX_LINE_LENGTH } from '~/lib/pierreConstants'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { extractSelectionExcerpt, formatSelectionExcerpt } from '~/lib/quoteUtils'
import { serializePierreNodeText } from '~/lib/shadowDomSelection'
import { _resetSyntaxThemeForTests, setSyntaxTheme } from '~/lib/syntaxThemeStore'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { EXPANDED_TEXT_DISPLAY_CHAR_LIMIT, EXPANDED_TEXT_DISPLAY_LINE_LIMIT } from '../safeTextDisplay'
import { ReadResultView } from './ReadResultView'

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
    // EXPANDED_TEXT_DISPLAY_CHAR_LIMIT (64 KB), and well inside Pierre's defaults.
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
    const manyLines = Array.from({ length: EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 500 }, (_, index) => ({
      num: index + 1,
      text: `line ${index + 1}`,
    }))
    const rowsView = render(() => <ReadResultView lines={manyLines} />)
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryAllComposed(rowsView.container, '[data-line-num]').length).toBeGreaterThan(0)
    })
    expect(queryAllComposed(rowsView.container, '[data-line-num]').length).toBeLessThanOrEqual(EXPANDED_TEXT_DISPLAY_LINE_LIMIT)
    expect(rowsView.container.textContent).toContain('Display limited')
    expect(composedTextContent(rowsView.container)).not.toContain(`line ${manyLines.length}`)
    rowsView.unmount()

    const lineText = 'x'.repeat(100)
    const manyChars = Array.from({ length: 900 }, (_, index) => ({ num: index + 1, text: lineText }))
    const charsView = render(() => <ReadResultView lines={manyChars} />)
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(charsView.container, '[data-line-num]').length).toBeGreaterThan(0)
    })
    expect(composedTextContent(charsView.container).length).toBeLessThan(EXPANDED_TEXT_DISPLAY_CHAR_LIMIT + 5_000)
    expect(charsView.container.textContent).toContain('Display limited')
    expect(queryAllComposed(charsView.container, '[data-line-num]').length).toBeLessThan(manyChars.length)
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
    const lines = [
      ...Array.from({ length: 15 }, (_, index) => ({
        num: index + 1,
        text: 'x'.repeat(4_096),
      })),
      {
        num: 16,
        text: 'y'.repeat(4_025),
      },
      { num: 17, text: 'z' },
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
})
