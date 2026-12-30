import type { DragEvent } from '@thisbeyond/solid-dnd'
import type { useCheckoutTabMove } from './useCheckoutTabMove'
import type { WorkspaceReorder } from './useWorkspaceLoader'
import type { AutomationRef } from '~/components/automation/automationShell'
import type { WorkspaceDeletion } from '~/components/workspace/DeleteWorkspaceDialog'
import type { WorkspaceRowDragData } from '~/components/workspace/workspaceGroups'
import type { CheckoutPlace } from '~/components/workspace/workspaceTabTree.model'
import type { Section } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { createSectionStore } from '~/stores/section.store'
import type { Tab } from '~/stores/tab.types'

import type { WorkspaceTitlesStore } from '~/stores/workspaceTitles.store'
import { createSignal } from 'solid-js'
import { workspaceClient } from '~/api/clients'
import { deleteAutomation, deleteOnMachines, failureText, isAutomationDeleting, offlineText, renameAutomation } from '~/components/automation/automationActions'
import { showWarnToast, showWarnToastWithLoggedCause } from '~/components/common/Toast'
import { machineName } from '~/components/memory/memoryNames'
import { anchorInGroup } from '~/components/workspace/workspaceGroups'
import { canReorderWithinSection, sectionFilterQuery, workspaceSortOrder } from '~/components/workspace/workspaceListState'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionType } from '~/generated/proto/leapmux/v1/section_pb'
import { appendPosition, positionAtInsertIdx } from '~/lib/lexorank'
import { pluralize } from '~/lib/plural'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { cleanName } from '~/lib/validate'
import { filterWorkspaces, pinnedFirst, sortWorkspaces } from '~/lib/workspaceSort'
import { searchableWorkspaceTitle, workspaceTitleText } from '~/lib/workspaceTitle'
import { compareSectionItems } from '~/stores/section.store'
import { isWorkspaceSection } from './sectionUtils'
import { createWorkspaceDeletion } from './workspaceDeletion'

export interface SectionGroup {
  section: Section
  workspaces: Workspace[]
}

export interface UseWorkspaceOperationsProps {
  workspaces: () => readonly Workspace[]
  /** The titles, which only the Workers keep. */
  titles: Pick<WorkspaceTitlesStore, 'automationOf' | 'rename' | 'renameBlockedReason' | 'titleOf'>
  /** Whether a Worker is online. Only the Worker of an Automation can rename and delete it. */
  isWorkerOnline: (workerId: string) => boolean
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
  /** Monotonic MRU counter lookup for a tab, or undefined when untouched. */
  getTabMru: (tabId: string) => number | undefined
  /** Reactive MRU version counter; subscribed only when sort mode is `'recent'`. */
  getMruVersion: () => number
  /** What the filter finds a workspace by, besides its title. */
  searchableNames?: ((workspaceId: string) => readonly string[]) | undefined
  onPostArchiveWorkspace?: (workspaceId: string) => void
  onPendingWorkspaceMove?: (move: WorkspaceReorder) => void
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

  /** The Automation of a workspace, with its present title. */
  const automationOf = (workspaceId: string): AutomationRef | undefined => {
    const row = props.workspaces().find(({ id }) => id === workspaceId) ?? { id: workspaceId }
    const automation = props.titles.automationOf(row)
    return automation && { ...automation, workspaceId, name: workspaceTitleText(props.titles.titleOf(row)) }
  }

  /** Why nobody can rename a workspace now, or undefined. The name of an Automation stands at its machine. */
  const renameBlockedReason = (workspace: Workspace): string | undefined => {
    const automation = props.titles.automationOf(workspace)
    return automation && !props.isWorkerOnline(automation.workerId)
      ? offlineText(automation.workerId)
      : props.titles.renameBlockedReason(workspace)
  }

