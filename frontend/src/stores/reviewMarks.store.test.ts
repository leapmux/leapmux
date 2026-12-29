import type { GitBranchChange, ListGitBranchChangesResponse, ReviewDraftComment, ReviewMark } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgentInput, workerGit } from '~/api/workerRpc'
import { EnqueueAgentInputResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { ClaimReviewDraftCommentsResponseSchema, GitBranchChangeSchema, ListGitBranchChangesResponseSchema, ListReviewDraftCommentsResponseSchema, ListReviewMarksResponseSchema, MarkFileReviewedResponseSchema, ReviewCommentSide, ReviewDraftCommentSchema, ReviewMarkSchema, SaveReviewDraftCommentResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { ReviewChangedSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { ChannelError } from '~/lib/channelError'
import { createBranchChanges } from '~/stores/branchChanges'
import { repoKey } from '~/stores/repoGit'
import { deferred, settle } from '~/test-support/async'
import { createReviewMarksStore, fileInCheckout, fileOfCheckout } from './reviewMarks.store'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    listGitBranchChanges: vi.fn(),
    listReviewMarks: vi.fn(),
    listReviewDraftComments: vi.fn(),
    markFileReviewed: vi.fn(),
    saveReviewDraftComment: vi.fn(),
    deleteReviewDraftComments: vi.fn(),
    claimReviewDraftComments: vi.fn(),
    releaseReviewDraftComments: vi.fn(),
  },
  workerAgentInput: {
    enqueueAgentInput: vi.fn(),
    steerQueuedAgentInput: vi.fn(),
  },
}))

const listChanges = vi.mocked(workerGit.listGitBranchChanges)
const listMarks = vi.mocked(workerGit.listReviewMarks)
const listComments = vi.mocked(workerGit.listReviewDraftComments)
const markFile = vi.mocked(workerGit.markFileReviewed)
const deleteDrafts = vi.mocked(workerGit.deleteReviewDraftComments)
const claimDrafts = vi.mocked(workerGit.claimReviewDraftComments)
const releaseDrafts = vi.mocked(workerGit.releaseReviewDraftComments)
const enqueue = vi.mocked(workerAgentInput.enqueueAgentInput)
const steer = vi.mocked(workerAgentInput.steerQueuedAgentInput)

const KEY = repoKey('w1', '/src/app')

function change(path: string, blobOid: string, linesAdded = 1, linesDeleted = 0): GitBranchChange {
  return create(GitBranchChangeSchema, { path, blobOid, linesAdded, linesDeleted })
}

function comment(id: string, filePath = 'a.ts', revision = 1n): ReviewDraftComment {
  return create(ReviewDraftCommentSchema, { id, filePath, startLine: 1, endLine: 1, side: ReviewCommentSide.NEW, body: id, revision })
}

/** The Worker of the tests: one branch, its marks, and its draft comments. */
let worker: { files: GitBranchChange[], marks: Record<string, string>, comments: ReviewDraftComment[] }

function marksAnswer(marks: Record<string, string>) {
  const rows: ReviewMark[] = Object.entries(marks).map(([filePath, reviewedBlobOid]) => create(ReviewMarkSchema, { filePath, reviewedBlobOid }))
  return create(ListReviewMarksResponseSchema, { marks: rows })
}

beforeEach(() => {
  vi.resetAllMocks()
  worker = { files: [], marks: {}, comments: [] }
  listChanges.mockImplementation(async () => create(ListGitBranchChangesResponseSchema, { repoRoot: '/src/app', branch: 'feat', baseRef: 'main', files: worker.files }))
  listMarks.mockImplementation(async () => marksAnswer(worker.marks))
  listComments.mockImplementation(async () => create(ListReviewDraftCommentsResponseSchema, { comments: worker.comments }))
})

function withStore(body: (h: ReturnType<typeof setup>) => Promise<void>): Promise<void> {
  return createRoot(async (dispose) => {
    try {
      await body(setup())
    }
    finally {
      dispose()
    }
  })
}

function setup() {
  const branches = createBranchChanges()
  const marks = createReviewMarksStore({ branches })
  return { branches, marks, load: async () => {
    branches.watch(new Set([KEY]))
    await settle()
  } }
}

