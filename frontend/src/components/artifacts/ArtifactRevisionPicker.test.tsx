import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { describe, expect, it, onTestFinished, vi } from 'vitest'
import { workerArtifact } from '~/api/workerRpc'
import { AgentChatMessageSchema, ContentCompression, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { ArtifactKind, ArtifactRevisionViewSchema, ListArtifactRevisionsResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { workspaceArtifactDiscovery } from './artifactDiscovery'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'

describe('ArtifactRevisionPicker', () => {
  it('finds an older eligible occurrence after limiting the displayed choices', async () => {
    const workspaceId = 'picker-many-occurrences'
    const queue = workspaceArtifactDiscovery(workspaceId)
    const history = vi.spyOn(workerArtifact, 'listArtifactRevisions').mockResolvedValue(create(ListArtifactRevisionsResponseSchema, {
      revisions: [
        {
          revision: {
            ref: { artifactId: 'artifact-0', revisionId: 'revision-0' },
            title: 'The first report',
            kind: ArtifactKind.REPORT,
            ordinal: 1n,
          },
          origin: { messageSeq: 1n },
        },
      ],
    }))
    onTestFinished(() => {
      history.mockRestore()
      queue.dispose()
    })
    for (let index = 0; index < 55; index++) {
      queue.offer('worker', create(AgentChatMessageSchema, {
        id: `message-${index}`,
        seq: BigInt(index + 1),
        source: MessageSource.LEAPMUX,
        contentCompression: ContentCompression.NONE,
        content: new TextEncoder().encode(JSON.stringify({
          artifactPublication: {
            artifactId: `artifact-${index}`,
            revisionId: `revision-${index}`,
            ordinal: 1,
            kind: 'report',
            title: index === 0
              ? 'The first report'
              : `Report ${index}`,
            summary: '',
            inline: false,
            mediaType: 'application/json',
            fileName: 'report.json',
            sourceSize: 17,
          },
        })),
      }))
    }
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
        workspaceId={workspaceId}
        close={vi.fn()}
        saved={vi.fn()}
      />
    ))
    fireEvent.click(screen.getByRole('button', { name: 'Choose a base revision' }))
    expect(await screen.findAllByRole('menuitemradio')).toHaveLength(50)
    expect(screen.queryByRole('menuitemradio', { name: /The first report/u })).toBeNull()
    fireEvent.input(screen.getByRole('searchbox', { name: 'Filter artifact revisions' }), {
      target: { value: 'The first report' },
    })
    const older = await screen.findByRole('menuitemradio', { name: 'The first report v1 · message 1' })
    fireEvent.click(older)
    expect(await screen.findByRole('button', { name: 'The first report v1 · message 1' })).toBeVisible()
  })

  it('distinguishes otherwise identical choices and links the selected exact base', async () => {
    const workspaceId = 'picker-same-label'
    const revision = (id: string): ArtifactRevisionCandidate => ({
      ref: { artifactId: `artifact-${id}`, revisionId: id },
      messageId: `message-${id}`,
      title: 'Queue',
      kind: ArtifactKind.CSV,
      ordinal: 1n,
      seq: 3n,
      position: 1,
    })
    const candidate = revision('candidate')
    const first = revision('first')
    const second = revision('second')
    vi.spyOn(workspaceArtifactDiscovery(workspaceId), 'candidates').mockReturnValue([first, second])
    const head = { artifactId: second.ref.artifactId, revisionId: 'second-v2' }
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
    onTestFinished(() => {
      vi.restoreAllMocks()
    })
    render(() => (
      <ArtifactRevisionPicker
        target={{ kind: 'candidate', candidate }}
        workerId="worker"
        workspaceId={workspaceId}
        close={vi.fn()}
        saved={saved}
      />
    ))
    expect(screen.getByText('Candidate: Queue v1 · message 3, block 1 · revision candidate')).toBeVisible()
    fireEvent.click(screen.getByRole('button', { name: 'Choose a base revision' }))
    expect(await screen.findByRole('menuitemradio', { name: 'Queue v1 · message 3, block 1 · revision first' })).toBeVisible()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'Queue v1 · message 3, block 1 · revision second' }))
    expect(await screen.findByRole('button', { name: 'Queue v2 · message 4' })).toBeVisible()
    expect(history).toHaveBeenCalledExactlyOnceWith('worker', {
      address: expect.objectContaining({
        ref: expect.objectContaining(second.ref),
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
          reference: { case: 'messageId', value: second.messageId },
        }),
      }),
      candidate: candidate.ref,
      candidateMessageId: candidate.messageId,
    }, {
      signal: expect.any(AbortSignal),
    })
  })
})
