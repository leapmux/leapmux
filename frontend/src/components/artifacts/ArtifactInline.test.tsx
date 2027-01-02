import type { ArtifactPublicationRow } from '~/components/chat/model/artifactPublication'
import type { GetArtifactResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import { create, toBinary } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { loadChartRuntime } from '~/components/charts/chartRuntime'
import { createMarkdownLocalLinkContext, MarkdownLocalLinkProvider } from '~/components/chat/markdownLocalLinks'
import { stubElementBoxAndResize } from '~/components/chat/markdownToc/markdownToc.test-support'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { ArtifactKind, ArtifactRepresentation, ArtifactTableDataSchema, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { deferred } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { chars, pngBytes, u32be } from '~/test-support/imageBytes'
import { flushAnimationFrames, parseTransform } from '~/test-support/panZoom'
import { stubBoundingRect } from '~/test-support/pointer'
import { installControllableResizeObserver, triggerResizeObserverForSync, triggerResizeObservers } from '~/test-support/resizeObserverStub'
import { clearArtifactBodyCache } from './artifactData'
import { ArtifactInline } from './ArtifactInline'
import { artifactCardBody, artifactPanZoomInline } from './artifacts.css'

const publication: ArtifactPublicationRow = {
  kind: 'artifactPublication',
  artifactId: 'artifact-1',
  revisionId: 'revision-1',
  ordinal: 2,
  artifactKind: ArtifactKind.CSV,
  title: 'Queue timings',
  summary: 'Metrics table',
  inline: true,
  mediaType: 'text/csv',
  fileName: 'queue.csv',
  sourceSize: 42,
}

function makeTableBytes(label: string, value: string) {
  return toBinary(ArtifactTableDataSchema, create(ArtifactTableDataSchema, {
    title: 'Data',
    columns: ['Metric'],
    rows: [
      {
        id: 'row-1',
        cells: [`${label} ${value}`],
      },
    ],
  }))
}

beforeAll(async () => {
  // The stand-in for the Mermaid worker loads its module at the first diagram, which can take longer than a query waits.
  await Promise.all([loadChartRuntime(), import('~/lib/mermaidWorkerMain')])
})

afterEach(() => {
  clearArtifactBodyCache()
  setStorageAccountForTests('test-account-reset')
  setStorageAccountForTests('test-account-default')
  vi.restoreAllMocks()
})

describe('ArtifactInline', () => {
  it('renders the saved revision metadata without a request during premeasurement', () => {
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected call'))
    render(() => (
      <ArtifactInline
        publication={publication}
        measure
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      />
    ))

    expect(screen.getByRole('heading', { name: 'Queue timings v2' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open in Tab' })).not.toBeInTheDocument()
    expect(request).not.toHaveBeenCalled()
  })

  it('reserves the measured preview height after the card loses visibility', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const content = makeTableBytes('Completed', '12')
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: publication.artifactId, revisionId: publication.revisionId },
          title: publication.title,
          kind: ArtifactKind.CSV,
          ordinal: 2n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-1' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.DELIMITED_TABLE,
    }))
    const [visible, setVisible] = createSignal(true)
    const rendered = render(() => (
      <ArtifactInline
        publication={publication}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible,
        }}
      />
    ))
    try {
      expect(await screen.findByText('Completed 12')).toBeVisible()
      vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 320, 340))
      await triggerResizeObservers()
      setVisible(false)
      expect(screen.queryByText('Completed 12')).not.toBeInTheDocument()
      const card = screen.getByRole('region', { name: publication.title })
      expect(card.querySelector(':scope > div[aria-hidden="true"]')).toHaveStyle({ height: '340px' })
      expect(request).toHaveBeenCalledOnce()
    }
    finally {
      rendered.unmount()
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('opens the published version from an expanded Mermaid diagram', async () => {
    const ref = { artifactId: publication.artifactId, revisionId: publication.revisionId }
    const content = new TextEncoder().encode('graph LR\n  A --> B')
    const source = { reference: { case: 'messageId', value: 'diagram-message' } } as const
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: { ref, kind: ArtifactKind.MERMAID, ordinal: 2n, sourceSize: BigInt(content.length) },
        source,
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const open = vi.fn()
    render(() => (
      <ArtifactInline
        publication={{ ...publication, artifactKind: ArtifactKind.MERMAID, title: 'Flow', fileName: 'flow.mmd' }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'diagram-message',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
          open,
        }}
      />
    ))
    fireEvent.click(await screen.findByRole('button', { name: 'Expand Diagram' }))
    const dialog = screen.getByRole('dialog', { name: 'Mermaid diagram' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Open in Tab' }))
    expect(dialog).not.toBeInTheDocument()
    expect(open.mock.calls[0]?.[0]).toMatchObject({ ref, source })
  })

  it('opens a composed artifact from its exact source occurrence', () => {
    const open = vi.fn()
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected call'))
    render(() => (
      <ArtifactInline
        publication={{ ...publication, inline: false }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
          open,
        }}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Open in Tab' }))
    expect(open).toHaveBeenCalledWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: 'artifact-1', revisionId: 'revision-1' }),
      source: expect.objectContaining({
        reference: { case: 'messageId', value: 'message-1' },
      }),
    }))
    expect(request).not.toHaveBeenCalled()
  })

  it('opens saved HTML in Source or Preview without loading its body in the transcript', () => {
    const open = vi.fn()
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected call'))
    render(() => (
      <ArtifactInline
        publication={{ ...publication, artifactKind: ArtifactKind.HTML, inline: false }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
          open,
        }}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Source' }))
    fireEvent.click(screen.getByRole('button', { name: 'Open Interactive Preview' }))
    const address = expect.objectContaining({
      ref: expect.objectContaining({ artifactId: publication.artifactId, revisionId: publication.revisionId }),
    })
    expect(open).toHaveBeenNthCalledWith(1, address, 'source')
    expect(open).toHaveBeenNthCalledWith(2, address, 'preview')
    expect(request).not.toHaveBeenCalled()
  })

  it('renders a published markdown document as a compact card and opens it in a tab without fetching inline', () => {
    const open = vi.fn()
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected call'))
    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactKind: ArtifactKind.MARKDOWN,
          title: 'Migration plan',
          summary: 'Step-by-step rollout checklist',
          inline: false,
          mediaType: 'text/markdown',
          fileName: 'plan.md',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
          open,
        }}
      />
    ))

    expect(screen.getByRole('heading', { name: 'Migration plan v2' })).toBeInTheDocument()
    expect(screen.getByText('Step-by-step rollout checklist')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Open in Tab' }))
    expect(open).toHaveBeenCalledWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: publication.artifactId, revisionId: publication.revisionId }),
    }))
    expect(request).not.toHaveBeenCalled()
  })

  it('omits a duplicate chart heading inside an inline chart card when the chart title matches the card title', async () => {
    const content = new TextEncoder().encode(JSON.stringify({
      shape: 'ARTIFACT_CHART_SHAPE_BAR',
      title: 'Build Time by Stage',
      labels: ['Lint', 'Unit'],
      series: [
        {
          id: 's1',
          label: 'Seconds',
          values: {
            values: [4, 12],
          },
        },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'chart-1', revisionId: 'rev-1' },
          title: 'Build Time by Stage',
          kind: ArtifactKind.CHART,
          ordinal: 1n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-1' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactId: 'chart-1',
          revisionId: 'rev-1',
          ordinal: 1,
          artifactKind: ArtifactKind.CHART,
          title: 'Build Time by Stage',
          summary: 'Duration per stage',
          inline: true,
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      />
    ))

    await screen.findByRole('img', { name: 'Build Time by Stage' })
    expect(screen.getAllByText('Build Time by Stage')).toHaveLength(1)
  })

  it('keeps a distinct chart heading inside an inline chart card when it differs from the card title', async () => {
    const content = new TextEncoder().encode(JSON.stringify({
      shape: 'ARTIFACT_CHART_SHAPE_BAR',
      title: 'Stage Latency (s)',
      labels: ['Lint', 'Unit'],
      series: [
        {
          id: 's1',
          label: 'Seconds',
          values: {
            values: [4, 12],
          },
        },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'chart-2', revisionId: 'rev-1' },
          title: 'Build Time by Stage',
          kind: ArtifactKind.CHART,
          ordinal: 1n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-1' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.SOURCE,
    }))

    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactId: 'chart-2',
          revisionId: 'rev-1',
          ordinal: 1,
          artifactKind: ArtifactKind.CHART,
          title: 'Build Time by Stage',
          summary: 'Duration per stage',
          inline: true,
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      />
    ))

    await screen.findByRole('img', { name: 'Stage Latency (s)' })
    expect(screen.getByText('Stage Latency (s)')).toBeVisible()
  })

  it('preserves user summary alongside file metadata on BINARY artifact cards', () => {
    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactId: 'bin-1',
          revisionId: 'rev-1',
          artifactKind: ArtifactKind.BINARY,
          title: 'Release Archive',
          fileName: 'release.tar.gz',
          mediaType: 'application/gzip',
          sourceSize: 2048,
          summary: 'Signed Linux tarball',
          inline: false,
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-1',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      />
    ))

    expect(screen.getByText(/Signed Linux tarball · release\.tar\.gz · application\/gzip · 2\.0 KiB/u)).toBeVisible()
  })

  it('holds RenderReadiness while fetching inline body and releases once loaded', async () => {
    const pending = deferred<GetArtifactResponse>()
    vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)
    const scope = createRenderReadinessScope()
    const content = makeTableBytes('Queued', '3')

    render(() => (
      <ArtifactInline
        publication={{ ...publication, revisionId: 'rev-readiness' }}
        readiness={scope}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-readiness',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => true,
        }}
      />
    ))

    expect(scope.measurable()).toBe(false)
    pending.resolve(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: publication.artifactId, revisionId: 'rev-readiness' },
          title: publication.title,
          kind: ArtifactKind.CSV,
          ordinal: 2n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-readiness' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.DELIMITED_TABLE,
    }))

    expect(await screen.findByText('Queued 3')).toBeVisible()
    expect(scope.measurable()).toBe(true)
  })

  it('persists measured preview height and cached body across unmount/remount and premeasure', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const content = makeTableBytes('Cached', '99')
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'artifact-cache', revisionId: 'rev-cache' },
          title: publication.title,
          kind: ArtifactKind.CSV,
          ordinal: 2n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-cache' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.DELIMITED_TABLE,
    }))

    const cachedPub: ArtifactPublicationRow = {
      ...publication,
      artifactId: 'artifact-cache',
      revisionId: 'rev-cache',
    }
    const baseCtx = {
      workerId: 'worker-1',
      workspaceId: 'workspace-1',
      messageId: 'message-cache',
      messageSeq: 1n,
      lookup: () => undefined,
      failed: () => false,
      retry: vi.fn(),
      visible: () => true,
    }

    let currentWidth = 600
    const widthCtx = {
      ...baseCtx,
      contentWidthPx: () => currentWidth,
    }
    const first = render(() => <ArtifactInline publication={cachedPub} context={widthCtx} />)
    try {
      expect(await screen.findByText('Cached 99')).toBeVisible()
      vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(new DOMRect(0, 0, 320, 360))
      await triggerResizeObservers()
      first.unmount()

      // While the body is still cached, premeasure renders it synchronously at the current width with zero RPCs.
      const premeasureCached = render(() => <ArtifactInline publication={cachedPub} measure context={widthCtx} />)
      expect(screen.getByText('Cached 99')).toBeVisible()
      expect(request).toHaveBeenCalledOnce()
      premeasureCached.unmount()

      // Remounting synchronously paints from the immutable body cache with no second RPC.
      const remount = render(() => <ArtifactInline publication={cachedPub} context={widthCtx} />)
      expect(screen.getByText('Cached 99')).toBeVisible()
      expect(request).toHaveBeenCalledOnce()
      remount.unmount()

      // Once the body cache evicts the entry, premeasure reserves the persisted height ONLY for the matching width.
      clearArtifactBodyCache()
      const premeasureSameWidth = render(() => <ArtifactInline publication={cachedPub} measure context={widthCtx} />)
      const sameWidthCard = screen.getByRole('region', { name: publication.title })
      expect(sameWidthCard.querySelector(':scope > div[aria-hidden="true"]')).toHaveStyle({ height: '360px' })
      expect(request).toHaveBeenCalledOnce()
      premeasureSameWidth.unmount()

      // At a different container width, the stale 600px height must NOT be replayed.
      currentWidth = 340
      const premeasureOtherWidth = render(() => <ArtifactInline publication={cachedPub} measure context={widthCtx} />)
      const otherWidthCard = screen.getByRole('region', { name: publication.title })
      expect(otherWidthCard.querySelector(':scope > div[aria-hidden="true"]')).toBeNull()
      expect(request).toHaveBeenCalledOnce()
      premeasureOtherWidth.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('reserves deterministic inline pan-zoom stage height for IMAGE and SVG during premeasure and overscan', () => {
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockRejectedValue(new Error('unexpected call'))
    for (const kind of [ArtifactKind.IMAGE, ArtifactKind.SVG]) {
      const rendered = render(() => (
        <ArtifactInline
          publication={{
            ...publication,
            revisionId: `rev-stage-${kind}`,
            artifactKind: kind,
            inline: true,
          }}
          measure
          context={{
            workerId: 'worker-1',
            workspaceId: 'workspace-1',
            messageId: 'message-stage',
            messageSeq: 1n,
            lookup: () => undefined,
            failed: () => false,
            retry: vi.fn(),
            visible: () => false,
          }}
        />
      ))
      const card = screen.getByRole('region', { name: publication.title })
      expect(card.querySelector(`.${artifactPanZoomInline}`)).not.toBeNull()
      rendered.unmount()
    }
    expect(request).not.toHaveBeenCalled()
  })

  it('preloads inline body while mounted in overscan even when not yet intersecting the viewport', async () => {
    const content = makeTableBytes('Overscan', '7')
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'artifact-overscan', revisionId: 'rev-overscan' },
          title: publication.title,
          kind: ArtifactKind.CSV,
          ordinal: 2n,
          sourceSize: BigInt(content.length),
        },
        source: {
          reference: { case: 'messageId', value: 'message-overscan' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.DELIMITED_TABLE,
    }))

    render(() => (
      <ArtifactInline
        publication={{ ...publication, artifactId: 'artifact-overscan', revisionId: 'rev-overscan' }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-overscan',
          messageSeq: 1n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          visible: () => false,
          mounted: () => true,
        }}
      />
    ))

    expect(await screen.findByText('Overscan 7')).toBeVisible()
    expect(request).toHaveBeenCalledOnce()
  })

  it('exposes Open as Child Tab… on inline cards when openAsChild is provided and hides it when workspaceArchived', () => {
    const open = vi.fn()
    const openAsChild = vi.fn()
    const { unmount } = render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactKind: ArtifactKind.HTML,
          inline: false,
          title: 'Interactive Report',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-child',
          messageSeq: 2n,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          open,
          openAsChild,
          visible: () => true,
        }}
      />
    ))

    fireEvent.click(screen.getByRole('button', { name: 'Open as Child Tab…' }))
    expect(openAsChild).toHaveBeenCalledWith(expect.anything(), 'Interactive Report', 'preview')
    unmount()

    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactKind: ArtifactKind.HTML,
          inline: false,
          title: 'Archived Report',
        }}
        context={{
          workerId: 'worker-1',
          workspaceId: 'workspace-1',
          messageId: 'message-child-arch',
          messageSeq: 3n,
          workspaceArchived: true,
          lookup: () => undefined,
          failed: () => false,
          retry: vi.fn(),
          open,
          openAsChild,
          visible: () => true,
        }}
      />
    ))
    expect(screen.queryByRole('button', { name: 'Open as Child Tab…' })).toBeNull()
  })

  it('stamps browser origin attributes and renders the provenance chip in both live and measure modes', () => {
    const browserPub = {
      ...publication,
      inline: false,
      title: 'Settings Shot',
      provenance: {
        kind: 'browser' as const,
        captureKind: 'screenshot' as const,
        tabId: 'b-1',
        pageId: 'p1',
        sanitizedUrl: 'http://localhost:5173/settings',
        pageTitle: 'Settings',
        viewportWidth: 1280,
        viewportHeight: 800,
        elementLabel: '',
        capturedAtUnixMs: 1765110000000,
      },
    }
    const { unmount } = render(() => <ArtifactInline publication={browserPub} />)
    const card = screen.getByRole('region', { name: 'Settings Shot' })
    expect(card).toHaveAttribute('data-artifact-origin-kind', 'browser')
    expect(card).toHaveAttribute('data-artifact-origin-url', 'http://localhost:5173/settings')
    expect(screen.getByTestId('artifact-inline-browser-provenance')).toHaveTextContent('localhost:5173')
    unmount()

    render(() => <ArtifactInline publication={browserPub} measure />)
    expect(screen.getByTestId('artifact-inline-browser-provenance')).toHaveTextContent('localhost:5173')
  })

  it('shows tooltips on clipped inline titles and summaries in live mode but skips Tooltip in measure mode', () => {
    const longPub = {
      ...publication,
      inline: false,
      title: 'Very long inline artifact title that truncates in narrow transcripts',
      summary: 'Very long inline artifact summary that truncates in narrow transcripts',
    }
    const live = render(() => <ArtifactInline publication={longPub} />)
    const titleSpan = screen.getByText(longPub.title)
    const summarySpan = screen.getByText(longPub.summary)

    vi.useFakeTimers()
    try {
      stubFitting(titleSpan)
      expect(hoverForTooltip(titleSpan)).toBeNull()
      stubClipped(titleSpan)
      expect(hoverForTooltip(titleSpan)?.textContent).toBe(longPub.title)
      unhoverTooltip(titleSpan)

      stubFitting(summarySpan)
      expect(hoverForTooltip(summarySpan)).toBeNull()
      stubClipped(summarySpan)
      expect(hoverForTooltip(summarySpan)?.textContent).toBe(longPub.summary)
      unhoverTooltip(summarySpan)

      live.unmount()

      render(() => <ArtifactInline publication={longPub} measure />)
      const measuredTitle = screen.getByText(longPub.title)
      const measuredSummary = screen.getByText(longPub.summary)
      stubClipped(measuredTitle)
      expect(hoverForTooltip(measuredTitle)).toBeNull()
      stubClipped(measuredSummary)
      expect(hoverForTooltip(measuredSummary)).toBeNull()
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('preserves inline raster and SVG pan position across visibility and mount cycles', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const rasterBytes = Uint8Array.from([
      ...pngBytes(800, 600),
      8,
      6,
      0,
      0,
      0,
      0,
      0,
      0,
      0,
      ...u32be(0),
      ...chars('IDAT'),
      ...u32be(0),
      ...u32be(0),
      ...chars('IEND'),
      ...u32be(0),
    ])
    const svgBytes = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg" width="800" height="600"><rect width="800" height="600" fill="#0f766e"/></svg>')

    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const isSvg = req.address?.ref?.revisionId === 'rev-svg-pan'
      const bytes = isSvg
        ? svgBytes
        : rasterBytes
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: {
              artifactId: isSvg ? 'art-svg-pan' : 'art-img-pan',
              revisionId: isSvg ? 'rev-svg-pan' : 'rev-img-pan',
            },
            title: isSvg ? 'Inline SVG' : 'Inline Raster',
            kind: isSvg ? ArtifactKind.SVG : ArtifactKind.IMAGE,
            ordinal: 1n,
            mediaType: isSvg ? 'image/svg+xml' : 'image/png',
            sourceSize: BigInt(bytes.length),
          },
          source: { reference: { case: 'messageId', value: 'msg-pan' } },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })

    const stubViewportAndMeasure = async (container: HTMLElement) => {
      const viewport = await waitFor(() => {
        const el = container.querySelector<HTMLElement>('[tabindex="0"]')
        expect(el).not.toBeNull()
        return el!
      })
      const img = container.querySelector<HTMLImageElement>('img')
      if (img)
        fireEvent.load(img)
      stubBoundingRect(viewport, 400, 300)
      triggerResizeObserverForSync(viewport)
      await flushAnimationFrames()
      const surface = container.querySelector<HTMLElement>('[data-panzoom-surface]')!
      return { viewport, surface }
    }

    try {
      for (const kind of [ArtifactKind.IMAGE, ArtifactKind.SVG] as const) {
        const isSvg = kind === ArtifactKind.SVG
        const [visible, setVisible] = createSignal(true)
        const [mounted, setMounted] = createSignal(true)
        const rendered = render(() => (
          <ArtifactInline
            publication={{
              ...publication,
              artifactId: isSvg ? 'art-svg-pan' : 'art-img-pan',
              revisionId: isSvg ? 'rev-svg-pan' : 'rev-img-pan',
              artifactKind: kind,
              title: isSvg ? 'Inline SVG' : 'Inline Raster',
              mediaType: isSvg ? 'image/svg+xml' : 'image/png',
              inline: true,
            }}
            context={{
              workerId: 'worker-1',
              workspaceId: 'workspace-1',
              messageId: 'msg-pan',
              messageSeq: 1n,
              lookup: () => undefined,
              failed: () => false,
              retry: vi.fn(),
              visible,
              mounted,
            }}
          />
        ))

        const { viewport, surface } = await stubViewportAndMeasure(rendered.container)
        fireEvent.click(rendered.getByRole('button', { name: 'Actual Size (100%)' }))
        fireEvent.keyDown(viewport, { key: 'ArrowRight' })
        fireEvent.keyDown(viewport, { key: 'ArrowDown' })
        await flushAnimationFrames()
        const panned = parseTransform(surface)
        expect(panned.x).not.toBe(0)
        expect(panned.y).not.toBe(0)

        // Toggle visibility (scrolling off-viewport or window hidden) and restore.
        setVisible(false)
        setVisible(true)
        const afterVisible = await stubViewportAndMeasure(rendered.container)
        expect(parseTransform(afterVisible.surface)).toMatchObject({ x: panned.x, y: panned.y })

        // Toggle mounted (switching LeapMux tabs) and restore.
        setMounted(false)
        setMounted(true)
        const afterMount = await stubViewportAndMeasure(rendered.container)
        expect(parseTransform(afterMount.surface)).toMatchObject({ x: panned.x, y: panned.y })

        rendered.unmount()
      }
    }
    finally {
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('resolves relative Markdown links in an inline card against the artifact revision workingDir', async () => {
    const content = new TextEncoder().encode('Open [handler](src/handler.ts) for details.')
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: 'md-inline', revisionId: 'rev-1' },
          title: 'Notes',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 1n,
          sourceSize: BigInt(content.length),
          workingDir: '/repo/sub-worktree',
        },
        source: {
          reference: { case: 'messageId', value: 'message-1' },
        },
      },
      chunk: content,
      totalSize: BigInt(content.length),
      representation: ArtifactRepresentation.SOURCE,
    }))
    const onActivate = vi.fn()
    render(() => {
      const links = createMarkdownLocalLinkContext({
        workerId: () => 'worker-1',
        baseDir: () => '/repo/chat-host',
        workingDir: () => '/repo/chat-host',
        homeDir: () => '/home/alice',
        workerOs: () => 'linux',
        getOnActivate: () => onActivate,
      })
      return (
        <MarkdownLocalLinkProvider value={links}>
          <ArtifactInline
            publication={{
              ...publication,
              artifactId: 'md-inline',
              revisionId: 'rev-1',
              artifactKind: ArtifactKind.MARKDOWN,
              title: 'Notes',
              mediaType: 'text/markdown',
              fileName: 'notes.md',
              inline: true,
            }}
            context={{
              workerId: 'worker-1',
              workspaceId: 'workspace-1',
              messageId: 'message-1',
              messageSeq: 1n,
              lookup: () => undefined,
              failed: () => false,
              retry: vi.fn(),
              visible: () => true,
            }}
          />
        </MarkdownLocalLinkProvider>
      )
    })
    const link = await screen.findByText('handler')
    fireEvent.click(link)
    expect(onActivate).toHaveBeenCalledWith('src/handler.ts', expect.objectContaining({
      workingDir: '/repo/sub-worktree',
      baseDir: '/repo/sub-worktree',
    }))
  })
})

