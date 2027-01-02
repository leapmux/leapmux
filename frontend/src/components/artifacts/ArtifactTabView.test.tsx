import type { ArtifactAddress, GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create, toBinary } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { cleanup, fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, onTestFinished, vi } from 'vitest'
import * as platformBridge from '~/api/platformBridge'
import { workerArtifact, workerFile } from '~/api/workerRpc'
import { loadChartRuntime } from '~/components/charts/chartRuntime'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { stubElementBox, stubElementBoxAndResize } from '~/components/chat/markdownToc/markdownToc.test-support'
import * as toast from '~/components/common/Toast'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  ArtifactAddressSchema,
  ArtifactComputerCaptureKind,
  ArtifactKind,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  ArtifactTableDataSchema,
  GetArtifactResponseSchema,
  ListArtifactRevisionsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { FileInfoSchema, ReadFileResponseSchema, StatFileResponseSchema } from '~/generated/proto/leapmux/v1/file_pb'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import * as mobileLayout from '~/hooks/useIsMobileLayout'
import { parseArtifactHtml, toPreviewTreePayload } from '~/lib/artifactHtmlParser'
import * as artifactHtmlWorker from '~/lib/artifactHtmlWorkerClient'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import * as clipboard from '~/lib/clipboard'
import * as fileDownload from '~/lib/fileDownload'
import { _resetLocalMarkdownImageCacheForTest } from '~/lib/localMarkdownImages'
import * as systemInfo from '~/lib/systemInfo'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { fakeArtifactGroupWorker } from '~/test-support/artifactGroupTree'
import { deferred, settle } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { holdWorkerReplies, settleWorkerReplies } from '~/test-support/fakeWorker'
import { animatedPng, pngBytes } from '~/test-support/imageBytes'
import { createManualFrames } from '~/test-support/manualFrames'
import { flushAnimationFrame, installControllableResizeObserver } from '~/test-support/resizeObserverStub'
import { sideChatsFixture } from '~/test-support/sideChats'
import { clearArtifactBodyCache } from './artifactData'
import { invalidateArtifactHistory } from './artifactHistory'
import { parseArtifactLinkHash } from './artifactLinks'
import { artifactDocumentContent, artifactPanZoomTab } from './artifacts.css'
import { ArtifactTabView } from './ArtifactTabView'
import { artifactFamilyViewState, peekArtifactFamilyViewState } from './artifactViewState'

beforeAll(async () => {
  await loadChartRuntime()
})

function selectArtifactText(element: HTMLElement) {
  const textNode = element.firstChild!
  const range = document.createRange()
  range.setStart(textNode, 0)
  range.setEnd(textNode, textNode.textContent?.length ?? 0)
  range.getClientRects = () => [
    new DOMRect(20, 40, 120, 18),
  ] as unknown as DOMRectList
  range.getBoundingClientRect = () => new DOMRect(20, 40, 120, 18)
  vi.spyOn(window, 'getSelection').mockReturnValue({
    isCollapsed: false,
    rangeCount: 1,
    anchorNode: textNode,
    anchorOffset: 0,
    focusNode: textNode,
    focusOffset: textNode.textContent?.length ?? 0,
    toString: () => element.textContent ?? '',
    getRangeAt: () => range,
    removeAllRanges: vi.fn(),
  } as unknown as Selection)
  fireEvent(document, new Event('selectionchange'))
  fireEvent.mouseUp(element)
}

function manualAnimationFrames() {
  const frames = createManualFrames()
  vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
  vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
  return frames
}

function singleFramePng() {
  const pngBytes = new Uint8Array(45)
  pngBytes.set([
    0x89,
    0x50,
    0x4E,
    0x47,
    0x0D,
    0x0A,
    0x1A,
    0x0A,
  ], 0)
  const pngView = new DataView(pngBytes.buffer)
  pngView.setUint32(8, 13)
  pngBytes.set([0x49, 0x48, 0x44, 0x52], 12)
  pngView.setUint32(16, 100)
  pngView.setUint32(20, 80)
  // Minimal IDAT chunk at offset 33 (8 sig + 4 len + 4 tag + 13 data + 4 crc) so pngFrameCount sees a 1-frame static PNG.
  pngView.setUint32(33, 0)
  pngBytes.set([0x49, 0x44, 0x41, 0x54], 37)
  return pngBytes
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  clearArtifactBodyCache()
  vi.restoreAllMocks()
})

