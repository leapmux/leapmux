import type { SectionItem } from '~/generated/proto/leapmux/v1/section_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { LayoutState } from '~/lib/layout'
import type { createSectionStore } from '~/stores/section.store'
import { Code, ConnectError } from '@connectrpc/connect'
import { batch, createComputed, createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { layoutClient, workspaceClient } from '~/api/clients'
import { formatErrorMessage } from '~/lib/errors'
import { fetchAllPages } from '~/lib/fetchAllPages'
import { layoutStateFromSnapshot, sliceLayoutState } from '~/lib/layout'
import { createLogger } from '~/lib/logger'
import { shallowEqualArrays } from '~/lib/shallowEqual'

const log = createLogger('archivedWorkspaces')

interface ArchivedWorkspacesDeps {
  /** The Hub user. A change drops everything, because each account has its own archive. */
  userId: () => string | null | undefined
  sectionStore: ReturnType<typeof createSectionStore>
  /** What the Hub pushes. It holds the active workspaces only. */
  liveWorkspaces: () => readonly Workspace[]
  liveLayout: () => LayoutState | null
  activeWorkspaceId: () => string | null | undefined
  orderPending?: (workspaceId: string) => boolean
}

/** An answer of the Hub, which the state takes in once. */
interface Answer {
  seq: number
  workspaces: readonly Workspace[]
  layout?: LayoutState | undefined
}

interface ArchiveRead {
  lifetime: symbol
  pending: Promise<void>
}

interface ArchiveLayoutRead {
  lifetime: symbol
  requiredRevision: bigint
  pending?: Promise<void> | undefined
}

interface ArchiveState {
  /** The members of the archive, or undefined before the sections loaded. */
  archivedIds: ReadonlySet<string> | undefined
  /** The workspaces that a section item places and the live state lacks. */
  rows: ReadonlyMap<string, Workspace>
  layouts: ReadonlyMap<string, LayoutState>
  /** The last live row of each workspace that a section item still places. */
  lastRows: ReadonlyMap<string, Workspace>
  /** The last live layout that held the open workspace. */
  openLayout: { workspaceId: string, state: LayoutState } | undefined
  /** The members that entered the archive, and whose data nothing here holds. */
  missing: ReadonlySet<string>
  lifetimes: ReadonlyMap<string, symbol>
  answered: number
}

const EMPTY: ArchiveState = {
  archivedIds: undefined,
  rows: new Map(),
  layouts: new Map(),
  lastRows: new Map(),
  openLayout: undefined,
  missing: new Set(),
  lifetimes: new Map(),
  answered: 0,
}

interface Inputs {
  items: readonly SectionItem[]
  archivedSectionId: string | undefined
  liveWorkspaces: readonly Workspace[]
  liveLayout: LayoutState | null
  activeId: string | null
  /** Whether the user opened the archive, and its pages load or are loaded. */
  started: boolean
  answers: readonly Answer[]
}

/**
 * The next state of the archive. A section item decides which workspaces exist, and the live
 * state wins once it covers that membership. So a late answer cannot bring back a deleted workspace, and an entry
 * stays until the live state holds the workspace again.
 */
function nextState(prev: ArchiveState, input: Inputs): ArchiveState {
  const { liveLayout, activeId } = input
  const live = new Map(input.liveWorkspaces.map(row => [row.id, row]))
  const placed = new Set<string>()
  const archivedIds = new Set<string>()
  for (const item of input.items) {
    placed.add(item.workspaceId)
    if (item.sectionId === input.archivedSectionId)
      archivedIds.add(item.workspaceId)
  }

  const lifetimes = new Map<string, symbol>()
  for (const id of archivedIds) {
    lifetimes.set(id, prev.lifetimes.get(id) ?? Symbol('archive lifetime'))
    live.delete(id)
  }
  const rows = new Map<string, Workspace>()
  const layouts = new Map<string, LayoutState>()
  const lacksLiveLayout = (id: string) => archivedIds.has(id) || liveLayout?.workspaces[id] === undefined
  for (const [id, row] of prev.rows) {
    if (placed.has(id) && !live.has(id))
      rows.set(id, row)
  }
  for (const [id, layout] of prev.layouts) {
    if (placed.has(id) && lacksLiveLayout(id))
      layouts.set(id, layout)
  }
  let answered = prev.answered
  for (const answer of input.answers) {
    if (answer.seq <= prev.answered)
      continue
    answered = answer.seq
    for (const row of answer.workspaces) {
      // The page can be older than the live row that this browser saw last.
      if (archivedIds.has(row.id) && !live.has(row.id) && !rows.has(row.id))
        rows.set(row.id, row)
    }
    for (const id of Object.keys(answer.layout?.workspaces ?? {})) {
      if (archivedIds.has(id) && (layouts.get(id)?.rev ?? 0n) <= answer.layout!.rev)
        layouts.set(id, answer.layout!)
    }
  }

  // The open workspace stays open with its last live data, also when nobody opened the archive.
  const wanted = new Set(input.started
    ? archivedIds
    : [])
  if (activeId)
    wanted.add(activeId)
  const missing = new Set<string>()
  for (const id of wanted) {
    if (!placed.has(id) || live.has(id) || rows.has(id))
      continue
    const last = prev.lastRows.get(id)
    if (last)
      rows.set(id, last)
    // The pages deliver every workspace that was a member before.
    else if (prev.missing.has(id) || (input.started && prev.archivedIds !== undefined && !prev.archivedIds.has(id)))
      missing.add(id)
  }

  const openLayout = activeId && liveLayout && !lacksLiveLayout(activeId)
    ? { workspaceId: activeId, state: liveLayout }
    : prev.openLayout?.workspaceId === activeId
      ? prev.openLayout
      : undefined
  if (activeId && openLayout && placed.has(activeId) && lacksLiveLayout(activeId) && !layouts.has(activeId))
    layouts.set(activeId, sliceLayoutState(openLayout.state, activeId))

  const lastRows = new Map(live)
  for (const [id, row] of prev.lastRows) {
    if (!lastRows.has(id) && placed.has(id))
      lastRows.set(id, row)
  }
  return { archivedIds, rows, layouts, lastRows, openLayout, missing, answered, lifetimes }
}

function isNotFound(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.NotFound
}

/**
 * The archived workspaces, which the Hub does not push. Their rows load when the user opens
 * the archive, and a layout loads when the user opens its workspace. `loadWorkspace` loads one
 * workspace for a link or a command that opens it.
 */
export function createArchivedWorkspacesStore(deps: ArchivedWorkspacesDeps) {
  const [started, setStarted] = createSignal(false)
  const [loading, setLoading] = createSignal(false)
  const [loaded, setLoaded] = createSignal(false)
  const [error, setError] = createSignal<string>()
  const [answers, setAnswers] = createSignal<readonly Answer[]>([])
  let seq = 0
  let generation = 0
  let layoutReads = new Map<string, ArchiveLayoutRead>()
  let rowReads = new Map<string, ArchiveRead>()

  createComputed(on(deps.userId, () => {
    generation++
    layoutReads = new Map()
    rowReads = new Map()
    batch(() => {
      setStarted(false)
      setLoading(false)
      setLoaded(false)
      setError(undefined)
      setAnswers([])
    })
  }))
  onCleanup(() => {
    generation++
  })
  const captureAccount = () => {
    const captured = generation
    return () => captured === generation
  }

  let lastGeneration = generation
  const state = createMemo<ArchiveState>((prev) => {
    if (lastGeneration !== generation) {
      lastGeneration = generation
      prev = EMPTY
    }
    const { sectionStore } = deps
    if (!deps.userId() || !sectionStore.state.loaded)
      return EMPTY
    return nextState(prev, {
      items: [...sectionStore.assignments().values()],
      archivedSectionId: sectionStore.getArchivedSection()?.id,
      liveWorkspaces: deps.liveWorkspaces(),
      liveLayout: deps.liveLayout(),
      activeId: deps.activeWorkspaceId() ?? null,
      started: started(),
      answers: answers(),
    })
  }, EMPTY)

  const lifetime = (id: string) => state().lifetimes.get(id)
  const marker = (id: string) => deps.sectionStore.assignments().get(id)?.archivedLayoutRev ?? 0n
  const rows = createMemo(() => [...state().rows.values()], [], { equals: shallowEqualArrays })
  const layouts = createMemo(() => [...state().layouts.values()], [], { equals: shallowEqualArrays })

  function receive(workspaces: readonly Workspace[], layout?: LayoutState): void {
    const answered = untrack(state).answered
    seq++
    setAnswers(pending => [...pending.filter(answer => answer.seq > answered), { seq, workspaces, layout }])
  }

  /** Load every page. A call while the pages load, or after they loaded, does nothing. */
  async function load(): Promise<void> {
    if (loading() || loaded() || !deps.userId())
      return
    const current = captureAccount()
    batch(() => {
      setStarted(true)
      setLoading(true)
      setError(undefined)
    })
    try {
      await fetchAllPages(async (page) => {
        const reply = await workspaceClient.listArchivedWorkspaces({ page })
        if (!current())
          throw new Error('The account changed.')
        // Each page shows at once.
        receive(reply.workspaces)
        return { items: reply.workspaces, page: reply.page }
      }, { keyOf: row => row.id })
      if (current())
        setLoaded(true)
    }
    catch (err) {
      if (current())
        setError(formatErrorMessage(err, 'Failed to load the archived workspaces'))
    }
    finally {
      if (current())
        setLoading(false)
    }
  }

  /**
   * Load the row for the current archive lifetime. Ignore responses from earlier lifetimes.
   */
  function loadRow(workspaceId: string): Promise<void> {
    const token = lifetime(workspaceId)
    if (!token || untrack(state).rows.has(workspaceId))
      return Promise.resolve()
    const running = rowReads.get(workspaceId)
    if (running?.lifetime === token)
      return running.pending
    const accountIsCurrent = captureAccount()
    const current = () => accountIsCurrent() && lifetime(workspaceId) === token
    const reads = rowReads
    const pending = workspaceClient.getWorkspace({ workspaceId }).then((reply) => {
      if (current() && reply.workspace)
        receive([reply.workspace])
    }).catch((err: unknown) => {
      if (current())
        throw err
    }).finally(() => {
      if (reads.get(workspaceId)?.pending === pending)
        reads.delete(workspaceId)
    })
    reads.set(workspaceId, { lifetime: token, pending })
    return pending
  }

  // A workspace that another device archived while this browser never held it.
  createEffect(() => {
    for (const id of state().missing) {
      const token = lifetime(id)
      if (!token || rowReads.get(id)?.lifetime === token)
        continue
      loadRow(id).catch((err: unknown) => {
        // Somebody deleted it. After any other failure, the next change asks again.
        if (lifetime(id) === token && !isNotFound(err))
          log.warn('Failed to read an archived workspace', { workspaceId: id, err })
      })
    }
  })

  /**
   * Load the layout of an archived workspace. It resolves when the layout is there, and it
   * rejects when the Hub does not send it.
   */
  function loadLayout(workspaceId: string): Promise<void> {
    const token = lifetime(workspaceId)
    if (!token)
      return Promise.resolve()
    const cached = untrack(state).layouts.get(workspaceId)
    const read = layoutReads.get(workspaceId)
    const requiredRevision = read?.lifetime === token ? read.requiredRevision : 0n
    if (cached && cached.rev >= marker(workspaceId) && cached.rev >= requiredRevision)
      return Promise.resolve()
    return refreshLayout(workspaceId)
  }

  function acceptOrderResult(workspaceId: string, token: symbol, layout: LayoutState): boolean {
    if (lifetime(workspaceId) !== token || layout.userId !== deps.userId() || !layout.workspaces[workspaceId]
      || layout.rev < marker(workspaceId) || (state().layouts.get(workspaceId)?.rev ?? 0n) > layout.rev) {
      return false
    }
    receive([], sliceLayoutState(layout, workspaceId))
    return true
  }

  /** Refresh only this workspace and require coverage of any committed receipt. */
  function refreshLayout(workspaceId: string, minimumRevision = 0n): Promise<void> {
    const token = lifetime(workspaceId)
    if (!token)
      return Promise.resolve()
    const reads = layoutReads
    const existing = reads.get(workspaceId)
    const read: ArchiveLayoutRead = existing?.lifetime === token ? existing : { lifetime: token, requiredRevision: 0n }
    const requiredRevision = () => {
      const latestMarker = marker(workspaceId)
      if (latestMarker > read.requiredRevision)
        read.requiredRevision = latestMarker
      return read.requiredRevision
    }
    if (minimumRevision > read.requiredRevision)
      read.requiredRevision = minimumRevision
    requiredRevision()
    if (read.pending)
      return read.pending
    const accountIsCurrent = captureAccount()
    const current = () => accountIsCurrent() && lifetime(workspaceId) === token
    read.pending = Promise.resolve().then(async () => {
      try {
        while (current()) {
          const requested = requiredRevision()
          const { snapshot } = await layoutClient.getLayoutSnapshot({ workspaceIds: [workspaceId] })
          if (!current())
            return
          if (!snapshot || snapshot.userId !== deps.userId() || !snapshot.workspaces.some(ws => ws.workspaceId === workspaceId))
            throw new Error('The archived workspace is unavailable.')
          if (snapshot.rev < requested)
            throw new Error('The archived workspace changed. Open it again.')
          if (snapshot.rev < requiredRevision())
            continue
          acceptOrderResult(workspaceId, token, layoutStateFromSnapshot(snapshot))
          if (snapshot.rev >= requiredRevision())
            return
        }
      }
      catch (err) {
        if (current())
          throw err
      }
      finally {
        read.pending = undefined
        // Keep an unmet revision for the next explicit open after a failed read.
        if (reads.get(workspaceId) === read && (!current() || (untrack(state).layouts.get(workspaceId)?.rev ?? 0n) >= read.requiredRevision))
          reads.delete(workspaceId)
      }
    })
    reads.set(workspaceId, read)
    return read.pending
  }

  createEffect(() => {
    const { layouts, lifetimes } = state()
    for (const [id, read] of layoutReads) {
      if (lifetimes.get(id) !== read.lifetime)
        layoutReads.delete(id)
    }
    for (const [workspaceId, cached] of layouts) {
      const token = lifetimes.get(workspaceId)
      if (!token || cached.rev >= marker(workspaceId) || deps.orderPending?.(workspaceId))
        continue
      void refreshLayout(workspaceId).catch((err: unknown) => {
        if (lifetime(workspaceId) === token)
          setError(formatErrorMessage(err, 'Failed to refresh the archived workspace'))
      })
    }
  })

  /**
   * Load one workspace of the archive, before a link or a command opens it. The other archived
   * workspaces stay on the Hub. It does nothing for a workspace that is not in the archive, and
   * it rejects when the Hub does not send the row or the layout.
   */
  async function loadWorkspace(workspaceId: string): Promise<void> {
    const current = captureAccount()
    const token = lifetime(workspaceId)
    if (!token)
      return
    // The row comes first. With the layout alone, the tabs are there, but the app leaves a
    // workspace that has no row.
    await loadRow(workspaceId)
    if (current() && lifetime(workspaceId) === token)
      await loadLayout(workspaceId)
  }

  /**
   * Load the workspace of the archive that holds a tab. Before the layout is there, only the
   * Hub knows which workspace that is. It does nothing for a tab that is not in the archive,
   * and it rejects when the Hub does not answer.
   */
  async function loadWorkspaceOfTab(tabId: string): Promise<string | undefined> {
    const { archivedIds, layouts } = untrack(state)
    if (![...archivedIds ?? []].some(id => !layouts.has(id)))
      return undefined
    const current = captureAccount()
    try {
      const { tab } = await workspaceClient.locateTab({ tabId })
      if (tab && current()) {
        await loadWorkspace(tab.workspaceId)
        return tab.tab?.tabId || undefined
      }
      return undefined
    }
    catch (err) {
      if (!isNotFound(err))
        throw err
      return undefined
    }
  }

  // The user opened an archived workspace. A failed read runs again at the next change of the
  // live layout, which includes a new connection.
  createEffect(() => {
    const id = deps.activeWorkspaceId()
    if (!id || !deps.liveLayout() || !state().archivedIds?.has(id) || state().layouts.has(id))
      return
    const token = lifetime(id)
    loadLayout(id).catch((err: unknown) => {
      if (lifetime(id) === token)
        log.warn('Failed to read the layout of an archived workspace', { workspaceId: id, err })
    })
  })

  return {
    /** The archived workspaces that this browser holds. The live state lacks each of them. */
    rows,
    /** One layout for each archived workspace that the user opened. */
    layouts,
    archivedIds: () => state().archivedIds,
    layout: (id: string) => state().layouts.get(id),
    lifetime,
    marker,
    acceptOrderResult,
    refreshLayout,
    load,
    loadLayout,
    loadWorkspace,
    loadWorkspaceOfTab,
    loading,
    loaded,
    error,
  }
}

export type ArchivedWorkspacesStore = ReturnType<typeof createArchivedWorkspacesStore>
