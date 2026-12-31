import type { SearchStreamHandle, streamSearchCode } from '~/api/workerSearch'
import type { NumberedFileLine } from '~/components/chat/model/readFileResult'
import type { SearchStreamEvent } from '~/generated/proto/leapmux/v1/search_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bufferStreamHandle } from '~/api/streamBuffer'
import { workerArtifact, workerFile } from '~/api/workerRpc'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import {
  CodeHitTargetSchema,
  SearchDomain,
  SearchHitsBatchSchema,
  SearchHitSchema,
  SearchSourceLocatorSchema,
  SearchStreamEndSchema,
  SearchStreamEventSchema,
} from '~/generated/proto/leapmux/v1/search_pb'
import { ensureHighlightsWasm } from '~/lib/highlightsEngine'
import { ensurePierreSurfaceLoaded } from '~/lib/pierreSurfaceLoader'
import { SEARCH_HIGHLIGHT_NAME } from '~/lib/search/documentHighlights'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { queryComposed } from '~/test-support/shadowDomQueries'
import { previewResp } from '~/test-support/workerRpcMocks'
import { FileFindBar } from './FileFindBar'
import { FileViewer } from './FileViewer'
import { resolveDisplayedLineRange, TextFileView } from './TextFileView'
import '~/test-support/preloadPierreSurface'

const streamSearchCodeMock = vi.hoisted(() => vi.fn<typeof streamSearchCode>(async () => makeCodeStream([])))

vi.mock('~/api/workerSearch', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerSearch')>()
  return {
    ...actual,
    streamSearchCode: (...args: Parameters<typeof streamSearchCode>) => streamSearchCodeMock(...args),
  }
})

function makeCodeStream(hits: { line: number, startByte: bigint, endByte: bigint }[]): SearchStreamHandle {
  let msgCb: ((e: SearchStreamEvent) => void) | null = null
  let endCb: (() => void) | null = null
  const buffered = bufferStreamHandle<SearchStreamEvent>({
    onMessage: (cb) => { msgCb = cb },
    onEnd: (cb) => { endCb = cb },
    onError: () => {},
  })
  queueMicrotask(() => {
    msgCb?.(create(SearchStreamEventSchema, {
      event: {
        case: 'hits',
        value: create(SearchHitsBatchSchema, {
          hits: hits.map((h, i) => create(SearchHitSchema, {
            domain: SearchDomain.CODE,
            hitId: `code:${i}`,
            workerId: 'w1',
            locator: create(SearchSourceLocatorSchema, {
              line: h.line,
              startByte: h.startByte,
              endByte: h.endByte,
            }),
            target: {
              case: 'code',
              value: create(CodeHitTargetSchema, { absPath: '/repo/big.log', relPath: 'big.log' }),
            },
          })),
        }),
      },
    }))
    msgCb?.(create(SearchStreamEventSchema, {
      event: { case: 'end', value: create(SearchStreamEndSchema, { complete: true }) },
    }))
    endCb?.()
  })
  return {
    onEvent: buffered.onEvent,
    onEnd: buffered.onEnd,
    onError: buffered.onError,
    cancel: () => {},
  }
}

