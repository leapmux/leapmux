import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactListScope,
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
  it('keeps the menu open when a transcript update republishes the same candidate', async () => {
    const list = vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValue(create(ListArtifactsResponseSchema, {
      artifacts: [
        makeSummary({
          artifactId: 'original',
          revisionId: 'v1',
          title: 'Report',
          kind: ArtifactKind.MARKDOWN,
          messageId: 'message',
        }),
      ],
    }))
    const [promotion, publish] = createSignal({
      workerId: 'worker',
      candidate: {
        kind: ArtifactKind.MARKDOWN,
        messageId: 'candidate',
        title: 'Report',
        seq: 2n,
        resolve: async () => undefined,
      },
    })
    render(() => (
      <ArtifactRevisionPicker
        target={{ kind: 'pending', candidate: promotion().candidate }}
        workerId={promotion().workerId}
        workspaceId="workspace"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))
    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base revision' }))
    const option = await screen.findByRole('menuitemradio', { name: /Report v1/ })
    publish(current => ({
      ...current,
      candidate: { ...current.candidate },
    }))
    expect(option).toBeVisible()
    expect(list).toHaveBeenCalledOnce()
    publish(current => ({ ...current, workerId: 'another-worker' }))
    expect(list).toHaveBeenCalledTimes(2)
    expect(option).not.toBeInTheDocument()
  })

  it('loads bases from ListArtifacts with pagination, filtering, and library addressing', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'a-2',
            revisionId: 'r-2',
            title: 'Report 2',
            kind: ArtifactKind.MARKDOWN,
            messageId: 'm-2',
            messageSeq: 2n,
          }),
        ],
        nextCursor: 'page-2',
      }))
      .mockResolvedValue(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'a-1',
            revisionId: 'r-1',
            title: 'The first report',
            kind: ArtifactKind.MARKDOWN,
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
            kind: ArtifactKind.MARKDOWN,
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
            kind: ArtifactKind.MARKDOWN,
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

    fireEvent.input(screen.getByRole('combobox', { name: 'Filter artifact revisions' }), {
      target: { value: 'The first report' },
    })
    expect(await screen.findByRole('menuitemradio', { name: 'The first report v1 · message 1' })).toBeVisible()
    expect(screen.queryByRole('menuitemradio', { name: 'Report 2 v1 · message 2' })).toBeNull()
    await vi.waitFor(() => {
      const lastReq = listSpy.mock.calls.at(-1)?.[1]
      expect(lastReq?.query).toBe('The first report')
    })
    const refreshedOlder = await screen.findByRole('menuitemradio', { name: 'The first report v1 · message 1' })
    fireEvent.click(refreshedOlder)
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
    expect(onSelect.mock.calls[0]![1]).toBe('Spec Doc')
    expect(saved).toHaveBeenCalledExactlyOnceWith(promoted)
  })

  it('filters out non-message summaries in base mode, keeps Load more visible on empty page 1, and avoids contradictory empty copy on error', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'lib-only',
            revisionId: 'r-lib',
            title: 'Library Only Doc',
            kind: ArtifactKind.MARKDOWN,
          }),
        ],
        nextCursor: 'page-2',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'msg-cand',
            revisionId: 'r-msg',
            title: 'Chat Markdown',
            kind: ArtifactKind.MARKDOWN,
            messageId: 'm-99',
            messageSeq: 9n,
          }),
        ],
        nextCursor: '',
      }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'base',
          revision: create(ArtifactRevisionViewSchema, {
            revision: {
              ref: { artifactId: 'base-art', revisionId: 'base-r1' },
              title: 'Base Doc',
              kind: ArtifactKind.MARKDOWN,
              ordinal: 1n,
            },
          }).revision!,
          address: create(ArtifactAddressSchema, {
            ref: { artifactId: 'base-art', revisionId: 'base-r1' },
            source: {
              reference: { case: 'library', value: true },
            },
          }),
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))

    // Page 1 had only a non-message library item, so choices() is empty yet Load more stays clickable!
    await screen.findByText('No other message-backed artifacts of this kind are available to link.')
    const loadMore = screen.getByRole('button', { name: 'Load more' })
    fireEvent.click(loadMore)
    await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(2))
    fireEvent.click(await screen.findByRole('button', { name: 'Choose a candidate' }))
    expect(await screen.findByRole('menuitemradio', { name: 'Chat Markdown v1 · message 9' })).toBeVisible()
    expect(screen.queryByRole('menuitemradio', { name: /Library Only Doc/u })).toBeNull()
  })

  it('shows only the error alert when listArtifacts fails and file-specific copy when select-base save fails', async () => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockRejectedValueOnce(new Error('offline'))
    const view1 = render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'select-base',
          artifactKind: ArtifactKind.MARKDOWN,
          title: 'plan.md',
          onSelect: vi.fn(),
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))
    await screen.findByRole('alert')
    expect(screen.queryByText(/No existing artifacts of this kind/u)).toBeNull()
    view1.unmount()

    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
      artifacts: [
        makeSummary({
          artifactId: 'a-1',
          revisionId: 'r-1',
          title: 'Plan',
          kind: ArtifactKind.MARKDOWN,
        }),
      ],
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValueOnce(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'a-1', revisionId: 'r-1' },
            title: 'Plan',
            kind: ArtifactKind.MARKDOWN,
            ordinal: 1n,
          },
        },
      ],
    }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'select-base',
          artifactKind: ArtifactKind.MARKDOWN,
          title: 'plan.md',
          onSelect: vi.fn().mockRejectedValue(new Error('disk error')),
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))
    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base revision' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Plan v1' }))
    await screen.findByRole('button', { name: 'Plan v1' })
    fireEvent.click(screen.getByRole('button', { name: 'Save revision' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not save the file as a revision.')
  })

  it('keeps loaded choices matching formatted labels when server query omits synthetic version text', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'csv-1',
            revisionId: 'rev-1',
            title: 'CSV table',
            kind: ArtifactKind.CSV,
            messageId: 'm-1',
            messageSeq: 2n,
          }),
        ],
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [],
      }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'candidate',
          candidate: {
            ref: { artifactId: 'csv-2', revisionId: 'rev-2' },
            messageId: 'm-2',
            title: 'CSV table',
            kind: ArtifactKind.CSV,
            ordinal: 1n,
            seq: 3n,
          },
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))

    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base revision' }))
    expect(await screen.findByRole('menuitemradio', { name: 'CSV table v1 · message 2' })).toBeVisible()

    fireEvent.input(screen.getByRole('combobox', { name: 'Filter artifact revisions' }), {
      target: { value: 'CSV table v1' },
    })
    await vi.waitFor(() => {
      expect(listSpy).toHaveBeenCalledTimes(2)
      expect(listSpy.mock.calls[1]?.[1]?.query).toBe('CSV table v1')
    })

    // Even after the debounced server query returns empty for the synthetic "v1"
    // suffix, the loaded choice whose formatted label matches remains visible.
    expect(screen.getByRole('menuitemradio', { name: 'CSV table v1 · message 2' })).toBeVisible()
    expect(listSpy.mock.calls[0]?.[1]?.scope).toBe(ArtifactListScope.ALL)
    expect(listSpy.mock.calls[1]?.[1]?.scope).toBe(ArtifactListScope.ALL)
  })

  it('augments loaded choices with server search hits from later pages and restores loaded choices when cleared', async () => {
    const listSpy = vi.spyOn(workerArtifact, 'listArtifacts')
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'page1',
            revisionId: 'r1',
            title: 'Recent Plan',
            kind: ArtifactKind.MARKDOWN,
          }),
        ],
        nextCursor: 'cursor-1',
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'page2',
            revisionId: 'r2',
            title: 'Archived Design',
            kind: ArtifactKind.MARKDOWN,
          }),
        ],
      }))
      .mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
        artifacts: [
          makeSummary({
            artifactId: 'page1',
            revisionId: 'r1',
            title: 'Recent Plan',
            kind: ArtifactKind.MARKDOWN,
          }),
        ],
        nextCursor: 'cursor-1',
      }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'select-base',
          artifactKind: ArtifactKind.MARKDOWN,
          title: 'plan.md',
          onSelect: vi.fn(),
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))

    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base revision' }))
    expect(await screen.findByRole('menuitemradio', { name: 'Recent Plan v1' })).toBeVisible()

    const searchbox = screen.getByRole('combobox', { name: 'Filter artifact revisions' })
    fireEvent.input(searchbox, {
      target: { value: 'Archived Design' },
    })
    expect(await screen.findByRole('menuitemradio', { name: 'Archived Design v1' })).toBeVisible()
    expect(screen.queryByRole('menuitemradio', { name: 'Recent Plan v1' })).toBeNull()

    fireEvent.input(searchbox, {
      target: { value: '' },
    })
    await vi.waitFor(() => expect(listSpy).toHaveBeenCalledTimes(3))
    expect(await screen.findByRole('menuitemradio', { name: 'Recent Plan v1' })).toBeVisible()
  })

  it('uses custom sourceKindLabel and saveErrorMessage in select-base mode', async () => {
    vi.spyOn(workerArtifact, 'listArtifacts').mockResolvedValueOnce(create(ListArtifactsResponseSchema, {
      artifacts: [
        makeSummary({
          artifactId: 'img-1',
          revisionId: 'r-1',
          title: 'Settings',
          kind: ArtifactKind.IMAGE,
        }),
      ],
    }))
    vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValueOnce(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'img-1', revisionId: 'r-1' },
            title: 'Settings',
            kind: ArtifactKind.IMAGE,
            ordinal: 1n,
          },
        },
      ],
    }))

    render(() => (
      <ArtifactRevisionPicker
        target={{
          kind: 'select-base',
          artifactKind: ArtifactKind.IMAGE,
          title: 'Settings',
          sourceKindLabel: 'Screenshot',
          saveErrorMessage: 'Could not save the screenshot as a revision.',
          onSelect: vi.fn().mockRejectedValue(new Error('capture failed')),
        }}
        workerId="worker"
        workspaceId="ws-1"
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))

    expect(screen.getByText('Screenshot: Settings')).toBeInTheDocument()
    fireEvent.click(await screen.findByRole('button', { name: 'Choose a base revision' }))
    fireEvent.click(await screen.findByRole('menuitemradio', { name: 'Settings v1' }))
    await screen.findByRole('button', { name: 'Settings v1' })
    fireEvent.click(screen.getByRole('button', { name: 'Save revision' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Could not save the screenshot as a revision.')
  })
})
