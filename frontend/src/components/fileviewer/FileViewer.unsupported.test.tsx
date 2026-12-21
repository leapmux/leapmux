import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { DIFF_DRAWN_LINE_LIMIT } from '~/components/chat/diff/diffBuilder'
import { LINE_DIFF_MAX_EDITS } from '~/components/chat/diff/diffCompute'
import { VERSION_DIFF_MAX_EDITS } from '~/components/fileviewer/versionDiff'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { GitFileRef } from '~/generated/proto/leapmux/v1/git_pb'
import { PREFIX_FILE_SCROLL, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { formatBytes } from '~/lib/formatBytes'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { deferred, settle } from '~/test-support/async'
import { holdComputedDiffs, requestedDiffInputs, resetHeldComputedDiffs } from '~/test-support/heldComputedDiffs'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { composedTextContent, queryAddedDiffLines, queryAllComposed, queryRemovedDiffLines } from '~/test-support/shadowDomQueries'
import { previewResp, readResp, statResp } from '~/test-support/workerRpcMocks'

const statFileImpl = vi.fn()
const readFileImpl = vi.fn()
const getGitFileMetadata = vi.fn()
const readGitFileImpl = vi.fn(async (..._args: unknown[]) => ({
  exists: false,
  content: new Uint8Array(),
  totalSize: 0n,
}))
const downloadImpl = vi.fn((..._args: unknown[]) => Promise.resolve())

vi.mock('~/api/workerRpc', () => ({
  workerArtifact: {
    listArtifacts: vi.fn().mockResolvedValue({ artifacts: [], nextCursor: '' }),
    publishArtifact: vi.fn(),
  },
  workerFile: {
    statFile: (...args: unknown[]) => statFileImpl(...args),
    readFile: (...args: unknown[]) => readFileImpl(...args),
  },
  workerGit: {
    getGitFileMetadata: (...args: unknown[]) => getGitFileMetadata(...args),
    // `.then` hands out a promise that the spy never saw. A vi.fn spy attaches
    // handlers to the promise it returns, which marks a rejection as handled and
    // would hide one that the viewer leaves unhandled.
    readGitFile: (...args: unknown[]) => readGitFileImpl(...args).then(resp => resp),
  },
}))

vi.mock('~/lib/fileDownload', () => ({
  downloadFileFromWorker: (...args: unknown[]) => downloadImpl(...args),
  saveFileAs: vi.fn(),
  saveFileToDownloads: vi.fn(),
}))

// Light-weight mocks for the heavy child views so we can assert which
// branch fired without dragging in syntax highlighting / virtualization.
vi.mock('~/components/fileviewer/TextFileView', () => ({
  TextFileView: (props: Parameters<typeof import('./TextFileView').TextFileView>[0]) => (
    <div ref={element => props.position?.registerPane('source', { element })} data-testid="text-view" data-text={new TextDecoder().decode(props.content)}>{props.filePath}</div>
  ),
}))
vi.mock('~/components/fileviewer/MarkdownFileView', () => ({
  MarkdownFileView: (props: { filePath: string }) => (
    <div data-testid="markdown-view">{props.filePath}</div>
  ),
}))
vi.mock('~/components/fileviewer/ImageFileView', async importOriginal => ({
  ...await importOriginal<typeof import('./ImageFileView')>(),
  ImageFileView: (props: { filePath: string, content: Uint8Array }) => (
    <div data-testid="image-view" data-first-byte={props.content[0]}>{props.filePath}</div>
  ),
}))
vi.mock('~/components/fileviewer/HexView', () => ({
  HexView: (props: { totalSize: number }) => (
    <div data-testid="hex-view">{`hex ${props.totalSize}`}</div>
  ),
}))

const showWarnToastMock = vi.fn()
vi.mock('~/components/common/Toast', () => ({
  showWarnToast: (...args: unknown[]) => showWarnToastMock(...args),
}))

// Stub the preferences context — the tests don't exercise the
// reveal-after-download flow, but FileViewer reads `revealAfterDownload`
// during render.
vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => ({
    revealAfterDownload: () => false,
    setRevealAfterDownload: () => {},
  }),
}))

// Web-mode by default — these tests target the browser anchor-click
// download flow.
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

const MAX = FILE_READ_LIMIT_BYTES
/** The read limit as the status bar and the diff notices state it. */
const CUT_SIZE = formatBytes(FILE_READ_LIMIT_BYTES)
const TRUNCATED_TEXT = `Truncated at ${CUT_SIZE}`

// The log of diff requests belongs to the whole file: a test in any describe can
// fill it, so each test starts with an empty one.
beforeEach(() => {
  resetPierreWorkerPoolForTests()
  resetHeldComputedDiffs()
})

type GitRead = Awaited<ReturnType<typeof readGitFileImpl>>

/** A whole git version of `text`, or the first `content` of a longer one when `totalSize` exceeds it. */
function gitRead(text: string, totalSize?: number): GitRead {
  const content = new TextEncoder().encode(text)
  return {
    exists: true,
    content,
    totalSize: BigInt(totalSize ?? content.length),
  }
}

/** A git read of `text` that the worker cut at the limit, as the worker answers it. */
function cutGitRead(text: string): GitRead {
  const bytes = new TextEncoder().encode(text)
  return {
    exists: true,
    content: bytes.subarray(0, MAX),
    totalSize: BigInt(bytes.length),
  }
}

/** A read of the working copy `text` that the worker cut at the limit. */
function cutWorkingRead(text: string) {
  const bytes = new TextEncoder().encode(text)
  const prefix = bytes.subarray(0, MAX)
  return previewResp(prefix, bytes.length, prefix)
}

/** The lines of a tracked file of 1,085,000 bytes: 31,000 lines of 35 bytes each, with the newline. */
const LONG_FILE_LINES = 31_000
/** Complete 35-byte lines that fit inside one read limit. */
const LONG_FILE_COMPLETE_LINES = Math.floor(MAX / 35)

/** Lines `from` to `to - 1` of the long file, without their newlines. */
function longFileLines(from: number, to: number): string[] {
  return Array.from({ length: to - from }, (_, i) => `line ${String(from + i).padStart(6, '0')} of a long tracked file`)
}

/** Lines `from` to `to - 1` of the long file, each with its newline. */
function longFile(from = 0, to = LONG_FILE_LINES): string {
  return longFileLines(from, to).map(line => `${line}\n`).join('')
}