describe('createReviewMarksStore', () => {
  it('counts a file as viewed only while its blob is the viewed one', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1', 5, 2), change('b.ts', 'b2', 10, 0), change('c.ts', 'c1', 3, 3), change('gone.ts', '', 0, 7), change('gone-now.ts', '', 0, 4)]
    worker.marks = { 'a.ts': 'a1', 'b.ts': 'b1', 'gone.ts': '', 'gone-now.ts': 'x', 'reverted.ts': 'r1' }
    expect(h.marks.summaryOf(KEY)).toEqual({ files: 0, viewed: 0, unreviewedLines: 0 })
    await h.load()
    expect(worker.files.map(file => h.marks.stateOf(KEY, file))).toEqual(['viewed', 'changed', 'unviewed', 'viewed', 'changed'])
    expect(h.marks.summaryOf(KEY)).toEqual({ files: 5, viewed: 2, unreviewedLines: 10 + 6 + 4 })
  }))

  it('counts no line that nobody can mark, because the checkout has a detached HEAD', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1', 3, 1)]
    await h.load()
    expect(h.marks.reviewableLinesOf(KEY)).toBe(h.marks.summaryOf(KEY).unreviewedLines)
    expect(h.marks.reviewableLinesOf(KEY)).toBeGreaterThan(0)
    const files = h.branches.get(KEY)!.files
    listChanges.mockResolvedValue(create(ListGitBranchChangesResponseSchema, { branch: '', baseRef: 'main', files }))
    await h.branches.load(KEY)
    expect(h.marks.summaryOf(KEY).unreviewedLines).toBeGreaterThan(0)
    expect(h.marks.reviewableLinesOf(KEY)).toBe(0)
  }))

  it('sends the content that the user saw, and applies the mark at once', () => withStore(async (h) => {
    worker.files = [change('src/a.ts', 'a1', 5)]
    await h.load()
    markFile.mockImplementation(async () => {
      worker.marks = { 'src/a.ts': 'a1' }
      return create(MarkFileReviewedResponseSchema, { mark: { filePath: 'src/a.ts', reviewedBlobOid: 'a1' } })
    })
    await h.marks.setViewed(KEY, 'src/a.ts', 'a1', true)
    expect(markFile).toHaveBeenLastCalledWith('w1', { path: '/src/app/src/a.ts', reviewed: true, expectedBlobOid: 'a1' })
    expect(h.marks.summaryOf(KEY)).toEqual({ files: 1, viewed: 1, unreviewedLines: 0 })

    markFile.mockImplementation(async () => {
      worker.marks = {}
      return create(MarkFileReviewedResponseSchema, {})
    })
    await h.marks.setViewed(KEY, 'src/a.ts', 'a1', false)
    expect(markFile).toHaveBeenLastCalledWith('w1', { path: '/src/app/src/a.ts', reviewed: false, expectedBlobOid: '' })
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
  }))

  it('keeps a mark although a load that started before it answers later', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await h.load()
    const late = deferred<ReturnType<typeof marksAnswer>>()
    listMarks.mockReturnValueOnce(late.promise)
    void h.branches.load(KEY)
    await settle()
    markFile.mockImplementation(async () => {
      worker.marks = { 'a.ts': 'a1' }
      return create(MarkFileReviewedResponseSchema, { mark: { filePath: 'a.ts', reviewedBlobOid: 'a1' } })
    })
    await h.marks.setViewed(KEY, 'a.ts', 'a1', true)
    late.resolve(marksAnswer({}))
    await settle()
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')
  }))

  it('loads the files again when the Worker says that the file changed', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await h.load()
    worker.files = [change('a.ts', 'a2')]
    markFile.mockRejectedValue(new ChannelError('rpc', 'The file changed after you opened it. Look at it again before you mark it.', { code: Code.Aborted }))
    await expect(h.marks.setViewed(KEY, 'a.ts', 'a1', true)).rejects.toThrow('The file changed')
    await settle()
    expect(h.branches.get(KEY)?.files[0]?.blobOid).toBe('a2')
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
  }))

  it('leaves the files alone after another failure', () => withStore(async (h) => {
    await h.load()
    markFile.mockRejectedValue(new ChannelError('rpc', 'offline', { code: Code.Unavailable }))
    await expect(h.marks.setViewed(KEY, 'a.ts', 'a1', true)).rejects.toThrow('offline')
    await settle()
    expect(listChanges).toHaveBeenCalledOnce()
  }))

  it('adds and deletes draft comments', () => withStore(async (h) => {
    worker.comments = [comment('c1')]
    await h.load()
    vi.mocked(workerGit.saveReviewDraftComment).mockImplementation(async () => {
      worker.comments = [...worker.comments, comment('c2')]
      return create(SaveReviewDraftCommentResponseSchema, { comment: comment('c2') })
    })
    const draft = { filePath: 'a.ts', startLine: 3, endLine: 4, side: ReviewCommentSide.OLD, quotedHunk: 'x', body: 'Why?' }
    await h.marks.addComment(KEY, draft)
    expect(workerGit.saveReviewDraftComment).toHaveBeenCalledWith('w1', { path: '/src/app', comment: draft })
    expect(h.marks.commentsOf(KEY).map(c => c.id)).toEqual(['c1', 'c2'])

    vi.mocked(workerGit.deleteReviewDraftComments).mockImplementation(async (_worker, request) => {
      worker.comments = worker.comments.filter(c => !request.ids?.includes(c.id))
      return { $typeName: 'leapmux.v1.DeleteReviewDraftCommentsResponse' }
    })
    await h.marks.deleteComments(KEY, ['c1'])
    expect(h.marks.commentsOf(KEY).map(c => c.id)).toEqual(['c2'])
    await settle()
    expect(h.marks.commentsOf(KEY).map(c => c.id)).toEqual(['c2'])
  }))

  it('keeps the last review when a load fails, and forgets it with the last tab', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    worker.marks = { 'a.ts': 'a1' }
    worker.comments = [comment('c1')]
    await h.load()
    listMarks.mockRejectedValueOnce(new ConnectError('offline', Code.Unavailable))
    await h.branches.load(KEY)
    await settle()
    expect(h.marks.summaryOf(KEY).viewed).toBe(1)

    h.branches.watch(new Set())
    expect(h.marks.commentsOf(KEY)).toEqual([])
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
  }))
})