describe('ArtifactInline floating table of contents', () => {
  afterEach(() => {
    clearArtifactBodyCache()
    vi.restoreAllMocks()
  })

  it('shows a minimized ToC only for tall live inline Markdown artifacts and suppresses non-Markdown, compact, and premeasure renders', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const mdBytes = new TextEncoder().encode('# Overview\n\nIntro\n\n## Details\n\nMore text\n\n## Summary\n\nEnd')
    const mermaidBytes = new TextEncoder().encode('```mermaid\ngraph LR\n  A --> B\n```\n\n# Overview\n\n## Details\n')

    vi.spyOn(workerArtifact, 'getArtifact').mockImplementation(async (_workerId, req) => {
      const revId = req.address?.ref?.revisionId ?? 'rev-md'
      const isMermaid = revId === 'rev-mermaid'
      const bytes = isMermaid ? mermaidBytes : mdBytes
      return create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: req.address?.ref,
            title: isMermaid ? 'Flow' : 'Design Notes',
            kind: isMermaid ? ArtifactKind.MERMAID : ArtifactKind.MARKDOWN,
            mediaType: isMermaid ? 'text/plain' : 'text/markdown',
            ordinal: 1n,
            sourceSize: BigInt(bytes.length),
          },
          source: { reference: { case: 'messageId', value: 'msg-toc' } },
        },
        chunk: bytes,
        totalSize: BigInt(bytes.length),
        representation: ArtifactRepresentation.SOURCE,
      })
    })

    const ctx = {
      workerId: 'worker-toc',
      workspaceId: 'workspace-toc',
      messageId: 'msg-toc',
      messageSeq: 1n,
      lookup: () => undefined,
      failed: () => false,
      retry: vi.fn(),
      visible: () => true,
    }

    try {
      // 1. Tall live inline Markdown artifact shows minimized ToC.
      const liveMd = render(() => (
        <ArtifactInline
          publication={{
            ...publication,
            artifactId: 'art-md',
            revisionId: 'rev-md',
            artifactKind: ArtifactKind.MARKDOWN,
            title: 'Design Notes',
            mediaType: 'text/markdown',
            inline: true,
          }}
          context={ctx}
        />
      ))
      await waitFor(() => {
        expect(liveMd.container.querySelector('[data-markdown-document]')).not.toBeNull()
      })
      await settleWorkerReplies()
      const tocHost = liveMd.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      await stubElementBoxAndResize(tocHost)
      expect(liveMd.getByTestId('markdown-toc').getAttribute('data-toc-state')).toBe('minimized')
      liveMd.unmount()

      // 2. Premeasure render suppresses ToC completely even when body is cached and tall.
      const measureMd = render(() => (
        <ArtifactInline
          publication={{
            ...publication,
            artifactId: 'art-md',
            revisionId: 'rev-md',
            artifactKind: ArtifactKind.MARKDOWN,
            title: 'Design Notes',
            mediaType: 'text/markdown',
            inline: true,
          }}
          context={ctx}
          measure
        />
      ))
      await waitFor(() => {
        expect(measureMd.container.querySelector('[data-markdown-document]')).not.toBeNull()
      })
      await settleWorkerReplies()
      const measureHost = measureMd.container.querySelector('[data-markdown-document]')!.parentElement as HTMLElement
      await stubElementBoxAndResize(measureHost)
      expect(measureMd.queryByTestId('markdown-toc')).toBeNull()
      measureMd.unmount()

      // 3. Compact card (`inline: false`) suppresses ToC.
      const compactMd = render(() => (
        <ArtifactInline
          publication={{
            ...publication,
            artifactId: 'art-md-compact',
            revisionId: 'rev-md',
            artifactKind: ArtifactKind.MARKDOWN,
            title: 'Design Notes',
            mediaType: 'text/markdown',
            inline: false,
          }}
          context={ctx}
        />
      ))
      await settleWorkerReplies()
      expect(compactMd.queryByTestId('markdown-toc')).toBeNull()
      compactMd.unmount()

      // 4. Non-Markdown inline artifact (`MERMAID`) suppresses ToC even when body has headings and loads tall.
      const mermaid = render(() => (
        <ArtifactInline
          publication={{
            ...publication,
            artifactId: 'art-mermaid',
            revisionId: 'rev-mermaid',
            artifactKind: ArtifactKind.MERMAID,
            title: 'Flow',
            mediaType: 'text/plain',
            inline: true,
          }}
          context={ctx}
        />
      ))
      await waitFor(() => {
        expect(mermaid.container.querySelectorAll('h1[data-md-anchor], h2[data-md-anchor]').length).toBeGreaterThanOrEqual(2)
      })
      await settleWorkerReplies()
      const mermaidCardBody = mermaid.container.querySelector<HTMLElement>(`.${artifactCardBody}`)!
      // Non-Markdown inline artifacts must sit directly inside artifactCardBody without a block MarkdownTocHost wrapper.
      expect(mermaidCardBody.firstElementChild?.getAttribute('data-markdown-document')).not.toBeNull()
      const mermaidHost = mermaidCardBody.firstElementChild as HTMLElement
      await stubElementBoxAndResize(mermaidHost)
      expect(mermaid.queryByTestId('markdown-toc')).toBeNull()
      mermaid.unmount()
    }
    finally {
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('re-resolves FloatingCommentOverlay anchors after async Markdown artifact load without ResizeObserver firing', async () => {
    const originalObserver = globalThis.ResizeObserver
    const originalRects = Object.getOwnPropertyDescriptor(Range.prototype, 'getClientRects')
    installControllableResizeObserver()
    Object.defineProperty(Range.prototype, 'getClientRects', {
      configurable: true,
      value: () => [new DOMRect(12, 24, 100, 18)],
    })
    const pending = deferred<GetArtifactResponse>()
    vi.spyOn(workerArtifact, 'getArtifact').mockReturnValue(pending.promise)

    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-inline-md',
      workspaceId: 'workspace-1',
      body: 'Clarify rollout step.',
      quotedHunk: 'canary rollout step',
      anchor: {
        target: {
          case: 'artifact',
          value: {
            artifactId: 'art-inline-overlay',
            artifactRevisionId: 'rev-inline-overlay',
            artifactOrdinal: 2n,
            artifactTitle: 'Rollout Plan',
            quoteExact: 'canary rollout step',
            quotePrefix: 'Verify the ',
            quoteSuffix: ' before promotion.',
          },
        },
      },
    })
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const fakeStore = {
      draftsForArtifact: (workerId: string, artifactId: string, revisionId?: string) => (
        workerId === 'worker-1' && artifactId === 'art-inline-overlay' && revisionId === 'rev-inline-overlay'
          ? [{ workerId, comment }]
          : []
      ),
      reportOverlayAnchors,
      clearOverlayAnchors,
    } as unknown as DraftCommentsStore

    try {
      const view = render(() => (
        <DraftCommentsContext.Provider value={fakeStore}>
          <ArtifactInline
            publication={{
              ...publication,
              artifactId: 'art-inline-overlay',
              revisionId: 'rev-inline-overlay',
              artifactKind: ArtifactKind.MARKDOWN,
              title: 'Rollout Plan',
              mediaType: 'text/markdown',
              fileName: 'rollout.md',
              inline: true,
            }}
            context={{
              workerId: 'worker-1',
              workspaceId: 'workspace-1',
              messageId: 'msg-inline-overlay',
              messageSeq: 1n,
              lookup: () => undefined,
              failed: () => false,
              retry: vi.fn(),
              visible: () => true,
            }}
          />
        </DraftCommentsContext.Provider>
      ))

      // Before body loads, the overlay mounts the pin, stamps data-artifact-id, does not report moved, and has no highlight rect yet.
      const card = view.getByRole('region', { name: 'Rollout Plan' })
      expect(card).toHaveAttribute('data-artifact-id', 'art-inline-overlay')
      expect(card).toHaveAttribute('data-artifact-revision', 'rev-inline-overlay')
      expect(view.getByTestId('floating-comment-pin')).toBeInTheDocument()
      expect(view.queryByTestId('floating-comment-rect')).toBeNull()
      expect(reportOverlayAnchors).not.toHaveBeenCalled()

      const mdBytes = new TextEncoder().encode('Verify the canary rollout step before promotion.')
      pending.resolve(create(GetArtifactResponseSchema, {
        view: {
          revision: {
            ref: { artifactId: 'art-inline-overlay', revisionId: 'rev-inline-overlay' },
            title: 'Rollout Plan',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 2n,
            sourceSize: BigInt(mdBytes.length),
          },
          source: { reference: { case: 'messageId', value: 'msg-inline-overlay' } },
        },
        chunk: mdBytes,
        totalSize: BigInt(mdBytes.length),
        representation: ArtifactRepresentation.SOURCE,
      }))

      await settleWorkerReplies()
      await waitFor(() => {
        expect(view.getByTestId('floating-comment-rect')).toBeInTheDocument()
      })
      const lastStates = reportOverlayAnchors.mock.calls.at(-1)?.[1] as ReadonlyMap<string, boolean> | undefined
      expect(lastStates?.get('c-inline-md')).toBe(false)
      view.unmount()

      // When measure is true, ArtifactInline still emits data-artifact-id but skips mounting FloatingCommentOverlay.
      const measured = render(() => (
        <DraftCommentsContext.Provider value={fakeStore}>
          <ArtifactInline
            publication={{
              ...publication,
              artifactId: 'art-inline-overlay',
              revisionId: 'rev-inline-overlay',
              artifactKind: ArtifactKind.MARKDOWN,
              title: 'Rollout Plan',
              mediaType: 'text/markdown',
              fileName: 'rollout.md',
              inline: true,
            }}
            measure
            context={{
              workerId: 'worker-1',
              workspaceId: 'workspace-1',
              messageId: 'msg-inline-overlay',
              messageSeq: 1n,
              lookup: () => undefined,
              failed: () => false,
              retry: vi.fn(),
              visible: () => true,
            }}
          />
        </DraftCommentsContext.Provider>
      ))
      expect(measured.getByRole('region', { name: 'Rollout Plan' })).toHaveAttribute('data-artifact-id', 'art-inline-overlay')
      expect(measured.queryByTestId('floating-comment-pin')).toBeNull()
      measured.unmount()
    }
    finally {
      if (originalRects)
        Object.defineProperty(Range.prototype, 'getClientRects', originalRects)
      else
        Reflect.deleteProperty(Range.prototype, 'getClientRects')
      globalThis.ResizeObserver = originalObserver
    }
  })

  it('renders the computer provenance badge when publication carries computer provenance', () => {
    render(() => (
      <ArtifactInline
        publication={{
          ...publication,
          artifactKind: ArtifactKind.IMAGE,
          title: 'Desktop screenshot',
          mediaType: 'image/png',
          fileName: 'desktop.png',
          inline: false,
          provenance: {
            kind: 'computer',
            captureKind: 'screenshot',
            tabId: 'cu-1',
            displayId: 'display-1',
            appName: 'Xcode',
            windowTitle: 'Build Settings',
            elementLabel: '',
            capturedAtUnixMs: 1765110000000,
            imageWidth: 1440,
            imageHeight: 900,
          },
        }}
        measure
      />
    ))

    const card = screen.getByRole('region', { name: 'Desktop screenshot' })
    expect(card).toHaveAttribute('data-artifact-origin-kind', 'computer')
    expect(screen.getByTestId('artifact-inline-computer-provenance')).toHaveTextContent('Xcode')
    expect(screen.queryByTestId('artifact-inline-browser-provenance')).toBeNull()
  })
})
