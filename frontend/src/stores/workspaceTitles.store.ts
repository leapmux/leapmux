/**
 * The titles of the workspaces, and which of them belong to an Automation.
 *
 * Every Worker of the user keeps them in its account store, and the Hub never sees one. This
 * store reads them from the source of `accountStore.store.ts`, and it keeps the last known ones
 * in the browser. So the sidebar has its titles before anybody answers, and it knows the row of
 * an Automation also while its machine is offline.
 *
 * - **The position decides.** A map of titles belongs to a position of the account store, and so
 *   does each answer to a change. An older one only adds the titles that nobody here knows. The
 *   order of the messages says nothing: the level of a Worker arrives before its answer.
 * - **A title leaves only with its workspace.** A missing title in an answer can mean that the
 *   Worker is behind, so it deletes nothing. See `sweep`.
 * - **The first title of a workspace waits here** until a Worker says that the account has it.
 *   Until then, each new level of a Worker sends it again.
 */

import type { ListWorkspaceInfoResponse, SetWorkspaceTitleResponse, WorkspaceInfoView } from '~/generated/proto/leapmux/v1/account_store_pb'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import type { AccountStoreSource, AccountStoreStore } from '~/stores/accountStore.store'
import type { NoAnswer } from '~/stores/accountStoreWait'
import { Code } from '@connectrpc/connect'
import { batch, createComputed, createEffect, createSignal, onCleanup, untrack } from 'solid-js'
import { workerPrivate } from '~/api/workerRpc'
import { AccountStoreStatus } from '~/generated/proto/leapmux/v1/account_store_pb'
import {
  hasStorageAccount,
  KEY_WORKSPACE_TITLES,
  localStorageGet,
  localStorageSetIfChanged,
  onStorageAccountChange,
  onStorageChanged,
  STORAGE_DEDUP_REFRESH_INTERVAL_MS,
  storedKeyFor,
} from '~/lib/browserStorage'
import { refusalCode } from '~/lib/channelError'
import { createLogger } from '~/lib/logger'
import { createExponentialBackoff } from '~/lib/retry'
import { generateId } from '~/lib/sync/id'
import { accountStore } from '~/stores/accountStore.store'
import { ACCOUNT_STORE_WAIT_MS, createAccountStoreWait } from '~/stores/accountStoreWait'

const log = createLogger('workspaceTitles')

const RENAME_BLOCKED: Record<NoAnswer | 'loading', string> = {
  offline: 'No machine is online.',
  silent: 'None of your online machines answers.',
  loading: 'The present title did not arrive yet.',
}

/** The position of a browser that never read the titles. */
const NEVER_READ = -1

const LOADING: WorkspaceTitle = { kind: 'loading' }
const UNAVAILABLE: WorkspaceTitle = { kind: 'unavailable' }
const UNTITLED: WorkspaceTitle = { kind: 'known', title: '', changeId: '' }

/** The Automation of a workspace, and the machine that has it. */
export interface WorkspaceAutomation {
  readonly automationId: string
  readonly workerId: string
}

/** What this browser knows about a workspace (`WorkspaceInfo`), and the change that made it. */
interface StoredInfo {
  title: string
  changeId: string
  /** Absent for a workspace of the user. */
  automation?: WorkspaceAutomation
}

type KnownInfo = Readonly<StoredInfo> & { readonly kind: 'known' }
type Titles = ReadonlyMap<string, KnownInfo>

interface TitleState {
  /** The position of the account store that `titles` belongs to. */
  readonly position: number
  readonly titles: Titles
  /** The first titles that no Worker confirmed yet. A workspace never stands in both maps. */
  readonly pending: Titles
}

const EMPTY: TitleState = { position: NEVER_READ, titles: new Map(), pending: new Map() }

// ---- The copy in the browser ----

interface StoredTitles {
  position: number
  titles: Record<string, StoredInfo>
  pending: Record<string, StoredInfo>
}

function knownInfo({ title, changeId, automation }: StoredInfo): KnownInfo {
  return { kind: 'known', title, changeId, ...(automation && { automation: { automationId: automation.automationId, workerId: automation.workerId } }) }
}

function infoOf({ info, changeId }: WorkspaceInfoView): StoredInfo {
  return {
    title: info?.title ?? '',
    changeId,
    ...(info?.automationId && { automation: { automationId: info.automationId, workerId: info.automationWorkerId } }),
  }
}

function isAutomation(stored: unknown): stored is WorkspaceAutomation {
  const { automationId, workerId } = (stored ?? {}) as Partial<WorkspaceAutomation>
  return typeof automationId === 'string' && typeof workerId === 'string'
}

