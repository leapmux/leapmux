import type { MockInstance } from 'vitest'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { ArtifactGroupPublicationLeaf, ArtifactGroupPublicationRow } from '~/components/chat/model/artifactGroupPublication'
import type { GetArtifactRequest } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactKind, ArtifactRepresentation, GetArtifactGroupArchiveResponseSchema, GetArtifactGroupTreeResponseSchema, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import * as fileDownload from '~/lib/fileDownload'
import { deferred } from '~/test-support/async'
import { installControllableIntersectionObserver, removeControllableIntersectionObserver, revealObservedElements } from '~/test-support/intersectionObserverStub'
import { clearArtifactBodyCache } from './artifactData'
import { ArtifactGroupInline } from './ArtifactGroupInline'
import { invalidateArtifactHistory } from './artifactHistory'

function media(index: number): ArtifactGroupPublicationLeaf {
  return {
    isGroup: false,
    relativePath: `desktop/step-${index}.png`,
    title: `Step ${index}`,
    artifactKind: ArtifactKind.IMAGE,
    artifactId: `image-${index}`,
    revisionId: `image-${index}-r1`,
    ordinal: 1,
  }
}

const publication: ArtifactGroupPublicationRow = {
  kind: 'artifactGroupPublication',
  groupId: 'g1',
  title: 'Checkout Flow Verification',
  summary: 'Post-fix audit.',
  itemCount: 8,
  subgroupCount: 2,
  totalSize: 2_516_582,
  kindCounts: [{ kind: ArtifactKind.MARKDOWN, count: 1 }, { kind: ArtifactKind.IMAGE, count: 6 }, { kind: ArtifactKind.CSV, count: 1 }],
  previewItems: [
    { isGroup: false, relativePath: 'summary.md', title: 'Summary', artifactKind: ArtifactKind.MARKDOWN, artifactId: 'summary', revisionId: 'summary-r1', ordinal: 1 },
    { isGroup: false, relativePath: 'timings.csv', title: 'timings.csv', artifactKind: ArtifactKind.CSV, artifactId: 'timings', revisionId: 'timings-r3', ordinal: 3 },
    { isGroup: true, relativePath: 'desktop', title: 'Desktop', groupId: 'g-desktop', itemCount: 4 },
    { isGroup: true, relativePath: 'mobile', title: 'mobile', groupId: 'g-mobile', itemCount: 2 },
  ],
  mediaPreviews: [1, 2, 3, 4, 5].map(media),
}

const png = new Uint8Array([0x89, 0x50, 0x4E, 0x47])

function thumbnailReply(request: GetArtifactRequest) {
  return create(GetArtifactResponseSchema, {
    view: {
      revision: { ref: request.address!.ref!, kind: ArtifactKind.IMAGE, ordinal: 1n, sourceSize: 9000n, mediaType: 'image/webp' },
      source: request.address!.source!,
    },
    representation: ArtifactRepresentation.THUMBNAIL,
    totalSize: BigInt(png.length),
    chunk: png,
    mediaType: 'image/png',
  })
}

function subgroupReply(groupId: string, nodes: object[]) {
  return create(GetArtifactGroupTreeResponseSchema, { group: { groupId, itemCount: nodes.length }, nodes })
}

function leafNode(relativePath: string, messageId = 'message-1') {
  return {
    relativePath,
    entry: {
      case: 'artifact' as const,
      value: {
        latest: {
          revision: { ref: { artifactId: 'nested', revisionId: 'nested-r2' }, title: 'Cart', kind: ArtifactKind.IMAGE, ordinal: 2n },
          source: { reference: { case: 'groupMessageId' as const, value: messageId } },
        },
      },
    },
  }
}

