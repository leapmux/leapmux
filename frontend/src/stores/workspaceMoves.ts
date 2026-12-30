import type { SectionItem } from '~/generated/proto/leapmux/v1/section_pb'
import type { createSectionStore } from '~/stores/section.store'
import { onCleanup } from 'solid-js'
import { workspaceClient } from '~/api/clients'
import { showWarnToast } from '~/components/common/Toast'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { insertAt } from '~/lib/lexorank'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { classifySyncRpcError } from '~/lib/sync/errorClassification'
import { compareSectionItems } from '~/stores/section.store'

export interface WorkspaceReorder {
  workspaceId: string
  sectionId: string
  anchorWorkspaceId: string
  afterAnchor: boolean
  expectedPinned: boolean
  archived: boolean
  eligible: () => boolean
  connected: () => boolean
}

interface PendingWorkspaceMove extends WorkspaceReorder {
  seq?: bigint
  uncertain?: boolean
}

/** The two sidebars share one sender and one sequence of relative placements. */
export function createWorkspaceMoves(store: ReturnType<typeof createSectionStore>, refresh: () => Promise<void>, announce?: () => void) {
  let pending: PendingWorkspaceMove[] = []
  let baseline: SectionItem[] | undefined
  let active: PendingWorkspaceMove | undefined
  let successful = 0n

  function reset() {
    pending = []
    active = undefined
    baseline = undefined
    successful = 0n
  }
  onCleanup(reset)

  function project() {
    if (!baseline)
      return
    const archive = store.getArchivedSection()?.id
    let rows = baseline
    for (const move of pending) {
      const source = rows.find(item => item.workspaceId === move.workspaceId)
      if (!source || (source.sectionId === archive) !== move.archived)
        continue
      const peers = rows.filter(item => item !== source && (item.sectionId === archive) === move.archived).sort(compareSectionItems)
      const target = peers.findIndex(item => item.workspaceId === move.anchorWorkspaceId)
      if (target < 0)
        continue
      const { rank, respaced } = insertAt(peers.map(row => row.position), target + Number(move.afterAnchor))
      const updates = new Map([[source, rank]])
      respaced.forEach((position, i) => updates.set(peers[i]!, position))
      rows = rows.map(item => updates.has(item) ? { ...item, position: updates.get(item)! } : item)
    }
    store.setItems(rows)
    if (!pending.length)
      baseline = undefined
  }

  function coverage() {
    return { successful, uncertain: new Set(pending.filter(move => move.uncertain)) }
  }

  function accept(items: SectionItem[], ack: bigint, read?: ReturnType<typeof coverage>) {
    pending = pending.filter(move => move.seq === undefined || (move.seq > (read?.successful ?? ack)
      && !(read ? read.uncertain.has(move) : move.uncertain)))
    baseline = items
    project()
  }

  async function drain() {
    if (active)
      return
    const move = pending.find(item => item.seq === undefined)
    if (!move)
      return
    active = move
    const current = store.captureSectionAccount()
    try {
      if (!move.eligible()) {
        pending = pending.filter(item => item !== move)
        project()
        showWarnToast('The workspace changed. Try moving the row again.')
        return
      }
      move.seq = nextLaneClientSeq('workspace-order')
      await workspaceClient.moveWorkspace({
        workspaceId: move.workspaceId,
        sectionId: move.sectionId,
        anchorWorkspaceId: move.anchorWorkspaceId,
        afterAnchor: move.afterAnchor,
        expectedPinned: move.expectedPinned,
        expectedArchiveState: move.archived ? WorkspaceArchiveState.ARCHIVED : WorkspaceArchiveState.ACTIVE,
        clientId: laneClientId('workspace-order'),
        clientSeq: move.seq,
      })
      if (active !== move || !current())
        return
      successful = move.seq
      announce?.()
      if (!move.connected() && pending.includes(move))
        void refresh()
    }
    catch (err) {
      if (active !== move || !current())
        return
      if (classifySyncRpcError(err) === 'unknown') {
        move.uncertain = true
        showWarnToast('The Hub did not confirm the workspace order. Check the sidebar.')
      }
      else {
        pending = pending.filter(item => item !== move)
        project()
        showWarnToast('Failed to reorder workspace', err)
      }
      void refresh()
    }
    finally {
      if (active === move) {
        active = undefined
        if (current())
          void drain()
      }
    }
  }

  function submit(move: WorkspaceReorder) {
    baseline ??= store.state.items.map(item => ({ ...item }))
    pending.push(move)
    project()
    void drain()
  }
  return { submit, accept, reset, coverage }
}
