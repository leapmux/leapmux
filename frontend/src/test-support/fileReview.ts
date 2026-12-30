import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FileReview, NewFileComment } from '~/components/fileviewer/fileReview'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileReviewState, ReviewSummary } from '~/stores/reviewMarks.store'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { vi } from 'vitest'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { GitBranchChangeSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'

export function reviewDraft(init: MessageInitShape<typeof ReviewDraftCommentSchema>): ReviewDraftComment {
  return create(ReviewDraftCommentSchema, { filePath: 'notes.txt', startLine: 1, endLine: 1, side: ReviewCommentSide.NEW, ...init })
}

/** The review of a modified file `notes.txt`, whose answers a test sets. */
export function fakeFileReview(init: {
  state?: FileReviewState
  viewedBlob?: string
  disabledReason?: string
  error?: string
  /** `null` is a file that the branch leaves alone. */
  change?: MessageInitShape<typeof GitBranchChangeSchema> | null
  drafts?: readonly ReviewDraftComment[]
  summary?: ReviewSummary
} = {}) {
  const [state, setState] = createSignal<FileReviewState>(init.state ?? 'unviewed')
  const [drafts, setDrafts] = createSignal(init.drafts ?? [])
  const change = init.change === null
    ? undefined
    : create(GitBranchChangeSchema, { path: 'notes.txt', blobOid: 'b'.repeat(40), status: GitFileStatusCode.MODIFIED, linesAdded: 1, ...init.change })
  const review = {
    change: () => change,
    state,
    viewedBlob: () => init.viewedBlob,
    disabledReason: () => init.disabledReason,
    error: () => init.error ?? '',
    summary: () => init.summary ?? { files: 1, viewed: 0, unreviewedLines: 1 },
    drafts,
    draftCount: () => drafts().length,
    setViewed: vi.fn(async (viewed: boolean) => {
      setState(viewed
        ? 'viewed'
        : 'unviewed')
    }),
    addComment: vi.fn(async (comment: NewFileComment) => {
      setDrafts(current => [...current, reviewDraft({ ...comment, id: `draft-${current.length + 1}` })])
    }),
    deleteComment: vi.fn(async (id: string) => {
      setDrafts(current => current.filter(draft => draft.id !== id))
    }),
    send: vi.fn(async () => {
      const count = drafts().length
      setDrafts([])
      return count
    }),
    refresh: vi.fn(),
  } satisfies FileReview
  return { review, setState, setDrafts }
}