function context(overrides: Partial<ArtifactInlineContext> = {}): ArtifactInlineContext {
  return {
    workerId: 'worker-1',
    workspaceId: 'workspace-1',
    messageId: 'message-1',
    messageSeq: 1n,
    lookup: () => undefined,
    failed: () => false,
    retry: vi.fn(),
    visible: () => true,
    open: vi.fn(),
    openAsChild: vi.fn(),
    openGroup: vi.fn(),
    openGroupAsChild: vi.fn(),
    ...overrides,
  }
}

function renderCard(options: {
  publication?: Partial<ArtifactGroupPublicationRow>
  context?: ArtifactInlineContext | undefined
  measure?: boolean
  expanded?: boolean
  openSubgroups?: string[]
} = {}) {
  const [expanded, setExpanded] = createSignal(options.expanded ?? false)
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set(options.openSubgroups))
  const host = 'context' in options
    ? options.context
    : context()
  const view = render(() => (
    <ArtifactGroupInline
      publication={{ ...publication, ...options.publication }}
      context={host}
      measure={options.measure}
      expanded={expanded()}
      onToggleExpanded={() => setExpanded(value => !value)}
      openSubgroups={open()}
      onToggleSubgroup={groupId => setOpen(current => new Set(current.has(groupId)
        ? [...current].filter(id => id !== groupId)
        : [...current, groupId]))}
    />
  ))
  return { ...view, host }
}

function groupAddress(groupId: string) {
  return expect.objectContaining({
    ref: expect.objectContaining({ groupId }),
    source: expect.objectContaining({ reference: { case: 'messageId', value: 'message-1' } }),
  })
}

const strip = () => screen.getByRole('list', { name: 'Image previews' })
const contents = () => screen.getByRole('list', { name: `Contents of ${publication.title}` })

let getArtifact: MockInstance<typeof workerArtifact.getArtifact>
let getTree: MockInstance<typeof workerArtifact.getArtifactGroupTree>

beforeEach(() => {
  getArtifact = vi.spyOn(workerArtifact, 'getArtifact').mockImplementation((_, request) => Promise.resolve(thumbnailReply(request as GetArtifactRequest)))
  getTree = vi.spyOn(workerArtifact, 'getArtifactGroupTree').mockRejectedValue(new Error('unexpected call'))
  vi.stubGlobal('URL', Object.assign(URL, { createObjectURL: vi.fn(() => 'blob:thumbnail'), revokeObjectURL: vi.fn() }))
})

