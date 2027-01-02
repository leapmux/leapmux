import type { NewTabTarget } from './AppShellDialogs'
import type { StripItem } from '~/stores/draftStrip'
import type { DraftTab } from '~/stores/draftTabs.store'
import type { RepoGitView } from '~/stores/repoGit'
import type { FileTab, Tab } from '~/stores/tab.types'
import { detectFlavor, parentDirectory, relativeUnder } from '~/lib/paths'
import { resolveDefaultWorkerDirectory } from '~/lib/workerLaunchDirectory'

/** A machine and a folder on it. An empty field states that there is none. */
export interface LaunchLocation {
  workerId: string
  workingDir: string
}

export interface LaunchContext extends LaunchLocation {
  /**
   * True when the object of a menu gives the location. The new tab then starts
   * there or not at all. A location that comes from the tab on screen is only
   * a suggestion: the launcher replaces it when the machine is offline or the
   * folder is gone.
   */
  exact: boolean
}

/**
 * The location that a new tab takes over from `tab`.
 *
 * A file that no agent or terminal opened has no working directory, so the
 * folder of the file takes its place. A tab without a folder, such as Usage,
 * gives none.
 */
export function tabLaunchLocation(
  tab: Pick<Tab, 'workerId' | 'workingDir'> & Pick<FileTab, 'filePath'>,
): LaunchLocation {
  return {
    workerId: tab.workerId ?? '',
    workingDir: tab.workingDir || (tab.filePath
      ? parentDirectory(tab.filePath)
      : ''),
  }
}

/**
 * Where a new Automation starts. Its runs use the folder for a long time, so this is never a folder that somebody deletes with its
 * tab: the main checkout stands in the place of a linked worktree. For a scratch folder, it is the one that the launcher suggests
 * without a tab.
 */
export function lastingLaunchLocation(
  tab: Tab,
  { git, homeDir }: { git: Pick<RepoGitView, 'isWorktree' | 'repoRoot'>, homeDir: string },
  /** The scratch folders of the open tabs. A file can be open from one. */
  scratchFolders: readonly LaunchLocation[],
): LaunchLocation {
  const { workerId, workingDir } = tabLaunchLocation(tab)
  if (scratchFolders.some(folder => folder.workerId === workerId && relativeUnder(workingDir, folder.workingDir, detectFlavor(workingDir)) !== null))
    return { workerId, workingDir: resolveDefaultWorkerDirectory(workerId, homeDir) }
  return { workerId, workingDir: (git.isWorktree && git.repoRoot) || workingDir }
}

function draftLaunchLocation(draft: DraftTab): LaunchLocation {
  if (draft.mode === 'file')
    return { workerId: draft.origin.workerId ?? '', workingDir: draft.origin.workingDir ?? '' }
  if (draft.mode === 'computer') {
    const { workerId } = draft.forms.computer
    // The form has no folder. The one that the launcher took over still applies on its own machine.
    return { workerId, workingDir: workerId === draft.origin.workerId ? draft.origin.workingDir ?? '' : '' }
  }
  const form = draft.forms[draft.mode]
  // A Scratch folder belongs to the agent that uses it.
  const isScratchFolder = 'directoryChoice' in form && form.directoryChoice === 'retained'
  return {
    workerId: form.workerId,
    workingDir: isScratchFolder
      ? ''
      : form.workingDir,
  }
}

/** The location of the tab or the launcher that a tile shows, or an empty one for an empty tile. */
export function shownLaunchLocation(item: StripItem | undefined): LaunchLocation {
  if (!item)
    return { workerId: '', workingDir: '' }
  return item.kind === 'draft'
    ? draftLaunchLocation(item.draft)
    : tabLaunchLocation(item.tab)
}

/**
 * Decide where a new agent, terminal, or browser tab starts. Every entry point
 * uses this function, so that a button and a menu never disagree:
 *
 * - A target with a machine or a folder comes from a context menu, and it
 *   wins. A target with a machine alone gets no folder from the tab on screen,
 *   because that folder can be on another machine. The launcher then suggests
 *   the remembered folder of the machine.
 * - An empty target follows `shown`, the tab that the tile shows.
 * - When neither one gives a folder, the launcher suggests the remembered
 *   folder of the machine.
 */
export function resolveLaunchContext(
  target: Pick<NewTabTarget, 'workerId' | 'workingDir'>,
  shown: LaunchLocation,
): LaunchContext {
  if (target.workerId || target.workingDir) {
    return {
      workerId: target.workerId || shown.workerId,
      workingDir: target.workingDir ?? '',
      exact: true,
    }
  }
  return {
    workerId: shown.workerId,
    // A path means nothing without its machine.
    workingDir: shown.workerId
      ? shown.workingDir
      : '',
    exact: false,
  }
}