describe('FileViewer dispatch with unsupported view', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    downloadImpl.mockReset()
    downloadImpl.mockResolvedValue(undefined)
    showWarnToastMock.mockReset()
  })

  it('refreshes binary metadata without reading bytes and follows hex changes', async () => {
    vi.useFakeTimers()
    try {
      statFileImpl.mockResolvedValueOnce(statResp(8)).mockResolvedValue(statResp(16))
      readFileImpl.mockResolvedValue(previewResp(new Uint8Array(16)))
      render(() => <FileViewer workerId="one" filePath="/repo/sample.zip" />)
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('unsupported-meta')).toHaveTextContent('16 B')
      expect(readFileImpl).not.toHaveBeenCalled()
      fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
      await vi.advanceTimersByTimeAsync(0)
      const next = new Uint8Array(16).fill(66)
      readFileImpl.mockResolvedValueOnce(previewResp(next.slice(0, 1), 16, next)).mockResolvedValue(previewResp(next))
      await vi.advanceTimersByTimeAsync(2000)
      expect(readFileImpl).toHaveBeenCalledTimes(3)
      expect(screen.getByTestId('file-show-download-view-button')).toBeVisible()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('returns an empty known binary from hex to metadata checks and offers hex again after growth', async () => {
    vi.useFakeTimers()
    try {
      statFileImpl.mockResolvedValueOnce(statResp(8)).mockResolvedValueOnce(statResp(0)).mockResolvedValue(statResp(12))
      readFileImpl.mockResolvedValueOnce(previewResp(new Uint8Array(8))).mockResolvedValue(previewResp(new Uint8Array()))
      render(() => <FileViewer workerId="one" filePath="/shrinking.zip" />)
      await vi.advanceTimersByTimeAsync(0)
      fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('hex-view')).toBeVisible()
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('unsupported-meta')).toHaveTextContent('0 B')
      expect(screen.queryByTestId('unsupported-show-anyway-button')).toBeNull()
      const readsAfterShrink = readFileImpl.mock.calls.length
      await vi.advanceTimersByTimeAsync(4000)
      expect(readFileImpl).toHaveBeenCalledTimes(readsAfterShrink)
      expect(statFileImpl).toHaveBeenLastCalledWith('one', {
        path: '/shrinking.zip',
        requireRegularFile: true,
      }, expect.anything())
      expect(screen.getByTestId('unsupported-meta')).toHaveTextContent('12 B')
      expect(screen.getByTestId('unsupported-show-anyway-button')).toBeVisible()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('opens an image larger than the text preview limit', async () => {
    const bytes = new Uint8Array(MAX + 1024)
    readFileImpl.mockResolvedValue(previewResp(bytes))
    render(() => <FileViewer workerId="w1" filePath="/repo/screenshot.png" />)
    await waitFor(() => expect(screen.getByTestId('image-view')).toBeInTheDocument())
    expect(readFileImpl.mock.calls[0]?.[1].limit).toBeGreaterThanOrEqual(BigInt(bytes.length))
    expect(screen.queryByText('This image is too large to preview.')).not.toBeInTheDocument()
  })

  it('does not replace the current image with an earlier file read', async () => {
    const [path, setPath] = createSignal('/first.png')
    let finish!: (value: ReturnType<typeof previewResp>) => void
    readFileImpl.mockImplementationOnce(() => new Promise((resolve) => {
      finish = resolve
    }))
      .mockResolvedValue(previewResp(new Uint8Array([2])))
    render(() => <FileViewer workerId="w1" filePath={path()} />)
    await waitFor(() => expect(readFileImpl).toHaveBeenCalledOnce())
    setPath('/second.png')
    await waitFor(() => expect(screen.getByTestId('image-view')).toHaveAttribute('data-first-byte', '2'))
    finish(previewResp(new Uint8Array([1])))
    await Promise.resolve()
    await Promise.resolve()
    expect(screen.getByTestId('image-view')).toHaveAttribute('data-first-byte', '2')
  })

  it('renders TextFileView for a small text file', async () => {
    const bytes = new TextEncoder().encode('hello')
    statFileImpl.mockResolvedValue(statResp(bytes.length))
    readFileImpl.mockResolvedValue(previewResp(bytes))

    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" />)
    await waitFor(() => expect(screen.getByTestId('text-view')).toBeInTheDocument())
    expect(screen.queryByText(/cannot be displayed inline/i)).not.toBeInTheDocument()
  })

  it('renders TextFileView (truncated) for a text file exceeding the read limit with the existing status bar warning', async () => {
    const partial = new TextEncoder().encode('a'.repeat(1024))
    const fullSize = MAX_FILE_IMAGE_BYTES + 1
    statFileImpl.mockResolvedValue(statResp(fullSize))
    const prefix = new Uint8Array(MAX).fill(0x61)
    readFileImpl.mockResolvedValue(previewResp(partial, fullSize, prefix))

    render(() => <FileViewer workerId="w1" filePath="/repo/big.log" />)
    await waitFor(() => expect(screen.getByTestId('text-view')).toBeInTheDocument())
    // No unsupported view (text files render inline regardless of size).
    expect(screen.queryByText(/cannot be displayed inline/i)).not.toBeInTheDocument()
    expect(screen.queryByText(/too large to preview/i)).not.toBeInTheDocument()
    // Existing truncation warning still appears.
    expect(screen.getByText(TRUNCATED_TEXT)).toBeInTheDocument()
  })

  it('renders the unsupported view for a small .zip file WITHOUT calling readFile', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))

    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByText('This file cannot be displayed inline.')).toBeInTheDocument(),
    )
    expect(readFileImpl).not.toHaveBeenCalled()
    expect(screen.queryByTestId('text-view')).not.toBeInTheDocument()
    expect(screen.queryByTestId('hex-view')).not.toBeInTheDocument()
  })

  it('renders the unsupported view for an image above the shared limit via metaOnlyIfTruncated (no wasted bytes)', async () => {
    // The image path now collapses statFile + readFile into a single
    // readFile call with metaOnlyIfTruncated=true. For an oversize
    // image, the server skips the bytes and returns just totalSize —
    // we never download the 1 MiB preview slice we'd refuse to render anyway.
    readFileImpl.mockResolvedValue(readResp(new Uint8Array(0), MAX_FILE_IMAGE_BYTES + 1))

    render(() => <FileViewer workerId="w1" filePath="/repo/huge.png" />)
    await waitFor(() =>
      expect(screen.getByText('This image is too large to preview.')).toBeInTheDocument(),
    )
    expect(readFileImpl).toHaveBeenCalledTimes(1)
    expect(readFileImpl).toHaveBeenCalledWith('w1', expect.objectContaining({
      path: '/repo/huge.png',
      metaOnlyIfTruncated: true,
    }), {
      signal: expect.any(AbortSignal),
    })
    expect(statFileImpl).not.toHaveBeenCalled()
  })

  it('renders ImageFileView for a small image in a single readFile (no statFile)', async () => {
    // Counterpart to the oversize case: a small image arrives as
    // content + totalSize in one round trip, no statFile needed.
    const bytes = new Uint8Array([0x89, 0x50, 0x4E, 0x47])
    readFileImpl.mockResolvedValue(previewResp(bytes))

    render(() => <FileViewer workerId="w1" filePath="/repo/tiny.png" />)
    await waitFor(() => expect(screen.getByTestId('image-view')).toBeInTheDocument())
    expect(readFileImpl).toHaveBeenCalledTimes(1)
    expect(statFileImpl).not.toHaveBeenCalled()
  })

  it('renders the unsupported view for an unknown-extension binary (readFile called once for probe)', async () => {
    const bytes = new Uint8Array([0, 1, 2, 3, 0, 0, 0])
    statFileImpl.mockResolvedValue(statResp(bytes.length))
    readFileImpl.mockResolvedValue(previewResp(bytes))

    render(() => <FileViewer workerId="w1" filePath="/repo/blob.foo" />)
    await waitFor(() =>
      expect(screen.getByText('This file cannot be displayed inline.')).toBeInTheDocument(),
    )
    expect(readFileImpl).toHaveBeenCalledTimes(1)
  })

  it('clicking Show anyway on a .zip lazy-fetches and renders HexView', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))
    const bytes = new Uint8Array(2048)
    bytes.set([0, 1, 2, 3])
    readFileImpl.mockResolvedValue(previewResp(bytes.subarray(0, 4), bytes.length, bytes))

    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByTestId('unsupported-show-anyway-button')).toBeInTheDocument(),
    )
    expect(readFileImpl).not.toHaveBeenCalled()

    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('hex-view')).toBeInTheDocument())
    expect(readFileImpl).toHaveBeenCalledTimes(1)
    expect(readFileImpl).toHaveBeenCalledWith('w1', expect.objectContaining({
      path: '/repo/archive.zip',
      limit: BigInt(MAX),
    }), {
      signal: expect.any(AbortSignal),
    })
  })

  it('clicking Show anyway on an oversize image lazy-fetches and renders HexView', async () => {
    // First call: initial load with metaOnlyIfTruncated → empty content
    // + oversize totalSize. Second call: Show anyway → partial bytes
    // (the unsupported card lifts metaOnlyIfTruncated to actually fetch).
    const partial = new Uint8Array(1024)
    readFileImpl.mockResolvedValueOnce(readResp(new Uint8Array(0), MAX_FILE_IMAGE_BYTES + 1))
    readFileImpl.mockResolvedValueOnce(previewResp(partial, MAX_FILE_IMAGE_BYTES + 1, new Uint8Array(MAX)))

    render(() => <FileViewer workerId="w1" filePath="/repo/huge.png" />)
    await waitFor(() =>
      expect(screen.getByText('This image is too large to preview.')).toBeInTheDocument(),
    )
    expect(readFileImpl).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('hex-view')).toBeInTheDocument())
    expect(readFileImpl).toHaveBeenCalledTimes(2)
  })

  it('clicking Show anyway on a probed-binary file renders HexView without re-fetching', async () => {
    const bytes = new Uint8Array([0, 1, 2, 3, 0, 0, 0])
    statFileImpl.mockResolvedValue(statResp(bytes.length))
    readFileImpl.mockResolvedValue(previewResp(bytes))

    render(() => <FileViewer workerId="w1" filePath="/repo/blob.foo" />)
    await waitFor(() =>
      expect(screen.getByText('This file cannot be displayed inline.')).toBeInTheDocument(),
    )
    expect(readFileImpl).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('hex-view')).toBeInTheDocument())
    // Still only one readFile — bytes were cached during the probe.
    expect(readFileImpl).toHaveBeenCalledTimes(1)
  })

  it('shows "Show download view" in the status bar when in Show-anyway mode', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))
    readFileImpl.mockResolvedValue(previewResp(new Uint8Array(2048)))

    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByTestId('unsupported-show-anyway-button')).toBeInTheDocument(),
    )
    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('hex-view')).toBeInTheDocument())
    expect(screen.getByTestId('file-show-download-view-button')).toBeInTheDocument()
  })

  it('clicking "Show download view" returns to the unsupported view without re-fetching', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))
    readFileImpl.mockResolvedValue(previewResp(new Uint8Array(2048)))

    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByTestId('unsupported-show-anyway-button')).toBeInTheDocument(),
    )
    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('hex-view')).toBeInTheDocument())
    expect(readFileImpl).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByTestId('file-show-download-view-button'))
    await waitFor(() =>
      expect(screen.getByText('This file cannot be displayed inline.')).toBeInTheDocument(),
    )
    expect(screen.queryByTestId('hex-view')).not.toBeInTheDocument()
    expect(readFileImpl).toHaveBeenCalledTimes(1) // no re-fetch
  })

  it('clicking Download calls downloadFileFromWorker with (workerId, filePath)', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))

    render(() => <FileViewer workerId="w-42" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByTestId('unsupported-download-button')).toBeInTheDocument(),
    )
    fireEvent.click(screen.getByTestId('unsupported-download-button'))
    await waitFor(() => expect(downloadImpl).toHaveBeenCalledTimes(1))
    expect(downloadImpl).toHaveBeenCalledWith('w-42', '/repo/archive.zip', 'posix', expect.any(Function))
  })

  it('allows an immediate retry after a failed hex request without overlapping the automatic retry', async () => {
    vi.useFakeTimers()
    try {
      const failure = new ChannelError('transport', 'hex read unavailable')
      const retry = deferred<ReturnType<typeof previewResp>>()
      statFileImpl.mockResolvedValue(statResp(16))
      readFileImpl.mockRejectedValueOnce(failure).mockReturnValueOnce(retry.promise)
      render(() => <FileViewer workerId="one" filePath="/retry.zip" />)
      await vi.advanceTimersByTimeAsync(0)
      const button = screen.getByTestId('unsupported-show-anyway-button')
      fireEvent.click(button)
      await vi.advanceTimersByTimeAsync(0)
      expect(showWarnToastMock).toHaveBeenCalledWith('Failed to load preview', failure)
      fireEvent.click(button)
      expect(readFileImpl).toHaveBeenCalledTimes(2)
      await vi.advanceTimersByTimeAsync(2100)
      expect(readFileImpl).toHaveBeenCalledTimes(2)
      retry.resolve(previewResp(new Uint8Array(16)))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('hex-view')).toBeVisible()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('retries a transient first hex read without losing the Show anyway choice', async () => {
    vi.useFakeTimers()
    try {
      const bytes = new Uint8Array(16)
      const retry = deferred<ReturnType<typeof previewResp>>()
      statFileImpl.mockResolvedValue(statResp(bytes.length))
      readFileImpl.mockRejectedValueOnce(new ChannelError('transport', 'hex read unavailable'))
        .mockReturnValueOnce(retry.promise)
      render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
      await vi.advanceTimersByTimeAsync(0)
      const showAnyway = screen.getByTestId('unsupported-show-anyway-button')
      fireEvent.click(showAnyway)

      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('unsupported-file-view')).toBeVisible()
      expect(showAnyway).toBeEnabled()
      expect(readFileImpl).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1999)
      expect(readFileImpl).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(readFileImpl).toHaveBeenCalledTimes(2)
      expect(showAnyway).toBeDisabled()

      retry.resolve(previewResp(bytes))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByTestId('hex-view')).toHaveTextContent('hex 16')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('discards an obsolete lazy read after returning to the same path and starting a new read', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))
    const obsolete = deferred<ReturnType<typeof previewResp>>()
    const current = deferred<ReturnType<typeof previewResp>>()
    const textBytes = new TextEncoder().encode('hello world')
    readFileImpl.mockReturnValueOnce(obsolete.promise)
      .mockResolvedValueOnce(previewResp(textBytes))
      .mockReturnValueOnce(current.promise)

    const [path, setPath] = createSignal('/repo/archive.zip')
    render(() => <FileViewer workerId="w1" filePath={path()} />)

    fireEvent.click(await screen.findByTestId('unsupported-show-anyway-button'))
    expect(readFileImpl.mock.calls[0]?.[1].path).toBe('/repo/archive.zip')

    setPath('/repo/notes.txt')
    expect(await screen.findByTestId('text-view')).toHaveAttribute('data-text', 'hello world')
    expect(readFileImpl.mock.calls[0]?.[2].signal.aborted).toBe(true)
    expect(screen.queryByTestId('hex-view')).toBeNull()

    setPath('/repo/archive.zip')
    const showAnyway = await screen.findByTestId('unsupported-show-anyway-button')
    expect(showAnyway).toBeEnabled()
    fireEvent.click(showAnyway)
    expect(readFileImpl.mock.calls[2]?.[1].path).toBe('/repo/archive.zip')
    expect(readFileImpl.mock.calls[2]?.[2].signal.aborted).toBe(false)
    expect(showAnyway).toBeDisabled()

    obsolete.resolve(previewResp(new Uint8Array(8)))
    await settle()
    expect(showAnyway).toBeDisabled()
    expect(screen.getByTestId('unsupported-meta')).toHaveTextContent(formatBytes(2048))
    expect(screen.queryByTestId('hex-view')).toBeNull()

    current.resolve(previewResp(new Uint8Array(32)))
    expect(await screen.findByTestId('hex-view')).toHaveTextContent('hex 32')
  })

  it('does not issue any worker RPC when workerId or filePath is empty (tab rehydration race)', async () => {
    statFileImpl.mockResolvedValue(statResp(0))

    const [path, setPath] = createSignal('')
    render(() => <FileViewer workerId="w1" filePath={path()} />)

    // Initial mount with empty filePath: load effect must short-circuit
    // before issuing any worker RPC. Otherwise the worker rejects an
    // empty path with "access denied" and the error sticks even after
    // the tab restore fills the path in.
    await new Promise(r => setTimeout(r, 0))
    expect(statFileImpl).not.toHaveBeenCalled()
    expect(readFileImpl).not.toHaveBeenCalled()

    // Now the workspace-restore RPC arrives with the real path. A text
    // file goes straight to readFile (no preceding statFile — that's
    // reserved for the known-binary deny-list path; images use
    // readFile + metaOnlyIfTruncated and text/source/markdown skip it
    // entirely).
    const bytes = new TextEncoder().encode('hello')
    readFileImpl.mockResolvedValue(previewResp(bytes))
    setPath('/repo/notes.txt')

    await waitFor(() => expect(screen.getByTestId('text-view')).toBeInTheDocument())
    expect(statFileImpl).not.toHaveBeenCalled()
    expect(readFileImpl).toHaveBeenCalledTimes(1)
    expect(showWarnToastMock).not.toHaveBeenCalled()
    expect(screen.queryByText(/access denied/i)).not.toBeInTheDocument()
  })

  it('surfaces failed downloads via a toast (no alert dialog)', async () => {
    statFileImpl.mockResolvedValue(statResp(2048))
    downloadImpl.mockRejectedValueOnce(new Error('disk full'))

    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" />)
    await waitFor(() =>
      expect(screen.getByTestId('unsupported-download-button')).toBeInTheDocument(),
    )
    fireEvent.click(screen.getByTestId('unsupported-download-button'))
    await waitFor(() => expect(showWarnToastMock).toHaveBeenCalledTimes(1))
    expect(showWarnToastMock).toHaveBeenCalledWith(
      expect.stringContaining('Failed to download archive.zip'),
      expect.any(Error),
    )
  })
})

