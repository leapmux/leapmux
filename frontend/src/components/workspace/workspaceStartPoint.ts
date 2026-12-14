import type { GitMode } from '~/hooks/useGitModeState'
import type { GitPathInfoSeed } from '~/hooks/useGitPathInfo'
import { gitModeFromToken, gitModeToken } from '~/hooks/useGitModeState'
import { assertNever } from '~/lib/assertNever'
import { localStorageGet, localStorageSet, PREFIX_WORKSPACE_GIT_MODE } from '~/lib/browserStorage'
import { basename } from '~/lib/paths'

/**
 * The section menu suggests a Worker or an exact checkout. The title dialog
 * shows a repository suggestion and offers to pin it. The launcher receives
 * the private location only after the workspace and its layout arrive.
 */
export type WorkspaceStartPoint
  = | {
    /** No repository target: the user picks the directory in the launcher. */
    kind: 'directory'
    /**
     * A worker to preselect while still leaving the directory to the user.
     *
     * The `?newWorkspace=true&workerId=` route identifies a machine and nothing
     * else, which is this rather than a `repo` start point.
     */
    workerId?: string
  }
  | {
    /** A repository checkout the app has already seen this session. */
    kind: 'repo'
    workerId: string
    /**
     * The checkout's own toplevel -- the worktree root for a linked
     * worktree, NOT the main repository.
     */
    gitToplevel: string
    /**
     * Whether `gitToplevel` is a linked worktree.
     *
     * Required, and not decoration. `useChangeBranchInspect` documents the
     * failure: seeding `repoRoot` with a WORKTREE toplevel makes
     * `GitOptions.worktreePath()` suggest a new worktree nested under the
     * existing worktree's parent instead of the repository's.
     */
    isWorktree: boolean
    /** The branch the checkout is on, when the caller knows it. */
    currentBranch?: string
  }
  // FUTURE: { kind: 'clone', workerId, remoteUrl, parentDir }
  // FUTURE: { kind: 'init',  workerId, directory }
  //
  // Clone and init would require Worker operations before launch. Neither
  // belongs in GitOptions, which requires an existing repository root.
  // A clone target does not exist yet. An init target has no repository.
  // Both need their own controls and a Worker RPC to prepare the directory
  // before the launcher can call openAgent.

/** The `repo` variant alone, for the surfaces that only produce that one. */
export type WorkspaceRepoStartPoint = Extract<WorkspaceStartPoint, { kind: 'repo' }>

/**
 * The storage key a repository's last-used git mode is remembered under.
 *
 * Both the menu and the launcher use the exact Worker and checkout root.
 *
 * Do NOT key on the repo key (an origin URL) on one side and a path on the
 * other: they are different spaces and every read would miss. Do NOT key on
 * `info().repoRoot` either, which for a worktree is the main repository and
 * would merge two checkouts that deserve different answers.
 *
 * The `:` join follows `PREFIX_FILES_SORT_ORDER`, which composes the same pair.
 */
export function gitModeStickyKey(workerId: string, gitToplevel: string): string {
  return `${workerId}:${gitToplevel}`
}

/** Location and Git suggestions for the first tab. */
export interface WorkspaceStartPointSetup {
  /** Worker to preselect, or undefined to let the launcher pick. */
  workerId?: string
  /** Suggested directory, if the user chose a repository. */
  workingDir?: string
  /** Last known Git information. The launcher probes the Worker for current values. */
  pathInfoSeed?: GitPathInfoSeed
  /** Key for the remembered git mode, or undefined when nothing is remembered. */
  stickyKey?: string
}

/**
 * Derive launcher suggestions from the start point.
 *
 * There is deliberately NO `form` field and no render map. It would be
 * single-valued today, read by nobody, and a second place recording which forms
 * exist. `assertNever` already turns a new variant into a compile error, and
 * one error stops the build; the commit that adds the second form adds the
 * field with it.
 */
export function startPointDialogSetup(sp: WorkspaceStartPoint): WorkspaceStartPointSetup {
  switch (sp.kind) {
    case 'directory':
      return {
        ...(sp.workerId !== undefined
          ? { workerId: sp.workerId }
          : {}),
      }
    case 'repo':
      return {
        workerId: sp.workerId,
        workingDir: sp.gitToplevel,
        // The same seeding rule `useChangeBranchInspect` states: a worktree
        // toplevel is NOT the repository root, so leave `repoRoot` empty and
        // let the probe supply the authoritative one. `GitOptions` hides the
        // worktree-path preview until it lands.
        pathInfoSeed: {
          isGitRepo: true,
          isRepoRoot: !sp.isWorktree,
          isWorktreeRoot: sp.isWorktree,
          repoRoot: sp.isWorktree ? '' : sp.gitToplevel,
          repoDirName: sp.isWorktree
            ? ''
            : basename(sp.gitToplevel),
          currentBranch: sp.currentBranch ?? '',
        },
        stickyKey: gitModeStickyKey(sp.workerId, sp.gitToplevel),
      }
    default:
      return assertNever(sp)
  }
}

/**
 * The git mode this repository was last started with, or undefined when
 * nothing is remembered (or what is remembered no longer identifies a mode).
 *
 * The menu shows it in the row and the launcher selects it. Both read
 * THIS function, so the row cannot promise a mode the launcher does not
 * select.
 */
export function readStickyGitMode(stickyKey: string | undefined): GitMode | undefined {
  if (!stickyKey)
    return undefined
  return gitModeFromToken(localStorageGet<string>(`${PREFIX_WORKSPACE_GIT_MODE}${stickyKey}`))
}

/**
 * Remember `mode` for this repository.
 *
 * Called on a SUCCESSFUL submit only: a mode the user selected and then
 * abandoned is not what they work with, and remembering it would seed the next
 * launcher from a decision that was cancelled.
 */
export function rememberStickyGitMode(stickyKey: string | undefined, mode: GitMode): void {
  if (!stickyKey)
    return
  localStorageSet(`${PREFIX_WORKSPACE_GIT_MODE}${stickyKey}`, gitModeToken(mode))
}