afterEach(() => {
  clearArtifactBodyCache()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('ArtifactGroupInline', () => {
  it('shows the counts, the kinds and the summary of the group', () => {
    renderCard()
    expect(screen.getByRole('heading', { name: 'Checkout Flow Verification 8 items · 2 subgroups' })).toBeInTheDocument()
    expect(screen.getByText('6 Images · 1 Markdown · 1 CSV · 2.4 MiB')).toBeInTheDocument()
    expect(screen.getByText('Post-fix audit.')).toBeInTheDocument()
  })

  it('opens the group without a selection, in a tab or as a child tab', () => {
    const { host } = renderCard()
    fireEvent.click(screen.getByRole('button', { name: 'Open in Tab' }))
    expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g1'), undefined)
    fireEvent.click(screen.getByRole('button', { name: 'Open as Child Tab…' }))
    expect(host!.openGroupAsChild).toHaveBeenCalledWith(groupAddress('g1'), publication.title)
  })

  it('offers no child tab in an archived workspace', () => {
    renderCard({ context: context({ workspaceArchived: true }) })
    expect(screen.queryByRole('button', { name: 'Open as Child Tab…' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Open in Tab' })).toBeInTheDocument()
  })

  describe('thumbnails', () => {
    it('loads a thumbnail only near the viewport, with the source of the message', async () => {
      installControllableIntersectionObserver()
      try {
        renderCard()
        expect(getArtifact).not.toHaveBeenCalled()
        revealObservedElements()
        await waitFor(() => expect(strip().querySelectorAll('img')).toHaveLength(4))
        expect(getArtifact).toHaveBeenCalledTimes(4)
        expect(getArtifact.mock.calls[0]![1]).toMatchObject({
          representation: ArtifactRepresentation.THUMBNAIL,
          address: { ref: { artifactId: 'image-1' }, source: { reference: { case: 'messageId', value: 'message-1' } } },
        })
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })

    it('opens the clicked image, and the gallery from "+N more"', () => {
      const { host } = renderCard()
      const tiles = within(strip()).getAllByRole('button')
      expect(tiles).toHaveLength(5)
      fireEvent.click(within(strip()).getByRole('button', { name: 'Open step-2.png' }))
      expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g1'), { artifactId: 'image-2', revisionId: 'image-2-r1', relativePath: 'desktop/step-2.png' })
      fireEvent.click(tiles[4]!)
      expect(tiles[4]).toHaveTextContent('+2 more')
      expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g1'), undefined)
    })

    it('shows five images without an overflow tile when they are all', () => {
      renderCard({ publication: { kindCounts: [{ kind: ArtifactKind.IMAGE, count: 4 }, { kind: ArtifactKind.SVG, count: 1 }] } })
      expect(within(strip()).getAllByRole('button')).toHaveLength(5)
      expect(strip()).not.toHaveTextContent('more')
    })

    it('leaves the row out when the group has no image', () => {
      renderCard({ publication: { kindCounts: [{ kind: ArtifactKind.CSV, count: 1 }], mediaPreviews: [] } })
      expect(screen.queryByRole('list', { name: 'Image previews' })).not.toBeInTheDocument()
      expect(screen.queryByText('Click thumbnail to open image')).not.toBeInTheDocument()
    })

    it('keeps the icon when the Worker has no thumbnail', async () => {
      getArtifact.mockRejectedValue(new Error('no thumbnail'))
      installControllableIntersectionObserver()
      try {
        renderCard()
        revealObservedElements()
        await waitFor(() => expect(getArtifact).toHaveBeenCalledTimes(4))
        expect(strip().querySelectorAll('img')).toHaveLength(0)
        expect(strip().querySelectorAll('svg')).toHaveLength(4)
      }
      finally {
        removeControllableIntersectionObserver()
      }
    })
  })

  describe('contents', () => {
    it('opens a listed artifact with the source of the message', () => {
      const { host } = renderCard()
      const toggle = screen.getByRole('button', { name: 'View Contents (8)' })
      expect(toggle).toHaveAttribute('aria-expanded', 'false')
      fireEvent.click(toggle)
      expect(screen.getByRole('button', { name: 'Hide Contents (8)' })).toHaveAttribute('aria-expanded', 'true')
      const row = within(contents()).getByRole('button', { name: /timings\.csv/ })
      expect(row).toHaveTextContent('CSV · v3')
      fireEvent.click(row)
      const address = { ref: { artifactId: 'timings', revisionId: 'timings-r3' }, source: { reference: { case: 'messageId', value: 'message-1' } } }
      expect(vi.mocked(host!.open!).mock.lastCall?.[0]).toMatchObject(address)
      fireEvent.click(within(contents()).getAllByRole('button', { name: 'Open in Tab' })[1]!)
      expect(host!.open).toHaveBeenCalledTimes(2)
      expect(vi.mocked(host!.open!).mock.lastCall?.[0]).toMatchObject(address)
      expect(getTree).not.toHaveBeenCalled()
    })

    it('loads a subgroup in place, and opens its artifact through the group', async () => {
      getTree.mockImplementation((_, request) => Promise.resolve(subgroupReply(request.address!.ref!.groupId!, [
        leafNode('desktop/step-1-cart.png'),
        { relativePath: 'desktop/deep', entry: { case: 'group', value: { groupId: 'g-deep', title: 'deep', itemCount: 1 } } },
      ])))
      const { host } = renderCard({ expanded: true })
      const folder = within(contents()).getByRole('button', { name: /desktop/ })
      expect(folder).toHaveAttribute('aria-expanded', 'false')
      fireEvent.click(folder)
      expect(folder).toHaveAttribute('aria-expanded', 'true')
      const nested = await within(contents()).findByRole('button', { name: /step-1-cart\.png/ })
      expect(nested).toHaveTextContent('Image · v2')
      expect(getTree).toHaveBeenCalledOnce()
      expect(getTree.mock.calls[0]![1]).toMatchObject({ maxDepth: 1, address: { ref: { groupId: 'g-desktop' }, source: { reference: { case: 'messageId', value: 'message-1' } } } })
      expect(host!.openGroup).not.toHaveBeenCalled()

      fireEvent.click(nested)
      expect(vi.mocked(host!.open!).mock.lastCall?.[0]).toMatchObject({ ref: { artifactId: 'nested' }, source: { reference: { case: 'groupMessageId', value: 'message-1' } } })
      expect(within(contents()).getByRole('button', { name: /^deep/ })).toHaveAttribute('aria-expanded', 'false')

      fireEvent.click(within(contents()).getAllByRole('button', { name: 'Open Group in Tab' })[0]!)
      expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g-desktop'), undefined)
      fireEvent.click(folder)
      expect(within(contents()).queryByRole('button', { name: /step-1-cart\.png/ })).not.toBeInTheDocument()
    })

    it('offers a retry when a subgroup does not load', async () => {
      getTree.mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce(subgroupReply('g-mobile', [leafNode('mobile/menu.png')]))
      renderCard({ expanded: true, openSubgroups: ['g-mobile'], context: context({ messageId: 'message-retry' }) })
      fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
      expect(await within(contents()).findByRole('button', { name: /menu\.png/ })).toBeInTheDocument()
    })

    it('leads to the tab when the card lists only a part of the group', () => {
      const { host } = renderCard({ expanded: true, publication: { itemCount: 9 } })
      fireEvent.click(screen.getByRole('button', { name: 'Show All in Tab' }))
      expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g1'), undefined)
    })

    it('has no such link when the card lists the whole group', () => {
      renderCard({ expanded: true })
      expect(screen.queryByRole('button', { name: 'Show All in Tab' })).not.toBeInTheDocument()
    })

    it('shows "Show All in Tab" when previewTruncated is true even if item counts match', () => {
      const { host } = renderCard({ expanded: true, publication: { previewTruncated: true } })
      fireEvent.click(screen.getByRole('button', { name: 'Show All in Tab' }))
      expect(host!.openGroup).toHaveBeenLastCalledWith(groupAddress('g1'), undefined)
    })

    it('reuses cached subgroup children across collapse/expand until history invalidates', async () => {
      getTree.mockImplementation((_, request) => Promise.resolve(subgroupReply(request.address!.ref!.groupId!, [
        leafNode('desktop/step-1-cart.png'),
      ])))
      renderCard({ expanded: true, context: context({ messageId: 'message-cache-reuse' }) })
      const folder = within(contents()).getByRole('button', { name: /desktop/ })
      fireEvent.click(folder)
      expect(await within(contents()).findByRole('button', { name: /step-1-cart\.png/ })).toBeInTheDocument()
      expect(getTree).toHaveBeenCalledTimes(1)

      // Collapse and expand again: cached children render without another RPC.
      fireEvent.click(folder)
      fireEvent.click(folder)
      expect(await within(contents()).findByRole('button', { name: /step-1-cart\.png/ })).toBeInTheDocument()
      expect(getTree).toHaveBeenCalledTimes(1)

      // Live invalidation clears the cached subtree so re-expanding fetches again.
      invalidateArtifactHistory('worker-1', { groupId: 'g1' })
      fireEvent.click(folder)
      fireEvent.click(folder)
      await waitFor(() => expect(getTree).toHaveBeenCalledTimes(2))
    })
  })

  describe('archive', () => {
    const zip = new Uint8Array([1, 2, 3, 4, 5])
    const chunk = (offset: number, end: number, archiveEtag: string) => create(GetArtifactGroupArchiveResponseSchema, {
      fileName: 'checkout.zip',
      totalSize: BigInt(zip.length),
      chunk: zip.slice(offset, end),
      archiveEtag,
    })
    const changed = () => new ChannelError('rpc', 'changed', { code: Code.Aborted })

    it('downloads the archive in chunks', async () => {
      const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
      const archive = vi.spyOn(workerArtifact, 'getArtifactGroupArchive')
        .mockResolvedValueOnce(chunk(0, 3, 'e1'))
        .mockResolvedValueOnce(chunk(3, 5, 'e1'))
      renderCard()
      fireEvent.click(screen.getByRole('button', { name: 'Download Archive' }))
      await waitFor(() => expect(save).toHaveBeenCalledWith(zip, 'checkout.zip', 'application/zip', 'dialog'))
      expect(archive.mock.calls.map(call => [call[1].offset, call[1].expectedArchiveEtag])).toEqual([[0n, ''], [3n, 'e1']])
    })

    it('starts again once when the group changes, and then reports it', async () => {
      const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
      const archive = vi.spyOn(workerArtifact, 'getArtifactGroupArchive')
        .mockResolvedValueOnce(chunk(0, 3, 'e1'))
        .mockRejectedValueOnce(changed())
        .mockResolvedValueOnce(chunk(0, 5, 'e2'))
      renderCard()
      const button = screen.getByRole('button', { name: 'Download Archive' })
      fireEvent.click(button)
      await waitFor(() => expect(save).toHaveBeenCalledOnce())
      expect(archive.mock.calls[2]![1]).toMatchObject({ offset: 0n, expectedArchiveEtag: '' })

      archive.mockRejectedValue(changed())
      fireEvent.click(screen.getByRole('button', { name: 'Download Archive' }))
      expect(await screen.findByText('Artifact group changed during download; try again.')).toBeInTheDocument()
      expect(archive).toHaveBeenCalledTimes(5)
      expect(save).toHaveBeenCalledOnce()
    })

    it('reports another failure without a second attempt', async () => {
      const archive = vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockRejectedValue(new Error('offline'))
      renderCard()
      fireEvent.click(screen.getByRole('button', { name: 'Download Archive' }))
      expect(await screen.findByText('The archive download failed. Try again.')).toBeInTheDocument()
      expect(archive).toHaveBeenCalledOnce()
    })

    it('stops when the card unmounts', async () => {
      const pending = deferred<ReturnType<typeof chunk>>()
      const save = vi.spyOn(fileDownload, 'saveBytesFile').mockResolvedValue(undefined as never)
      const archive = vi.spyOn(workerArtifact, 'getArtifactGroupArchive').mockReturnValue(pending.promise)
      const { unmount } = renderCard()
      fireEvent.click(screen.getByRole('button', { name: 'Download Archive' }))
      unmount()
      expect(archive.mock.calls[0]![2]?.signal?.aborted).toBe(true)
      pending.resolve(chunk(0, 5, 'e1'))
      await Promise.resolve()
      expect(save).not.toHaveBeenCalled()
    })
  })

  it('draws the same parts for a measurement, without a request and without a control', () => {
    renderCard({ measure: true, expanded: true, openSubgroups: ['g-desktop'] })
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(strip().children).toHaveLength(5)
    expect(contents()).toHaveTextContent('timings.csv')
    expect(screen.getByText('Hide Contents (8)')).toBeInTheDocument()
    expect(getArtifact).not.toHaveBeenCalled()
    expect(getTree).not.toHaveBeenCalled()
  })

  it('draws no control without a host', () => {
    renderCard({ context: undefined, expanded: true })
    expect(within(contents()).queryByRole('button')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
    expect(getArtifact).not.toHaveBeenCalled()
  })
})