// A superseded or unmounted load must stop its RPCs, not only ignore their
// answers: a large read keeps the worker and the channel busy for a result
// that nobody waits for.
describe('FileViewer load cancellation', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockClear()
  })

  /** The options that one RPC call received, which carry its abort signal. */
  function signalOf(call: unknown[] | undefined): AbortSignal | undefined {
    return (call?.[2] as { signal?: AbortSignal } | undefined)?.signal
  }

  /** A response that never arrives unless the test rejects it. */
  function pendingRpc() {
    let reject!: (err: unknown) => void
    const promise = new Promise<never>((_resolve, rejectPromise) => {
      reject = rejectPromise
    })
    return { promise, reject }
  }

  it('aborts the read of a superseded text load', async () => {
    const first = pendingRpc()
    readFileImpl.mockImplementationOnce(() => first.promise)
      .mockResolvedValue(previewResp(new TextEncoder().encode('second')))
    const [path, setPath] = createSignal('/repo/first.txt')
    render(() => <FileViewer workerId="w1" filePath={path()} />)
    await waitFor(() => expect(readFileImpl).toHaveBeenCalledOnce())
    const signal = signalOf(readFileImpl.mock.calls[0])
    expect(signal?.aborted).toBe(false)

    setPath('/repo/second.txt')

    expect(signal?.aborted).toBe(true)
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveTextContent('/repo/second.txt'))
    expect(signalOf(readFileImpl.mock.calls[1])?.aborted).toBe(false)
  })

  it('aborts the stat of a superseded binary load', async () => {
    const first = pendingRpc()
    statFileImpl.mockImplementationOnce(() => first.promise)
      .mockResolvedValue(statResp(2048))
    const [path, setPath] = createSignal('/repo/first.zip')
    render(() => <FileViewer workerId="w1" filePath={path()} />)
    await waitFor(() => expect(statFileImpl).toHaveBeenCalledOnce())
    const signal = signalOf(statFileImpl.mock.calls[0])
    expect(signal?.aborted).toBe(false)

    setPath('/repo/second.zip')

    expect(signal?.aborted).toBe(true)
  })

  it('aborts the load when the viewer unmounts', async () => {
    const first = pendingRpc()
    readFileImpl.mockImplementationOnce(() => first.promise)
    const { unmount } = render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" />)
    await waitFor(() => expect(readFileImpl).toHaveBeenCalledOnce())

    unmount()

    expect(signalOf(readFileImpl.mock.calls[0])?.aborted).toBe(true)
  })

  // The abort rejects the superseded RPC. That rejection is the expected end
  // of a load nobody waits for, so it must not reach the screen as a failure
  // of the file that replaced it.
  it('ignores the abort of a superseded load', async () => {
    const first = pendingRpc()
    readFileImpl.mockImplementationOnce(() => first.promise)
      .mockResolvedValue(previewResp(new TextEncoder().encode('second')))
    const [path, setPath] = createSignal('/repo/first.txt')
    render(() => <FileViewer workerId="w1" filePath={path()} />)
    await waitFor(() => expect(readFileImpl).toHaveBeenCalledOnce())

    setPath('/repo/second.txt')
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveTextContent('/repo/second.txt'))
    first.reject(new DOMException('The operation was aborted.', 'AbortError'))
    await new Promise(resolve => setTimeout(resolve, 0))

    expect(screen.getByTestId('text-view')).toHaveTextContent('/repo/second.txt')
    expect(screen.queryByText('The operation was aborted.')).not.toBeInTheDocument()
  })
})

