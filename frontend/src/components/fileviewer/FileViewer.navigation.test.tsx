import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { FileDisplayMode, FileViewMode as TabFileViewMode } from '~/stores/tab.types'
import { cleanup, fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { stubElementBox } from '~/components/chat/markdownToc/markdownToc.test-support'
import { EXPANDED_TEXT_DISPLAY_LINE_LIMIT } from '~/components/chat/safeTextDisplay'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { PREFIX_FILE_SCROLL, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'
import { formatBytes } from '~/lib/formatBytes'
import { _resetHighlightsWasmForTest, _setHighlightsWasmAvailableForTest } from '~/lib/highlightsEngine'
import {
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
} from '~/lib/linkFragments'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { _resetMarkdownCache } from '~/lib/renderMarkdown'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { deferred } from '~/test-support/async'
import { holdWorkerReplies, settleWorkerReplies } from '~/test-support/fakeWorker'
import { resetHeldComputedDiffs } from '~/test-support/heldComputedDiffs'
import { pngBytes } from '~/test-support/imageBytes'
import { installControllableResizeObserver, triggerResizeObserverFor } from '~/test-support/resizeObserverStub'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { composedTextContent, queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { previewResp, statResp } from '~/test-support/workerRpcMocks'
import { markdownContainer } from './FileViewer.css'

const statFileImpl = vi.fn()
const readFileImpl = vi.fn()
const readGitFileImpl = vi.fn(async (..._args: unknown[]) => ({
  exists: false,
  content: new Uint8Array(),
  totalSize: 0n,
  blobOid: '',
}))

function textResp(text: string) {
  return previewResp(new TextEncoder().encode(text))
}

vi.mock('~/api/workerRpc', () => ({
  workerFile: {
    statFile: (...args: unknown[]) => statFileImpl(...args),
    readFile: (...args: unknown[]) => readFileImpl(...args),
  },
  workerGit: {
    readGitFile: (...args: unknown[]) => readGitFileImpl(...args).then(resp => resp),
  },
}))

vi.mock('~/lib/fileDownload', () => ({
  downloadFileFromWorker: vi.fn(() => Promise.resolve()),
  saveFileAs: vi.fn(),
  saveFileToDownloads: vi.fn(),
}))

const showWarnToastMock = vi.fn()
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => showWarnToastMock(...args),
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
    setRevealAfterDownload: () => {},
  }),
}))

vi.mock('~/api/platformBridge', () => ({
  desktopHub: () => null,
  isTauriApp: () => false,
  platformBridge: {
    revealInFileManager: () => Promise.resolve(),
    ...platformBridgeFileSaveStubs(),
  },
}))

vi.mock('~/components/chat/diff/diffWorkerClient', async () => (await import('~/test-support/heldComputedDiffs')).heldDiffWorkerClient())

const { FileViewer } = await import('~/components/fileviewer/FileViewer')

beforeEach(() => {
  statFileImpl.mockReset()
  readFileImpl.mockReset()
  readGitFileImpl.mockReset()
  readGitFileImpl.mockResolvedValue({
    exists: false,
    content: new Uint8Array(),
    totalSize: 0n,
    blobOid: '',
  })
  showWarnToastMock.mockReset()
  resetPierreWorkerPoolForTests()
  resetHeldComputedDiffs()
  _resetMarkdownCache()
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('FileViewer navigation — anchor precedence', () => {
  it('prefers real headings over line numbers in Preview and Source, ignores fenced code comments, and warns display-limit for out-of-window source anchors', async () => {
    const md = [
      '# Intro',
      '',
      'Line 3',
      'Line 4',
      'Line 5',
      '',
      '## L3',
      '',
      'Heading body.',
    ].join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(md))

    const [displayMode, setDisplayMode] = createSignal<FileDisplayMode>('render')
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L3', nonce: 1 })

    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/doc.md"
        displayMode={displayMode()}
        onDisplayModeChange={m => setDisplayMode(m as FileDisplayMode)}
        navigationTarget={target()}
      />
    ))
    await settleWorkerReplies()

    // Preview mode: real `## L3` heading beats line 3.
    await waitFor(() => {
      expect(view.container.querySelector(`h2[${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)?.textContent).toBe('L3')
    })
    expect(untrack(displayMode)).toBe('render')

    // Source mode: real `## L3` heading on line 7 beats line 3.
    setDisplayMode('source')
    await settleWorkerReplies()
    setTarget({ fragment: 'L3', nonce: 2 })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('7')
    })
    view.unmount()

    // Fenced `# L3` is NOT a real heading, so `#L3` falls back to line 3.
    const fencedMd = [
      '```sh',
      '# L3',
      'echo hi',
      '```',
      '',
      'After fence.',
    ].join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(fencedMd))
    const fencedView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/fenced.md"
        displayMode="source"
        navigationTarget={{ fragment: 'L3', nonce: 3 }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(fencedView.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('3')
    })
    fencedView.unmount()

    // Source-mode real anchor past `displayedCount` (16,384) warns display-limit instead of falling through to line 5.
    // Disable Shiki WASM for this 17,000-line fixture so jsdom doesn't spend >30s building 16,384 highlighted Shadow DOM spans;
    // the Markdown worker and TextFileView/ReadResultView display-limit checks still run in full.
    _setHighlightsWasmAvailableForTest(false)
    try {
      const filler = Array.from({ length: EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 615 }).fill('')
      filler.push('## L5')
      const hugeMd = filler.join('\n')
      readFileImpl.mockResolvedValueOnce(textResp(hugeMd))
      const hugeView = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/huge.md"
          displayMode="source"
          navigationTarget={{ fragment: 'L5', nonce: 4 }}
        />
      ))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(showWarnToastMock).toHaveBeenCalledWith(
          `Line ${EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 616} is past the displayed preview (${EXPANDED_TEXT_DISPLAY_LINE_LIMIT} lines displayed)`,
        )
      })
      expect(hugeView.container.querySelector('[data-selected-line]')).toBeNull()
      hugeView.unmount()
    }
    finally {
      _resetHighlightsWasmForTest()
    }
  })
})