function readTitles(stored: unknown): Titles {
  const out = new Map<string, KnownInfo>()
  if (typeof stored !== 'object' || stored === null)
    return out
  for (const [id, value] of Object.entries(stored)) {
    const { title, changeId, automation } = (value ?? {}) as Partial<StoredInfo>
    if (typeof title === 'string' && typeof changeId === 'string')
      out.set(id, knownInfo({ title, changeId, ...(isAutomation(automation) && { automation }) }))
  }
  return out
}

/** The stored titles, or undefined when this browser has none. */
function load(): TitleState | undefined {
  if (!hasStorageAccount())
    return undefined
  const stored = localStorageGet<Partial<StoredTitles>>(KEY_WORKSPACE_TITLES)
  if (typeof stored !== 'object' || stored === null || typeof stored.position !== 'number')
    return undefined
  return { position: stored.position, titles: readTitles(stored.titles), pending: readTitles(stored.pending) }
}

function toStored({ position, titles, pending }: TitleState): StoredTitles {
  const record = (map: Titles) => Object.fromEntries([...map].map(([id, { kind: _, ...info }]) => [id, info]))
  return { position, titles: record(titles), pending: record(pending) }
}

/** One change writes the title and the Automation together, so another Automation always has another change. */
function sameTitle(a: StoredInfo | undefined, b: StoredInfo | undefined): boolean {
  return a?.title === b?.title && a?.changeId === b?.changeId
}

function sameTitles(a: Record<string, StoredInfo>, b: Record<string, StoredInfo>): boolean {
  const ids = Object.keys(a)
  return ids.length === Object.keys(b).length && ids.every(id => Object.hasOwn(b, id) && sameTitle(a[id], b[id]))
}

function sameStored(existing: unknown, incoming: unknown): boolean {
  const [a, b] = [existing, incoming] as [StoredTitles, StoredTitles]
  return a.position === b.position && sameTitles(a.titles, b.titles) && sameTitles(a.pending ?? {}, b.pending)
}

export interface WorkspaceTitlesDeps {
  /** Every workspace that this browser holds, active or archived. */
  workspaces: () => readonly Workspace[]
  /** Whether the first list of the workspaces is here. */
  workspacesLoaded: () => boolean
  workers: () => readonly Worker[]
  workersLoaded: () => boolean
  /** Which Worker to ask (defaults to the shared `accountStore`). */
  accounts?: Pick<AccountStoreStore, 'call' | 'levels' | 'source'>
}

/** How a rename ended. `conflict` has the title that another device chose. */
export type RenameResult = { kind: 'renamed' } | { kind: 'conflict', title: WorkspaceTitle }