// The ref and diff reads follow the same rule as the working-copy load: a
// newer mode or path ends the older read, and its late answer must not
// replace the view the user switched to.
describe('FileViewer ref and diff reads', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockReset()
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
  })

  /** A git read that the test answers by hand. */
  function deferredGitRead() {
    let resolve!: (value: GitRead) => void
    const promise = new Promise<GitRead>((resolvePromise) => {
      resolve = resolvePromise
    })
    return { promise, resolve }
  }

  it('keeps the staged copy when the earlier HEAD read answers last', async () => {
    const head = deferredGitRead()
    readGitFileImpl.mockImplementationOnce(() => head.promise)
      .mockResolvedValue(gitRead('staged text'))
    const [mode, setMode] = createSignal<'head' | 'staged'>('head')
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode={mode()} />)
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledOnce())

    setMode('staged')
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'staged text'))
    head.resolve(gitRead('head text'))
    await new Promise(resolve => setTimeout(resolve, 0))

    expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'staged text')
  })

  it('aborts the git read of a superseded mode', async () => {
    const head = deferredGitRead()
    readGitFileImpl.mockImplementationOnce(() => head.promise)
      .mockResolvedValue(gitRead('staged text'))
    const [mode, setMode] = createSignal<'head' | 'staged'>('head')
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode={mode()} />)
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledOnce())
    const signal = (readGitFileImpl.mock.calls[0]?.[2] as { signal?: AbortSignal } | undefined)?.signal
    expect(signal?.aborted).toBe(false)

    setMode('staged')

    expect(signal?.aborted).toBe(true)
  })

  // Both sides of a staged diff start together. A mode switch aborts both,
  // and the viewer leaves at the staged side's rejection before it awaits the
  // HEAD side. The HEAD side's rejection must not go unhandled.
  it('handles both sides of a diff whose reads the viewer abandons', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => unhandled.push(reason)
    process.on('unhandledRejection', onUnhandled)
    try {
      // Each read rejects only when its caller aborts it.
      readGitFileImpl.mockImplementation((...args: unknown[]) => new Promise<GitRead>((_resolve, reject) => {
        const opts = args[2] as { signal?: AbortSignal } | undefined
        opts?.signal?.addEventListener('abort', () => reject(new DOMException('The operation was aborted.', 'AbortError')), { once: true })
      }))
      const [mode, setMode] = createSignal<'unified-diff' | 'working'>('unified-diff')
      render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/notes.txt"
          fileViewMode={mode()}
          fileDiffBase="head-vs-staged"
          gitFileStatus={{ path: 'notes.txt' } as never}
        />
      ))
      await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))

      setMode('working')
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(unhandled).toEqual([])
      expect(screen.queryByText('Loading...'), 'the mode switch ended the reads that the flag waited for').not.toBeInTheDocument()
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })

  // Working mode reads nothing, and the read that the switch abandoned answers
  // for a mode that is no longer shown. The loading state must end at the switch
  // itself.
  describe.each([
    ['the HEAD copy', 'head', {}],
    ['the staged copy', 'staged', {}],
    [
      'a HEAD-vs-staged diff',
      'unified-diff',
      { fileDiffBase: 'head-vs-staged' as const },
    ],
    [
      'a HEAD-vs-working diff',
      'split-diff',
      { fileDiffBase: 'head-vs-working' as const },
    ],
  ] as const)('a return to working mode from %s', (_label, startMode, extraProps) => {
    /** Mount in `startMode` with the git reads held, then return to working mode. */
    async function switchToWorkingBeforeTheReadAnswers() {
      readGitFileImpl.mockImplementation(() => new Promise<GitRead>(() => {}))
      const [mode, setMode] = createSignal<'head' | 'staged' | 'unified-diff' | 'split-diff' | 'working'>(startMode)
      render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/notes.txt"
          fileViewMode={mode()}
          gitFileStatus={{ path: 'notes.txt' } as never}
          {...extraProps}
        />
      ))
      await waitFor(() => expect(readGitFileImpl).toHaveBeenCalled())
      if (startMode !== 'split-diff')
        expect(readFileImpl).not.toHaveBeenCalled()
      expect(screen.getByText('Loading...'), 'the git read holds the indicator').toBeInTheDocument()

      setMode('working')
      await waitFor(() => expect(screen.getByTestId('text-view')).toBeInTheDocument())
    }

    it('clears the loading indicator', async () => {
      await switchToWorkingBeforeTheReadAnswers()

      expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
    })

    // The restore effect returns while a read is pending, so a stuck flag
    // stops every later restore for this viewer.
    it('restores the saved scroll position of working mode', async () => {
      const key = `${PREFIX_FILE_SCROLL}["w1","/repo/notes.txt","working","","text"]`
      sessionStorageSet(key, {
        outer: { top: 0, left: 0 },
        source: { top: 120, left: 9 },
      })

      await switchToWorkingBeforeTheReadAnswers()

      await waitFor(() => expect(screen.getByTestId('text-view').scrollTop).toBe(120))
      expect(screen.getByTestId('text-view').scrollLeft).toBe(9)
      expect(sessionStorageGet<number>(key), 'the restore consumes the saved position').toBeUndefined()
    })
  })

  it('keeps the indicator while a newer read is pending', async () => {
    const head = deferredGitRead()
    const staged = deferredGitRead()
    readGitFileImpl.mockImplementationOnce(() => head.promise)
      .mockImplementationOnce(() => staged.promise)
    const [mode, setMode] = createSignal<'head' | 'staged'>('head')
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode={mode()} />)
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledOnce())

    setMode('staged')
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    head.resolve(gitRead('head text'))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.getByText('Loading...'), 'the late answer of the older run must not clear the flag').toBeInTheDocument()

    staged.resolve(gitRead('staged text'))
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'staged text'))
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  // A failed read is not a missing file: the pane states the failure.
  it.each([
    ['a ref mode', 'head', {}],
    [
      'a diff mode',
      'unified-diff',
      { fileDiffBase: 'head-vs-staged' as const },
    ],
  ] as const)('states the failure of a git read in %s', async (_label, mode, extraProps) => {
    readGitFileImpl.mockRejectedValue(new Error('git is not installed'))
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode={mode}
        gitFileStatus={{ path: 'notes.txt' } as never}
        {...extraProps}
      />
    ))

    await waitFor(() => expect(screen.getByText('git is not installed')).toBeInTheDocument())
    expect(screen.queryByText('File does not exist at this ref')).not.toBeInTheDocument()
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  // Tab rehydration mounts the viewer with an empty path before the real one
  // arrives, as the working-copy load notes. A read of the empty path fails, and
  // the pane would state that failure until the real path arrives.
  it('reads no git version while the path is empty', async () => {
    readGitFileImpl.mockResolvedValue(gitRead('head text'))
    const [path, setPath] = createSignal('')
    render(() => <FileViewer workerId="w1" filePath={path()} fileViewMode="head" />)
    await new Promise(resolve => setTimeout(resolve, 0))

    expect(readGitFileImpl).not.toHaveBeenCalled()
    expect(screen.getByText('Loading...')).toBeInTheDocument()

    setPath('/repo/notes.txt')

    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'head text'))
    expect(readGitFileImpl).toHaveBeenCalledOnce()
  })
})