describe('FileViewer navigation — Markdown Preview & rich blocks', () => {
  it('waits for held Markdown worker, highlights prose, Mermaid-only, and Carousel blocks in Preview, and falls back to Source for unrendered lines', async () => {
    const md = [
      '[ref-def]: https://example.com',
      '',
      'Prose paragraph line three.',
      '',
      '```mermaid',
      'graph TD',
      '  A --> B',
      '```',
      '',
      '````carousel',
      'Slide one',
      '<!-- slide -->',
      'Slide two',
      '````',
    ].join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(md))

    const hold = holdWorkerReplies('lib/markdownWorker.ts')
    const [displayMode, setDisplayMode] = createSignal<FileDisplayMode>('render')
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L3', nonce: 1 })

    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/rich.md"
        displayMode={displayMode()}
        onDisplayModeChange={m => setDisplayMode(m as FileDisplayMode)}
        navigationTarget={target()}
      />
    ))

    try {
      // Wait for file read to finish while Markdown worker is still held: must NOT warn or switch mode prematurely.
      await waitFor(() => {
        expect(readFileImpl.mock.calls.filter(([, request]) => request.limit !== 1n)).toHaveLength(1)
      })
      expect(showWarnToastMock).not.toHaveBeenCalled()
      expect(untrack(displayMode)).toBe('render')

      await hold.release()
      await settleWorkerReplies()

      // Prose paragraph on line 3 highlighted in Preview.
      await waitFor(() => {
        const selected = view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
        expect(selected).toHaveLength(1)
        expect(selected[0]?.textContent).toContain('Prose paragraph line three.')
      })

      // Mermaid block (lines 5–8) highlighted in Preview.
      setTarget({ fragment: 'L6', nonce: 2 })
      await waitFor(() => {
        const selected = view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
        expect(selected).toHaveLength(1)
        expect(selected[0]?.getAttribute('data-md-line-start')).toBe('5')
        expect(selected[0]?.getAttribute('data-md-line-end')).toBe('8')
      })

      // Carousel block (lines 10–14) highlighted in Preview.
      setTarget({ fragment: 'L12', nonce: 3 })
      await waitFor(() => {
        const selected = view.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
        expect(selected).toHaveLength(1)
        expect(selected[0]?.getAttribute('data-md-line-start')).toBe('10')
        expect(selected[0]?.getAttribute('data-md-line-end')).toBe('14')
      })

      // Unrendered link reference definition + blank line (lines 1–2) falls back to Source and selects lines 1–2.
      setTarget({ fragment: 'L1-L2', nonce: 4 })
      await settleWorkerReplies()
      await waitFor(() => {
        expect(untrack(displayMode)).toBe('source')
        expect(queryAllComposed(view.container, '[data-line][data-selected-line]').map(el => el.getAttribute('data-line-num'))).toEqual([
          '1',
          '2',
        ])
      })
    }
    finally {
      await hold.release()
      view.unmount()
    }

    // Mermaid-only Markdown file still resolves and highlights in Preview.
    const mermaidOnly = [
      '```mermaid',
      'graph LR',
      '  X --> Y',
      '```',
    ].join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(mermaidOnly))
    const [mermaidMode, setMermaidMode] = createSignal<FileDisplayMode>('render')
    const mermaidView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/diagram.md"
        displayMode={mermaidMode()}
        onDisplayModeChange={m => setMermaidMode(m as FileDisplayMode)}
        navigationTarget={{ fragment: 'L2', nonce: 5 }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      const selected = mermaidView.container.querySelectorAll(`[${MARKDOWN_LINE_SELECTED_ATTRIBUTE}]`)
      expect(selected).toHaveLength(1)
      expect(selected[0]?.getAttribute('data-md-line-start')).toBe('1')
      expect(selected[0]?.getAttribute('data-md-line-end')).toBe('4')
    })
    expect(untrack(mermaidMode)).toBe('render')
    mermaidView.unmount()
  })

  it('places the table of contents and fragment targets relative to the pane below the header', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const doc = [
      '# Top',
      '',
      'Jump to [Details](#details).',
      '',
      '## Details',
      '',
      'Body text.',
    ].join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(doc))
    try {
      const view = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/wrapped.md"
        />
      ))
      await settleWorkerReplies()

      const topBar = view.getByTestId('file-viewer-top-bar')
      const scrollPane = view.container.querySelector<HTMLElement>(`.${markdownContainer}`)!
      const contentWrapper = scrollPane.firstElementChild as HTMLElement

      stubElementBox(topBar, { width: 400, height: 88, top: 8 })
      scrollPane.style.overflowY = 'auto'
      stubElementBox(scrollPane, { width: 900, height: 600, scrollHeight: 1400 })
      stubElementBox(contentWrapper, { width: 900, height: 1400 })

      vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === scrollPane ? 'auto' : 'visible',
      }) as CSSStyleDeclaration)

      await triggerResizeObserverFor(topBar)
      await triggerResizeObserverFor(contentWrapper)
      await triggerResizeObserverFor(scrollPane)

      expect(topBar.querySelector('h2')).toHaveTextContent('wrapped.md')
      const toc = view.getByTestId('markdown-toc')
      expect(toc.style.top).toBe('8px')

      const detailsHeading = scrollPane.querySelector<HTMLElement>('h2[data-md-anchor="details"]')!
      detailsHeading.getBoundingClientRect = () => new DOMRect(0, 504, 400, 28)
      const fragmentLink = scrollPane.querySelector<HTMLElement>('[data-fragment-link="#details"]')!
      fireEvent.click(fragmentLink)
      expect(scrollPane.scrollTop).toBe(504)

      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })

  it('scrolls a source line to the start of its own pane regardless of header height', async () => {
    const originalResizeObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const lines = Array.from({ length: 40 }, (_, i) => `export const line${i + 1} = ${i + 1}`).join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(lines))
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
    try {
      const view = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/plain.ts"
          navigationTarget={target()}
        />
      ))
      await settleWorkerReplies()
      const topBar = view.getByTestId('file-viewer-top-bar')
      stubElementBox(topBar, { width: 400, height: 88, top: 8 })
      await triggerResizeObserverFor(topBar)

      expect(topBar.querySelector('h2')).toHaveTextContent('plain.ts')

      const scrollPane = view.container.querySelector<HTMLElement>('[class*="textViewContainer"]')!
      scrollPane.style.overflowY = 'auto'
      stubElementBox(scrollPane, { width: 600, height: 400, scrollHeight: 1600 })
      vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === scrollPane ? 'auto' : 'visible',
      }) as CSSStyleDeclaration)
      const line20 = queryComposed(view.container, '[data-line-num="20"]') as HTMLElement | null
      expect(line20).not.toBeNull()
      line20!.getBoundingClientRect = () => new DOMRect(0, 504, 400, 20)

      setTarget({ lineRange: { startLine: 20, endLine: 20 }, nonce: 1 })
      await waitFor(() => {
        expect(scrollPane.scrollTop).toBe(504)
      })
      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalResizeObserver
    }
  })
})

