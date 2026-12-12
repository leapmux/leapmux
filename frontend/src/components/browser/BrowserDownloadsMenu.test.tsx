import type { MessageInitShape } from '@bufbuild/protobuf'
import type { BrowserDownload } from '~/generated/proto/leapmux/v1/browser_pb'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { BrowserDownloadSchema } from '~/generated/proto/leapmux/v1/browser_pb'

const rpc = vi.hoisted(() => ({
  readBrowserDownload: vi.fn(),
}))

vi.mock('~/api/workerRpc', () => ({
  workerBrowser: {
    readBrowserDownload: rpc.readBrowserDownload,
  },
}))

const bridge = vi.hoisted(() => ({
  isTauriApp: vi.fn(() => false),
  fileSaveOpen: vi.fn(),
  fileSaveWrite: vi.fn(),
  fileSaveCommit: vi.fn(),
  fileSaveAbort: vi.fn(),
  revealInFileManager: vi.fn(),
}))

vi.mock('~/api/platformBridge', () => ({
  isTauriApp: () => bridge.isTauriApp(),
  platformBridge: {
    fileSaveOpen: bridge.fileSaveOpen,
    fileSaveWrite: bridge.fileSaveWrite,
    fileSaveCommit: bridge.fileSaveCommit,
    fileSaveAbort: bridge.fileSaveAbort,
    revealInFileManager: bridge.revealInFileManager,
  },
}))

const prefs = vi.hoisted(() => ({
  revealAfterDownload: vi.fn(() => true),
}))

vi.mock('~/context/PreferencesContext', () => ({
  usePreferences: () => prefs,
}))

const blob = vi.hoisted(() => ({
  triggerBlobDownload: vi.fn(),
}))

vi.mock('~/lib/blobDownload', () => blob)

const toasts = vi.hoisted(() => ({
  showWarnToast: vi.fn(),
}))
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  ...toasts,
}))

const { BrowserDownloadsMenu, browserDownloadChunks } = await import('./BrowserDownloadsMenu')

const CHUNK = 1 << 20

function download(init: MessageInitShape<typeof BrowserDownloadSchema>): BrowserDownload {
  return create(BrowserDownloadSchema, init)
}

const REPORT = download({
  downloadId: 'd1',
  fileName: 'report.pdf',
  bytes: 5n,
  complete: true,
  url: 'http://localhost:5173/report.pdf',
})
const PENDING = download({
  downloadId: 'd2',
  fileName: 'big.zip',
  bytes: 2048n,
  complete: false,
})

/** Serve `content` through ReadBrowserDownload in chunks of `chunkBytes`. */
function serve(content: Uint8Array, chunkBytes = CHUNK) {
  rpc.readBrowserDownload.mockImplementation(async (_workerId: string, request: { offset: bigint }) => {
    const offset = Number(request.offset)
    const end = Math.min(content.length, offset + chunkBytes)
    return {
      data: content.slice(offset, end),
      end: end >= content.length,
    }
  })
}

beforeEach(() => {
  bridge.isTauriApp.mockReturnValue(false)
  bridge.fileSaveOpen.mockResolvedValue({ id: 7, path: '/Users/alice/Downloads/report.pdf' })
  bridge.fileSaveWrite.mockResolvedValue(undefined)
  bridge.fileSaveCommit.mockResolvedValue(undefined)
  bridge.fileSaveAbort.mockResolvedValue(undefined)
  prefs.revealAfterDownload.mockReturnValue(true)
})

afterEach(() => {
  vi.clearAllMocks()
})

function renderMenu(downloads: readonly BrowserDownload[] = [REPORT, PENDING]) {
  render(() => <BrowserDownloadsMenu workerId="w-1" tabId="b1" downloads={downloads} />)
  fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
}

function item(downloadId: string): HTMLElement {
  const found = screen.getAllByTestId('browser-download').find(el => el.dataset.downloadId === downloadId)
  if (!found)
    throw new Error(`no item for ${downloadId}`)
  return found
}

