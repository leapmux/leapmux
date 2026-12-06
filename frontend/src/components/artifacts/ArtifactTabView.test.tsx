import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import * as platformBridge from '~/api/platformBridge'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactRepresentation,
  ArtifactRevisionSchema,
  GetArtifactResponseSchema,
  ListArtifactRevisionsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import * as clipboard from '~/lib/clipboard'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { parseArtifactLinkHash } from './artifactLinks'
import { ArtifactTabView } from './ArtifactTabView'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('ArtifactTabView', () => {
  it.each([
    {
      content: { markdown: 'The queue is ready.' },
      name: 'Markdown',
    },
    {
      content: {
        metric: { label: 'Queued jobs', value: '4' },
      },
      name: 'metric',
    },
  ])('opens Preview when a $name report has no Data view', async ({ content }) => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'reports', revisionId: 'one' },
      source: {
        reference: { case: 'tabId', value: 'report-viewer' },
      },
    })
    const bytes = new TextEncoder().encode(JSON.stringify({
      version: 1,
      title: 'Queue report',
      blocks: [
        {
          id: 'one',
          title: 'Queue summary',
          ...content,
        },
      ],
    }))
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Queue report',
          kind: ArtifactKind.REPORT,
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

    await screen.findByRole('heading', { name: 'Queue report' })
    expect(screen.queryByRole('radio', { name: 'Data' })).not.toBeInTheDocument()
    expect(screen.getByRole('radio', { name: 'Preview' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('region', { name: 'Queue summary' })).toBeVisible()
  })

  it('opens structured report data from the Source view', async () => {
    const address = create(ArtifactAddressSchema, {
      ref: { artifactId: 'reports', revisionId: 'table' },
      source: {
        reference: { case: 'tabId', value: 'report-viewer' },
      },
    })
    const source = JSON.stringify({
      version: 1,
      title: 'Worker queue',
      tables: [
        {
          id: 'workers',
          title: 'Workers',
          columns: [
            { id: 'name', label: 'Name' },
          ],
          rows: [
            {
              id: 'runner',
              cells: [
                { text: 'Runner A' },
              ],
            },
          ],
        },
      ],
      blocks: [
        { id: 'summary', title: 'Queue summary', markdown: 'Runner A is ready.' },
      ],
    })
    const bytes = new TextEncoder().encode(source)
    vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: address.ref,
          title: 'Worker queue',
          kind: ArtifactKind.REPORT,
          ordinal: 2n,
          sourceSize: BigInt(bytes.length),
        },
        source: address.source,
      },
      totalSize: BigInt(bytes.length),
      representation: ArtifactRepresentation.SOURCE,
      chunk: bytes,
    }))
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

    expect(await screen.findByText(source)).toBeVisible()
    fireEvent.click(screen.getByRole('radio', { name: 'Data' }))
    expect(await screen.findByRole('table', { name: 'Workers' })).toBeVisible()
    expect(screen.getByRole('cell', { name: 'Runner A' })).toBeVisible()
    expect(screen.getByRole('radio', { name: 'Data' })).toHaveAttribute('aria-checked', 'true')
    expect(screen.queryByRole('region', { name: 'Queue summary' })).not.toBeInTheDocument()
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

    fireEvent.click(screen.getByRole('button', { name: 'Copy revision link' }))
    expect(await screen.findByText('Revision link copied.')).toBeVisible()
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
      fireEvent.click(screen.getByRole('button', { name: 'Back to message' }))
      expect(backToMessage).toHaveBeenCalledExactlyOnceWith('worker', 'fork', 3n, 'copy', expect.any(AbortSignal))
    }
    else {
      expect(screen.queryByRole('button', { name: 'Back to message' })).toBeNull()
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
    expect(await screen.findByText('The saved revision is unavailable.')).toHaveAttribute('role', 'status')
    expect(screen.getByRole('button', { name: 'Download original' })).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    const reader = await screen.findByRole('region', { name: 'Build archive' })
    expect(reader).toHaveAttribute('data-artifact-revision', 'original')
    expect(reader).toHaveAttribute('data-artifact-ordinal', '2')
    expect(reader).toHaveTextContent('application/octet-stream · 2 B')
    expect(screen.getByRole('button', { name: 'Download original' })).toBeEnabled()
    expect(screen.getByText('Saving a revision requires the source message.')).toBeVisible()
    expect(screen.queryByRole('button', { name: 'Save as revision' })).not.toBeInTheDocument()
    expect(screen.queryByRole('radio', { name: 'Source' })).not.toBeInTheDocument()

    setVisible(false)
    expect(request).toHaveBeenCalledTimes(2)
    setVisible(true)
    expect(await screen.findByRole('heading', { name: 'Build archive' })).toBeVisible()
    expect(request.mock.calls.map(([, input]) => input?.address)).toEqual([address, address, address])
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
        onRevision={vi.fn()}
        backToMessage={vi.fn()}
      />
    ))

    const secondSlide = () => screen.getByRole('button', { name: 'Go to slide 2' })
    const reopen = async () => {
      await screen.findByRole('heading', { name: 'Build slides' })
      await settleWorkerReplies()
      await screen.findByRole('region', { name: 'Slide carousel' })
    }

    await reopen()
    expect(secondSlide()).not.toHaveAttribute('aria-current')
    fireEvent.click(secondSlide())
    expect(secondSlide()).toHaveAttribute('aria-current', 'true')
    setVisible(false)
    expect(screen.queryByRole('region', { name: 'Slide carousel' })).not.toBeInTheDocument()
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
    fireEvent.click(screen.getByRole('radio', { name: 'Data' }))
    expect(screen.queryByRole('img', { name: 'Chart' })).toBeNull()
    expect(screen.getByRole('table', { name: 'Chart points' })).toBeVisible()
    const series = screen.getAllByRole('rowheader', { name: 'Runner' })
    expect(series.map(element => element.getAttribute('data-artifact-element-id'))).toEqual(['first', 'second'])
    expect(screen.getByRole('cell', { name: '0' })).toBeVisible()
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

    const closeButton = () => screen.getByRole('button', { name: 'Close original viewer' })
    fireEvent.click(closeButton())
    expect(await screen.findByText('The original viewer could not be closed. Try again.')).toHaveAttribute('role', 'status')
    fireEvent.click(closeButton())
    expect(await screen.findByText('Original viewer closed.')).toHaveAttribute('role', 'status')
    expect(screen.queryByRole('button', { name: 'Close original viewer' })).toBeNull()
    expect(screen.getByRole('region', { name: 'Artifact' })).toHaveAttribute('data-artifact-revision', 'original')
    expect(close).toHaveBeenCalledTimes(2)
  })
})
