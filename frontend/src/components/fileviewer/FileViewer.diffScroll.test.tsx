import { create } from '@bufbuild/protobuf'
import { render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { queryDiffChangeElements } from '~/components/chat/diff'
import { requestComputedDiff } from '~/components/chat/diff/diffWorkerClient'
import { FileViewer } from '~/components/fileviewer/FileViewer'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { GitFileStatusCode, GitFileStatusEntrySchema } from '~/generated/proto/leapmux/v1/common_pb'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { holdPierrePostRender } from '~/test-support/pierrePostRender'
import { installControllableResizeObserver, triggerResizeObserverForSync } from '~/test-support/resizeObserverStub'
import { queryComposed } from '~/test-support/shadowDomQueries'
import { previewResp } from '~/test-support/workerRpcMocks'
import { content as scrollContainerClass, topBarHeightVar } from './FileViewer.css'
import '~/test-support/preloadPierreSurface'

// ---------------------------------------------------------------------------
// The scroll position of a diff on the browser path
//
// A Worker exists here, so the real diff client sends each diff to the stand-in
// worker, and a reply re-runs only the consumers that wait for one. A viewer
// whose diff is ready must keep the position that the user scrolled to when the
// diff of another consumer arrives.
// ---------------------------------------------------------------------------

const metadata = vi.fn()
const readGitFileImpl = vi.fn()

vi.mock('~/api/workerRpc', () => ({
  workerArtifact: {
    listArtifacts: vi.fn().mockResolvedValue({ artifacts: [], nextCursor: '' }),
    publishArtifact: vi.fn(),
  },
  workerFile: {
    statFile: vi.fn(),
    readFile: vi.fn(async () => previewResp(new TextEncoder().encode('working'))),
  },
  workerGit: {
    getGitFileMetadata: (...args: unknown[]) => metadata(...args),
    readGitFile: (...args: unknown[]) => readGitFileImpl(...args),
  },
}))

vi.mock('~/lib/fileDownload', () => ({
  downloadFileFromWorker: vi.fn(),
  saveFileAs: vi.fn(),
  saveFileToDownloads: vi.fn(),
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
    setRevealAfterDownload: () => {},
  }),
}))

vi.mock('~/api/platformBridge', async () => {
  const { platformBridgeFileSaveStubs } = await import('~/test-support/saveActionsMocks')
  return {
    desktopHub: () => null,
    isTauriApp: () => false,
    platformBridge: {
      revealInFileManager: () => Promise.resolve(),
      ...platformBridgeFileSaveStubs(),
    },
  }
})

afterEach(() => {
  resetPierreWorkerPoolForTests()
  readGitFileImpl.mockReset()
  metadata.mockReset()
  vi.mocked(workerFile.readFile).mockClear()
})

/** The gaps above and below the floating bar. */
const BAR_GAPS_PX = floatingToolbarClearancePx - DESIGN_TOKENS.richCard.floatingToolbarButtonPx

/** Lines `row 1` to `row <count>`, each with its newline. */
function rows(count: number): string {
  return Array.from({ length: count }, (_, i) => `row ${i + 1}\n`).join('')
}

/**
 * Give the viewer a layout, because jsdom has none: a viewport of `height` pixels, and lines of 20
 * pixels each, below the room that the viewer reserves for its floating bar.
 */
function layOutLines(scroller: HTMLElement, height: number) {
  const viewer = scroller.closest<HTMLElement>(`[style*="${topBarHeightVar}"]`)!
  const barRoom = () => Number.parseFloat(viewer.style.getPropertyValue(topBarHeightVar)) + BAR_GAPS_PX
  Object.defineProperty(scroller, 'clientHeight', { configurable: true, value: height })
  const spy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    // A line has its row in the unified layout first, and then its row in the split one.
    const rows = this.getAttribute('data-line-index')?.split(',')
    if (this === scroller || !rows)
      return new DOMRect(0, 0, 800, height)
    const row = Number(rows[diffTypeOf(scroller) === 'split'
      ? 1
      : 0])
    return new DOMRect(0, barRoom() + row * 20 - scroller.scrollTop, 800, 20)
  })
  return {
    topOf: (line: HTMLElement) => line.getBoundingClientRect().top,
    restore: () => spy.mockRestore(),
  }
}

