import type { FileViewMode } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal, onCleanup } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerFile, workerGit } from '~/api/workerRpc'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { FileViewer } from './FileViewer'

const retirePreview = vi.hoisted(() => vi.fn())

vi.mock('~/api/workerRpc', () => ({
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

vi.mock('~/components/artifacts/ArtifactHtmlPreview', () => ({
  ArtifactHtmlPreview: (props: { bytes: Uint8Array }) => {
    onCleanup(retirePreview)
    return <p role="status">{new TextDecoder().decode(props.bytes)}</p>
  },
}))

describe('FileViewer HTML', () => {
  afterEach(() => {
    vi.resetAllMocks()
    vi.useRealTimers()
  })

  it('retires the old Working preview when the same path changes and opens the new bytes in Source', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>old bytes</p>'
    const newMarkup = '<p>new bytes</p>'
    const bytes = new TextEncoder()
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(create(ReadFileResponseSchema, {
        content: bytes.encode(oldMarkup),
        totalSize: BigInt(oldMarkup.length),
        modTime: 'old',
      }))
      .mockResolvedValueOnce(create(ReadFileResponseSchema, {
        content: bytes.encode(newMarkup),
        totalSize: BigInt(newMarkup.length),
        modTime: 'new',
      }))
    vi.mocked(workerFile.statFile).mockResolvedValue(create(StatFileResponseSchema, {
      info: create(FileInfoSchema, {
        size: BigInt(newMarkup.length),
        modTime: 'new',
      }),
    }))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toBeEnabled())
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(screen.getByRole('status')).toHaveTextContent(oldMarkup)

    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.statFile).toHaveBeenCalledWith('w1', { path: '/repo/index.html' }, expect.objectContaining({
      signal: expect.any(AbortSignal),
    }))
    expect(retirePreview).toHaveBeenCalledOnce()
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(screen.getByRole('status')).toHaveTextContent(newMarkup)
    expect(workerFile.readFile).toHaveBeenCalledTimes(2)
  })

  it('keeps checking a visible Working file after both a stat and its replacement read fail', async () => {
    vi.useFakeTimers()
    const oldMarkup = '<p>Before removal</p>'
    const newMarkup = '<p>After recovery</p>'
    const encode = (markup: string, modTime: string) => create(ReadFileResponseSchema, {
      content: new TextEncoder().encode(markup),
      totalSize: BigInt(markup.length),
      modTime,
    })
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(encode(oldMarkup, 'before'))
      .mockRejectedValueOnce(new Error('Working file is missing'))
      .mockResolvedValueOnce(encode(newMarkup, 'after'))
    vi.mocked(workerFile.statFile)
      .mockRejectedValueOnce(new Error('Working stat failed'))
      .mockRejectedValueOnce(new Error('Working stat failed again'))
      .mockResolvedValue(create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          size: BigInt(newMarkup.length),
          modTime: 'after',
        }),
      }))
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" visible />)
    await waitFor(() => expect(screen.getByRole('radio', { name: 'Preview' })).toBeEnabled())
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(screen.getByRole('status')).toHaveTextContent(oldMarkup)

    await vi.advanceTimersByTimeAsync(1000)
    expect(retirePreview).toHaveBeenCalledOnce()
    expect(screen.getByText('Working file is missing')).toBeVisible()
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.readFile).toHaveBeenCalledTimes(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.statFile).toHaveBeenCalledTimes(3)
    expect(screen.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true')
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(screen.getByRole('status')).toHaveTextContent(newMarkup)
    expect(workerFile.readFile).toHaveBeenCalledTimes(3)
  })

  it('shows HEAD and Staged HTML while the Working copy is missing', async () => {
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
    render(() => <FileViewer workerId="w1" filePath="/repo/index.html" fileViewMode={mode()} visible />)
    await screen.findByText('Working file is missing')

    for (const [ref, markup] of [
      ['head', head],
      ['staged', staged],
    ] as const) {
      setMode(ref)
      await waitFor(() => expect(screen.getByRole('radio', { name: 'Source' })).toHaveAttribute('aria-checked', 'true'))
      expect(screen.queryByText('Working file is missing')).toBeNull()
      expect(screen.getByTestId('file-actions-trigger')).toBeVisible()
      fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
      expect(screen.getByRole('status')).toHaveTextContent(markup)
    }
  })
})
