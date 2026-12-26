import type { DragEvent } from '@thisbeyond/solid-dnd'
import type { useCheckoutTabMove } from './useCheckoutTabMove'
import type { WorkspaceDeletion } from '~/components/workspace/DeleteWorkspaceDialog'
import type { ScratchFolderRef } from '~/components/workspace/scratchFolders'
import type { WorkspaceRowDragData } from '~/components/workspace/workspaceGroups'
import type { CheckoutPlace } from '~/components/workspace/workspaceTabTree.model'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { createSectionStore } from '~/stores/section.store'
import type { Tab } from '~/stores/tab.types'

import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { createSignal } from 'solid-js'
import { workspaceClient } from '~/api/clients'
import { workerPrivate, workerTab } from '~/api/workerRpc'
import { showWarningNotificationToast, showWarnToast } from '~/components/common/Toast'
import { anchorInGroup } from '~/components/workspace/workspaceGroups'
import { canReorderWithinSection, sectionFilterQuery, workspaceSortOrder } from '~/components/workspace/workspaceListState'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { hasStorageAccount } from '~/lib/browserStorage'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatErrorMessage } from '~/lib/errors'
import { appendPosition, positionAtInsertIdx } from '~/lib/lexorank'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { cleanName } from '~/lib/validate'
import { filterWorkspaces, pinnedFirst, sortWorkspaces } from '~/lib/workspaceSort'
import { searchableWorkspaceTitle, workspaceTitleText } from '~/lib/workspaceTitle'
import { compareSectionItems } from '~/stores/section.store'
import { isWorkspaceSection } from './sectionUtils'
import { removeWorkspaceFromMru } from './workspaceSwitcher'

export interface SectionGroup {
  section: Section
  workspaces: Workspace[]
}

export interface UseWorkspaceOperationsProps {
  workspaces: () => readonly Workspace[]
  /** The titles, which only the Workers keep. */
  titles: Pick<WorkspaceTitlesStore, 'rename' | 'renameBlockedReason' | 'titleOf'>
  activeWorkspaceId: () => string | null
  sectionStore: ReturnType<typeof createSectionStore>
  loadSections: () => Promise<void>
  onSelectWorkspace: (id: string) => void
  onRefreshWorkspaces: () => void | Promise<void>
  onDeleteWorkspace: (deletedId: string) => void
  /** Ask the user, and resolve undefined when they cancel. */
  onConfirmDelete?: (workspaceId: string) => Promise<WorkspaceDeletion | undefined>
  onConfirmArchive?: (workspaceId: string) => Promise<boolean>
  /**
   * Confirm emptying the archive, naming the number of workspaces. ONE prompt
   * for the whole operation -- the per-workspace confirm is suppressed, and it
   * would be unusable anyway: `confirmDeleteWsDialog` is a single-slot dialog
   * state, so N concurrent opens drop N-1 resolvers and those awaits never
   * settle.
   */
  onConfirmEmptyArchive?: (count: number) => Promise<boolean>
  onConfirmArchiveCheckout?: () => Promise<boolean>
  /** Move the tabs of a checkout to a new workspace. See `useCheckoutTabMove`. */
  moveCheckout?: ReturnType<typeof useCheckoutTabMove>['moveCheckout']
  /**
   * A workspace's tabs, for the `recent` sort. Optional: a caller with no tab
   * projection (the section-grouping unit tests) leaves every workspace
   * unranked, which sorts them by title instead.
   */
  getTabsForWorkspace?: (workspaceId: string) => Tab[]
  /** What the filter finds a workspace by, besides its title. */
  searchableNames?: ((workspaceId: string) => readonly string[]) | undefined
  onPostArchiveWorkspace?: (workspaceId: string) => void
  onPendingWorkspaceMove?: (clientSeq: bigint, workspaceId: string, sectionId: string, position: string) => void
  onDropPendingWorkspaceMove?: (clientSeq: bigint) => void
  /** When true, `/ws/userevents` pushes authoritative workspace/section updates after mutations. */
  isSyncConnected?: () => boolean
}

