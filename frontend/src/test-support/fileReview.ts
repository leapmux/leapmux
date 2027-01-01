import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { FileSideChat } from '~/components/fileviewer/fileCards'
import type { FileReview } from '~/components/fileviewer/fileReview'
import type { FileViewerComments } from '~/components/fileviewer/fileViewerComments'
import type { FileReviewJump } from '~/components/review/reviewJump'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileView, ShownFileView } from '~/lib/anchorPlacement'
import type { DraftCommentsStore } from '~/stores/draftComments.store'
import type { FileReviewState, ReviewSummary } from '~/stores/reviewMarks.store'
import type { UnsavedComment } from '~/stores/unsavedComments'
import { create } from '@bufbuild/protobuf'
import { createSignal } from 'solid-js'
import { vi } from 'vitest'
import { fileCards } from '~/components/fileviewer/fileCards'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { GitBranchChangeSchema, ReviewCommentAnchorSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { createUnsavedComments } from '~/stores/unsavedComments'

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

/** What a file viewer shows, for a test that mounts only one of its views. */
function shownFileView(view: FileView, over: Partial<ShownFileView> = {}): () => ShownFileView {
  const shown = { view, baseRef: '', isReviewGone: false, ...over }
  return () => shown
}

/** What a file viewer gives to the view that it shows, for a test that mounts only that view. */
export function fileViewerComments(view: FileView, init: {
  comments?: Accessor<readonly ReviewDraftComment[]>
  sideChats?: Accessor<readonly FileSideChat[]>
  newComment?: UnsavedComment<SelectionCommentTarget>
} = {}): FileViewerComments {
  const { comments = () => [], sideChats, newComment } = init
  const shownView = shownFileView(view)
  return {
    workerId: () => 'w-1',
    draftComments: comments,
    cards: () => fileCards(shownView(), { comments: comments(), sideChats: sideChats?.(), newAnchor: newComment?.target()?.anchor }),
    shownView,
    onSaveNewComment: async () => true,
    ...(newComment ? { newComment: () => newComment } : {}),
  }
}

/** The jump of the Draft Comments drawer to a comment. */
export function commentJump(comment: ReviewDraftComment, nonce: number): FileReviewJump {
  return { target: { kind: 'comment', id: comment.id, anchor: comment.anchor }, nonce }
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

/** Shared test stub for `DraftCommentsStore` so component tests override only the methods they exercise. */
export function fakeDraftCommentsStore(overrides: Partial<DraftCommentsStore> = {}): DraftCommentsStore {
  return {
    unsavedComments: createUnsavedComments(),
    allDrafts: () => [],
    draftCount: () => 0,
    draftsForFile: () => [],
    draftsForArtifact: () => [],
    draftsForChat: () => [],
    offlineDraftWorkers: () => [],
    getAttachment: vi.fn(),
    addComment: vi.fn(),
    updateComment: vi.fn(),
    editComment: vi.fn(),
    deleteComment: vi.fn(),
    writableAgents: () => [],
    selectedTargetAgentId: () => undefined,
    setSelectedTargetAgentId: vi.fn(),
    resolvedTargetAgent: () => undefined,
    unsupportedAttachmentsFor: () => [],
    sending: () => false,
    sendDrafts: vi.fn(),
    refresh: vi.fn(),
    clearAll: vi.fn(),
    reportOverlayAnchors: vi.fn(),
    clearOverlayAnchors: vi.fn(),
    isAnchorMoved: () => false,
    ...overrides,
  } as unknown as DraftCommentsStore
}
