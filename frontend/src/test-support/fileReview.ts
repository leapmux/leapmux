import type { MessageInitShape } from '@bufbuild/protobuf'
import type { FileReview } from '~/components/fileviewer/fileReview'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileReviewState, ReviewSummary } from '~/stores/reviewMarks.store'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { vi } from 'vitest'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { GitBranchChangeSchema, ReviewCommentAnchorSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'

export function reviewDraft(init: MessageInitShape<typeof ReviewDraftCommentSchema> = {}): ReviewDraftComment {
  const defaultAnchor = create(ReviewCommentAnchorSchema, {
    target: {
      case: 'fileDiff' as const,
      value: {
        filePath: 'notes.txt',
        side: ReviewCommentSide.NEW,
        oldStartLine: 0,
        oldEndLine: 0,
        newStartLine: 1,
        newEndLine: 1,
      },
    },
  })
  return create(ReviewDraftCommentSchema, {
    repoRoot: '/repo',
    branchName: 'feat',
    anchor: defaultAnchor,
    body: 'Draft note.',
    createdAtMs: 1n,
    revision: 1n,
    ...init,
  })
}

/** The mark review of a modified file `notes.txt`, whose answers a test sets. */
export function fakeFileReview(init: {
  state?: FileReviewState
  marksSettled?: boolean
  viewedBlob?: string
  disabledReason?: string
  error?: string
  /** `null` is a file that the branch leaves alone. */
  change?: MessageInitShape<typeof GitBranchChangeSchema> | null
  summary?: ReviewSummary
} = {}) {
  const [state, setState] = createSignal<FileReviewState>(init.state ?? 'unviewed')
  const [settled, setSettled] = createSignal(init.marksSettled ?? true)
  const change = init.change === null
    ? undefined
    : create(GitBranchChangeSchema, { path: 'notes.txt', blobOid: 'b'.repeat(40), status: GitFileStatusCode.MODIFIED, linesAdded: 1, ...init.change })
  const review = {
    change: () => change,
    state,
    marksSettled: settled,
    viewedBlob: () => init.viewedBlob,
    disabledReason: () => init.disabledReason,
    error: () => init.error ?? '',
    summary: () => init.summary ?? { files: 1, viewed: 0, unreviewedLines: 1 },
    setViewed: vi.fn(async (viewed: boolean) => {
      setState(viewed ? 'viewed' : 'unviewed')
    }),
    refresh: vi.fn(),
  } satisfies FileReview
  return { review, setState, setMarksSettled: setSettled }
}