describe('ArtifactTabView', () => {
  it('opens Preview when a Markdown artifact has no Data view', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'notes', revisionId: 'one' },
      source: {
        reference: { case: 'tabId', value: 'notes-viewer' },
      },
    })
    const bytes = new TextEncoder().encode('# Queue notes\n\nThe queue is ready.\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Queue notes',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode="data"
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Queue notes' })
    expect(screen.queryByRole('radio', { name: 'Data' })).not.toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
  })

  it('opens structured delimited preview from Source view without showing a duplicate Data pill', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'workers-csv', revisionId: 'table' },
      source: {
        reference: { case: 'tabId', value: 'csv-viewer' },
      },
    })
    const source = 'Name\nRunner A\n'
    const sourceBytes = new TextEncoder().encode(source)
    const tableBytes = toBinary(ArtifactTableDataSchema, create(ArtifactTableDataSchema, {
      title: 'Workers',
      columns: ['Name'],
      rows: [
        {
          id: 'runner',
          cells: ['Runner A'],
        },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const isSource = req.representation === ArtifactRepresentation.SOURCE
      const bytes = isSource
        ? sourceBytes
        : tableBytes
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: address.ref,
            title: 'Worker queue',
            kind: ArtifactKind.CSV,
            mediaType: 'text/csv',
            ordinal: 2n,
            sourceSize: BigInt(sourceBytes.length),
          },
          source: address.source,
        },
        totalSize: BigInt(bytes.length),
        representation: isSource
          ? ArtifactRepresentation.SOURCE
          : ArtifactRepresentation.DELIMITED_TABLE,
        chunk: bytes,
      })
    })
    const [view, setView] = createSignal<'preview' | 'source' | 'data'>('source')
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode={view()}
        onViewModeChange={setView}
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    expect(await screen.findByText(/Runner A/)).toBeVisible()
    expect(screen.queryByRole('radio', { name: 'Data' })).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    expect(await screen.findByRole('table', { name: 'Workers' })).toBeVisible()
    expect(screen.getByRole('cell', { name: 'Runner A' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
  })

  it('copies a link to the connected Hub from a remote desktop', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'queue', revisionId: 'run-one' },
      source: {
        reference: { case: 'tabId', value: 'saved-viewer' },
      },
    })
    vi.spyOn(platformBridge, 'desktopHub').mockReturnValue({ kind: 'remote', url: 'https://hub.example.test/' })
    vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('Test Worker is unavailable'))
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Copy Version Link' }))
    expect(await screen.findByText('Version link copied.')).toBeVisible()
    expect(copy).toHaveBeenCalledOnce()
    const link = new URL(copy.mock.calls[0]![0])
    expect(link.origin).toBe('https://hub.example.test')
    expect(link.search).toBe('')
    expect(parseArtifactLinkHash(link.hash)).toEqual({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'queue',
      revisionId: 'run-one',
      sourceKind: 'tab',
      sourceId: 'saved-viewer',
    })
  })

  it('hides Copy Version Link in Desktop Solo when no TCP listener is active and restores it reactively', () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'queue', revisionId: 'run-one' },
      source: {
        reference: { case: 'tabId', value: 'saved-viewer' },
      },
    })
    const [origin, setOrigin] = createSignal<string | undefined>(undefined)
    vi.spyOn(platformBridge, 'desktopHub').mockReturnValue({ kind: 'solo' })
    // oxlint-disable-next-line solid/reactivity -- ArtifactTabView reads browserLinkOrigin inside its JSX
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockImplementation(() => origin())
    vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('Test Worker is unavailable'))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    expect(screen.queryByRole('button', { name: 'Copy Version Link' })).not.toBeInTheDocument()
    setOrigin('http://127.0.0.1:4327')
    expect(screen.getByRole('button', { name: 'Copy Version Link' })).toBeVisible()
    setOrigin(undefined)
    expect(screen.queryByRole('button', { name: 'Copy Version Link' })).not.toBeInTheDocument()
  })

  it('copies the local Hub HTTP link in Desktop Solo when TCP listening is active', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'queue', revisionId: 'run-one' },
      source: {
        reference: { case: 'tabId', value: 'saved-viewer' },
      },
    })
    vi.spyOn(platformBridge, 'desktopHub').mockReturnValue({ kind: 'solo' })
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('http://127.0.0.1:4327')
    vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('Test Worker is unavailable'))
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Copy Version Link' }))
    expect(await screen.findByText('Version link copied.')).toBeVisible()
    expect(copy).toHaveBeenCalledOnce()
    const link = new URL(copy.mock.calls[0]![0])
    expect(link.origin).toBe('http://127.0.0.1:4327')
    expect(parseArtifactLinkHash(link.hash)).toEqual({
      workspaceId: 'workspace',
      workerId: 'worker',
      artifactId: 'queue',
      revisionId: 'run-one',
      sourceKind: 'tab',
      sourceId: 'saved-viewer',
    })
  })

  it.each([
    {
      label: 'uses the surviving message',
      origin: { agentId: 'fork', messageId: 'copy', messageSeq: 3n },
    },
    { label: 'hides navigation when the last message disappears', origin: undefined },
  ])('$label after a pinned read finishes', async ({ origin }) => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'saved-tab' },
      },
    })
    const revision = {
      ref: address.ref,
      title: 'Build archive',
      kind: ArtifactKind.BINARY,
      ordinal: 1n,
      sourceSize: 2n,
    }
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: {
          revision,
          source: address.source,
          origin: { agentId: 'agent', messageId: 'original-message', messageSeq: 1n },
        },
        totalSize: 2n,
        representation: ArtifactRepresentation.SOURCE,
        chunk: Uint8Array.of(0),
      }))
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: { revision, source: address.source, origin },
        totalSize: 2n,
        representation: ArtifactRepresentation.SOURCE,
        chunk: Uint8Array.of(255),
      }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema))
    const backToMessage = vi.fn().mockResolvedValue(true)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={backToMessage}
      />
    ))

    expect(await screen.findByRole('heading', { name: 'Build archive' })).toBeVisible()
    if (origin) {
      fireEvent.click(screen.getByRole('button', { name: 'Back to Message' }))
      expect(backToMessage).toHaveBeenCalledExactlyOnceWith('worker', 'fork', 3n, 'copy', expect.any(AbortSignal))
    }
    else {
      expect(screen.queryByRole('button', { name: 'Back to Message' })).toBeNull()
      expect(backToMessage).not.toHaveBeenCalled()
    }
  })

  it('recovers from a refused read and keeps the exact saved revision across focus changes', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'saved-tab' },
      },
    })
    const bytes = Uint8Array.of(0, 0xFF)
    const revision = create(ArtifactRevisionSchema, {
      ref: address.ref,
      title: 'Build archive',
      kind: ArtifactKind.BINARY,
      mediaType: 'application/octet-stream',
      ordinal: 2n,
      sourceSize: BigInt(bytes.length),
    })
    const request = vi.spyOn(workerArtifact, 'getArtifact')
      .mockRejectedValueOnce(new Error('Access denied'))
      .mockResolvedValue(create(GetArtifactResponseSchema, {
        view: { revision, source: address.source },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision, source: address.source },
      ],
    }))
    const [visible, setVisible] = createSignal(false)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible={visible()}
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    expect(request).not.toHaveBeenCalled()
    setVisible(true)
    expect(await screen.findByText('The saved version is unavailable.')).toHaveAttribute('role', 'status')
    expect(screen.getByRole('button', { name: 'Download Original' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const reader = await screen.findByRole('region', { name: 'Build archive' })
    expect(reader).toHaveAttribute('data-artifact-revision', 'original')
    expect(reader).toHaveAttribute('data-artifact-ordinal', '2')
    expect(reader).toHaveTextContent('application/octet-stream · 2 B')
    expect(screen.getByRole('button', { name: 'Download Original' })).toBeEnabled()
    expect(screen.getByRole('button', { name: 'Save as Version…' })).toBeEnabled()
    expect(screen.queryByRole('radio', { name: 'Source' })).not.toBeInTheDocument()

    setVisible(false)
    expect(request).toHaveBeenCalledTimes(2)
    setVisible(true)
    expect(await screen.findByRole('heading', { name: 'Build archive' })).toBeVisible()
    // Switching back keeps the loaded revision mounted without re-fetching it.
    expect(request.mock.calls.map(([, input]) => input?.address)).toEqual([address, address])
  })

  it('disables Save as Version… in an archived workspace', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'archive-viewer' },
      },
    })
    const bytes = Uint8Array.of(0, 255)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Archived binary',
          kind: ArtifactKind.BINARY,
          mediaType: 'application/octet-stream',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))
    await screen.findByRole('heading', { name: 'Archived binary' })
    expect(screen.getByText('Unarchive this workspace to save versions.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Save as Version…' })).not.toBeInTheDocument()
  })

  it('restores a carousel slide after hiding and keeps each revision independent', async () => {
    const revisionAddress = (revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'deck', revisionId },
      source: {
        reference: { case: 'tabId', value: 'slide-viewer' },
      },
    })
    const [address, setAddress] = createSignal(revisionAddress('first'))
    const [visible, setVisible] = createSignal(true)
    const [focused, setFocused] = createSignal(true)
    const bytes = new TextEncoder().encode('Intro slide\n<!-- slide -->\nSecond slide')
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: request?.address?.ref,
          title: 'Build slides',
          kind: ArtifactKind.CAROUSEL,
          ordinal: request?.address?.ref?.revisionId === 'first'
            ? 1n
            : 2n,
          sourceSize: BigInt(bytes.length),
        },
        source: request?.address?.source,
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    render(() => (
      <ArtifactTabView
        workerId="slide-worker"
        workspaceId="workspace"
        address={address()}
        visible={visible()}
        focused={focused()}
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    const secondSlide = () => screen.getByRole('button', { name: 'Go to Slide 2' })
    const reopen = async () => {
      await screen.findByRole('heading', { name: 'Build slides' })
      await settleWorkerReplies()
      await screen.findByRole('region', { name: 'Slide carousel' })
    }

    await reopen()
    expect(secondSlide()).not.toHaveAttribute('aria-current')
    setFocused(false)
    fireEvent.keyDown(document.body, { key: ']' })
    expect(secondSlide()).not.toHaveAttribute('aria-current')
    setFocused(true)
    fireEvent.keyDown(document.body, { key: ']' })
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
    fireEvent.keyDown(document.body, { key: '[', ctrlKey: true })
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
    fireEvent.keyDown(document.body, { key: '[' })
    expect(secondSlide()).not.toHaveAttribute('aria-current')
    fireEvent.click(secondSlide())
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
    setVisible(false)
    fireEvent.keyDown(document.body, { key: '[' })
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
    expect(screen.getByRole('region', { name: 'Slide carousel' })).toBeInTheDocument()
    setVisible(true)
    await reopen()
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')

    setAddress(revisionAddress('second'))
    await reopen()
    expect(secondSlide()).not.toHaveAttribute('aria-current')
    setAddress(revisionAddress('first'))
    await reopen()
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
  })

  it('revalidates overwritten local images across carousel artifact revisions while preserving earlier cached snapshots', async () => {
    _resetLocalMarkdownImageCacheForTest()
    const bytesV1 = new Uint8Array(pngBytes(20, 10))
    const bytesV2 = new Uint8Array(pngBytes(60, 30))
    let current = {
      bytes: bytesV1,
      modTime: '2026-12-27T13:00:00.000000000Z',
    }
    let nextUrl = 0
    vi.spyOn(URL, 'createObjectURL').mockImplementation(() => `blob:artifact-carousel-${++nextUrl}`)
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const readFileSpy = vi.spyOn(workerFile, 'readFile').mockImplementation(async (_workerId, req) =>
      create(ReadFileResponseSchema, {
        path: req.path ?? '/repo/slide.png',
        content: current.bytes,
        totalSize: BigInt(current.bytes.length),
        modTime: current.modTime,
      }),
    )
    const statFileSpy = vi.spyOn(workerFile, 'statFile').mockImplementation(async (_workerId, req) =>
      create(StatFileResponseSchema, {
        info: create(FileInfoSchema, {
          name: 'slide.png',
          path: req.path ?? '/repo/slide.png',
          size: BigInt(current.bytes.length),
          modTime: current.modTime,
        }),
        canonicalPath: req.path ?? '/repo/slide.png',
      }),
    )

    const revisionAddress = (revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'img-deck', revisionId },
      source: {
        reference: { case: 'tabId', value: 'slide-viewer' },
      },
    })
    const [address, setAddress] = createSignal(revisionAddress('rev-1'))
    const carouselBytes = new TextEncoder().encode('![Diagram](./slide.png)\n<!-- slide -->\nSecond slide')
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: request?.address?.ref,
          title: 'Visual deck',
          kind: ArtifactKind.CAROUSEL,
          workingDir: '/repo',
          ordinal: request?.address?.ref?.revisionId === 'rev-1'
            ? 1n
            : 2n,
          sourceSize: BigInt(carouselBytes.length),
        },
        source: request?.address?.source,
      },
      chunk: carouselBytes,
      totalSize: BigInt(carouselBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const localLinks = createMarkdownLocalLinkContext({
      workerId: () => 'slide-worker',
      baseDir: () => '/repo',
      workingDir: () => '/repo',
      homeDir: () => '/home/alice',
      workerOs: () => 'linux',
      getOnActivate: () => vi.fn(),
    })

    try {
      const { container } = render(() => (
        <MarkdownLocalLinkProvider value={localLinks}>
          <ArtifactTabView
            workerId="slide-worker"
            workspaceId="workspace"
            address={address()}
            visible
            onRevision={vi.fn()}
            backToMessage={vi.fn()}
          />
        </MarkdownLocalLinkProvider>
      ))

      await screen.findByRole('heading', { name: 'Visual deck' })
      await settleWorkerReplies()
      await waitFor(() => {
        expect(container.querySelector('[data-carousel-slide="0"] img')?.getAttribute('src')).toBe('blob:artifact-carousel-1')
      })

      // Overwrite the image on disk and switch to revision 2: rev-2 revalidates and loads v2.
      current = {
        bytes: bytesV2,
        modTime: '2026-12-27T13:05:00.000000000Z',
      }
      setAddress(revisionAddress('rev-2'))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(container.querySelector('[data-carousel-slide="0"] img')?.getAttribute('src')).toBe('blob:artifact-carousel-2')
      })
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)

      // Switching back to rev-1 hits its cached v1 snapshot synchronously without extra RPCs.
      setAddress(revisionAddress('rev-1'))
      await settleWorkerReplies()
      await waitFor(() => {
        expect(container.querySelector('[data-carousel-slide="0"] img')?.getAttribute('src')).toBe('blob:artifact-carousel-1')
      })
      expect(statFileSpy).toHaveBeenCalledTimes(1)
      expect(readFileSpy).toHaveBeenCalledTimes(2)
    }
    finally {
      _resetLocalMarkdownImageCacheForTest()
    }
  })

  it('switches a saved coordinate chart to its structured data', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'plot', revisionId: 'points' },
      source: {
        reference: { case: 'tabId', value: 'plot-tab' },
      },
    })
    const bytes = new TextEncoder().encode(JSON.stringify({
      shape: 'ARTIFACT_CHART_SHAPE_BUBBLE',
      series: [
        {
          id: 'first',
          label: 'Runner',
          points: {
            points: [
              { x: 2, y: 4, radius: 0 },
            ],
          },
        },
        {
          id: 'second',
          label: 'Runner',
          points: {
            points: [
              { x: 3, y: 5 },
            ],
          },
        },
      ],
    }))
    const revision = create(ArtifactRevisionSchema, {
      ref: address.ref,
      kind: ArtifactKind.CHART,
      title: 'Bubble plot',
      mediaType: 'application/json',
      ordinal: 1n,
      sourceSize: BigInt(bytes.length),
    })
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision, source: address.source },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))
    await screen.findByRole('img', { name: 'Chart' })
    const frames = manualAnimationFrames()
    const content = screen.getByTestId('artifact-tab-content')
    content.scrollTop = 120
    content.scrollLeft = 31
    fireEvent.click(screen.getByRole('radio', { name: 'Data' }))
    frames.runFrames()
    expect(screen.queryByRole('img', { name: 'Chart' })).toBeNull()
    expect(screen.getByRole('table', { name: 'Chart points' })).toBeVisible()
    const series = screen.getAllByRole('rowheader', { name: 'Runner' })
    expect(series.map(element => element.getAttribute('data-artifact-element-id'))).toEqual(['first', 'second'])
    expect(screen.getByRole('cell', { name: '0' })).toBeVisible()
    expect(content.scrollTop).toBe(0)
    expect(content.scrollLeft).toBe(0)
    expect(peekArtifactFamilyViewState('worker', 'plot')?.scroll.preview?.outer).toEqual({ top: 120, left: 31 })
    content.scrollTop = 202
    content.scrollLeft = 43
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    content.scrollTop = 0
    content.scrollLeft = 0
    frames.runFrames()
    expect(content.scrollTop).toBe(120)
    expect(content.scrollLeft).toBe(31)
    fireEvent.click(screen.getByRole('radio', { name: 'Data' }))
    content.scrollTop = 0
    content.scrollLeft = 0
    frames.runFrames()
    expect(content.scrollTop).toBe(202)
    expect(content.scrollLeft).toBe(43)
    expect(request).toHaveBeenCalledOnce()
  })

  it('reports a refused retirement and retries the separate original viewer close', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'replacement-viewer' },
      },
    })
    const [canClose, setCanClose] = createSignal(true)
    const close = vi.fn()
      .mockRejectedValueOnce(new ConnectError('tab is pinned; unpin it before closing', Code.FailedPrecondition))
      .mockRejectedValueOnce(new Error('The Hub is unavailable'))
      .mockImplementationOnce(async () => {
        setCanClose(false)
        return true
      })
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
        closeOriginalViewer={canClose()
          ? close
          : undefined}
      />
    ))

    const closeButton = () => screen.getByRole('button', { name: 'Close Original Viewer' })
    fireEvent.click(closeButton())
    expect(await screen.findByText('Unpin the original viewer before closing it.')).toHaveAttribute('role', 'status')
    fireEvent.click(closeButton())
    expect(await screen.findByText('The original viewer could not be closed. Try again.')).toHaveAttribute('role', 'status')
    fireEvent.click(closeButton())
    expect(await screen.findByText('Original viewer closed.')).toHaveAttribute('role', 'status')
    expect(screen.queryByRole('button', { name: 'Close Original Viewer' })).toBeNull()
    expect(screen.getByRole('region', { name: 'Artifact' })).toHaveAttribute('data-artifact-revision', 'original')
    expect(close).toHaveBeenCalledTimes(3)
  })

  it('gives the remedy that works when an archived workspace refuses the close of the original viewer', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'archive', revisionId: 'original' },
      source: {
        reference: { case: 'tabId', value: 'replacement-viewer' },
      },
    })
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
        closeOriginalViewer={vi.fn().mockRejectedValue(new ConnectError('workspace is archived; unarchive it first', Code.FailedPrecondition))}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Close Original Viewer' }))
    expect(await screen.findByText('Unarchive this workspace to close the original viewer.')).toHaveAttribute('role', 'status')
  })

  it('keeps top controls in the pinned header separate from the scrollable content pane', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'notes', revisionId: 'scrollable' },
      source: {
        reference: { case: 'tabId', value: 'notes-viewer' },
      },
    })
    const bytes = new TextEncoder().encode('# Section one\n\nScrollable body text.\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Long notes',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 2n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
        origin: { agentId: 'agent-1', messageSeq: 4n, messageId: 'msg-4' },
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    const heading = await screen.findByRole('heading', { name: 'Long notes' })
    const header = screen.getByTestId('artifact-tab-header')
    const content = screen.getByTestId('artifact-tab-content')
    const section = screen.getByRole('region', { name: 'Long notes' })
    await settleWorkerReplies()
    const bodyText = await screen.findByText('Scrollable body text.')

    expect(section).toContainElement(header)
    expect(section).toContainElement(content)
    expect(header).toContainElement(heading)
    expect(header).toContainElement(screen.getByRole('button', { name: 'Back to Message' }))
    expect(header).toContainElement(screen.getByRole('radio', { name: 'Preview' }))
    expect(header).not.toContainElement(bodyText)
    expect(content).toContainElement(bodyText)

    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(header).toContainElement(await screen.findByRole('button', { name: 'Copy Source' }))
    expect(content).toContainElement(screen.getByText(/# Section one/))
  })

  it.each([
    { source: 'graph LR\n  Build --> Deploy', valid: true },
    { source: 'flowchart\n  -->', valid: false },
  ])('keeps the actions for a standalone Mermaid diagram in the header (valid=$valid)', async ({ source, valid }) => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'diagram', revisionId: 'flow' },
      source: { reference: { case: 'tabId', value: 'diagram-viewer' } },
    })
    const bytes = new TextEncoder().encode(source)
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Build flow',
          kind: ArtifactKind.MERMAID,
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: request.representation ?? ArtifactRepresentation.PREVIEW,
      chunk: bytes,
    }))
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={address} visible onRevision={vi.fn()} />)
    await screen.findByRole('heading', { name: 'Build flow' })
    const header = screen.getByTestId('artifact-tab-header')
    const content = screen.getByTestId('artifact-tab-content')
    await settleWorkerReplies()
    expect(content.querySelector('[data-mermaid-card]')).toBeNull()
    expect(header).toContainElement(screen.getByRole('button', { name: 'Copy Source' }))
    if (valid) {
      expect(content.querySelector('[data-panzoom-surface] svg')).toHaveTextContent('Deploy')
      expect(content).toContainElement(screen.getByRole('button', { name: 'Zoom In' }))
      for (const name of ['Download SVG', 'Expand Diagram'])
        expect(header).toContainElement(screen.getByRole('button', { name }))
    }
    else {
      expect(screen.getByRole('alert')).toHaveTextContent('Mermaid diagram failed to render')
      expect(content.querySelector('pre')).toHaveTextContent('flowchart')
      expect(screen.queryByRole('button', { name: 'Download SVG' })).toBeNull()
      expect(screen.queryByRole('button', { name: 'Expand Diagram' })).toBeNull()
    }
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    await waitFor(() => expect(content.querySelector('pre')?.textContent).toBe(source))
    expect(screen.queryByRole('button', { name: 'Zoom In' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Download SVG' })).toBeNull()
    expect(header).toContainElement(screen.getByRole('button', { name: 'Copy Source' }))
  })

  it('renders a markdown document artifact in Preview and raw markdown in Source', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'plans', revisionId: 'plan-v1' },
      source: {
        reference: { case: 'tabId', value: 'plan-viewer' },
      },
    })
    const markdown = '# Rollout Plan\n\n- Step 1: **Verify** schema\n- Step 2: Deploy\n'
    const bytes = new TextEncoder().encode(markdown)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Rollout Plan',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          fileName: 'plan.md',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    expect(await screen.findByRole('heading', { name: 'Rollout Plan', level: 2 })).toBeVisible()
    await settleWorkerReplies()
    expect(await screen.findByRole('heading', { name: 'Rollout Plan', level: 1 })).toBeVisible()
    expect(screen.getByText('Verify')).toBeVisible()
    expect(screen.queryByRole('radio', { name: 'Data' })).not.toBeInTheDocument()

    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    expect(await screen.findByText(/# Rollout Plan/)).toBeVisible()
    expect(screen.getByRole('button', { name: 'Copy Source' })).toBeVisible()
  })

  it('reports the loaded revision metadata to onRevisionMeta', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'report', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'viewer-origin' },
      },
    })
    const bytes = new TextEncoder().encode('<p>Hello</p>')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Report',
          kind: ArtifactKind.HTML,
          mediaType: 'text/html',
          fileName: 'report.html',
          ordinal: 1n,
          workingDir: '/repo',
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
        origin: {
          agentId: 'agent-origin-7',
          messageId: 'msg-1',
          messageSeq: 1n,
        },
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    const onRevisionMeta = vi.fn()
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
        onRevisionMeta={onRevisionMeta}
        backToMessage={vi.fn()}
      />
    ))

    await waitFor(() => expect(onRevisionMeta).toHaveBeenCalledWith({
      title: 'Report',
      originAgentId: 'agent-origin-7',
      ordinal: 1n,
      workingDir: '/repo',
    }))
  })

  it.each([
    ['Markdown', ArtifactKind.MARKDOWN, 'See [the source](src/app.ts).'],
    ['HTML', ArtifactKind.HTML, '<p>See <a href="src/app.ts">the source</a>.</p>'],
  ])('resolves the relative links of a %s version against the directory of that version', async (_, kind, text) => {
    const directories: Record<string, string> = { v1: '/repo', v2: '/repo-wt', v3: '' }
    const addressOf = (revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: `links-${kind}`, revisionId },
      source: { reference: { case: 'library', value: true } },
    })
    const bytes = new TextEncoder().encode(text)
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation((_worker, request) => {
      const { ref, source } = request.address!
      return Promise.resolve(create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: ref!,
            title: 'Notes',
            kind,
            mediaType: kind === ArtifactKind.HTML
              ? 'text/html'
              : 'text/markdown',
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
            workingDir: directories[ref!.revisionId!]!,
          },
          source: source!,
        },
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
        chunk: bytes,
      }))
    })
    vi.spyOn(artifactHtmlWorker, 'createArtifactHtmlWorkerClient').mockImplementation((_, _generation, markup, _reducedMotion, callbacks) => {
      queueMicrotask(() => {
        callbacks.onTree(toPreviewTreePayload(parseArtifactHtml(markup)))
        callbacks.onReady()
      })
      return { start: vi.fn(), input: vi.fn(), motion: vi.fn(), dispose: vi.fn() }
    })
    const onActivate = vi.fn()
    const links = createRoot(dispose => ({
      dispose,
      value: createMarkdownLocalLinkContext({
        workerId: () => 'worker',
        baseDir: () => '/fallback',
        workingDir: () => '/fallback',
        homeDir: () => '/home/alice',
        workerOs: () => 'linux',
        getOnActivate: () => onActivate,
      }),
    }))
    const [address, setAddress] = createSignal(addressOf('v1'))
    render(() => (
      <MarkdownLocalLinkProvider value={links.value}>
        <ArtifactTabView workerId="worker" workspaceId="workspace" address={address()} visible onRevision={vi.fn()} />
      </MarkdownLocalLinkProvider>
    ))
    try {
      for (const [revisionId, workingDir] of [['v1', '/repo'], ['v2', '/repo-wt'], ['v3', '/fallback']] as const) {
        setAddress(addressOf(revisionId))
        await waitFor(() => {
          onActivate.mockClear()
          fireEvent.click(kind === ArtifactKind.HTML
            ? screen.getByRole('region', { name: 'HTML preview' }).shadowRoot!.querySelector('a')!
            : screen.getByText('the source'))
          expect(onActivate).toHaveBeenCalledWith('src/app.ts', expect.objectContaining({ workingDir, baseDir: workingDir }))
        })
      }
    }
    finally {
      links.dispose()
    }
  })

  describe('inside a group tab', () => {
    function renderEmbedded(compact: boolean) {
      vi.spyOn(mobileLayout, 'useIsMobileLayout').mockReturnValue(() => compact)
      fakeArtifactGroupWorker({ files: { 'notes.md': { kind: ArtifactKind.MARKDOWN, title: 'Notes', ordinal: 2 } } })
      const address = create(ArtifactAddressSchema, {
        ref: { artifactId: 'notes-md', revisionId: 'notes-md-v2' },
        source: { reference: { case: 'groupTabId', value: 'group-tab' } },
      })
      const stepping = { index: 1, total: 3, hasPrev: true, hasNext: false, onSelect: vi.fn() }
      const onOpenStandaloneTab = vi.fn()
      render(() => (
        <ArtifactTabView
          workerId="worker"
          workspaceId="workspace"
          address={address}
          visible
          onRevision={vi.fn()}
          embeddedBreadcrumb={() => <nav aria-label="Path">Gallery › notes.md</nav>}
          embeddedStepping={stepping}
          onOpenStandaloneTab={onOpenStandaloneTab}
        />
      ))
      return { address, stepping, onOpenStandaloneTab }
    }

    it('shares one header with the group, and keeps two actions beside the menu', async () => {
      const { address, stepping, onOpenStandaloneTab } = renderEmbedded(false)
      expect(await screen.findByTestId('artifact-version-trigger')).toBeInTheDocument()
      const header = screen.getByTestId('artifact-tab-header')
      expect(header.querySelector('h2')).toBeNull()
      expect(screen.getByRole('navigation', { name: 'Path' })).toBeInTheDocument()
      expect(header).toHaveTextContent('2 / 3')
      expect(screen.getByRole('button', { name: 'Next Item' })).toBeDisabled()
      fireEvent.click(screen.getByRole('button', { name: 'Previous Item' }))
      expect(stepping.onSelect).toHaveBeenCalledExactlyOnceWith(0)

      fireEvent.click(screen.getByRole('button', { name: 'Open in Tab' }))
      expect(onOpenStandaloneTab).toHaveBeenCalledWith(address, 'Notes')
      expect(screen.getByRole('button', { name: 'Download Original' })).toBeInTheDocument()
      const menu = screen.getAllByRole('menuitem', { hidden: true }).map(item => item.textContent)
      expect(menu).toContain('Save as Version…')
      expect(menu).not.toContain('Open in Tab')
      expect(screen.queryByRole('button', { name: 'Save as Version…' })).not.toBeInTheDocument()
    })

    it('compacts a group inside a desktop tile and keeps the layout while hidden', async () => {
      const original = globalThis.ResizeObserver
      installControllableResizeObserver()
      try {
        renderEmbedded(false)
        const version = await screen.findByTestId('artifact-version-trigger')
        const pane = version.closest('section')!
        const preview = screen.getByRole('radio', { name: 'Preview' })
        for (const width of [767, 0]) {
          await stubElementBoxAndResize(pane, { width })
          expect(version).toHaveTextContent('v2')
          expect(preview).toHaveTextContent('')
          expect(preview.querySelector('svg')).toBeInTheDocument()
          expect(screen.getByRole('navigation', { name: 'Path' })).toBeInTheDocument()
          expect(screen.getByRole('button', { name: 'Previous Item' })).toBeEnabled()
          expect(screen.queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
        }
        await stubElementBoxAndResize(pane, { width: 768 })
        expect(version).toHaveTextContent('Version 2')
        expect(preview).toHaveTextContent('Preview')
        expect(screen.getByRole('button', { name: 'Open in Tab' })).toBeEnabled()
      }
      finally {
        globalThis.ResizeObserver = original
      }
    })

    it('leaves the path and the steps to the group on a narrow screen', async () => {
      renderEmbedded(true)
      expect(await screen.findByTestId('artifact-version-trigger')).toBeInTheDocument()
      expect(screen.queryByRole('navigation', { name: 'Path' })).not.toBeInTheDocument()
      expect(screen.queryByRole('button', { name: 'Next Item' })).not.toBeInTheDocument()
      expect(screen.getAllByRole('menuitem', { hidden: true }).map(item => item.textContent)).toContain('Open in Tab')
    })
  })

  it.each([
    ['groupTabId', 'groupTab', 'tab-1'],
    ['groupMessageId', 'groupMessage', 'agent:7'],
  ] as const)('copies a link for an artifact that opened through %s', async (sourceCase, sourceKind, sourceId) => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'grouped', revisionId: 'rev-1' },
      source: { reference: { case: sourceCase, value: sourceId } },
    })
    const bytes = new TextEncoder().encode('# Grouped')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: { ref: address.ref!, title: 'Grouped', kind: ArtifactKind.MARKDOWN, mediaType: 'text/markdown', ordinal: 1n, sourceSize: BigInt(bytes.length) },
        source: address.source!,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
    vi.spyOn(systemInfo, 'browserLinkOrigin').mockReturnValue('https://hub.example')
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={address} visible onRevision={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Copy Version Link' }))
    await waitFor(() => expect(copy).toHaveBeenCalledOnce())
    expect(parseArtifactLinkHash(new URL(copy.mock.calls[0]![0]).hash)).toMatchObject({ artifactId: 'grouped', sourceKind, sourceId })
  })

  it('keeps the pinned revision mounted and downloadable when history changes and the Worker becomes ready', async () => {
    const address = (n: number) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'pinned-notes', revisionId: `v${n}` },
      source: {
        reference: { case: 'tabId', value: 'pinned-viewer' },
      },
    })
    const revision = (n: number) => create(ArtifactRevisionSchema, {
      ref: address(n).ref,
      title: 'Pinned notes',
      fileName: 'notes.md',
      kind: ArtifactKind.MARKDOWN,
      mediaType: 'text/markdown',
      ordinal: BigInt(n),
    })
    const get = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => {
      const n = request.address?.ref?.revisionId === 'v2'
        ? 2
        : 3
      const chunk = new TextEncoder().encode(`Body of revision ${n}`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ...revision(n),
            sourceSize: BigInt(chunk.length),
          },
          source: address(n).source,
        },
        chunk,
        totalSize: BigInt(chunk.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })
    let versions = [2, 1]
    const list = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockImplementation(async () => create(ListArtifactRevisionsResponseSchema, {
      revisions: versions.map(n => ({
        revision: revision(n),
        source: address(n).source,
      })),
    }))
    vi.spyOn(platformBridge, 'desktopHub').mockReturnValue({ kind: 'remote', url: 'https://hub.example.test/' })
    const copy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)
    const [selected, setSelected] = createSignal(address(2))
    const onRevision = vi.fn((next: ArtifactAddress) => setSelected(next))
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={selected()} visible onRevision={onRevision} />)
    const body = await screen.findByText('Body of revision 2')
    await flushAnimationFrame()
    const content = screen.getByTestId('artifact-tab-content')
    content.scrollTop = 242
    content.scrollLeft = 37
    fireEvent.scroll(content)
    expect(list).toHaveBeenCalledOnce()
    expect(screen.queryByRole('button', { name: 'View Version 3' })).toBeNull()

    versions = [3, 2, 1]
    invalidateArtifactHistory('worker', 'pinned-notes')
    await screen.findByRole('button', { name: 'View Version 3' })
    expect(screen.getByRole('button', { name: 'Version 2' })).toBeVisible()
    expect(screen.getByText('Body of revision 2')).toBe(body)

    // The private-event stream dispatches a Worker-wide invalidation when it becomes ready.
    invalidateArtifactHistory('worker')
    await settle()
    await flushAnimationFrame()
    expect(list).toHaveBeenCalledTimes(3)
    expect(screen.getByRole('button', { name: 'View Version 3' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Version 2' })).toBeVisible()
    expect(screen.getByText('Body of revision 2')).toBe(body)
    expect(content.scrollTop).toBe(242)
    expect(content.scrollLeft).toBe(37)
    expect(get.mock.calls.map(([, request]) => request.address?.ref?.revisionId)).toEqual(['v2'])
    expect(onRevision).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Copy Version Link' }))
    await waitFor(() => expect(copy).toHaveBeenCalledOnce())
    expect(parseArtifactLinkHash(new URL(copy.mock.calls[0]![0]).hash)?.revisionId).toBe('v2')
    fireEvent.click(screen.getByRole('button', { name: 'Download Original' }))
    await waitFor(() => expect(save).toHaveBeenCalledOnce())
    expect(save.mock.calls[0]![1]).toBe('notes-v2.md')
    expect(new TextDecoder().decode(save.mock.calls[0]![0])).toBe('Body of revision 2')

    fireEvent.click(screen.getByRole('button', { name: 'View Version 3' }))
    expect(onRevision).toHaveBeenCalledExactlyOnceWith(address(3))
    expect(await screen.findByText('Body of revision 3')).not.toBe(body)
    expect(screen.getByRole('button', { name: 'Version 3' })).toBeVisible()
  })

  it('keeps a removed CSV revision for export while offering accessible history', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'reports', revisionId: 'v3' },
      source: {
        reference: { case: 'tabId', value: 'reader' },
      },
    })
    const revision = (n: number) => create(ArtifactRevisionSchema, {
      ref: { artifactId: 'reports', revisionId: `v${n}` },
      title: 'Report',
      kind: ArtifactKind.CSV,
      ordinal: BigInt(n),
      mediaType: 'text/csv',
      sourceSize: 10n,
    })
    const table = (name: string) => toBinary(ArtifactTableDataSchema, create(ArtifactTableDataSchema, {
      title: 'Report',
      columns: ['Name'],
      rows: [
        {
          id: 'row',
          cells: [name],
        },
      ],
    }))
    const missing = new ChannelError('rpc', 'missing', { code: Code.NotFound })
    const reply = (n: number, bytes: Uint8Array) => create(GetArtifactResponseSchema, {
      view: {
        revision: revision(n),
        source: address.source,
      },
      representation: ArtifactRepresentation.DELIMITED_TABLE,
      chunk: bytes,
      totalSize: BigInt(bytes.length),
    })
    const second = deferred<GetArtifactResponse>()
    const get = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(reply(3, table('Build')))
      .mockRejectedValueOnce(missing)
      .mockReturnValueOnce(second.promise)
    let removed = false
    const list = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockImplementation(async (_, request) => {
      if (removed && request.address?.ref?.revisionId)
        throw missing
      return create(ListArtifactRevisionsResponseSchema, {
        revisions: (removed
          ? [2, 1]
          : [3, 2, 1]).map(n => ({
          revision: revision(n),
          source: address.source,
        })),
      })
    })
    const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)
    const [selected, setSelected] = createSignal(address)
    const onRevision = vi.fn((next: ArtifactAddress) => setSelected(next))
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={selected()} visible onRevision={onRevision} />)
    const cell = await screen.findByRole('cell', { name: 'Build' })
    const content = screen.getByTestId('artifact-tab-content')
    const tablePane = cell.closest('table')!.parentElement!
    await flushAnimationFrame()
    content.scrollTop = 215
    content.scrollLeft = 34
    tablePane.scrollTop = 88
    tablePane.scrollLeft = 56
    await waitFor(() => expect(list).toHaveBeenCalledOnce())
    removed = true
    invalidateArtifactHistory('worker', 'reports')
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2))
    fireEvent.click(screen.getByRole('button', { name: 'Export as HTML' }))
    await waitFor(() => expect(save).toHaveBeenCalledOnce())
    expect(save.mock.calls[0]![1]).toBe('Report-v3.html')
    expect(new TextDecoder().decode(save.mock.calls[0]![0])).toContain('<td>Build</td>')
    fireEvent.click(screen.getByRole('button', { name: 'Download Original' }))
    await screen.findByText('The artifact download failed. Try again.')
    expect(get.mock.calls.at(-1)?.[1].address?.ref?.revisionId).toBe('v3')
    expect(save).toHaveBeenCalledOnce()
    expect(cell.isConnected).toBe(true)
    expect(content.scrollTop).toBe(215)
    expect(content.scrollLeft).toBe(34)
    expect(tablePane.scrollTop).toBe(88)
    expect(tablePane.scrollLeft).toBe(56)
    expect(onRevision).not.toHaveBeenCalled()
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: /^Version 2/ }))
    expect(onRevision.mock.calls[0]?.[0].ref?.revisionId).toBe('v2')
    expect(cell.isConnected).toBe(true)
    tablePane.scrollTop = 107
    tablePane.scrollLeft = 64
    const frames = manualAnimationFrames()
    second.resolve(reply(2, table('Review')))
    const nextTablePane = (await screen.findByRole('cell', { name: 'Review' })).closest('table')!.parentElement!
    content.scrollTop = 0
    content.scrollLeft = 0
    nextTablePane.scrollTop = 0
    nextTablePane.scrollLeft = 0
    frames.runFrames()
    expect(content.scrollTop).toBe(215)
    expect(content.scrollLeft).toBe(34)
    expect(nextTablePane.scrollTop).toBe(107)
    expect(nextTablePane.scrollLeft).toBe(64)
  })

  it('exports portable HTML from Source and Preview views and shows a warning toast on failure', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'queue-csv', revisionId: 'export-rev' },
      source: {
        reference: { case: 'tabId', value: 'export-viewer' },
      },
    })
    const sourceBytes = new TextEncoder().encode('Name\nBuild\n')
    const tableBytes = toBinary(ArtifactTableDataSchema, create(ArtifactTableDataSchema, {
      title: 'Jobs',
      columns: ['Name'],
      rows: [
        {
          id: 'r1',
          cells: ['Build'],
        },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const isSource = req.representation === ArtifactRepresentation.SOURCE
      const bytes = isSource
        ? sourceBytes
        : tableBytes
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: address.ref,
            title: 'Exported Queue',
            kind: ArtifactKind.CSV,
            mediaType: 'text/csv',
            ordinal: 2n,
            sourceSize: BigInt(sourceBytes.length),
          },
          source: address.source,
        },
        totalSize: BigInt(bytes.length),
        representation: isSource
          ? ArtifactRepresentation.SOURCE
          : ArtifactRepresentation.DELIMITED_TABLE,
        chunk: bytes,
      })
    })
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)
    const warnSpy = vi.spyOn(toast, 'showWarnToast').mockReturnValue(() => {})

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode="source"
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Exported Queue' })
    const exportBtn = screen.getByRole('button', { name: 'Export as HTML' })
    fireEvent.click(exportBtn)
    await waitFor(() => expect(saveSpy).toHaveBeenCalledOnce())
    const [savedBytes, savedName, savedMime] = saveSpy.mock.calls[0]!
    expect(savedName).toBe('Exported Queue-v2.html')
    expect(savedMime).toBe('text/html;charset=utf-8')
    const decoded = new TextDecoder().decode(savedBytes)
    expect(decoded).toContain('script-src \'none\'')
    expect(decoded).toContain('<td>Build</td>')

    // Also works when invoked from the Preview tab.
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    fireEvent.click(screen.getByRole('button', { name: 'Export as HTML' }))
    await waitFor(() => expect(saveSpy).toHaveBeenCalledTimes(2))

    // Failure surfaces both status notice and warning toast.
    saveSpy.mockRejectedValueOnce(new Error('disk full'))
    fireEvent.click(screen.getByRole('button', { name: 'Export as HTML' }))
    await waitFor(() => expect(warnSpy).toHaveBeenCalledWith('The HTML export failed. Try again.'))
    expect(screen.getByText('The HTML export failed. Try again.')).toBeVisible()
  })

  it('fetches PREVIEW instead of reusing raw SOURCE when exporting MERMAID from Source mode', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'flow', revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const rawSource = new TextEncoder().encode('raw-source-wrapper')
    const normalizedPreview = new TextEncoder().encode('graph LR\n  A --> B\n')
    const getSpy = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const rep = req.representation ?? ArtifactRepresentation.PREVIEW
      const bytes = rep === ArtifactRepresentation.PREVIEW
        ? normalizedPreview
        : rawSource
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: address.ref,
            title: 'Flow',
            kind: ArtifactKind.MERMAID,
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: address.source,
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: rep,
      })
    })
    const saveSpy = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(null)

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode="source"
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Flow' })
    fireEvent.click(screen.getByRole('button', { name: 'Export as HTML' }))
    // The export renders the diagram first, which can exceed the default limit of one second on a busy machine.
    await waitFor(() => expect(saveSpy).toHaveBeenCalledOnce(), { timeout: 5000 })
    expect(getSpy.mock.calls.some(([, req]) => req.representation === ArtifactRepresentation.PREVIEW)).toBe(true)
  })

  it('clears stale revision metadata when address switches to a revision that fails to load', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'spec', revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const rev2 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'spec', revisionId: 'rev-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const bytes = new TextEncoder().encode('# Rev 1')
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: rev1.ref,
            title: 'Spec v1',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: rev1.source,
          origin: { agentId: 'ag-1', messageId: 'm-1', messageSeq: 1n },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
      .mockRejectedValueOnce(new Error('not found'))

    const [addr, setAddr] = createSignal(rev1)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={addr()}
        visible
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Spec v1' })
    expect(screen.getByRole('button', { name: 'Back to Message' })).toBeVisible()

    setAddr(rev2)
    await screen.findByText('The saved version is unavailable.')
    expect(screen.queryByRole('heading', { name: 'Spec v1' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Back to Message' })).not.toBeInTheDocument()
  })

  it('resolves selectionDestination for non-chat artifacts without an origin agent unless archived', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'browser-notes', revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const bytes = new TextEncoder().encode('# Notes from browser')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Browser Notes',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const insert = vi.fn(() => true)
    const selectionDestination = vi.fn(() => ({
      title: 'Agent 1',
      formatSourcePath: (path: string) => path,
      insert,
    }))
    const [archived, setArchived] = createSignal(false)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived={archived()}
        address={address}
        visible
        onRevision={vi.fn()}
        selectionDestination={selectionDestination as (agentId?: string) => ReturnType<typeof selectionDestination>}
      />
    ))

    await screen.findByRole('heading', { name: 'Browser Notes' })
    const contentHeading = await screen.findByText('Notes from browser')
    selectArtifactText(contentHeading)

    const quoteBtn = await screen.findByRole('button', { name: /Quote/i })
    expect(selectionDestination).toHaveBeenCalledWith(undefined)
    fireEvent.click(quoteBtn)
    expect(insert).toHaveBeenCalledOnce()

    selectionDestination.mockClear()
    setArchived(true)
    fireEvent(document, new Event('selectionchange'))
    fireEvent.mouseUp(contentHeading)
    await waitFor(() => expect(screen.getByRole('button', { name: /Quote/i })).toBeDisabled())
    expect(selectionDestination).not.toHaveBeenCalled()
  })

  it.each([
    ['its agent and its folder', '/repo', { workerId: 'worker', agentId: 'producer', workingDir: '/repo' }],
    ['its agent alone without a folder', '', { workerId: 'worker', agentId: 'producer' }],
  ])('chooses the agent of a side chat about an artifact by %s', async (_name, workingDir, source) => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: `side-chat${workingDir}`, revisionId: 'rev-1' },
      source: { reference: { case: 'library', value: true } },
    })
    const bytes = new TextEncoder().encode('# Retry design')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: { ref: address.ref, title: 'Design', kind: ArtifactKind.MARKDOWN, ordinal: 1n, workingDir, sourceSize: BigInt(bytes.length) },
        source: address.source,
        origin: { agentId: 'producer', messageId: 'm-1', messageSeq: 1n },
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const f = sideChatsFixture()
    onTestFinished(f.dispose)
    onTestFinished(cleanup)
    render(() => (
      <SideChatsContext.Provider value={f.store}>
        <ArtifactTabView workerId="worker" workspaceId="workspace" address={address} visible onRevision={vi.fn()} />
      </SideChatsContext.Provider>
    ))
    selectArtifactText(await screen.findByText('Retry design'))
    fireEvent.click(await screen.findByTestId('side-chat-selection-button'))
    expect(f.store.get(f.store.floating()[0]!.id)?.origin).toEqual(source)
    expect(f.resolve).toHaveBeenLastCalledWith(expect.objectContaining({ source }))
  })

  it('stamps browser provenance attributes and exposes Browser back-link unless archived', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'browser-shot', revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const bytes = new TextEncoder().encode('# Captured page')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Settings Page',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
          provenance: {
            source: {
              case: 'browser',
              value: {
                tabId: 'b-tab-1',
                pageId: 'p1',
                sanitizedUrl: 'http://localhost:5173/settings',
                pageTitle: 'Settings',
              },
            },
          },
        },
        source: address.source,
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const onOpenProvenanceInBrowser = vi.fn()
    const [archived, setArchived] = createSignal(false)
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived={archived()}
        address={address}
        visible
        onRevision={vi.fn()}
        onOpenProvenanceInBrowser={onOpenProvenanceInBrowser}
      />
    ))

    await screen.findByRole('heading', { name: 'Settings Page' })
    const section = screen.getByRole('region', { name: 'Settings Page' })
    expect(section).toHaveAttribute('data-artifact-origin-kind', 'browser')
    expect(section).toHaveAttribute('data-artifact-origin-url', 'http://localhost:5173/settings')

    const btn = screen.getByTestId('artifact-open-provenance-browser')
    fireEvent.click(btn)
    expect(onOpenProvenanceInBrowser).toHaveBeenCalledWith(expect.objectContaining({
      tabId: 'b-tab-1',
      sanitizedUrl: 'http://localhost:5173/settings',
    }))

    setArchived(true)
    expect(screen.queryByTestId('artifact-open-provenance-browser')).toBeNull()
  })

  it('keeps the selected comparison base across Preview and restores menu focus on publication', async () => {
    const bytes = singleFramePng()
    const address = (id: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'compare-family', revisionId: id },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const version = (id: string) => ({
      revision: create(ArtifactRevisionSchema, {
        ref: address(id).ref,
        title: 'Image',
        kind: ArtifactKind.IMAGE,
        mediaType: 'image/png',
        ordinal: BigInt(id),
        sourceSize: BigInt(bytes.length),
      }),
      source: address(id).source,
    })
    let ids = ['3', '2', '1']
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockImplementation(async () =>
      create(ListArtifactRevisionsResponseSchema, {
        revisions: ids.map(version),
      }))
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, request) => create(GetArtifactResponseSchema, {
      view: version(request.address!.ref!.revisionId!),
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const [current, open] = createSignal(address('3'))
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={current()} visible onRevision={open} />)
    fireEvent.click(await screen.findByRole('radio', { name: 'Compare' }))
    fireEvent.click(await screen.findByTestId('artifact-compare-base-select'))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'v1 · Image' }))
    await screen.findByRole('img', { name: 'v1 Image' })
    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    const previous = await screen.findByRole('menuitemradio', { name: /Version 2/u })
    previous.focus()
    expect(previous).toHaveFocus()
    ids = ['4', ...ids]
    invalidateArtifactHistory('worker', 'compare-family')
    const next = await screen.findByRole('menuitemradio', { name: /Version 4/u })
    expect.soft(previous).toHaveFocus()
    fireEvent.click(next)
    await screen.findByRole('button', { name: 'Version 4' })
    await settle()
    fireEvent.click(screen.getByRole('radio', { name: 'Compare' }))
    expect(screen.getByTestId('artifact-compare-base-select')).toHaveTextContent('v1 · Image')
    expect(await screen.findByRole('img', { name: 'v4 Image' })).toBeVisible()
    expect(screen.getByRole('img', { name: 'v1 Image' })).toBeVisible()
  })

  it('shows Preview and Compare for multi-revision IMAGE, preserves Source for SVG, and falls back to Preview on 1-revision', async () => {
    const pngBytes = singleFramePng()
    const rev2Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'img-1', revisionId: 'rev-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const rev1 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'img-1', revisionId: 'rev-1' },
      title: 'Login',
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      ordinal: 1n,
      sourceSize: BigInt(pngBytes.length),
    })
    const rev2 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'img-1', revisionId: 'rev-2' },
      title: 'Login',
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      ordinal: 2n,
      sourceSize: BigInt(pngBytes.length),
    })

    vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:img-compare')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: rev2, source: rev2Addr.source },
        { revision: rev1, source: rev2Addr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_w, req) => create(GetArtifactResponseSchema, {
      view: {
        revision: req.address?.ref?.revisionId === 'rev-1'
          ? rev1
          : rev2,
        source: rev2Addr.source,
      },
      chunk: pngBytes,
      totalSize: BigInt(pngBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const [visible, setVisible] = createSignal(true)
    const { unmount } = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={rev2Addr}
        visible={visible()}
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('radio', { name: 'Compare' })
    expect(screen.queryByRole('radio', { name: 'Source' })).toBeNull()
    fireEvent.click(screen.getByRole('radio', { name: 'Compare' }))
    expect(await screen.findByTestId('artifact-raster-compare')).toBeVisible()
    // Switching tabs (visible false -> true) must preserve Compare mode.
    setVisible(false)
    expect(screen.getByRole('radio', { name: 'Compare' })).toHaveAttribute('aria-checked', 'true')
    setVisible(true)
    expect(await screen.findByTestId('artifact-raster-compare')).toBeVisible()
    unmount()

    // SVG with 2 revisions shows Preview, Compare, and Source.
    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"></svg>')
    const svgAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'svg-1', revisionId: 's-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const svgRev1 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'svg-1', revisionId: 's-1' },
      title: 'Diagram',
      kind: ArtifactKind.SVG,
      mediaType: 'image/svg+xml',
      ordinal: 1n,
      sourceSize: BigInt(svgBytes.length),
    })
    const svgRev2 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'svg-1', revisionId: 's-2' },
      title: 'Diagram',
      kind: ArtifactKind.SVG,
      mediaType: 'image/svg+xml',
      ordinal: 2n,
      sourceSize: BigInt(svgBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: svgRev2, source: svgAddr.source },
        { revision: svgRev1, source: svgAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: svgRev2, source: svgAddr.source },
      chunk: svgBytes,
      totalSize: BigInt(svgBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const { unmount: unmountSvg } = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={svgAddr}
        visible
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('radio', { name: 'Compare' })
    expect(screen.getByRole('radio', { name: 'Preview' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'Source' })).toBeVisible()
    unmountSvg()

    // 1-revision IMAGE with viewMode="compare" falls back to Preview.
    const singleImgAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'img-single', revisionId: 'single-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const singleImgRev = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'img-single', revisionId: 'single-1' },
      title: 'Single shot',
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      ordinal: 1n,
      sourceSize: BigInt(pngBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: singleImgRev, source: singleImgAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: singleImgRev, source: singleImgAddr.source },
      chunk: pngBytes,
      totalSize: BigInt(pngBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const { unmount: unmountSingleImg } = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={singleImgAddr}
        visible
        viewMode="compare"
        onRevision={vi.fn()}
      />
    ))

    expect(await screen.findByRole('img', { name: 'Single shot' })).toBeVisible()
    expect(screen.queryByRole('radio', { name: 'Compare' })).toBeNull()
    expect(screen.queryByTestId('artifact-raster-compare')).toBeNull()
    unmountSingleImg()

    // Multi-revision MARKDOWN with viewMode="compare" also falls back to Preview.
    const mdBytes = new TextEncoder().encode('# Release notes\n\nEverything passed.')
    const mdAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'md-1', revisionId: 'md-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const mdRev1 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'md-1', revisionId: 'md-1' },
      title: 'Release notes',
      kind: ArtifactKind.MARKDOWN,
      mediaType: 'text/markdown',
      ordinal: 1n,
      sourceSize: BigInt(mdBytes.length),
    })
    const mdRev2 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'md-1', revisionId: 'md-2' },
      title: 'Release notes',
      kind: ArtifactKind.MARKDOWN,
      mediaType: 'text/markdown',
      ordinal: 2n,
      sourceSize: BigInt(mdBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: mdRev2, source: mdAddr.source },
        { revision: mdRev1, source: mdAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: mdRev2, source: mdAddr.source },
      chunk: mdBytes,
      totalSize: BigInt(mdBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={mdAddr}
        visible
        viewMode="compare"
        onRevision={vi.fn()}
      />
    ))

    expect(await screen.findByText('Everything passed.')).toBeVisible()
    expect(screen.queryByRole('radio', { name: 'Compare' })).toBeNull()
    expect(screen.queryByTestId('artifact-raster-compare')).toBeNull()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
  })

  it('compares a loaded revision removed from history with its only accessible base', async () => {
    const bytes = singleFramePng()
    const source = {
      reference: { case: 'library' as const, value: true },
    }
    const revision = (revisionId: string, ordinal: bigint, title: string) => create(ArtifactRevisionSchema, {
      ref: { artifactId: 'removed-image', revisionId },
      ordinal,
      title,
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      sourceSize: BigInt(bytes.length),
    })
    const first = revision('first', 1n, 'Accessible base')
    const second = revision('removed', 2n, 'Loaded revision')
    const address = create(ArtifactAddressSchema, { ref: second.ref, source })
    const history = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: second, source },
        { revision: first, source },
      ],
    }))
    const get = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, req) => create(GetArtifactResponseSchema, {
      view: {
        revision: req.address?.ref?.revisionId === 'first'
          ? first
          : second,
        source,
      },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const onRevision = vi.fn()
    render(() => <ArtifactTabView workerId="removed-image-worker" workspaceId="workspace" address={address} visible onRevision={onRevision} />)

    await screen.findByRole('img', { name: 'Loaded revision' })
    await screen.findByRole('radio', { name: 'Compare' })
    history.mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: first, source },
      ],
    }))
    invalidateArtifactHistory('removed-image-worker', 'removed-image')
    await waitFor(() => expect(history).toHaveBeenCalledTimes(2))
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    expect(await screen.findByText('Accessible base')).toBeVisible()
    expect(screen.queryByRole('menuitemradio', { name: /^Version 2/ })).toBeNull()
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    fireEvent.click(screen.getByRole('radio', { name: 'Compare' }))
    expect(await screen.findByRole('img', { name: 'v1 Accessible base' })).toBeVisible()
    expect(screen.getByRole('img', { name: 'v2 Loaded revision' })).toBeVisible()
    expect(get.mock.calls.map(([, req]) => req.address?.ref?.revisionId)).toEqual(['removed', 'first'])
    expect(onRevision).not.toHaveBeenCalled()
  })

  it('restores both HTML scroll panes after Retry, a failed projection and delayed image sizing', async () => {
    let rejectProjection = true
    vi.spyOn(artifactHtmlWorker, 'createArtifactHtmlWorkerClient').mockImplementation((_, _generation, markup, _reducedMotion, callbacks) => {
      let disposed = false
      queueMicrotask(() => {
        if (!disposed) {
          if (rejectProjection && markup.includes('Smaller preview')) {
            rejectProjection = false
            callbacks.onFailure({ reason: 'Preview stopped before painting.' })
            return
          }
          callbacks.onTree(toPreviewTreePayload(parseArtifactHtml(markup)))
          callbacks.onReady()
        }
      })
      return {
        start: vi.fn(),
        input: vi.fn(),
        motion: vi.fn(),
        dispose: () => { disposed = true },
      }
    })
    vi.spyOn(HTMLImageElement.prototype, 'complete', 'get').mockReturnValue(false)
    const address = (n: number) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'html-scroll', revisionId: `v${n}` },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const revision = (n: number) => create(ArtifactRevisionSchema, {
      ref: address(n).ref,
      title: 'HTML report',
      kind: ArtifactKind.HTML,
      ordinal: BigInt(n),
      mediaType: 'text/html',
    })
    const reply = (n: number, markup: string) => {
      const chunk = new TextEncoder().encode(markup)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ...revision(n),
            sourceSize: BigInt(chunk.length),
          },
          source: address(n).source,
        },
        chunk,
        totalSize: BigInt(chunk.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    }
    const replacement = deferred<GetArtifactResponse>()
    const get = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(reply(1, '<p>Original preview</p>'))
      .mockReturnValueOnce(replacement.promise)
      .mockResolvedValueOnce(reply(2, `<p>Smaller preview</p><img src="data:image/png;base64,${btoa(String.fromCharCode(...animatedPng(2)))}">`))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [2, 1].map(n => ({
        revision: revision(n),
        source: address(n).source,
      })),
    }))
    const [selected, setSelected] = createSignal(address(1))
    render(() => <ArtifactTabView workerId="worker" workspaceId="workspace" address={selected()} visible onRevision={setSelected} />)
    const outer = screen.getByTestId('artifact-tab-content')
    const preview = () => screen.getByRole('region', { name: 'HTML preview' })
    const first = await screen.findByRole('region', { name: 'HTML preview' })
    await waitFor(() => expect(first.shadowRoot?.querySelector('p')).toHaveTextContent('Original preview'))
    await flushAnimationFrame()
    outer.scrollTop = 270
    outer.scrollLeft = 63
    first.scrollTop = 180
    first.scrollLeft = 51
    fireEvent.click(await screen.findByRole('button', { name: 'View Version 2' }))
    expect(preview()).toBe(first)
    expect(outer).toHaveAttribute('aria-busy', 'true')
    first.scrollTop = 142
    first.scrollLeft = 32

    replacement.reject(new ChannelError('rpc', 'unavailable', { code: Code.Unavailable }))
    await screen.findByText('The saved version is unavailable.')
    expect(first.isConnected).toBe(false)
    expect(peekArtifactFamilyViewState('worker', 'html-scroll')?.scroll.preview).toEqual({
      outer: { top: 270, left: 63 },
      preview: { top: 142, left: 32 },
    })
    const frames = manualAnimationFrames()
    outer.scrollTop = 0
    outer.scrollLeft = 0
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const next = await screen.findByRole('region', { name: 'HTML preview' })
    await screen.findByText(/Preview stopped before painting/u)
    frames.runFrames()
    expect(outer).toMatchObject({ scrollTop: 0, scrollLeft: 0 })
    expect(next).toMatchObject({ scrollTop: 0, scrollLeft: 0 })
    fireEvent.click(screen.getByRole('button', { name: 'Reset Preview' }))
    await waitFor(() => expect(next.shadowRoot?.querySelector('img')).toBeTruthy())
    expect(next.shadowRoot?.querySelector('p')).toHaveTextContent('Smaller preview')
    expect(next).not.toBe(first)

    // Model the scroll range after the image makes the new layout measurable.
    const limits = (element: HTMLElement, top: number, left: number) => {
      let scrollTop = 0
      let scrollLeft = 0
      Object.defineProperties(element, {
        scrollTop: {
          get: () => scrollTop,
          set: (value: number) => { scrollTop = Math.min(top, value) },
        },
        scrollLeft: {
          get: () => scrollLeft,
          set: (value: number) => { scrollLeft = Math.min(left, value) },
        },
      })
    }
    limits(outer, 120, 21)
    limits(next, 45, 12)
    frames.runFrames()
    expect(outer).toMatchObject({ scrollTop: 0, scrollLeft: 0 })
    expect(next).toMatchObject({ scrollTop: 0, scrollLeft: 0 })
    fireEvent.load(next.shadowRoot!.querySelector('img')!)
    frames.runFrames()
    expect(outer).toMatchObject({ scrollTop: 120, scrollLeft: 21 })
    expect(next).toMatchObject({ scrollTop: 45, scrollLeft: 12 })
    expect(get.mock.calls.map(([, request]) => request.address?.ref?.revisionId)).toEqual(['v1', 'v2', 'v2'])
  })

  it('offers Open in Offline Browser Tab for HTML/SVG artifacts when unarchived and hides it when archived', async () => {
    const htmlBytes = new TextEncoder().encode('<!doctype html><p>hi</p>')
    const htmlAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'html-1', revisionId: 'h-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const htmlRev = create(ArtifactRevisionSchema, {
      ref: htmlAddr.ref,
      title: 'Canvas mockup',
      fileName: 'mockup.html',
      kind: ArtifactKind.HTML,
      mediaType: 'text/html; charset=utf-8',
      ordinal: 1n,
      sourceSize: BigInt(htmlBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: htmlRev, source: htmlAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: htmlRev, source: htmlAddr.source },
      chunk: htmlBytes,
      totalSize: BigInt(htmlBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    const onOpenOffline = vi.fn()
    const first = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={htmlAddr}
        visible
        onRevision={vi.fn()}
        onOpenInOfflineBrowserTab={onOpenOffline}
      />
    ))
    const btn = await screen.findByTestId('artifact-open-offline-browser')
    fireEvent.click(btn)
    expect(onOpenOffline).toHaveBeenCalledExactlyOnceWith({
      address: htmlAddr,
      title: 'Canvas mockup',
    })
    first.unmount()

    const second = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived
        address={htmlAddr}
        visible
        onRevision={vi.fn()}
        onOpenInOfflineBrowserTab={onOpenOffline}
      />
    ))
    await screen.findByRole('heading', { name: 'Canvas mockup' })
    expect(screen.queryByTestId('artifact-open-offline-browser')).toBeNull()
    second.unmount()

    // SVG artifact: offered when unarchived, hidden when archived.
    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"></svg>')
    const svgAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'svg-off-1', revisionId: 's-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const svgRev = create(ArtifactRevisionSchema, {
      ref: svgAddr.ref,
      title: 'Diagram SVG',
      fileName: 'diagram.svg',
      kind: ArtifactKind.SVG,
      mediaType: 'image/svg+xml',
      ordinal: 1n,
      sourceSize: BigInt(svgBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: svgRev, source: svgAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: svgRev, source: svgAddr.source },
      chunk: svgBytes,
      totalSize: BigInt(svgBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    onOpenOffline.mockClear()
    const third = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={svgAddr}
        visible
        onRevision={vi.fn()}
        onOpenInOfflineBrowserTab={onOpenOffline}
      />
    ))
    const svgBtn = await screen.findByTestId('artifact-open-offline-browser')
    fireEvent.click(svgBtn)
    expect(onOpenOffline).toHaveBeenCalledExactlyOnceWith({
      address: svgAddr,
      title: 'Diagram SVG',
    })
    third.unmount()

    const fourth = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        workspaceArchived
        address={svgAddr}
        visible
        onRevision={vi.fn()}
        onOpenInOfflineBrowserTab={onOpenOffline}
      />
    ))
    await screen.findByRole('heading', { name: 'Diagram SVG' })
    expect(screen.queryByTestId('artifact-open-offline-browser')).toBeNull()
    fourth.unmount()

    // Non-HTML/SVG artifact (MARKDOWN): never offers offline browser action.
    const mdBytes = new TextEncoder().encode('# Notes')
    const mdAddr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'md-off-1', revisionId: 'm-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const mdRev = create(ArtifactRevisionSchema, {
      ref: mdAddr.ref,
      title: 'Notes Doc',
      fileName: 'notes.md',
      kind: ArtifactKind.MARKDOWN,
      mediaType: 'text/markdown',
      ordinal: 1n,
      sourceSize: BigInt(mdBytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: mdRev, source: mdAddr.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: mdRev, source: mdAddr.source },
      chunk: mdBytes,
      totalSize: BigInt(mdBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={mdAddr}
        visible
        onRevision={vi.fn()}
        onOpenInOfflineBrowserTab={onOpenOffline}
      />
    ))
    await screen.findByRole('heading', { name: 'Notes Doc' })
    expect(screen.queryByTestId('artifact-open-offline-browser')).toBeNull()
  })

  it.each([
    {
      kind: ArtifactKind.BINARY,
      mediaType: 'application/octet-stream',
      title: 'Archive blob',
      bytes: new Uint8Array(1536),
    },
    {
      kind: ArtifactKind.PDF,
      mediaType: 'application/pdf',
      title: 'Spec sheet',
      bytes: Uint8Array.of(0x25, 0x50, 0x44, 0x46),
    },
    {
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      title: 'Snapshot',
      bytes: singleFramePng(),
    },
  ])('hides the view toggle and stays in preview for $title even when source view is requested', async ({ kind, mediaType, title, bytes }) => {
    if (kind === ArtifactKind.IMAGE) {
      vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:snapshot')
      vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    }
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: `no-toggle-${kind}`, revisionId: 'rev-1' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const revision = create(ArtifactRevisionSchema, {
      ref: address.ref,
      title,
      kind,
      mediaType,
      ordinal: 1n,
      sourceSize: BigInt(bytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision, source: address.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision, source: address.source },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode="source"
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: title })
    expect(screen.queryByRole('radiogroup', { name: 'Artifact view' })).toBeNull()
    const reader = screen.getByRole('region', { name: title })
    if (kind === ArtifactKind.BINARY)
      await waitFor(() => expect(reader).toHaveTextContent('application/octet-stream · 1.5 KiB'))
    if (kind === ArtifactKind.IMAGE)
      expect(await screen.findByRole('img', { name: title })).toBeVisible()
    if (kind === ArtifactKind.PDF) {
      // This fixture contains only the file signature. The PDF viewer must own
      // the loading or failure message instead of the generic document fallback.
      await waitFor(() => expect(reader).toHaveTextContent(/PDF/u))
    }
    expect(reader).not.toHaveTextContent('The saved artifact could not be read.')
    expect(workerArtifact.getArtifact).toHaveBeenCalledOnce()
    expect(screen.queryByRole('radio', { name: 'Source' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Copy Source' })).toBeNull()
  })

  it('shows tooltips on clipped tab titles and renamed version titles', async () => {
    const title = 'Architecture specification for distributed artifact synchronization'
    const oldTitle = 'Initial architecture draft with a very long title'
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'clipped-doc', revisionId: 'rev-2' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    const bytes = new TextEncoder().encode('# Architecture')
    const rev2 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'clipped-doc', revisionId: 'rev-2' },
      title,
      kind: ArtifactKind.MARKDOWN,
      ordinal: 2n,
      sourceSize: BigInt(bytes.length),
    })
    const rev1 = create(ArtifactRevisionSchema, {
      ref: { artifactId: 'clipped-doc', revisionId: 'rev-1' },
      title: oldTitle,
      kind: ArtifactKind.MARKDOWN,
      ordinal: 1n,
      sourceSize: BigInt(bytes.length),
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: rev2, source: address.source },
        { revision: rev1, source: address.source },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision: rev2, source: address.source },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={address}
        visible
        viewMode="preview"
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { level: 2, name: title })
    const titleSpan = screen.getByText(title)
    fireEvent.click(screen.getByTestId('artifact-version-trigger'))
    const renamedSpan = screen.getByText(oldTitle)

    vi.useFakeTimers()
    try {
      stubFitting(titleSpan)
      expect(hoverForTooltip(titleSpan)).toBeNull()
      stubClipped(titleSpan)
      expect(hoverForTooltip(titleSpan)?.textContent).toBe(title)
      unhoverTooltip(titleSpan)

      stubFitting(renamedSpan)
      expect(hoverForTooltip(renamedSpan)).toBeNull()
      stubClipped(renamedSpan)
      expect(hoverForTooltip(renamedSpan)?.textContent).toBe(oldTitle)
      unhoverTooltip(renamedSpan)
    }
    finally {
      vi.useRealTimers()
    }
  })

  function renderMarkdownScrollTab(opts: {
    workerId: string
    artifactId: string
    tabId: string
    title: string
    markdown: string
  }) {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: opts.artifactId, revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: opts.tabId },
      },
    })
    const bytes = new TextEncoder().encode(opts.markdown)
    const revision = create(ArtifactRevisionSchema, {
      ref: address.ref,
      title: opts.title,
      kind: ArtifactKind.MARKDOWN,
      ordinal: 1n,
      sourceSize: BigInt(bytes.length),
    })
    const getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: { revision, source: address.source },
      chunk: bytes,
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision, source: address.source },
      ],
    }))
    const [visible, setVisible] = createSignal(true)
    const [workerId, setWorkerId] = createSignal(opts.workerId)
    render(() => (
      <ArtifactTabView
        workerId={workerId()}
        workspaceId="workspace"
        address={address}
        visible={visible()}
        onRevision={vi.fn()}
      />
    ))
    return { getArtifact, setVisible, setWorkerId }
  }

  it('drops the previous account body and history before reusing the same address', async () => {
    setStorageAccountForTests('reader-one')
    const { getArtifact } = renderMarkdownScrollTab({
      workerId: 'same',
      artifactId: 'private',
      tabId: 'tab',
      title: 'Private',
      markdown: 'Account one',
    })
    await screen.findByText('Account one')
    getArtifact.mockRejectedValue(new Error('No access'))
    setStorageAccountForTests('reader-two')
    expect(screen.queryByText('Account one')).toBeNull()
    await screen.findByText('The saved version is unavailable.')
    expect(getArtifact).toHaveBeenCalledTimes(2)
  })

  it('preserves scroll position and keeps loaded content mounted across tab visibility toggles', async () => {
    const { getArtifact, setVisible } = renderMarkdownScrollTab({
      workerId: 'scroll-worker',
      artifactId: 'scroll-doc',
      tabId: 'scroll-viewer',
      title: 'Long document',
      markdown: '# Long document\n\nParagraph content.',
    })

    await screen.findByRole('heading', { name: 'Long document' })
    const content = screen.getByTestId('artifact-tab-content')
    await waitFor(() => expect(content).toHaveTextContent('Paragraph content.'))
    expect(getArtifact).toHaveBeenCalledTimes(1)

    content.scrollTop = 340
    fireEvent.scroll(content)
    setVisible(false)

    // Loaded content remains mounted while hidden instead of tearing down and refetching.
    expect(content).toHaveTextContent('Paragraph content.')
    // Even if a browser or inner surface resets scrollTop while hidden, showing restores it.
    content.scrollTop = 0

    setVisible(true)
    await waitFor(() => expect(content.scrollTop).toBe(340))
    expect(getArtifact).toHaveBeenCalledTimes(1)

    // Returning scroll to top (0) without a scroll event saves 0 rather than restoring stale 340.
    content.scrollTop = 0
    setVisible(false)
    setVisible(true)
    await waitFor(() => expect(content.scrollTop).toBe(0))
  })

  it('shares scroll position across same-family revisions, resets for another artifact, and defers fetches when hidden', async () => {
    const revAddress = (artifactId: string, revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId, revisionId },
      source: {
        reference: { case: 'tabId', value: 'scroll-revs-viewer' },
      },
    })
    const [address, setAddress] = createSignal(revAddress('scroll-revs', 'rev-1'))
    const [visible, setVisible] = createSignal(true)
    const getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, req) => {
      const artId = req?.address?.ref?.artifactId ?? 'scroll-revs'
      const revId = req?.address?.ref?.revisionId ?? 'rev-1'
      const bytes = new TextEncoder().encode(`# Body ${artId} ${revId}\n\nParagraph ${revId}.`)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: req?.address?.ref,
            title: `Title ${revId}`,
            kind: ArtifactKind.MARKDOWN,
            ordinal: revId === 'rev-1'
              ? 1n
              : 2n,
            sourceSize: BigInt(bytes.length),
          },
          source: req?.address?.source,
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    render(() => (
      <ArtifactTabView
        workerId="scroll-rev-worker"
        workspaceId="workspace"
        address={address()}
        visible={visible()}
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Title rev-1' })
    const content = screen.getByTestId('artifact-tab-content')
    await waitFor(() => expect(content).toHaveTextContent('Paragraph rev-1.'))
    content.scrollTop = 260
    fireEvent.scroll(content)

    // Switching to revision 2 of the same artifact preserves the current scroll offset.
    setAddress(revAddress('scroll-revs', 'rev-2'))
    await screen.findByRole('heading', { name: 'Title rev-2' })
    await waitFor(() => expect(content).toHaveTextContent('Paragraph rev-2.'))
    expect(content.scrollTop).toBe(260)

    // Scroll revision 2 to 120, hide, and switch address while hidden -> must not fetch until visible.
    content.scrollTop = 120
    fireEvent.scroll(content)
    const callsBeforeHide = getArtifact.mock.calls.length
    setVisible(false)
    setAddress(revAddress('scroll-revs', 'rev-1'))
    expect(getArtifact).toHaveBeenCalledTimes(callsBeforeHide)

    // Showing again serves cached rev-1 (zero extra RPCs) and restores the shared family scroll offset (120).
    setVisible(true)
    await screen.findByRole('heading', { name: 'Title rev-1' })
    await waitFor(() => expect(content).toHaveTextContent('Paragraph rev-1.'))
    await waitFor(() => expect(content.scrollTop).toBe(120))
    expect(getArtifact).toHaveBeenCalledTimes(callsBeforeHide)

    // Switching to a different artifact family starts at top (0) without inheriting the previous family's scroll.
    setAddress(revAddress('scroll-other', 'other-1'))
    await screen.findByRole('heading', { name: 'Title other-1' })
    await waitFor(() => expect(content).toHaveTextContent('Paragraph other-1.'))
    expect(content.scrollTop).toBe(0)
  })

  it('keeps previous content, header controls, and scroll position stable without blinking during same-family revision switches', async () => {
    const rev1Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'smooth-doc', revisionId: 'rev-1' },
      source: {
        reference: { case: 'tabId', value: 'smooth-viewer' },
      },
    })
    const rev2Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'smooth-doc', revisionId: 'rev-2' },
      source: {
        reference: { case: 'tabId', value: 'smooth-viewer' },
      },
    })
    const rev1Bytes = new TextEncoder().encode('# Architecture v1\n\nOriginal section content.')
    const rev2Bytes = new TextEncoder().encode('# Architecture v2\n\nRewritten section content.')
    const rev1 = create(ArtifactRevisionSchema, {
      ref: rev1Addr.ref,
      title: 'Architecture v1',
      kind: ArtifactKind.MARKDOWN,
      ordinal: 1n,
      sourceSize: BigInt(rev1Bytes.length),
    })
    const rev2 = create(ArtifactRevisionSchema, {
      ref: rev2Addr.ref,
      title: 'Architecture v2',
      kind: ArtifactKind.MARKDOWN,
      ordinal: 2n,
      sourceSize: BigInt(rev2Bytes.length),
    })
    const rev2Reply = deferred<GetArtifactResponse>()
    const getArtifact = vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: { revision: rev1, source: rev1Addr.source },
        chunk: rev1Bytes,
        totalSize: BigInt(rev1Bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
      .mockReturnValueOnce(rev2Reply.promise)
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: rev2, source: rev2Addr.source },
        { revision: rev1, source: rev1Addr.source },
      ],
    }))

    const insert = vi.fn<(text: string) => boolean>(() => true)
    const [address, setAddress] = createSignal(rev1Addr)
    render(() => (
      <ArtifactTabView
        workerId="smooth-worker"
        workspaceId="workspace"
        address={address()}
        visible
        onRevision={vi.fn()}
        selectionDestination={() => ({
          title: 'Agent',
          formatSourcePath: path => path,
          insert,
        })}
      />
    ))

    await screen.findByRole('heading', { level: 2, name: 'Architecture v1' })
    const content = screen.getByTestId('artifact-tab-content')
    await waitFor(() => expect(content).toHaveTextContent('Original section content.'))
    await screen.findByRole('button', { name: 'Version 1' })

    content.scrollTop = 310
    fireEvent.scroll(content)

    // Switch to rev-2 while the RPC is still pending:
    // - No "Loading version…" placeholder replaces the body
    // - Previous content stays mounted and scrollTop stays at 310
    // - Header updates to Version 2 metadata from revision history without dropping controls
    // - Byte-scoped actions disable while loading
    const frames = manualAnimationFrames()
    setAddress(rev2Addr)
    selectArtifactText(screen.getByText('Original section content.'))
    frames.runFrames()
    expect(screen.queryByRole('button', { name: /Quote/i })).toBeNull()
    expect(screen.queryByText('Loading version…')).toBeNull()
    expect(content).toHaveTextContent('Original section content.')
    expect(content).toHaveAttribute('aria-busy', 'true')
    expect(content.scrollTop).toBe(310)
    expect(screen.getByRole('heading', { level: 2, name: 'Architecture v2' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Version 2' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Download Original' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Save as Version…' })).toBeDisabled()

    // Hold Markdown worker replies as rev-2 bytes arrive:
    // - No Markdown skeleton flashes; rev-1 DOM stays visible until rev-2 finishes rendering
    const holdMd = holdWorkerReplies('lib/markdownWorker.ts')
    try {
      rev2Reply.resolve(create(GetArtifactResponseSchema, {
        view: { revision: rev2, source: rev2Addr.source },
        chunk: rev2Bytes,
        totalSize: BigInt(rev2Bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
      await waitFor(() => expect(content).not.toHaveAttribute('aria-busy'))
      expect(screen.queryByTestId('markdown-pending')).toBeNull()
      expect(content).toHaveTextContent('Original section content.')
      selectArtifactText(screen.getByText('Original section content.'))
      frames.runFrames()
      expect(screen.queryByRole('button', { name: /Quote/i })).toBeNull()
      expect(content.scrollTop).toBe(310)
      expect(screen.getByRole('button', { name: 'Download Original' })).toBeEnabled()
      expect(screen.getByRole('button', { name: 'Save as Version…' })).toBeEnabled()

      void holdMd.release()
      await settleWorkerReplies()
    }
    finally {
      void holdMd.release()
    }

    await waitFor(() => expect(content).toHaveTextContent('Rewritten section content.'))
    frames.runFrames()
    expect(content.scrollTop).toBe(310)

    selectArtifactText(screen.getByText('Rewritten section content.'))
    frames.runFrames()
    fireEvent.click(screen.getByRole('button', { name: /Quote/i }))
    vi.unstubAllGlobals()
    expect(insert).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('At Architecture v2 v2:'))
    expect(insert.mock.calls[0]?.[0]).toContain('Rewritten section content.')

    // Scroll to 480 in rev-2, then switch back to rev-1:
    // - Served synchronously from cache (zero new RPCs)
    // - Keeps shared scroll position at 480 with no loading blink
    content.scrollTop = 480
    fireEvent.scroll(content)
    setAddress(rev1Addr)
    expect(screen.queryByText('Loading version…')).toBeNull()
    await waitFor(() => expect(content).toHaveTextContent('Original section content.'))
    expect(content.scrollTop).toBe(480)
    expect(getArtifact).toHaveBeenCalledTimes(2)

    // Programmatic scrollTop (without a scroll event) before switching revisions is also captured and preserved.
    content.scrollTop = 355
    setAddress(rev2Addr)
    await waitFor(() => expect(content).toHaveTextContent('Rewritten section content.'))
    expect(content.scrollTop).toBe(355)
  })

  it('keeps source text mounted, disables Copy Source while loading, and preserves source scroll across revisions', async () => {
    const rev1Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'src-doc', revisionId: 'src-1' },
      source: {
        reference: { case: 'tabId', value: 'src-viewer' },
      },
    })
    const rev2Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'src-doc', revisionId: 'src-2' },
      source: {
        reference: { case: 'tabId', value: 'src-viewer' },
      },
    })
    const rev1Bytes = new TextEncoder().encode('# Source v1\nline 1\n')
    const rev2Bytes = new TextEncoder().encode('# Source v2\nline 2\n')
    const rev1 = create(ArtifactRevisionSchema, {
      ref: rev1Addr.ref,
      title: 'Source doc',
      kind: ArtifactKind.MARKDOWN,
      ordinal: 1n,
      sourceSize: BigInt(rev1Bytes.length),
    })
    const rev2 = create(ArtifactRevisionSchema, {
      ref: rev2Addr.ref,
      title: 'Source doc',
      kind: ArtifactKind.MARKDOWN,
      ordinal: 2n,
      sourceSize: BigInt(rev2Bytes.length),
    })
    const rev2Reply = deferred<GetArtifactResponse>()
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: { revision: rev1, source: rev1Addr.source },
        chunk: rev1Bytes,
        totalSize: BigInt(rev1Bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
      .mockReturnValueOnce(rev2Reply.promise)
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: rev2, source: rev2Addr.source },
        { revision: rev1, source: rev1Addr.source },
      ],
    }))
    const copySpy = vi.spyOn(clipboard, 'copyTextToClipboard').mockResolvedValue(true)

    const [address, setAddress] = createSignal(rev1Addr)
    render(() => (
      <ArtifactTabView
        workerId="src-worker"
        workspaceId="workspace"
        address={address()}
        visible
        viewMode="source"
        onRevision={vi.fn()}
      />
    ))

    const content = screen.getByTestId('artifact-tab-content')
    await waitFor(() => expect(content.querySelector('pre')).toHaveTextContent('# Source v1'))
    const copyBtn = () => screen.getByRole('button', { name: 'Copy Source' })
    expect(copyBtn()).toBeEnabled()

    content.scrollTop = 140
    fireEvent.scroll(content)

    setAddress(rev2Addr)
    expect(screen.queryByText('Loading version…')).toBeNull()
    expect(content.querySelector('pre')).toHaveTextContent('# Source v1')
    expect(content.scrollTop).toBe(140)
    expect(copyBtn()).toBeDisabled()

    rev2Reply.resolve(create(GetArtifactResponseSchema, {
      view: { revision: rev2, source: rev2Addr.source },
      chunk: rev2Bytes,
      totalSize: BigInt(rev2Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    await waitFor(() => expect(content.querySelector('pre')).toHaveTextContent('# Source v2'))
    expect(content.scrollTop).toBe(140)
    expect(copyBtn()).toBeEnabled()
    fireEvent.click(copyBtn())
    await waitFor(() => expect(copySpy).toHaveBeenCalledExactlyOnceWith('# Source v2\nline 2\n'))
  })

  it('shares raster zoom across same-family image revisions in ArtifactTabView', async () => {
    vi.spyOn(URL, 'createObjectURL')
      .mockReturnValueOnce('blob:img-rev-1')
      .mockReturnValueOnce('blob:img-rev-2')
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const png1 = singleFramePng()
    const png2 = singleFramePng()
    const rev1Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'zoom-img', revisionId: 'img-1' },
      source: {
        reference: { case: 'tabId', value: 'img-viewer' },
      },
    })
    const rev2Addr = create(ArtifactAddressSchema, {
      ref: { artifactId: 'zoom-img', revisionId: 'img-2' },
      source: {
        reference: { case: 'tabId', value: 'img-viewer' },
      },
    })
    const rev1 = create(ArtifactRevisionSchema, {
      ref: rev1Addr.ref,
      title: 'Screenshot v1',
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      ordinal: 1n,
      sourceSize: BigInt(png1.length),
    })
    const rev2 = create(ArtifactRevisionSchema, {
      ref: rev2Addr.ref,
      title: 'Screenshot v2',
      kind: ArtifactKind.IMAGE,
      mediaType: 'image/png',
      ordinal: 2n,
      sourceSize: BigInt(png2.length),
    })
    vi.spyOn(workerArtifact, 'getArtifact')
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: { revision: rev1, source: rev1Addr.source },
        chunk: png1,
        totalSize: BigInt(png1.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
      .mockResolvedValueOnce(create(GetArtifactResponseSchema, {
        view: { revision: rev2, source: rev2Addr.source },
        chunk: png2,
        totalSize: BigInt(png2.length),
        representation: ArtifactRepresentation.SOURCE,
      }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        { revision: rev2, source: rev2Addr.source },
        { revision: rev1, source: rev1Addr.source },
      ],
    }))

    const [address, setAddress] = createSignal(rev1Addr)
    render(() => (
      <ArtifactTabView
        workerId="img-zoom-worker"
        workspaceId="workspace"
        address={address()}
        visible
        onRevision={vi.fn()}
      />
    ))

    expect(await screen.findByRole('img', { name: 'Screenshot v1' })).toHaveAttribute('src', 'blob:img-rev-1')
    const stageBefore = document.querySelector('[data-panzoom-stage]')
    expect(stageBefore).not.toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Actual Size (100%)' }))
    fireEvent.click(screen.getByRole('button', { name: 'Zoom In' }))
    const zoomed = peekArtifactFamilyViewState('img-zoom-worker', 'zoom-img')?.state.rasterZoom
    expect(typeof zoomed).toBe('number')

    setAddress(rev2Addr)
    expect(await screen.findByRole('img', { name: 'Screenshot v2' })).toHaveAttribute('src', 'blob:img-rev-2')
    expect(document.querySelector('[data-panzoom-stage]')).toBe(stageBefore)
    expect(peekArtifactFamilyViewState('img-zoom-worker', 'zoom-img')?.state.rasterZoom).toBe(zoomed)
  })

  it('keeps scroll offsets independent across Preview and Source views and captures programmatic scroll before hiding', async () => {
    const { getArtifact, setVisible, setWorkerId } = renderMarkdownScrollTab({
      workerId: 'scroll-views-worker',
      artifactId: 'scroll-views',
      tabId: 'scroll-views-viewer',
      title: 'Dual view doc',
      markdown: '# Heading\n\nBody text.',
    })

    await screen.findByRole('heading', { name: 'Dual view doc' })
    const content = screen.getByTestId('artifact-tab-content')
    await waitFor(() => expect(content).toHaveTextContent('Body text.'))

    // Set scrollTop without firing a scroll event, then hide -> effect must capture it before hiding.
    content.scrollTop = 210
    setVisible(false)
    content.scrollTop = 0
    setVisible(true)
    await waitFor(() => expect(content.scrollTop).toBe(210))

    // Switching to Source view starts Source at 0 without clobbering Preview's saved offset.
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    await waitFor(() => expect(content.querySelector('pre')).toHaveTextContent('# Heading'))
    expect(content.scrollTop).toBe(0)
    await flushAnimationFrame()
    content.querySelector('pre')!.scrollTop = 67
    content.querySelector('pre')!.scrollLeft = 19
    content.scrollTop = 95
    fireEvent.scroll(content)

    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    await waitFor(() => expect(content.scrollTop).toBe(210))

    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    await waitFor(() => expect(content.scrollTop).toBe(95))
    expect(content.querySelector('pre')!.scrollTop).toBe(67)
    expect(content.querySelector('pre')!.scrollLeft).toBe(19)

    setWorkerId('same-family-other-worker')
    await waitFor(() => expect(getArtifact).toHaveBeenLastCalledWith('same-family-other-worker', expect.anything(), expect.anything()))
    await waitFor(() => expect(content.querySelector('pre')).toHaveTextContent('# Heading'))
    await flushAnimationFrame()
    expect(content.scrollTop).toBe(0)
    expect(content.querySelector('pre')!.scrollTop).toBe(0)
    expect(content.querySelector('pre')!.scrollLeft).toBe(0)
    setWorkerId('scroll-views-worker')
    await waitFor(() => expect(content.scrollTop).toBe(95))
    expect(content.querySelector('pre')!.scrollTop).toBe(67)
    expect(content.querySelector('pre')!.scrollLeft).toBe(19)

    fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
    await waitFor(() => expect(content.scrollTop).toBe(210))
    const frames = manualAnimationFrames()
    fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
    const source = content.querySelector('pre')!
    expect(source).toHaveTextContent('# Heading')
    fireEvent.wheel(source, { deltaY: 10 })
    source.scrollTop = 12
    source.scrollLeft = 3
    content.scrollTop = 0
    frames.runFrames()
    expect(content.scrollTop).toBe(0)
    expect(source.scrollTop).toBe(12)
    expect(source.scrollLeft).toBe(3)
  })

  it('aborts in-flight download and closes revision picker when switching revisions in place', async () => {
    const revAddress = (revisionId: string) => create(ArtifactAddressSchema, {
      ref: { artifactId: 'abort-art', revisionId },
      source: {
        reference: { case: 'tabId', value: 'abort-viewer' },
      },
    })
    const [address, setAddress] = createSignal(revAddress('rev-1'))
    let downloadSignal: AbortSignal | undefined
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_, req, opts) => {
      const revId = req?.address?.ref?.revisionId ?? 'rev-1'
      if (req?.representation === ArtifactRepresentation.SOURCE) {
        downloadSignal = opts?.signal
        return await new Promise<never>(() => {})
      }
      const bytes = new TextEncoder().encode(`\`\`\`mermaid\ngraph TD\n  A[${revId}] --> B\n\`\`\``)
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: req?.address?.ref,
            title: `Doc ${revId}`,
            kind: ArtifactKind.MERMAID,
            ordinal: revId === 'rev-1'
              ? 1n
              : 2n,
            sourceSize: BigInt(bytes.length),
          },
          source: req?.address?.source,
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.PREVIEW,
      })
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    render(() => (
      <ArtifactTabView
        workerId="abort-worker"
        workspaceId="workspace"
        address={address()}
        visible
        onRevision={vi.fn()}
      />
    ))

    await screen.findByRole('heading', { name: 'Doc rev-1' })
    fireEvent.click(screen.getByRole('button', { name: 'More Artifact Actions' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Download Original' }))
    await waitFor(() => expect(downloadSignal).toBeDefined())
    expect(downloadSignal?.aborted).toBe(false)

    setAddress(revAddress('rev-2'))
    await screen.findByRole('heading', { name: 'Doc rev-2' })
    expect(downloadSignal?.aborted).toBe(true)
    fireEvent.click(screen.getByRole('button', { name: 'More Artifact Actions' }))
    expect(screen.getByRole('menuitem', { name: 'Download Original' })).not.toBeDisabled()
  })
})

