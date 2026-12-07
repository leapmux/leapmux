import type { NewTabActions } from './workspaceStartActions'
import type { BranchRef } from './workspaceTabTree.model'
import type { ChangeBranchMode } from '~/hooks/useGitModeState'
import type { createRepoGitStore } from '~/stores/repoGit.store'
import type { Tab } from '~/stores/tab.types'
import { repoGitView } from '~/stores/repoGit'
import { tabBranchKey, tabGitToplevelForKey } from './branchKeys'

/**
 * Why an action is unusable when the Worker that holds the repository is
 * unreachable.
 *
 * ONE template, because every surface that disables something for this reason
 * disables it for the same reason. Four do: the sidebar's per-branch row, the
 * composer's branch chip, the repository row's tab-creation items and the
 * workspace row's. `what` names the action, so each sentence says what the user
 * cannot do without any of them disagreeing about why.
 *
 * `what` is a VERB phrase ("Changing a branch"), not its noun form ("Branch
 * actions"), so one grammatical form fits every reason and the sentence names
 * the thing the user tried to do.
 *
 * "Worker" is the term, here and everywhere. A second copy of this sentence
 * called the same thing "this machine", and one concept with two names is a
 * concept the reader has to unify.
 */
export function workerOfflineReason(what: string): string {
  return `This Worker is offline. ${what} needs the machine the repository is on.`
}

/** Why Change branch and Delete branch are unusable. */
export const WORKER_OFFLINE_BRANCH_REASON = workerOfflineReason('Changing a branch')

/** Why New agent and New terminal are unusable. */
export const WORKER_OFFLINE_NEW_TAB_REASON = workerOfflineReason('Opening a tab')

/**
 * Branch-specific mutations bound to ONE branch: changing the checked-out
 * branch / worktree or deleting it. Tab-creation actions live separately in
 * {@link NewTabActions} so checkout rows and folder rows share one seam.
 */
export interface BranchMutationActions {
  /** Open the Change branch dialog with `mode` already selected. */
  onChangeBranch: (mode: ChangeBranchMode) => void
  /** Open the Delete branch / Delete worktree dialog. */
  onDeleteBranch: () => void
}

/**
 * Composed bound bundle for composer surfaces (`WorkingTreeChip`,
 * `ComposerPlusMenu`) that pass both branch mutations and new-tab actions
 * through one prop.
 */
export type BranchMenuActions = BranchMutationActions & NewTabActions

/**
 * Branch mutations before they know which branch they act on.
 *
 * This is the form the shell hands to the sidebar and tile renderer, which
 * hold many branches and one set of handlers. Each row binds it with
 * {@link bindBranchActions}.
 */
export type BranchRefActions = {
  [K in keyof BranchMutationActions]: BranchMutationActions[K] extends (...args: infer A) => void
    ? (ref: BranchRef, ...args: A) => void
    : never
}

/**
 * Bind branch mutations to one branch.
 *
 * `buildRef` stays LAZY and is called once per invoked action: building a ref
 * walks every tab of the workspace, and a sidebar with many branch rows would
 * otherwise pay that walk for every row on every render.
 *
 * It may ANSWER undefined, which is the composer's refused case: the same
 * {@link focusedBranchAction} call that withheld the builder supplied the
 * `disabledReason` that disables every item of the menu, so a bound action can
 * only fire there if that guard is broken. It does nothing rather than throw.
 */
export function bindBranchActions(
  actions: BranchRefActions,
  buildRef: () => BranchRef | undefined,
): BranchMutationActions {
  const run = (fn: (ref: BranchRef) => void) => {
    const ref = buildRef()
    if (ref)
      fn(ref)
  }
  return {
    onChangeBranch: mode => run(ref => actions.onChangeBranch(ref, mode)),
    onDeleteBranch: () => run(ref => actions.onDeleteBranch(ref)),
  }
}

/**
 * What the composer's branch chip can do for the focused agent: either a reason
 * the actions are unusable, or a builder for the {@link BranchRef} the dialogs
 * take.
 *
 * ONE function answers both questions, so the guard and the ref cannot
 * disagree. Two hand-maintained precondition lists let the menu enable an item
 * whose builder then returns nothing, and the call site drops that click with no
 * dialog, no error, and no log.
 */
export type FocusedBranchAction
  = | { disabledReason: string, buildRef?: undefined, workerId?: undefined }
    | {
      disabledReason?: undefined
      buildRef: () => BranchRef
      /**
       * The branch's Worker. Given beside `buildRef` rather than inside it,
       * because the menu needs it on every render to list that Worker's agent
       * providers and shells -- and `buildRef` walks every tab of the
       * workspace, which is far too much work for one id it already holds.
       */
      workerId: string
    }

/**
 * Resolve the branch action for `tab`.
 *
 * Branch name and worktree disposition are read from the repo-keyed git store
 * via {@link repoGitView}, not from per-tab fields or nested `agentGitStatus`.
 * `tabBranchKey` -- the membership test the sidebar groups by -- uses the same
 * store, so the delete dialog's tab set always matches the tree.
 *
 * `buildRef` is lazy. The guard is read reactively on every tick, and building
 * the ref walks every tab of the workspace.
 */
export function focusedBranchAction(opts: {
  tab: Tab | undefined
  workspaceId: string
  /** Every tab of the active workspace, for the affected-tab set. */
  workspaceTabs: () => Tab[]
  repoGitStore: ReturnType<typeof createRepoGitStore>
  isWorkerKnownOnline?: (workerId: string) => boolean
}): FocusedBranchAction {
  const { tab } = opts
  if (!tab?.workerId)
    return { disabledReason: 'This agent is not attached to a Worker yet.' }
  if (opts.isWorkerKnownOnline && !opts.isWorkerKnownOnline(tab.workerId))
    return { disabledReason: WORKER_OFFLINE_BRANCH_REASON }
  const git = repoGitView(tab, opts.repoGitStore)
  const gitToplevel = tabGitToplevelForKey(tab, opts.repoGitStore)
  if (!gitToplevel)
    return { disabledReason: 'The repository root for this agent is not known yet. Branch actions need it.' }
  if (!git.branchLabel)
    return { disabledReason: 'The branch for this agent is not known yet. Branch actions need it.' }

  const workerId = tab.workerId
  const branchName = git.branchLabel
  return {
    workerId,
    buildRef: () => {
      const key = tabBranchKey(tab, opts.repoGitStore)
      return {
        workspaceId: opts.workspaceId,
        workerId,
        gitToplevel,
        isWorktree: !!git.isWorktree,
        branchName,
        tabs: opts.workspaceTabs().filter(t => tabBranchKey(t, opts.repoGitStore) === key),
      }
    },
  }
}
