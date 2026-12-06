import type { ArtifactPublicationRow } from '~/components/chat/model/artifactPublication'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { ArtifactKind, ArtifactRepresentation, GetArtifactResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { installControllableResizeObserver, triggerResizeObservers } from '~/test-support/resizeObserverStub'
import { ArtifactInline } from './ArtifactInline'

const publication: ArtifactPublicationRow = {
  kind: 'artifactPublication',
  artifactId: 'artifact-1',
  revisionId: 'revision-1',
  ordinal: 2,
  artifactKind: ArtifactKind.REPORT,
  title: 'Queue report',
  summary: 'Metrics and graph',
  inline: true,
  mediaType: 'application/json',
  fileName: '',
  sourceSize: 42,
}

afterEach(() => {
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

    expect(screen.getByRole('heading', { name: 'Queue report v2' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Open in tab' })).not.toBeInTheDocument()
    expect(request).not.toHaveBeenCalled()
  })

  it('reserves the measured preview height after the card loses visibility', async () => {
    const originalObserver = globalThis.ResizeObserver
    installControllableResizeObserver()
    const content = new TextEncoder().encode(JSON.stringify({
      version: 1,
      title: publication.title,
      blocks: [
        {
          id: 'completed',
          title: 'Build count',
          metric: { label: 'Completed', value: '12' },
        },
      ],
    }))
    const request = vi.spyOn(workerArtifact, 'getArtifact').mockResolvedValue(create(GetArtifactResponseSchema, {
      view: {
        revision: {
          ref: { artifactId: publication.artifactId, revisionId: publication.revisionId },
          title: publication.title,
          kind: ArtifactKind.REPORT,
          ordinal: 2n,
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
    fireEvent.click(screen.getByRole('button', { name: 'Open in tab' }))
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
    fireEvent.click(screen.getByRole('button', { name: 'Open interactive preview' }))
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
    fireEvent.click(screen.getByRole('button', { name: 'Open in tab' }))
    expect(open).toHaveBeenCalledWith(expect.objectContaining({
      ref: expect.objectContaining({ artifactId: publication.artifactId, revisionId: publication.revisionId }),
    }))
    expect(request).not.toHaveBeenCalled()
  })
})