  /**
   * Persist a workspace rename after cleaning the raw title.
   *
   * Refuses while no Worker can take a title, or while the present one did not arrive,
   * because the new title would replace one that the user never saw. Also refuses an
   * ARCHIVED workspace, which only the app can do: a Worker does not know the archive,
   * so it accepts the title (and a row can be dragged onto Archived while its inline
   * input is still open). Uses `cleanName` rather than `sanitizeName` so over-limit
   * titles are trimmed to the limit instead of forwarded raw.
   */
  const renameWorkspace = async (
    id: string,
    rawTitle: string,
    seenTitle?: { title: string, changeId: string },
  ) => {
    const title = cleanName(rawTitle)
    if (!id || !title || isWorkspaceArchived(id))
      return
    let seen = seenTitle
    if (!seen) {
      const workspace = props.workspaces().find(w => w.id === id) ?? ({ id } as Workspace)
      if (renameBlockedReason(workspace) !== undefined)
        return
      const current = props.titles.titleOf(workspace)
      if (current.kind !== 'known')
        return
      seen = current
    }
    if (title === seen.title)
      return
    const done = startWorkspaceLoading(id)
    try {
      const automation = automationOf(id)
      if (automation) {
        // The title of its workspace follows the name, so only a save of the Automation changes both.
        const result = await renameAutomation(automation, title, seen.title)
        if (result.kind === 'conflict')
          showWarnToast(`Another device renamed this Automation to "${result.name}".`)
        return
      }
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
   * Send a workspace lifecycle or explicit placement request.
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

  const { finishDelete, performDelete: deleteAtHub } = createWorkspaceDeletion({
    sectionStore: store,
    loadSections: () => props.loadSections(),
    onRefreshWorkspaces: () => props.onRefreshWorkspaces(),
    onDeleteWorkspace: id => props.onDeleteWorkspace?.(id),
    isSyncConnected: () => props.isSyncConnected?.() ?? false,
  })

  /**
   * Delete one workspace, WITHOUT asking.
   *
   * Split out of `deleteWorkspace` so `emptyArchive` can ask once for the whole
   * set instead of N times. It is not exported: every caller outside this hook
   * goes through `deleteWorkspace` and gets the confirm.
   */
  const performDelete = async (...args: Parameters<typeof deleteAtHub>): Promise<boolean> => {
    const done = startWorkspaceLoading(args[0])
    try {
      return await deleteAtHub(...args)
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

  /** Delete an archived Automation at its machine, without its family and without its scratch folders. */
  const deleteArchivedAutomation = async (automation: AutomationRef): Promise<boolean> => {
    const current = store.captureSectionAccount()
    const done = startWorkspaceLoading(automation.workspaceId)
    try {
      await deleteOnMachines(automation)
      return true
    }
    catch (err) {
      if (current())
        showWarnToastWithLoggedCause(`LeapMux could not delete “${automation.name}”. ${failureText(err, automation.workerId)}`, err)
      return false
    }
    finally {
      done()
    }
  }

  /** Say which Automations stay in the archive, because only their own machine can delete them. */
  const reportOfflineAutomations = (automations: readonly AutomationRef[], unknownOffline = 0) => {
    const total = automations.length + unknownOffline
    if (total === 0)
      return
    const machines = [...new Set(automations.map(({ workerId }) => machineName(workerId)))]
    const verb = total === 1 ? 'stays' : 'stay'
    if (machines.length === 0) {
      showWarnToast(`${pluralize(total, 'Automation')} ${verb} in the archive, because ${total === 1 ? 'its machine is' : 'their machines are'} offline.`)
      return
    }
    const are = machines.length === 1 && unknownOffline === 0 ? 'is' : 'are'
    const machineText = unknownOffline > 0
      ? `${new Intl.ListFormat('en').format(machines)} and ${pluralize(unknownOffline, 'other offline machine')}`
      : new Intl.ListFormat('en').format(machines)
    showWarnToast(`${pluralize(total, 'Automation')} ${verb} in the archive, because ${machineText} ${are} offline.`)
  }

  const isAutomationWorkspace = (workspaceId: string) =>
    props.workspaces().some(w => w.id === workspaceId && w.forAutomation)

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
    const offline: AutomationRef[] = []
    let unknownOffline = 0
    for (const workspaceId of workspaceIds) {
      if (!current())
        return
      if (!isWorkspaceArchived(workspaceId))
        continue
      const automation = automationOf(workspaceId)
      if (!automation && isAutomationWorkspace(workspaceId)) {
        unknownOffline++
        continue
      }
      if (automation && !props.isWorkerOnline(automation.workerId)) {
        offline.push(automation)
        continue
      }
      if (await (automation ? deleteArchivedAutomation(automation) : performDelete(workspaceId, 'empty-archive')))
        deleted.push(workspaceId)
    }
    if (!current())
      return
    reportOfflineAutomations(offline, unknownOffline)
    if (deleted.length > 0)
      await finishDelete(deleted)
  }

  const deleteWorkspace = async (workspaceId: string) => {
    const automation = automationOf(workspaceId)
    if (automation) {
      await deleteAutomation(automation)
      return
    }
    if (isAutomationWorkspace(workspaceId)) {
      showWarnToast('LeapMux cannot delete this Automation while its machine is offline.')
      return
    }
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

  const workspaceDeleting = (id: string) => {
    const automation = automationOf(id)
    return automation && isAutomationDeleting(automation.automationId)
  }

  function reorderWorkspace(wsId: string, sectionId: string, targetId: string, data: WorkspaceRowDragData) {
    const scope = data.scope()
    if (!scope || !canReorderWithinSection(sectionId) || wsId === targetId)
      return
    const { peers, group, pinned: expectedPinned, archived } = scope
    const from = peers.indexOf(wsId)
    const to = peers.indexOf(targetId)
    if (from < 0 || to < 0)
      return
    const anchor = group ? anchorInGroup(peers, wsId, targetId) : { anchorWorkspaceId: targetId, afterAnchor: from < to }
    if (!anchor)
      return
    const eligible = () => {
      const live = data.groupRows()
      const items = listItems(sectionId)
      const valid = (id: string) => props.workspaces().some(row => row.id === id)
        && isPinned(id) === expectedPinned && !workspaceDeleting(id) && isWorkspaceArchived(id) === archived
        && items.some(item => item.workspaceId === id)
        && data.liveGroup(id) === group && (group === undefined || live?.includes(id) === true)
      return canReorderWithinSection(sectionId) && valid(wsId) && valid(targetId) && valid(anchor.anchorWorkspaceId)
    }
    if (eligible()) {
      props.onPendingWorkspaceMove?.({
        workspaceId: wsId,
        sectionId,
        expectedPinned,
        archived,
        eligible,
        ...anchor,
        connected: () => props.isSyncConnected?.() ?? false,
      })
    }
  }

  const handleWorkspaceDragEnd = ({ draggable, droppable }: DragEvent) => {
    if (!draggable || !droppable || draggable.id === droppable.id)
      return

    const dragId = String(draggable.id)
    const dropId = String(droppable.id)

    if (!dragId.startsWith('ws-'))
      return

    const wsId = dragId.slice(3)
    const data = draggable.data as WorkspaceRowDragData
    const fromSectionId = data?.sectionId
    const scope = data?.scope?.()
    if (!scope || workspaceDeleting(wsId) || isWorkspaceArchived(wsId) !== scope.archived)
      return

    let targetSectionId: string
    let position: string
    let anchor: DropAnchor | undefined

    if (dropId.startsWith('ws-')) {
      const targetWsId = dropId.slice(3)
      targetSectionId = droppable.data?.sectionId as string

      if (fromSectionId === targetSectionId) {
        reorderWorkspace(wsId, targetSectionId, targetWsId, data)
        return
      }
      const items = listItems(targetSectionId)
      anchor = { anchorWorkspaceId: targetWsId, afterAnchor: false }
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
    }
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
      const mru = props.getTabMru(tab.id)
      if (mru !== undefined && (best === undefined || mru > best))
        best = mru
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
  const recentSortCache = new Map<string, {
    direction: 'asc' | 'desc'
    result: readonly Workspace[]
  }>()

  const sameWorkspaceSet = (a: readonly Workspace[], b: readonly Workspace[]): boolean => {
    if (a.length !== b.length)
      return false
    const byId = new Map<string, Workspace>()
    for (const w of a)
      byId.set(w.id, w)
    for (const w of b) {
      if (byId.get(w.id) !== w)
        return false
    }
    return true
  }

  const isStillOrderedByRecency = (ordered: readonly Workspace[], direction: 'asc' | 'desc'): boolean => {
    if (ordered.length <= 1)
      return true
    let prev = workspaceRecency(ordered[0]!.id)
    for (let i = 1; i < ordered.length; i++) {
      const curr = workspaceRecency(ordered[i]!.id)
      // Untouched workspaces (`undefined`) always trail touched ones in both directions;
      // fall back to full `sortWorkspaces` when ties or undefined transitions occur.
      if (prev === undefined || curr === undefined)
        return false
      if (direction === 'desc' ? prev <= curr : prev >= curr)
        return false
      prev = curr
    }
    return true
  }

  const getWorkspacesForGroup = (sectionId: string, groups: SectionGroup[]): readonly Workspace[] => {
    const group = groups.find(g => g.section.id === sectionId)
    if (!group)
      return []
    const filtered = filterWorkspaces(group.workspaces, sectionFilterQuery(sectionId) ?? '', props.titles.titleOf, props.searchableNames)
    const pinFirst = group.section.sectionType !== SectionType.WORKSPACES_ARCHIVED
    const sortOrder = workspaceSortOrder()
    if (sortOrder.key === 'recent') {
      props.getMruVersion()
      const cached = recentSortCache.get(sectionId)
      if (
        cached
        && cached.direction === sortOrder.direction
        && sameWorkspaceSet(cached.result, filtered)
        && isStillOrderedByRecency(cached.result, sortOrder.direction)
      ) {
        return pinFirst ? pinnedFirst(cached.result) : cached.result
      }
      const sorted = sortWorkspaces(filtered, sortOrder, workspaceRecency, props.titles.titleOf)
      recentSortCache.set(sectionId, { direction: sortOrder.direction, result: sorted })
      return pinFirst ? pinnedFirst(sorted) : sorted
    }
    recentSortCache.delete(sectionId)
    const sorted = sortWorkspaces(filtered, sortOrder, workspaceRecency, props.titles.titleOf)
    return pinFirst ? pinnedFirst(sorted) : sorted
  }

  return {
    // Grouping
    buildSectionGroups,

    // Operations
    renameBlockedReason,
    renameWorkspace,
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

    // DnD
    handleWorkspaceDragEnd,
    reorderWorkspace,
  }
}

export type WorkspaceOperations = ReturnType<typeof useWorkspaceOperations>