describe('refresh', () => {
  const OTHER = repoKey('w1', '/src/other')
  const ELSEWHERE = repoKey('w2', '/src/app')
  /** The checkouts whose marks the store asked for since the last call. */
  const asked = () => {
    const keys = listMarks.mock.calls.map(([workerId, { path }]) => `${workerId} ${path}`)
    listMarks.mockClear()
    return keys
  }

  async function follow(h: ReturnType<typeof setup>) {
    listChanges.mockImplementation(async (_workerId, { path }) => create(ListGitBranchChangesResponseSchema, { repoRoot: path!, branch: 'feat', baseRef: 'main', files: worker.files }))
    h.branches.watch(new Set([KEY, OTHER, ELSEWHERE]))
    await settle()
    asked()
  }

  it('shows a mark and a comment that another device or the command line wrote', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await follow(h)
    worker.marks = { 'a.ts': 'a1' }
    worker.comments = [comment('c1')]
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')
    expect(h.marks.commentsOf(KEY).map(({ id }) => id)).toEqual(['c1'])
    expect(listChanges, 'the files of the branch are the same').toHaveBeenCalledTimes(3)

    worker.marks = {}
    worker.comments = []
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
    expect(h.marks.commentsOf(KEY)).toEqual([])
  }))

  it('reads nothing for another repository or another Worker', () => withStore(async (h) => {
    await follow(h)
    h.marks.refresh('w1', { repoRoot: '/src/elsewhere' })
    h.marks.refresh('w3', { repoRoot: '/src/app' })
    await settle()
    expect(asked()).toEqual([])
  }))

  it('reads every checkout of a Worker after a gap in its events, and none that nobody shows', () => withStore(async (h) => {
    await follow(h)
    h.marks.refresh('w1')
    await settle()
    expect(asked()).toEqual(['w1 /src/app', 'w1 /src/other'])
    h.branches.watch(new Set([OTHER]))
    h.marks.refresh('w1')
    await settle()
    expect(asked()).toEqual(['w1 /src/other'])
  }))

  /** The signal of a mark or a comment on `next`, the branch that KEY switched to. */
  const onNext = create(ReviewChangedSchema, { repoRoot: '/src/app', branch: 'next' })

  // The marks and the comments of the new branch arrive before the list of its files, which is slower.
  it('shows a change of the new branch while the files of that branch still load', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await follow(h)
    const files = deferred<ListGitBranchChangesResponse>()
    listChanges.mockReturnValueOnce(files.promise)
    void h.branches.load(KEY)
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
    worker.marks = { 'a.ts': 'a1' }
    worker.comments = [comment('c1')]
    h.marks.refresh('w1', onNext)
    files.resolve(create(ListGitBranchChangesResponseSchema, { repoRoot: '/src/app', branch: 'next', baseRef: 'main', files: worker.files }))
    await settle()
    expect(h.branches.get(KEY)?.branch).toBe('next')
    expect(asked()).toEqual(['w1 /src/app'])
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')
    expect(h.marks.commentsOf(KEY).map(({ id }) => id)).toEqual(['c1'])
  }))

  it('shows a change of the new branch although the files of that branch do not load', () => withStore(async (h) => {
    await follow(h)
    listChanges.mockRejectedValue(new ConnectError('This branch and main have no common history.', Code.FailedPrecondition))
    await h.branches.load(KEY)
    expect(h.branches.get(KEY)).toMatchObject({ branch: 'feat', error: 'This branch and main have no common history.' })
    asked()
    worker.comments = [comment('c1')]
    h.marks.refresh('w1', onNext)
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
    expect(h.marks.commentsOf(KEY).map(({ id }) => id)).toEqual(['c1'])
  }))

  it('reads a checkout whose repository it does not know', () => withStore(async (h) => {
    listChanges.mockRejectedValue(new ConnectError('no default base', Code.FailedPrecondition))
    await h.load()
    asked()
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
  }))
})

