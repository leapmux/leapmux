import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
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
import { ChannelError } from '~/lib/channelError'
import { deferred, settle } from '~/test-support/async'
import { createDraftCommentsStore, deriveMultiWorkerInputIds } from './draftComments.store'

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
          workingDir: '/repo',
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

function makeAgentTab(id: string, workerId: string, workspaceId = 'ws-1', title = 'Claude'): Tab {
  return {
    id,
    type: TabType.AGENT,
    title,
    workerId,
    workspaceId,
    workingDir: '/repo',
    agentProvider: AgentProvider.CLAUDE_CODE,
    createdAt: 1,
    active: true,
    hasLiveProcess: true,
  } as unknown as Tab
}

beforeEach(() => {
  vi.resetAllMocks()
  releaseDrafts.mockResolvedValue({ $typeName: 'leapmux.v1.ReleaseReviewDraftCommentsResponse' } as never)
  deleteDrafts.mockResolvedValue({ $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never)
  enqueue.mockResolvedValue(create(EnqueueAgentInputResponseSchema, { acceptedSeq: 1n }))
})

describe('createDraftCommentsStore', () => {
  it('aggregates drafts across multiple online Workers and isolates workspace switches via generation counter', async () => {
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        const [tabs, setTabs] = createSignal<Tab[]>([
          makeAgentTab('ag-1', 'w1', 'ws-1', 'Agent 1'),
          makeAgentTab('ag-2', 'w2', 'ws-1', 'Agent 2'),
        ])
        const online = new Set(['w1', 'w2'])

        const ws1Delayed = deferred<ReturnType<typeof create<typeof ListReviewDraftCommentsResponseSchema>>>()
        listDrafts.mockImplementation(async (workerId, req) => {
          if (req.workspaceId === 'ws-1' && workerId === 'w1')
            return ws1Delayed.promise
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
        expect(store.allDrafts().map(d => d.comment.id)).toEqual(['d2'])

        // Switch to ws-2 before ws-1's w1 response arrives.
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

  it('caches downloaded attachments and clears cache on workspace switch', async () => {
    await createRoot(async (dispose) => {
      try {
        const [wsId, setWsId] = createSignal('ws-1')
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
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

        const first = await store.getAttachment('w1', 'c1', 'att-1')
        const second = await store.getAttachment('w1', 'c1', 'att-1')
        expect(first.data).toEqual(new Uint8Array([1, 2, 3]))
        expect(second).toBe(first)
        expect(getAtt).toHaveBeenCalledTimes(1)

        setWsId('ws-2')
        await settle()
        await store.getAttachment('w1', 'c1', 'att-1')
        expect(getAtt).toHaveBeenCalledTimes(2)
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
            inputIds: [`inp-${claimSeq}-1`, `inp-${claimSeq}-2`, `inp-${claimSeq}-3`],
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

  it('derives deterministic WebCrypto input IDs for multi-Worker chunks sensitive to attachment bytes and positional order', async () => {
    const x = { filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([1, 2, 3]) }
    const y = { filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([4, 5, 6]) }
    const idsXY = await deriveMultiWorkerInputIds('ag-1', 'Review comments:\n\nbody', [x, y])
    const idsXYRetry = await deriveMultiWorkerInputIds('ag-1', 'Review comments:\n\nbody', [x, y])
    const idsYX = await deriveMultiWorkerInputIds('ag-1', 'Review comments:\n\nbody', [y, x])
    const idsSingleChanged = await deriveMultiWorkerInputIds('ag-1', 'Review comments:\n\nbody', [
      { filename: 'dup.png', mimeType: 'image/png', data: new Uint8Array([1, 2, 4]) },
      y,
    ])
    expect(idsXY).toHaveLength(3)
    expect(idsXY[0]).toHaveLength(48)
    expect(idsXY).toEqual(idsXYRetry)
    expect(idsXY).not.toEqual(idsYX)
    expect(idsXY).not.toEqual(idsSingleChanged)
  })

  it('hides sent drafts locally on delete failure and retries deletion on refresh without double-sending', async () => {
    await createRoot(async (dispose) => {
      try {
        const d1 = makeDraft('d1')
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1] }))
        claimDrafts.mockResolvedValue(create(ClaimReviewDraftCommentsResponseSchema, {
          claimId: 'claim-1',
          comments: [d1],
          inputIds: ['inp-1', 'inp-2', 'inp-3'],
        }))
        deleteDrafts
          .mockRejectedValueOnce(new Error('transient network drop'))
          .mockResolvedValueOnce({ $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' } as never)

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
        expect(store.draftCount()).toBe(1)

        // Enqueue succeeds, delete fails -> draft stays hidden locally rather than reappearing for double-send.
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).resolves.toBe(1)
        expect(store.draftCount()).toBe(0)
        expect(deleteDrafts).toHaveBeenCalledTimes(1)

        // Refresh retries pending delete and succeeds without calling enqueue again.
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [] }))
        store.refresh('w1')
        await settle()
        expect(deleteDrafts).toHaveBeenCalledTimes(2)
        expect(enqueue).toHaveBeenCalledTimes(1)
      }
      finally {
        dispose()
      }
    })
  })

  it('resolves target agent priority (explicit > active > visible > MRU) and clears drafts + cache on clearAll', async () => {
    await createRoot(async (dispose) => {
      try {
        const ag1 = makeAgentTab('ag-1', 'w1', 'ws-1', 'Agent One')
        const ag2 = makeAgentTab('ag-2', 'w1', 'ws-1', 'Agent Two')
        const [active, setActive] = createSignal<Tab | null>(ag2)
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [makeDraft('d1')] }))
        getAtt.mockResolvedValue(create(GetReviewDraftAttachmentResponseSchema, {
          attachment: create(ReviewDraftAttachmentSchema, {
            id: 'att-1',
            filename: 'a.txt',
            mimeType: 'text/plain',
            data: new Uint8Array([97]),
            sizeBytes: 1n,
          }),
        }))

        const store = createDraftCommentsStore({
          workspaceId: () => 'ws-1',
          isWorkspaceArchived: () => false,
          tabs: () => [ag1, ag2],
          activeTab: active,
          visibleAgentIds: () => new Set(['ag-1']),
          onlineWorkerIds: () => new Set(['w1']),
          acceptsComposerText: () => true,
          checkoutOf: () => '/repo',
        })
        await settle()
        // Active writable agent wins over visible agent.
        expect(store.resolvedTargetAgent()?.agentId).toBe('ag-2')
        // No active agent -> visible writable agent wins.
        setActive(null)
        expect(store.resolvedTargetAgent()?.agentId).toBe('ag-1')
        // Explicit user choice overrides active & visible.
        store.setSelectedTargetAgentId('ag-2')
        expect(store.resolvedTargetAgent()?.agentId).toBe('ag-2')

        await store.getAttachment('w1', 'd1', 'att-1')
        expect(getAtt).toHaveBeenCalledTimes(1)
        store.clearAll()
        expect(store.draftCount()).toBe(0)
        await store.getAttachment('w1', 'd1', 'att-1')
        expect(getAtt).toHaveBeenCalledTimes(2)
      }
      finally {
        dispose()
      }
    })
  })

  it('refuses to send drafts when an owning Worker is offline and supports add/update/delete CRUD', async () => {
    await createRoot(async (dispose) => {
      try {
        const [online, setOnline] = createSignal<ReadonlySet<string>>(new Set(['w1']))
        const d1 = makeDraft('d1')
        listDrafts.mockResolvedValue(create(ListReviewDraftCommentsResponseSchema, { comments: [d1] }))
        saveDraft.mockResolvedValue(create(SaveReviewDraftCommentResponseSchema, { comment: makeDraft('d2') }))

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

        await store.addComment('w1', {
          path: '/repo',
          comment: {
            anchor: d1.anchor,
            body: 'New note',
          },
        })
        expect(store.draftCount()).toBe(2)

        setOnline(new Set<string>())
        expect(store.offlineDraftWorkers()).toEqual([{ workerId: 'w1', workerName: 'Worker w1', draftCount: 2 }])
        await expect(store.sendDrafts({ agentId: 'ag-1', workerId: 'w1' })).rejects.toThrow('Worker w1')
      }
      finally {
        dispose()
      }
    })
  })
})
