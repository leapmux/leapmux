import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { RepoRef } from '~/stores/tab.helpers'
import { createLogger } from '~/lib/logger'
import { repoKey } from '~/stores/repoGit'
import { stampBranchOnRepo } from './stampBranchOnTabs'

const log = createLogger('handleBranchChanged')

/**
 * What has to happen after a Change Branch / Delete Branch succeeds.
 *
 *   1. Stamp the new branch label on the repo-keyed store.
 *   2. Refresh diff stats for the affected repo via the store refresh path
 *      (generation guard + non-repo / pin handling shared with turn-end refresh).
 */
export interface BranchChangedDeps {
  pins?: { refreshWorker: (workerId: string) => void }
  repoGitStore: ReturnType<typeof createRepoGitStore>
}

export function handleBranchChanged(
  deps: BranchChangedDeps,
  repo: RepoRef,
  newBranch: string,
): void {
  if (!repo.workerId || !repo.gitToplevel)
    return

  deps.pins?.refreshWorker(repo.workerId)
  stampBranchOnRepo(deps.repoGitStore, repo, newBranch)

  void deps.repoGitStore.refresh(repo.workerId, repo.gitToplevel, {
    repoKey: repoKey(repo.workerId, repo.gitToplevel),
  }).catch((err: unknown) => {
    log.warn('failed to refresh git status after branch change', err)
  })
}