describe('ArtifactTabView floating table of contents', () => {
  it('shows pinned ToC only for tall loaded Markdown previews, cancels pending restore on jump, suppresses in source/loading/short/non-Markdown, and keeps SVG pan-zoom direct child', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const mdBytes = new TextEncoder().encode('# Overview\n\nIntro\n\n## Details\n\nMore prose\n\n## Summary\n\nEnd')
    const mermaidBytes = new TextEncoder().encode('```mermaid\ngraph LR\n  A --> B\n```\n\n# Overview\n\n## Details\n')
    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100"></svg>')

    const pendingReload = deferred<GetArtifactResponse>()
    let returnPendingForNextMd = false

    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const id = req.address?.ref?.artifactId ?? 'md-art'
      if (id === 'md-art' && returnPendingForNextMd && req.address?.ref?.revisionId === 'rev-loading')
        return pendingReload.promise
      if (id === 'mermaid-art') {
        return create(GetArtifactResponseSchema, {
          view: {
            revision: {
              ref: req.address?.ref,
              title: 'Mermaid Doc',
              kind: ArtifactKind.MERMAID,
              ordinal: 1n,
              sourceSize: BigInt(mermaidBytes.length),
            },
            source: req.address?.source,
          },
          chunk: mermaidBytes,
          totalSize: BigInt(mermaidBytes.length),
          representation: ArtifactRepresentation.PREVIEW,
        })
      }
      if (id === 'svg-art') {
        return create(GetArtifactResponseSchema, {
          view: {
            revision: {
              ref: req.address?.ref,
              title: 'Vector Graphic',
              kind: ArtifactKind.SVG,
              mediaType: 'image/svg+xml',
              ordinal: 1n,
              sourceSize: BigInt(svgBytes.length),
            },
            source: req.address?.source,
          },
          chunk: svgBytes,
          totalSize: BigInt(svgBytes.length),
          representation: ArtifactRepresentation.SOURCE,
        })
      }
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: req.address?.ref,
            title: 'Markdown Spec',
            kind: ArtifactKind.MARKDOWN,
            mediaType: 'text/markdown',
            ordinal: 1n,
            sourceSize: BigInt(mdBytes.length),
          },
          source: req.address?.source,
        },
        chunk: mdBytes,
        totalSize: BigInt(mdBytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const makeAddress = (artifactId: string, revisionId = 'rev-1') => create(ArtifactAddressSchema, {
      ref: { artifactId, revisionId },
      source: { reference: { case: 'tabId', value: 'viewer-toc' } },
    })

    try {
      const [address, setAddress] = createSignal(makeAddress('md-art', 'rev-1'))
      // Seed a saved scroll position so a pending restore is armed when Preview opens.
      const view = render(() => (
        <ArtifactTabView
          workerId="worker-toc-tab"
          workspaceId="workspace"
          address={address()}
          visible
          onRevision={vi.fn()}
        />
      ))
      await screen.findByRole('heading', { name: 'Markdown Spec' })
      await settleWorkerReplies()

      const body = screen.getByTestId('artifact-tab-content')
      const docWrapper = body.querySelector<HTMLElement>(`.${artifactDocumentContent}`)!
      expect(docWrapper).not.toBeNull()

      // Short document suppresses ToC.
      body.style.overflowY = 'auto'
      stubElementBox(body, { width: 900, height: 600, scrollHeight: 1400 })
      await stubElementBoxAndResize(docWrapper, { width: 900, height: 80 })
      await stubElementBoxAndResize(body, { width: 900, height: 600, scrollHeight: 1400 })
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      // Tall Markdown preview shows expanded pinned ToC on wide pane.
      await stubElementBoxAndResize(docWrapper, { width: 900, height: 1400 })
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      // Clicking a ToC heading scrolls to it.
      const styleSpy = vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === body ? 'auto' : 'visible',
      }) as CSSStyleDeclaration)
      const detailsHeading = body.querySelector<HTMLElement>('h2[data-md-anchor="details"]')!
      detailsHeading.getBoundingClientRect = () => new DOMRect(0, 500, 600, 28)
      fireEvent.click(view.getAllByTestId('markdown-toc-item')[1]!)
      styleSpy.mockRestore()
      expect(body.scrollTop).toBe(500)

      // Source mode suppresses ToC.
      fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
      await waitFor(() => expect(body.querySelector('pre')).not.toBeNull())
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      // Back to Preview: re-stub the remounted wrapper so ToC reappears, then verify loading() suppresses it.
      fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
      await settleWorkerReplies()
      const remountedDocWrapper = body.querySelector<HTMLElement>(`.${artifactDocumentContent}`)!
      expect(remountedDocWrapper).not.toBeNull()
      await stubElementBoxAndResize(remountedDocWrapper, { width: 900, height: 1400 })
      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')

      returnPendingForNextMd = true
      setAddress(makeAddress('md-art', 'rev-loading'))
      await waitFor(() => expect(body.getAttribute('aria-busy')).toBe('true'))
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      // Non-Markdown MERMAID artifact suppresses ToC even when fenced source includes headings.
      setAddress(makeAddress('mermaid-art', 'rev-1'))
      await screen.findByRole('heading', { name: 'Mermaid Doc' })
      await waitFor(() => {
        expect(body.querySelectorAll('h1[data-md-anchor], h2[data-md-anchor]').length).toBeGreaterThanOrEqual(2)
      })
      await settleWorkerReplies()
      expect(body.querySelector(`.${artifactDocumentContent}`)).toBeNull()
      expect(view.queryByTestId('markdown-toc')).toBeNull()

      // Non-Markdown SVG artifact suppresses ToC and keeps artifactPanZoomTab as a direct child of artifactReaderBody.
      setAddress(makeAddress('svg-art', 'rev-1'))
      await screen.findByRole('heading', { name: 'Vector Graphic' })
      await settleWorkerReplies()
      expect(view.queryByTestId('markdown-toc')).toBeNull()
      const panZoom = body.querySelector<HTMLElement>(`.${artifactPanZoomTab}`)
      expect(panZoom).not.toBeNull()
      expect(panZoom?.parentElement).toBe(body)

      view.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('cancels pending scroll restore when clicking an in-document fragment link inside a Markdown artifact', async () => {
    const mdBytes = new TextEncoder().encode('# Top\n\nGo to [Jump](#details).\n\n## Details\n\nTarget section.')
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'frag-cancel', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'viewer-frag' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Fragment Spec',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(mdBytes.length),
        },
        source: address.source,
      },
      chunk: mdBytes,
      totalSize: BigInt(mdBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    artifactFamilyViewState('worker-frag', 'frag-cancel').scroll.preview = {
      outer: { top: 260, left: 0 },
    }
    const frames = manualAnimationFrames()

    const view = render(() => (
      <ArtifactTabView
        workerId="worker-frag"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
      />
    ))
    await screen.findByRole('heading', { name: 'Fragment Spec' })
    await settleWorkerReplies()

    const body = screen.getByTestId('artifact-tab-content')
    Object.defineProperty(body, 'clientHeight', { value: 300, configurable: true })
    Object.defineProperty(body, 'scrollHeight', { value: 1200, configurable: true })
    body.style.overflowY = 'auto'
    body.getBoundingClientRect = () => new DOMRect(0, 0, 800, 300)
    vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
      overflowY: el === body ? 'auto' : 'visible',
    }) as CSSStyleDeclaration)

    const detailsHeading = body.querySelector<HTMLElement>('h2[data-md-anchor="details"]')!
    detailsHeading.getBoundingClientRect = () => new DOMRect(0, 520, 600, 28)

    const link = body.querySelector<HTMLElement>('[data-fragment-link="#details"]')!
    fireEvent.click(link)
    expect(body.scrollTop).toBe(520)

    // Running deferred restore frames must NOT overwrite scrollTop back to 260.
    frames.runFrames()
    expect(body.scrollTop).toBe(520)
    view.unmount()
  })

  it('cancels pending scroll restore when clicking a ToC heading inside a Markdown artifact', async () => {
    const mdBytes = new TextEncoder().encode('# Top\n\nIntro.\n\n## Details\n\nTarget section.')
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'toc-cancel', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'viewer-toc-cancel' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'ToC Cancel Spec',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(mdBytes.length),
        },
        source: address.source,
      },
      chunk: mdBytes,
      totalSize: BigInt(mdBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const originalOffsetHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'offsetHeight')
    const originalClientWidth = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')
    const originalClientHeight = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientHeight')
    Object.defineProperty(HTMLElement.prototype, 'offsetHeight', { configurable: true, get: () => 1400 })
    Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => 900 })
    Object.defineProperty(HTMLElement.prototype, 'clientHeight', { configurable: true, get: () => 600 })

    artifactFamilyViewState('worker-toc-cancel', 'toc-cancel').scroll.preview = {
      outer: { top: 240, left: 0 },
    }
    const frames = manualAnimationFrames()
    try {
      const view = render(() => (
        <ArtifactTabView
          workerId="worker-toc-cancel"
          workspaceId="workspace"
          address={address}
          visible
          onRevision={vi.fn()}
        />
      ))
      await screen.findByRole('heading', { name: 'ToC Cancel Spec' })
      await settleWorkerReplies()

      const body = screen.getByTestId('artifact-tab-content')
      Object.defineProperty(body, 'scrollHeight', { value: 1400, configurable: true })
      body.style.overflowY = 'auto'
      body.getBoundingClientRect = () => new DOMRect(0, 0, 900, 600)
      vi.spyOn(window, 'getComputedStyle').mockImplementation(el => ({
        overflowY: el === body ? 'auto' : 'visible',
      }) as CSSStyleDeclaration)

      const detailsHeading = body.querySelector<HTMLElement>('h2[data-md-anchor="details"]')!
      detailsHeading.getBoundingClientRect = () => new DOMRect(0, 500, 600, 28)

      expect(view.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('expanded')
      fireEvent.click(view.getAllByTestId('markdown-toc-item')[1]!)
      expect(body.scrollTop).toBe(500)

      // Running deferred restore frames must NOT overwrite scrollTop back to 240.
      frames.runFrames()
      expect(body.scrollTop).toBe(500)
      view.unmount()
    }
    finally {
      if (originalOffsetHeight)
        Object.defineProperty(HTMLElement.prototype, 'offsetHeight', originalOffsetHeight)
      if (originalClientWidth)
        Object.defineProperty(HTMLElement.prototype, 'clientWidth', originalClientWidth)
      if (originalClientHeight)
        Object.defineProperty(HTMLElement.prototype, 'clientHeight', originalClientHeight)
    }
  })

  it('captures the reader body scroll position into artifactFamilyViewState on unmount', async () => {
    const mdBytes = new TextEncoder().encode('# Top\n\nBody text.\n\n## Details\n\nMore text.')
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'unmount-capture', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'viewer-unmount' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Unmount Spec',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(mdBytes.length),
        },
        source: address.source,
      },
      chunk: mdBytes,
      totalSize: BigInt(mdBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const view = render(() => (
      <ArtifactTabView
        workerId="worker-unmount"
        workspaceId="workspace"
        address={address}
        visible
        onRevision={vi.fn()}
      />
    ))
    await screen.findByRole('heading', { name: 'Unmount Spec' })
    await settleWorkerReplies()

    const body = screen.getByTestId('artifact-tab-content')
    body.scrollTop = 310
    view.unmount()

    expect(artifactFamilyViewState('worker-unmount', 'unmount-capture').scroll.preview?.outer.top).toBe(310)
  })

  it('re-resolves FloatingCommentOverlay anchors after async Markdown render in ArtifactTabView without ResizeObserver firing', async () => {
    const originalObserver = globalThis.ResizeObserver
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    installControllableResizeObserver()
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      writable: true,
      value: () => [new DOMRect(16, 32, 110, 18)],
    })
    const pending = deferred<GetArtifactResponse>()
    vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-tab-md', revisionId: 'rev-tab-md' },
      source: { reference: { case: 'tabId', value: 'viewer-md-overlay' } },
    })
    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-tab-md',
      workspaceId: 'workspace',
      body: 'Tighten latency SLO.',
      quotedHunk: 'latency budget target',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'art-tab-md',
            artifactRevisionId: 'rev-tab-md',
            artifactOrdinal: 1n,
            artifactTitle: 'SLO Spec',
            quoteExact: 'latency budget target',
            quotePrefix: 'Keep the ',
            quoteSuffix: ' below 50ms.',
          },
        },
      },
    })
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const addComment = vi.fn().mockResolvedValue(comment)
    const [focusedCommentId, setFocusedCommentId] = createSignal<string | undefined>('c-tab-md')
    const onFocusedHandled = vi.fn(() => setFocusedCommentId(undefined))
    const fakeStore = {
      draftsForArtifact: (workerId: string, artifactId: string, revisionId?: string) => (
        workerId === 'worker-md-overlay' && artifactId === 'art-tab-md' && revisionId === 'rev-tab-md'
          ? [{ workerId, comment }]
          : []
      ),
      addComment,
      reportOverlayAnchors,
      clearOverlayAnchors,
    } as unknown as DraftCommentsStore

    try {
      const view = render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={fakeStore}>
            <ArtifactTabView
              workerId="worker-md-overlay"
              workspaceId="workspace"
              address={address}
              visible
              onRevision={vi.fn()}
              focusedDraftCommentId={focusedCommentId()}
              onFocusedDraftCommentHandled={onFocusedHandled}
              selectionDestination={() => ({
                title: 'Agent',
                insert: () => true,
                formatSourcePath: p => p,
              })}
            />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))

      // Before body loads, focus is deferred and unresolved anchor is not reported moved.
      expect(view.getByTestId('floating-comment-pin')).toBeInTheDocument()
      expect(view.queryByTestId('floating-comment-rect')).toBeNull()
      expect(onFocusedHandled).not.toHaveBeenCalled()
      expect(reportOverlayAnchors).not.toHaveBeenCalled()

      const mdBytes = new TextEncoder().encode('# SLO Spec\n\nKeep the latency budget target below 50ms.\n')
      pending.resolve(create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: address.ref,
            title: 'SLO Spec',
            kind: ArtifactKind.MARKDOWN,
            mediaType: 'text/markdown',
            ordinal: 1n,
            sourceSize: BigInt(mdBytes.length),
          },
          source: address.source,
        },
        chunk: mdBytes,
        totalSize: BigInt(mdBytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))

      await settleWorkerReplies()
      await waitFor(() => {
        expect(view.getByTestId('floating-comment-rect')).toBeInTheDocument()
        expect(onFocusedHandled).toHaveBeenCalledOnce()
      })

      // Emits data-artifact-id on the reader section and reports matched anchor.
      const readerSection = view.getByRole('region', { name: 'SLO Spec' })
      expect(readerSection).toHaveAttribute('data-artifact-id', 'art-tab-md')
      expect(readerSection).toHaveAttribute('data-artifact-revision', 'rev-tab-md')
      const lastStates = reportOverlayAnchors.mock.calls.at(-1)?.[1] as ReadonlyMap<string, boolean> | undefined
      expect(lastStates?.get('c-tab-md')).toBe(false)

      // Dismiss the focused popover, then select text to verify SelectionCommentContext opens a new artifact comment popover.
      fireEvent.keyDown(document, { key: 'Escape' })
      expect(screen.queryByTestId('floating-comment-popover')).toBeNull()
      const paragraph = view.getByText(/Keep the latency budget target below 50ms\./)
      selectArtifactText(paragraph)
      fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
      expect(screen.getByTestId('floating-comment-popover')).toBeInTheDocument()
      expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()

      // Closing composer and switching to Source view unmounts the preview overlay so raw source never reports false "Anchor moved".
      fireEvent.click(screen.getByTestId('floating-comment-close'))
      fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
      await waitFor(() => {
        expect(view.container.querySelector('pre')).not.toBeNull()
        expect(view.queryByTestId('floating-comment-rect')).toBeNull()
      })
      // Switching back to Preview remounts the overlay and resolves the quote anchor again.
      fireEvent.click(screen.getByRole('radio', { name: 'Preview' }))
      await waitFor(() => {
        expect(view.getByTestId('floating-comment-rect')).toBeInTheDocument()
      })
      view.unmount()
    }
    finally {
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('keeps HTML artifact FloatingCommentOverlay not ready when tab becomes hidden so valid anchors are not reported moved', async () => {
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      writable: true,
      value: () => [new DOMRect(16, 32, 110, 18)],
    })
    const htmlBytes = new TextEncoder().encode('<!doctype html><html><body><p>Important HTML target text.</p></body></html>')
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-tab-html', revisionId: 'rev-tab-html' },
      source: { reference: { case: 'tabId', value: 'viewer-html-overlay' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'HTML Spec',
          kind: ArtifactKind.HTML,
          mediaType: 'text/html',
          ordinal: 1n,
          sourceSize: BigInt(htmlBytes.length),
        },
        source: address.source,
      },
      chunk: htmlBytes,
      totalSize: BigInt(htmlBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))
    vi.spyOn(artifactHtmlWorker, 'createArtifactHtmlWorkerClient').mockImplementation((_, _generation, markup, _reducedMotion, callbacks) => {
      queueMicrotask(() => {
        callbacks.onTree(toPreviewTreePayload(parseArtifactHtml(markup)))
        callbacks.onReady()
      })
      return { start: vi.fn(), input: vi.fn(), motion: vi.fn(), dispose: vi.fn() }
    })

    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-tab-html',
      workspaceId: 'workspace',
      body: 'Check HTML quote.',
      quotedHunk: 'HTML target text',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'art-tab-html',
            artifactRevisionId: 'rev-tab-html',
            artifactOrdinal: 1n,
            artifactTitle: 'HTML Spec',
            quoteExact: 'HTML target text',
            quotePrefix: 'Important ',
            quoteSuffix: '.',
          },
        },
      },
    })
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const [visible, setVisible] = createSignal(true)
    const fakeStore = {
      draftsForArtifact: (workerId: string, artifactId: string, revisionId?: string) => (
        workerId === 'worker-html-overlay' && artifactId === 'art-tab-html' && revisionId === 'rev-tab-html'
          ? [{ workerId, comment }]
          : []
      ),
      addComment: vi.fn(),
      reportOverlayAnchors,
      clearOverlayAnchors,
    } as unknown as DraftCommentsStore

    try {
      const view = render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={fakeStore}>
            <ArtifactTabView
              workerId="worker-html-overlay"
              workspaceId="workspace"
              address={address}
              visible={visible()}
              onRevision={vi.fn()}
            />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))
      await waitFor(() => {
        const last = reportOverlayAnchors.mock.calls.at(-1)?.[1] as ReadonlyMap<string, boolean> | undefined
        expect(last?.get('c-tab-html')).toBe(false)
      })

      reportOverlayAnchors.mockClear()
      clearOverlayAnchors.mockClear()
      setVisible(false)
      await settleWorkerReplies()

      // Hiding the HTML tab unmounts its ShadowRoot preview; it must clear anchor state rather than reporting moved=true.
      for (const call of reportOverlayAnchors.mock.calls) {
        const states = call[1] as ReadonlyMap<string, boolean>
        expect(states.get('c-tab-html')).not.toBe(true)
      }
      expect(clearOverlayAnchors).toHaveBeenCalled()
      view.unmount()
    }
    finally {
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
    }
  })

  it('does not strand markdownApplied at false on identical-text reload or compact-breakpoint resize', async () => {
    const originalObserver = globalThis.ResizeObserver
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    installControllableResizeObserver()
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      writable: true,
      value: () => [new DOMRect(16, 32, 110, 18)],
    })
    const mdBytes = new TextEncoder().encode('# Identical Spec\n\nStable body text.\n')
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-same-md', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'viewer-same-md' } },
    })
    const rev2 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'art-same-md', revisionId: 'rev-2' },
      source: { reference: { case: 'tabId', value: 'viewer-same-md' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_w, req) => {
      const ref = req.address?.ref ?? rev1.ref
      const ordinal = ref?.revisionId === 'rev-2' ? 2n : 1n
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref,
            title: 'Identical Spec',
            kind: ArtifactKind.MARKDOWN,
            mediaType: 'text/markdown',
            ordinal,
            sourceSize: BigInt(mdBytes.length),
          },
          source: req.address?.source ?? rev1.source,
        },
        chunk: mdBytes,
        totalSize: BigInt(mdBytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const commentRev1 = create(ReviewDraftCommentSchema, {
      id: 'c-same-md-1',
      workspaceId: 'workspace',
      body: 'Missing quote on rev 1.',
      quotedHunk: 'nonexistent phrase',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'art-same-md',
            artifactRevisionId: 'rev-1',
            artifactOrdinal: 1n,
            artifactTitle: 'Identical Spec',
            quoteExact: 'nonexistent phrase',
            quotePrefix: '',
            quoteSuffix: '',
          },
        },
      },
    })
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const [address, setAddress] = createSignal(rev1)
    const [comments, setComments] = createSignal<readonly { workerId: string, comment: typeof commentRev1 }[]>([])
    const fakeStore = {
      draftsForArtifact: (workerId: string, artifactId: string, revisionId?: string) => (
        workerId === 'worker-same-md' && artifactId === 'art-same-md' && revisionId === 'rev-1'
          ? comments()
          : []
      ),
      addComment: vi.fn(),
      reportOverlayAnchors,
      clearOverlayAnchors,
    } as unknown as DraftCommentsStore

    try {
      const view = render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={fakeStore}>
            <ArtifactTabView
              workerId="worker-same-md"
              workspaceId="workspace"
              address={address()}
              visible
              onRevision={vi.fn()}
            />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))
      await screen.findByRole('heading', { name: 'Identical Spec' })
      await settleWorkerReplies()

      // Switch to rev-2 then reload rev-1 with identical Markdown text, and resize across the compact breakpoint (640px).
      setAddress(rev2)
      await settleWorkerReplies()
      setAddress(create(ArtifactAddressSchema, {
        ref: { artifactId: 'art-same-md', revisionId: 'rev-1' },
        source: { reference: { case: 'tabId', value: 'viewer-same-md-reload' } },
      }))
      await settleWorkerReplies()

      const pane = view.getByRole('region', { name: 'Identical Spec' })
      await stubElementBoxAndResize(pane, { width: 800 })
      setComments([{ workerId: 'worker-same-md', comment: commentRev1 }])
      await waitFor(() => {
        const last = reportOverlayAnchors.mock.calls.at(-1)?.[1] as ReadonlyMap<string, boolean> | undefined
        expect(last?.get('c-same-md-1')).toBe(true)
      })

      // Crossing the compact breakpoint recomputes viewOptions() without changing the active view mode;
      // markdownApplied must remain true so FloatingCommentOverlay does not clear anchor states.
      clearOverlayAnchors.mockClear()
      reportOverlayAnchors.mockClear()
      await stubElementBoxAndResize(pane, { width: 500 })
      await settleWorkerReplies()
      expect(clearOverlayAnchors).not.toHaveBeenCalled()
      await stubElementBoxAndResize(pane, { width: 800 })
      await settleWorkerReplies()
      expect(clearOverlayAnchors).not.toHaveBeenCalled()
      view.unmount()
    }
    finally {
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('opens an exact historical revision v1 without redirecting to latest v3', async () => {
    const v1Address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'runbook', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'runbook-tab' } },
    })
    const v1Bytes = new TextEncoder().encode('# Reconnect Runbook v1\n\nretryDelay = 200ms\n')
    const getSpy = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: v1Address.ref,
          title: 'Reconnect Runbook',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(v1Bytes.length),
        },
        source: v1Address.source,
      },
      totalSize: BigInt(v1Bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: v1Bytes,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: 'runbook', revisionId: 'rev-3' },
            title: 'Reconnect Runbook',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 3n,
          }),
        },
        {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: 'runbook', revisionId: 'rev-2' },
            title: 'Reconnect Runbook',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 2n,
          }),
        },
        {
          revision: create(ArtifactRevisionSchema, {
            ref: { artifactId: 'runbook', revisionId: 'rev-1' },
            title: 'Reconnect Runbook',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
          }),
        },
      ],
    }))
    const onRevision = vi.fn()
    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={v1Address}
        visible
        onRevision={onRevision}
      />
    ))

    await screen.findByRole('heading', { name: 'Reconnect Runbook v1' })
    await settle()
    expect(getSpy).toHaveBeenCalledWith('worker', expect.objectContaining({
      address: expect.objectContaining({
        ref: expect.objectContaining({ artifactId: 'runbook', revisionId: 'rev-1' }),
      }),
    }), expect.anything())
    expect(onRevision).not.toHaveBeenCalled()
    expect(document.querySelector('[data-artifact-revision="rev-1"]')).not.toBeNull()
  })

  it('renders UTF-8 text ARTIFACT_KIND_BINARY artifacts in Preview and Source and highlights matches via Find', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'utf8-bin', revisionId: 'bin-1' },
      source: { reference: { case: 'tabId', value: 'bin-tab' } },
    })
    const bytes = new TextEncoder().encode('retryDelay = 200ms\nretryDelayMax = 5000ms\nRETRY_MODE = active\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'config.env',
          kind: ArtifactKind.BINARY,
          mediaType: 'application/octet-stream',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))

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

    try {
      const { getByTestId } = render(() => (
        <ArtifactTabView
          workerId="worker"
          workspaceId="workspace"
          address={address}
          visible
          onRevision={vi.fn()}
        />
      ))

      expect(await screen.findByText(/retryDelay = 200ms/)).toBeVisible()
      // UTF-8 BINARY exposes Source view pill.
      expect(screen.getByRole('radio', { name: 'Source' })).toBeInTheDocument()

      // Open Find via header Find button and confirm it mounts at the top of the stage (before content).
      fireEvent.click(getByTestId('artifact-find-trigger'))
      const findBar = getByTestId('artifact-find-bar')
      const contentEl = getByTestId('artifact-tab-content')
      expect(Boolean(findBar.compareDocumentPosition(contentEl) & Node.DOCUMENT_POSITION_FOLLOWING)).toBe(true)

      fireEvent.input(getByTestId('artifact-find-input'), { target: { value: 'retryDelay' } })
      await waitFor(() => {
        expect(getByTestId('artifact-find-count').textContent).toBe('1 / 2')
      })

      // Whole-word toggle narrows to exact 'retryDelay' (excluding 'retryDelayMax').
      fireEvent.click(getByTestId('artifact-find-word'))
      await waitFor(() => {
        expect(getByTestId('artifact-find-count').textContent).toBe('1 / 1')
      })

      // Regex toggle matches uppercase RETRY_MODE.
      fireEvent.click(getByTestId('artifact-find-word'))
      fireEvent.click(getByTestId('artifact-find-regex'))
      fireEvent.input(getByTestId('artifact-find-input'), { target: { value: 'RETRY_[A-Z]+' } })
      await waitFor(() => {
        expect(getByTestId('artifact-find-count').textContent).toBe('1 / 1')
      })

      // Switching to Source view keeps Find working cleanly.
      fireEvent.click(screen.getByRole('radio', { name: 'Source' }))
      await waitFor(() => {
        expect(getByTestId('artifact-find-count').textContent).toBe('1 / 1')
      })
    }
    finally {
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

  it('uses a stable per-pane ownerId so split panes do not collide and revision switches do not leak highlights', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'shared-art', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'split-a' } },
    })
    const rev2 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'shared-art', revisionId: 'rev-2' },
      source: { reference: { case: 'tabId', value: 'split-a' } },
    })
    const bytesV1 = new TextEncoder().encode('# Doc\n\nneedle alpha\n')
    const bytesV2 = new TextEncoder().encode('# Doc\n\nother content\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_w, req) => {
      const isV2 = req.address?.ref?.revisionId === 'rev-2'
      const bytes = isV2 ? bytesV2 : bytesV1
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: req.address?.ref,
            title: 'Shared Doc',
            kind: ArtifactKind.MARKDOWN,
            mediaType: 'text/markdown',
            ordinal: isV2 ? 2n : 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: req.address?.source,
        },
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
        chunk: bytes,
      })
    })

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

    try {
      const [paneAAddr, setPaneAAddr] = createSignal(rev1)
      const viewA = render(() => (
        <ArtifactTabView
          workerId="worker"
          workspaceId="workspace"
          address={paneAAddr()}
          visible
          searchQuery="needle"
          onRevision={vi.fn()}
        />
      ))
      const viewB = render(() => (
        <ArtifactTabView
          workerId="worker"
          workspaceId="workspace"
          address={rev1}
          visible
          searchQuery="needle"
          onRevision={vi.fn()}
        />
      ))

      // Both split panes highlight 'needle' independently (2 total ranges in registry).
      await settleWorkerReplies()
      await waitFor(() => {
        expect(registry.get('leapmux-search')?.ranges).toHaveLength(2)
      })

      // Unmounting pane B must preserve pane A's highlight (would be 0 if ownerIds collided!).
      viewB.unmount()
      expect(registry.get('leapmux-search')?.ranges).toHaveLength(1)

      // Switching pane A from rev-1 to rev-2 (which does not contain 'needle') must clear rev-1's highlight without leaking it.
      setPaneAAddr(rev2)
      await settleWorkerReplies()
      await waitFor(() => {
        expect(registry.has('leapmux-search')).toBe(false)
      })

      viewA.unmount()
    }
    finally {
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

  it('consumes searchQueryNonce once so reopening the artifact does not re-open Find', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'consume-art', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'tab-consume' } },
    })
    const bytes = new TextEncoder().encode('# Doc\n\nneedle alpha\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: rev1.ref,
          title: 'Consume Doc',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: rev1.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))

    let currentPending: { query: string, nonce: number } | undefined = {
      query: 'needle',
      nonce: 3,
    }
    const [pending, setPending] = createSignal<{ query: string, nonce: number } | undefined>(currentPending)
    const onConsumed = vi.fn((nonce: number) => {
      if (currentPending?.nonce === nonce) {
        currentPending = undefined
        setPending(undefined)
      }
    })

    const firstView = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={rev1}
        visible
        searchQuery={pending()?.query}
        searchQueryNonce={pending()?.nonce}
        onSearchQueryConsumed={onConsumed}
        onRevision={vi.fn()}
      />
    ))

    await settleWorkerReplies()
    expect(firstView.getByTestId('artifact-find-bar')).toBeInTheDocument()
    expect((firstView.getByTestId('artifact-find-input') as HTMLInputElement).value).toBe('needle')
    expect(onConsumed).toHaveBeenCalledExactlyOnceWith(3)
    expect(currentPending).toBeUndefined()

    // Reopening the artifact after consumption must not re-open Find with the stale query.
    firstView.unmount()
    const reopenedView = render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={rev1}
        visible
        searchQuery={pending()?.query}
        searchQueryNonce={pending()?.nonce}
        onSearchQueryConsumed={onConsumed}
        onRevision={vi.fn()}
      />
    ))

    await settleWorkerReplies()
    expect(reopenedView.queryByTestId('artifact-find-bar')).toBeNull()
    reopenedView.unmount()
  })

  it('closes the Find bar on Escape after focus moves to the Source view toggle', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'esc-art', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'tab-esc' } },
    })
    const bytes = new TextEncoder().encode('# Doc\n\nneedle alpha\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: rev1.ref,
          title: 'Escape Doc',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: rev1.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={rev1}
        visible
        searchQuery="needle"
        onRevision={vi.fn()}
      />
    ))

    await settleWorkerReplies()
    expect(screen.getByTestId('artifact-find-bar')).toBeInTheDocument()

    const sourceRadio = screen.getByRole('radio', { name: 'Source' })
    fireEvent.click(sourceRadio)
    fireEvent.keyDown(sourceRadio, { key: 'Escape' })
    expect(screen.queryByTestId('artifact-find-bar')).toBeNull()
  })

  it('keeps history scroll restore and PaneFindBar jumps from racing or overwriting each other', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'race-art', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'tab-race' } },
    })
    const bytes = new TextEncoder().encode('# Top\n\nneedle one\n\nneedle two\n')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: rev1.ref,
          title: 'Race Doc',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: rev1.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))

    let scrollHandle: import('./ArtifactTabView').ArtifactScrollHandle | undefined
    const [visible, setVisible] = createSignal(true)
    const [searchQuery, setSearchQuery] = createSignal<string | undefined>('needle')
    const [searchNonce, setSearchNonce] = createSignal<number | undefined>(1)
    const scrollIntoViewMock = vi.fn()
    const origScrollIntoView = Element.prototype.scrollIntoView
    Element.prototype.scrollIntoView = scrollIntoViewMock

    try {
      render(() => (
        <ArtifactTabView
          workerId="worker"
          workspaceId="workspace"
          address={rev1}
          visible={visible()}
          searchQuery={searchQuery()}
          searchQueryNonce={searchNonce()}
          onRegisterScrollHandle={(h) => { scrollHandle = h }}
          onRevision={vi.fn()}
        />
      ))

      await settleWorkerReplies()
      const content = screen.getByTestId('artifact-tab-content')
      await waitFor(() => expect(screen.getByTestId('artifact-find-count')).toHaveTextContent('1 / 2'))
      expect(scrollHandle).toBeDefined()

      // 1. History restoreScroll sets scrollTop and suppresses passive Find scrollIntoView.
      scrollIntoViewMock.mockClear()
      scrollHandle!.restoreScroll({ revisionId: 'rev-1', scrollTop: 180 })
      await waitFor(() => expect(content.scrollTop).toBe(180))
      await new Promise(resolve => requestAnimationFrame(resolve))
      expect(scrollIntoViewMock).not.toHaveBeenCalled()

      // 2. Explicit Find Next jump cancels any queued pendingScrollRestore (tested while hidden -> revealed).
      setVisible(false)
      scrollHandle!.restoreScroll({ revisionId: 'rev-1', scrollTop: 320 })
      setSearchQuery('two')
      setSearchNonce(2)
      setVisible(true)
      await waitFor(() => expect(screen.getByTestId('artifact-find-count')).toHaveTextContent('1 / 1'))
      // Queued pendingScrollRestore(320) was cancelled by the incoming searchQuery, so scrollTop must not jump to 320.
      expect(content.scrollTop).not.toBe(320)
    }
    finally {
      Element.prototype.scrollIntoView = origScrollIntoView
    }
  })

  it('renders PaneFindBar outside the reader stage above MarkdownToc so TOC cannot overlap it', async () => {
    const rev1 = create(ArtifactAddressSchema, {
      ref: { artifactId: 'toc-art', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'tab-toc' } },
    })
    const markdown = [
      '# Overview',
      '',
      'needle first',
      '',
      '## Architecture',
      '',
      'Details about architecture.',
      '',
      '## Tuning Checklist',
      '',
      'needle second',
    ].join('\n')
    const bytes = new TextEncoder().encode(markdown)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: rev1.ref,
          title: 'TOC Overlap Doc',
          kind: ArtifactKind.MARKDOWN,
          mediaType: 'text/markdown',
          ordinal: 1n,
          sourceSize: BigInt(bytes.length),
        },
        source: rev1.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker"
        workspaceId="workspace"
        address={rev1}
        visible
        searchQuery="needle"
        onRevision={vi.fn()}
      />
    ))

    await settleWorkerReplies()
    const findBar = screen.getByTestId('artifact-find-bar')
    const readerBody = screen.getByTestId('artifact-tab-content')
    const readerStage = readerBody.parentElement
    expect(readerStage).not.toBeNull()
    // Find bar must be a preceding sibling of the reader stage, never inside it where MarkdownToc floats.
    expect(readerStage!.contains(findBar)).toBe(false)
    expect(findBar.nextElementSibling).toBe(readerStage)
  })

  it('marks computer provenance on the reader region and omits origin kind on plain revisions', async () => {
    const imgBytes = new Uint8Array(pngBytes(20, 10))
    const compAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'comp-snap', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'comp-viewer' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: compAddress.ref,
          title: 'Computer Frame',
          kind: ArtifactKind.IMAGE,
          mediaType: 'image/png',
          ordinal: 1n,
          sourceSize: BigInt(imgBytes.length),
          provenance: {
            source: {
              case: 'computer',
              value: {
                captureKind: ArtifactComputerCaptureKind.RECORDING_FRAME,
                displayId: 'fake-1',
                appName: 'Demo',
              },
            },
          },
        },
        source: compAddress.source,
      },
      chunk: imgBytes,
      totalSize: BigInt(imgBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [],
    }))

    const first = render(() => (
      <ArtifactTabView
        workerId="worker-comp-prov"
        workspaceId="workspace"
        address={compAddress}
        visible
        onRevision={vi.fn()}
      />
    ))
    const compRegion = await screen.findByRole('region', { name: 'Computer Frame' })
    expect(compRegion).toHaveAttribute('data-artifact-origin-kind', 'computer')
    expect(compRegion).not.toHaveAttribute('data-artifact-origin-url')
    first.unmount()

    const plainAddress = create(ArtifactAddressSchema, {
      ref: { artifactId: 'plain-snap', revisionId: 'rev-1' },
      source: { reference: { case: 'tabId', value: 'plain-viewer' } },
    })
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValueOnce(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: plainAddress.ref,
          title: 'Plain Image',
          kind: ArtifactKind.IMAGE,
          mediaType: 'image/png',
          ordinal: 1n,
          sourceSize: BigInt(imgBytes.length),
        },
        source: plainAddress.source,
      },
      chunk: imgBytes,
      totalSize: BigInt(imgBytes.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactTabView
        workerId="worker-comp-prov"
        workspaceId="workspace"
        address={plainAddress}
        visible
        onRevision={vi.fn()}
      />
    ))
    const plainRegion = await screen.findByRole('region', { name: 'Plain Image' })
    expect(plainRegion).not.toHaveAttribute('data-artifact-origin-kind')
  })
})
