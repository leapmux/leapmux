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
import { MAX_ARTIFACT_MARKUP_BYTES } from '~/generated/contracts/artifacts'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { GitFileRef, ReadGitFileResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { PREFIX_FILE_SCROLL, sessionStorageGet, sessionStorageSet } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { deferred } from '~/test-support/async'
import { platformBridgeFileSaveStubs } from '~/test-support/saveActionsMocks'
import { composedTextContent, queryComposed } from '~/test-support/shadowDomQueries'
import { previewResp } from '~/test-support/workerRpcMocks'
import { FileViewer } from './FileViewer'
import { textViewContainer } from './FileViewer.css'

const scrollToId = vi.fn((markup: string, fragment: string, _clearance: number | undefined) => markup.includes(`id="${fragment}"`))
const sourcePane = () => screen.getByTestId('file-viewer-content').querySelector<HTMLElement>(`.${textViewContainer}`)!
let delayImages = false
let delayAnchor = false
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
      onMount(() => {
        if (!delayAnchor) {
          props.onAnchorHandle?.({
            status: 'ready',
            scrollToId: (fragment, clearance) => scrollToId(new TextDecoder().decode(props.bytes), fragment, clearance),
          })
        }
      })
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
    delayAnchor = false
    settleImages = undefined
    vi.resetAllMocks()
    scrollToId.mockImplementation((markup, fragment) => markup.includes(`id="${fragment}"`))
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

  it.each([0, 31, 33])('keeps a running preview when a changed size has a %i-byte digest', async (length) => {
    vi.useFakeTimers()
    const bad = workingPreview('longer', 'changed', true)
    bad.previewSha256 = new Uint8Array(length)
    vi.mocked(workerFile.readFile).mockResolvedValueOnce(workingPreview('old', 'initial')).mockResolvedValueOnce(bad)
    render(() => <FileViewer workerId="one" filePath="/report.htm" />)
    await vi.advanceTimersByTimeAsync(50)
    const original = screen.getByRole('status')
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.readFile).toHaveBeenCalledTimes(2)
    expect(screen.getByRole('status')).toBe(original)
    expect(original).toHaveAttribute('data-retired', 'false')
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

  it.each([
    {
      axis: 'top',
      next: 52,
      top: 52,
      left: 62,
    },
    {
      axis: 'top',
      next: 0,
      top: 0,
      left: 62,
    },
    {
      axis: 'left',
      next: 0,
      top: 740,
      left: 0,
    },
  ] as const)('keeps a newer $axis offset of $next if the preview hides before its images settle', async ({ axis, next, top, left }) => {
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
    const preview = screen.getByRole('status')
    outer.scrollTop = 11
    preview.scrollLeft = 9
    if (axis === 'top') {
      fireEvent.wheel(outer, { deltaY: next - 11 })
      outer.scrollTop = next
    }
    else {
      fireEvent.wheel(preview, { deltaX: next - 9 })
      preview.scrollLeft = next
    }

    show(false)
    outer.scrollTop = 0
    show(true)
    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(top)
    expect(screen.getByRole('status').scrollLeft).toBe(left)
  })

  it.each(['before readiness', 'before the restore frame', 'after the restore frame'])('keeps the saved position after a pointer press and layout clamp when the viewer hides %s', async (hide) => {
    vi.useFakeTimers()
    let version = 'first'
    vi.mocked(workerFile.readFile).mockImplementation(async (_, request) => workingPreview(version, 'same', request.limit === 1n))
    const [visible, show] = createSignal(true)
    render(() => <FileViewer workerId="one" filePath="/clamp.htm" visible={visible()} />)
    await vi.advanceTimersByTimeAsync(50)
    const outer = screen.getByTestId('file-viewer-content')
    outer.scrollTop = 740
    screen.getByRole('status').scrollLeft = 62

    delayImages = true
    version = 'second'
    await vi.advanceTimersByTimeAsync(1000)
    const preview = screen.getByRole('status')
    outer.scrollTop = 200
    preview.scrollLeft = 20
    fireEvent.pointerDown(outer)
    if (hide === 'before the restore frame')
      settleImages!()
    outer.scrollTop = 0
    preview.scrollLeft = 0
    fireEvent.scroll(outer)
    fireEvent.scroll(preview)

    if (hide === 'after the restore frame') {
      settleImages!()
      await vi.advanceTimersByTimeAsync(50)
      expect(outer.scrollTop).toBe(0)
    }

    show(false)
    show(true)
    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(740)
    expect(screen.getByRole('status').scrollLeft).toBe(62)
  })

  it('uses settled geometry after a scroll interrupts restoration before settlement', async () => {
    vi.useFakeTimers()
    let version = 'first'
    vi.mocked(workerFile.readFile).mockImplementation(async (_, request) => workingPreview(version, 'same', request.limit === 1n))
    const [visible, show] = createSignal(true)
    render(() => <FileViewer workerId="one" filePath="/settled.htm" visible={visible()} />)
    await vi.advanceTimersByTimeAsync(50)
    const outer = screen.getByTestId('file-viewer-content')
    outer.scrollTop = 740

    delayImages = true
    version = 'second'
    await vi.advanceTimersByTimeAsync(1000)
    outer.scrollTop = 200
    fireEvent.wheel(outer, { deltaY: -148 })
    outer.scrollTop = 52
    fireEvent.scroll(outer)
    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(52)

    fireEvent.wheel(outer, { deltaY: 148 })
    outer.scrollTop = 200
    fireEvent.scroll(outer)
    show(false)
    outer.scrollTop = 0
    show(true)
    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(200)
  })

  it.each(['geometry', 'navigation'])('retains a stored position on disposal while %s is pending', async (pending) => {
    vi.useFakeTimers()
    const filePath = `/pending-${pending}.htm`
    const key = PREFIX_FILE_SCROLL + JSON.stringify([
      'one',
      filePath,
      'working',
      '',
      'preview',
    ])
    const saved = {
      outer: { top: 740, left: 0 },
      preview: { top: 0, left: 62 },
    }
    sessionStorageSet(key, saved)
    delayImages = pending === 'geometry'
    delayAnchor = pending === 'navigation'
    const markup = '<p id="target">Text</p>'
    vi.mocked(workerFile.readFile).mockResolvedValue(workingPreview(markup, 'same'))
    const consume = vi.fn()

    const viewer = render(() => (
      <FileViewer
        workerId="one"
        filePath={filePath}
        navigationTarget={pending === 'navigation'
          ? { fragment: 'target', nonce: 1 }
          : undefined}
        onNavigationConsumed={consume}
      />
    ))
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByRole('status')).toHaveTextContent(markup)
    expect(consume).not.toHaveBeenCalled()
    expect(sessionStorageGet(key)).toEqual(saved)
    viewer.unmount()
    expect(sessionStorageGet(key)).toEqual(saved)

    delayImages = false
    delayAnchor = false
    render(() => <FileViewer workerId="one" filePath={filePath} />)
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByTestId('file-viewer-content').scrollTop).toBe(740)
    expect(screen.getByRole('status').scrollLeft).toBe(62)
    expect(sessionStorageGet(key)).toBeUndefined()
  })

  it('restores its pending position without deleting a newer saved position', async () => {
    vi.useFakeTimers()
    delayImages = true
    const key = `${PREFIX_FILE_SCROLL}["one","/newer-position.htm","working","","preview"]`
    sessionStorageSet(key, {
      outer: { top: 500, left: 0 },
    })
    vi.mocked(workerFile.readFile).mockResolvedValue(workingPreview('markup', 'same'))
    render(() => <FileViewer workerId="one" filePath="/newer-position.htm" />)
    await vi.advanceTimersByTimeAsync(0)
    expect(settleImages).toBeDefined()
    const newer = {
      outer: { top: 200, left: 8 },
    }
    sessionStorageSet(key, newer)

    settleImages!()
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByTestId('file-viewer-content').scrollTop).toBe(500)
    expect(sessionStorageGet(key)).toEqual(newer)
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
    expect(composedTextContent(sourcePane())).toContain(oldMarkup)
    await vi.advanceTimersByTimeAsync(50)
    const outer = screen.getByTestId('file-viewer-content')
    outer.scrollTop = 230
    sourcePane().scrollTop = 410
    sourcePane().scrollLeft = 24

    // A Working-file update reloads the bytes while staying in Source mode.
    await vi.advanceTimersByTimeAsync(1000)
    await waitFor(() => expect(composedTextContent(sourcePane())).toContain(newMarkup))
    await vi.advanceTimersByTimeAsync(50)
    expect(outer.scrollTop).toBe(230)
    expect(sourcePane().scrollTop).toBe(410)
    expect(sourcePane().scrollLeft).toBe(24)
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

  it('retires a preview when a metadata-only probe reports an oversized whole file', async () => {
    vi.useFakeTimers()
    const size = MAX_ARTIFACT_MARKUP_BYTES + 1
    const metadata = create(ReadFileResponseSchema, {
      totalSize: BigInt(size),
    })
    const prefix = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x20)
    prefix.set(new TextEncoder().encode('oversized source'))
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview('old', 'initial'))
      .mockResolvedValueOnce(metadata)
      .mockResolvedValueOnce(metadata)
      .mockResolvedValueOnce(previewResp(prefix, size, prefix))
    render(() => <FileViewer workerId="one" filePath="/report.htm" />)
    await vi.advanceTimersByTimeAsync(1000)
    expect(retirePreview).toHaveBeenCalledOnce()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-disabled', 'true')
    expect(composedTextContent(sourcePane())).toContain('oversized source')
    expect(vi.mocked(workerFile.readFile).mock.calls.at(-1)?.[1].previewPrefixBytes).toBe(BigInt(FILE_READ_LIMIT_BYTES))
  })

  it('refreshes oversize HTML prefixes and verifies the whole file when it shrinks', async () => {
    vi.useFakeTimers()
    const size = 11 * 1024 * 1024
    const metadata = create(ReadFileResponseSchema, {
      totalSize: BigInt(size),
    })
    const prefix = (markup: string, probe = false) => {
      const bytes = new Uint8Array(FILE_READ_LIMIT_BYTES).fill(0x20)
      bytes.set(new TextEncoder().encode(markup))
      return previewResp(probe
        ? bytes.subarray(0, 1)
        : bytes, size, bytes, 'same')
    }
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
    expect(composedTextContent(sourcePane())).toContain('old')
    await vi.advanceTimersByTimeAsync(1000)
    expect(composedTextContent(sourcePane())).toContain('new')
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByRole('status')).toHaveTextContent('fit')
    const requests = vi.mocked(workerFile.readFile).mock.calls.map(([, request]) => request)
    const coverage = {
      includePreviewDigest: true,
      previewPrefixBytes: BigInt(FILE_READ_LIMIT_BYTES),
    }
    expect(requests.filter(request => request.previewPrefixBytes === coverage.previewPrefixBytes)).toEqual([
      expect.objectContaining({
        ...coverage,
        limit: BigInt(FILE_READ_LIMIT_BYTES),
      }),
      expect.objectContaining({ ...coverage, limit: 1n }),
      expect.objectContaining({
        ...coverage,
        limit: BigInt(FILE_READ_LIMIT_BYTES),
      }),
      expect.objectContaining({ ...coverage, limit: 1n }),
    ])
    expect(requests.at(-1)).toMatchObject({ includePreviewDigest: true, metaOnlyIfTruncated: true })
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
      await vi.advanceTimersByTimeAsync(2000)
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
    render(() => <FileViewer workerId="one" filePath="/report.htm" navigationTarget={target()} onNavigationConsumed={consume} />)
    await vi.advanceTimersByTimeAsync(1000)
    change({ fragment: 'obsolete', nonce: 1 })
    change({ fragment: 'fresh', nonce: 2 })
    expect(consume).not.toHaveBeenCalled()
    expect(scrollToId).not.toHaveBeenCalled()
    held.resolve(workingPreview('<h1 id="fresh">Title</h1>', 'after'))
    await vi.advanceTimersByTimeAsync(50)
    expect(consume).toHaveBeenCalledExactlyOnceWith(2)
    expect(scrollToId).toHaveBeenCalledExactlyOnceWith('<h1 id="fresh">Title</h1>', 'fresh', expect.any(Number))
  })

  it('preserves a line jump for fresh Source when a replacement retires the current bytes', async () => {
    vi.useFakeTimers()
    const old = '<p>old</p>\n<p>old line</p>'
    const next = '<p>new</p>\n<p>new line</p>'
    const held = deferred<ReturnType<typeof workingPreview>>()
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview(old, 'same'))
      .mockResolvedValueOnce(workingPreview(next, 'same', true))
      .mockReturnValueOnce(held.promise)
    const [target, setTarget] = createSignal<{ lineRange: { startLine: number, endLine: number }, nonce: number }>()
    const consume = vi.fn()
    render(() => <FileViewer workerId="one" filePath="/line.htm" navigationTarget={target()} onNavigationConsumed={consume} />)
    await vi.advanceTimersByTimeAsync(50)
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    await vi.advanceTimersByTimeAsync(1000)
    setTarget({
      lineRange: { startLine: 2, endLine: 2 },
      nonce: 9,
    })
    expect(composedTextContent(sourcePane())).toContain('old line')
    expect(consume).not.toHaveBeenCalled()
    expect(queryComposed(sourcePane(), '[data-selected-line]')).toBeNull()

    held.resolve(workingPreview(next, 'same'))
    await vi.advanceTimersByTimeAsync(50)
    expect(consume).toHaveBeenCalledExactlyOnceWith(9)
    expect(queryComposed(sourcePane(), '[data-line][data-selected-line], [data-plain-line][data-selected-line]')).toHaveTextContent('new line')
    expect(screen.getByRole('radio', { name: 'Source' })).toBeChecked()
  })

  it.each([
    { code: Code.InvalidArgument, message: 'Expected a regular file' },
    { code: Code.Aborted, message: 'File changed during the read' },
  ])('retires Working HTML after $message and recovers without reopening', async ({ code, message }) => {
    vi.useFakeTimers()
    const recovered = '<p>Recovered</p>'
    vi.mocked(workerFile.readFile)
      .mockResolvedValueOnce(workingPreview('<p>Old bytes</p>', 'old'))
      .mockRejectedValueOnce(new ChannelError('rpc', message, { code }))
      .mockResolvedValueOnce(workingPreview(recovered, 'new'))
    vi.mocked(workerFile.statFile).mockResolvedValue(create(StatFileResponseSchema, {
      info: create(FileInfoSchema, {
        size: BigInt(recovered.length),
        modTime: 'new',
      }),
    }))
    render(() => <FileViewer workerId="one" filePath="/unstable.htm" />)
    await vi.advanceTimersByTimeAsync(50)
    expect(screen.getByRole('status')).toHaveTextContent('Old bytes')
    await vi.advanceTimersByTimeAsync(1000)
    expect(screen.getByText(message)).toBeVisible()
    expect(screen.queryByText(/Old bytes/)).toBeNull()
    expect(retirePreview).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(1000)
    expect(workerFile.statFile).toHaveBeenCalledOnce()
    expect(screen.getByRole('status')).toHaveTextContent(recovered)
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
  })

  it.each([
    { mode: 'head', ref: GitFileRef.HEAD },
    { mode: 'staged', ref: GitFileRef.STAGED },
  ] as const)('retires a missing $mode HTML blob on the Git cadence and opens the recovered ref in Preview', async ({ mode, ref }) => {
    vi.useFakeTimers()
    const initial = '<p>Git initial</p>'
    const recovered = '<p>Git recovered</p>'
    const gitVersion = (markup: string, blobOid: string, limit: bigint | undefined) => {
      const bytes = new TextEncoder().encode(markup)
      return create(ReadGitFileResponseSchema, {
        exists: true,
        content: limit
          ? bytes.slice(0, Number(limit))
          : bytes,
        totalSize: BigInt(bytes.length),
        blobOid,
      })
    }
    let snapshot: 'initial' | 'missing' | 'recovered' = 'initial'
    vi.mocked(workerGit.readGitFile).mockImplementation(async (_, { limit }) => {
      switch (snapshot) {
        case 'initial':
          return gitVersion(initial, '33683445b58e8242519e04894eb1d3dc41dd002c', limit)
        case 'missing':
          return create(ReadGitFileResponseSchema)
        case 'recovered':
          return gitVersion(recovered, '9d1c61ca2f01e8b0f9d067fa9e0e3933bf1ced3a', limit)
      }
    })
    render(() => <FileViewer workerId="one" filePath="/removed.html" fileViewMode={mode} />)
    await vi.advanceTimersByTimeAsync(0)
    expect(screen.getByRole('status')).toHaveTextContent(initial)
    snapshot = 'missing'
    await vi.advanceTimersByTimeAsync(1999)
    expect(workerGit.readGitFile).toHaveBeenCalledOnce()
    await vi.advanceTimersByTimeAsync(1)
    expect(workerGit.readGitFile).toHaveBeenLastCalledWith('one', { path: '/removed.html', ref, limit: 1n }, expect.anything())
    expect(screen.getByText('File does not exist at this ref')).toBeVisible()
    expect(screen.queryByText(/Git initial/)).toBeNull()
    expect(retirePreview).toHaveBeenCalledOnce()
    snapshot = 'recovered'
    await vi.advanceTimersByTimeAsync(2000)
    expect(screen.getByRole('status')).toHaveTextContent(recovered)
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeChecked()
    expect(workerFile.readFile).not.toHaveBeenCalled()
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
      await vi.advanceTimersByTimeAsync(2000)
      fireEvent.click(screen.getByTestId('file-actions-trigger'))
      fireEvent.click(screen.getByTestId('file-actions-download-button'))
      await vi.advanceTimersByTimeAsync(0)
      expect(save).toHaveBeenCalledOnce()
      held.reject(new ChannelError('rpc', 'Access denied', { code: Code.PermissionDenied }))
      await vi.advanceTimersByTimeAsync(0)
      expect(screen.queryByText(/HEAD report/)).toBeNull()
      expect(screen.getByText('Access denied')).toBeVisible()
      transfer.resolve(null)
      await vi.advanceTimersByTimeAsync(2000)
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