describe('FileFindBar', () => {
  it('scans loaded lines at 0 ms for non-truncated files and steps through matches', async () => {
    const onNavigate = vi.fn()
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-1"
        workerId="w1"
        filePath="/repo/app.ts"
        isTruncated={false}
        containerEl={() => undefined}
        initialQuery="retry"
        lines={[
          { num: 1, text: 'const retry = 1' },
          { num: 2, text: 'const other = 2' },
          { num: 3, text: 'return retry + 1' },
        ]}
        onNavigateMatch={onNavigate}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 2')
    })
    expect(onNavigate).toHaveBeenCalledWith(expect.objectContaining({ line: 1 }), 'retry', expect.any(Object), 'initial')

    fireEvent.click(getByTestId('file-find-next'))
    expect(getByTestId('file-find-count').textContent).toBe('2 / 2')
    expect(onNavigate).toHaveBeenLastCalledWith(expect.objectContaining({ line: 3 }), 'retry', expect.any(Object), 'step')
  })

  it('falls back to SearchCode streaming for truncated files >1 MiB and emits byte offsets', async () => {
    const onNavigate = vi.fn()
    const streamCodeFn = async () => makeCodeStream([{ line: 40000, startByte: 1_500_000n, endByte: 1_500_006n }])
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-2"
        workerId="w1"
        filePath="/repo/big.log"
        isTruncated={true}
        containerEl={() => undefined}
        initialQuery="needle"
        lines={[]}
        streamCodeFn={streamCodeFn}
        onNavigateMatch={onNavigate}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 1')
    })
    expect(onNavigate).toHaveBeenCalledWith(
      { line: 40000, byteOffset: 1_500_000, matchEndByteOffset: 1_500_006 },
      'needle',
      expect.any(Object),
      'initial',
    )
  })

  it('honors case, whole-word, and regex toggles and handles invalid regex safely', async () => {
    const { getByTestId } = render(() => (
      <FileFindBar
        ownerId="file-3"
        workerId="w1"
        filePath="/repo/tokens.ts"
        isTruncated={false}
        containerEl={() => undefined}
        initialQuery="Retry"
        lines={[
          { num: 1, text: 'Retry once' },
          { num: 2, text: 'retryDelay twice' },
          { num: 3, text: 'retry thrice' },
        ]}
        onNavigateMatch={() => {}}
        onClose={() => {}}
      />
    ))

    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 3')
    })

    // Case-sensitive narrows to exact "Retry".
    fireEvent.click(getByTestId('file-find-case'))
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 1')
    })

    // Disable case-sensitive and enable whole-word to exclude "retryDelay".
    fireEvent.click(getByTestId('file-find-case'))
    fireEvent.click(getByTestId('file-find-word'))
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('1 / 2')
    })

    // Invalid regex produces zero matches without throwing.
    fireEvent.click(getByTestId('file-find-word'))
    fireEvent.click(getByTestId('file-find-regex'))
    fireEvent.input(getByTestId('file-find-input'), { target: { value: '[unclosed' } })
    await waitFor(() => {
      expect(getByTestId('file-find-count').textContent).toBe('0 / 0')
    })
  })

  afterEach(() => {
    streamSearchCodeMock.mockReset()
    streamSearchCodeMock.mockImplementation(async () => makeCodeStream([]))
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('resolves TextFileView bounds, selectedLineExcerpt, and gutter anchoring on a non-1-based 45380..45440 window', async () => {
    expect(resolveDisplayedLineRange({ startLine: 45_400, endLine: 45_405 }, 61, 61, false, true, 45_380, 45_440))
      .toEqual({ range: { startLine: 45_400, endLine: 45_405 } })
    expect(resolveDisplayedLineRange({ startLine: 45_435, endLine: 45_500 }, 61, 61, false, true, 45_380, 45_440))
      .toEqual({ range: { startLine: 45_435, endLine: 45_440 } })
    expect(resolveDisplayedLineRange({ startLine: 45_379, endLine: 45_380 }, 61, 61, false, true, 45_380, 45_440).errorMessage)
      .toBeDefined()
    expect(resolveDisplayedLineRange({ startLine: 45_441, endLine: 45_442 }, 61, 61, false, true, 45_380, 45_440).errorMessage)
      .toBeDefined()

    const windowLines: NumberedFileLine[] = Array.from({ length: 61 }, (_, i) => ({
      num: 45_380 + i,
      text: `line_body_${45_380 + i}`,
    }))
    const insertQuote = vi.fn((_markdown: string) => true)
    const paints = holdPierrePostRender()
    const { container } = render(() => (
      <TextFileView
        content={new Uint8Array()}
        lines={windowLines}
        filePath="/repo/retry_large.go"
        totalSize={2 * 1024 * 1024}
        isTruncated={true}
        selectionDestination={{
          title: 'Agent',
          insert: insertQuote,
          formatSourcePath: p => p,
        }}
      />
    ))
    await settleWorkerReplies()

    const g45400 = container.querySelector<HTMLElement>('[data-gutter][data-gutter-line-num="45400"]')!
    const g45402 = container.querySelector<HTMLElement>('[data-gutter][data-gutter-line-num="45402"]')!
    expect(g45400).not.toBeNull()
    expect(g45402).not.toBeNull()
    g45400.getBoundingClientRect = () => new DOMRect(12, 200, 48, 20)
    g45402.getBoundingClientRect = () => new DOMRect(12, 240, 48, 20)

    fireEvent.click(g45400)
    fireEvent.click(g45402, { shiftKey: true })

    // SelectionQuotePopover mounts for the selected lines and quotes exact lines 45400..45402.
    const quoteBtn = await waitFor(() => screen.getByRole('button', { name: 'Quote → Agent' }))
    fireEvent.click(quoteBtn)
    expect(insertQuote).toHaveBeenCalledTimes(1)
    const sentPayload = insertQuote.mock.calls[0]![0]
    expect(sentPayload).toContain('line_body_45400')
    expect(sentPayload).toContain('line_body_45401')
    expect(sentPayload).toContain('line_body_45402')
    expect(sentPayload).not.toContain('line_body_45399')

    paints.release()
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(container, '[data-column-number][data-gutter-line-num="45400"]')).not.toBeNull()
    })
  })

  it('re-applies Shadow DOM highlights via Pierre onPostRender callback', async () => {
    await ensureHighlightsWasm()
    await ensurePierreSurfaceLoaded()

    const origCss = Object.getOwnPropertyDescriptor(globalThis, 'CSS')
    const origHighlight = Object.getOwnPropertyDescriptor(globalThis, 'Highlight')
    const registry = new Map<string, { ranges: AbstractRange[] }>()
    class FakeHighlight {
      readonly ranges: AbstractRange[]
      constructor(...ranges: AbstractRange[]) {
        this.ranges = ranges
      }
    }
    Object.defineProperty(globalThis, 'CSS', { configurable: true, writable: true, value: { highlights: registry } })
    Object.defineProperty(globalThis, 'Highlight', { configurable: true, writable: true, value: FakeHighlight })

    const paints = holdPierrePostRender()
    try {
      let hostEl: HTMLDivElement | undefined
      let reapply: (() => void) | undefined
      const sampleLines: NumberedFileLine[] = [
        { num: 45_400, text: 'retryDelay := applyJitter(raw)' },
        { num: 45_401, text: 'return retryDelay' },
      ]

      const { container } = render(() => (
        <div>
          <FileFindBar
            ownerId="file-postrender"
            workerId="w1"
            filePath="/repo/retry_large.go"
            isTruncated={false}
            containerEl={() => hostEl}
            initialQuery="retryDelay"
            lines={sampleLines}
            onRegisterReapply={(fn) => { reapply = fn }}
            onNavigateMatch={() => {}}
            onClose={() => {}}
          />
          <TextFileView
            content={new Uint8Array()}
            lines={sampleLines}
            filePath="/repo/retry_large.go"
            totalSize={100}
            containerRef={(el) => { hostEl = el }}
            onPostRender={() => reapply?.()}
          />
        </div>
      ))

      await settleWorkerReplies()
      // Clear highlights before Pierre paints to prove onPostRender itself re-applies them in Shadow DOM.
      registry.clear()
      paints.release()
      await settleWorkerReplies()

      await waitFor(() => {
        expect(container.querySelector('diffs-container[data-pierre-highlighted="true"]')).not.toBeNull()
        expect(registry.get(SEARCH_HIGHLIGHT_NAME)?.ranges.length).toBeGreaterThanOrEqual(2)
      })
    }
    finally {
      paints.release()
      if (origCss)
        Object.defineProperty(globalThis, 'CSS', origCss)
      else
        delete (globalThis as Record<string, unknown>).CSS
      if (origHighlight)
        Object.defineProperty(globalThis, 'Highlight', origHighlight)
      else
        delete (globalThis as Record<string, unknown>).Highlight
    }
  })

  it('preserves an active >1 MiB window across unchanged 2-second refresh ticks, shows the window banner, and returns to top on Back to Top', async () => {
    vi.useFakeTimers()
    const enc = new TextEncoder()
    const totalSize = 2 * 1024 * 1024
    const prefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x41) // 'A'
    prefix.set(enc.encode('top_line_1\n'), 0)

    const windowBody = `${'x'.repeat(32)}\nline_45399\nretryDelay := applyJitter(raw)\nline_45401\n${'y'.repeat(32)}`
    const windowBytes = enc.encode(windowBody)
    const matchByte = 1_500_120
    const needleRel = windowBody.indexOf('retryDelay')
    const baseOffset = matchByte - needleRel

    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue({ entries: [] } as never)
    vi.spyOn(workerFile, 'statFile').mockResolvedValue(create(StatFileResponseSchema, {
      info: { size: BigInt(totalSize), modTime: '2026-09-11T00:00:00Z' },
    }))
    vi.spyOn(workerFile, 'readFile').mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      if (off === 0) {
        const chunk = lim === 1 ? prefix.subarray(0, 1) : prefix
        return previewResp(chunk, totalSize, prefix, '2026-09-11T00:00:00Z')
      }
      const slice = new Uint8Array(Math.min(lim, totalSize - off)).fill(0x7A)
      const copyStart = Math.max(off, baseOffset)
      const copyEnd = Math.min(off + slice.length, baseOffset + windowBytes.length)
      if (copyEnd > copyStart) {
        slice.set(windowBytes.subarray(copyStart - baseOffset, copyEnd - baseOffset), copyStart - off)
      }
      return previewResp(slice, totalSize, prefix, '2026-09-11T00:00:00Z')
    })

    const { getByTestId, queryByTestId } = render(() => (
      <PreferencesProvider>
        <FileViewer
          workerId="w1"
          filePath="/repo/retry_large.go"
          searchWindowRequest={{
            aroundByteOffset: matchByte,
            matchEndByteOffset: matchByte + 10,
            targetLine: 45_400,
            query: 'retryDelay',
            nonce: 1,
          }}
        />
      </PreferencesProvider>
    ))

    await vi.advanceTimersByTimeAsync(0)
    await waitFor(() => {
      expect(getByTestId('file-large-window-banner')).toBeInTheDocument()
    })
    const banner = getByTestId('file-large-window-banner')
    expect(banner.textContent).toContain('45,399')
    expect(banner.textContent).toContain('45,401')
    expect(banner.textContent).toContain('1,500,120')
    expect(banner.textContent).toContain('large file window')

    // Header Find trigger toggles Find bar cleanly.
    expect(getByTestId('file-find-trigger')).toHaveAttribute('aria-pressed', 'true')
    expect(getByTestId('file-find-bar')).toBeInTheDocument()

    // Unchanged 2-second refresh ticks keep the active >1 MiB window pinned without snapping back to line 1.
    await vi.advanceTimersByTimeAsync(4000)
    expect(getByTestId('file-large-window-banner')).toBeInTheDocument()

    // Clicking Back to Top clears the large-file window banner and returns to the prefix view.
    fireEvent.click(getByTestId('file-large-window-back-to-top'))
    expect(queryByTestId('file-large-window-banner')).toBeNull()

    // Toggling header Find button closes and re-opens FileFindBar.
    fireEvent.click(getByTestId('file-find-trigger'))
    expect(queryByTestId('file-find-bar')).toBeNull()
    fireEvent.click(getByTestId('file-find-trigger'))
    expect(getByTestId('file-find-bar')).toBeInTheDocument()
  })

  it('selects initialTargetLine and does not re-run SearchCode or snap back to match 1 when stepping matches in a >1 MiB FileViewer', async () => {
    vi.useFakeTimers()
    const enc = new TextEncoder()
    const totalSize = 2 * 1024 * 1024
    const prefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x41)
    prefix.set(enc.encode('top_line_1\nretryDelay := first\n'), 0)

    const match1Byte = 1_500_120
    const window1Body = `${'x'.repeat(32)}\nline_45399\nretryDelay := second\nline_45401\n${'y'.repeat(32)}`
    const window1Bytes = enc.encode(window1Body)
    const base1Offset = match1Byte - window1Body.indexOf('retryDelay')

    const match2Byte = 1_800_120
    const window2Body = `${'x'.repeat(32)}\nline_51999\nretryDelay := third\nline_52001\n${'y'.repeat(32)}`
    const window2Bytes = enc.encode(window2Body)
    const base2Offset = match2Byte - window2Body.indexOf('retryDelay')

    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue({ entries: [] } as never)
    vi.spyOn(workerFile, 'statFile').mockResolvedValue(create(StatFileResponseSchema, {
      info: { size: BigInt(totalSize), modTime: '2026-09-11T00:00:00Z' },
    }))
    vi.spyOn(workerFile, 'readFile').mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      if (off === 0) {
        const chunk = lim === 1 ? prefix.subarray(0, 1) : prefix
        return previewResp(chunk, totalSize, prefix, '2026-09-11T00:00:00Z')
      }
      const slice = new Uint8Array(Math.min(lim, totalSize - off)).fill(0x7A)
      for (const [base, bytes] of [[base1Offset, window1Bytes], [base2Offset, window2Bytes]] as const) {
        const copyStart = Math.max(off, base)
        const copyEnd = Math.min(off + slice.length, base + bytes.length)
        if (copyEnd > copyStart)
          slice.set(bytes.subarray(copyStart - base, copyEnd - base), copyStart - off)
      }
      return previewResp(slice, totalSize, prefix, '2026-09-11T00:00:00Z')
    })

    streamSearchCodeMock.mockImplementation(async () => makeCodeStream([
      { line: 2, startByte: 11n, endByte: 21n },
      { line: 45_400, startByte: BigInt(match1Byte), endByte: BigInt(match1Byte + 10) },
      { line: 52_000, startByte: BigInt(match2Byte), endByte: BigInt(match2Byte + 10) },
    ]))

    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <FileViewer
          workerId="w1"
          filePath="/repo/big.log"
          searchWindowRequest={{
            aroundByteOffset: match1Byte,
            matchEndByteOffset: match1Byte + 10,
            targetLine: 45_400,
            query: 'retryDelay',
            nonce: 1,
          }}
        />
      </PreferencesProvider>
    ))

    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS + 50)
    expect(getByTestId('file-find-count').textContent).toBe('2 / 3')
    expect(streamSearchCodeMock).toHaveBeenCalledTimes(1)
    expect(getByTestId('file-large-window-banner').textContent).toContain('1,500,120')

    // Step to match 3 (>1 MiB window at match2Byte); loading the new window must NOT re-run SearchCode or reset index.
    fireEvent.click(getByTestId('file-find-next'))
    await vi.advanceTimersByTimeAsync(SEARCH_DEBOUNCE_MS + 200)
    expect(getByTestId('file-large-window-banner').textContent).toContain('1,800,120')
    expect(getByTestId('file-find-count').textContent).toBe('3 / 3')
    expect(streamSearchCodeMock).toHaveBeenCalledTimes(1)
  })

  it('consumes searchWindowRequest once so reopening the file does not re-trigger the stale jump or Find bar', async () => {
    vi.useFakeTimers()
    const enc = new TextEncoder()
    const totalSize = 2 * 1024 * 1024
    const prefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x41)
    prefix.set(enc.encode('top_line_1\n'), 0)

    const matchByte = 1_500_120
    const windowBody = `${'x'.repeat(32)}\nline_45399\nretryDelay := applyJitter(raw)\nline_45401\n${'y'.repeat(32)}`
    const windowBytes = enc.encode(windowBody)
    const baseOffset = matchByte - windowBody.indexOf('retryDelay')

    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue({ entries: [] } as never)
    vi.spyOn(workerFile, 'statFile').mockResolvedValue(create(StatFileResponseSchema, {
      info: { size: BigInt(totalSize), modTime: '2026-09-11T00:00:00Z' },
    }))
    vi.spyOn(workerFile, 'readFile').mockImplementation(async (_wid, req) => {
      const off = Number(req.offset ?? 0n)
      const lim = Number(req.limit ?? 0n)
      if (off === 0) {
        const chunk = lim === 1 ? prefix.subarray(0, 1) : prefix
        return previewResp(chunk, totalSize, prefix, '2026-09-11T00:00:00Z')
      }
      const slice = new Uint8Array(Math.min(lim, totalSize - off)).fill(0x7A)
      const copyStart = Math.max(off, baseOffset)
      const copyEnd = Math.min(off + slice.length, baseOffset + windowBytes.length)
      if (copyEnd > copyStart)
        slice.set(windowBytes.subarray(copyStart - baseOffset, copyEnd - baseOffset), copyStart - off)
      return previewResp(slice, totalSize, prefix, '2026-09-11T00:00:00Z')
    })

    interface SearchWindowReq {
      aroundByteOffset: number
      matchEndByteOffset?: number | undefined
      targetLine: number
      query?: string | undefined
      nonce: number
    }
    let currentPending: SearchWindowReq | undefined = {
      aroundByteOffset: matchByte,
      matchEndByteOffset: matchByte + 10,
      targetLine: 45_400,
      query: 'retryDelay',
      nonce: 7,
    }
    const [pendingReq, setPendingReq] = createSignal<SearchWindowReq | undefined>(currentPending)
    const onConsumed = vi.fn((nonce: number) => {
      if (currentPending?.nonce === nonce) {
        currentPending = undefined
        setPendingReq(undefined)
      }
    })

    const firstView = render(() => (
      <PreferencesProvider>
        <FileViewer
          workerId="w1"
          filePath="/repo/retry_large.go"
          searchWindowRequest={pendingReq()}
          onSearchWindowConsumed={onConsumed}
        />
      </PreferencesProvider>
    ))

    await vi.advanceTimersByTimeAsync(0)
    expect(firstView.getByTestId('file-large-window-banner')).toBeInTheDocument()
    expect(firstView.getByTestId('file-find-bar')).toBeInTheDocument()
    expect(onConsumed).toHaveBeenCalledExactlyOnceWith(7)
    expect(currentPending).toBeUndefined()

    // Reopening the file after consumption must not re-open Find or re-load the stale >1 MiB window.
    firstView.unmount()
    const reopenedView = render(() => (
      <PreferencesProvider>
        <FileViewer
          workerId="w1"
          filePath="/repo/retry_large.go"
          searchWindowRequest={pendingReq()}
          onSearchWindowConsumed={onConsumed}
        />
      </PreferencesProvider>
    ))

    await vi.advanceTimersByTimeAsync(0)
    expect(reopenedView.queryByTestId('file-find-bar')).toBeNull()
    expect(reopenedView.queryByTestId('file-large-window-banner')).toBeNull()
  })
})
