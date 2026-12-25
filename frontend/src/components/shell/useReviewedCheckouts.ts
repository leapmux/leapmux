import type { RepoGitStore, RepoKey } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { createEffect, createMemo } from 'solid-js'
import { sameKeys } from '~/lib/sameKeys'
import { repoKeyFromTab } from '~/stores/repoGit'
import { isSubagentTab } from '~/stores/tab.helpers'

/**
 * The checkouts that a review covers: those with an open root tab. A child tab belongs to the work
 * of its parent, so its checkout alone starts no review.
 */
export function reviewedCheckouts(tabs: readonly Tab[], isWorkspaceArchived: (workspaceId: string) => boolean): Set<RepoKey> {
  const keys = new Set<RepoKey>()
  for (const tab of tabs) {
    const key = repoKeyFromTab(tab)
    if (key && !tab.parentTabId && !isSubagentTab(tab) && !isWorkspaceArchived(tab.workspaceId ?? ''))
      keys.add(key)
  }
  return keys
}

/**
 * Load the branch changes and the review of each checkout with an open root tab, and of the one that
 * the Files section shows. The second one can be a pinned checkout without a tab.
 */
export function useReviewedCheckouts(deps: {
  tabs: () => readonly Tab[]
  isWorkspaceArchived: (workspaceId: string) => boolean
  repoGit: Pick<RepoGitStore, 'branches' | 'focusedKey' | 'focusedState'>
}): void {
  const keys = createMemo<ReadonlySet<RepoKey>>(() => {
    const checkouts = reviewedCheckouts(deps.tabs(), deps.isWorkspaceArchived)
    const focused = deps.repoGit.focusedKey()
    // A folder outside a repository has a key also, but no checkout root.
    if (focused && deps.repoGit.focusedState()?.toplevel)
      checkouts.add(focused)
    return checkouts
  }, new Set<RepoKey>(), { equals: sameKeys })
  createEffect(() => deps.repoGit.branches.watch(keys()))
}
