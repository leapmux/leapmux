import type { BranchGitState, CommitLoss, GitBranchEntry, InspectBranchDeletionResponse, WorktreeRemovalVerdict } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { BranchGitStateSchema, CommitLossSchema, GitCommitComparisonBasis, GitCommitComparisonSchema, GitPublicationSchema, GitPublicationState, WorktreeRemovalForceReasonsSchema, WorktreeRemovalVerdictSchema } from '~/generated/proto/leapmux/v1/git_pb'

/**
 * The loss of `commitCount` commits of `branch`, in the words of the Worker. 0
 * is the loss that the Worker could not count.
 */
export function makeCommitLoss(commitCount: number, branch = 'doomed'): CommitLoss {
  return create(CommitLossSchema, {
    commitCount,
    reason: commitCount === 0
      ? `The Worker could not check whether another branch, a tag, or a remote holds the commits of branch "${branch}"`
      : `Branch "${branch}" has ${commitCount} ${commitCount === 1
        ? 'commit'
        : 'commits'} that no other branch, tag, or remote holds`,
  })
}

/** A `commitLoss` also adds its sentence to the force reasons, as the Worker does. */
export function makeWorktreeRemovalVerdict(
  blockedReason?: string,
  forceReasons: readonly string[] = [],
  commitLoss?: CommitLoss,
): WorktreeRemovalVerdict | undefined {
  if (blockedReason) {
    return create(WorktreeRemovalVerdictSchema, {
      state: { case: 'blockedReason', value: blockedReason },
    })
  }
  if (forceReasons.length > 0 || commitLoss) {
    return create(WorktreeRemovalVerdictSchema, {
      state: {
        case: 'forceRequired',
        value: create(WorktreeRemovalForceReasonsSchema, {
          reasons: commitLoss
            ? [...forceReasons, commitLoss.reason]
            : [...forceReasons],
          ...(commitLoss
            ? { commitLoss }
            : {}),
        }),
      },
    })
  }
  return undefined
}

/**
 * Fixtures for the git inspect responses the branch dialogs drive.
 *
 * The suites that render the branch dialogs drive the same RPC shapes:
 * `DeleteBranchDialog.test.tsx` renders the dialog directly, and
 * `AppShellDialogs.test.tsx` and `AppShellDialogs.reviewedWorktree.test.tsx`
 * render it through the real `<Show>` composition. They held byte-identical
 * copies of these builders, and the second copy dropped the worktree
 * conventions that the first one documents, so each suite had to re-encode
 * them at the call site. One home keeps the worker contract in one place.
 */

export function makeBranches(names: string[]): GitBranchEntry[] {
  return names.map(name => ({
    $typeName: 'leapmux.v1.GitBranchEntry',
    name,
    isRemote: false,
  } as GitBranchEntry))
}

export type BranchGitFixture = Partial<Omit<BranchGitState, '$typeName'>> & {
  unpushedCommitCount?: number
}

export function splitBranchGitFixture<T extends BranchGitFixture>(overrides: T) {
  const {
    diffAdded = 0,
    diffDeleted = 0,
    diffUntracked = 0,
    unpushedCommitCount = 0,
    hasUncommittedChanges = false,
    upstreamExists = true,
    remoteBranchMissing = false,
    originExists = true,
    canPush = false,
    comparison,
    publication,
    ...rest
  } = overrides
  const basis = upstreamExists && !remoteBranchMissing
    ? GitCommitComparisonBasis.UPSTREAM
    : GitCommitComparisonBasis.FETCHED_ORIGIN
  const publicationState = !upstreamExists || remoteBranchMissing
    ? GitPublicationState.NOT_FETCHED
    : unpushedCommitCount === 0
      ? GitPublicationState.UP_TO_DATE
      : GitPublicationState.DIFFERENT
  const gitState = create(BranchGitStateSchema, {
    diffAdded,
    diffDeleted,
    diffUntracked,
    hasUncommittedChanges,
    upstreamExists,
    remoteBranchMissing,
    originExists,
    canPush,
    comparison: comparison ?? create(GitCommitComparisonSchema, {
      basis,
      result: { case: 'aheadCount', value: unpushedCommitCount },
    }),
    ...(publication || canPush
      ? {
          publication: publication ?? create(GitPublicationSchema, {
            destinationRef: 'refs/heads/feature',
            state: publicationState,
          }),
        }
      : {}),
  })
  return { gitState, rest }
}

export function makeInspectResp(overrides: Partial<InspectBranchDeletionResponse> & BranchGitFixture & {
  branchNames?: string[]
  worktreeRemovalBlockedReason?: string
  worktreeRemovalForceReasons?: string[]
} = {}): InspectBranchDeletionResponse {
  const {
    gitState: defaultGitState,
    rest: {
      gitState,
      branchNames,
      branches,
      worktreeRemovalBlockedReason,
      worktreeRemovalForceReasons,
      worktreeRemovalVerdict,
      ...rest
    },
  } = splitBranchGitFixture(overrides)
  // Default non-worktree responses include a picker list (the doomed
  // branch is in there too — the dialog filters it out). The worktree
  // path leaves `branches` empty to mirror the worker's contract.
  const isWorktree = rest.isWorktree ?? false
  const defaultBranches: GitBranchEntry[] = isWorktree
    ? []
    : makeBranches(['main', 'doomed'])
  // The Worker repeats the loss of a linked worktree in its verdict.
  const verdict = worktreeRemovalVerdict ?? makeWorktreeRemovalVerdict(
    worktreeRemovalBlockedReason,
    worktreeRemovalForceReasons,
    isWorktree
      ? rest.commitLoss
      : undefined,
  )
  const hasBlockedReason = verdict?.state.case === 'blockedReason' && Boolean(verdict.state.value)
  return {
    $typeName: 'leapmux.v1.InspectBranchDeletionResponse',
    isWorktree,
    worktreePath: '',
    removalSelectionId: isWorktree && !hasBlockedReason
      ? 'reviewed-worktree'
      : '',
    // Worktree responses thread the DB row id so the dialog can tell a
    // tracked worktree from an untracked one; non-worktree leaves it empty.
    worktreeId: isWorktree ? 'wt-1' : '',
    branchName: 'doomed',
    reviewedTip: isWorktree
      ? ''
      : 'a'.repeat(40),
    branches: branches ?? (branchNames
      ? makeBranches(branchNames)
      : defaultBranches),
    gitState: gitState ?? defaultGitState,
    ...(verdict !== undefined
      ? { worktreeRemovalVerdict: verdict }
      : {}),
    ...rest,
  } as InspectBranchDeletionResponse
}
