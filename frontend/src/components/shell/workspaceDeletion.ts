import type { ScratchFolderRef } from '~/components/workspace/scratchFolders'
import type { createSectionStore } from '~/stores/section.store'
import { workspaceClient } from '~/api/clients'
import { workerPrivate, workerTab } from '~/api/workerRpc'
import { showWarningNotificationToast, showWarnToast } from '~/components/common/Toast'
import { hasStorageAccount } from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { removeWorkspaceFromMru } from './workspaceSwitcher'

export interface WorkspaceDeletionDeps {
  sectionStore: Pick<ReturnType<typeof createSectionStore>, 'captureSectionAccount'>
  loadSections: () => Promise<void>
  onRefreshWorkspaces: () => void | Promise<void>
  onDeleteWorkspace: (deletedId: string) => void
  /** When true, `/ws/userevents` pushes authoritative workspace/section updates after mutations. */
  isSyncConnected?: (() => boolean) | undefined
}

/** Deletes a workspace that the user confirmed, for the sidebar and for an Automation. It asks nothing. */
export function createWorkspaceDeletion(deps: WorkspaceDeletionDeps) {
  /**
   * Evict deleted IDs from workspace MRU, notify the shell to clean up
   * per-workspace UI state for each deleted ID, and refresh the workspace and
   * section lists so `resolveActiveWorkspace` picks the next non-archived MRU
   * workspace (or clears selection when none remain).
   */
  const finishDelete = async (deletedIds: readonly string[]) => {
    if (deletedIds.length === 0)
      return
    if (hasStorageAccount())
      removeWorkspaceFromMru(deletedIds)
    for (const deletedId of deletedIds)
      deps.onDeleteWorkspace(deletedId)
    if (deps.isSyncConnected?.())
      return
    await Promise.all([
      deps.onRefreshWorkspaces(),
      deps.loadSections(),
    ])
  }

  /** Delete a scratch folder after the cleanup of its Worker. `failed` is a cleanup that did not finish. */
  const deleteChosenScratchFolder = async (folder: ScratchFolderRef, failed: PromiseRejectedResult | undefined) => {
    const current = deps.sectionStore.captureSectionAccount()
    try {
      if (failed)
        throw failed.reason
      await workerPrivate.deleteScratchFolder(folder.workerId, { scratchId: folder.scratchId }, { waitWhileConnected: true, retryUnavailable: false })
    }
    catch (err) {
      if (!current())
        return
      showWarningNotificationToast({
        title: 'The scratch folder was not deleted.',
        body: `${formatErrorMessage(err, 'The Worker did not delete it.')}\n${folder.path}`,
        sourceTabTitle: undefined,
        destination: {
          label: 'Copy Path',
          run: () => void copyTextToClipboard(folder.path),
        },
      }, err)
    }
  }

  /** Delete one workspace, WITHOUT asking. A failure has its message already. */
  const performDelete = async (
    workspaceId: string,
    mode: 'single' | 'empty-archive',
    scratchFolders: readonly ScratchFolderRef[] = [],
  ): Promise<boolean> => {
    const current = deps.sectionStore.captureSectionAccount()
    try {
      // 1. Hub soft-deletes the workspace and answers with each hosting worker
      //    AND the tabs it must tear down, read inside the delete transaction.
      //
      //    This client used to snapshot the tab list itself beforehand, from the
      //    local CRDT projection. That was three bugs: a tab a peer opened
      //    between the read and the delete was missed, the accessor was optional
      //    so a caller that omitted it silently asked every worker to close
      //    nothing, and the projection it read is a strict SUBSET of the owned
      //    tabs -- so a projection-hidden tab was unreachable rather than late.
      const resp = await workspaceClient.deleteWorkspace({
        workspaceId,
        requireArchived: mode === 'empty-archive',
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      })

      if (!current())
        return false

      // 2. Clean up resources on each worker via E2EE. Each worker gets exactly
      //    its own tabs; tab ids are unique per USER, not per worker, so a tab
      //    id sent to the wrong machine would close a live tab there.
      const cleanup = await Promise.allSettled(
        resp.workerTabs.map(wt => workerTab.cleanupWorkspace(wt.workerId, { tabs: wt.tabs })),
      )
      if (!current())
        return false
      if (cleanup.some(result => result.status === 'rejected'
        || result.value.pendingTabs.length > 0 || result.value.failedTabs.length > 0)) {
        showWarnToast('Workspace deleted. Worker cleanup is pending.')
      }

      // 3. Delete the scratch folders that the user chose. The Worker waits for each tab of
      //    the folder that still stops. The list below does not wait for the Worker.
      const folders = scratchFolders.map((folder) => {
        const result = cleanup[resp.workerTabs.findIndex(wt => wt.workerId === folder.workerId)]
        return deleteChosenScratchFolder(folder, result?.status === 'rejected'
          ? result
          : undefined)
      })

      // Empty Archive runs `finishDelete` once for
      // all succeeded deletes. Both refresh calls are full-collection RPCs, so
      // a per-item refresh costs 2N round trips to fetch N-1 states nobody sees.
      if (mode === 'single')
        await finishDelete([workspaceId])
      await Promise.all(folders)
      return true
    }
    catch (err) {
      if (current())
        showWarnToast('Failed to delete workspace', err)
      return false
    }
  }

  return { finishDelete, performDelete }
}