// The HEAD and staged versions stop where the working copy does, at the read limit, and
// the status bar says so for the version that the current mode shows.
describe('FileViewer truncated git versions', () => {
  const TRUNCATED = TRUNCATED_TEXT

  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockReset()
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
  })

  it('reads a git version up to the limit of the working copy', async () => {
    readGitFileImpl.mockResolvedValue(gitRead('head text', 9))
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode="head" />)
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'head text'))

    expect(readGitFileImpl).toHaveBeenCalledWith('w1', expect.objectContaining({
      path: '/repo/notes.txt',
      limit: BigInt(MAX),
    }), expect.anything())
  })

  it('warns that the HEAD version shown is truncated', async () => {
    readGitFileImpl.mockResolvedValue(gitRead('head text', MAX + 1))
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode="head" />)
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'head text'))

    expect(screen.getByText(TRUNCATED)).toBeInTheDocument()
  })

  it('does not warn for a whole HEAD version, even when the working copy is truncated', async () => {
    const prefix = new TextEncoder().encode('w'.repeat(MAX))
    readFileImpl.mockResolvedValue(previewResp(prefix, MAX + 1, prefix))
    readGitFileImpl.mockResolvedValue(gitRead('head text', 9))
    const [mode, setMode] = createSignal<'head' | 'working'>('working')
    render(() => <FileViewer workerId="w1" filePath="/repo/notes.txt" fileViewMode={mode()} />)
    await screen.findByText(TRUNCATED)
    setMode('head')
    await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'head text'))

    expect(screen.queryByText(TRUNCATED)).not.toBeInTheDocument()
  })

  it.each([
    [
      'the HEAD side',
      'head-vs-staged',
      [MAX + 1, 6],
      7,
    ],
    [
      'the staged side',
      'head-vs-staged',
      [4, MAX + 1],
      7,
    ],
    [
      'the working side',
      'head-vs-working',
      [4, 4],
      MAX + 1,
    ],
  ] as const)('warns that a diff is truncated when %s is cut', async (_side, base, [headSize, stagedSize], workingSize) => {
    const working = new TextEncoder().encode('working')
    const prefix = new Uint8Array(Math.min(workingSize, MAX)).fill(0x61)
    prefix.set(working)
    readFileImpl.mockResolvedValue(previewResp(working, workingSize, prefix))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead('head', headSize)
        : gitRead('staged', stagedSize)
    })
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode="unified-diff"
        fileDiffBase={base}
        gitFileStatus={{ path: 'notes.txt' } as never}
      />
    ))
    await waitFor(() => expect(screen.getByText(TRUNCATED)).toBeInTheDocument())
  })

  it('does not warn for a diff of whole versions', async () => {
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead('head', 4)
        : gitRead('staged', 6)
    })
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'notes.txt' } as never}
      />
    ))
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalledTimes(2))
    await waitFor(() => expect(screen.queryByText('Loading...')).not.toBeInTheDocument())

    expect(screen.queryByText(TRUNCATED)).not.toBeInTheDocument()
  })

  // The status bar of a ref or diff mode states only a truncation. The return to
  // the download view acts on working mode, so it shows only there.
  it('offers the return to the download view in working mode only', async () => {
    statFileImpl.mockResolvedValue(statResp(MAX + 1))
    const prefix = new Uint8Array(MAX)
    readFileImpl.mockResolvedValue(previewResp(prefix, MAX + 1, prefix))
    readGitFileImpl.mockResolvedValue({
      exists: true,
      content: new Uint8Array(MAX),
      totalSize: BigInt(MAX + 1),
    })
    const [mode, setMode] = createSignal<'working' | 'head'>('working')
    render(() => <FileViewer workerId="w1" filePath="/repo/archive.zip" fileViewMode={mode()} />)
    await waitFor(() => expect(screen.getByTestId('unsupported-show-anyway-button')).toBeInTheDocument())
    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    await waitFor(() => expect(screen.getByTestId('file-show-download-view-button')).toBeInTheDocument())

    setMode('head')
    await waitFor(() => expect(screen.getByTestId('text-view')).toBeInTheDocument())

    expect(screen.getByText(TRUNCATED)).toBeInTheDocument()
    expect(screen.queryByTestId('file-show-download-view-button')).not.toBeInTheDocument()

    setMode('working')

    await waitFor(() => expect(screen.getByTestId('file-show-download-view-button')).toBeInTheDocument())
  })
})