function diffTypeOf(scroller: HTMLElement): string | null {
  return queryComposed(scroller, 'pre[data-diff]')?.getAttribute('data-diff-type') ?? null
}

describe('FileViewer diff mode', () => {
  it('refreshes both Git stamps even when the status stays unchanged', async () => {
    vi.useFakeTimers()
    try {
      let head = {
        text: 'head A',
        oid: 'a'.repeat(40),
      }
      let staged = {
        text: 'staged B',
        oid: 'b'.repeat(40),
      }
      readGitFileImpl.mockImplementation(async (_worker, request) => {
        const version = request.ref === GitFileRef.HEAD
          ? head
          : staged
        const content = new TextEncoder().encode(version.text)
        return {
          exists: true,
          content: content.slice(0, Number(request.limit)),
          totalSize: BigInt(content.length),
          blobOid: version.oid,
        }
      })
      metadata.mockImplementation(async () => ({
        head: {
          exists: true,
          blobOid: head.oid,
          totalSize: BigInt(head.text.length),
        },
        staged: {
          exists: true,
          blobOid: staged.oid,
          totalSize: BigInt(staged.text.length),
        },
      }))
      const status = create(GitFileStatusEntrySchema, { path: 'a', stagedStatus: GitFileStatusCode.MODIFIED })
      render(() => <FileViewer workerId="one" filePath="/a" fileViewMode="unified-diff" fileDiffBase="head-vs-staged" gitFileStatus={status} />)
      await vi.advanceTimersByTimeAsync(0)
      readGitFileImpl.mockClear()
      head = {
        text: 'head C',
        oid: 'c'.repeat(40),
      }
      staged = {
        text: 'staged D',
        oid: 'd'.repeat(40),
      }
      await vi.advanceTimersByTimeAsync(2000)
      const requests = readGitFileImpl.mock.calls.map(([, request]) => request)
      expect(metadata).toHaveBeenCalledExactlyOnceWith('one', { path: '/a' }, expect.anything())
      expect(requests.filter(request => request.limit === 1n)).toEqual([])
      const replacements = requests.filter(request => request.limit !== 1n)
      expect(replacements).toHaveLength(2)
      expect(replacements).toEqual(expect.arrayContaining([
        expect.objectContaining({ ref: GitFileRef.HEAD, expectedBlobOid: head.oid }),
        expect.objectContaining({ ref: GitFileRef.STAGED, expectedBlobOid: staged.oid }),
      ]))
      expect(workerFile.readFile).not.toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it.each([
    { mode: 'unified-diff', top: 480 },
    { mode: 'split-diff', top: 120 },
  ] as const)('restores $mode after recomputation, paint and an equal pair', async ({ mode, top }) => {
    vi.useFakeTimers()
    try {
      const computed = holdWorkerReplies('components/chat/diff/diffWorker.ts')
      const paints = holdPierrePostRender()
      const head = rows(80)
      const patch = (edits: readonly (readonly [number, string])[]) => edits.reduce(
        (text, [line, value]) => text.replace(`row ${line}\n`, `${value}\n`),
        head,
      )
      const initial = patch([
        [30, `first ${mode}`],
      ])
      const expanded = patch([
        [18, `upper ${mode}`],
        [62, `lower ${mode}`],
      ])
      const sameCount = patch([
        [19, `upper next ${mode}`],
        [67, `lower next ${mode}`],
      ])
      const recovered = patch([
        [44, `recovered ${mode}`],
      ])
      const oid = new Map([
        head,
        initial,
        expanded,
        sameCount,
        recovered,
      ].map((text, index) => [
        text,
        String(index).repeat(40),
      ]))
      let staged = initial
      readGitFileImpl.mockImplementation(async (_, request) => {
        const value = request.ref === GitFileRef.HEAD
          ? head
          : staged
        const contents = new TextEncoder().encode(value)
        return {
          exists: true,
          content: contents.slice(0, Number(request.limit)),
          totalSize: BigInt(contents.length),
          blobOid: oid.get(value)!,
        }
      })
      metadata.mockImplementation(async () => ({
        head: {
          exists: true,
          blobOid: oid.get(head),
          totalSize: BigInt(head.length),
        },
        staged: {
          exists: true,
          blobOid: oid.get(staged),
          totalSize: BigInt(staged.length),
        },
      }))
      const [base, setBase] = createSignal<'head-vs-staged' | 'head-vs-working'>('head-vs-staged')
      render(() => (
        <FileViewer workerId="one" filePath="/live-diff.txt" fileViewMode={mode} fileDiffBase={base()} />
      ))
      const scroller = screen.getByTestId('file-viewer-content')
      const changes = () => queryDiffChangeElements(scroller).map(element => element.textContent)
      await vi.advanceTimersByTimeAsync(0)
      await computed.releaseNext()
      expect(paints.pending()).toBeGreaterThan(0)
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toContain(`first ${mode}`)
      expect(changes()).toHaveLength(2)
      scroller.scrollTop = top

      staged = expanded
      await vi.advanceTimersByTimeAsync(2000)
      expect(changes()).toContain(`first ${mode}`)
      expect(scroller.scrollTop).toBe(top)
      await computed.releaseNext()
      expect(paints.pending()).toBeGreaterThan(0)
      scroller.scrollTop = 12
      await vi.advanceTimersByTimeAsync(50)
      expect(scroller.scrollTop).toBe(12)
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toHaveLength(4)
      expect(changes()).toContain(`lower ${mode}`)
      expect(scroller.scrollTop).toBe(top)

      staged = sameCount
      await vi.advanceTimersByTimeAsync(2000)
      expect(changes()).toContain(`lower ${mode}`)
      await computed.releaseNext()
      expect(paints.pending()).toBeGreaterThan(0)
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toHaveLength(4)
      expect(changes()).toContain(`lower next ${mode}`)
      expect(scroller.scrollTop).toBe(top)

      staged = head
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('equal-versions-notice')).toBeVisible()
      expect(changes()).toEqual([])
      scroller.scrollTop = 0
      staged = recovered
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('equal-versions-notice')).toBeVisible()
      await computed.releaseNext()
      expect(paints.pending()).toBeGreaterThan(0)
      await vi.advanceTimersByTimeAsync(50)
      expect(scroller.scrollTop).toBe(0)
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toHaveLength(2)
      expect(changes()).toContain(`recovered ${mode}`)
      expect(scroller.scrollTop).toBe(top)

      const working = `working ${mode}`
      const workingReply = previewResp(new TextEncoder().encode(working))
      vi.mocked(workerFile.readFile).mockResolvedValueOnce(workingReply).mockResolvedValueOnce(workingReply)
      setBase('head-vs-working')
      await vi.advanceTimersByTimeAsync(0)
      await computed.releaseNext()
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toContain(working)
      scroller.scrollTop = 0

      setBase('head-vs-staged')
      await vi.advanceTimersByTimeAsync(0)
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toContain(`recovered ${mode}`)
      expect(scroller.scrollTop).toBe(top)

      setBase('head-vs-working')
      await vi.advanceTimersByTimeAsync(0)
      scroller.scrollTop = 19
      paints.releasePending()
      await vi.advanceTimersByTimeAsync(50)
      expect(changes()).toContain(working)
      expect(scroller.scrollTop).toBe(0)
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('keeps the selected staged diff while the file has no status entry', async () => {
    const onFileViewModeChange = vi.fn()
    const bytes = new TextEncoder().encode('unchanged content')
    readGitFileImpl.mockResolvedValue({
      exists: true,
      content: bytes,
      totalSize: BigInt(bytes.length),
    })
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/clean.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        onFileViewModeChange={onFileViewModeChange}
      />
    ))

    await waitFor(() => expect(readGitFileImpl.mock.calls.map(([, request]) => request.ref)).toEqual([
      GitFileRef.HEAD,
      GitFileRef.STAGED,
    ]))
    expect(screen.getByRole('button', { name: 'Unified' })).toBeVisible()
    expect(onFileViewModeChange).not.toHaveBeenCalled()
  })

  it('keeps the scroll position when the diff of another consumer arrives', async () => {
    const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
    const posted = recordWorkerRequests('components/chat/diff/diffWorker.ts')
    const head = rows(60)
    const staged = head.replace('row 30\n', 'row 30 changed\n')
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
        ? head
        : staged)
      return {
        exists: true,
        content,
        totalSize: BigInt(content.length),
      }
    })
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'notes.txt' } as never}
      />
    ))
    const scrolledTo: number[] = []
    let scrollTop = 0
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value
        scrolledTo.push(value)
      },
    })

    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    await settleWorkerReplies()
    expect(posted.some(req => req.type === 'diff' && req.input.kind === 'texts' && req.input.oldText === head)).toBe(true)
    await hold.releaseNext()

    await waitFor(() => {
      expect(queryDiffChangeElements(scroller).length).toBeGreaterThan(0)
    })
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scrolledTo, 'the viewer scrolls to the first change once its diff is ready').toHaveLength(1)

    // The user scrolls, and another consumer's diff arrives.
    scrollTop = 480
    const other = { kind: 'texts' as const, oldText: 'other\n', newText: 'another\n' }
    expect(requestComputedDiff(other)).toBeUndefined()
    await hold.releaseNext()
    expect(requestComputedDiff(other), 'the other diff arrived').toBeDefined()
    await new Promise(resolve => requestAnimationFrame(resolve))

    expect(scrolledTo).toHaveLength(1)
    expect(scroller.scrollTop).toBe(480)
  })

  it('shows its loading state while the diff worker computes, then scrolls to the first change', async () => {
    const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
    const head = rows(60)
    const staged = head.replaceAll('row', 'line')
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
        ? head
        : staged)
      return {
        exists: true,
        content,
        totalSize: BigInt(content.length),
      }
    })
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/rewritten.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'rewritten.txt' } as never}
      />
    ))
    const scrolledTo: number[] = []
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => 0,
      set: (value: number) => {
        scrolledTo.push(value)
      },
    })

    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    await settleWorkerReplies()

    expect(screen.getByText('Loading…')).toBeInTheDocument()
    expect(scrolledTo).toEqual([])

    await hold.release()
    await waitFor(() => {
      expect(screen.queryByText('Loading…')).not.toBeInTheDocument()
      expect(queryDiffChangeElements(scroller).length).toBeGreaterThan(0)
    })
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scrolledTo).toHaveLength(1)
  })

  it('toggles unified and split in place and preserves scroll position per layout', async () => {
    const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
    const head = rows(80)
    const staged = head.replaceAll('row', 'entry')
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
        ? head
        : staged)
      return {
        exists: true,
        content,
        totalSize: BigInt(content.length),
      }
    })
    const [mode, setMode] = createSignal<'unified-diff' | 'split-diff'>('unified-diff')
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/switched.txt"
        fileViewMode={mode()}
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'switched.txt' } as never}
      />
    ))
    let scrollTop = 0
    const scrolledTo: number[] = []
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value
        scrolledTo.push(value)
      },
    })

    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    await settleWorkerReplies()
    await hold.release()

    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('single')
    })
    await new Promise(resolve => requestAnimationFrame(resolve))

    scrollTop = 480
    scrolledTo.length = 0
    setMode('split-diff')
    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('split')
    })
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument()
    expect(scroller.querySelectorAll('[data-file-diff]')).toHaveLength(1)
    await new Promise(resolve => requestAnimationFrame(resolve))
    // The split layout has no saved position, so the viewer scrolls to its first change.
    expect(scrolledTo).toHaveLength(1)

    // Another position in the split layout, so that the viewer can restore 480 only from its own record.
    scrollTop = 120
    setMode('unified-diff')
    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('single')
    })
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scroller.scrollTop).toBe(480)

    setMode('split-diff')
    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('split')
    })
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scroller.scrollTop).toBe(120)
  })

  // The tile passes each prop of the viewer through a getter over the whole tab
  // object (see TileRenderer), and a patch of one field replaces that object. So
  // a switch of the view mode re-reads the worker and the path too, with the
  // same values, and so does every later patch of the tab.
  it('reads no version again, shows no loading state, and keeps the reader\'s position, when the tab that holds it changes', async () => {
    const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
    const head = rows(80)
    const staged = head.replaceAll('row', 'item')
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
        ? head
        : staged)
      return {
        exists: true,
        content,
        totalSize: BigInt(content.length),
      }
    })
    const tabWith = (fileViewMode: 'unified-diff' | 'split-diff') => ({
      workerId: 'w1',
      filePath: '/repo/tabbed.txt',
      fileViewMode,
    })
    const [tab, setTab] = createSignal(tabWith('unified-diff'))
    const { container } = render(() => (
      <FileViewer
        workerId={tab().workerId}
        filePath={tab().filePath}
        fileViewMode={tab().fileViewMode}
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'tabbed.txt' } as never}
      />
    ))
    let scrollTop = 0
    const scrolledTo: number[] = []
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value
        scrolledTo.push(value)
      },
    })

    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    await settleWorkerReplies()
    await hold.release()
    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('single')
    })
    await new Promise(resolve => requestAnimationFrame(resolve))
    const readsBefore = {
      file: vi.mocked(workerFile.readFile).mock.calls.length,
      git: readGitFileImpl.mock.calls.length,
    }

    scrollTop = 480
    scrolledTo.length = 0
    setTab(tabWith('split-diff'))
    await waitFor(() => {
      expect(diffTypeOf(scroller)).toBe('split')
    })
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument()
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scrolledTo).toHaveLength(1)

    // A later patch of the tab, with the same values, restores no position again.
    scrollTop = 120
    scrolledTo.length = 0
    setTab(tabWith('split-diff'))
    await settleWorkerReplies()
    await new Promise(resolve => requestAnimationFrame(resolve))

    expect(scrolledTo).toEqual([])
    expect(screen.queryByText('Loading…')).not.toBeInTheDocument()
    expect({
      file: vi.mocked(workerFile.readFile).mock.calls.length,
      git: readGitFileImpl.mock.calls.length,
    }).toEqual(readsBefore)
  })

  it('scrolls to an early addition in split mode when a later hunk deletes a line', async () => {
    const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
    const head = rows(80)
    const staged = head
      .replace('row 10\n', 'row 10\ninserted early\n')
      .replace('row 70\n', '')
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
        ? head
        : staged)
      return {
        exists: true,
        content,
        totalSize: BigInt(content.length),
      }
    })
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/split-order.txt"
        fileViewMode="split-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'split-order.txt' } as never}
      />
    ))
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    const layout = layOutLines(scroller, 400)
    try {
      await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
      await settleWorkerReplies()
      await hold.release()

      await waitFor(() => {
        expect(diffTypeOf(scroller)).toBe('split')
        expect(queryDiffChangeElements(scroller)).toHaveLength(2)
      })
      await new Promise(resolve => requestAnimationFrame(resolve))

      const [first, last] = queryDiffChangeElements(scroller)
      expect(first!.getAttribute('data-line-type')).toBe('change-addition')
      expect(last!.getAttribute('data-line-type')).toBe('change-deletion')
      expect(scroller.scrollTop).toBeGreaterThan(0)
      expect(layout.topOf(first!), 'the first change stands below the floating bar').toBe(floatingToolbarClearancePx)
      expect(layout.topOf(last!)).toBeGreaterThan(400)
    }
    finally {
      layout.restore()
    }
  })

  describe('below its floating bar', () => {
    const originalResizeObserver = globalThis.ResizeObserver
    beforeEach(installControllableResizeObserver)
    afterEach(() => {
      globalThis.ResizeObserver = originalResizeObserver
    })

    const TWO_ROWS_PX = 64

    /** Open a diff of 80 lines in a viewport of 400 pixels. The bar has `barHeight` before the diff arrives. */
    async function openDiff(edit: (text: string) => string, barHeight: number) {
      const hold = holdWorkerReplies('components/chat/diff/diffWorker.ts')
      const head = rows(80)
      readGitFileImpl.mockImplementation(async (_: unknown, request: { ref: number }) => {
        const content = new TextEncoder().encode(request.ref === GitFileRef.HEAD
          ? head
          : edit(head))
        return { exists: true, content, totalSize: BigInt(content.length) }
      })
      const { container } = render(() => (
        <FileViewer workerId="w1" filePath="/repo/tall.txt" fileViewMode="unified-diff" fileDiffBase="head-vs-staged" gitFileStatus={{ path: 'tall.txt' } as never} />
      ))
      const bar = screen.getByTestId('file-viewer-top-bar')
      const resizeBar = (height: number) => {
        Object.defineProperty(bar, 'offsetHeight', { configurable: true, value: height })
        triggerResizeObserverForSync(bar)
      }
      resizeBar(barHeight)
      const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
      const layout = layOutLines(scroller, 400)
      onTestFinished(layout.restore)
      await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
      await settleWorkerReplies()
      await hold.release()
      await waitFor(() => expect(queryDiffChangeElements(scroller).length).toBeGreaterThan(0))
      await new Promise(resolve => requestAnimationFrame(resolve))
      const changes = queryDiffChangeElements(scroller)
      return { scroller, resizeBar, topOf: layout.topOf, first: changes[0]!, last: changes.at(-1)! }
    }

    /** More changed lines than the viewport shows, after 20 equal ones. */
    const changeMany = (text: string) => text.replace(/row (?:2[1-9]|[3-6]\d)\n/g, line => `new ${line}`)

    it.each([
      ['a bar with one row', DESIGN_TOKENS.richCard.floatingToolbarButtonPx],
      ['a bar that wraps in a narrow tile', TWO_ROWS_PX],
    ])('opens a diff that is taller than the viewport at its first change, below %s', async (_, barHeight) => {
      const { scroller, topOf, first, last } = await openDiff(changeMany, barHeight)
      expect(scroller.scrollTop).toBeGreaterThan(0)
      expect(topOf(first)).toBe(barHeight + BAR_GAPS_PX)
      expect(topOf(last)).toBeGreaterThan(400)
    })

    it('keeps the first change below a bar that wraps after the diff opened', async () => {
      const { resizeBar, topOf, first } = await openDiff(changeMany, DESIGN_TOKENS.richCard.floatingToolbarButtonPx)
      resizeBar(TWO_ROWS_PX)
      expect(topOf(first)).toBe(TWO_ROWS_PX + BAR_GAPS_PX)
    })

    /** Every line from `first` to line 70 changes, which is more than the viewport shows. */
    const changeFrom = (first: number) => (text: string) => text.replace(/row (\d+)\n/g, (line, n) => Number(n) >= first && Number(n) <= 70
      ? `new ${line}`
      : line)

    // The bar takes 80 of the 400 pixels, so the middle of the room below it stands at 240.
    it.each([
      ['on line 3', 3, 0],
      ['at the middle of the room', 9, 0],
      ['one line below the middle', 10, 180],
    ])('opens a tall diff whose first change stands %s of the file', async (_, line, scrollTop) => {
      const { scroller, topOf, first, last } = await openDiff(changeFrom(line), TWO_ROWS_PX)
      expect(scroller.scrollTop).toBe(scrollTop)
      expect(topOf(first)).toBe(TWO_ROWS_PX + BAR_GAPS_PX + (line - 1) * 20 - scrollTop)
      expect(topOf(last)).toBeGreaterThan(400)
    })

    it('centers a short change in the room below the bar', async () => {
      const { topOf, first, last } = await openDiff(text => text.replace('row 40\n', 'changed\n'), TWO_ROWS_PX)
      const above = topOf(first) - (TWO_ROWS_PX + BAR_GAPS_PX)
      const below = 400 - (topOf(last) + 20)
      expect(above).toBe(below)
      expect(above).toBeGreaterThan(0)
    })
  })
})
