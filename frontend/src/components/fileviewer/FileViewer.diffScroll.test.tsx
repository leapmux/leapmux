import { render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile } from '~/api/workerRpc'
import { queryDiffChangeElements } from '~/components/chat/diff'
import { requestComputedDiff } from '~/components/chat/diff/diffWorkerClient'
import { FileViewer } from '~/components/fileviewer/FileViewer'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { holdWorkerReplies, recordWorkerRequests, settleWorkerReplies } from '~/test-support/fakeWorker'
import { queryComposed } from '~/test-support/shadowDomQueries'
import { previewResp } from '~/test-support/workerRpcMocks'
import { content as scrollContainerClass } from './FileViewer.css'
import '~/test-support/preloadPierreSurface'

// ---------------------------------------------------------------------------
// The scroll position of a diff on the browser path
//
// A Worker exists here, so the real diff client sends each diff to the stand-in
// worker, and a reply re-runs only the consumers that wait for one. A viewer
// whose diff is ready must keep the position that the user scrolled to when the
// diff of another consumer arrives.
// ---------------------------------------------------------------------------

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
  vi.mocked(workerFile.readFile).mockClear()
})

/** Lines `row 1` to `row <count>`, each with its newline. */
function rows(count: number): string {
  return Array.from({ length: count }, (_, i) => `row ${i + 1}\n`).join('')
}

function diffTypeOf(scroller: HTMLElement): string | null {
  return queryComposed(scroller, 'pre[data-diff]')?.getAttribute('data-diff-type') ?? null
}

describe('FileViewer diff mode', () => {
  it('refreshes both Git stamps even when the status stays unchanged', async () => {
    vi.useFakeTimers()
    try {
      let revision = 'A'
      readGitFileImpl.mockImplementation(async (_worker, request) => {
        const value = request.ref === GitFileRef.HEAD
          ? 'head'
          : revision
        const content = new TextEncoder().encode(value)
        return {
          exists: true,
          content: content.slice(0, Number(request.limit)),
          totalSize: BigInt(content.length),
          blobOid: value.repeat(40).slice(0, 40),
        }
      })
      render(() => <FileViewer workerId="one" filePath="/a" fileViewMode="unified-diff" fileDiffBase="head-vs-staged" />)
      await vi.advanceTimersByTimeAsync(0)
      revision = 'B'
      await vi.advanceTimersByTimeAsync(2000)
      expect(readGitFileImpl.mock.calls.filter(([, request]) => request.limit === 1n)).toHaveLength(2)
      expect(readGitFileImpl.mock.calls.at(-1)?.[1]).toMatchObject({
        ref: GitFileRef.STAGED,
        expectedBlobOid: 'B'.repeat(40),
      })
      expect(workerFile.readFile).not.toHaveBeenCalled()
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

    expect(screen.getByText('Loading...')).toBeInTheDocument()
    expect(scrolledTo).toEqual([])

    await hold.release()
    await waitFor(() => {
      expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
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
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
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
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
    await new Promise(resolve => requestAnimationFrame(resolve))
    expect(scrolledTo).toHaveLength(1)

    // A later patch of the tab, with the same values, restores no position again.
    scrollTop = 120
    scrolledTo.length = 0
    setTab(tabWith('split-diff'))
    await settleWorkerReplies()
    await new Promise(resolve => requestAnimationFrame(resolve))

    expect(scrolledTo).toEqual([])
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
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
    let scrollTop = 0
    const scrolledTo: number[] = []
    const scroller = container.querySelector<HTMLElement>(`.${scrollContainerClass}`)!
    Object.defineProperty(scroller, 'clientHeight', {
      configurable: true,
      get: () => 400,
    })
    Object.defineProperty(scroller, 'scrollTop', {
      configurable: true,
      get: () => scrollTop,
      set: (value: number) => {
        scrollTop = value
        scrolledTo.push(value)
      },
    })

    const originalGetBoundingClientRect = HTMLElement.prototype.getBoundingClientRect
    const rectSpy = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this === scroller) {
        return {
          top: 0,
          bottom: 400,
          left: 0,
          right: 800,
          width: 800,
          height: 400,
          x: 0,
          y: 0,
          toJSON: () => ({}),
        } as DOMRect
      }
      if (this.hasAttribute('data-line')) {
        const raw = this.getAttribute('data-line-index') ?? ''
        const splitIndex = Number(raw.split(',')[1])
        if (Number.isInteger(splitIndex) && splitIndex >= 0) {
          const top = splitIndex * 20
          return {
            top,
            bottom: top + 20,
            left: 0,
            right: 400,
            width: 400,
            height: 20,
            x: 0,
            y: top,
            toJSON: () => ({}),
          } as DOMRect
        }
      }
      return originalGetBoundingClientRect.call(this)
    })

    try {
      await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
      await settleWorkerReplies()
      await hold.release()

      await waitFor(() => {
        expect(diffTypeOf(scroller)).toBe('split')
        expect(queryDiffChangeElements(scroller)).toHaveLength(2)
      })
      await new Promise(resolve => requestAnimationFrame(resolve))

      const changes = queryDiffChangeElements(scroller)
      const earlyAddition = changes.find(el => el.getAttribute('data-line-type') === 'change-addition')!
      const lateDeletion = changes.find(el => el.getAttribute('data-line-type') === 'change-deletion')!
      const earlyTop = earlyAddition.getBoundingClientRect().top
      const lateTop = lateDeletion.getBoundingClientRect().top

      expect(earlyTop).toBeGreaterThan(0)
      expect(lateTop).toBeGreaterThan(earlyTop + 400)
      expect(scrolledTo).toEqual([earlyTop])
      expect(changes[0]).toBe(earlyAddition)
      expect(changes.at(-1)).toBe(lateDeletion)
    }
    finally {
      rectSpy.mockRestore()
    }
  })
})