// The diff worker computes the diff of the two versions. The viewer draws its
// loading state until the diff arrives.
describe('FileViewer diff mode', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockReset()
  })

  it('draws its loading state while the diff worker computes, then the diff', async () => {
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead('kept\n')
        : gitRead('kept\nadded line\n')
    })
    holdComputedDiffs(true)
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'notes.txt' } as never}
      />
    ))
    await waitFor(() => expect(requestedDiffInputs()).toContainEqual({
      kind: 'texts',
      oldText: 'kept\n',
      newText: 'kept\nadded line\n',
      drawnLineLimit: Number.POSITIVE_INFINITY,
      maxLineEdits: VERSION_DIFF_MAX_EDITS,
    }))

    expect(screen.getByText('Loading...')).toBeInTheDocument()
    expect(composedTextContent(container)).not.toContain('added line')

    holdComputedDiffs(false)

    await waitFor(() => expect(composedTextContent(container)).toContain('added line'))
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  it('holds the ready diff during recomputation and skips unchanged or binary pairs', async () => {
    vi.useFakeTimers()
    try {
      let value = 'old'
      let oid = 'a'
      readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
        const request = args[1] as { ref: number, limit: bigint }
        const head = request.ref === GitFileRef.HEAD
        const reply = gitRead(head
          ? 'header\nbase\n'
          : `header\n${value}\n`)
        return {
          ...reply,
          content: reply.content.slice(0, Number(request.limit)),
          blobOid: (head ? 'f' : oid).repeat(40),
        }
      })
      getGitFileMetadata.mockImplementation(async () => ({
        head: {
          exists: true,
          blobOid: 'f'.repeat(40),
          totalSize: BigInt('header\nbase\n'.length),
        },
        staged: {
          exists: true,
          blobOid: oid.repeat(40),
          totalSize: BigInt(`header\n${value}\n`.length),
        },
      }))
      const view = render(() => <FileViewer workerId="one" filePath="/test" fileViewMode="unified-diff" fileDiffBase="head-vs-staged" />)
      await vi.advanceTimersByTimeAsync(0)
      await vi.waitFor(() => expect(composedTextContent(view.container)).toContain('old'))
      const count = requestedDiffInputs().length
      await vi.advanceTimersByTimeAsync(10000)
      expect(requestedDiffInputs()).toHaveLength(count)
      holdComputedDiffs(true)
      oid = 'b'
      value = 'new'
      await vi.advanceTimersByTimeAsync(2000)
      expect(composedTextContent(view.container)).toContain('old')
      expect(screen.queryByTestId('file-viewer-loading')).toBeNull()
      holdComputedDiffs(false)
      await vi.advanceTimersByTimeAsync(0)
      await vi.waitFor(() => expect(composedTextContent(view.container)).toContain('new'))
      const requests = requestedDiffInputs().length
      oid = 'c'
      value = '\0'
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('binary-diff-indicator')).toBeVisible()
      expect(requestedDiffInputs()).toHaveLength(requests)
    }
    finally {
      holdComputedDiffs(false)
      vi.useRealTimers()
    }
  })

  it('asks the diff worker for nothing when a binary file draws its notice', async () => {
    const bytes = new Uint8Array([0, 1, 2, 3, 0, 0, 0])
    statFileImpl.mockResolvedValue(statResp(bytes.length))
    readFileImpl.mockResolvedValue(previewResp(bytes))
    readGitFileImpl.mockResolvedValue({
      exists: true,
      content: new Uint8Array([0, 9, 9, 0]),
      totalSize: 4n,
    })
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/blob.foo"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-working"
        gitFileStatus={{ path: 'blob.foo', unstagedStatus: GitFileStatusCode.MODIFIED } as never}
      />
    ))
    await waitFor(() => expect(screen.getByText('Binary file blob.foo differs in the working copy.')).toBeInTheDocument())
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalled())
    await waitFor(() => expect(screen.queryByText('Loading...')).not.toBeInTheDocument())

    expect(requestedDiffInputs()).toEqual([])
  })

  // The indicator of a binary file states its git status, which needs no git
  // read, so the failure of that read is not news to the reader.
  it('states the git status of a binary file that the content marks, and not the failure of its git read', async () => {
    const bytes = new Uint8Array([0, 1, 2, 3, 0, 0, 0])
    statFileImpl.mockResolvedValue(statResp(bytes.length))
    readFileImpl.mockResolvedValue(previewResp(bytes))
    readGitFileImpl.mockRejectedValue(new Error('git is not installed'))
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/blob.foo"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-working"
        gitFileStatus={{ path: 'blob.foo', unstagedStatus: GitFileStatusCode.MODIFIED } as never}
      />
    ))
    await waitFor(() => expect(readGitFileImpl).toHaveBeenCalled())
    await waitFor(() => expect(screen.queryByText('Loading...')).not.toBeInTheDocument())

    expect(screen.getByTestId('binary-diff-indicator')).toHaveTextContent('Binary file blob.foo differs in the working copy.')
    expect(screen.queryByText('git is not installed')).not.toBeInTheDocument()
    expect(requestedDiffInputs()).toEqual([])
  })

  // The index can delete a file that HEAD holds, and the staged side then has no
  // version. The diff compares HEAD with an empty file.
  it('removes every HEAD line in a diff against a staged copy that the index deleted', async () => {
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead('first line\nsecond line\n')
        : {
            exists: false,
            content: new Uint8Array(),
            totalSize: 0n,
          }
    })
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/notes.txt"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-staged"
        gitFileStatus={{ path: 'notes.txt', stagedStatus: GitFileStatusCode.DELETED } as never}
      />
    ))
    await waitFor(() => expect(queryRemovedDiffLines(container)).toHaveLength(2))

    expect(queryRemovedDiffLines(container).map(el => el.textContent)).toEqual(['first line', 'second line'])
    expect(queryAddedDiffLines(container).map(el => el.textContent)).toEqual([])
    expect(screen.queryByTestId('diff-replacement-notice')).not.toBeInTheDocument()
    expect(requestedDiffInputs()).toContainEqual(expect.objectContaining({
      kind: 'texts',
      oldText: 'first line\nsecond line\n',
      newText: '',
    }))
  })

  // The file viewer mounts one copy of a diff, so it draws the whole diff: the
  // line limit of a chat row, which mounts two copies, does not apply.
  it('draws every line of a diff longer than the line limit of a chat row', async () => {
    const lines = Array.from({ length: DIFF_DRAWN_LINE_LIMIT + 500 }, (_, i) => `added row ${i}`)
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? {
            exists: false,
            content: new Uint8Array(),
            totalSize: 0n,
          }
        : gitRead(`${lines.join('\n')}\n`)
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

    await waitFor(() => expect(composedTextContent(container)).toContain('added row 0'))

    expect(screen.queryByTestId('diff-truncation-notice')).not.toBeInTheDocument()
    expect(composedTextContent(container)).toContain(`added row ${DIFF_DRAWN_LINE_LIMIT + 499}`)
  })

  it('highlights the changed word of a line past the line limit of a chat row', async () => {
    // One word changes on every sixth line. The five unchanged lines between two
    // changes join them into one hunk, so the diff has more lines than the limit
    // of a chat row while it needs far fewer line edits than LINE_DIFF_MAX_EDITS.
    const lineCount = DIFF_DRAWN_LINE_LIMIT + 400
    const lastChanged = lineCount - lineCount % 6
    const version = (word: string) => Array.from({ length: lineCount + 1 }, (_, i) => i % 6 === 0
      ? `line ${i} says ${word}\n`
      : `line ${i} stays\n`).join('')
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead(version('old'))
        : gitRead(version('new'))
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
    await waitFor(() => expect(composedTextContent(container)).toContain(`line ${lastChanged} says new`))

    expect(screen.queryByTestId('diff-replacement-notice')).not.toBeInTheDocument()
    /** The highlighted words of the drawn added line `text`. */
    const highlightedWords = (text: string): Array<string | null> => {
      const added = queryAddedDiffLines(container).filter(line => line.textContent === text)
      expect(added, text).toHaveLength(1)
      return queryAllComposed(added[0]!, '[data-diff-span]').map(span => span.textContent)
    }
    expect(highlightedWords('line 0 says new')).toEqual(['new'])
    expect(highlightedWords(`line ${lastChanged} says new`)).toEqual(['new'])
  })

  it('draws the minimal diff of a re-indent past the line edit limit of a chat row', async () => {
    // Each re-indented line is one removal and one addition, so the diff needs
    // twice as many line edits as LINE_DIFF_MAX_EDITS.
    const lineCount = LINE_DIFF_MAX_EDITS
    expect(2 * lineCount).toBeLessThanOrEqual(VERSION_DIFF_MAX_EDITS)
    const version = (indent: string) => [
      'head',
      ...Array.from({ length: lineCount }, (_, i) => `${indent}line ${i}`),
      'tail',
      '',
    ].join('\n')
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working')))
    readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
      const request = args[1] as { ref: number }
      return request.ref === GitFileRef.HEAD
        ? gitRead(version(''))
        : gitRead(version('  '))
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
    await waitFor(() => expect(composedTextContent(container)).toContain(`line ${lineCount - 1}`))

    expect(screen.queryByTestId('diff-replacement-notice')).not.toBeInTheDocument()
    const removedTexts = queryRemovedDiffLines(container).map(line => line.textContent)
    const addedLines = queryAddedDiffLines(container)
    const addedTexts = addedLines.map(line => line.textContent)
    // The unchanged first and last lines draw as context, not as changed lines.
    expect(removedTexts).not.toContain('head')
    expect(addedTexts).not.toContain('tail')
    expect(addedTexts).toContain(`  line ${lineCount - 1}`)
    // A paired line highlights its new indent.
    const lastAdded = addedLines.find(line => line.textContent === `  line ${lineCount - 1}`)
    expect(queryAllComposed(lastAdded!, '[data-diff-span]').map(span => span.textContent)).toEqual(['  '])
  })

  describe('a switch between git modes', () => {
    /** Answer each git read with a text that states its file and its ref, and the working copy with one text. */
    function readsByRef() {
      readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('working copy text\n')))
      readGitFileImpl.mockImplementation(async (...args: unknown[]) => {
        const request = args[1] as { ref: number, path: string }
        const name = request.path.endsWith('b.txt')
          ? 'b'
          : 'a'
        return request.ref === GitFileRef.HEAD
          ? gitRead(`${name} head\n`)
          : gitRead(`${name} staged\n`)
      })
    }

    /** The text of the diff that the viewer draws, or the empty string when it draws none. */
    function drawnDiffText(container: HTMLElement): string {
      const diffEl = container.querySelector('[data-file-diff]')
      return diffEl === null
        ? ''
        : composedTextContent(diffEl)
    }

    it('asks for no diff of the staged copy beside the working copy that an earlier diff read', async () => {
      readsByRef()
      const [mode, setMode] = createSignal<'unified-diff' | 'staged'>('unified-diff')
      const { container } = render(() => (
        <FileViewer
          workerId="w1"
          filePath="/repo/a.txt"
          fileViewMode={mode()}
          fileDiffBase="head-vs-working"
          gitFileStatus={{ path: 'a.txt' } as never}
        />
      ))
      await waitFor(() => expect(drawnDiffText(container)).toContain('working copy text'))
      setMode('staged')
      await waitFor(() => expect(screen.getByTestId('text-view')).toHaveAttribute('data-text', 'a staged\n'))

      setMode('unified-diff')
      await waitFor(() => expect(drawnDiffText(container)).toContain('working copy text'))

      expect(requestedDiffInputs()).not.toContainEqual(expect.objectContaining({ oldText: 'a staged\n' }))
    })

    it('asks for no diff of the new path\'s HEAD version beside the old path\'s working copy', async () => {
      readsByRef()
      const [path, setPath] = createSignal('/repo/a.txt')
      const { container } = render(() => (
        <FileViewer
          workerId="w1"
          filePath={path()}
          fileViewMode="unified-diff"
          fileDiffBase="head-vs-staged"
          gitFileStatus={{ path: 'a.txt' } as never}
        />
      ))
      await waitFor(() => expect(drawnDiffText(container)).toContain('a staged'))

      setPath('/repo/b.txt')
      await waitFor(() => expect(drawnDiffText(container)).toContain('b staged'))

      const versionsOfOnePath = [
        {
          kind: 'texts',
          oldText: 'a head\n',
          newText: 'a staged\n',
          drawnLineLimit: Number.POSITIVE_INFINITY,
          maxLineEdits: VERSION_DIFF_MAX_EDITS,
        },
        {
          kind: 'texts',
          oldText: 'b head\n',
          newText: 'b staged\n',
          drawnLineLimit: Number.POSITIVE_INFINITY,
          maxLineEdits: VERSION_DIFF_MAX_EDITS,
        },
      ]
      // A viewer that waits for its diff reads it again at each reply, so an
      // input can repeat. No input may pair the versions of two paths.
      expect(requestedDiffInputs()).toEqual(expect.arrayContaining(versionsOfOnePath))
      for (const input of requestedDiffInputs())
        expect(versionsOfOnePath).toContainEqual(input)
    })
  })
})