describe('FileViewer navigation — bounds & truncation', () => {
  it('clamps endLine, distinguishes out-of-range, byte-truncated, and display-limited toasts, and handles raster images cleanly', async () => {
    const twentyLines = Array.from({ length: 20 }, (_, i) => `line ${i + 1}`).join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(twentyLines))
    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L15-L30', nonce: 1 })
    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        navigationTarget={target()}
      />
    ))
    await settleWorkerReplies()

    // Clamps L15-L30 to 15..20.
    await waitFor(() => {
      expect(queryAllComposed(view.container, '[data-line][data-selected-line]').map(el => el.getAttribute('data-line-num'))).toEqual([
        '15',
        '16',
        '17',
        '18',
        '19',
        '20',
      ])
    })

    // Out-of-range line shows out-of-range toast.
    setTarget({ fragment: 'L50', nonce: 2 })
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Line 50 is out of range (file has 20 lines)')
    })
    view.unmount()

    // Byte-truncated file shows truncation toast.
    showWarnToastMock.mockClear()
    const truncBytes = new TextEncoder().encode(twentyLines)
    const selectedPrefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x61)
    selectedPrefix.set(truncBytes)
    selectedPrefix[truncBytes.length] = 0x0A
    readFileImpl.mockResolvedValueOnce(previewResp(truncBytes, FILE_READ_LIMIT_BYTES + 1024, selectedPrefix))
    const truncView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/big.log"
        navigationTarget={{ fragment: 'L30000', nonce: 3 }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith(
        `Line 30000 is past the loaded preview (20 lines loaded; file truncated at ${formatBytes(FILE_READ_LIMIT_BYTES)})`,
      )
    })
    truncView.unmount()

    // Non-truncated >16,384-line file shows display-limited toast.
    showWarnToastMock.mockClear()
    const manyShortLines = Array.from({ length: EXPANDED_TEXT_DISPLAY_LINE_LIMIT + 1000 }).fill('a').join('\n')
    readFileImpl.mockResolvedValueOnce(textResp(manyShortLines))
    const manyView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/many.txt"
        navigationTarget={{ fragment: 'L17000', nonce: 4 }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith(
        `Line 17000 is past the displayed preview (${EXPANDED_TEXT_DISPLAY_LINE_LIMIT} lines displayed)`,
      )
    })
    manyView.unmount()

    // Raster PNG warns on explicit line range (`#L5`) and consumes non-line fragment (`#foo`) silently.
    showWarnToastMock.mockClear()
    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:test-png')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const png = new Uint8Array(pngBytes(8, 8))
    readFileImpl.mockResolvedValueOnce(previewResp(png))
    const [pngTarget, setPngTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L5', nonce: 5 })
    const pngView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/photo.png"
        navigationTarget={pngTarget()}
      />
    ))
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Cannot jump to line 5 in a binary or image file')
    })

    showWarnToastMock.mockClear()
    setPngTarget({ fragment: 'foo', nonce: 6 })
    await Promise.resolve()
    expect(showWarnToastMock).not.toHaveBeenCalled()
    pngView.unmount()

    // Binary file warns on explicit line range too.
    showWarnToastMock.mockClear()
    statFileImpl.mockResolvedValueOnce(statResp(2048))
    const binView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/archive.zip"
        navigationTarget={{ fragment: 'L2', nonce: 7 }}
      />
    ))
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Cannot jump to line 2 in a binary or image file')
    })
    binView.unmount()

    // Empty text file warns out-of-range on `#L1`, and non-line fragment on `.txt` warns anchor not found.
    showWarnToastMock.mockClear()
    readFileImpl.mockResolvedValueOnce(textResp(''))
    const [emptyTarget, setEmptyTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L1', nonce: 8 })
    const emptyView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/empty.txt"
        navigationTarget={emptyTarget()}
      />
    ))
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Line 1 is out of range (file has 0 lines)')
    })
    showWarnToastMock.mockClear()
    setEmptyTarget({ fragment: 'missing-anchor', nonce: 9 })
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Anchor "#missing-anchor" not found')
    })
    emptyView.unmount()
  })
})

