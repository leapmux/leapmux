import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { RepoKey } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { reviewedCheckouts } from '~/components/shell/useReviewedCheckouts'

/** How many workspaces must have unreviewed changes before the sidebar says so. */
export const REVIEW_DEBT_WORKSPACES = 3

/** What the user still has to review in one workspace. */
export interface WorkspaceReviewDebt {
  workspace: Workspace
  lines: number
  /** The checkout with the most unreviewed lines. */
  checkout: RepoKey
}

/** What the notice about unreviewed changes can do. */
export interface ReviewDebtActions {
  /** Show the changed files of the largest checkout of a workspace. */
  open: (review: WorkspaceReviewDebt) => void
  /** Whether the workspace still has a tab for that checkout. */
  canOpen: (review: WorkspaceReviewDebt) => boolean
}

export interface ReviewDebt {
  /** The workspaces with unreviewed lines, in the given order. */
  workspaces: WorkspaceReviewDebt[]
  /** The unreviewed lines. Two workspaces on one checkout share its lines, so this can be less than their sum. */
  lines: number
}

/**
 * What the user still has to review. A pinned workspace stays for a long time, so its changes are no
 * debt, and a child tab belongs to the work of its parent.
 */
export function reviewDebt(opts: {
  /** The workspaces that are not archived. */
  workspaces: readonly Workspace[]
  tabsOf: (workspaceId: string) => readonly Tab[]
  unreviewedLines: (key: RepoKey) => number
}): ReviewDebt {
  const debt: ReviewDebt = { workspaces: [], lines: 0 }
  const counted = new Set<RepoKey>()
  for (const workspace of opts.workspaces) {
    if (workspace.pinned)
      continue
    const owed = [...reviewedCheckouts(opts.tabsOf(workspace.id), () => false)]
      .map(checkout => ({ checkout, lines: opts.unreviewedLines(checkout) }))
      .filter(({ lines }) => lines > 0)
      .sort((a, b) => b.lines - a.lines)
    const [largest] = owed
    if (!largest)
      continue
    debt.workspaces.push({ workspace, lines: owed.reduce((sum, { lines }) => sum + lines, 0), checkout: largest.checkout })
    for (const { checkout, lines } of owed) {
      if (!counted.has(checkout))
        debt.lines += lines
      counted.add(checkout)
    }
  }
  return debt
}
