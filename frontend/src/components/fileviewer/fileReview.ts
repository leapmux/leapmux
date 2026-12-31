import type { Accessor } from 'solid-js'
import type { GitBranchChange } from '~/generated/proto/leapmux/v1/git_pb'
import type { RepoGitStore, RepoKey } from '~/stores/repoGit'
import type { FileReviewState, ReviewMarksStore, ReviewSummary } from '~/stores/reviewMarks.store'
import { createMemo } from 'solid-js'
import { isHeadDetached } from '~/stores/branchChanges'
import { fileInCheckout } from '~/stores/reviewMarks.store'

/** The Worker answers a review request on a detached HEAD with the same sentence. */
const DETACHED_HEAD = 'Check out a branch to review it.'

/** The viewed-file mark review state of one file inside its branch review. */
export interface FileReview {
  /** What the branch changes in the file, or undefined when it leaves the file alone. */
  change: Accessor<GitBranchChange | undefined>
  state: Accessor<FileReviewState>
  /** Whether `listReviewMarks` has settled at least once for this checkout. */
  marksSettled: Accessor<boolean>
  /** The blob that the user viewed, `''` for a deletion, or undefined without a mark. */
  viewedBlob: Accessor<string | undefined>
  /** Why marking as viewed is disabled, or undefined. */
  disabledReason: Accessor<string | undefined>
  /** The whole branch. */
  summary: Accessor<ReviewSummary>
  /** Why loading the branch changes failed, or empty. */
  error?: Accessor<string> | undefined
  setViewed: (viewed: boolean) => Promise<void>
  /** Read the branch again, because the file differs from the one that it describes. */
  refresh: () => void
}

/** The mark review state of the shown file, or undefined while the branch of its checkout is not known. */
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
      marksSettled: () => marks.marksSettled(key),
      state: createMemo(() => marks.stateOf(key, change() ?? { path: file, blobOid: '' })),
      disabledReason: () => isHeadDetached(branch())
        ? DETACHED_HEAD
        : undefined,
      summary: createMemo(() => marks.summaryOf(key)),
      error: () => branch()?.error ?? '',
      setViewed: viewed => marks.setViewed(key, file, change()?.blobOid ?? '', viewed),
      refresh: () => void branches.load(key),
    } satisfies FileReview
  })
}
