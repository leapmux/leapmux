import type { BranchGitState, GitBranchEntry, InspectBranchDeletionResponse, InspectWorktreeRemovalResponse } from '~/generated/proto/leapmux/v1/git_pb'
import { create } from '@bufbuild/protobuf'
import { BranchGitStateSchema, GitCommitComparisonBasis, GitCommitComparisonSchema, GitPublicationSchema, GitPublicationState, InspectWorktreeRemovalResponseSchema } from '~/generated/proto/leapmux/v1/git_pb'

/**
 * Fixtures for the git inspect responses the branch dialogs drive.
 *
 * Two suites drive the same RPC shapes: `DeleteBranchDialog.test.tsx` renders
 * the dialog directly, and `AppShellDialogs.test.tsx` renders it through the
 * real `<Show>` composition. They held byte-identical copies of these
 * builders, and the second copy dropped the worktree conventions that the
 * first one documents, so each suite had to re-encode them at the call site.
 * One home keeps the worker contract in one place.
 */

/**
 * The removal preflight's verdict. An empty reason is the normal answer, so it
 * is the default: a fixture that blocks by accident disables Delete for every
 * case that did not ask for it.
 */
export function makeWorktreeRemovalResp(blockedReason = ''): InspectWorktreeRemovalResponse {
  return create(InspectWorktreeRemovalResponseSchema, { blockedReason })
}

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
} = {}): InspectBranchDeletionResponse {
  const { gitState: defaultGitState, rest: { gitState, branchNames, branches, ...rest } } = splitBranchGitFixture(overrides)
  // Default non-worktree responses include a picker list (the doomed
  // branch is in there too — the dialog filters it out). The worktree
  // path leaves `branches` empty to mirror the worker's contract.
  const isWorktree = rest.isWorktree ?? false
  const defaultBranches: GitBranchEntry[] = isWorktree
    ? []
    : makeBranches(['main', 'doomed'])
  return {
    $typeName: 'leapmux.v1.InspectBranchDeletionResponse',
    isWorktree,
    worktreePath: '',
    removalSelectionId: isWorktree && !rest.worktreeRemovalBlockedReason
      ? 'reviewed-worktree'
      : '',
    // Worktree responses thread the DB row id so the dialog can tell a
    // tracked worktree from an untracked one; non-worktree leaves it empty.
    worktreeId: isWorktree ? 'wt-1' : '',
    branchName: 'doomed',
    branches: branches ?? (branchNames
      ? makeBranches(branchNames)
      : defaultBranches),
    gitState: gitState ?? defaultGitState,
    ...rest,
  } as InspectBranchDeletionResponse
}
