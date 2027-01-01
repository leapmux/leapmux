import type { SideChatWorker } from './sideChatHost'
import type { SideChatSummary } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { DEFAULT_PAGE_LIMIT, MAX_PAGE_LIMIT } from '~/generated/contracts/pagination'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { mapWith, setWith, setWithout } from '~/lib/immutableCollections'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { shallowEqualArrays } from '~/lib/shallowEqual'

const log = createLogger('sideChatCatalog')

const changeListeners = new Set<(workerId: string, workspaceId: string | undefined) => void>()

/** Tells every open list that a side chat of a Worker changed. Without a workspace, any chat of the Worker can differ. */
export function reportSideChatsChanged(workerId: string, workspaceId?: string): void {
  for (const listener of changeListeners)
    listener(workerId, workspaceId)
}

export interface SideChatCatalogEntry {
  workerId: string
  summary: SideChatSummary
}

/** What one Worker answered for the present search. */
interface WorkerPage {
  chats: readonly SideChatSummary[]
  /** More chats wait behind the last one. */
  hasMore: boolean
  error: string | undefined
}

export interface SideChatCatalogOptions {
  workers: () => readonly SideChatWorker[]
  /** Empty lists the chats of every workspace. */
  workspaceId: () => string
  query: () => string
  /** Whether the user can see the list. A hidden one reads the changes when it shows again. */
  visible: () => boolean
}

/** The saved side chats of each online Worker, in one list with the newest question first. */
export function createSideChatCatalog(opts: SideChatCatalogOptions) {
  const [pages, setPages] = createSignal<ReadonlyMap<string, WorkerPage>>(new Map())
  const [pending, setPending] = createSignal<ReadonlySet<string>>(new Set())
  /** How many chats the list asks of each Worker. */
  const limits = new Map<string, number>()
  let filter = untrack(() => ({ workspaceId: opts.workspaceId(), query: opts.query().trim() }))

  const onlineIds = createMemo(() => opts.workers().filter(worker => worker.online).map(worker => worker.workerId), [], { equals: shallowEqualArrays })

  const reload = createKeyedReload<string>(async (workerId, current) => {
    const asked = filter
    const limit = limits.get(workerId) ?? DEFAULT_PAGE_LIMIT
    let page: WorkerPage
    try {
      const chats: SideChatSummary[] = []
      let cursor = ''
      do {
        const reply = await workerAgent.listSideChats(workerId, { ...asked, limit: Math.min(limit - chats.length, MAX_PAGE_LIMIT), cursor })
        chats.push(...reply.chats)
        cursor = reply.nextCursor
      } while (cursor !== '' && chats.length < limit && current())
      page = { chats, hasMore: cursor !== '', error: undefined }
    }
    catch (error) {
      log.debug('cannot list the side chats', { workerId, error })
      page = { chats: [], hasMore: false, error: error instanceof Error ? error.message : 'The Worker did not answer.' }
    }
    // Another search started meanwhile, and its own load follows this one.
    if (!current() || asked !== filter)
      return
    setPages(previous => mapWith(previous, workerId, page))
    setPending(previous => setWithout(previous, workerId))
  }, 4)

  const request = (workerId: string) => void reload.request(workerId)
  const requestAll = () => {
    setPending(new Set(untrack(onlineIds)))
    for (const workerId of untrack(onlineIds))
      request(workerId)
  }

  /** Starts a new search. The rows of the last one go away, because they answer another question. */
  const restart = () => {
    filter = untrack(() => ({ workspaceId: opts.workspaceId(), query: opts.query().trim() }))
    limits.clear()
    setPages(new Map())
    requestAll()
  }
  createEffect(on(opts.workspaceId, restart))
  createEffect(on(() => opts.query().trim(), () => {
    const timer = setTimeout(() => {
      // The user can type a text and remove it again, and a change of the scope searches for the new text at once.
      if (opts.query().trim() !== filter.query)
        restart()
    }, SEARCH_DEBOUNCE_MS)
    onCleanup(() => clearTimeout(timer))
  }, { defer: true }))

  /** The Workers with a change that nobody saw, because the list was hidden. */
  const unread = new Set<string>()
  const onChange = (workerId: string, workspaceId: string | undefined) => {
    // No chat moves to another workspace, so such a change cannot concern a row.
    if (workspaceId && filter.workspaceId && workspaceId !== filter.workspaceId)
      return
    if (!untrack(onlineIds).includes(workerId))
      return
    if (untrack(opts.visible))
      request(workerId)
    else
      unread.add(workerId)
  }
  changeListeners.add(onChange)
  onCleanup(() => changeListeners.delete(onChange))
  createEffect(on(opts.visible, (visible) => {
    if (!visible)
      return
    for (const workerId of unread)
      request(workerId)
    unread.clear()
  }, { defer: true }))

  // A Worker that comes back has other chats. One that leaves keeps none in the list, and a load that still runs for it
  // must not bring them back.
  createEffect<readonly string[]>((previous) => {
    const ids = onlineIds()
    if (ids === previous)
      return ids
    untrack(() => {
      setPages(current => new Map([...current].filter(([workerId]) => ids.includes(workerId))))
      setPending(current => new Set([...current].filter(workerId => ids.includes(workerId))))
      for (const workerId of previous) {
        if (!ids.includes(workerId)) {
          reload.drop(workerId)
          unread.delete(workerId)
        }
      }
      for (const workerId of ids) {
        if (!previous.includes(workerId)) {
          setPending(current => setWith(current, workerId))
          request(workerId)
        }
      }
    })
    return ids
  }, untrack(onlineIds))

  const merged = createMemo<SideChatCatalogEntry[]>(() => {
    const all = [...pages()].flatMap(([workerId, { chats }]) => chats.map(summary => ({ workerId, summary })))
    // A Worker with more chats can have one that belongs between the older rows of another Worker. Those rows
    // wait for the next page, so that a loaded row never appears above one that the user already passed.
    const floor = [...pages().values()].reduce((time, { chats, hasMore }) => {
      const last = hasMore ? chats.at(-1)?.lastAskedAtMs : undefined
      return last !== undefined && last > time ? last : time
    }, 0n)
    return all
      .filter(({ summary }) => summary.lastAskedAtMs >= floor)
      .sort((a, b) => a.summary.lastAskedAtMs === b.summary.lastAskedAtMs
        ? (a.summary.id < b.summary.id ? 1 : -1)
        : Number(b.summary.lastAskedAtMs - a.summary.lastAskedAtMs))
  })

  return {
    entries: merged,
    loading: () => pending().size > 0,
    hasMore: () => [...pages().values()].some(page => page.hasMore),
    loadMore: () => {
      for (const [workerId, page] of untrack(pages)) {
        if (!page.hasMore)
          continue
        limits.set(workerId, page.chats.length + DEFAULT_PAGE_LIMIT)
        request(workerId)
      }
    },
    failures: createMemo(() => opts.workers().flatMap((worker) => {
      const error = pages().get(worker.workerId)?.error
      return error === undefined ? [] : [{ ...worker, error }]
    })),
    offline: createMemo(() => opts.workers().filter(worker => !worker.online)),
    retry: (workerId: string) => {
      setPending(current => setWith(current, workerId))
      request(workerId)
    },
  }
}
