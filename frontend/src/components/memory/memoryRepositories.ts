/** What the open tabs of this browser say about the repositories of the shared memory. */

import type { WorkspaceRepoStartPoint } from '~/components/workspace/workspaceStartPoint'
import type { RepoGitState } from '~/stores/repoGit'
import { repoIdentity } from '~/components/workspace/branchKeys'
import { basename } from '~/lib/paths'

type Checkouts = Readonly<Record<string, RepoGitState>>

/** Each repository of the checkouts, once. A repository without a remote has the name of its folder. */
export function repositoriesOf(checkouts: Checkouts): { key: string, label: string }[] {
  const labels = new Map<string, string>()
  for (const { workerId, repositoryKey, originUrl, repoRoot, toplevel } of Object.values(checkouts)) {
    if (!repositoryKey || labels.has(repositoryKey))
      continue
    const root = repoRoot || toplevel
    labels.set(repositoryKey, repoIdentity({ workerId, repositoryKey, originUrl, root, name: basename(root) || root }).label)
  }
  return [...labels].map(([key, label]) => ({ key, label }))
}

/** A checkout of one of the repositories on an online machine. A main checkout comes before a linked worktree. */
export function checkoutOf(checkouts: Checkouts, repositoryKeys: readonly string[], isOnline: (workerId: string) => boolean): WorkspaceRepoStartPoint | undefined {
  const usable = Object.values(checkouts).filter(({ workerId, toplevel, repositoryKey }) => toplevel && repositoryKeys.includes(repositoryKey) && isOnline(workerId))
  const checkout = usable.find(({ isWorktree }) => !isWorktree) ?? usable[0]
  return checkout && {
    kind: 'repo',
    workerId: checkout.workerId,
    gitToplevel: checkout.toplevel,
    isWorktree: checkout.isWorktree,
    currentBranch: checkout.branch,
  }
}