describe('browserDownloadChunks', () => {
  it('reads a download from each offset until its end', async () => {
    serve(new TextEncoder().encode('abcdefg'), 3)
    const chunks: string[] = []
    for await (const { chunk, received, totalSize } of browserDownloadChunks('w-1', 'b1', download({
      downloadId: 'd1',
      fileName: 'a.txt',
      bytes: 7n,
      complete: true,
    }))) {
      chunks.push(`${new TextDecoder().decode(chunk)}@${received}/${totalSize}`)
    }
    expect(chunks).toEqual(['abc@3/7', 'def@6/7', 'g@7/7'])
    expect(rpc.readBrowserDownload.mock.calls.map(call => (call[1] as { offset: bigint }).offset)).toEqual([0n, 3n, 6n])
    expect(rpc.readBrowserDownload).toHaveBeenCalledWith('w-1', {
      tabId: 'b1',
      downloadId: 'd1',
      offset: 0n,
      limit: CHUNK,
    })
  })

  it('reads an empty download once', async () => {
    serve(new Uint8Array())
    const chunks = []
    for await (const chunk of browserDownloadChunks('w-1', 'b1', download({
      downloadId: 'd1',
      fileName: 'empty',
      bytes: 0n,
      complete: true,
    })))
      chunks.push(chunk)
    expect(chunks).toEqual([])
    expect(rpc.readBrowserDownload).toHaveBeenCalledOnce()
  })

  // The stated size is what the Worker knew when it listed the download; the
  // progress never states less than what arrived.
  it('grows the total to the bytes that arrived when the Worker sends more than it stated', async () => {
    serve(new TextEncoder().encode('abcde'), 3)
    const progress: string[] = []
    for await (const { received, totalSize } of browserDownloadChunks('w-1', 'b1', download({
      downloadId: 'd1',
      fileName: 'a.txt',
      bytes: 2n,
      complete: true,
    })))
      progress.push(`${received}/${totalSize}`)
    expect(progress).toEqual(['3/3', '5/5'])
  })

  it('refuses a read that moves nothing forward after some bytes', async () => {
    rpc.readBrowserDownload
      .mockResolvedValueOnce({
        data: new TextEncoder().encode('%PD'),
        end: false,
      })
      .mockResolvedValueOnce({
        data: new Uint8Array(),
        end: false,
      })
    const chunks = browserDownloadChunks('w-1', 'b1', REPORT)
    expect((await chunks.next()).value).toEqual(expect.objectContaining({ received: 3, totalSize: 5 }))
    await expect(chunks.next()).rejects.toThrow('The Worker sent no bytes of report.pdf after 3 bytes, before its end.')
    expect(rpc.readBrowserDownload).toHaveBeenCalledTimes(2)
    expect(rpc.readBrowserDownload).toHaveBeenLastCalledWith('w-1', expect.objectContaining({ offset: 3n }))
  })

  it('refuses a read that moves nothing forward before the end', async () => {
    rpc.readBrowserDownload.mockResolvedValue({
      data: new Uint8Array(),
      end: false,
    })
    const chunks = browserDownloadChunks('w-1', 'b1', REPORT)
    await expect(chunks.next()).rejects.toThrow('The Worker sent no bytes of report.pdf after 0 bytes, before its end.')
    expect(rpc.readBrowserDownload).toHaveBeenCalledOnce()
  })
})

