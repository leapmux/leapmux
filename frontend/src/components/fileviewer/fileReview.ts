import type { Accessor } from 'solid-js'
import type { AgentSelectionDestination } from '~/components/common/selectionDestination'
import type { GitBranchChange, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { RepoGitStore, RepoKey } from '~/stores/repoGit'
import type { FileReviewState, NewReviewComment, ReviewMarksStore, ReviewSummary } from '~/stores/reviewMarks.store'
import { createMemo } from 'solid-js'
import { compareReviewComments } from '~/lib/reviewMessage'
import { isHeadDetached } from '~/stores/branchChanges'
import { fileInCheckout } from '~/stores/reviewMarks.store'

/** The Worker answers a review request on a detached HEAD with the same sentence. */
const DETACHED_HEAD = 'Check out a branch to review it.'

/** A comment on the file that the viewer shows. */
export type NewFileComment = Omit<NewReviewComment, 'filePath'>

/** The review of one file, inside the review of the branch that the checkout has. */
export interface FileReview {
  /** What the branch changes in the file, or undefined when it leaves the file alone. */
  change: Accessor<GitBranchChange | undefined>
  state: Accessor<FileReviewState>
  /** The blob that the user viewed, `''` for a deletion, or undefined without a mark. */
  viewedBlob: Accessor<string | undefined>
  /** Why the review is off, or undefined. */
  disabledReason: Accessor<string | undefined>
  /** The whole branch. */
  summary: Accessor<ReviewSummary>
  /** Why loading the branch changes failed, or empty. */
  error?: Accessor<string> | undefined
  /** The drafts on this file, in the order of its lines. */
  drafts: Accessor<readonly ReviewDraftComment[]>
  /** The drafts on every file of the branch, which one message sends. */
  draftCount: Accessor<number>
  setViewed: (viewed: boolean) => Promise<void>
  addComment: (comment: NewFileComment) => Promise<void>
  deleteComment: (id: string) => Promise<void>
  /** Send the drafts of the branch, and answer how many the agent has. */
  send: (to: Pick<AgentSelectionDestination, 'agentId' | 'workerId'>) => Promise<number>
  /** Read the branch again, because the file differs from the one that it describes. */
  refresh: () => void
}

/** The review of the shown file, or undefined while the branch of its checkout is not known. */
export function createFileReview(deps: {
  marks: ReviewMarksStore
  branches: Pick<RepoGitStore['branches'], 'get' | 'load'>
  checkout: Accessor<RepoKey | undefined>
  filePath: Accessor<string>
}): Accessor<FileReview | undefined> {
  const { marks, branches } = deps
  const target = createMemo(() => {
    const key = deps.checkout()
    const file = key && branches.get(key) && fileInCheckout(key, deps.filePath())
    return file
      ? { key, file }
      : undefined
  }, undefined, { equals: (a, b) => a?.key === b?.key && a?.file === b?.file })

  return createMemo(() => {
    const shown = target()
    if (!shown)
      return undefined
    const { key, file } = shown
    const branch = () => branches.get(key)
    const change = createMemo(() => branch()?.files.find(({ path }) => path === file))
    const viewedBlob = () => marks.viewedBlobOf(key, file)
    return {
      change,
      viewedBlob,
      state: createMemo(() => marks.stateOf(key, change() ?? { path: file, blobOid: '' })),
      disabledReason: () => isHeadDetached(branch())
        ? DETACHED_HEAD
        : undefined,
      summary: createMemo(() => marks.summaryOf(key)),
      error: () => branch()?.error ?? '',
      drafts: createMemo(() => marks.commentsOf(key).filter(({ filePath }) => filePath === file).toSorted(compareReviewComments)),
      draftCount: () => marks.commentsOf(key).length,
      setViewed: viewed => marks.setViewed(key, file, change()?.blobOid ?? '', viewed),
      addComment: comment => marks.addComment(key, { ...comment, filePath: file }),
      deleteComment: id => marks.deleteComments(key, [id]),
      send: ({ agentId, workerId }) => marks.sendComments(key, { agentId, workerId }),
      refresh: () => void branches.load(key),
    } satisfies FileReview
  })
}
