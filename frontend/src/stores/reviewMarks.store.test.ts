import type { GitBranchChange, ReviewMark } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerGit } from '~/api/workerRpc'
import {
  GitBranchChangeSchema,
  ListGitBranchChangesResponseSchema,
  ListReviewMarksResponseSchema,
  MarkFileReviewedResponseSchema,
  ReviewMarkSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import { ChannelError } from '~/lib/channelError'
import { createBranchChanges } from '~/stores/branchChanges'
import { repoKey } from '~/stores/repoGit'
import { deferred, settle } from '~/test-support/async'
import { createReviewMarksStore, fileInCheckout, fileOfCheckout } from './reviewMarks.store'

vi.mock('~/api/workerRpc', () => ({
  workerGit: {
    listGitBranchChanges: vi.fn(),
    listReviewMarks: vi.fn(),
    markFileReviewed: vi.fn(),
  },
}))

const listChanges = vi.mocked(workerGit.listGitBranchChanges)
const listMarks = vi.mocked(workerGit.listReviewMarks)
const markFile = vi.mocked(workerGit.markFileReviewed)

const KEY = repoKey('w1', '/src/app')

function change(path: string, blobOid: string, linesAdded = 1, linesDeleted = 0): GitBranchChange {
  return create(GitBranchChangeSchema, { path, blobOid, linesAdded, linesDeleted })
}

let worker: { files: GitBranchChange[], marks: Record<string, string> }

function marksAnswer(marks: Record<string, string>) {
  const rows: ReviewMark[] = Object.entries(marks).map(([filePath, reviewedBlobOid]) =>
    create(ReviewMarkSchema, { filePath, reviewedBlobOid }),
  )
  return create(ListReviewMarksResponseSchema, { marks: rows })
}

beforeEach(() => {
  vi.resetAllMocks()
  worker = { files: [], marks: {} }
  listChanges.mockImplementation(async () =>
    create(ListGitBranchChangesResponseSchema, { repoRoot: '/src/app', branch: 'feat', baseRef: 'main', files: worker.files }),
  )
  listMarks.mockImplementation(async () => marksAnswer(worker.marks))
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
  return {
    branches,
    marks,
    load: async () => {
      branches.watch(new Set([KEY]))
      await settle()
    },
  }
}

describe('createReviewMarksStore', () => {
  it('counts a file as viewed only while its blob is the viewed one', () => withStore(async (h) => {
    worker.files = [
      change('a.ts', 'a1', 5, 2),
      change('b.ts', 'b2', 10, 0),
      change('c.ts', 'c1', 3, 3),
      change('gone.ts', '', 0, 7),
      change('gone-now.ts', '', 0, 4),
    ]
    worker.marks = { 'a.ts': 'a1', 'b.ts': 'b1', 'gone.ts': '', 'gone-now.ts': 'x', 'reverted.ts': 'r1' }
    expect(h.marks.summaryOf(KEY)).toEqual({ files: 0, viewed: 0, unreviewedLines: 0 })
    expect(h.marks.marksSettled(KEY)).toBe(false)
    await h.load()
    expect(h.marks.marksSettled(KEY)).toBe(true)
    expect(worker.files.map(file => h.marks.stateOf(KEY, file))).toEqual(['viewed', 'changed', 'unviewed', 'viewed', 'changed'])
    expect(h.marks.summaryOf(KEY)).toEqual({ files: 5, viewed: 2, unreviewedLines: 10 + 6 + 4 })
  }))

  it('tracks marksSettled across initial load, failure, and drop', () => withStore(async (h) => {
    const pending = deferred<ReturnType<typeof marksAnswer>>()
    listMarks.mockReturnValueOnce(pending.promise)
    h.branches.watch(new Set([KEY]))
    await settle()
    expect(h.marks.marksSettled(KEY)).toBe(false)

    pending.reject(new ConnectError('offline', Code.Unavailable))
    await settle()
    expect(h.marks.marksSettled(KEY)).toBe(true)

    h.branches.watch(new Set())
    expect(h.marks.marksSettled(KEY)).toBe(false)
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

  it('keeps the last review when a load fails, and forgets it with the last tab', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    worker.marks = { 'a.ts': 'a1' }
    await h.load()
    listMarks.mockRejectedValueOnce(new ConnectError('offline', Code.Unavailable))
    await h.branches.load(KEY)
    await settle()
    expect(h.marks.summaryOf(KEY).viewed).toBe(1)

    h.branches.watch(new Set())
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
  }))
})

describe('refresh', () => {
  const OTHER = repoKey('w1', '/src/other')
  const ELSEWHERE = repoKey('w2', '/src/app')
  const asked = () => {
    const keys = listMarks.mock.calls.map(([workerId, { path }]) => `${workerId} ${path}`)
    listMarks.mockClear()
    return keys
  }

  async function follow(h: ReturnType<typeof setup>) {
    listChanges.mockImplementation(async (_workerId, { path }) =>
      create(ListGitBranchChangesResponseSchema, { repoRoot: path!, branch: 'feat', baseRef: 'main', files: worker.files }),
    )
    h.branches.watch(new Set([KEY, OTHER, ELSEWHERE]))
    await settle()
    asked()
  }

  it('reloads marks when another device or the command line changes a repo', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await follow(h)
    worker.marks = { 'a.ts': 'a1' }
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')

    worker.marks = {}
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('unviewed')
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
    expect(asked().toSorted()).toEqual(['w1 /src/app', 'w1 /src/other'])
    h.branches.watch(new Set([OTHER]))
    h.marks.refresh('w1')
    await settle()
    expect(asked()).toEqual(['w1 /src/other'])
  }))

  it('reloads marks for a new branch while the branch file list is still loading', () => withStore(async (h) => {
    worker.files = [change('a.ts', 'a1')]
    await follow(h)
    const files = deferred<ReturnType<typeof create<typeof ListGitBranchChangesResponseSchema>>>()
    listChanges.mockReturnValueOnce(files.promise)
    void h.branches.load(KEY)
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
    worker.marks = { 'a.ts': 'a1' }
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    files.resolve(create(ListGitBranchChangesResponseSchema, { repoRoot: '/src/app', branch: 'next', baseRef: 'main', files: worker.files }))
    await settle()
    expect(h.branches.get(KEY)?.branch).toBe('next')
    expect(asked()).toEqual(['w1 /src/app'])
    expect(h.marks.stateOf(KEY, worker.files[0]!)).toBe('viewed')
  }))

  it('reads a checkout whose repository it does not know yet', () => withStore(async (h) => {
    listChanges.mockRejectedValue(new ConnectError('no default base', Code.FailedPrecondition))
    await h.load()
    asked()
    h.marks.refresh('w1', { repoRoot: '/src/app' })
    await settle()
    expect(asked()).toEqual(['w1 /src/app'])
  }))
})

describe('checkout path helpers', () => {
  it('joins and relativizes POSIX and Windows paths, including root, prefix overlap, and empty path edge cases', () => {
    expect(fileOfCheckout(repoKey('w1', '/src/app'), 'dir/a.ts')).toBe('/src/app/dir/a.ts')
    expect(fileOfCheckout(repoKey('w1', '/'), 'b.ts')).toBe('/b.ts')
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/app/dir/a.ts')).toBe('dir/a.ts')
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/apple/dir/a.ts')).toBeUndefined()
    expect(fileInCheckout(repoKey('w1', '/src/app'), '/src/app')).toBeUndefined()
    expect(fileInCheckout(repoKey('w1', '/src/app'), '')).toBeUndefined()
    expect(fileInCheckout(repoKey('w1', '/other/a.ts'), '/other/a.ts')).toBeUndefined()
    expect(fileOfCheckout(repoKey('w1', 'C:\\src\\app'), 'dir/a.ts')).toBe('C:\\src\\app\\dir\\a.ts')
    expect(fileInCheckout(repoKey('w1', 'C:\\src\\app'), 'C:\\src\\app\\dir\\a.ts')).toBe('dir/a.ts')
  })
})
