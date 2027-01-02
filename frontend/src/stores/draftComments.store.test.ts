import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot, createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgentInput, workerGit } from '~/api/workerRpc'
import { AgentProvider, EnqueueAgentInputResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  ClaimReviewDraftCommentsResponseSchema,
  GetReviewDraftAttachmentResponseSchema,
  ListReviewDraftCommentsResponseSchema,
  ReviewCommentSide,
  ReviewDraftAttachmentSchema,
  ReviewDraftCommentSchema,
  SaveReviewDraftCommentResponseSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import { deleteAccountData, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { deriveReviewMessageInputIds } from '~/lib/reviewMessage'
import { registerEditorRef } from '~/stores/editorRef.store'
import { deferred, inRoot, settle } from '~/test-support/async'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { createDraftCommentsStore } from './draftComments.store'
import '~/components/chat/providers/claude/plugin'
import '~/components/chat/providers/commandcode/plugin'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    listReviewDraftComments: vi.fn(),
    getReviewDraftAttachment: vi.fn(),
    saveReviewDraftComment: vi.fn(),
    claimReviewDraftComments: vi.fn(),
    releaseReviewDraftComments: vi.fn(),
    deleteReviewDraftComments: vi.fn(),
  },
  workerAgentInput: {
    enqueueAgentInput: vi.fn(),
    steerQueuedAgentInput: vi.fn(),
  },
}))

vi.mock('~/lib/sleep', () => ({
  sleep: vi.fn().mockResolvedValue(undefined),
}))

const listDrafts = vi.mocked(workerGit.listReviewDraftComments)
const getAtt = vi.mocked(workerGit.getReviewDraftAttachment)
const saveDraft = vi.mocked(workerGit.saveReviewDraftComment)
const claimDrafts = vi.mocked(workerGit.claimReviewDraftComments)
const releaseDrafts = vi.mocked(workerGit.releaseReviewDraftComments)
const deleteDrafts = vi.mocked(workerGit.deleteReviewDraftComments)
const enqueue = vi.mocked(workerAgentInput.enqueueAgentInput)

function makeDraft(
  id: string,
  opts: {
    workspaceId?: string
    repoRoot?: string
    branchName?: string
    workingDir?: string
    filePath?: string
    body?: string
    sizeBytes?: bigint
    data?: Uint8Array
    filename?: string
    mimeType?: string
  } = {},
): ReviewDraftComment {
  return create(ReviewDraftCommentSchema, {
    id,
    workspaceId: opts.workspaceId ?? 'ws-1',
    repoRoot: opts.repoRoot ?? '/repo',
    branchName: opts.branchName ?? 'feat',
    anchor: {
      target: {
        case: 'fileDiff',
        value: {
          filePath: opts.filePath ?? `${id}.ts`,
          workingDir: opts.workingDir ?? '/repo',
          side: ReviewCommentSide.NEW,
          newStartLine: 1,
          newEndLine: 1,
        },
      },
    },
    body: opts.body ?? `Body for ${id}`,
    attachments: opts.filename
      ? [create(ReviewDraftAttachmentSchema, {
          id: `att-${id}`,
          filename: opts.filename,
          mimeType: opts.mimeType ?? 'application/octet-stream',
          sizeBytes: opts.sizeBytes ?? BigInt(opts.data?.byteLength ?? 4),
          data: opts.data ?? new Uint8Array(),
        })]
      : [],
    createdAtMs: 1n,
    revision: 1n,
  })
}

function makeAgentTab(
  id: string,
  workerId: string,
  workspaceId = 'ws-1',
  title = 'Claude',
  extra: Partial<{
    workingDir: string
    agentProvider: AgentProvider
    parentAgentId: string
    acceptsMessages: boolean
  }> = {},
): Tab {
  return {
    id,
    type: TabType.AGENT,
    title,
    workerId,
    workspaceId,
    workingDir: extra.workingDir ?? '/repo',
    agentProvider: extra.agentProvider ?? AgentProvider.CLAUDE_CODE,
    parentAgentId: extra.parentAgentId,
    acceptsMessages: extra.acceptsMessages,
    createdAt: 1,
    active: true,
    hasLiveProcess: true,
  } as unknown as Tab
}

function makeFileTab(id: string, workerId: string, workspaceId = 'ws-1', workingDir = '/repo'): Tab {
  return {
    id,
    type: TabType.FILE,
    title: 'README.md',
    workerId,
    workspaceId,
    workingDir,
    filePath: `${workingDir}/README.md`,
    createdAt: 1,
    active: true,
  } as unknown as Tab
}

