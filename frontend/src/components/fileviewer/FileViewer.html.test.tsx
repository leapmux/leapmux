import type { FileViewMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { sha256 } from '@noble/hashes/sha2.js'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, onCleanup } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { FileViewer } from './FileViewer'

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
    ArtifactHtmlPreview: (props: { bytes: Uint8Array }) => {
      onCleanup(retirePreview)
      return <p role="status">{new TextDecoder().decode(props.bytes)}</p>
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

function workingPreview(markup: string, modTime: string) {
  const content = new TextEncoder().encode(markup)
  return create(ReadFileResponseSchema, {
    content,
    totalSize: BigInt(content.length),
    modTime,
    previewSha256: sha256(content),
  })
}

describe('FileViewer HTML', () => {
  afterEach(() => {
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
      .mockResolvedValue(workingPreview(markup, 'current'))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true'))
    const preview = screen.getByRole('status')

    await vi.advanceTimersByTimeAsync(2000)
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
    expect(retirePreview).not.toHaveBeenCalled()
    expect(screen.getByRole('status')).toBe(preview)
  })

  it('retires the old Working preview when the same path changes and opens the new bytes in static Preview', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>old bytes</p>'
    const newMarkup = '<p>new bytes</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(oldMarkup, 'same'))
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
      .mockResolvedValueOnce(workingPreview(newMarkup, 'v2'))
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
      .mockRejectedValueOnce(new Error('Working file is missing'))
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
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.statFile).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(newMarkup))
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
    expect(workerFile.readFile).toHaveBeenCalledTimes(4)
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