export function createWorkspaceTitlesStore(deps: WorkspaceTitlesDeps) {
  const accounts = deps.accounts ?? accountStore
  const [state, setState] = createSignal<TitleState>(load() ?? EMPTY)
  /** Whether a ready Worker gave its titles, so a missing one means that the workspace has none. */
  const [answered, setAnswered] = createSignal(false)

  /** Counts up with each account, so a late answer never reaches the next one. */
  const [session, setSession] = createSignal(0)
  const sameSession = () => {
    const started = untrack(session)
    return () => untrack(session) === started
  }
  /** The position of a title that came with the answer to a change. A list below it has an older one. */
  const confirmedAt = new Map<string, number>()
  /** The workspaces whose title came since the page opened, and that no section item placed yet. */
  const arrived = new Set<string>()
  /** The deleted workspaces. A Worker can still list their titles for a moment. */
  const gone = new Set<string>()
  /** The changes that a Worker refused for good. Another tab of this browser can still offer them. */
  const refused = new Set<string>()

  function commit(next: { position: number, titles: Map<string, KnownInfo>, pending: Map<string, KnownInfo> }, store = true): void {
    const prev = untrack(state)
    for (const map of [next.titles, next.pending]) {
      for (const id of map.keys()) {
        if (gone.has(id))
          map.delete(id)
        else if (!prev.titles.has(id) && !prev.pending.has(id))
          arrived.add(id)
      }
    }
    for (const [id, { changeId }] of next.pending) {
      if (next.titles.has(id) || refused.has(changeId))
        next.pending.delete(id)
    }
    setState(next)
    if (store && hasStorageAccount())
      localStorageSetIfChanged(KEY_WORKSPACE_TITLES, toStored(next), STORAGE_DEDUP_REFRESH_INTERVAL_MS, sameStored)
  }

  /** Keep the object of a title that did not change, so its row does not render again. */
  function put(map: Map<string, KnownInfo>, id: string, next: StoredInfo): void {
    if (!sameTitle(map.get(id), next))
      map.set(id, knownInfo(next))
  }

  // ---- What the Workers say ----

  function adopt(answer: ListWorkspaceInfoResponse): void {
    const level = answer.level
    if (!level)
      return
    const prev = untrack(state)
    const position = Number(level.workspacePosition)
    const newer = level.status !== AccountStoreStatus.WAITS_FOR_FIRST_COPY && position >= prev.position
    const titles = new Map(prev.titles)
    const pending = new Map(prev.pending)
    for (const view of answer.workspaces) {
      const { workspaceId: id, waiting } = view
      const next = infoOf(view)
      if (waiting) {
        // This browser sends it also, because that Worker can stop for good before the Hub has it.
        if (!titles.has(id) && !pending.has(id))
          put(pending, id, next)
      }
      else if (!titles.has(id) || (newer && (confirmedAt.get(id) ?? NEVER_READ) <= position)) {
        put(titles, id, next)
      }
    }
    commit({
      position: newer
        ? position
        : prev.position,
      titles,
      pending,
    })
    if (level.status === AccountStoreStatus.READY)
      setAnswered(true)
  }

  /** Take the answer to a change of one title: the title that the workspace has at the position of the answer. */
  function confirm({ workspace, level }: SetWorkspaceTitleResponse): void {
    if (!workspace || !level)
      return
    const { position, titles, pending } = untrack(state)
    const id = workspace.workspaceId
    const at = Number(level.workspacePosition)
    const next = new Map(titles)
    if (!next.has(id) || at >= Math.max(position, confirmedAt.get(id) ?? NEVER_READ)) {
      put(next, id, infoOf(workspace))
      confirmedAt.set(id, at)
    }
    commit({ position, titles: next, pending: new Map(pending) })
  }

  async function ask(workerId: string, refresh: boolean): Promise<void> {
    const current = sameSession()
    const answer = await workerPrivate.listWorkspaceInfo(workerId, { refresh })
    if (current())
      adopt(answer)
  }

  const retry = createExponentialBackoff<'read'>({ initialMs: 1000, maxMs: 30_000 })
  const [attempt, setAttempt] = createSignal(0)
  /** The Worker and its level that the last read asked for. */
  let asked: string | undefined
  /** This browser dropped a title that it needs again, so the same position is no reason to read nothing. */
  let incomplete = false

  function read({ workerId, level }: AccountStoreSource): void {
    const position = Number(level.workspacePosition)
    if (level.status === AccountStoreStatus.READY && level.waitingChanges === 0 && position === state().position && !incomplete) {
      if (hasStorageAccount())
        localStorageSetIfChanged(KEY_WORKSPACE_TITLES, toStored(untrack(state)), STORAGE_DEDUP_REFRESH_INTERVAL_MS, sameStored)
      setAnswered(true)
      return
    }
    const key = [workerId, level.status, position, level.waitingChanges].join(' ')
    if (key === asked)
      return
    asked = key
    retry.cancelTimer('read')
    const current = sameSession()
    ask(workerId, false).then(
      () => {
        if (!current())
          return
        incomplete = false
        retry.reset('read')
      },
      (err: unknown) => {
        if (!current() || key !== asked)
          return
        log.warn('Failed to read the workspace titles', { workerId, err })
        retry.schedule('read', () => {
          asked = undefined
          setAttempt(n => n + 1)
        })
      },
    )
  }
  createEffect(() => {
    attempt()
    const at = accounts.source()
    if (at)
      untrack(() => read(at))
    else
      asked = undefined
  })

  // ---- Which state a title without a text has ----

  const { connecting, missing } = createAccountStoreWait({
    accounts,
    workers: deps.workers,
    workersLoaded: deps.workersLoaded,
    contentAwaited: () => accounts.source()?.level.status === AccountStoreStatus.READY && !answered(),
    session,
  })

  // The Hub announces a new workspace before its title arrives through the Workers.
  const [expected, setExpected] = createSignal<ReadonlySet<string>>(new Set())
  const expectTimers = new Set<ReturnType<typeof setTimeout>>()
  let listed: ReadonlySet<string> | undefined
  createComputed(() => {
    if (!deps.workspacesLoaded()) {
      listed = undefined
      return
    }
    const ids = new Set(deps.workspaces().map(({ id }) => id))
    const added = listed === undefined
      ? []
      : [...ids].filter(id => !listed!.has(id))
    listed = ids
    if (added.length === 0)
      return
    setExpected(prev => new Set([...prev, ...added]))
    const timer = setTimeout(() => {
      expectTimers.delete(timer)
      setExpected(prev => new Set([...prev].filter(id => !added.includes(id))))
    }, ACCOUNT_STORE_WAIT_MS)
    expectTimers.add(timer)
  })

  function knownOf(id: string): KnownInfo | undefined {
    const { titles, pending } = state()
    return titles.get(id) ?? pending.get(id)
  }

  function titleOf({ id }: Pick<Workspace, 'id'>): WorkspaceTitle {
    const known = knownOf(id)
    if (known)
      return known
    if (accounts.source()?.level.status === AccountStoreStatus.READY && answered()) {
      return expected().has(id)
        ? LOADING
        : UNTITLED
    }
    return connecting()
      ? LOADING
      : UNAVAILABLE
  }

  // ---- The changes of the user ----

  const deliveries = new Map<string, Promise<void>>()

  /**
   * Bring a first title to the account store. Without `workerId`, the source gets it. It ends
   * when the title is there, or when nothing changed that makes another call useful. The next
   * level of a Worker then starts it again.
   */
  function deliver(workspaceId: string, workerId?: string): Promise<void> {
    const running = deliveries.get(workspaceId)
    if (running)
      return running
    deliveries.set(workspaceId, Promise.resolve())
    const delivery = send(workspaceId, workerId)
    // It can end before its first await.
    if (deliveries.has(workspaceId))
      deliveries.set(workspaceId, delivery)
    return delivery
  }

  async function send(workspaceId: string, first: string | undefined): Promise<void> {
    const current = sameSession()
    try {
      for (let requested = first; ; requested = undefined) {
        const title = untrack(state).pending.get(workspaceId)
        const levels = untrack(accounts.levels)
        const target = requested || untrack(accounts.source)?.workerId
        if (!title || !target)
          return
        const ended = await sendOnce(workspaceId, title, target, current)
        if (ended || !current() || untrack(accounts.levels) === levels)
          return
      }
    }
    finally {
      // In the step that ends the loop, so that a level in the next one starts a new delivery.
      if (current())
        deliveries.delete(workspaceId)
    }
  }

  /** Send a first title to one Worker. It resolves true when no other call is useful. */
  async function sendOnce(workspaceId: string, { title, changeId }: StoredInfo, workerId: string, current: () => boolean): Promise<boolean> {
    try {
      // Each call has the same ID, so a title that arrived already does not arrive twice.
      const answer = await workerPrivate.setWorkspaceTitle(workerId, { workspaceId, title, changeId, newWorkspace: true })
      if (!current() || !answer.workspace || answer.workspace.waiting)
        return false
      confirm(answer)
      return true
    }
    catch (err) {
      const code = refusalCode(err)
      const forGood = code === Code.NotFound || code === Code.InvalidArgument
      if (forGood && current()) {
        log.warn('A Worker refused the title of a new workspace', { workspaceId, err })
        refused.add(changeId)
        drop([workspaceId])
      }
      else {
        log.debug('The title of a new workspace waits', { workspaceId, err })
      }
      return forGood
    }
  }

  createEffect(() => {
    accounts.levels()
    untrack(() => {
      for (const id of state().pending.keys())
        void deliver(id)
    })
  })

  function drop(ids: readonly string[]): void {
    const { position, titles, pending } = untrack(state)
    const next = { position, titles: new Map(titles), pending: new Map(pending) }
    for (const id of ids) {
      next.titles.delete(id)
      next.pending.delete(id)
      arrived.delete(id)
      confirmedAt.delete(id)
    }
    commit(next)
  }

  // ---- The account, and the other tabs of this browser ----

  onCleanup(onStorageAccountChange(() => {
    asked = undefined
    incomplete = false
    retry.cancelAll()
    deliveries.clear()
    confirmedAt.clear()
    arrived.clear()
    gone.clear()
    refused.clear()
    batch(() => {
      setSession(n => n + 1)
      setAnswered(false)
      setExpected(new Set<string>())
      setState(load() ?? EMPTY)
    })
  }))
  onCleanup(onStorageChanged((keys) => {
    const key = hasStorageAccount()
      ? storedKeyFor(KEY_WORKSPACE_TITLES)
      : null
    if (key === null || (keys !== null && !keys.has(key)))
      return
    const peer = load()
    if (!peer)
      return
    const own = untrack(state)
    const [older, newer] = peer.position >= own.position
      ? [own, peer]
      : [peer, own]
    const titles = new Map(older.titles)
    for (const [id, title] of newer.titles)
      put(titles, id, title)
    // Stored again only when the other tab lacks something. Two tabs would otherwise answer each
    // other without an end, for example while only one of them knows that a workspace is deleted.
    const lacks = own.position > peer.position
      || [...own.pending.keys()].some(id => !peer.pending.has(id) && !peer.titles.has(id))
    commit({ position: newer.position, titles, pending: new Map([...peer.pending, ...own.pending]) }, lacks)
  }))
  onCleanup(() => {
    setSession(n => n + 1)
    retry.cancelAll()
    for (const timer of expectTimers)
      clearTimeout(timer)
  })

  return {
    /** What to show for a workspace. Reactive. */
    titleOf,
    /** The Automation that has this workspace. Undefined for a workspace of the user, and while nobody said it yet. Reactive. */
    automationOf: ({ id }: Pick<Workspace, 'id'>): WorkspaceAutomation | undefined => knownOf(id)?.automation,
    /**
     * Why a workspace cannot get another title now, or undefined. The user must see the present
     * title first, because the new one replaces it. Reactive.
     */
    renameBlockedReason: (workspace: Pick<Workspace, 'id'>): string | undefined => {
      if (!accounts.source())
        return RENAME_BLOCKED[missing() ?? 'loading']
      return titleOf(workspace).kind === 'known'
        ? undefined
        : RENAME_BLOCKED.loading
    },
    /** Why no workspace shows its title, or undefined when one does or when one can still arrive. Reactive. */
    noneAvailable: (): NoAnswer | undefined => {
      const all = deps.workspaces()
      return all.length > 0 && all.every(row => titleOf(row).kind === 'unavailable')
        ? missing()
        : undefined
    },
    /**
     * Give a new workspace its first title. The title shows at once, and `workerId` gets it.
     * Nobody waits for that Worker, because the title goes out again until the account has it.
     */
    setFirstTitle: (workspaceId: string, title: string, workerId: string): void => {
      const { position, titles, pending } = untrack(state)
      if (titles.has(workspaceId))
        return
      const next = new Map(pending)
      if (next.get(workspaceId)?.title !== title)
        put(next, workspaceId, { title, changeId: generateId() })
      commit({ position, titles: new Map(titles), pending: next })
      void deliver(workspaceId, workerId)
    },
    /** The title that the account has for a workspace, after `workerId` asked the Hub for changes. Empty without one. */
    readTitle: async (workspaceId: string, workerId: string): Promise<string> => {
      await ask(workerId, true)
      const { titles, pending } = untrack(state)
      return (titles.get(workspaceId) ?? pending.get(workspaceId))?.title ?? ''
    },
    /**
     * Give a workspace another title, unless somebody else changed the one that the user saw. An
     * empty `seenChangeId` means that the user saw no title.
     */
    rename: async (workspaceId: string, title: string, seenChangeId: string): Promise<RenameResult> => {
      const current = sameSession()
      if (untrack(state).pending.has(workspaceId)) {
        await deliver(workspaceId)
        if (untrack(state).pending.has(workspaceId))
          throw new Error('The first title of this workspace did not reach your machines yet. Try again in a moment.')
      }
      try {
        const answer = await accounts.call(workerId => workerPrivate.setWorkspaceTitle(workerId, {
          workspaceId,
          title,
          expectedChangeId: seenChangeId,
          expectedUntitled: seenChangeId === '',
          changeId: generateId(),
        }))
        if (current())
          confirm(answer)
        return { kind: 'renamed' }
      }
      catch (err) {
        if (refusalCode(err) !== Code.Aborted)
          throw err
        await accounts.call(workerId => ask(workerId, true))
        return { kind: 'conflict', title: untrack(() => titleOf({ id: workspaceId })) }
      }
    },
    /**
     * Forget the titles of the deleted workspaces. A title can arrive before the browser hears of
     * its new workspace, so one that no section item placed yet stays until the next page load.
     */
    sweep: (exists: (workspaceId: string) => boolean): void => {
      const { titles, pending } = state()
      // An old list of the sections can lack a workspace for a moment.
      const back = [...gone].filter(exists)
      if (back.length > 0) {
        for (const id of back)
          gone.delete(id)
        incomplete = true
        asked = undefined
        setAttempt(n => n + 1)
      }
      const deleted: string[] = []
      for (const id of new Set([...titles.keys(), ...pending.keys()])) {
        if (exists(id))
          arrived.delete(id)
        else if (!arrived.has(id))
          deleted.push(id)
      }
      if (deleted.length === 0)
        return
      for (const id of deleted)
        gone.add(id)
      untrack(() => drop(deleted))
    },
  }
}

export type WorkspaceTitlesStore = ReturnType<typeof createWorkspaceTitlesStore>
