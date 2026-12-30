import type { Section, SectionItem, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { createSectionStore } from '~/stores/section.store'
import type { createWorkspaceStore } from '~/stores/workspace.store'
import { equals } from '@bufbuild/protobuf'
import { batch, createComputed, createEffect, on, onCleanup, untrack } from 'solid-js'
import { sectionClient, workspaceClient } from '~/api/clients'
import { showWarnToast, showWarnToastUnlessDisconnected } from '~/components/common/Toast'
import { WorkspaceArchiveState } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createIdentityCache } from '~/lib/identityCache'
import { createKeyedQueue } from '~/lib/keyedQueue'
import { insertAt } from '~/lib/lexorank'
import { laneClientId, nextLaneClientSeq } from '~/lib/sync/clientId'
import { classifySyncRpcError } from '~/lib/sync/errorClassification'
import { compareSectionItems } from '~/stores/section.store'

const sectionsLaneQueue = createKeyedQueue()

/** Serialize all `'sections'` lane RPCs so wire `clientSeq` matches dispatch order. */
function runOnSectionsLane<T>(fn: (clientId: string, clientSeq: bigint) => Promise<T>): Promise<T> {
  return sectionsLaneQueue.run('sections', () => fn(laneClientId('sections'), nextLaneClientSeq('sections')))
}

interface PendingSectionMove {
  clientSeq: bigint
  sectionId: string
  sidebar: Sidebar
  position: string
}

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

function prunePendingMoves<T extends { clientSeq: bigint }>(list: T[], ackedClientSeq: number | undefined): void {
  if (ackedClientSeq === undefined || list.length === 0)
    return
  const acked = BigInt(ackedClientSeq)
  let write = 0
  for (let i = 0; i < list.length; i++) {
    if (list[i]!.clientSeq > acked)
      list[write++] = list[i]!
  }
  list.length = write
}

interface UseWorkspaceLoaderOpts {
  announceReorder?: () => void
  userId: () => string | undefined
  workspaceStore: ReturnType<typeof createWorkspaceStore>
  sectionStore: ReturnType<typeof createSectionStore>
  /** When true, skip the duplicate mount HTTP load while `/ws/userevents` bootstraps. */
  deferInitialLoadToSync?: () => boolean
}