describe('FileViewer navigation — lifecycle & scroll isolation', () => {
  it.each([
    {
      outer: { top: -1, left: 0 },
    },
    {
      outer: { top: 20, left: Number.NaN },
    },
    {
      outer: { top: 25, left: 3 },
      source: { top: 5 },
    },
    {
      source: { top: 5, left: 1 },
    },
  ])('ignores an invalid stored pane offset %#', async (value) => {
    const key = `${PREFIX_FILE_SCROLL}["one","/bad.txt","working","","text"]`
    sessionStorageSet(key, value)
    readFileImpl.mockResolvedValue(textResp('hello'))
    const view = render(() => <FileViewer workerId="one" filePath="/bad.txt" />)
    await settleWorkerReplies()
    expect(view.getByTestId('file-viewer-content').scrollTop).toBe(0)
    expect(sessionStorageGet(key)).toBeUndefined()
  })

  it('captures a nested position on disposal before the child drops its registration', async () => {
    const key = `${PREFIX_FILE_SCROLL}["one","/disposed.txt","working","","text"]`
    readFileImpl.mockResolvedValue(textResp('temporary'))
    const view = render(() => <FileViewer workerId="one" filePath="/disposed.txt" />)
    await settleWorkerReplies()
    const pane = view.getByTestId('file-viewer-content').firstElementChild!
    pane.scrollTop = 41
    pane.scrollLeft = 12
    view.unmount()
    expect(sessionStorageGet(key)).toMatchObject({
      source: { top: 41, left: 12 },
    })
  })

  it('restores a nested source and both axes after a hide with no scroll event', async () => {
    const [visible, show] = createSignal(true)
    readFileImpl.mockResolvedValue(textResp('hello\n'.repeat(200)))
    const view = render(() => <FileViewer workerId="one" filePath="/a.txt" visible={visible()} />)
    await settleWorkerReplies()
    const outer = view.getByTestId('file-viewer-content')
    const source = outer.firstElementChild as HTMLElement
    await new Promise(resolve => requestAnimationFrame(resolve))
    source.scrollTop = 145
    source.scrollLeft = 30
    outer.scrollTop = 45
    show(false)
    source.scrollTop = 0
    source.scrollLeft = 0
    outer.scrollTop = 0
    show(true)
    await waitFor(() => expect(source.scrollTop).toBe(145))
    expect(source.scrollLeft).toBe(30)
    expect(outer.scrollTop).toBe(45)
  })

  it('captures live text offsets without scroll events and clamps after shrink', async () => {
    vi.useFakeTimers()
    try {
      const longText = 'long line with horizontal overflow\n'.repeat(100)
      const shortText = 'shorter line\n'.repeat(20)
      const shortened = deferred<ReturnType<typeof textResp>>()
      const regrown = deferred<ReturnType<typeof textResp>>()
      const probe = (text: string) => {
        const full = textResp(text)
        return {
          ...full,
          content: full.content.subarray(0, 1),
        }
      }
      readFileImpl.mockResolvedValueOnce(textResp(longText))
        .mockResolvedValueOnce(probe(shortText))
        .mockReturnValueOnce(shortened.promise)
        .mockResolvedValueOnce(probe(longText))
        .mockReturnValueOnce(regrown.promise)

      const view = render(() => <FileViewer workerId="one" filePath="/shrink.txt" />)
      await vi.advanceTimersByTimeAsync(0)
      await settleWorkerReplies()
      await vi.advanceTimersByTimeAsync(50)
      const outer = view.getByTestId('file-viewer-content')
      const source = outer.firstElementChild as HTMLElement
      let top = 0
      let left = 0
      let maxTop = 300
      let maxLeft = 180
      Object.defineProperties(source, {
        scrollTop: {
          get: () => top,
          set: (next: number) => { top = Math.max(0, Math.min(next, maxTop)) },
        },
        scrollLeft: {
          get: () => left,
          set: (next: number) => { left = Math.max(0, Math.min(next, maxLeft)) },
        },
      })
      source.scrollTop = 240
      source.scrollLeft = 125

      await vi.advanceTimersByTimeAsync(2000)
      expect(source.scrollTop).toBe(240)
      expect(source.scrollLeft).toBe(125)
      shortened.resolve(textResp(shortText))
      await settleWorkerReplies()
      // Model new layout geometry before the restore frame runs.
      maxTop = 100
      maxLeft = 45
      top = 0
      left = 0
      await vi.advanceTimersByTimeAsync(50)
      expect(composedTextContent(view.container)).toContain('shorter line')
      expect(outer.firstElementChild).toBe(source)
      expect(source.scrollTop).toBe(100)
      expect(source.scrollLeft).toBe(45)

      source.scrollTop = 0
      source.scrollLeft = 0
      await vi.advanceTimersByTimeAsync(2000)
      regrown.resolve(textResp(longText))
      await settleWorkerReplies()
      maxTop = 300
      maxLeft = 180
      top = 30
      left = 15
      await vi.advanceTimersByTimeAsync(50)
      expect(composedTextContent(view.container)).toContain('long line with horizontal overflow')
      expect(source.scrollTop).toBe(0)
      expect(source.scrollLeft).toBe(0)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('isolates text positions by Worker and path and restores each on return', async () => {
    const [worker, setWorker] = createSignal('one')
    const [path, setPath] = createSignal('/same.txt')
    readFileImpl.mockImplementation(async (id: string, request: { path: string, limit: bigint }) => {
      const full = textResp(`${id} ${request.path}\n`.repeat(80))
      return request.limit === 1n
        ? {
            ...full,
            content: full.content.subarray(0, 1),
          }
        : full
    })
    const view = render(() => <FileViewer workerId={worker()} filePath={path()} />)
    const pane = () => view.getByTestId('file-viewer-content').firstElementChild as HTMLElement
    async function expectShown(text: string, top: number, left: number) {
      await settleWorkerReplies()
      await waitFor(() => {
        expect(composedTextContent(view.container)).toContain(text)
        expect(pane().scrollTop).toBe(top)
        expect(pane().scrollLeft).toBe(left)
      })
      await new Promise(resolve => requestAnimationFrame(resolve))
      expect(pane().scrollTop).toBe(top)
      expect(pane().scrollLeft).toBe(left)
    }
    function scroll(top: number, left: number) {
      pane().scrollTop = top
      pane().scrollLeft = left
      fireEvent.scroll(pane())
    }

    await expectShown('one /same.txt', 0, 0)
    scroll(145, 30)
    setWorker('two')
    await expectShown('two /same.txt', 0, 0)
    scroll(70, 20)
    setPath('/other.txt')
    await expectShown('two /other.txt', 0, 0)
    scroll(50, 10)
    setPath('/same.txt')
    await expectShown('two /same.txt', 70, 20)
    setWorker('one')
    await expectShown('one /same.txt', 145, 30)
    setWorker('two')
    await expectShown('two /same.txt', 70, 20)
    setPath('/other.txt')
    await expectShown('two /other.txt', 50, 10)
  })

  it('does not re-fetch bytes on navigationTarget update, suppresses saved scroll restore, and does not replay consumed nonces across diff remount', async () => {
    const fileContent = Array.from({ length: 30 }, (_, i) => `const row_${i + 1} = ${i + 1}`).join('\n')
    readFileImpl.mockImplementation(async (_, request) => {
      const full = textResp(fileContent)
      return request.limit === 1n
        ? {
            ...full,
            content: full.content.slice(0, 1),
          }
        : full
    })
    readGitFileImpl.mockResolvedValue({
      exists: true,
      content: new TextEncoder().encode(fileContent),
      totalSize: BigInt(fileContent.length),
      blobOid: 'abc123',
    })
    const scrollKey = `${PREFIX_FILE_SCROLL}["w1","/repo/app.ts","working","","text"]`
    sessionStorageSet(scrollKey, {
      outer: { top: 999, left: 0 },
    })

    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>({ fragment: 'L10', nonce: 1 })
    const [fileViewMode, setFileViewMode] = createSignal<TabFileViewMode>('working')

    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/app.ts"
        fileViewMode={fileViewMode()}
        gitFileStatus={{
          path: '/repo/app.ts',
          stagedStatus: GitFileStatusCode.UNSPECIFIED,
          unstagedStatus: GitFileStatusCode.MODIFIED,
        } as never}
        navigationTarget={target()}
      />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('10')
    })
    expect(readFileImpl.mock.calls.filter(([, request]) => request.limit !== 1n)).toHaveLength(1)
    // The jump supersedes the restore without consuming the saved entry.
    const contentEl = view.container.querySelector<HTMLDivElement>('[data-testid="file-viewer-content"]')!
    expect(contentEl.scrollTop).not.toBe(999)
    expect(sessionStorageGet(scrollKey)).toEqual({
      outer: { top: 999, left: 0 },
    })

    // Switch to unified-diff and back to working: nonce 1 is already consumed and must NOT replay.
    setFileViewMode('unified-diff')
    await Promise.resolve()
    setFileViewMode('working')
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-line-num="10"]')).not.toBeNull()
    })
    expect(queryComposed(view.container, '[data-line][data-selected-line]')).toBeNull()
    expect(readFileImpl.mock.calls.filter(([, request]) => request.limit !== 1n)).toHaveLength(1)

    // Sending nonce 2 jumps cleanly without re-fetching bytes.
    setTarget({ fragment: 'L20', nonce: 2 })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('20')
    })
    expect(readFileImpl.mock.calls.filter(([, request]) => request.limit !== 1n)).toHaveLength(1)
    view.unmount()
  })

  it('cancels an already-queued savedScrollFrame rAF when a fresh navigationTarget arrives before the frame fires', async () => {
    const fileContent = Array.from({ length: 30 }, (_, i) => `const row_${i + 1} = ${i + 1}`).join('\n')
    readFileImpl.mockImplementation(async (_, request) => {
      const full = textResp(fileContent)
      return request.limit === 1n
        ? {
            ...full,
            content: full.content.slice(0, 1),
          }
        : full
    })
    const scrollKey = `${PREFIX_FILE_SCROLL}["w1","/repo/late.ts","working","","text"]`
    sessionStorageSet(scrollKey, {
      outer: { top: 777, left: 0 },
    })

    const pendingRafs = new Map<number, FrameRequestCallback>()
    let nextRafId = 1
    const rafSpy = vi.spyOn(globalThis, 'requestAnimationFrame').mockImplementation((cb) => {
      const id = nextRafId++
      pendingRafs.set(id, cb)
      return id
    })
    const cancelSpy = vi.spyOn(globalThis, 'cancelAnimationFrame').mockImplementation((id) => {
      pendingRafs.delete(id)
    })

    const [target, setTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
    try {
      const view = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/late.ts"
          navigationTarget={target()}
        />
      ))
      await settleWorkerReplies()

      await waitFor(() => expect(pendingRafs.size).toBeGreaterThan(0))
      expect(sessionStorageGet(scrollKey)).toEqual({
        outer: { top: 777, left: 0 },
      })
      const queuedSavedFrameId = Array.from(pendingRafs.keys())[0]!

      // Deliver a fresh navigationTarget before flushing frames: must cancel `savedScrollFrame`.
      setTarget({ fragment: 'L15', nonce: 1 })
      expect(cancelSpy).toHaveBeenCalledWith(queuedSavedFrameId)

      // Flush any remaining frames and verify saved scroll (777) never overwrote `contentEl.scrollTop`.
      for (const cb of Array.from(pendingRafs.values()))
        cb(16)
      pendingRafs.clear()

      const contentEl = view.container.querySelector<HTMLDivElement>('[data-testid="file-viewer-content"]')!
      expect(contentEl.scrollTop).not.toBe(777)
      await waitFor(() => {
        expect(queryComposed(view.container, '[data-line][data-selected-line]')?.getAttribute('data-line-num')).toBe('15')
      })
      view.unmount()
    }
    finally {
      rafSpy.mockRestore()
      cancelSpy.mockRestore()
    }
  })

  it('re-jumps to a second fragment when tabMetadata store patches fileTarget on an existing Markdown tab', async () => {
    const md = [
      '# Doc A',
      '',
      '## Foo',
      '',
      'Foo body.',
      '',
      '## Bar',
      '',
      'Bar body.',
    ].join('\n')
    readFileImpl.mockResolvedValue(textResp(md))

    const metadata = createTabMetadataStore()
    const [visible, setVisible] = createSignal(true)
    metadata.patch('tab-a', {
      fileTarget: { fragment: 'foo', nonce: 1 },
    })
    const optionalProp = <K extends string, V>(key: K, value: V | undefined): { [P in K]?: V } => (value === undefined
      ? {}
      : { [key]: value } as { [P in K]?: V })

    const onNavigationConsumed = vi.fn((nonce: number) => {
      if (metadata.get('tab-a')?.fileTarget?.nonce === nonce)
        metadata.patch('tab-a', { fileTarget: null })
    })

    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/a.md"
        visible={visible()}
        {...optionalProp('navigationTarget', metadata.get('tab-a')?.fileTarget ?? undefined)}
        onNavigationConsumed={onNavigationConsumed}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.container.querySelector(`h2[data-md-anchor="foo"][${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).not.toBeNull()
      expect(onNavigationConsumed).toHaveBeenCalledWith(1)
    })
    expect(metadata.get('tab-a')?.fileTarget).toBeNull()

    // Hide tab, then re-show and patch fileTarget to `#bar` nonce 2 in one batch.
    setVisible(false)
    metadata.patch('tab-a', {
      fileTarget: { fragment: 'bar', nonce: 2 },
    })
    setVisible(true)

    await waitFor(() => {
      expect(view.container.querySelector(`h2[data-md-anchor="bar"][${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).not.toBeNull()
      expect(onNavigationConsumed).toHaveBeenCalledWith(2)
    })
    expect(metadata.get('tab-a')?.fileTarget).toBeNull()
    view.unmount()
  })

  it('preserves <details> toggle state across Render/Split mode switches and resets when filePath changes', async () => {
    const mdA = '<details><summary>Notes A</summary>\n\nBody A\n\n</details>\n'
    const mdB = '<details><summary>Notes B</summary>\n\nBody B\n\n</details>\n'
    readFileImpl
      .mockResolvedValueOnce(textResp(mdA))
      .mockResolvedValueOnce(textResp(mdB))

    const [mode, setMode] = createSignal<FileDisplayMode>('render')
    const [filePath, setFilePath] = createSignal('/repo/a.md')
    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath={filePath()}
        displayMode={mode()}
        onDisplayModeChange={m => setMode(m as FileDisplayMode)}
      />
    ))
    await settleWorkerReplies()

    await waitFor(() => {
      expect(view.container.querySelector('details[data-md-details="0"]')).not.toBeNull()
    })
    const detailsInRender = view.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')!
    expect(detailsInRender.open).toBe(false)
    detailsInRender.open = true
    detailsInRender.dispatchEvent(new Event('toggle'))

    // Switch to Split mode: toggle state survives the remount into the split preview pane.
    setMode('split')
    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')?.open).toBe(true)
    })

    // Switch to another file: per-file UI state resets so the new file's closed `<details>` stays closed.
    setFilePath('/repo/b.md')
    await settleWorkerReplies()
    await waitFor(() => {
      const nextDetails = view.container.querySelector<HTMLDetailsElement>('details[data-md-details="0"]')
      expect(nextDetails?.textContent).toContain('Notes B')
      expect(nextDetails?.open).toBe(false)
    })
    view.unmount()
  })

  it('captures and restores local history sub-locations with origin history without mutating tab displayMode or PREFIX_FILE_SCROLL', async () => {
    const md = '# Intro\n\nBody text\n\n## Details\n\nMore text\n'
    readFileImpl.mockResolvedValueOnce(textResp(md))
    const onDisplayModeChange = vi.fn()
    const [visible, setVisible] = createSignal(true)
    let handle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined

    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/doc.md"
        displayMode="render"
        onDisplayModeChange={onDisplayModeChange}
        visible={visible()}
        onRegisterHistoryHandle={(h) => { handle = h }}
      />
    ))
    await settleWorkerReplies()

    expect(handle).toBeDefined()
    expect(handle?.capture()).toMatchObject({ kind: 'file', filePath: '/repo/doc.md' })

    // Restoring an unrendered Markdown line (blank line 2) in render mode must suppress onRequestDisplayMode
    // via origin === 'history' so Hub presentation is never mutated.
    handle?.restore({ kind: 'file', filePath: '/repo/doc.md', lineRange: { startLine: 2, endLine: 2 } })
    await settleWorkerReplies()
    expect(onDisplayModeChange).not.toHaveBeenCalled()

    // Restoring a fragment highlights the anchor locally.
    handle?.restore({ kind: 'file', filePath: '/repo/doc.md', fragment: 'details' })
    await waitFor(() => {
      expect(view.container.querySelector(`h2[data-md-anchor="details"][${MARKDOWN_ANCHOR_TARGET_ATTRIBUTE}]`)).not.toBeNull()
    })
    expect(onDisplayModeChange).not.toHaveBeenCalled()

    // While hidden, capture() returns undefined so hidden tabs never overwrite anchors with zeroed DOM metrics.
    setVisible(false)
    expect(handle?.capture()).toBeUndefined()
    view.unmount()

    // Restoring a lineRange on an SVG file in render mode also suppresses onRequestDisplayMode.
    const svg = '<svg xmlns="http://www.w3.org/2000/svg">\n  <rect width="10" height="10" />\n  <circle r="4" />\n</svg>\n'
    readFileImpl.mockResolvedValueOnce(textResp(svg))
    const createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:svg-history-test')
    const revokeObjectUrlSpy = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const svgDisplayModeChange = vi.fn()
    let svgHandle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    try {
      const svgView = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/icon.svg"
          displayMode="render"
          onDisplayModeChange={svgDisplayModeChange}
          visible={true}
          onRegisterHistoryHandle={(h) => { svgHandle = h }}
        />
      ))
      await settleWorkerReplies()
      expect(svgHandle).toBeDefined()
      svgHandle?.restore({ kind: 'file', filePath: '/repo/icon.svg', lineRange: { startLine: 2, endLine: 2 } })
      await settleWorkerReplies()
      expect(svgDisplayModeChange).not.toHaveBeenCalled()
      svgView.unmount()
    }
    finally {
      createObjectUrlSpy.mockRestore()
      revokeObjectUrlSpy.mockRestore()
    }

    // Calling restore({ viewerPosition }) while readFileImpl is still pending applies after content resolves
    // and never mutates the persisted PREFIX_FILE_SCROLL entry.
    const deferredKey = `${PREFIX_FILE_SCROLL}["w1","/repo/deferred.ts","working","","text"]`
    sessionStorageSet(deferredKey, { outer: { top: 999, left: 0 } })
    const pendingRead = deferred<ReturnType<typeof textResp>>()
    readFileImpl.mockImplementationOnce(() => pendingRead.promise)
    let deferredHandle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const deferredView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/deferred.ts"
        visible={true}
        onRegisterHistoryHandle={(h) => { deferredHandle = h }}
      />
    ))
    expect(deferredHandle).toBeDefined()
    deferredHandle?.restore({
      kind: 'file',
      filePath: '/repo/deferred.ts',
      viewerPosition: { outer: { top: 240, left: 0 } },
    })

    const deferredLines = Array.from({ length: 40 }, (_, i) => `const line_${i + 1} = ${i + 1}`).join('\n')
    pendingRead.resolve(textResp(deferredLines))
    await settleWorkerReplies()
    const deferredContentEl = deferredView.container.querySelector<HTMLDivElement>('[data-testid="file-viewer-content"]')!
    await waitFor(() => {
      expect(deferredContentEl.scrollTop).toBe(240)
    })
    expect(sessionStorageGet(deferredKey)).toEqual({ outer: { top: 999, left: 0 } })
    deferredView.unmount()

    // Restoring viewerPosition in diff mode updates the diff scroll container without mutating PREFIX_FILE_SCROLL.
    const diffKey = `${PREFIX_FILE_SCROLL}["w1","/repo/diff.ts","unified-diff","head-vs-working","diff"]`
    const oldText = Array.from({ length: 30 }, (_, i) => `const item_${i + 1} = ${i + 1}`).join('\n')
    const newText = Array.from({ length: 30 }, (_, i) => i === 2 ? 'const item_3 = 300' : `const item_${i + 1} = ${i + 1}`).join('\n')
    readFileImpl.mockImplementation(async (_, request) => {
      const full = textResp(newText)
      return request.limit === 1n
        ? { ...full, content: full.content.slice(0, 1) }
        : full
    })
    readGitFileImpl.mockResolvedValue({
      exists: true,
      content: new TextEncoder().encode(oldText),
      totalSize: BigInt(oldText.length),
      blobOid: 'diff-oid',
    })
    let diffHandle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const diffView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/diff.ts"
        fileViewMode="unified-diff"
        gitFileStatus={{
          path: '/repo/diff.ts',
          stagedStatus: GitFileStatusCode.UNSPECIFIED,
          unstagedStatus: GitFileStatusCode.MODIFIED,
        } as never}
        visible={true}
        onRegisterHistoryHandle={(h) => { diffHandle = h }}
      />
    ))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(diffHandle?.capture()).toMatchObject({ kind: 'file', filePath: '/repo/diff.ts' })
    })
    sessionStorageSet(diffKey, { outer: { top: 888, left: 0 } })
    diffHandle?.restore({
      kind: 'file',
      filePath: '/repo/diff.ts',
      viewerPosition: { outer: { top: 180, left: 0 } },
    })
    const diffContentEl = diffView.container.querySelector<HTMLDivElement>('[data-testid="file-viewer-content"]')!
    await waitFor(() => {
      expect(diffContentEl.scrollTop).toBe(180)
    })
    expect(sessionStorageGet(diffKey)).toEqual({ outer: { top: 888, left: 0 } })
    diffView.unmount()
  })

  it('preserves a queued history lineRange restore when filePath hydrates from empty string after reload', async () => {
    const sampleText = Array.from({ length: 40 }, (_, i) => `export const value_${i + 1} = ${i + 1}`).join('\n')
    readFileImpl.mockResolvedValue(textResp(sampleText))
    const [filePath, setFilePath] = createSignal('')
    let handle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath={filePath()}
        visible={true}
        onRegisterHistoryHandle={(h) => { handle = h }}
      />
    ))

    expect(handle).toBeDefined()
    handle?.restore({
      kind: 'file',
      filePath: '/repo/sample.ts',
      lineRange: { startLine: 32, endLine: 35 },
    })

    // Simulate Worker payload hydration resolving the tab's encrypted file path after restore ran.
    setFilePath('/repo/sample.ts')
    await settleWorkerReplies()

    await waitFor(() => {
      const selected = queryAllComposed(view.container, '[data-line][data-selected-line]')
      expect(selected.map(el => el.getAttribute('data-line-num'))).toEqual(['32', '33', '34', '35'])
    })

    // Switching from one hydrated path to another still clears any pending history target.
    const otherRead = deferred<ReturnType<typeof textResp>>()
    readFileImpl.mockImplementationOnce(() => otherRead.promise)
    handle?.restore({
      kind: 'file',
      filePath: '/repo/sample.ts',
      lineRange: { startLine: 10, endLine: 12 },
    })
    setFilePath('/repo/other.ts')
    otherRead.resolve(textResp(sampleText))
    await settleWorkerReplies()
    await waitFor(() => {
      expect(queryAllComposed(view.container, '[data-line][data-selected-line]')).toHaveLength(0)
    })

    view.unmount()
  })

  it('returns undefined from capture() while FileViewer is unmeasured under a pending navigationTarget', () => {
    const pendingRead = deferred<ReturnType<typeof textResp>>()
    readFileImpl.mockImplementationOnce(() => pendingRead.promise)
    let handle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/unmeasured.ts"
        visible={true}
        navigationTarget={{ lineRange: { startLine: 10, endLine: 12 }, nonce: 1 }}
        onRegisterHistoryHandle={(h) => { handle = h }}
      />
    ))

    expect(handle).toBeDefined()
    expect(handle?.capture()).toBeUndefined()
    view.unmount()
  })

  it('suppresses warning toasts on stale history restores while still warning on user navigation targets', async () => {
    const text = 'line 1\nline 2\nline 3\n'
    readFileImpl.mockResolvedValueOnce(textResp(text))
    let textHandle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const [navTarget, setNavTarget] = createSignal<import('~/lib/linkFragments').FileNavigationTarget | undefined>(undefined)
    const onConsumed = vi.fn()
    const textView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/short.ts"
        visible={true}
        navigationTarget={navTarget()}
        onNavigationConsumed={onConsumed}
        onRegisterHistoryHandle={(h) => { textHandle = h }}
      />
    ))
    await settleWorkerReplies()

    // Stale history line past EOF consumes silently with no warning toast.
    textHandle?.restore({ kind: 'file', filePath: '/repo/short.ts', lineRange: { startLine: 99, endLine: 99 } })
    await settleWorkerReplies()
    expect(showWarnToastMock).not.toHaveBeenCalled()
    expect(onConsumed).not.toHaveBeenCalled()

    // Explicit user navigation target past EOF still warns and reports the external nonce.
    setNavTarget({ lineRange: { startLine: 99, endLine: 99 }, nonce: 7 })
    await waitFor(() => {
      expect(showWarnToastMock).toHaveBeenCalledWith('Line 99 is out of range (file has 3 lines)')
    })
    expect(onConsumed).toHaveBeenCalledExactlyOnceWith(7)
    textView.unmount()

    // Stale Markdown fragment history restore also consumes silently.
    showWarnToastMock.mockClear()
    readFileImpl.mockResolvedValueOnce(textResp('# Heading\n\nBody\n'))
    let mdHandle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const mdView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/readme.md"
        displayMode="render"
        visible={true}
        onRegisterHistoryHandle={(h) => { mdHandle = h }}
      />
    ))
    await settleWorkerReplies()
    mdHandle?.restore({ kind: 'file', filePath: '/repo/readme.md', fragment: 'removed-heading' })
    await settleWorkerReplies()
    expect(showWarnToastMock).not.toHaveBeenCalled()
    mdView.unmount()
  })

  it('clears >1 MiB search windows on prefix history restore, reloads them for past-truncation lines, and reports FileFindBar jumps via onSubLocationJump', async () => {
    const prefixText = 'line 1 alpha\nline 2 beta\nline 3 alpha\n'
    const prefixBytes = new TextEncoder().encode(prefixText)
    // Fill a realistic 1 MiB prefix with 128-byte lines (8,192 lines, under the display line/length limits).
    const fillerLine = `${'x'.repeat(127)}\n`
    const fillerBytes = new TextEncoder().encode(fillerLine)
    const selectedPrefix = new Uint8Array(FILE_READ_LIMIT_BYTES)
    selectedPrefix.set(prefixBytes, 0)
    for (let pos = prefixBytes.length; pos < FILE_READ_LIMIT_BYTES; pos += fillerBytes.length) {
      const len = Math.min(fillerBytes.length, FILE_READ_LIMIT_BYTES - pos)
      selectedPrefix.set(fillerBytes.subarray(0, len), pos)
    }
    const bigTotalSizeNum = FILE_READ_LIMIT_BYTES + 200_000
    const bigTotalSize = BigInt(bigTotalSizeNum)
    const windowBytes = new TextEncoder().encode('line 45400 target')
    const expectedWindowStart = BigInt(Math.max(0, (FILE_READ_LIMIT_BYTES + 10_000) - 128 * 1024))

    readFileImpl.mockImplementation(async (_workerId: unknown, req: { offset?: bigint }) => {
      if (req.offset !== undefined && req.offset > 0n) {
        return {
          content: req.offset === expectedWindowStart ? windowBytes : new Uint8Array(),
          totalSize: bigTotalSize,
          modTime: '2026-01-01T00:00:00Z',
          truncated: false,
        }
      }
      return previewResp(selectedPrefix, bigTotalSizeNum, selectedPrefix)
    })

    let handle: import('~/stores/navigationHistory.types').FileHistoryHandle | undefined
    const [searchReq, setSearchReq] = createSignal<import('~/components/shell/searchHitTargets').FileSearchWindowRequest | undefined>({
      workerId: 'w1',
      filePath: '/repo/big.log',
      aroundByteOffset: FILE_READ_LIMIT_BYTES + 10_000,
      targetLine: 45400,
      nonce: 1,
    })
    const onSearchWindowConsumed = vi.fn()
    const view = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/big.log"
        visible={true}
        searchWindowRequest={searchReq()}
        onSearchWindowConsumed={onSearchWindowConsumed}
        onRegisterHistoryHandle={(h) => { handle = h }}
      />
    ))

    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.getByTestId('file-large-window-banner')).toBeInTheDocument()
      expect(queryComposed(view.container, '[data-line-num="45400"]')).not.toBeNull()
    })
    expect(onSearchWindowConsumed).toHaveBeenCalledWith(1)

    // Restore a prefix line via history -> clears the stale >1 MiB window and selects line 2.
    handle?.restore({
      kind: 'file',
      filePath: '/repo/big.log',
      lineRange: { startLine: 2, endLine: 2 },
    })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.queryByTestId('file-large-window-banner')).toBeNull()
      const selected = queryAllComposed(view.container, '[data-line][data-selected-line], [data-plain-line][data-selected-line]')
      expect(selected.map(el => el.getAttribute('data-line-num'))).toEqual(['2'])
    })

    // Restore a past-truncation line via history -> reloads the >1 MiB window and selects line 45400.
    setSearchReq(undefined)
    handle?.restore({
      kind: 'file',
      filePath: '/repo/big.log',
      lineRange: { startLine: 45400, endLine: 45400 },
    })
    await settleWorkerReplies()
    await waitFor(() => {
      expect(view.getByTestId('file-large-window-banner')).toBeInTheDocument()
      const selected = queryAllComposed(view.container, '[data-line][data-selected-line], [data-plain-line][data-selected-line]')
      expect(selected.map(el => el.getAttribute('data-line-num'))).toEqual(['45400'])
    })
    view.unmount()

    // Non-truncated FileViewer: FileFindBar match jumps report onSubLocationJump cleanly.
    readFileImpl.mockReset()
    readFileImpl.mockResolvedValue(textResp(prefixText))
    const onSubLocationJump = vi.fn()
    const smallView = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/small.ts"
        visible={true}
        onSubLocationJump={onSubLocationJump}
      />
    ))
    await settleWorkerReplies()
    fireEvent.click(smallView.getByTestId('file-find-trigger'))
    const findInput = smallView.getByTestId('file-find-input')
    fireEvent.input(findInput, { target: { value: 'alpha' } })
    await waitFor(() => {
      expect(onSubLocationJump).toHaveBeenCalledWith({
        kind: 'file',
        filePath: '/repo/small.ts',
        lineRange: { startLine: 1, endLine: 1 },
      })
    })
    fireEvent.click(smallView.getByTestId('file-find-next'))
    await waitFor(() => {
      expect(onSubLocationJump).toHaveBeenCalledWith({
        kind: 'file',
        filePath: '/repo/small.ts',
        lineRange: { startLine: 3, endLine: 3 },
      })
    })
    smallView.unmount()
  })
})
