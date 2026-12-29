import type { HubUserId } from '~/lib/browserStorage'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { batch, createComputed, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { MAX_CHECKOUT_ROOT_PATHS } from '~/generated/contracts/wire'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resolveSettingsTabFields } from '~/hooks/agentEvents'
import { storageAccountUserId } from '~/lib/browserStorage'
import { createExponentialBackoff } from '~/lib/retry'
import { sameKeys } from '~/lib/sameKeys'
import { updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { tabKey } from '~/stores/tab.helpers'
import { watchTabWrites } from '~/stores/tabMetadata.store'
import { readCheckoutRoots } from './fileTabCheckout'

/** No axis is in flight. Shared so the common case allocates nothing. */
const EMPTY_PENDING_AXES: ReadonlySet<string> = new Set()

function createKeySet() {
  const [keys, setKeys] = createSignal<ReadonlySet<string>>(new Set())
  return {
    has: (key: string): boolean => keys().has(key),
    add: (items: Iterable<string>): void => {
      setKeys((prev) => {
        let next: Set<string> | undefined
        for (const key of items) {
          if (prev.has(key))
            continue
          next ??= new Set(prev)
          next.add(key)
        }
        return next ?? prev
      })
    },
  }
}

/**
 * Lazy per-tab metadata hydrators for fields that Option 1b
 * (`WatchWorkerPrivateEvents`) intentionally omits from its bootstrap:
 *
 * 1. `FILE` / `BROWSER` checkout roots (`readCheckoutRoots`), coalesced per
 *    `(workerId, workingDir)` once the tab payload has hydrated `workingDir`.
 * 2. `AGENT` `optionGroups` (`ListAgents`), loaded lazily only when an agent
 *    composer is visible (`isAgentOnScreen`) and `optionGroups` has not yet
 *    been populated by `AgentOptionGroupsChanged` on `FULL` `WatchEvents`.
 *
 * Agent metadata, terminal metadata, and file/image/artifact/browser payloads
 * are bootstrapped and maintained by `WatchWorkerPrivateEvents` (`M1-24`), so
 * this hook issues zero background `ListAgents` / `ListTerminals` /
 * `GetTabPayload` loops.
 */
export interface UseTabHydratorsOpts {
  needsCatalog?: (agentId: string, workerId: string) => boolean
  activeTab?: () => Tab | null
  /**
   * The raw Hub user id the session authenticates as; undefined until it
   * resolves. NOT the composed storage account `metadata.state.userId` tracks,
   * which is why `isCurrent` narrows one to the other before comparing.
   */
  hubUserId: () => HubUserId | undefined
  view: TabView
  metadata: TabMetadataStore
  /**
   * Which workers the hub currently reports as online.
   * Restores exhausted retry budgets when a worker returns online.
   */
  onlineWorkerIds?: () => ReadonlySet<string>
  /**
   * Whether an agent tab is currently visible in a composer (`FULL`).
   * When provided, lazy `optionGroups` loading runs only for visible agents.
   */
  isAgentOnScreen?: (tab: AgentTab) => boolean
  /**
   * In-flight settings axes for an agent, so a lazy `ListAgents` reply cannot
   * overwrite an optimistic edit the user made while the reply was in flight.
   */
  settingsPendingAxes?: (agentId: string) => ReadonlySet<string>
}

export function useTabHydrators(opts: UseTabHydratorsOpts): void {
  createComputed(() => {
    const account = opts.hubUserId()
    const accountGeneration = opts.metadata.state.accountGeneration
    if (!account)
      return
    let alive = true
    onCleanup(() => {
      alive = false
    })
    untrack(() => createAccountTabHydrators(opts, () =>
      alive && opts.hubUserId() === account && opts.view.ownerUserId() === account
      && storageAccountUserId(opts.metadata.state.userId) === account
      && opts.metadata.state.accountGeneration === accountGeneration))
  })
}

function createAccountTabHydrators(opts: UseTabHydratorsOpts, isCurrent: () => boolean): void {
  type Tab = ReturnType<typeof opts.view.all>[number]
  const placedTabs = (): Tab[] => isCurrent()
    ? opts.view.all()
    : []
  const resolveTab = (tab: Tab): Tab | undefined => {
    if (!isCurrent())
      return undefined
    const current = opts.view.get(tabKey(tab))
    return current?.type === tab.type && current.workerId === tab.workerId
      ? current
      : undefined
  }

  const hydrationKey = (tab: Tab): string => JSON.stringify([tab.type, tab.workerId, tab.id])
  const isHydrated = (tabId: string): boolean => opts.metadata.get(tabId)?.hydrated === true
  const optionGroupsResolved = createKeySet()

  interface BatchResult {
    resolved: Set<string>
    verdicts: readonly { tabId: string, status: TabHydrationStatus }[]
  }
  interface BatchedSpec {
    predicate: (tab: Tab) => boolean
    fetchBatch: (workerId: string, tabs: Tab[]) => Promise<BatchResult>
  }

  function hydrateCatalogs(spec: BatchedSpec): void {
    const inflight = new Set<string>()
    const retry = createExponentialBackoff<string>({ initialMs: 500, maxMs: 10_000, maxAttempts: 8 })
    onCleanup(() => retry.cancelAll())

    const matches = createMemo<{ ids: Set<string>, candidates: Tab[] }>(() => {
      const candidates: Tab[] = []
      const ids = new Set<string>()
      for (const tab of placedTabs()) {
        if (!spec.predicate(tab))
          continue
        candidates.push(tab)
        ids.add(hydrationKey(tab))
      }
      return { ids, candidates }
    }, {
      ids: new Set(),
      candidates: [],
    }, {
      equals: (a, b) => sameKeys(a.ids, b.ids),
    })

    function pendingForWorker(workerId: string): Tab[] {
      const stillPending: Tab[] = []
      for (const tab of placedTabs()) {
        if (tab.workerId === workerId && spec.predicate(tab))
          stillPending.push(tab)
      }
      return stillPending
    }

    function scheduleBatchRetry(workerId: string): void {
      if (!isCurrent())
        return
      retry.schedule(workerId, () => {
        const stillPending = pendingForWorker(workerId)
        if (stillPending.length === 0) {
          retry.reset(workerId)
          return
        }
        void runForBatch(workerId, stillPending)
      })
    }

    async function runForBatch(workerId: string, tabs: Tab[]): Promise<void> {
      const fresh = tabs.filter(t => !inflight.has(hydrationKey(t)))
      if (fresh.length === 0)
        return
      for (const t of fresh)
        inflight.add(hydrationKey(t))
      let pending: Tab[]
      try {
        const result = await spec.fetchBatch(workerId, fresh)
        if (!isCurrent())
          return
        const verdict = new Map(result.verdicts.map(v => [v.tabId, v.status]))
        const retiredKeys: string[] = []
        for (const t of fresh) {
          if (resolveTab(t) && (result.resolved.has(t.id) || verdict.get(t.id) === TabHydrationStatus.ABSENT))
            retiredKeys.push(hydrationKey(t))
        }
        if (retiredKeys.length > 0)
          optionGroupsResolved.add(retiredKeys)
        pending = fresh.filter(t =>
          !result.resolved.has(t.id) && verdict.get(t.id) !== TabHydrationStatus.ABSENT)
      }
      catch {
        scheduleBatchRetry(workerId)
        return
      }
      finally {
        for (const t of fresh)
          inflight.delete(hydrationKey(t))
      }

      if (pending.length === 0) {
        retry.reset(workerId)
        return
      }
      scheduleBatchRetry(workerId)
    }

    const lastGroupIds = new Map<string, Set<string>>()

    createEffect(() => {
      const { candidates } = matches()
      const byWorker = new Map<string, Tab[]>()
      for (const tab of candidates) {
        const wid = tab.workerId
        if (!wid)
          continue
        let group = byWorker.get(wid)
        if (!group) {
          group = []
          byWorker.set(wid, group)
        }
        group.push(tab)
      }
      for (const [wid, group] of byWorker) {
        const ids = new Set(group.map(t => t.id))
        if (!sameKeys(lastGroupIds.get(wid) ?? new Set<string>(), ids))
          retry.reset(wid)
        lastGroupIds.set(wid, ids)
        void runForBatch(wid, group)
      }
      for (const wid of [
        ...lastGroupIds.keys(),
      ]) {
        if (!byWorker.has(wid))
          lastGroupIds.delete(wid)
      }
    })

    if (opts.onlineWorkerIds) {
      let wasOnline: ReadonlySet<string> = new Set()
      createEffect(() => {
        const online = opts.onlineWorkerIds!()
        const cameOnline = [...online].filter(id => !wasOnline.has(id))
        wasOnline = online
        if (cameOnline.length === 0)
          return
        untrack(() => {
          const { candidates } = matches()
          for (const wid of cameOnline) {
            const group = candidates.filter(t => t.workerId === wid)
            if (group.length === 0)
              continue
            retry.reset(wid)
            void runForBatch(wid, group)
          }
        })
      })
    }
  }

  // Rebuild recipients from current placement. New tabs in the same
  // directory can join an outstanding read without a second request.
  const controller = new AbortController()
  const { signal } = controller
  const retry = createExponentialBackoff<string>({ initialMs: 500, maxMs: 10_000, maxAttempts: 8 })
  const busy = new Set<string>()
  const blocked = new Map<string, { worker: string, dir: string }>()
  const retryKey = (worker: string, dir: string) => `${worker}\0${dir}`
  onCleanup(() => {
    controller.abort()
    retry.cancelAll()
  })

  const directories = createMemo(() => {
    const workers = new Map<string, Map<string, Tab[]>>()
    for (const tab of placedTabs()) {
      const { workerId, workingDir } = tab
      if (!workerId || !workingDir || (tab.type !== TabType.FILE && tab.type !== TabType.BROWSER)
        || !isHydrated(tab.id) || opts.metadata.get(tab.id)?.checkoutRoot !== undefined) {
        continue
      }
      let dirs = workers.get(workerId)
      if (!dirs) {
        dirs = new Map()
        workers.set(workerId, dirs)
      }
      const group = dirs.get(workingDir)
      if (group)
        group.push(tab)
      else
        dirs.set(workingDir, [tab])
    }
    return workers
  })

  async function hydrateCheckouts(worker: string) {
    if (busy.has(worker) || !isCurrent())
      return
    busy.add(worker)
    try {
      while (isCurrent()) {
        const dirs = directories().get(worker)
        if (!dirs)
          return
        const active = opts.activeTab?.()
        const paths = new Set<string>()
        if (active?.workerId === worker && active.workingDir && dirs.has(active.workingDir)
          && !blocked.has(retryKey(worker, active.workingDir))) {
          paths.add(active.workingDir)
        }
        for (const dir of dirs.keys()) {
          if (!blocked.has(retryKey(worker, dir)))
            paths.add(dir)
          if (paths.size === MAX_CHECKOUT_ROOT_PATHS)
            break
        }
        if (!paths.size)
          return
        const result = await readCheckoutRoots(worker, paths, signal)
        if (!isCurrent() || signal.aborted)
          return
        const current = directories().get(worker)
        const writes: { id: string, checkoutRoot: string }[] = []
        for (const dir of paths) {
          const key = retryKey(worker, dir)
          const tabs = current?.get(dir)
          const checkoutRoot = result.get(dir)
          if (!tabs || checkoutRoot !== undefined) {
            retry.reset(key)
            if (tabs && checkoutRoot !== undefined) {
              for (const tab of tabs)
                writes.push({ id: tab.id, checkoutRoot })
            }
            continue
          }
          blocked.set(key, { worker, dir })
          retry.schedule(key, () => {
            blocked.delete(key)
            void hydrateCheckouts(worker)
          })
        }
        batch(() => {
          for (const { id, checkoutRoot } of writes)
            opts.metadata.patch(id, { checkoutRoot })
        })
      }
    }
    catch (error) {
      if (!signal.aborted)
        throw error
    }
    finally {
      busy.delete(worker)
    }
  }

  let wasOnline: ReadonlySet<string> = new Set()
  createEffect(() => {
    const online = opts.onlineWorkerIds?.() ?? new Set<string>()
    const workers = directories()
    for (const [key, { worker, dir }] of blocked) {
      if (!workers.get(worker)?.has(dir) || (online.has(worker) && !wasOnline.has(worker))) {
        retry.reset(key)
        blocked.delete(key)
      }
    }
    wasOnline = online
    untrack(() => {
      for (const worker of workers.keys())
        void hydrateCheckouts(worker)
    })
  })

  // Lazy option_groups loader for visible agent composers that have not yet
  // received optionGroups via FULL WatchEvents OptionGroupsChanged.
  hydrateCatalogs({
    predicate: tab => tab.type === TabType.AGENT
      && Boolean(tab.workerId)
      && opts.metadata.get(tab.id)?.optionGroups === undefined
      && !optionGroupsResolved.has(hydrationKey(tab))
      && (opts.needsCatalog?.(tab.id, tab.workerId!) ?? true)
      && (opts.isAgentOnScreen
        ? opts.isAgentOnScreen(tab)
        : true),
    fetchBatch: async (workerId, tabs) => {
      const landed = watchTabWrites(opts.metadata, tabs.map(t => t.id))
      const resp = await workerAgent.listAgents(workerId, {
        tabIds: tabs.map(t => t.id),
      })
      if (!isCurrent()) {
        return {
          resolved: new Set(),
          verdicts: [],
        }
      }
      const byId = new Map(resp.agents.map(a => [a.id, a]))
      const resolved = new Set<string>()
      for (const requested of tabs) {
        const tab = resolveTab(requested)
        if (!tab)
          continue
        const snapshot = byId.get(tab.id)
        if (!snapshot)
          continue
        if (!landed.catalog(tab.id) && snapshot.optionGroups.length > 0) {
          updateSettingsLabelCache(snapshot.agentProvider, snapshot.optionGroups)
          opts.metadata.patch(tab.id, resolveSettingsTabFields(
            opts.view.getAgentTab(tab.id),
            snapshot.optionGroups,
            opts.settingsPendingAxes?.(tab.id) ?? EMPTY_PENDING_AXES,
          ))
        }
        resolved.add(tab.id)
      }
      return { resolved, verdicts: resp.verdicts }
    },
  })
}