export function useWorkspaceLoader(opts: UseWorkspaceLoaderOpts) {
  const { workspaceStore, sectionStore } = opts

  // Stabilize the identity of fetched proto objects so the sidebar's
  // <For>s don't unmount and remount every row when the lists are
  // refreshed (e.g. after a moveSection rollback). See `lib/identityCache.ts`.
  const workspaceIdentity = createIdentityCache<Workspace>({
    keyOf: w => w.id,
    // By value: `createdAt` is a nested Timestamp message that every reply
    // decodes afresh, so the default shallow comparison never matched.
    equals: (cached, fresh) => equals(WorkspaceSchema, cached, fresh),
  })
  const sectionIdentity = createIdentityCache<Section>({
    keyOf: s => s.id,
  })
  const sectionItemIdentity = createIdentityCache<SectionItem>({
    // SectionItems don't have their own id; (sectionId, workspaceId) is unique.
    keyOf: i => `${i.sectionId}\u0000${i.workspaceId}`,
  })

  // Both loaders run from several places at once, including mount, the workspace
  // lifecycle stream, the create/delete dialogs, useWorkspaceOperations -- so
  // two requests are routinely in flight together. Without a sequence number
  // whichever ANSWERS last wins regardless of which was ASKED last, so a slow
  // earlier response resurrects a just-deleted workspace (or drops a
  // just-created one) until the next lifecycle event, and the first response
  // to land clears `loading` while another request is still outstanding. Each
  // workspace load only writes back if it is still the newest. Sections use
  // the revision read with the data. The request sequence owns loading and errors.
  let workspaceSeq = 0
  let sectionSeq = 0
  const pendingSectionMoves: PendingSectionMove[] = []
  let sectionRevision = 0n
  let acceptedLists = 0
  const moves = createWorkspaceMoves(sectionStore, loadSections, opts.announceReorder)

  let generation = 0
  let disposed = false
  createComputed(() => {
    opts.userId()
    generation++
    pendingSectionMoves.length = 0
    moves.reset()
    sectionRevision = 0n
    acceptedLists = 0
    untrack(() => {
      workspaceStore.reset()
      sectionStore.reset()
    })
    workspaceIdentity.clear()
    sectionIdentity.clear()
    sectionItemIdentity.clear()
  })
  onCleanup(() => {
    disposed = true
  })
  function captureLifetime() {
    const account = untrack(opts.userId)
    const captured = generation
    return () => !disposed && Boolean(account) && opts.userId() === account && captured === generation
  }

  const loadWorkspaces = async () => {
    const isCurrent = captureLifetime()
    if (!isCurrent())
      return
    const seq = ++workspaceSeq
    workspaceStore.setLoading(true)
    try {
      const resp = await workspaceClient.listWorkspaces({})
      if (!isCurrent() || seq !== workspaceSeq)
        return
      workspaceStore.setError(null)
      workspaceStore.setWorkspaces(workspaceIdentity.stabilize(resp.workspaces as Workspace[]))
    }
    catch (err) {
      if (!isCurrent() || seq !== workspaceSeq)
        return
      // The recorded error is what keeps the shell from concluding the active
      // workspace is gone and switching away from it (see
      // `resolveActiveWorkspace`); the toast is what tells the user their
      // sidebar is stale rather than empty.
      workspaceStore.setError(formatErrorMessage(err, 'Failed to load workspaces'))
      showWarnToastUnlessDisconnected('Failed to load workspaces', err)
    }
    finally {
      if (isCurrent() && seq === workspaceSeq) {
        workspaceStore.setLoading(false)
        // Marked on BOTH outcomes: `loaded` means "an attempt finished", which
        // is what lets resolveActiveWorkspace tell "you own nothing" apart from
        // "we have not asked yet". The error path is separately recorded above.
        workspaceStore.markLoaded()
      }
    }
  }

  // An archive reply and its lifecycle event can both trigger a refresh.
  // The caller that expands Archived needs the result of the newest read.
  let latestSectionLoad: Promise<void>
  function loadSections(): Promise<void> {
    const seq = ++sectionSeq
    const load = readSections(seq)
    if (seq === sectionSeq)
      latestSectionLoad = load
    return load
  }

  async function readSections(seq: number): Promise<void> {
    const isCurrent = captureLifetime()
    if (!isCurrent())
      return
    const coverage = moves.coverage()
    const accepted = acceptedLists
    sectionStore.setLoading(true)
    try {
      const resp = await sectionClient.listSections({})
      if (!isCurrent())
        return
      acceptSections(resp.sections, resp.items, resp.rev, undefined, 0n, coverage, seq === sectionSeq)
      if (seq !== sectionSeq)
        return await latestSectionLoad
    }
    catch (err) {
      if (!isCurrent())
        return
      if (seq !== sectionSeq)
        return await latestSectionLoad
      if (acceptedLists !== accepted)
        return
      sectionStore.setError(formatErrorMessage(err, 'Failed to load sections'))
      showWarnToastUnlessDisconnected('Failed to load sections', err)
    }
    finally {
      if (isCurrent() && seq === sectionSeq) {
        sectionStore.setLoading(false)
        // Marked on BOTH outcomes: AppShell's boot overlay waits on `loaded`
        // the same way it waits on the workspace list — "an attempt finished".
        sectionStore.markLoaded()
      }
    }
  }

  const applyWorkspacesDelta = (workspaces: readonly Workspace[]) => {
    if (disposed || !untrack(opts.userId))
      return
    ++workspaceSeq
    batch(() => {
      workspaceStore.setError(null)
      workspaceStore.setWorkspaces(workspaceIdentity.stabilize(workspaces))
      workspaceStore.setLoading(false)
      workspaceStore.markLoaded()
    })
  }

  function acceptSections(
    sections: readonly Section[],
    items: readonly SectionItem[],
    rev: bigint,
    ackedClientSeq?: number,
    orderAck = 0n,
    read?: ReturnType<typeof moves.coverage>,
    ownsError = true,
  ) {
    if (disposed || !untrack(opts.userId) || rev < sectionRevision)
      return
    sectionRevision = rev
    if (ownsError)
      acceptedLists++
    prunePendingMoves(pendingSectionMoves, ackedClientSeq)
    const stableSections = sectionIdentity.stabilize(sections)
    const displaySections = pendingSectionMoves.length === 0
      ? stableSections
      : stableSections.map((sec) => {
          // Each move states the whole place, so the last one wins.
          const move = pendingSectionMoves.findLast(pending => pending.sectionId === sec.id)
          return move === undefined
            ? sec
            : { ...sec, sidebar: move.sidebar, position: move.position }
        })
    const stableItems = sectionItemIdentity.stabilize(items)
    batch(() => {
      if (ownsError)
        sectionStore.setError(null)
      sectionStore.setSections(displaySections)
      moves.accept(stableItems, orderAck, read)
      sectionStore.markLoaded()
    })
  }

  function applySectionsDelta(sections: readonly Section[], items: readonly SectionItem[], rev: bigint, sectionAck?: number, orderAck?: bigint) {
    acceptSections(sections, items, rev, sectionAck, orderAck)
  }

  createEffect(on(opts.userId, (account) => {
    if (!account)
      return
    if (opts.deferInitialLoadToSync?.()) {
      const timer = setTimeout(() => {
        if (disposed)
          return
        if (!workspaceStore.state.loaded)
          void loadWorkspaces()
        if (!sectionStore.state.loaded)
          void loadSections()
      }, 1500)
      onCleanup(() => clearTimeout(timer))
      return
    }
    void loadWorkspaces()
    void loadSections()
  }))

  const handleMoveSection = (sectionId: string, sidebar: Sidebar, position: string) => {
    sectionStore.moveSection(sectionId, sidebar, position)
  }

  const handleMoveSectionServer = (sectionId: string, sidebar: Sidebar, position: string) => {
    const isCurrent = captureLifetime()
    if (!isCurrent())
      return
    let assignedSeq: bigint | undefined
    void runOnSectionsLane(async (clientId, clientSeq) => {
      if (!isCurrent())
        return
      assignedSeq = clientSeq
      pendingSectionMoves.push({
        clientSeq,
        sectionId,
        sidebar,
        position,
      })
      await sectionClient.moveSection({
        sectionId,
        sidebar,
        position,
        clientId,
        clientSeq,
      })
    })
      .catch((err: unknown) => {
        if (assignedSeq !== undefined) {
          const idx = pendingSectionMoves.findIndex(m => m.clientSeq === assignedSeq)
          if (idx >= 0)
            pendingSectionMoves.splice(idx, 1)
        }
        if (!isCurrent())
          return
        showWarnToast('Failed to move section', err)
        void loadSections()
      })
  }

  return {
    loadWorkspaces,
    loadSections,
    applyWorkspacesDelta,
    applySectionsDelta,
    recordPendingWorkspaceMove: moves.submit,
    handleMoveSection,
    handleMoveSectionServer,
  }
}