describe('BrowserDownloadsMenu', () => {
  it('lists each download with its size, and a download in progress as unusable', () => {
    renderMenu()
    expect(item('d1')).toHaveTextContent('report.pdf')
    expect(item('d1')).toHaveTextContent('5 B')
    expect(item('d1')).toBeEnabled()
    expect(item('d2')).toHaveTextContent('Downloading… 2.0 KiB')
    expect(item('d2')).toBeDisabled()
  })

  it('saves a download as a browser download on the web', async () => {
    serve(new TextEncoder().encode('%PDF!'))
    renderMenu()
    fireEvent.click(item('d1'))
    await waitFor(() => expect(blob.triggerBlobDownload).toHaveBeenCalledOnce())
    const [saved, name] = blob.triggerBlobDownload.mock.calls[0] as [Blob, string]
    expect(name).toBe('report.pdf')
    expect(await saved.text()).toBe('%PDF!')
    expect(bridge.fileSaveOpen).not.toHaveBeenCalled()
    // A browser download has no path on this device to show.
    expect(bridge.revealInFileManager).not.toHaveBeenCalled()
  })

  it('saves a download through the platform bridge on Desktop, and shows it', async () => {
    bridge.isTauriApp.mockReturnValue(true)
    serve(new TextEncoder().encode('%PDF!'))
    renderMenu()
    fireEvent.click(item('d1'))
    await waitFor(() => expect(bridge.fileSaveCommit).toHaveBeenCalledWith(7))
    expect(bridge.fileSaveOpen).toHaveBeenCalledWith('report.pdf')
    expect(new TextDecoder().decode(bridge.fileSaveWrite.mock.calls[0]![1] as Uint8Array)).toBe('%PDF!')
    await waitFor(() => expect(bridge.revealInFileManager).toHaveBeenCalledWith('/Users/alice/Downloads/report.pdf'))
    expect(blob.triggerBlobDownload).not.toHaveBeenCalled()
  })

  it('does not show a saved download when the preference says not to', async () => {
    bridge.isTauriApp.mockReturnValue(true)
    prefs.revealAfterDownload.mockReturnValue(false)
    serve(new TextEncoder().encode('%PDF!'))
    renderMenu()
    fireEvent.click(item('d1'))
    await waitFor(() => expect(bridge.fileSaveCommit).toHaveBeenCalledOnce())
    await Promise.resolve()
    expect(bridge.revealInFileManager).not.toHaveBeenCalled()
  })

  it('warns when a save fails, and removes the partial file on Desktop', async () => {
    bridge.isTauriApp.mockReturnValue(true)
    rpc.readBrowserDownload.mockRejectedValue(new Error('this browser tab has no download d1'))
    renderMenu()
    fireEvent.click(item('d1'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledWith('Cannot save report.pdf', expect.any(Error)))
    expect(bridge.fileSaveAbort).toHaveBeenCalledWith(7)
    expect(bridge.fileSaveCommit).not.toHaveBeenCalled()
    expect(bridge.revealInFileManager).not.toHaveBeenCalled()
  })

  it('lets the user save again after a failed save', async () => {
    rpc.readBrowserDownload.mockRejectedValueOnce(new Error('the Worker is offline'))
    renderMenu()
    fireEvent.click(item('d1'))
    await waitFor(() => expect(toasts.showWarnToast).toHaveBeenCalledOnce())
    await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeEnabled())
    expect(item('d1')).toBeEnabled()

    serve(new TextEncoder().encode('%PDF!'))
    fireEvent.click(item('d1'))
    await waitFor(() => expect(blob.triggerBlobDownload).toHaveBeenCalledOnce())
    expect(rpc.readBrowserDownload).toHaveBeenCalledTimes(2)
  })

  it('saves nothing for a download in progress', () => {
    renderMenu()
    fireEvent.click(item('d2'))
    expect(rpc.readBrowserDownload).not.toHaveBeenCalled()
  })

  it('runs one save at a time', async () => {
    let release!: () => void
    rpc.readBrowserDownload.mockImplementationOnce(() => new Promise((resolve) => {
      release = () => resolve({
        data: new TextEncoder().encode('%PDF!'),
        end: true,
      })
    }))
    const other = download({
      downloadId: 'd3',
      fileName: 'notes.txt',
      bytes: 3n,
      complete: true,
    })
    renderMenu([REPORT, other])
    fireEvent.click(item('d1'))
    expect(screen.getByTestId('browser-downloads-trigger')).toBeDisabled()
    expect(item('d1')).toBeDisabled()
    expect(item('d3')).toBeDisabled()
    fireEvent.click(item('d1'))
    fireEvent.click(item('d3'))
    expect(rpc.readBrowserDownload).toHaveBeenCalledOnce()
    release()
    await waitFor(() => expect(screen.getByTestId('browser-downloads-trigger')).toBeEnabled())
    expect(item('d3')).toBeEnabled()
  })

  it('offers a sibling Save as artifact button that disables in-progress, oversized, and archived downloads', async () => {
    const onSaveAsArtifact = vi.fn(async () => {})
    const inProgress = download({
      downloadId: 'd2',
      fileName: 'archive.tar.gz',
      bytes: 2048n,
      complete: false,
    })
    const oversized = download({
      downloadId: 'd-big',
      fileName: 'huge.zip',
      bytes: BigInt(11 * 1024 * 1024),
      complete: true,
    })
    const { unmount } = render(() => (
      <BrowserDownloadsMenu
        workerId="w-1"
        tabId="b1"
        downloads={[REPORT, inProgress, oversized]}
        onSaveAsArtifact={onSaveAsArtifact}
      />
    ))
    fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
    const saveButtons = screen.getAllByTestId('browser-download-save-artifact')
    expect(saveButtons).toHaveLength(3)
    // No nested button inside button.
    for (const btn of saveButtons)
      expect(btn.parentElement?.closest('button')).toBeNull()
    expect(saveButtons[0]).toBeEnabled()
    expect(saveButtons[1]).toBeDisabled()
    expect(saveButtons[2]).toBeDisabled()

    fireEvent.click(saveButtons[0]!)
    await waitFor(() => expect(onSaveAsArtifact).toHaveBeenCalledWith(REPORT))
    unmount()

    onSaveAsArtifact.mockClear()
    render(() => (
      <BrowserDownloadsMenu
        workerId="w-1"
        tabId="b1"
        downloads={[REPORT]}
        onSaveAsArtifact={onSaveAsArtifact}
        archived
      />
    ))
    fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
    const archivedSave = screen.getByTestId('browser-download-save-artifact')
    expect(archivedSave).toBeDisabled()
    fireEvent.click(archivedSave)
    expect(onSaveAsArtifact).not.toHaveBeenCalled()
  })

  it('resets saving state without an unhandled rejection when onSaveAsArtifact rejects', async () => {
    const unhandled: unknown[] = []
    const onUnhandled = (reason: unknown) => {
      unhandled.push(reason)
    }
    process.on('unhandledRejection', onUnhandled)
    try {
      const onSaveAsArtifact = vi.fn(() => Promise.reject(new Error('artifact publish failed')))
      render(() => (
        <BrowserDownloadsMenu
          workerId="w-1"
          tabId="b1"
          downloads={[REPORT]}
          onSaveAsArtifact={onSaveAsArtifact}
        />
      ))
      fireEvent.click(screen.getByTestId('browser-downloads-trigger'))
      const saveBtn = screen.getByTestId('browser-download-save-artifact')
      fireEvent.click(saveBtn)
      await waitFor(() => expect(saveBtn).toBeEnabled())
      expect(unhandled).toEqual([])
    }
    finally {
      process.off('unhandledRejection', onUnhandled)
    }
  })
})
