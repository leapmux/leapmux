import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactKind,
  ArtifactRevisionViewSchema,
  ArtifactSummarySchema,
  ListArtifactRevisionsResponseSchema,
  ListArtifactsResponseSchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'

afterEach(() => {
  vi.restoreAllMocks()
})

function makeSummary(opts: {
  artifactId: string
  revisionId: string
  title: string
  kind: ArtifactKind
  ordinal?: bigint
  messageId?: string
  messageSeq?: bigint
  sourcePath?: string
}) {
  return create(ArtifactSummarySchema, {
    latest: {
      revision: {
        ref: { artifactId: opts.artifactId, revisionId: opts.revisionId },
        title: opts.title,
        kind: opts.kind,
        ordinal: opts.ordinal ?? 1n,
      },
      source: {
        reference: { case: 'library', value: true },
      },
      ...(opts.messageId
        ? {
            origin: { messageId: opts.messageId, messageSeq: opts.messageSeq ?? 1n },
          }
        : {}),
    },
    revisionCount: opts.ordinal ?? 1n,
    sourcePath: opts.sourcePath ?? '',
  })
}

describe('ArtifactRevisionPicker', () => {
  it('loads bases from ListArtifacts with pagination, filtering, and library addressing', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'a-2',
            revisionId: 'r-2',
            title: 'Report 2',
            kind: ArtifactKind.REPORT,
            messageId: 'm-2',
            messageSeq: 2n,
          }),
        ],
        nextCursor: 'page-2',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'a-1',
            revisionId: 'r-1',
            title: 'The first report',
            kind: ArtifactKind.REPORT,
            messageId: 'm-1',
            messageSeq: 1n,
          }),
        ],
        nextCursor: '',
      }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'a-1', revisionId: 'r-1' },
            title: 'The first report',
            kind: ArtifactKind.REPORT,
            ordinal: 1n,
          },
          origin: { messageSeq: 1n },
        },
      ],
    }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'candidate',
          candidate: {
            ref: { artifactId: 'candidate', revisionId: 'v1' },
            messageId: 'candidate-message',
            title: 'Candidate',
            kind: ArtifactKind.REPORT,
            ordinal: 1n,
            seq: 57n,
          },
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))

    const trigger = await screen.findByRole('button', { name: 'Choose a base revision' })
    fireEvent.click(trigger)
    expect(await screen.findByRole('menuitemradio', { name: 'Report 2 v1 · message 2' })).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Load more' }))
    expect(await screen.findByRole('menuitemradio', { name: 'The first report v1 · message 1' })).toBeVisible()
    expect(listSpy).toHaveBeenCalledTimes(2)

    fireEvent.input(screen.getByRole('searchbox', { name: 'Filter artifact revisions' }), {
      target: { value: 'The first report' },
    })
    const older = await screen.findByRole('menuitemradio', { name: 'The first report v1 · message 1' })
    fireEvent.click(older)
    expect(await screen.findByRole('button', { name: 'The first report v1 · message 1' })).toBeVisible()
  })

  it('distinguishes identical labels and links the selected library base', async () => {
    const candidate: ArtifactRevisionCandidate = {
      ref: { artifactId: 'artifact-candidate', revisionId: 'candidate' },
      messageId: 'message-candidate',
      title: 'Queue',
      kind: ArtifactKind.CSV,
      ordinal: 1n,
      seq: 3n,
      position: 1,
    }
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [
        makeSummary({
          artifactId: 'artifact-first',
          revisionId: 'first',
          title: 'Queue',
          kind: ArtifactKind.CSV,
          messageId: 'm-1',
          messageSeq: 3n,
        }),
        makeSummary({
          artifactId: 'artifact-second',
          revisionId: 'second',
          title: 'Queue',
          kind: ArtifactKind.CSV,
          messageId: 'm-2',
          messageSeq: 3n,
        }),
      ],
    }))
    const head = { artifactId: 'artifact-second', revisionId: 'second-v2' }
    const history = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: head,
            title: 'Queue',
            kind: ArtifactKind.CSV,
            ordinal: 2n,
          },
          origin: { messageSeq: 4n },
        },
      ],
    }))
    const saved = vi.fn()
    const promoted = create(ArtifactRevisionViewSchema, {
      revision: { ordinal: 3n },
    })
    const link = vi.spyOn(workerArtifact, 'linkArtifactRevision').mockResolvedValue(promoted)

    render(() => (
      <ArtifactRevisionPicker
        target={{ kind: 'candidate', candidate }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={saved}
      />
    ))

    const trigger = await screen.findByRole('button', { name: 'Choose a base revision' })
    fireEvent.click(trigger)
    expect(await screen.findByRole('menuitemradio', { name: 'Queue v1 · message 3 · revision first' })).toBeVisible()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Queue v1 · message 3 · revision second' }))
    expect(await screen.findByRole('button', { name: 'Queue v2 · message 4' })).toBeVisible()
    expect(history).toHaveBeenCalledExactlyOnceWith('worker', {
      address: expect.objectContaining({
        ref: expect.objectContaining({ artifactId: 'artifact-second', revisionId: 'second' }),
        source: expect.objectContaining({
          reference: { case: 'library', value: true },
        }),
      }),
      limit: 1,
    }, {
      signal: expect.any(AbortSignal),
    })

    fireEvent.click(screen.getByRole('button', { name: 'Save revision' }))
    await vi.waitFor(() => expect(saved).toHaveBeenCalledExactlyOnceWith(promoted))
    expect(link).toHaveBeenCalledExactlyOnceWith('worker', {
      base: expect.objectContaining({
        ref: expect.objectContaining(head),
        source: expect.objectContaining({
          reference: { case: 'library', value: true },
        }),
      }),
      candidate: candidate.ref,
      candidateMessageId: candidate.messageId,
    }, {
      signal: expect.any(AbortSignal),
    })
  })

  it('supports select-base mode with preferredSourcePath highlighted first and delegates to onSelect', async () => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [
        makeSummary({
          artifactId: 'a-other',
          revisionId: 'r-other',
          title: 'Other Doc',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 2n,
          sourcePath: '/repo/other.md',
        }),
        makeSummary({
          artifactId: 'a-same',
          revisionId: 'r-same',
          title: 'Spec Doc',
          kind: ArtifactKind.MARKDOWN,
          ordinal: 3n,
          sourcePath: '/repo/spec.md',
        }),
      ],
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'a-same', revisionId: 'r-same' },
            title: 'Spec Doc',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 3n,
          },
        },
      ],
    }))
    const promoted = create(ArtifactRevisionViewSchema, {
      revision: { ordinal: 4n },
    })
    const onSelect = vi.fn().mockResolvedValue(promoted)
    const saved = vi.fn()

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'select-base',
          artifactKind: ArtifactKind.MARKDOWN,
          preferredSourcePath: '/repo/spec.md',
          title: 'spec.md',
          onSelect,
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={saved}
      />
    ))

    const trigger = await screen.findByRole('button', { name: 'Choose a base revision' })
    fireEvent.click(trigger)
    const radios = await screen.findAllByRole('menuitemradio')
    expect(radios[0]).toHaveAccessibleName('Spec Doc v3 (same file)')
    expect(radios[1]).toHaveAccessibleName('Other Doc v2')

    fireEvent.click(radios[0]!)
    await screen.findByRole('button', { name: 'Spec Doc v3 (same file)' })
    fireEvent.click(screen.getByRole('button', { name: 'Save revision' }))

    await vi.waitFor(() => expect(onSelect).toHaveBeenCalledOnce())
    expect(onSelect.mock.calls[0]![0]).toMatchObject({
      ref: { artifactId: 'a-same', revisionId: 'r-same' },
      source: {
        reference: { case: 'library', value: true },
      },
    })
    expect(saved).toHaveBeenCalledExactlyOnceWith(promoted)
  })
})
