import type { SideChatWorker } from './sideChatHost'
import type { SideChatSummary } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { DEFAULT_PAGE_LIMIT, MAX_PAGE_LIMIT } from '~/generated/contracts/pagination'
import { SEARCH_DEBOUNCE_MS } from '~/generated/contracts/search'
import { createKeyedReload } from '~/lib/keyedReload'
import { createLogger } from '~/lib/logger'
import { shallowEqualArrays } from '~/lib/shallowEqual'

const log = createLogger('sideChatCatalog')

const changeListeners = new Set<(workerId: string) => void>()

/** Tells every open list that the side chats of a Worker changed. */
export function reportSideChatsChanged(workerId: string): void {
  for (const listener of changeListeners)
    listener(workerId)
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
    setPages(previous => new Map(previous).set(workerId, page))
    setPending((previous) => {
      const next = new Set(previous)
      next.delete(workerId)
      return next
    })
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
    const timer = setTimeout(restart, SEARCH_DEBOUNCE_MS)
    onCleanup(() => clearTimeout(timer))
  }, { defer: true }))
  // A Worker that comes back has other chats, and one that leaves keeps none in the list.
  createEffect(on(onlineIds, (ids, previous) => {
    setPages(current => new Map([...current].filter(([workerId]) => ids.includes(workerId))))
    setPending(current => new Set([...current].filter(workerId => ids.includes(workerId))))
    for (const workerId of ids) {
      if (!previous?.includes(workerId)) {
        setPending(current => new Set(current).add(workerId))
        request(workerId)
      }
    }
  }, { defer: true }))

  const onChange = (workerId: string) => {
    if (untrack(onlineIds).includes(workerId))
      request(workerId)
  }
  changeListeners.add(onChange)
  onCleanup(() => changeListeners.delete(onChange))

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
      setPending(current => new Set(current).add(workerId))
      request(workerId)
    },
  }
}