// A mode-only change, such as `chmod +x`, leaves two versions with the same
// text, and so does a change past the read limit. The pane says so instead of
// drawing nothing.
describe('FileViewer equal versions', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockReset()
  })

  it('states that two whole versions have the same text', async () => {
    readFileImpl.mockResolvedValue(previewResp(new TextEncoder().encode('same\n')))
    readGitFileImpl.mockResolvedValue(gitRead('same\n'))
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/script.sh"
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-working"
        gitFileStatus={{ path: 'script.sh', unstagedStatus: GitFileStatusCode.MODIFIED } as never}
      />
    ))

    await waitFor(() => expect(screen.getByText('The two versions have the same text.')).toBeInTheDocument())
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  it('states that two cut versions have the same text up to where the viewer stops reading', async () => {
    const changedPastTheCut = longFile().replace('line 030500 of a long tracked file', 'line 030500 was changed')
    readFileImpl.mockResolvedValue(cutWorkingRead(changedPastTheCut))
    readGitFileImpl.mockResolvedValue(cutGitRead(longFile()))
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/long.txt"
        fileViewMode="split-diff"
        fileDiffBase="head-vs-working"
        gitFileStatus={{ path: 'long.txt', unstagedStatus: GitFileStatusCode.MODIFIED } as never}
      />
    ))

    await waitFor(() => expect(screen.getByText(
      `No changes up to where the viewer stops reading one of the versions. It reads only the first ${CUT_SIZE} of each version.`,
    )).toBeInTheDocument())
    expect(screen.queryByText('The two versions have the same text.')).not.toBeInTheDocument()
  })
})