beforeEach(() => {
  vi.resetAllMocks()
  releaseDrafts.mockResolvedValue({ $typeName: 'leapmux.v1.ReleaseReviewDraftCommentsResponse' } as never)
  deleteDrafts.mockResolvedValue({ $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never)
  enqueue.mockResolvedValue(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
})

describe('createDraftCommentsStore', () => {
  it('aggregates drafts simultaneously across two online Workers and isolates workspace switches via generation counter', async () => {
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        const [tabs, setTabs] = createSignal<Tab[]>([
          makeAgentTab('ag-1', 'w1', 'ws-1', 'Agent 1'),
          makeAgentTab('ag-2', 'w2', 'ws-1', 'Agent 2'),
        ])
        const online = new Set(['w1', 'w2'])

        let ws1W1Calls = 0
        const ws1Delayed = deferred<ReturnType<typeof create<typeof ListReviewDraftCommentsResponseSchema>>>()
        listDrafts.mockImplementation(async (workerId, req) => {
          if (req.workspaceId === 'ws-1' && workerId === 'w1') {
            ws1W1Calls++
            if (ws1W1Calls === 1)
              return create(ListReviewDraftCommentsResponseSchema, { comments: [makeDraft('d1', { filePath: 'a.ts' })] })
            return ws1Delayed.promise
          }
          if (req.workspaceId === 'ws-1' && workerId === 'w2')
            return create(ListReviewDraftCommentsResponseSchema, { comments: [makeDraft('d2', { filePath: 'b.ts' })] })
          return create(ListReviewDraftCommentsResponseSchema, {
            comments: workerId === 'w1' ? [makeDraft('ws2-d1', { workspaceId: 'ws-2', filePath: 'z.ts' })] : [],
          })
        })

        const store = createDraftCommentsStore({
          workspaceId: wsId,
          isWorkspaceArchived: () => false,
          tabs,
          activeTab: () => tabs()[0] ?? null,
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => online,
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })

        await settle()
        // Both Workers' drafts are aggregated simultaneously before switching workspaces.
        expect(store.draftCount()).toBe(2)
        expect(store.allDrafts().map(d => ({ workerId: d.workerId, id: d.comment.id }))).toEqual([
          { workerId: 'w1', id: 'd1' },
          { workerId: 'w2', id: 'd2' },
        ])

        // Trigger a ws-1 reload on w1 whose reply is delayed until after switching to ws-2.
        store.refresh('w1')
        setTabs([makeAgentTab('ag-3', 'w1', 'ws-2', 'Agent 3')])
        setWsId('ws-2')
        await settle()
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['ws2-d1'])

        // Delayed ws-1 response must be discarded and never leak into ws-2.
        ws1Delayed.resolve(create(ListReviewDraftCommentsResponseSchema, { comments: [makeDraft('leaked')] }))
        await settle()
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['ws2-d1'])
      }
      finally {
        dispose()
      }
    })
  })

  it('caches downloaded attachments and clears cache on workspace switch and deleteAccountData', async () => {
    setStorageAccountForTests(TEST_USER_ID)
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [makeDraft('c1')] }))
        getAtt.mockResolvedValue(create(GetReviewDraftAttachmentResponseSchema, {
          attachment: create(ReviewDraftAttachmentSchema, {
            id: 'att-1',
            filename: 'shot.png',
            mimeType: 'image/png',
            data: new Uint8Array([1, 2, 3]),
            sizeBytes: 3n,
          }),
        }))

        const store = createDraftCommentsStore({
          workspaceId: wsId,
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', wsId())],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        expect(store.draftCount()).toBe(1)

        const first = await store.getAttachment('w1', 'c1', 'att-1')
        const second = await store.getAttachment('w1', 'c1', 'att-1')
        expect(first.data).toEqual(new Uint8Array([1, 2, 3]))
        expect(second).toBe(first)
        expect(getAtt).toHaveBeenCalledTimes(1)

        // Switching workspaces clears the attachment cache.
        setWsId('ws-2')
        await settle()
        await store.getAttachment('w1', 'c1', 'att-1')
        expect(getAtt).toHaveBeenCalledTimes(2)

        // Real account data deletion triggers onAccountDataDeleted, clearing drafts and cached attachments.
        expect(store.draftCount()).toBe(1)
        await deleteAccountData(TEST_ACCOUNT)
        expect(store.draftCount()).toBe(0)
        await store.getAttachment('w1', 'c1', 'att-1')
        expect(getAtt).toHaveBeenCalledTimes(3)
      }
      finally {
        dispose()
      }
    })
  })

  it('auto-chunks oversized multi-draft sends, defers deletion until all chunks succeed, and releases all claims on failure', async () => {
    await createRoot(async (dispose) => {
      try {
        const sixMiB = 6 * 1024 * 1024
        const d1Meta = makeDraft('d1', { filePath: 'a.ts', filename: 'a.bin', sizeBytes: BigInt(sixMiB) })
        const d2Meta = makeDraft('d2', { filePath: 'b.ts', filename: 'b.bin', sizeBytes: BigInt(sixMiB) })
        const d1Full = makeDraft('d1', { filePath: 'a.ts', filename: 'a.bin', sizeBytes: BigInt(sixMiB), data: new Uint8Array(64) })
        const d2Full = makeDraft('d2', { filePath: 'b.ts', filename: 'b.bin', sizeBytes: BigInt(sixMiB), data: new Uint8Array(64) })

        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1Meta, d2Meta] }))
        let claimSeq = 0
        claimDrafts.mockImplementation(async (_wId, req) => {
          claimSeq++
          const isFirst = req.ids?.includes('d1')
          return create(ClaimReviewDraftCommentsResponseSchema, {
            claimId: `claim-${claimSeq}`,
            comments: [isFirst ? d1Full : d2Full],
            inputIds: isFirst ? ['chunk1-id-1', 'chunk1-id-2', 'chunk1-id-3'] : ['chunk2-id-1', 'chunk2-id-2', 'chunk2-id-3'],
          })
        })

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => makeAgentTab('ag-1', 'w1', 'ws-1'),
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        // First attempt: chunk 1 succeeds, chunk 2 is refused -> both claims released, ZERO deletes called!
        enqueue
          .mockResolvedValueOnce(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
          .mockRejectedValueOnce(new ChannelError('rpc', 'agent offline', { code: Code.FailedPrecondition }))

        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('agent offline')
        expect(deleteDrafts).not.toHaveBeenCalled()
        expect(releaseDrafts).toHaveBeenCalledTimes(2)
        expect(releaseDrafts).toHaveBeenCalledWith('w1', { claimId: 'claim-1' })
        expect(releaseDrafts).toHaveBeenCalledWith('w1', { claimId: 'claim-2' })

        // Second attempt: both chunks succeed -> sends (part 1/2) and (part 2/2), then deletes both claims.
        enqueue.mockResolvedValue(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 2n }))
        const count = await store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })
        expect(count).toBe(2)
        expect(claimDrafts).toHaveBeenCalledWith('w1', expect.objectContaining({ partIndex: 1, partCount: 2 }))
        expect(claimDrafts).toHaveBeenCalledWith('w1', expect.objectContaining({ partIndex: 2, partCount: 2 }))
        expect(deleteDrafts).toHaveBeenCalledTimes(2)
      }
      finally {
        dispose()
      }
    })
  })

  it('retries lost transport answers, stops immediately on refused input or ConnectError, and preserves identical chunk splits on Chunk 2 retry', async () => {
    await createRoot(async (dispose) => {
      try {
        const sixMiB = 6 * 1024 * 1024
        const d1Meta = makeDraft('d1', { filePath: 'a.ts', filename: 'a.bin', sizeBytes: BigInt(sixMiB) })
        const d2Meta = makeDraft('d2', { filePath: 'b.ts', filename: 'b.bin', sizeBytes: BigInt(sixMiB) })
        const d1Full = makeDraft('d1', { filePath: 'a.ts', filename: 'a.bin', sizeBytes: BigInt(sixMiB), data: new Uint8Array(32) })
        const d2Full = makeDraft('d2', { filePath: 'b.ts', filename: 'b.bin', sizeBytes: BigInt(sixMiB), data: new Uint8Array(32) })

        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1Meta, d2Meta] }))
        const activeClaims = new Set<string>()
        let claimSeq = 0
        claimDrafts.mockImplementation(async (_wId, req) => {
          const id = req.ids![0]!
          if (activeClaims.has(id))
            throw new ChannelError('rpc', 'already claimed', { code: Code.Aborted })
          activeClaims.add(id)
          claimSeq++
          const isFirst = id === 'd1'
          return create(ClaimReviewDraftCommentsResponseSchema, {
            claimId: `claim-${claimSeq}-${id}`,
            comments: [isFirst ? d1Full : d2Full],
            inputIds: isFirst ? ['c1-id-1', 'c1-id-2', 'c1-id-3'] : ['c2-id-1', 'c2-id-2', 'c2-id-3'],
          })
        })
        releaseDrafts.mockImplementation(async (_wId, req) => {
          const id = (req.claimId ?? '').endsWith('-d1') ? 'd1' : 'd2'
          activeClaims.delete(id)
          return { $typeName: 'leapmux.v1.ReleaseReviewDraftCommentsResponse' } as never
        })

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => makeAgentTab('ag-1', 'w1', 'ws-1'),
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        // 1. ConnectError (non-transport drop) must NOT retry.
        enqueue.mockRejectedValueOnce(new ConnectError('service unavailable', Code.Unavailable))
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' }, ['d1'])).rejects.toThrow('service unavailable')
        expect(enqueue).toHaveBeenCalledTimes(1)
        expect(activeClaims.size).toBe(0)

        // 2. isRefusedInput (ChannelError InvalidArgument) must NOT retry.
        enqueue.mockClear()
        enqueue.mockRejectedValueOnce(new ChannelError('rpc', 'bad payload', { code: Code.InvalidArgument }))
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' }, ['d1'])).rejects.toThrow('bad payload')
        expect(enqueue).toHaveBeenCalledTimes(1)
        expect(activeClaims.size).toBe(0)

        // 3. Chunk 1 succeeds after 1 transient transport drop (same inputId replayed); Chunk 2 loses all replies.
        enqueue.mockClear()
        claimDrafts.mockClear()
        releaseDrafts.mockClear()
        deleteDrafts.mockClear()
        enqueue
          .mockRejectedValueOnce(new Error('socket closed'))
          .mockResolvedValueOnce(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
          .mockRejectedValueOnce(new Error('socket closed'))
          .mockRejectedValueOnce(new Error('socket closed'))
          .mockRejectedValueOnce(new Error('socket closed'))

        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('its reply did not arrive')
        // Chunk 1 retried with the exact same inputId; Chunk 2 attempted 1 initial + 2 backoff retries.
        expect(enqueue.mock.calls.map(c => c[1].inputId)).toEqual(['c1-id-1', 'c1-id-1', 'c2-id-1', 'c2-id-1', 'c2-id-1'])
        expect(enqueue.mock.calls[0]![1].text).toContain('(part 1/2)')
        expect(enqueue.mock.calls[2]![1].text).toContain('(part 2/2)')
        // Deferred deletion: zero deletes occurred and both claims were released cleanly.
        expect(deleteDrafts).not.toHaveBeenCalled()
        expect(releaseDrafts).toHaveBeenCalledTimes(2)
        expect(activeClaims.size).toBe(0)
        expect(store.draftCount()).toBe(2)

        // 4. Retrying sendDrafts reproduces identical (part 1/2) & (part 2/2) splits and inputIds with no ErrConflict.
        const firstAttemptChunk1Text = enqueue.mock.calls[0]![1].text
        const firstAttemptChunk2Text = enqueue.mock.calls[2]![1].text
        enqueue.mockClear()
        enqueue.mockResolvedValue(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 2n }))

        const sentCount = await store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })
        expect(sentCount).toBe(2)
        expect(enqueue).toHaveBeenCalledTimes(2)
        expect(enqueue.mock.calls[0]![1].inputId).toBe('c1-id-1')
        expect(enqueue.mock.calls[1]![1].inputId).toBe('c2-id-1')
        expect(enqueue.mock.calls[0]![1].text).toBe(firstAttemptChunk1Text)
        expect(enqueue.mock.calls[1]![1].text).toBe(firstAttemptChunk2Text)
        expect(deleteDrafts).toHaveBeenCalledTimes(2)
      }
      finally {
        dispose()
      }
    })
  })

  it('releases Worker A claim when Worker B fails to claim in a two-Worker send', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1', { filePath: 'a.ts' })
        const d2 = makeDraft('d2', { filePath: 'b.ts' })
        listDrafts.mockImplementation(async workerId =>
          create(ListReviewDraftCommentsResponseSchema, { comments: [workerId === 'w1' ? d1 : d2] }),
        )
        claimDrafts.mockImplementation(async (workerId) => {
          if (workerId === 'w1') {
            return create(ClaimReviewDraftCommentsResponseSchema, {
              claimId: 'claim-w1',
              comments: [d1],
              inputIds: ['w1-1', 'w1-2', 'w1-3'],
            })
          }
          throw new ChannelError('rpc', 'worker B claim conflict', { code: Code.Aborted })
        })

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [
            makeAgentTab('ag-1', 'w1', 'ws-1'),
            makeAgentTab('ag-2', 'w2', 'ws-1'),
          ],
          activeTab: () => makeAgentTab('ag-1', 'w1', 'ws-1'),
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1', 'w2']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        expect(store.draftCount()).toBe(2)

        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('worker B claim conflict')
        expect(enqueue).not.toHaveBeenCalled()
        expect(deleteDrafts).not.toHaveBeenCalled()
        expect(releaseDrafts).toHaveBeenCalledTimes(1)
        expect(releaseDrafts).toHaveBeenCalledWith('w1', { claimId: 'claim-w1' })
      }
      finally {
        dispose()
      }
    })
  })

  it('derives deterministic input IDs sensitive to comment IDs, attachment bytes, and attachment order', () => {
    const c1 = makeDraft('c1', { filePath: 'a.ts', body: 'Check nil', filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([1, 2, 3]) })
    const c2 = makeDraft('c2', { filePath: 'b.ts', body: 'Check nil', filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([4, 5, 6]) })
    const c3 = makeDraft('c3', { filePath: 'a.ts', body: 'Check nil', filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([1, 2, 3]) })
    const c4 = makeDraft('c4', { filePath: 'b.ts', body: 'Check nil', filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([4, 5, 6]) })
    const c1MutatedBytes = makeDraft('c1', { filePath: 'a.ts', body: 'Check nil', filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([1, 2, 4]) })

    const ids12 = deriveReviewMessageInputIds('ag-1', [c1, c2])
    const ids21 = deriveReviewMessageInputIds('ag-1', [c2, c1])
    const idsNewComments = deriveReviewMessageInputIds('ag-1', [c3, c4])
    const idsMutatedBytes = deriveReviewMessageInputIds('ag-1', [c1MutatedBytes, c2])

    expect(ids12).toHaveLength(3)
    expect(ids12[0]).toHaveLength(48)
    expect(ids12).toEqual(ids21)
    expect(ids12).not.toEqual(idsNewComments)
    expect(ids12).not.toEqual(idsMutatedBytes)
  })

  it('deletes Worker A drafts and retries only Worker B on refresh when Worker B delete fails in a two-Worker send', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1', { filePath: 'a.ts' })
        const d2 = makeDraft('d2', { filePath: 'b.ts' })
        let w2StillHasD2 = true
        listDrafts.mockImplementation(async (workerId) => {
          if (workerId === 'w1')
            return create(ListReviewDraftCommentsResponseSchema, { comments: deleteDrafts.mock.calls.some(c => c[0] === 'w1') ? [] : [d1] })
          return create(ListReviewDraftCommentsResponseSchema, { comments: w2StillHasD2 ? [d2] : [] })
        })
        claimDrafts.mockImplementation(async workerId =>
          create(ClaimReviewDraftCommentsResponseSchema, {
            claimId: `claim-${workerId}`,
            comments: [workerId === 'w1' ? d1 : d2],
            inputIds: [`${workerId}-1`, `${workerId}-2`, `${workerId}-3`],
          }),
        )
        let w2DeleteAttempts = 0
        deleteDrafts.mockImplementation(async (workerId) => {
          if (workerId === 'w2') {
            w2DeleteAttempts++
            if (w2DeleteAttempts === 1)
              throw new Error('worker B transient drop')
            w2StillHasD2 = false
          }
          return { $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never
        })

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [
            makeAgentTab('ag-1', 'w1', 'ws-1'),
            makeAgentTab('ag-2', 'w2', 'ws-1'),
          ],
          activeTab: () => makeAgentTab('ag-1', 'w1', 'ws-1'),
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1', 'w2']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        expect(store.draftCount()).toBe(2)

        // Enqueue succeeds once for the combined 2-Worker chunk; w1 deletes, w2 delete fails.
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).resolves.toBe(2)
        expect(store.draftCount()).toBe(0)
        expect(enqueue).toHaveBeenCalledTimes(1)
        expect(deleteDrafts.mock.calls.map(c => c[0]).toSorted()).toEqual(['w1', 'w2'])

        // Reconnect/refresh on w2 retries w2's deletion only and never double-sends or re-deletes w1.
        deleteDrafts.mockClear()
        store.refresh('w2')
        await settle()
        expect(deleteDrafts).toHaveBeenCalledTimes(1)
        expect(deleteDrafts).toHaveBeenCalledWith('w2', expect.objectContaining({
          ids: ['d2'],
          claimId: 'claim-w2',
        }))
        expect(enqueue).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('resolves target agent priority (explicit > active > visible in same checkout > MRU), filters unwritable agents, and warns on unsupported PDF attachments', async () => {
    await createRoot(async (dispose) => {
      try {
        const ag1 = makeAgentTab('ag-1', 'w1', 'ws-1', 'Claude One', { workingDir: '/repo', agentProvider: AgentProvider.CLAUDE_CODE })
        const ag2 = makeAgentTab('ag-2', 'w1', 'ws-1', 'Command Two', { workingDir: '/repo', agentProvider: AgentProvider.COMMAND_CODE })
        const agOffline = makeAgentTab('ag-off', 'w-offline', 'ws-1', 'Offline Agent')
        const agUnsteerable = makeAgentTab('ag-sub', 'w1', 'ws-1', 'Read-only Subagent', {
          parentAgentId: 'ag-1',
          acceptsMessages: false,
        })
        const agNoComposer = makeAgentTab('ag-nocomp', 'w1', 'ws-1', 'Busy Control Agent')
        const agReadOnlyEditor = makeAgentTab('ag-ro', 'w1', 'ws-1', 'Read-only Editor')
        const fileInSameRepo = makeFileTab('file-1', 'w1', 'ws-1', '/repo')
        const fileInOtherRepo = makeFileTab('file-2', 'w1', 'ws-1', '/other-repo')

        const releaseEditorRef = registerEditorRef('ag-ro', {
          get: () => '',
          set: () => false,
          focus: () => {},
          insert: () => {},
          writable: () => false,
        })

        try {
          const [active, setActive] = createSignal<Tab | null>(ag1)
          const [archived, setArchived] = createSignal(false)
          const [mru, setMru] = createSignal<Tab[]>([ag1, ag2, agOffline, agUnsteerable, agNoComposer, agReadOnlyEditor, fileInSameRepo])
          const pdfDraft = makeDraft('d-pdf', { filename: 'spec.pdf', mimeType: 'application/pdf' })
          listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [pdfDraft] }))

          const store = createDraftCommentsStore({
            workspaceId: () => 'ws-1',
            isWorkspaceArchived: archived,
            tabs: () => [ag1, ag2, agOffline, agUnsteerable, agNoComposer, agReadOnlyEditor, fileInSameRepo, fileInOtherRepo],
            mruTabs: mru,
            activeTab: active,
            visibleAgentIds: () => new Set(['ag-2']),
            onlineWorkerIds: () => new Set(['w1']),
            acceptsComposerText: id => id !== 'ag-nocomp',
            checkoutOf: src => src.workingDir ?? '',
          })
          await settle()

          // Filters out offline Worker, non-steerable subagent, acceptsComposerText=false, read-only editor ref, and non-agent tabs.
          expect(store.writableAgents().map(a => a.agentId)).toEqual(['ag-1', 'ag-2'])

          // 1. Active writable agent wins over visible agent.
          expect(store.resolvedTargetAgent()?.agentId).toBe('ag-1')

          // 2. Non-agent active tab in the same checkout selects visible ag-2 even though ag-1 is options[0].
          setActive(fileInSameRepo)
          expect(store.resolvedTargetAgent()?.agentId).toBe('ag-2')

          // 3. Non-agent active tab in a DIFFERENT checkout bypasses same-checkout visibility and falls back to MRU order.
          setActive(fileInOtherRepo)
          expect(store.resolvedTargetAgent()?.agentId).toBe('ag-1')
          setMru([ag2, ag1])
          expect(store.writableAgents().map(a => a.agentId)).toEqual(['ag-2', 'ag-1'])
          expect(store.resolvedTargetAgent()?.agentId).toBe('ag-2')

          // 4. Explicit user choice overrides active, visible, and MRU.
          setActive(ag2)
          store.setSelectedTargetAgentId('ag-1')
          expect(store.resolvedTargetAgent()?.agentId).toBe('ag-1')

          // 5. Capability warning: Command Code lacks PDF support, Claude Code supports PDF.
          const claudeOpt = store.writableAgents().find(a => a.agentId === 'ag-1')!
          const commandCodeOpt = store.writableAgents().find(a => a.agentId === 'ag-2')!
          expect(store.unsupportedAttachmentsFor(claudeOpt)).toEqual([])
          expect(store.unsupportedAttachmentsFor(commandCodeOpt)).toEqual([
            'Command Two does not support PDF attachments',
          ])

          // 6. Archived workspace exposes no writable agents.
          setArchived(true)
          expect(store.writableAgents()).toEqual([])
          expect(store.resolvedTargetAgent()).toBeUndefined()
        }
        finally {
          releaseEditorRef()
        }
      }
      finally {
        dispose()
      }
    })
  })

  it('filters refresh events by workspaceId and repoRoot before reloading', async () => {
    await createRoot(async (dispose) => {
      try {
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1', 'Claude', { workingDir: '/repo-a' })],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: src => src.workingDir ?? '',
          repoRootOf: (_wId, dir) => dir === '/repo-a' ? '/repo-a' : undefined,
        })
        await settle()
        listDrafts.mockClear()

        // Non-matching workspaceId AND non-matching repoRoot -> ignored.
        store.refresh('w1', { workspaceId: 'ws-other', repoRoot: '/repo-b' })
        await settle()
        expect(listDrafts).not.toHaveBeenCalled()

        // Empty workspaceId with non-matching repoRoot -> ignored.
        store.refresh('w1', { workspaceId: '', repoRoot: '/repo-b' })
        await settle()
        expect(listDrafts).not.toHaveBeenCalled()

        // Matching workspaceId -> reloads.
        store.refresh('w1', { workspaceId: 'ws-1', repoRoot: '' })
        await settle()
        expect(listDrafts).toHaveBeenCalledTimes(1)

        // Empty workspaceId with matching repoRoot (CLI change) -> reloads.
        listDrafts.mockClear()
        store.refresh('w1', { workspaceId: '', repoRoot: '/repo-a' })
        await settle()
        expect(listDrafts).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('refuses to send drafts when an owning Worker is offline and supports add, update, and delete CRUD with attachment cache invalidation', async () => {
    await createRoot(async (dispose) => {
      try {
        const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
        const d1 = makeDraft('d1', { body: 'Initial body' })
        const d2 = makeDraft('d2', { body: 'New note' })
        const d2Updated = makeDraft('d2', { body: 'Edited note' })

        const currentServerDrafts = [d1]
        listDrafts.mockImplementation(async () =>
          create(ListReviewDraftCommentsResponseSchema, { comments: [...currentServerDrafts] }),
        )
        getAtt.mockResolvedValue(create(GetReviewDraftAttachmentResponseSchema, {
          attachment: create(ReviewDraftAttachmentSchema, {
            id: 'att-d2',
            filename: 'note.txt',
            mimeType: 'text/plain',
            data: new Uint8Array([65]),
            sizeBytes: 1n,
          }),
        }))

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => makeAgentTab('ag-1', 'w1', 'ws-1'),
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: online,
          workerName: id => `Worker ${id}`,
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        expect(store.draftCount()).toBe(1)

        // addComment
        saveDraft.mockImplementationOnce(async () => {
          currentServerDrafts.push(d2)
          return create(SaveReviewDraftCommentResponseSchema, { comment: d2 })
        })
        await store.addComment('w1', {
          path: '/repo',
          comment: { anchor: d1.anchor, body: 'New note' },
        })
        await settle()
        expect(store.draftCount()).toBe(2)

        // Prime attachment cache for d2, then updateComment must invalidate it and forward keepAttachmentIds.
        await store.getAttachment('w1', 'd2', 'att-d2')
        expect(getAtt).toHaveBeenCalledTimes(1)
        saveDraft.mockImplementationOnce(async () => {
          currentServerDrafts[1] = d2Updated
          return create(SaveReviewDraftCommentResponseSchema, { comment: d2Updated })
        })
        const updated = await store.updateComment('w1', {
          path: '/repo',
          comment: { id: 'd2', anchor: d2.anchor, body: 'Edited note' },
          keepAttachmentIds: ['att-d2'],
        })
        expect(updated.body).toBe('Edited note')
        expect(saveDraft).toHaveBeenLastCalledWith('w1', expect.objectContaining({
          keepAttachmentIds: ['att-d2'],
        }))
        expect(store.allDrafts().find(d => d.comment.id === 'd2')?.comment.body).toBe('Edited note')
        await store.getAttachment('w1', 'd2', 'att-d2')
        expect(getAtt).toHaveBeenCalledTimes(2)

        // An edit keeps the anchor as the user wrote it, whatever view shows the comment.
        saveDraft.mockImplementationOnce(async () => create(SaveReviewDraftCommentResponseSchema, { comment: d2Updated }))
        await store.editComment('w1', d2, { body: 'Edited in another view' })
        expect(saveDraft.mock.lastCall![1].comment).toMatchObject({ id: 'd2', body: 'Edited in another view', anchor: d2.anchor })

        // deleteComment removes draft locally, calls RPC, and invalidates attachment cache.
        deleteDrafts.mockImplementationOnce(async () => {
          currentServerDrafts.splice(1, 1)
          return { $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never
        })
        await store.deleteComment('w1', 'd2')
        await settle()
        expect(deleteDrafts).toHaveBeenCalledWith('w1', { ids: ['d2'] })
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['d1'])
        await store.getAttachment('w1', 'd2', 'att-d2')
        expect(getAtt).toHaveBeenCalledTimes(3)

        // Offline Worker blocks sendDrafts and surfaces Worker name.
        setOnline(new Set<string>())
        expect(store.offlineDraftWorkers()).toEqual([{ workerId: 'w1', workerName: 'Worker w1', draftCount: 1 }])
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('Worker w1')
      }
      finally {
        dispose()
      }
    })
  })

  describe('with one agent on one Worker', () => {
    /** Runs `body` with a store in the workspace `ws-1`, whose Worker lists `comments`. */
    const withStore = (comments: ReviewDraftComment[], body: (store: ReturnType<typeof createDraftCommentsStore>) => Promise<void>) => inRoot(async () => {
      listDrafts.mockImplementation(async () => create(ListReviewDraftCommentsResponseSchema, { comments: [...comments] }))
      const agent = makeAgentTab('ag-1', 'w1', 'ws-1')
      const store = createDraftCommentsStore({
        workspaceId: () => 'ws-1',
        isWorkspaceArchived: () => false,
        tabs: () => [agent],
        activeTab: () => agent,
        visibleAgentIds: () => new Set(['ag-1']),
        onlineWorkerIds: () => new Set(['w1']),
        acceptsComposerText: () => true,
        checkoutOf: () => '/repo',
      })
      await settle()
      await body(store)
    })
    /** Opens the edit of a comment, and returns what it is about after that. */
    const openEdit = (store: ReturnType<typeof createDraftCommentsStore>, commentId: string) => {
      const key = { kind: 'edit', workerId: 'w1', commentId } as const
      store.unsavedComments.acquire<true>(key).open(true, { body: 'Typed.' })
      return () => store.unsavedComments.acquire<true>(key).target()
    }

    it('shows a comment that a side chat saves in another workspace only there', () => withStore([], async (store) => {
      const reply = deferred<never>()
      for (const [workspaceId, shown] of [['ws-2', []], ['ws-1', ['mine']], ['', ['branch', 'mine']]] as const) {
        const saved = makeDraft(workspaceId === 'ws-1' ? 'mine' : workspaceId === '' ? 'branch' : 'other', { workspaceId })
        saveDraft.mockResolvedValueOnce(create(SaveReviewDraftCommentResponseSchema, { comment: saved }))
        // The list does not answer, so only the saved comment itself can show.
        listDrafts.mockReturnValue(reply.promise)
        expect(await store.addComment('w1', { comment: { body: 'Note', workspaceId } })).toMatchObject({ id: saved.id })
        expect(store.allDrafts().map(({ comment }) => comment.id).sort()).toEqual(shown)
        expect(store.draftCount()).toBe(shown.length)
      }
    }))

    it('ends the edit of a comment that the user deletes, and keeps the one of another comment', () =>
      withStore([makeDraft('d1'), makeDraft('d2')], async (store) => {
        const [deleted, kept] = [openEdit(store, 'd1'), openEdit(store, 'd2')]
        deleteDrafts.mockRejectedValueOnce(new Error('The Worker is offline.'))
        await expect(store.deleteComment('w1', 'd1')).rejects.toThrow('offline')
        expect(deleted()).toBe(true)
        deleteDrafts.mockResolvedValueOnce({} as never)
        await store.deleteComment('w1', 'd1')
        expect([deleted(), kept()]).toEqual([undefined, true])
      }))

    it('ends the edits of the comments that the agent got', () => withStore([makeDraft('d1'), makeDraft('d2')], async (store) => {
      const [sent, kept] = [openEdit(store, 'd1'), openEdit(store, 'd2')]
      claimDrafts.mockResolvedValueOnce(create(ClaimReviewDraftCommentsResponseSchema, { claimId: 'claim-1', comments: [makeDraft('d1')], inputIds: ['input-1'] }))
      enqueue.mockResolvedValueOnce(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
      deleteDrafts.mockResolvedValueOnce({} as never)
      await store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' }, ['d1'])
      await settle()
      expect([sent(), kept()]).toEqual([undefined, true])
    }))

    it('keeps the edit of a comment that a later list leaves out', () => withStore([makeDraft('d1')], async (store) => {
      const target = openEdit(store, 'd1')
      // The list depends on the open checkouts, so the comment can come back.
      listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
      store.refresh('w1')
      await settle()
      expect(store.draftCount()).toBe(0)
      expect(target()).toBe(true)
    }))
  })

  it('believes the view that was on the screen last, and any one of several views on the screen', () => {
    createRoot((dispose) => {
      const store = createDraftCommentsStore({
        workspaceId: () => '',
        isWorkspaceArchived: () => false,
        tabs: () => [],
        activeTab: () => null,
        visibleAgentIds: () => new Set(),
        onlineWorkerIds: () => new Set(),
        acceptsComposerText: () => true,
        checkoutOf: () => '',
      })
      const report = (view: string, moved: boolean, isShown: boolean) => {
        store.reportOverlayAnchors(view, new Map([['c1', moved]]), isShown)
        return store.isAnchorMoved('c1')
      }
      expect(report('old', false, true)).toBe(false)
      expect(report('old', false, false)).toBe(false)
      // Each view on the screen wins over each hidden one, and the one that finds the place wins over the others there.
      expect(report('new', true, true)).toBe(true)
      expect(report('beside', false, true)).toBe(false)
      store.clearOverlayAnchors('beside')
      expect(store.isAnchorMoved('c1')).toBe(true)
      // It was there last, so it still wins after it is hidden. A hidden view that reports again gets no newer text.
      expect(report('new', true, false)).toBe(true)
      expect(report('old', false, false)).toBe(true)
      expect(report('old', false, true)).toBe(false)
      expect(report('old', false, false)).toBe(false)
      // The order in which the views came does not matter.
      store.clearOverlayAnchors('old')
      expect(report('new', true, true)).toBe(true)
      expect(report('old', false, false)).toBe(true)
      expect(report('new', false, true)).toBe(false)
      expect(report('beside', true, true)).toBe(false)
      store.clearOverlayAnchors('beside')
      expect(report('new', true, false)).toBe(true)
      // A view without an answer about a comment decides nothing.
      store.reportOverlayAnchors('other', new Map([['c2', false]]), true)
      store.clearOverlayAnchors('old')
      expect(store.isAnchorMoved('c1')).toBe(true)
      dispose()
    })
  })

  it('tracks overlay anchor resolution with multi-overlay precedence and clears state on workspace switch', async () => {
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
        const store = createDraftCommentsStore({
          workspaceId: wsId,
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', wsId())],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        expect(store.isAnchorMoved('c1')).toBe(false)

        // Overlay 1 reports c1 moved and c2 resolved.
        store.reportOverlayAnchors('overlay-1', new Map([['c1', true], ['c2', false]]))
        expect(store.isAnchorMoved('c1')).toBe(true)
        expect(store.isAnchorMoved('c2')).toBe(false)

        // Multi-overlay precedence: if Overlay 2 resolves c1 (false), c1 is no longer reported moved.
        store.reportOverlayAnchors('overlay-2', new Map([['c1', false]]))
        expect(store.isAnchorMoved('c1')).toBe(false)

        // Clearing Overlay 2 restores Overlay 1's moved report.
        store.clearOverlayAnchors('overlay-2')
        expect(store.isAnchorMoved('c1')).toBe(true)

        // Switching workspaces clears all overlay anchor states.
        setWsId('ws-2')
        await settle()
        expect(store.isAnchorMoved('c1')).toBe(false)

        // Empty map removes an overlay entry cleanly.
        store.reportOverlayAnchors('overlay-3', new Map([['c3', true]]))
        expect(store.isAnchorMoved('c3')).toBe(true)
        store.reportOverlayAnchors('overlay-3', new Map())
        expect(store.isAnchorMoved('c3')).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('isolates draftsForFile across distinct repositories and worktrees sharing a relative path on the same Worker', async () => {
    await createRoot(async (dispose) => {
      try {
        const repoADraft = create(ReviewDraftCommentSchema, {
          id: 'repo-a-readme',
          workspaceId: 'ws-1',
          repoRoot: '/repo-a',
          branchName: 'main',
          anchor: {
            target: {
              case: 'fileDiff',
              value: {
                filePath: 'README.md',
                workingDir: '/repo-a',
                side: ReviewCommentSide.NEW,
                newStartLine: 1,
                newEndLine: 1,
              },
            },
          },
          body: 'Repo A comment',
          attachments: [],
          createdAtMs: 1n,
          revision: 1n,
        })
        const wt1Draft = create(ReviewDraftCommentSchema, {
          id: 'wt-1-readme',
          workspaceId: 'ws-1',
          repoRoot: '/shared-repo',
          branchName: 'feat-1',
          anchor: {
            target: {
              case: 'fileLines',
              value: {
                filePath: 'README.md',
                workingDir: '/worktrees/wt-1',
                startLine: 5,
                endLine: 5,
              },
            },
          },
          body: 'Worktree 1 comment',
          attachments: [],
          createdAtMs: 2n,
          revision: 1n,
        })
        const cliDraft = create(ReviewDraftCommentSchema, {
          id: 'cli-wt-1-readme',
          workspaceId: '',
          repoRoot: '/shared-repo',
          branchName: 'feat-1',
          anchor: {
            target: {
              case: 'fileDiff',
              value: {
                filePath: 'README.md',
                workingDir: '',
                side: ReviewCommentSide.NEW,
                newStartLine: 2,
                newEndLine: 2,
              },
            },
          },
          body: 'CLI comment on feat-1',
          attachments: [],
          createdAtMs: 3n,
          revision: 1n,
        })
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, {
          comments: [repoADraft, wt1Draft, cliDraft],
        }))

        const repoRoots: Record<string, string> = {
          '/repo-a': '/repo-a',
          '/repo-b': '/repo-b',
          '/shared-repo': '/shared-repo',
          '/worktrees/wt-1': '/shared-repo',
          '/worktrees/wt-2': '/shared-repo',
        }
        const branches: Record<string, string> = {
          '/repo-a': 'main',
          '/repo-b': 'main',
          '/shared-repo': 'main',
          '/worktrees/wt-1': 'feat-1',
          '/worktrees/wt-2': 'feat-2',
        }

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo-a',
          repoRootOf: (_wId, dir) => repoRoots[dir],
          branchOf: (_wId, dir) => branches[dir],
        })
        await settle()

        // Repo B must NOT receive Repo A's or worktree 1's README.md comments.
        expect(store.draftsForFile('w1', '/repo-b/README.md', '/repo-b')).toEqual([])
        // Repo A receives only its own README.md comment.
        expect(store.draftsForFile('w1', '/repo-a/README.md', '/repo-a').map(d => d.comment.id)).toEqual(['repo-a-readme'])
        // Worktree 2 (feat-2) must NOT receive Worktree 1's or CLI feat-1's README.md comments.
        expect(store.draftsForFile('w1', '/worktrees/wt-2/README.md', '/worktrees/wt-2')).toEqual([])
        // Main worktree (/shared-repo on main) must NOT receive feat-1's comments.
        expect(store.draftsForFile('w1', '/shared-repo/README.md', '/shared-repo')).toEqual([])
        // Worktree 1 (feat-1) receives both the CLI comment (line 2) and its UI comment (line 5).
        expect(store.draftsForFile('w1', '/worktrees/wt-1/README.md', '/worktrees/wt-1').map(d => d.comment.id))
          .toEqual(['cli-wt-1-readme', 'wt-1-readme'])
      }
      finally {
        dispose()
      }
    })
  })

  it('discards stale addComment, updateComment, and deleteComment store writes after a workspace switch', async () => {
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        const [tabs, setTabs] = createSignal<Tab[]>([makeAgentTab('ag-1', 'w1', 'ws-1')])

        const ws1Draft = makeDraft('ws1-d1', { workspaceId: 'ws-1', filePath: 'a.ts' })
        const ws2Draft = makeDraft('ws2-d1', { workspaceId: 'ws-2', filePath: 'b.ts' })

        const ws2ListDeferred = deferred<ReturnType<typeof create<typeof ListReviewDraftCommentsResponseSchema>>>()
        listDrafts.mockImplementation(async (_workerId, req) => {
          if (req.workspaceId === 'ws-1')
            return create(ListReviewDraftCommentsResponseSchema, { comments: [ws1Draft] })
          return ws2ListDeferred.promise
        })

        const store = createDraftCommentsStore({
          workspaceId: wsId,
          isWorkspaceArchived: () => false,
          tabs,
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['ws1-d1'])

        // Start in-flight addComment, updateComment, and deleteComment on ws-1.
        const addDeferred = deferred<ReturnType<typeof create<typeof SaveReviewDraftCommentResponseSchema>>>()
        const updateDeferred = deferred<ReturnType<typeof create<typeof SaveReviewDraftCommentResponseSchema>>>()
        const deleteDeferred = deferred<never>()
        saveDraft
          .mockReturnValueOnce(addDeferred.promise)
          .mockReturnValueOnce(updateDeferred.promise)
        deleteDrafts.mockReturnValueOnce(deleteDeferred.promise)

        const addPromise = store.addComment('w1', {
          path: '/repo',
          comment: { anchor: ws1Draft.anchor, body: 'added in ws-1' },
        })
        const updatePromise = store.updateComment('w1', {
          path: '/repo',
          comment: { id: 'ws1-d1', anchor: ws1Draft.anchor, body: 'updated in ws-1' },
        })
        const deletePromise = store.deleteComment('w1', 'ws2-d1')

        // Switch to ws-2 while ws-1 mutations are still in flight.
        setTabs([makeAgentTab('ag-2', 'w1', 'ws-2')])
        setWsId('ws-2')
        await settle()

        // Resolve stale ws-1 mutations BEFORE ws-2's list response lands.
        addDeferred.resolve(create(SaveReviewDraftCommentResponseSchema, {
          comment: makeDraft('ws1-added', { workspaceId: 'ws-1', filePath: 'c.ts' }),
        }))
        updateDeferred.resolve(create(SaveReviewDraftCommentResponseSchema, {
          comment: makeDraft('ws1-d1', { workspaceId: 'ws-1', filePath: 'a.ts', body: 'updated in ws-1' }),
        }))
        deleteDeferred.resolve({ $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never)
        await Promise.all([addPromise, updatePromise, deletePromise])
        await settle()

        // Stale ws-1 mutations must NOT write ws-1 drafts into ws-2.
        expect(store.allDrafts()).toEqual([])

        // ws-2's in-flight list response must NOT be discarded by stale markLocalChange calls.
        ws2ListDeferred.resolve(create(ListReviewDraftCommentsResponseSchema, { comments: [ws2Draft] }))
        await settle()
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['ws2-d1'])
      }
      finally {
        dispose()
      }
    })
  })

  it('classifies metadata-only application/octet-stream attachments as binary and warns for binary-incapable providers', async () => {
    await createRoot(async (dispose) => {
      try {
        const binaryDraft = makeDraft('d-bin', {
          workspaceId: 'ws-1',
          filename: 'archive.bin',
          mimeType: 'application/octet-stream',
          sizeBytes: 2048n,
          data: new Uint8Array(),
        })
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [binaryDraft] }))

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1', 'Claude', { agentProvider: AgentProvider.CLAUDE_CODE })],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        const target = store.writableAgents()[0]!
        const warnings = store.unsupportedAttachmentsFor(target)
        expect(warnings.length).toBeGreaterThan(0)
      }
      finally {
        dispose()
      }
    })
  })

  it('preserves pendingSent across workspace switches, prunes succeeded claims on partial delete failure, and joins concurrent sends', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1', { workspaceId: 'ws-1', filePath: 'a.ts' })
        const [wsId, setWsId] = createSignal('ws-1')
        const [tabs, setTabs] = createSignal([makeAgentTab('ag-1', 'w1', 'ws-1')])

        let stillPresentOnServer = true
        listDrafts.mockImplementation(async (_w, req) => {
          if (req.workspaceId === 'ws-2')
            return create(ListReviewDraftCommentsResponseSchema, { comments: [] })
          return create(ListReviewDraftCommentsResponseSchema, { comments: stillPresentOnServer ? [d1] : [] })
        })

        const sendGate = deferred<ReturnType<typeof create<typeof EnqueueAgentInputResponseSchema>>>()
        claimDrafts.mockResolvedValue(create(ClaimReviewDraftCommentsResponseSchema, {
          claimId: 'claim-1',
          comments: [d1],
          inputIds: ['in-1', 'in-2', 'in-3'],
        }))
        enqueue.mockReturnValueOnce(sendGate.promise)
        deleteDrafts.mockRejectedValueOnce(new Error('transient worker drop'))

        const store = createDraftCommentsStore({
          workspaceId: wsId,
          isWorkspaceArchived: () => false,
          tabs,
          activeTab: () => tabs()[0]!,
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        // Concurrent sends to the same target without an ID filter join the same in-flight promise.
        const first = store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })
        const second = store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })
        expect(second).toBe(first)
        sendGate.resolve(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
        await expect(first).resolves.toBe(1)
        expect(store.draftCount()).toBe(0)

        // Switching to ws-2 and back to ws-1 keeps d1 hidden and retries deletion on return.
        setTabs([makeAgentTab('ag-2', 'w1', 'ws-2')])
        setWsId('ws-2')
        await settle()

        deleteDrafts.mockImplementationOnce(async () => {
          stillPresentOnServer = false
          return { $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never
        })
        setTabs([makeAgentTab('ag-1', 'w1', 'ws-1')])
        setWsId('ws-1')
        await settle()
        expect(store.draftCount()).toBe(0)
        expect(stillPresentOnServer).toBe(false)
      }
      finally {
        dispose()
      }
    })
  })

  it('cycles through inputIds when sendAgentInput returns held: false and rejects when all three are removed', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1', { workspaceId: 'ws-1' })
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1] }))
        claimDrafts.mockResolvedValue(create(ClaimReviewDraftCommentsResponseSchema, {
          claimId: 'claim-held',
          comments: [d1],
          inputIds: ['id-1', 'id-2', 'id-3'],
        }))
        enqueue.mockResolvedValue(create(EnqueueAgentInputResponseSchema, { existingInputMissing: true }))

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' }))
          .rejects
          .toThrow('Somebody removed this message from the input queue of the agent.')
        expect(enqueue).toHaveBeenCalledTimes(3)
        expect(releaseDrafts).toHaveBeenCalledWith('w1', { claimId: 'claim-held' })
      }
      finally {
        dispose()
      }
    })
  })

  it('claims every chunk upfront before delivering chunk 1 and aborts with zero deliveries if chunk 2 claim fails', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1', {
          workspaceId: 'ws-1',
          filePath: 'a.ts',
          filename: 'a1.bin',
          mimeType: 'application/octet-stream',
          sizeBytes: BigInt(6 * 1024 * 1024),
          data: new Uint8Array(),
        })
        const d2 = makeDraft('d2', {
          workspaceId: 'ws-1',
          filePath: 'b.ts',
          filename: 'a2.bin',
          mimeType: 'application/octet-stream',
          sizeBytes: BigInt(6 * 1024 * 1024),
          data: new Uint8Array(),
        })
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1, d2] }))
        claimDrafts
          .mockResolvedValueOnce(create(ClaimReviewDraftCommentsResponseSchema, {
            claimId: 'claim-c1',
            comments: [d1],
            inputIds: ['c1-1', 'c1-2', 'c1-3'],
          }))
          .mockRejectedValueOnce(new Error('chunk 2 locked'))

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [makeAgentTab('ag-1', 'w1', 'ws-1')],
          activeTab: () => null,
          visibleAgentIds: () => new Set(),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()

        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('chunk 2 locked')
        expect(enqueue).not.toHaveBeenCalled()
        expect(releaseDrafts).toHaveBeenCalledWith('w1', { claimId: 'claim-c1' })
      }
      finally {
        dispose()
      }
    })
  })
})