interface DropAnchor {
  anchorWorkspaceId: string
  afterAnchor: boolean
}

/** The local rank previews the move. The Hub resolves an anchor at commit. */
interface MoveTarget {
  sectionId: string
  position?: string
  anchor?: DropAnchor | undefined
}

export function useWorkspaceOperations(props: UseWorkspaceOperationsProps) {
  const store = props.sectionStore

  const [renamingWorkspaceId, setRenamingWorkspaceId] = createSignal<string | null>(null)
  // The title that the user saw when the editor opened. The Worker refuses the rename when
  // somebody else changed the title since then.
  let seenTitle = { title: '', changeId: '' }
  const [renameValue, setRenameValue] = createSignal('')

  // Per-workspace loading state (ref-counted to handle concurrent operations).
  const [loadingCounts, setLoadingCounts] = createSignal<Map<string, number>>(new Map())

  const startWorkspaceLoading = (workspaceId: string): () => void => {
    setLoadingCounts((prev) => {
      const next = new Map(prev)
      next.set(workspaceId, (next.get(workspaceId) ?? 0) + 1)
      return next
    })
    let called = false
    return () => {
      if (!called) {
        called = true
        setLoadingCounts((prev) => {
          const next = new Map(prev)
          const count = (next.get(workspaceId) ?? 1) - 1
          if (count <= 0)
            next.delete(workspaceId)
          else
            next.set(workspaceId, count)
          return next
        })
      }
    }
  }

  const isWorkspaceLoading = (id: string): boolean => {
    return (loadingCounts().get(id) ?? 0) > 0
  }

  // ---------------------------------------------------------------------------
  // Workspace grouping
  // ---------------------------------------------------------------------------

  // Workspaces includes ranked rows without an explicit section.
  // Only the archive boundary splits the manual order into separate lists.
  const listItems = (sectionId: string) => {
    if (store.getInProgressSection()?.id !== sectionId)
      return store.getItemsForSection(sectionId)
    const archived = store.getArchivedSection()?.id
    return [
      ...store.assignments().values(),
    ].filter(item => item.sectionId !== archived).sort(compareSectionItems)
  }

  const buildSectionGroups = (sections: Section[]): SectionGroup[] => {
    const byId = new Map(props.workspaces().map(w => [w.id, w]))
    const assigned = store.assignments()
    const groups: SectionGroup[] = []
    for (const section of sections) {
      const type = section.sectionType
      const workspaces: Workspace[] = []
      if (isWorkspaceSection(type)) {
        for (const item of listItems(section.id)) {
          const workspace = byId.get(item.workspaceId)
          if (workspace) {
            workspaces.push(workspace)
            byId.delete(workspace.id)
          }
        }
        if (type === SectionType.WORKSPACES_IN_PROGRESS) {
          for (const workspace of byId.values()) {
            if (!assigned.has(workspace.id))
              workspaces.push(workspace)
          }
        }
      }
      groups.push({ section, workspaces })
    }
    return groups
  }

  // ---------------------------------------------------------------------------
  // Workspace operations
  // ---------------------------------------------------------------------------

  const getSectionId = (workspaceId: string): string | undefined => {
    return store.getSectionForWorkspace(workspaceId)
  }

  const isWorkspaceArchived = (workspaceId: string): boolean => {
    const archivedSection = store.getArchivedSection()
    if (!archivedSection)
      return false
    return getSectionId(workspaceId) === archivedSection.id
  }

  /**
   * Open the inline rename input for one workspace row.
   *
   * It refuses while no Worker can take a title, or while the present one did not arrive,
   * because the new title would replace one that the user never saw. It also refuses an
   * ARCHIVED workspace, which only the app can do: a Worker does not know the
   * archive, so it accepts the title. Hiding the menu item is not enough -- the row's own
   * double-click reaches this directly. `WorkspaceTabTree.startEditing` guards the sibling
   * tab operation the same way.
   */
  const startRename = (workspace: Workspace) => {
    if (isWorkspaceArchived(workspace.id) || props.titles.renameBlockedReason(workspace) !== undefined)
      return
    const title = props.titles.titleOf(workspace)
    if (title.kind !== 'known')
      return
    seenTitle = title
    setRenamingWorkspaceId(workspace.id)
    setRenameValue(seenTitle.title)
  }

  const cancelRename = () => {
    setRenamingWorkspaceId(null)
    setRenameValue('')
  }

  const commitRename = async () => {
    const id = renamingWorkspaceId()
    const seen = seenTitle
    // An empty result means nothing survived the clean, which is the same answer an
    // empty input gets.
    //
    // `cleanName`, not `sanitizeName`, which REPORTS an over-limit title in its
    // `error` and still returns the full value. `cleanName` cuts to the limit and
    // never refuses, as the sibling `renameTab` does.
    const title = cleanName(renameValue())
    // Consume the edit before blur can submit it again. The reply must
    // leave any editor opened during the request alone.
    cancelRename()
    if (!id || !title || title === seen.title)
      return
    // Archived between opening the input and committing it. `startRename`
    // refuses an archived workspace, but the row's grip stays draggable while
    // the input is open, so a user can drag the row onto Archived. The blur then
    // commits, and the Worker would rename the archived workspace.
    if (isWorkspaceArchived(id))
      return
    const done = startWorkspaceLoading(id)
    try {
      const result = await props.titles.rename(id, title, seen.changeId)
      if (result.kind === 'conflict' && searchableWorkspaceTitle(result.title) !== title)
        showWarnToast(`Another device renamed this workspace to "${workspaceTitleText(result.title)}".`)
    }
    catch (err) {
      showWarnToast('Failed to rename workspace', err)
    }
    finally {
      done()
    }
  }

  /**
   * Send one MoveWorkspace request. This is the ONE place that builds it.
   *
   * The Hub lets the destination section decide the archive state, so an
   * archive, an unarchive and a same-side move all send this one RPC. The
   * request also states the archive state that this client holds for the
   * workspace, and the Hub refuses the move with FailedPrecondition when its
   * stored state differs. A refresh can arrive after the user acts on stale state.
   * Without the stated state, a reorder on a stale sidebar would cross the
   * archive boundary without confirmation or undo a change on another device.
   *
   * This function reads that state itself, when the request leaves, so no
   * caller can omit it. Call it BEFORE any local store write for the same
   * move: the state it reads must be the one the move starts from.
   */
  const requestWorkspaceMove = (workspaceId: string, target: MoveTarget) => {
    const clientSeq = nextLaneClientSeq('workspaces')
    const promise = workspaceClient.moveWorkspace({
      workspaceId,
      sectionId: target.sectionId,
      ...(target.anchor ?? { position: target.position ?? '' }),
      expectedArchiveState: isWorkspaceArchived(workspaceId)
        ? WorkspaceArchiveState.ARCHIVED
        : WorkspaceArchiveState.ACTIVE,
      clientId: laneClientId('workspaces'),
      clientSeq,
    })
    return { clientSeq, promise }
  }

  // An authoritative read may race a move. Refresh after the commit if
  // the read replaced the items before the reply arrived.
  const moveInHub = async (
    workspaceId: string,
    target: MoveTarget,
    action: 'archive' | 'unarchive' | 'move',
    refresh: 'always' | 'if-stale' | 'bulk',
  ) => {
    const current = store.captureSectionAccount()
    const fresh = store.captureItemsRevision()
    const done = startWorkspaceLoading(workspaceId)
    try {
      try {
        await requestWorkspaceMove(workspaceId, target).promise
      }
      catch (err) {
        if (!current())
          return
        showWarnToast(`Failed to ${action} workspace`, err)
        if (refresh !== 'bulk')
          await props.loadSections()
        return
      }
      if (!current())
        return
      if (fresh())
        store.moveWorkspace(workspaceId, target.sectionId, target.position ?? appendPosition(listItems(target.sectionId)))
      if (refresh === 'always' || (refresh === 'if-stale' && !fresh()))
        await props.loadSections()
      if (current() && action === 'archive' && !store.state.loading && !store.state.error && isWorkspaceArchived(workspaceId))
        props.onPostArchiveWorkspace?.(workspaceId)
    }
    finally {
      done()
    }
  }

  const archiveWorkspace = async (workspaceId: string, target?: MoveTarget) => {
    const current = store.captureSectionAccount()
    const archived = store.getArchivedSection()
    if (!archived || (target && target.sectionId !== archived.id))
      return
    if (props.onConfirmArchive && !await props.onConfirmArchive(workspaceId))
      return
    if (current())
      await moveInHub(workspaceId, target ?? { sectionId: archived.id }, 'archive', 'always')
  }

  /** Archive a workspace after the caller asked the user itself. */
  const archiveConfirmedWorkspace = async (workspaceId: string) => {
    const archived = store.getArchivedSection()
    if (archived)
      await moveInHub(workspaceId, { sectionId: archived.id }, 'archive', 'always')
  }

  const moveCheckoutTabs = async (workspaceId: string, place: CheckoutPlace) => {
    const done = startWorkspaceLoading(workspaceId)
    try {
      await props.moveCheckout?.(workspaceId, place, 'open')
    }
    finally {
      done()
    }
  }

  /**
   * Move the tabs of a checkout to a new workspace, and archive that workspace. The Hub
   * refuses each layout command for an archived workspace, so the archive waits for the
   * last move. When a tab stayed, the new workspace opened instead.
   */
  const archiveCheckoutTabs = async (workspaceId: string, place: CheckoutPlace) => {
    const current = store.captureSectionAccount()
    if (props.onConfirmArchiveCheckout && !await props.onConfirmArchiveCheckout())
      return
    if (!current())
      return
    const done = startWorkspaceLoading(workspaceId)
    try {
      const created = await props.moveCheckout?.(workspaceId, place, 'leave')
      if (created)
        await archiveConfirmedWorkspace(created)
    }
    finally {
      done()
    }
  }

  const setWorkspacePinned = async (workspaceId: string, pinned: boolean) => {
    const current = store.captureSectionAccount()
    const done = startWorkspaceLoading(workspaceId)
    try {
      await workspaceClient.setWorkspacePinned({
        workspaceId,
        pinned,
        clientId: laneClientId('workspaces'),
        clientSeq: nextLaneClientSeq('workspaces'),
      })
      if (current() && !props.isSyncConnected?.())
        void props.onRefreshWorkspaces()
    }
    catch (err) {
      if (current())
        showWarnToast(`Failed to ${pinned ? 'pin' : 'unpin'} workspace`, err)
    }
    finally {
      done()
    }
  }

  const unarchiveWorkspace = async (workspaceId: string, target?: MoveTarget) => {
    const section = target
      ? store.state.sections.find(section => section.id === target.sectionId)
      : store.getInProgressSection()
    if (section)
      await moveInHub(workspaceId, target ?? { sectionId: section.id }, 'unarchive', 'always')
  }

  /**
   * Move one workspace into `sectionId`.
   *
   * The Hub's `WorkspaceService.MoveWorkspace` lets the destination section
   * decide the archive state, so a crossing is the same one RPC as a reorder.
   * This function still routes a crossing through archive/unarchive, because a
   * crossing is a LIFECYCLE change on this side: archiving asks the user to
   * confirm, and both directions refresh the sections and stop or resume the
   * workspace's processes. The crossing carries its destination and rank, so
   * it stays one hub transaction and the workspace lands where it was dropped.
   *
   * Both sides are decided from this sidebar, which can be stale. Every path
   * sends the archive state that the sidebar holds when the request leaves
   * (`requestWorkspaceMove`), so the Hub refuses a move that would cross the
   * boundary unseen, and a refusal reloads the sections.
   */
  const moveWorkspace = async (workspaceId: string, sectionId: string, dropPosition?: string, anchor?: DropAnchor) => {
    const destination = store.state.sections.find(section => section.id === sectionId)
    const destinationArchived = destination?.sectionType === SectionType.WORKSPACES_ARCHIVED
    // This code COMPARES the two sides, not the destination alone: a reorder
    // inside the archive is a move within one side, and treating it as a
    // crossing would ask the user to confirm archiving a workspace that is
    // already archived.
    if (destinationArchived !== isWorkspaceArchived(workspaceId)) {
      const target: MoveTarget = {
        sectionId,
        position: dropPosition ?? appendPosition(listItems(sectionId)),
        anchor,
      }
      if (destinationArchived)
        await archiveWorkspace(workspaceId, target)
      else
        await unarchiveWorkspace(workspaceId, target)
      return
    }
    const position = dropPosition ?? appendPosition(store.getItemsForSection(sectionId))
    await moveInHub(workspaceId, { sectionId, position }, 'move', 'if-stale')
  }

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
      props.onDeleteWorkspace?.(deletedId)
    if (props.isSyncConnected?.())
      return
    await Promise.all([
      props.onRefreshWorkspaces(),
      props.loadSections(),
    ])
  }

  /** Delete a scratch folder after the cleanup of its Worker. `failed` is a cleanup that did not finish. */
  const deleteChosenScratchFolder = async (folder: ScratchFolderRef, failed: PromiseRejectedResult | undefined) => {
    const current = store.captureSectionAccount()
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

  /**
   * Delete one workspace, WITHOUT asking.
   *
   * Split out of `deleteWorkspace` so `emptyArchive` can ask once for the whole
   * set instead of N times. It is not exported: every caller outside this hook
   * goes through `deleteWorkspace` and gets the confirm.
   */
  const performDelete = async (
    workspaceId: string,
    mode: 'single' | 'empty-archive',
    scratchFolders: readonly ScratchFolderRef[] = [],
  ): Promise<boolean> => {
    const current = store.captureSectionAccount()
    const done = startWorkspaceLoading(workspaceId)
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
    finally {
      done()
    }
  }

  /**
   * The workspaces currently in the Archived section, unfiltered and in sidebar
   * order.
   *
   * Read fresh at the start of each bulk operation rather than passed in: the
   * loops below await between iterations, and the caller's snapshot would be
   * one lifecycle event out of date.
   *
   * The section menu shows its two bulk items from this, and both operations
   * act on it -- so the menu can no longer offer an irreversible "Empty
   * archive" for a set the user cannot see, nor hide it while the archive is
   * full.
   */
  const archivedWorkspaceIds = (): string[] => {
    const archivedSection = store.getArchivedSection()
    if (!archivedSection)
      return []
    return store.getItemsForSection(archivedSection.id).map(i => i.workspaceId)
  }

  /**
   * Move every archived workspace back to Workspaces.
   *
   * Move sequentially so the Hub appends the workspaces in archive order.
   * A peer can move a later item while the current request is in flight.
   *
   * There is no transaction: each workspace is its own MoveWorkspace call, so
   * a failure part way through leaves the archive partly emptied. Each failed one
   * raises its own toast, which is the whole safety story.
   *
   * ONE refresh at the end, not one per workspace: a per-item reload costs N
   * round trips to fetch N-1 states nobody sees. `performDelete` takes the same
   * parameter for the same reason.
   */
  const unarchiveAll = async () => {
    const inProgressSection = store.getInProgressSection()
    if (!inProgressSection)
      return
    const ids = archivedWorkspaceIds()
    if (ids.length === 0)
      return
    const current = store.captureSectionAccount()
    for (const workspaceId of ids) {
      if (!current())
        return
      if (isWorkspaceArchived(workspaceId))
        await moveInHub(workspaceId, { sectionId: inProgressSection.id }, 'unarchive', 'bulk')
    }
    if (current())
      await props.loadSections()
  }

  /**
   * Delete every archived workspace, after ONE confirm naming the count.
   *
   * Sequential for the same reason as `unarchiveAll`, and for a second one:
   * suppressing the per-workspace confirm is what makes the operation usable at
   * all, and the dialog state behind it holds one payload, so N concurrent
   * opens would drop N-1 resolvers and hang.
   *
   * Not a transaction either. A failure part way through leaves the archive
   * partly emptied, with one warning toast per failed workspace.
   */
  const emptyArchive = async () => {
    const current = store.captureSectionAccount()
    const workspaceIds = archivedWorkspaceIds()
    // Nothing to confirm and nothing to do. `archiveWorkspace` and
    // `unarchiveWorkspace` guard a missing SECTION; nothing guarded an empty
    // item list, and asking "delete 0 workspaces?" is a prompt with no answer
    // worth giving.
    if (workspaceIds.length === 0)
      return
    if (props.onConfirmEmptyArchive) {
      const confirmed = await props.onConfirmEmptyArchive(workspaceIds.length)
      if (!confirmed)
        return
    }
    // A peer can restore a workspace during confirmation or any earlier
    // deletion. Check each confirmed workspace just before its own request.
    const deleted: string[] = []
    for (const workspaceId of workspaceIds) {
      if (!current())
        return
      if (isWorkspaceArchived(workspaceId) && await performDelete(workspaceId, 'empty-archive'))
        deleted.push(workspaceId)
    }
    if (current() && deleted.length > 0)
      await finishDelete(deleted)
  }

  const deleteWorkspace = async (workspaceId: string) => {
    const deletion = props.onConfirmDelete
      ? await props.onConfirmDelete(workspaceId)
      : { scratchFolders: [] }
    if (deletion)
      await performDelete(workspaceId, 'single', deletion.scratchFolders)
  }

  const canAddToSection = (section: Section): boolean => {
    return section.sectionType !== SectionType.WORKSPACES_ARCHIVED
      && isWorkspaceSection(section.sectionType)
  }

  // ---------------------------------------------------------------------------
  // Workspace DnD helpers
  // ---------------------------------------------------------------------------

  const isPinned = (workspaceId: string) => props.workspaces().find(w => w.id === workspaceId)?.pinned ?? false

  const handleWorkspaceDragEnd = ({ draggable, droppable }: DragEvent) => {
    if (!draggable || !droppable || draggable.id === droppable.id)
      return

    const dragId = String(draggable.id)
    const dropId = String(droppable.id)

    if (!dragId.startsWith('ws-'))
      return

    const wsId = dragId.slice(3)
    const fromSectionId = draggable.data?.sectionId as string

    let targetSectionId: string
    let position: string
    let anchor: DropAnchor | undefined

    if (dropId.startsWith('ws-')) {
      const targetWsId = dropId.slice(3)
      targetSectionId = droppable.data?.sectionId as string

      const sameList = fromSectionId === targetSectionId
      // A row stays in its group, so a drop on a row of the other group has no position.
      if (sameList && (!canReorderWithinSection(targetSectionId) || isPinned(wsId) !== isPinned(targetWsId)))
        return
      const items = listItems(targetSectionId)
      // Only the folders of a workspace decide its group, so a drop moves it inside of its group.
      const group = sameList
        ? (draggable.data?.groupRows as WorkspaceRowDragData['groupRows'] | undefined)?.()
        : undefined
      const sourceIndex = items.findIndex(item => item.workspaceId === wsId)
      const targetIndex = items.findIndex(item => item.workspaceId === targetWsId)
      anchor = group
        ? anchorInGroup(group, wsId, targetWsId)
        : { anchorWorkspaceId: targetWsId, afterAnchor: sameList && sourceIndex >= 0 && sourceIndex < targetIndex }
      const others = items.filter(item => item.workspaceId !== wsId)
      const anchorIndex = others.findIndex(item => item.workspaceId === anchor?.anchorWorkspaceId)
      // A workspace may arrive before its placement in the sync stream.
      if (!anchor || anchorIndex < 0)
        return
      position = positionAtInsertIdx(others, anchor.afterAnchor
        ? anchorIndex + 1
        : anchorIndex)
    }
    else if (dropId.startsWith('section-')) {
      targetSectionId = dropId.slice(8)
      if (fromSectionId === targetSectionId)
        return
      position = appendPosition(listItems(targetSectionId))
    }
    else {
      return
    }

    // An archive or restore needs the same confirmation and refresh as
    // the menu action. Keep the anchor through the entire operation.
    if ((targetSectionId === store.getArchivedSection()?.id) !== isWorkspaceArchived(wsId)) {
      void moveWorkspace(wsId, targetSectionId, position, anchor)
      return
    }

    // A reorder preserves the source row’s section assignment. The Hub
    // checks the archive state before writing the authoritative rank.
    const current = store.captureSectionAccount()
    const { clientSeq, promise: request } = requestWorkspaceMove(wsId, { sectionId: targetSectionId, position, anchor })
    const membership = store.getSectionForWorkspace(wsId) ?? ''
    props.onPendingWorkspaceMove?.(clientSeq, wsId, membership, position)
    store.moveWorkspace(wsId, membership, position)
    const done = startWorkspaceLoading(wsId)
    request
      .then(() => {
        if (current() && !props.isSyncConnected?.())
          void props.loadSections()
      })
      .catch((err: unknown) => {
        props.onDropPendingWorkspaceMove?.(clientSeq)
        if (!current())
          return
        showWarnToast('Failed to reorder workspace', err)
        void props.loadSections()
      })
      .finally(() => done())
  }

  // ---------------------------------------------------------------------------
  // Reactive helpers for content factories
  // ---------------------------------------------------------------------------

  /**
   * How recently a workspace was used: the highest `mru` across its tabs.
   *
   * Undefined when the caller supplied no tab accessor, or when no tab of the
   * workspace was activated this session -- `mru` is a per-session counter, so
   * "none" is a real answer and `sortWorkspaces` pins it last.
   */
  const workspaceRecency = (workspaceId: string): number | undefined => {
    const tabs = props.getTabsForWorkspace?.(workspaceId)
    if (!tabs || tabs.length === 0)
      return undefined
    let best: number | undefined
    for (const tab of tabs) {
      if (tab.mru !== undefined && (best === undefined || tab.mru > best))
        best = tab.mru
    }
    return best
  }

  /**
   * One section's workspaces, in the order the rows are drawn. The pinned ones come first,
   * because they form the first group of the section.
   *
   * The ONE place the view order is produced, so every consumer -- the rows,
   * the header menu's Collapse All, the repository list -- sees the same list.
   * `buildSectionGroups` above answers the MODEL order (lexorank); the filter
   * and the sort are applied here, on top of it.
   *
   * It is a plain function, and `useSidebarCore` calls it once per section
   * inside one memo. Calling it per read instead cost a fresh filter pass, a
   * fresh sort and two array copies six to eight times per section on every
   * tick of a global signal.
   */
  const getWorkspacesForGroup = (sectionId: string, groups: SectionGroup[]): readonly Workspace[] => {
    const group = groups.find(g => g.section.id === sectionId)
    if (!group)
      return []
    const filtered = filterWorkspaces(group.workspaces, sectionFilterQuery(sectionId) ?? '', props.titles.titleOf, props.searchableNames)
    const sorted = sortWorkspaces(filtered, workspaceSortOrder(), workspaceRecency, props.titles.titleOf)
    return group.section.sectionType === SectionType.WORKSPACES_ARCHIVED
      ? sorted
      : pinnedFirst(sorted)
  }

  return {
    // Signals
    renamingWorkspaceId,
    renameValue,

    // Grouping
    buildSectionGroups,

    // Operations
    startRename,
    cancelRename,
    commitRename,
    moveWorkspace,
    archiveWorkspace,
    moveCheckoutTabs,
    archiveCheckoutTabs,
    unarchiveWorkspace,
    setWorkspacePinned,
    getWorkspacesForGroup,
    unarchiveAll,
    emptyArchive,
    archivedWorkspaceIds,
    deleteWorkspace,
    canAddToSection,
    isWorkspaceArchived,
    isWorkspaceLoading,
    onRenameInput: (v: string) => setRenameValue(v),

    // DnD
    handleWorkspaceDragEnd,
  }
}

export type WorkspaceOperations = ReturnType<typeof useWorkspaceOperations>
