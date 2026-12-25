import type { Tab } from '~/stores/tab.types'
import { createSignal } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { createLogger } from '~/lib/logger'
import { tabScratchId } from '~/stores/tab.types'
import { effectiveTabDirectory } from './workspaceTabTree.model'

const log = createLogger('scratchFolders')

/** A scratch folder on a Worker. */
export interface ScratchFolderRef {
  workerId: string
  scratchId: string
  path: string
}

export function scratchFolderKey(folder: ScratchFolderRef): string {
  return `${folder.workerId}\0${folder.scratchId}`
}

/**
 * The scratch folders that end with a workspace. A folder that a tab of another workspace
 * uses also is not one of them, because the Worker refuses to delete it.
 */
export function scratchFoldersOf(workspaceId: string, tabs: readonly Tab[]): ScratchFolderRef[] {
  const inUse = new Set(tabs
    .filter(tab => tab.workspaceId !== workspaceId)
    .map(tab => `${tab.workerId ?? ''}\0${effectiveTabDirectory(tab)}`))
  const folders = new Map<string, ScratchFolderRef>()
  for (const tab of tabs) {
    const scratchId = tabScratchId(tab)
    if (tab.workspaceId !== workspaceId || !scratchId || !tab.workerId || !tab.workingDir)
      continue
    const folder = { workerId: tab.workerId, scratchId, path: tab.workingDir }
    if (!inUse.has(`${folder.workerId}\0${folder.path}`))
      folders.set(scratchFolderKey(folder), folder)
  }
  return [...folders.values()]
}

/** The scratch folders that the deletion of a workspace offers to delete. */
export interface ScratchFolderReview {
  /** Only the folders on online Workers, because another Worker cannot delete one. */
  folders: () => ScratchFolderRef[]
  /** Whether a tab can still add a folder. */
  checking: () => boolean
}

/** Find the scratch folders of a workspace. Only a tab knows its scratch folder. */
export function reviewScratchFolders(deps: {
  workspaceId: string
  /** Load the tabs of an archived workspace, which the Hub does not push. Absent for a live workspace. */
  loadTabs?: () => Promise<unknown>
  tabs: () => readonly Tab[]
  isOnline: (workerId: string) => boolean
  /** Whether the Worker told the folder of a tab. */
  isHydrated: (tabId: string) => boolean
}): ScratchFolderReview {
  const [loading, setLoading] = createSignal(deps.loadTabs !== undefined)
  deps.loadTabs?.()
    .catch((err: unknown) => log.warn('Failed to read the tabs of an archived workspace', { workspaceId: deps.workspaceId, err }))
    .finally(() => setLoading(false))
  return {
    folders: () => scratchFoldersOf(deps.workspaceId, deps.tabs()).filter(folder => deps.isOnline(folder.workerId)),
    checking: () => loading() || deps.tabs().some(tab =>
      tab.workspaceId === deps.workspaceId
      && (tab.type === TabType.AGENT || tab.type === TabType.TERMINAL)
      && deps.isOnline(tab.workerId ?? '')
      && !deps.isHydrated(tab.id)),
  }
}
