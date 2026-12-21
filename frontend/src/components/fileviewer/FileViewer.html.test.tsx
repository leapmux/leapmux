import type { HtmlPreviewAnchorHandle } from '~/components/artifacts/ArtifactHtmlPreview'
import type { FileViewMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, onCleanup, onMount } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { previewRegion } from '~/components/artifacts/artifactHtmlPreview.css'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { FileViewer } from './FileViewer'

const scrollToId = vi.fn(() => true)
let delayImages = false
let settleImages: (() => void) | undefined
const retirePreview = vi.hoisted(() => vi.fn())

vi.mock('~/api/workerRpc', () => ({
  workerArtifact: {
    listArtifacts: vi.fn().mockResolvedValue({ artifacts: [], nextCursor: '' }),
    publishArtifact: vi.fn(),
  },
  workerFile: {
    statFile: vi.fn(),
    readFile: vi.fn(),
  },
  workerGit: {
    readGitFile: vi.fn(),
  },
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

vi.mock('~/components/artifacts/ArtifactHtmlPreview', async () => {
  const actual = await vi.importActual<typeof import('~/components/artifacts/ArtifactHtmlPreview')>('~/components/artifacts/ArtifactHtmlPreview')
  return {
    ...actual,
    ArtifactHtmlPreview: (props: { bytes: Uint8Array, onAnchorHandle?: (handle: HtmlPreviewAnchorHandle) => void, onStaticMount?: (el: HTMLElement | undefined) => void, filePreview?: { retired: boolean } }) => {
      onCleanup(retirePreview)
      onMount(() => props.onAnchorHandle?.({ status: 'ready', scrollToId }))
      onCleanup(() => props.onStaticMount?.(undefined))
      return (
        <p
          ref={(el) => {
            const ready = () => props.onStaticMount?.(el)
            if (delayImages)
              settleImages = ready
            else
              ready()
          }}
          class={previewRegion}
          role="status"
          data-retired={props.filePreview?.retired}
        >
          {new TextDecoder().decode(props.bytes)}
        </p>
      )
    },
  }
})

// Render decoded source directly so async Pierre syntax highlighting never
// moves source text into a ShadowRoot while fake timers freeze waitFor().
vi.mock('./TextFileView', async () => {
  const actual = await vi.importActual<typeof import('./TextFileView')>('./TextFileView')
  return {
    ...actual,
    TextFileView: (props: { content: Uint8Array }) => (
      <pre aria-label="File source">{new TextDecoder().decode(props.content)}</pre>
    ),
  }
})

function workingPreview(markup: string, modTime: string, probe = false) {
  const content = new TextEncoder().encode(markup)
  return create(ReadFileResponseSchema, {
    content: probe
      ? content.slice(0, 1)
      : content,
    totalSize: BigInt(content.length),
    modTime,
    previewSha256: sha256(content),
  })
}

describe('FileViewer HTML', () => {
  afterEach(() => {
    delayImages = false
    settleImages = undefined
    vi.resetAllMocks()
    vi.useRealTimers()
  })

  it('withdraws the offline Browser action when the workspace is archived', async () => {
    const [archived, setArchived] = createSignal(false)
    const open = vi.fn()
    const file = workingPreview('<p>Working copy</p>', 'current')
    vi.mocked(workerFile.readFile).mockResolvedValue(file)
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/index.htm"
        visible
        workspaceArchived={archived()}
        onOpenInOfflineBrowserTab={open}
      />
    ))
    const name = 'Open in offline Browser tab'
    fireEvent.click(await screen.findByRole('button', { name }))
    expect(open).toHaveBeenCalledExactlyOnceWith(file.content)
    setArchived(true)
    expect(screen.queryByRole('button', { name })).toBeNull()
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
  })

  it('keeps a running Working preview through a transient file check failure', async () => {
    vi.useFakeTimers()
    const markup = '<p>Current report</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(markup, 'current'))
      .mockRejectedValueOnce(new ChannelError('rpc', 'Worker temporarily unavailable', { code: Code.Unavailable }))
      .mockResolvedValue(workingPreview(markup, 'current', true))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
    const preview = screen.getByRole('status')

    await vi.advanceTimersByTimeAsync(2000)
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
    expect(retirePreview).not.toHaveBeenCalled()
    expect(screen.getByRole('status')).toBe(preview)
  })

  it('keeps retired offsets until a new projection settles', async () => {
    vi.useFakeTimers()
    const held = deferred<ReturnType<typeof workingPreview>>()
    vi.mocked(workerFile.readFile).mockResolvedValueOnce(workingPreview('old', 'same')).mockResolvedValueOnce(workingPreview('new', 'same', true)).mockReturnValueOnce(held.promise)
    render(() => <FileViewer workerId="one" filePath="/report.htm" />)
    await vi.advanceTimersByTimeAsync(50)
    const outer = screen.getByTestId('file-viewer-content')
    outer.scrollTop = 700
    screen.getByRole('status').scrollLeft = 70
    await vi.advanceTimersByTimeAsync(1000)
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    outer.scrollTop = 0
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByRole('status').scrollLeft).toBe(70)
    expect(outer.scrollTop).toBe(700)
    held.resolve(workingPreview('new', 'same'))
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByRole('status').scrollLeft).toBe(70)
    expect(outer.scrollTop).toBe(700)
  })

  it.each(['source', 'hide', 'replace', 'gesture'])('preserves settled HTML geometry during an early %s', async (action) => {
    vi.useFakeTimers()
    let version = 'first'
    vi.mocked(workerFile.readFile).mockImplementation(async (_, request) => workingPreview(version, 'same', request.limit === 1n))
    const [visible, show] = createSignal(true)
    render(() => <FileViewer workerId="one" filePath="/images.htm" visible={visible()} />)
    await vi.advanceTimersByTimeAsync(50)
    const outer = screen.getByTestId('file-viewer-content')
    outer.scrollTop = 740
    screen.getByRole('status').scrollLeft = 62
    delayImages = true
    version = 'other'
    await vi.advanceTimersByTimeAsync(1000)
    expect(settleImages).toBeDefined()
    outer.scrollTop = 11
    screen.getByRole('status').scrollLeft = 9
    if (action === 'source') {
      const source = screen.getByRole('radio', { name: 'Source' })
      fireEvent.pointerDown(source)
      fireEvent.click(source)
      fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    }
    else if (action === 'hide') {
      show(false)
      show(true)
    }
    else if (action === 'replace') {
      version = 'final'
      await vi.advanceTimersByTimeAsync(1000)
    }
    else {
      fireEvent.wheel(outer)
      outer.scrollTop = 52
    }
    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(action === 'gesture'
      ? 52
      : 740)
    expect(screen.getByRole('status').scrollLeft).toBe(action === 'gesture'
      ? 9
      : 62)
  })

  it('retires before the replacement arrives and keeps the original static tree', async () => {
    vi.useFakeTimers()
    const held = deferred<ReturnType<typeof workingPreview>>()
    vi.mocked(workerFile.readFile).mockResolvedValueOnce(workingPreview('old', 'same')).mockResolvedValueOnce({
      ...workingPreview('new', 'same'),
      content: new Uint8Array([110]),
    }).mockReturnValueOnce(held.promise)
    render(() => <FileViewer workerId="one" filePath="/report.htm" />)
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByRole('status')).toHaveAttribute('data-retired', 'true')
    expect(screen.getByRole('status')).toHaveTextContent('old')
    expect(retirePreview).not.toHaveBeenCalled()
    held.resolve(workingPreview('new', 'same'))
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByRole('status')).toHaveTextContent('new')
    expect(retirePreview).toHaveBeenCalledOnce()
  })

  it('retires the old Working preview when the same path changes and opens the new bytes in static Preview', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>old bytes</p>'
    const newMarkup = '<p>new bytes</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(oldMarkup, 'same'))
      .mockResolvedValueOnce(workingPreview(newMarkup, 'same', true))
      .mockResolvedValue(workingPreview(newMarkup, 'same'))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
    expect(screen.getByRole('status')).toHaveTextContent(oldMarkup)

    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.readFile).toHaveBeenNthCalledWith(2, 'w1', {
      path: '/repo/index.html',
      limit: 1n,
      includePreviewDigest: true,
    }, expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))
    expect(retirePreview).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(newMarkup))
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
  })

  it('preserves Source mode across Working HTML reloads and resets to Preview for a new file path', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>old source</p>'
    const newMarkup = '<p>updated source</p>'
    const otherMarkup = '<p>other file</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(oldMarkup, 'v1'))
      .mockResolvedValueOnce(workingPreview(newMarkup, 'v2', true))
      .mockResolvedValueOnce(workingPreview(newMarkup, 'v2'))
      .mockResolvedValue(workingPreview(otherMarkup, 'v1'))
    const [filePath, setFilePath] = createSignal('/repo/index.html')
    render(() => <FileViewer workerId="w1" filePath={filePath()} visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))

    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(screen.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByText(oldMarkup)).toBeVisible()

    // A Working-file update reloads the bytes while staying in Source mode.
    await vi.advanceTimersByTimeAsync(1000)
    await waitFor(() => expect(screen.getByText(newMarkup)).toBeVisible())
    expect(screen.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true')

    // Opening a different HTML file resets back to Preview.
    setFilePath('/repo/other.html')
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
    expect(screen.getByRole('status')).toHaveTextContent(otherMarkup)
  })

  it('keeps checking a visible Working file after it disappears', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>Before removal</p>'
    const newMarkup = '<p>After recovery</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(oldMarkup, 'before'))
      .mockRejectedValueOnce(new ChannelError('rpc', 'Working file is missing', { code: Code.NotFound }))
      .mockResolvedValueOnce(workingPreview(newMarkup, 'after'))
    vi.mocked(workerFile.statFile)
      .mockRejectedValueOnce(new ChannelError('rpc', 'Worker temporarily unavailable', { code: Code.Unavailable }))
      .mockResolvedValue(create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          size: BigInt(newMarkup.length),
          modTime: 'after',
        }),
      }))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
    expect(screen.getByRole('status')).toHaveTextContent(oldMarkup)

    await vi.advanceTimersByTimeAsync(1000)
    expect(retirePreview).toHaveBeenCalledOnce()
    expect(screen.getByText('Working file is missing')).toBeVisible()
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.readFile).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.statFile).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(newMarkup))
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
  })

  it('refreshes oversize HTML prefixes and verifies the whole file when it shrinks', async () => {
    vi.useFakeTimers()
    const size = 11n * 1024n * 1024n
    const metadata = create(ReadFileResponseSchema, { totalSize: size })
    const prefix = (markup: string, probe = false) => ({
      ...workingPreview(markup, 'same', probe),
      totalSize: size,
    })
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(metadata)
      .mockResolvedValueOnce(prefix('old'))
      .mockResolvedValueOnce(prefix('new', true))
      .mockResolvedValueOnce(metadata)
      .mockResolvedValueOnce(prefix('new'))
      .mockResolvedValueOnce(workingPreview('fit', 'same', true))
      .mockResolvedValueOnce(workingPreview('fit', 'same'))
    render(() => <FileViewer workerId="w" filePath="/wide.htm" />)
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByLabelText('File source')).toHaveTextContent('old')
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByLabelText('File source')).toHaveTextContent('new')
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByRole('status')).toHaveTextContent('fit')
    expect(vi.mocked(workerFile.readFile).mock.calls.at(-1)?.[1]).toMatchObject({ includePreviewDigest: true, metaOnlyIfTruncated: true })
  })

  it('retires a stale Git snapshot during a transfer and checks the ref again when the download ends', async () => {
    vi.useFakeTimers()
    const transfer = deferred<null>()
    const fileDownload = await import('~/lib/fileDownload')
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockReturnValue(transfer.promise)
    const old = '<h1>HEAD report</h1>'
    const next = '<h1>Staged report</h1>'
    const snapshot = (markup: string, probe = false) => create(ReadGitFileResponseSchema, {
      exists: true,
      content: new TextEncoder().encode(probe
        ? markup.slice(0, 1)
        : markup),
      totalSize: BigInt(markup.length),
      blobOid: markup === old
        ? '815977ce6896a60a9d65f538bbada1cbf8243d12'
        : 'e51aef857fba9ed00349badf1288bf8b0972836c',
    })
    const held = deferred<ReturnType<typeof snapshot>>()
    const git = vi.mocked(workerGit.readGitFile).mockResolvedValueOnce(snapshot(old)).mockReturnValueOnce(held.promise).mockResolvedValueOnce(snapshot(old)).mockImplementation(async (_, req) => snapshot(next, req.limit === 1n))
    try {
      render(() => <FileViewer workerId="one" filePath="/report.html" fileViewMode="head" />)
      await vi.advanceTimersByTimeAsync(1000)
      fireEvent.click(screen.getByTestId('file-actions-trigger'))
      fireEvent.click(screen.getByTestId('file-actions-download-button'))
      await vi.advanceTimersByTimeAsync(0)
      expect(save).toHaveBeenCalledOnce()
      held.resolve(snapshot(next, true))
      await vi.advanceTimersByTimeAsync(3000)
      expect(screen.getByRole('status')).toHaveAttribute('data-retired', 'true')
      expect(screen.getByRole('status')).toHaveTextContent(old)
      const count = git.mock.calls.length
      transfer.resolve(null)
      await vi.advanceTimersByTimeAsync(0)
      expect(git.mock.calls[count]?.[1].limit).toBe(1n)
      expect(screen.getByRole('status')).toHaveTextContent(next)
      expect(save.mock.calls[0]?.[0]).toEqual(new TextEncoder().encode(old))
    }
    finally {
      save.mockRestore()
    }
  })

  it('defers the latest anchor to the fresh projection while the old report is retired', async () => {
    vi.useFakeTimers()
    const held = deferred<ReturnType<typeof workingPreview>>()
    vi.mocked(workerFile.readFile).mockResolvedValueOnce(workingPreview('old', 'same')).mockResolvedValueOnce(workingPreview('new', 'same', true)).mockReturnValueOnce(held.promise)
    const [target, change] = createSignal<{ fragment: string, nonce: number }>()
    const consume = vi.fn()
    scrollToId.mockReturnValue(true)
    render(() => <FileViewer workerId="one" filePath="/report.htm" navigationTarget={target()} onNavigationConsumed={consume} />)
    await vi.advanceTimersByTimeAsync(1000)
    change({ fragment: 'obsolete', nonce: 1 })
    change({ fragment: 'fresh', nonce: 2 })
    expect(consume).not.toHaveBeenCalled()
    expect(scrollToId).not.toHaveBeenCalled()
    held.resolve(workingPreview('<h1 id="fresh">Title</h1>', 'after'))
    await vi.advanceTimersByTimeAsync(50)
    expect(consume).toHaveBeenCalledExactlyOnceWith(2)
    expect(scrollToId).toHaveBeenCalledExactlyOnceWith('fresh', expect.any(Number))
  })

  it('removes refused HTML while an already selected transfer settles', async () => {
    vi.useFakeTimers()
    const transfer = deferred<null>()
    const fileDownload = await import('~/lib/fileDownload')
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockReturnValue(transfer.promise)
    const content = new TextEncoder().encode('<h1>HEAD report</h1>')
    const version = create(ReadGitFileResponseSchema, {
      exists: true,
      content,
      totalSize: BigInt(content.length),
      blobOid: '815977ce6896a60a9d65f538bbada1cbf8243d12',
    })
    const held = deferred<typeof version>()
    vi.mocked(workerGit.readGitFile).mockResolvedValueOnce(version).mockReturnValueOnce(held.promise).mockResolvedValue(version)
    try {
      render(() => <FileViewer workerId="one" filePath="/report.html" fileViewMode="head" />)
      await vi.advanceTimersByTimeAsync(1000)
      fireEvent.click(screen.getByTestId('file-actions-trigger'))
      fireEvent.click(screen.getByTestId('file-actions-download-button'))
      await vi.advanceTimersByTimeAsync(0)
      expect(save).toHaveBeenCalledOnce()
      held.reject(new ChannelError('rpc', 'Access denied', { code: Code.PermissionDenied }))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.queryByText(/HEAD report/)).toBeNull()
      expect(screen.getByText('Access denied')).toBeVisible()
      transfer.resolve(null)
      await vi.advanceTimersByTimeAsync(1000)
      expect(screen.getByRole('status')).toHaveTextContent('HEAD report')
    }
    finally {
      save.mockRestore()
    }
  })

  it('opens only the selected Git snapshot offline while the Working copy is missing', async () => {
    vi.mocked(workerFile.readFile).mockRejectedValue(new Error('Working file is missing'))
    const head = '<h1>HEAD report</h1>'
    const staged = '<h1>Staged report</h1>'
    vi.mocked(workerGit.readGitFile).mockImplementation(async (_workerId, request) => {
      const markup = request.ref === GitFileRef.HEAD
        ? head
        : staged
      return create(ReadGitFileResponseSchema, {
        exists: true,
        content: new TextEncoder().encode(markup),
        totalSize: BigInt(markup.length),
        blobOid: request.ref === GitFileRef.HEAD
          ? '815977ce6896a60a9d65f538bbada1cbf8243d12'
          : 'e51aef857fba9ed00349badf1288bf8b0972836c',
      })
    })
    const [mode, setMode] = createSignal<FileViewMode>('working')
    const open = vi.fn()
    const action = () => screen.queryByRole('button', { name: 'Open in offline Browser tab' })
    render(() => (
      <FileViewer
        workerId="w1"
        filePath="/repo/index.html"
        fileViewMode={mode()}
        visible
        onOpenInOfflineBrowserTab={open}
      />
    ))
    await screen.findByText('Working file is missing')
    expect(action()).toBeNull()

    for (const [ref, markup] of [
      ['head', head],
      ['staged', staged],
    ] as const) {
      setMode(ref)
      expect(action()).toBeNull()
      await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
      expect(screen.queryByText('Working file is missing')).toBeNull()
      expect(screen.getByTestId('file-actions-trigger')).toBeVisible()
      expect(screen.getByRole('status')).toHaveTextContent(markup)
      fireEvent.click(action()!)
      expect(open).toHaveBeenLastCalledWith(new TextEncoder().encode(markup))
    }
    expect(open).toHaveBeenCalledTimes(2)
    expect(workerGit.readGitFile).toHaveBeenCalledTimes(2)
    vi.mocked(workerGit.readGitFile).mockRejectedValueOnce(new Error('HEAD is unavailable'))
    setMode('head')
    await screen.findByText('HEAD is unavailable')
    expect(action()).toBeNull()
  })
})