describe('sendComments', () => {
  const agent = { agentId: 'agent-1', workerId: 'w2' }
  const ids = (h: ReturnType<typeof setup>) => h.marks.commentsOf(KEY).map(({ id }) => id)
  const message = 'Review comments on the branch feat:\n\n@a.ts, line 1\n\none\n\n@b.ts, line 1\n\ntwo'

  /** The queue of the agent: it holds each message, until a test removes one. */
  let queue: string[]
  /** The comments that one claim of the Worker holds. */
  let claimed: Map<string, string>

  beforeEach(() => {
    queue = []
    claimed = new Map()
    worker.comments = [comment('two', 'b.ts'), comment('one')]
    enqueue.mockImplementation(async (_workerId, { inputId }) => {
      queue.push(inputId!)
      return create(EnqueueAgentInputResponseSchema, { snapshot: { items: [{ id: inputId! }] } })
    })
    let claims = 0
    claimDrafts.mockImplementation(async (_workerId, { ids, agentId }) => {
      if (ids!.some(id => claimed.has(id)))
        throw new ConnectError('Another device or command sends these comments now.', Code.Aborted)
      const comments = worker.comments.filter(({ id }) => ids!.includes(id))
      if (comments.length !== ids!.length)
        throw new ConnectError('Another device or command changed these comments.', Code.Aborted)
      const claimId = `claim-${++claims}`
      for (const id of ids!)
        claimed.set(id, claimId)
      const message = JSON.stringify([agentId, comments.map(({ id, body }) => [id, body])])
      return create(ClaimReviewDraftCommentsResponseSchema, { claimId, branch: 'feat', comments, inputIds: [1, 2, 3].map(n => `${message} ${n}`) })
    })
    releaseDrafts.mockImplementation(async (_workerId, { claimId }) => {
      for (const [id, holder] of claimed) {
        if (holder === claimId)
          claimed.delete(id)
      }
      return {} as never
    })
    deleteDrafts.mockImplementation(async (_workerId, { ids, claimId }) => {
      if (ids!.some(id => claimed.has(id) && claimed.get(id) !== claimId))
        throw new ConnectError('Another device or command sends these comments now.', Code.Aborted)
      worker.comments = worker.comments.filter(({ id }) => !ids!.includes(id))
      await releaseDrafts('w1', { claimId: claimId! })
      return {} as never
    })
  })

  it('sends one message to the agent, and then deletes the drafts', () => withStore(async (h) => {
    await h.load()
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(enqueue).toHaveBeenCalledOnce()
    expect(enqueue).toHaveBeenCalledWith('w2', expect.objectContaining({ agentId: 'agent-1', text: message }), { signal: expect.any(AbortSignal) })
    expect(deleteDrafts).toHaveBeenCalledExactlyOnceWith('w1', {
      ids: ['two', 'one'],
      claimId: 'claim-1',
      expectedRevisions: { two: 1n, one: 1n },
    })
    await settle()
    expect(ids(h)).toEqual([])
    expect(await h.marks.sendComments(KEY, agent)).toBe(0)
    expect(enqueue).toHaveBeenCalledOnce()
  }))

  it('steers the message into the running turn of the agent', () => withStore(async (h) => {
    await h.load()
    enqueue.mockImplementationOnce(async (_workerId, { inputId }) =>
      create(EnqueueAgentInputResponseSchema, { snapshot: { items: [{ id: inputId!, canSteer: true }] } }))
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(steer).toHaveBeenCalledExactlyOnceWith('w2', { agentId: 'agent-1', inputId: enqueue.mock.calls[0]![1].inputId }, { signal: expect.any(AbortSignal) })
  }))

  // Both devices show the same comments, and their users click at the same moment.
  it('delivers once when two devices send at the same time', () => withStore(async (h) => {
    const other = setup()
    await Promise.all([h.load(), other.load()])
    const results = await Promise.allSettled([h.marks.sendComments(KEY, agent), other.marks.sendComments(KEY, { ...agent, agentId: 'agent-2' })])
    expect(results.map(({ status }) => status)).toEqual(['fulfilled', 'rejected'])
    expect(enqueue).toHaveBeenCalledOnce()
    // The deletion wakes the other device, which then sees that nothing is left.
    other.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(ids(other)).toEqual([])
    expect(await other.marks.sendComments(KEY, agent)).toBe(0)
  }))

  it('sends nothing from an old list, and shows the present one', () => withStore(async (h) => {
    await h.load()
    worker.comments = [comment('one'), comment('three')]
    await expect(h.marks.sendComments(KEY, agent)).rejects.toThrow('changed these comments')
    expect(enqueue).not.toHaveBeenCalled()
    await settle()
    expect(ids(h)).toEqual(['one', 'three'])
  }))

  it('sends the present text of a comment', () => withStore(async (h) => {
    await h.load()
    worker.comments = [comment('two', 'b.ts'), create(ReviewDraftCommentSchema, { ...comment('one'), body: 'changed on another device' })]
    await h.marks.sendComments(KEY, agent)
    expect(enqueue.mock.calls[0]?.[1].text).toContain('changed on another device')
  }))

  it('joins a second click to the send that runs', () => withStore(async (h) => {
    await h.load()
    expect(await Promise.all([h.marks.sendComments(KEY, agent), h.marks.sendComments(KEY, agent)])).toEqual([2, 2])
    expect(enqueue).toHaveBeenCalledOnce()
  }))

  /** The Worker takes the next `count` messages, and their answers do not arrive. */
  function loseAnswers(count: number) {
    for (let n = 0; n < count; n++) {
      enqueue.mockImplementationOnce(async (_workerId, { inputId }) => {
        queue.push(inputId!)
        throw new ChannelError('transport', 'the channel closed')
      })
    }
  }

  /** Send, and pass the waits after each lost answer. */
  async function sendPastTheWaits(h: ReturnType<typeof setup>) {
    vi.useFakeTimers()
    try {
      const sent = h.marks.sendComments(KEY, agent)
        .then(count => ({ count }), (error: unknown) => ({ error: (error as Error).message }))
      await vi.advanceTimersByTimeAsync(5000)
      return await sent
    }
    finally {
      vi.useRealTimers()
    }
  }

  // The user can write another comment after a failure, and the next message then has another ID.
  it('sends the same message again after a lost answer, under the same ID', () => withStore(async (h) => {
    await h.load()
    loseAnswers(2)
    expect(await sendPastTheWaits(h)).toEqual({ count: 2 })
    expect(new Set(queue).size).toBe(1)
    expect(claimDrafts).toHaveBeenCalledOnce()
    await settle()
    expect(ids(h)).toEqual([])
  }))

  it('says that the agent can have the comments when no answer arrives, and keeps the drafts', () => withStore(async (h) => {
    await h.load()
    loseAnswers(3)
    expect(await sendPastTheWaits(h)).toEqual({ error: expect.stringContaining('The agent can have the comments already') })
    expect(ids(h)).toEqual(['two', 'one'])
    expect(deleteDrafts).not.toHaveBeenCalled()
    expect(claimed.size, 'the user can send again at once').toBe(0)

    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(new Set(queue).size, 'the agent accepts it only once').toBe(1)
  }))

  it('does not repeat a message that never left, because the Hub says that the Worker is offline', () => withStore(async (h) => {
    await h.load()
    enqueue.mockRejectedValueOnce(new ConnectError('The Worker is offline.', Code.Unavailable))
    await expect(h.marks.sendComments(KEY, agent)).rejects.toThrow('The Worker is offline.')
    expect(enqueue).toHaveBeenCalledOnce()
    expect(claimed.size).toBe(0)
  }))

  it('still warns when the Worker goes offline after a lost answer', () => withStore(async (h) => {
    await h.load()
    loseAnswers(1)
    enqueue.mockRejectedValueOnce(new ConnectError('The Worker is offline.', Code.Unavailable))
      .mockRejectedValueOnce(new ConnectError('The Worker is offline.', Code.Unavailable))
    expect(await sendPastTheWaits(h)).toEqual({ error: expect.stringContaining('The agent can have the comments already') })
  }))

  it('refuses a second agent while the comments go to the first one', () => withStore(async (h) => {
    await h.load()
    const first = h.marks.sendComments(KEY, agent)
    await expect(h.marks.sendComments(KEY, { ...agent, agentId: 'agent-2' })).rejects.toThrow('already go to another agent')
    expect(await first).toBe(2)
    expect(enqueue).toHaveBeenCalledOnce()
  }))

  it('does not repeat a message that the Worker refuses', () => withStore(async (h) => {
    await h.load()
    enqueue.mockRejectedValueOnce(new ChannelError('rpc', 'The agent is closed.', { code: Code.NotFound }))
    await expect(h.marks.sendComments(KEY, agent)).rejects.toThrow('The agent is closed.')
    expect(enqueue).toHaveBeenCalledOnce()
    expect(ids(h)).toEqual(['two', 'one'])
    expect(claimed.size).toBe(0)
  }))

  it('uses the next ID after somebody removed the message from the queue', () => withStore(async (h) => {
    await h.load()
    // The first message is neither in the queue nor in the transcript.
    enqueue.mockResolvedValueOnce(create(EnqueueAgentInputResponseSchema, { snapshot: {} }))
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(enqueue).toHaveBeenCalledTimes(2)
    expect(queue).toEqual([enqueue.mock.calls[1]?.[1].inputId])
    expect(queue[0]).not.toBe(enqueue.mock.calls[0]?.[1].inputId)
  }))

  it('hides the drafts whose deletion failed, and deletes them later without a second send', () => withStore(async (h) => {
    await h.load()
    deleteDrafts.mockRejectedValueOnce(new Error('the channel closed'))
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(ids(h)).toEqual([])

    // A new comment is not one of the sent ones.
    worker.comments.push(comment('three', 'c.ts'))
    await h.branches.load(KEY)
    await settle()
    expect(deleteDrafts).toHaveBeenCalledTimes(2)
    expect(deleteDrafts).toHaveBeenLastCalledWith('w1', {
      ids: ['two', 'one'],
      claimId: 'claim-1',
      expectedRevisions: { two: 1n, one: 1n },
    })
    expect(ids(h)).toEqual(['three'])
    expect(worker.comments.map(({ id }) => id)).toEqual(['three'])
    expect(enqueue).toHaveBeenCalledOnce()
  }))

  it('shows what another device changed during a send whose deletion fails', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await h.load()
    const late = deferred<ReturnType<typeof marksAnswer>>()
    listMarks.mockReturnValueOnce(late.promise)
    worker.marks = { 'a.ts': 'a1' }
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    deleteDrafts.mockRejectedValueOnce(new Error('the channel closed'))
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    late.resolve(marksAnswer(worker.marks))
    await settle()
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')
  }))

  it('does not repeat a deletion without end while the Worker refuses it', () => withStore(async (h) => {
    await h.load()
    deleteDrafts.mockRejectedValue(new Error('the channel closed'))
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    for (let i = 0; i < 10; i++)
      await settle()
    expect(deleteDrafts, 'once in the send, and once in the load after it').toHaveBeenCalledTimes(2)
    expect(ids(h)).toEqual([])
  }))

  it('remembers an earlier message whose drafts still wait for their deletion', () => withStore(async (h) => {
    await h.load()
    const deletes = deleteDrafts.getMockImplementation()!
    deleteDrafts.mockRejectedValue(new Error('the channel closed'))
    await h.marks.sendComments(KEY, agent)
    // The user writes another comment and sends it, and each load until then fails to delete the drafts.
    vi.mocked(workerGit.saveReviewDraftComment).mockResolvedValueOnce(create(SaveReviewDraftCommentResponseSchema, { comment: comment('three', 'c.ts') }))
    worker.comments.push(comment('three', 'c.ts'))
    await h.marks.addComment(KEY, comment('', 'c.ts'))
    await settle()
    expect(ids(h)).toEqual(['three'])
    deleteDrafts.mockClear()
    deleteDrafts.mockImplementation(deletes)
    expect(await h.marks.sendComments(KEY, agent)).toBe(1)
    // Each message has its own claim, and the Worker deletes a comment only for the claim that holds it.
    expect(deleteDrafts.mock.calls.map(([, request]) => request)).toEqual(expect.arrayContaining([
      { ids: ['two', 'one'], claimId: 'claim-1', expectedRevisions: { two: 1n, one: 1n } },
      { ids: ['three'], claimId: 'claim-2', expectedRevisions: { three: 1n } },
    ]))
    expect(ids(h)).toEqual([])
    expect(enqueue.mock.calls[1]?.[1].text).toContain('c.ts')
    expect(enqueue.mock.calls[1]?.[1].text).not.toContain('a.ts')
  }))

  it('remembers what it sent while no tab shows the checkout', () => withStore(async (h) => {
    await h.load()
    deleteDrafts.mockRejectedValueOnce(new Error('the channel closed'))
    await h.marks.sendComments(KEY, agent)
    h.branches.watch(new Set())
    await h.load()
    expect(ids(h)).toEqual([])
    expect(worker.comments).toEqual([])
  }))

  it('sends the comments although the first list of the branch failed', () => withStore(async (h) => {
    listChanges.mockRejectedValue(new ConnectError('This repository has no default base branch. Choose a base branch.', Code.FailedPrecondition))
    await h.load()
    expect(h.branches.get(KEY)).toMatchObject({ branch: '', error: 'This repository has no default base branch. Choose a base branch.' })
    expect(await h.marks.sendComments(KEY, agent)).toBe(2)
    expect(enqueue).toHaveBeenCalledOnce()
    expect(ids(h)).toEqual([])
  }))

  it('sends nothing on a detached HEAD, and gives the reason of the Worker', () => withStore(async (h) => {
    listChanges.mockResolvedValue(create(ListGitBranchChangesResponseSchema, { branch: '', baseRef: 'main' }))
    await h.load()
    claimDrafts.mockRejectedValue(new ChannelError('rpc', 'Check out a branch to review it.', { code: Code.FailedPrecondition }))
    await expect(h.marks.sendComments(KEY, agent)).rejects.toThrow('Check out a branch to review it.')
    expect(enqueue).not.toHaveBeenCalled()
  }))
})

describe('fileOfCheckout', () => {
  it('uses the separator of the Worker', () => {
    expect(fileOfCheckout(repoKey('w1', '/src/app'), 'a/b.ts')).toBe('/src/app/a/b.ts')
    expect(fileOfCheckout(repoKey('w1', '/'), 'b.ts')).toBe('/b.ts')
    expect(fileOfCheckout(repoKey('w1', 'C:\\src'), 'a/b.ts')).toBe('C:\\src\\a\\b.ts')
  })
})

describe('fileInCheckout', () => {
  it('gives the path as Git writes it, and nothing for a file outside', () => {
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/app/a/b.ts')).toBe('a/b.ts')
    expect(fileInCheckout(repoKey('w1', 'C:\\src'), 'C:\\src\\a\\b.ts')).toBe('a/b.ts')
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/apple/b.ts')).toBeUndefined()
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/app')).toBeUndefined()
    expect(fileInCheckout(repoKey('w1', '/src/app'), '')).toBeUndefined()
  })
})