// The worker cuts each git read at the read limit, and the viewer reads the same limit of the
// working copy. A change that moves bytes before the cut makes the two reads end
// at different lines, so the end of each read is not a change of the file. The
// diff stops where the viewer stops reading one of the versions, and says so.
describe('FileViewer diff of versions past the read limit', () => {
  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
    readGitFileImpl.mockReset()
  })

  const STOP_NOTICE = `The diff stops where the viewer stops reading one of the versions. It reads only the first ${CUT_SIZE} of each version.`

  /** Render the HEAD-vs-working diff of the two reads, and list the lines it draws as removed and as added. */
  async function drawnWorkingDiff(path: string, headRead: GitRead, workingRead: ReturnType<typeof previewResp>) {
    readGitFileImpl.mockResolvedValue(headRead)
    readFileImpl.mockResolvedValue(workingRead)
    const { container } = render(() => (
      <FileViewer
        workerId="w1"
        filePath={path}
        fileViewMode="unified-diff"
        fileDiffBase="head-vs-working"
        gitFileStatus={{
          path: path.slice('/repo/'.length),
          unstagedStatus: GitFileStatusCode.MODIFIED,
        } as never}
      />
    ))
    await waitFor(() => {
      expect(queryRemovedDiffLines(container).length + queryAddedDiffLines(container).length).toBeGreaterThan(0)
    })
    return {
      container,
      removed: queryRemovedDiffLines(container).map(line => line.textContent ?? ''),
      added: queryAddedDiffLines(container).map(line => line.textContent ?? ''),
    }
  }

  it('draws no change at the end of two reads that a shorter first line moves apart', async () => {
    const working = longFile().replace('line 000000 of a long tracked file', 'changed first line')
    const { removed, added } = await drawnWorkingDiff('/repo/long.txt', cutGitRead(longFile()), cutWorkingRead(working))

    expect(removed).toEqual(['line 000000 of a long tracked file'])
    expect(added).toEqual(['changed first line'])
    expect(screen.getByText(STOP_NOTICE)).toBeInTheDocument()
  })

  it('draws the lines inserted before the cut, and no removal of the HEAD lines that the working read leaves out', async () => {
    const inserted = Array.from({ length: 100 }, (_, i) => `inserted line ${String(i).padStart(3, '0')}`)
    const working = longFile(0, 10) + inserted.map(line => `${line}\n`).join('') + longFile(10, LONG_FILE_LINES)
    const { removed, added } = await drawnWorkingDiff('/repo/long.txt', cutGitRead(longFile()), cutWorkingRead(working))

    expect(added).toEqual(inserted)
    expect(removed).toEqual([])
  })

  it('draws the lines deleted before the cut, and no addition of the working lines that the HEAD read leaves out', async () => {
    const working = longFile(0, 10) + longFile(110, LONG_FILE_LINES)
    const { removed, added } = await drawnWorkingDiff('/repo/long.txt', cutGitRead(longFile()), cutWorkingRead(working))

    expect(removed).toEqual(longFileLines(10, 110))
    expect(added).toEqual([])
  })

  it('draws no replacement character for a cut inside a multi-byte UTF-8 character', async () => {
    const body = `${'ü'.repeat(16)}\n`.repeat(Math.ceil(MAX / 33) + 1)
    // The working read ends one byte into a two-byte character; the HEAD read
    // ends between two characters.
    const { container, removed, added } = await drawnWorkingDiff('/repo/umlauts.txt', cutGitRead(`x\n${body}`), cutWorkingRead(`yy\n${body}`))

    expect(removed).toEqual(['x'])
    expect(added).toEqual(['yy'])
    expect(composedTextContent(container)).not.toContain('�')
  })

  it('keeps the removal of the lines that a shorter working copy lost', async () => {
    // The working copy is whole: it ends 59 lines before the HEAD read does.
    const workingLineCount = 29_900
    const working = longFile(0, workingLineCount)
    const { removed, added } = await drawnWorkingDiff('/repo/long.txt', cutGitRead(longFile()), previewResp(new TextEncoder().encode(working)))

    expect(removed).toEqual(longFileLines(workingLineCount, LONG_FILE_COMPLETE_LINES))
    expect(added).toEqual([])
    expect(screen.getByText(STOP_NOTICE)).toBeInTheDocument()
  })

  it('compares an image\'s working copy only as far as its HEAD version is read', async () => {
    // The SVG comparison uses the text limit even though the image viewer reads more.
    const working = longFile().replace('line 000005 of a long tracked file', 'line 000005 was changed')
    const { removed, added } = await drawnWorkingDiff('/repo/icon.svg', cutGitRead(longFile()), cutWorkingRead(working))

    expect(removed).toEqual(['line 000005 of a long tracked file'])
    expect(added).toEqual(['line 000005 was changed'])
    expect(screen.getByText(STOP_NOTICE)).toBeInTheDocument()
  })

  it('draws the change of a file that is one line longer than the read limit', async () => {
    const tail = 'x'.repeat(MAX + 10)
    const { removed, added } = await drawnWorkingDiff('/repo/bundle.min.js', cutGitRead(`a${tail}`), cutWorkingRead(`b${tail}`))

    expect(removed).toHaveLength(1)
    expect(added).toHaveLength(1)
    expect(removed[0]?.startsWith('ax')).toBe(true)
    expect(added[0]?.startsWith('bx')).toBe(true)
  })

  it('draws a change at the end of two whole versions, with no notice', async () => {
    const { removed, added } = await drawnWorkingDiff(
      '/repo/notes.txt',
      gitRead('a\nb\nc\n'),
      previewResp(new TextEncoder().encode('a\nb\nc\nd\n')),
    )

    expect(removed).toEqual([])
    expect(added).toEqual(['d'])
    expect(screen.queryByText(STOP_NOTICE)).not.toBeInTheDocument()
    expect(screen.queryByText(/Truncated at/i)).not.toBeInTheDocument()
  })
})

describe('FileViewer sniffed raster images', () => {
  const pngHeader = new Uint8Array([
    0x89,
    0x50,
    0x4E,
    0x47,
    0x0D,
    0x0A,
    0x1A,
    0x0A,
    0x00,
    0x00,
  ])

  beforeEach(() => {
    statFileImpl.mockReset()
    readFileImpl.mockReset()
  })

  it('renders an extensionless PNG under the initial chunk limit directly in ImageFileView', async () => {
    readFileImpl.mockResolvedValueOnce(previewResp(pngHeader))

    render(() => <FileViewer workerId="w-1" filePath="/repo/diagram" />)

    const imageView = await screen.findByTestId('image-view')
    expect(imageView).toHaveTextContent('/repo/diagram')
    expect(imageView).toHaveAttribute('data-first-byte', String(0x89))
    expect(readFileImpl).toHaveBeenCalledTimes(1)
  })

  it('rejects mixed image pages and reclassifies a sniffed oversize image after shrink', async () => {
    vi.useFakeTimers()
    try {
      const prefix = new Uint8Array(MAX)
      prefix.set(pngHeader)
      const full = new Uint8Array(MAX + 1)
      full.set(prefix)
      const large = MAX_FILE_IMAGE_BYTES + 1
      readFileImpl.mockResolvedValueOnce(previewResp(prefix, full.length, prefix))
        .mockResolvedValueOnce(previewResp(prefix, full.length, full))
        .mockResolvedValueOnce(readResp(new Uint8Array([2]), full.length))
        .mockResolvedValueOnce(previewResp(prefix, large, prefix))
      statFileImpl.mockResolvedValue(statResp(large))
      render(() => <FileViewer workerId="one" filePath="/image" />)
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.getByText(/file changed while it was read/)).toBeVisible()
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('unsupported-file-view')).toBeVisible()
      readFileImpl.mockResolvedValueOnce(previewResp(pngHeader.slice(0, 1), pngHeader.length, pngHeader))
        .mockResolvedValueOnce(previewResp(pngHeader))
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('image-view')).toBeVisible()
      readFileImpl.mockResolvedValueOnce(previewResp(prefix.slice(0, 1), large, prefix))
        .mockResolvedValueOnce(previewResp(prefix, large, prefix))
      await vi.advanceTimersByTimeAsync(2000)
      expect(screen.getByTestId('unsupported-file-view')).toBeVisible()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('fetches the complete image when an extensionless PNG exceeds the text read limit but fits within MAX_FILE_IMAGE_BYTES', async () => {
    const firstChunk = new Uint8Array(MAX)
    firstChunk.set(pngHeader)
    const fullSize = MAX + 1024
    const secondChunk = new Uint8Array(1024).fill(0x42)

    readFileImpl
      .mockResolvedValueOnce(previewResp(firstChunk, fullSize, firstChunk))
      .mockResolvedValueOnce(previewResp(firstChunk, fullSize, new Uint8Array([
        ...firstChunk,
        ...secondChunk,
      ])))
      .mockResolvedValueOnce(readResp(secondChunk, fullSize))

    render(() => <FileViewer workerId="w-1" filePath="/repo/large-diagram" />)

    const imageView = await screen.findByTestId('image-view')
    expect(imageView).toHaveTextContent('/repo/large-diagram')
    expect(readFileImpl).toHaveBeenCalledTimes(3)
  })

  it('shows the oversize image unsupported card and reuses the probe chunk on Show anyway when an extensionless PNG exceeds MAX_FILE_IMAGE_BYTES', async () => {
    const firstChunk = new Uint8Array(MAX)
    firstChunk.set(pngHeader)
    const hugeSize = MAX_FILE_IMAGE_BYTES + 1024

    readFileImpl.mockResolvedValueOnce(previewResp(firstChunk, hugeSize, firstChunk))

    render(() => <FileViewer workerId="w-1" filePath="/repo/huge-diagram" />)

    await screen.findByText(/too large to preview/i)
    expect(readFileImpl).toHaveBeenCalledTimes(1)

    fireEvent.click(screen.getByTestId('unsupported-show-anyway-button'))
    expect(await screen.findByTestId('hex-view')).toHaveTextContent(`hex ${hugeSize}`)
    expect(readFileImpl).toHaveBeenCalledTimes(1)
  })
})
