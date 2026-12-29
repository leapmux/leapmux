import type { HubUserId } from '~/lib/browserStorage'
import type { AgentTab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { batch, createComputed, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerAgent } from '~/api/workerRpc'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resolveSettingsTabFields } from '~/hooks/agentEvents'
import { storageAccountUserId } from '~/lib/browserStorage'
import { createExponentialBackoff } from '~/lib/retry'
import { sameKeys } from '~/lib/sameKeys'
import { updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { tabKey } from '~/stores/tab.helpers'
import { watchTabWrites } from '~/stores/tabMetadata.store'
import { readFileCheckoutRoot } from './fileTabCheckout'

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
 * 1. `FILE` / `BROWSER` checkout roots (`readFileCheckoutRoot`), coalesced per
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

  interface BaseSpec {
    predicate: (tab: Tab) => boolean
  }
  interface PerTabSpec extends BaseSpec {
    kind: 'per-tab'
    fetch: (tab: Tab) => Promise<void>
  }
  interface BatchResult {
    resolved: Set<string>
    verdicts: readonly { tabId: string, status: TabHydrationStatus }[]
  }
  interface BatchedSpec extends BaseSpec {
    kind: 'batched'
    fetchBatch: (workerId: string, tabs: Tab[]) => Promise<BatchResult>
  }
  type HydrationSpec = PerTabSpec | BatchedSpec

  function createTabHydration(spec: HydrationSpec): void {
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

    function schedulePerTabRetry(tab: Tab): void {
      const retryKey = hydrationKey(tab)
      if (!isCurrent())
        return
      retry.schedule(retryKey, () => {
        const stillPending = resolveTab(tab)
        if (!stillPending || !spec.predicate(stillPending)) {
          retry.reset(retryKey)
          return
        }
        void runFor(stillPending)
      })
    }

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
        if (spec.kind !== 'batched')
          return
        const stillPending = pendingForWorker(workerId)
        if (stillPending.length === 0) {
          retry.reset(workerId)
          return
        }
        void runForBatch(workerId, stillPending)
      })
    }

    async function runFor(tab: Tab): Promise<void> {
      if (spec.kind !== 'per-tab')
        return
      const key = hydrationKey(tab)
      if (inflight.has(key))
        return
      inflight.add(key)
      try {
        await spec.fetch(tab)
        if (!resolveTab(tab))
          return
        retry.reset(key)
      }
      catch {
        schedulePerTabRetry(tab)
      }
      finally {
        inflight.delete(key)
      }
    }

    async function runForBatch(workerId: string, tabs: Tab[]): Promise<void> {
      if (spec.kind !== 'batched')
        return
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
      if (spec.kind === 'batched') {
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
        return
      }
      for (const tab of candidates)
        void runFor(tab)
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
            if (spec.kind === 'batched') {
              retry.reset(wid)
              void runForBatch(wid, group)
            }
            else {
              for (const tab of group) {
                retry.reset(hydrationKey(tab))
                void runFor(tab)
              }
            }
          }
        })
      })
    }
  }

  // Share both the checkout lookup and its reactive update. Resolve all
  // recipients before the first write. Reading the tab view between writes
  // forces Solid to rebuild it even inside a batch.
  const checkouts = new Map<string, { tabs: Tab[], done: Promise<void> }>()
  async function hydrateCheckout(key: string, workerId: string, workingDir: string, tabs: Tab[]) {
    let root: string
    try {
      root = await readFileCheckoutRoot(workerId, workingDir)
    }
    finally {
      checkouts.delete(key)
    }
    const current = tabs.filter(t => resolveTab(t)?.workingDir === workingDir)
    batch(() => {
      for (const t of current)
        opts.metadata.patch(t.id, { checkoutRoot: root })
    })
  }

  createTabHydration({
    kind: 'per-tab',
    predicate: tab => (tab.type === TabType.FILE || tab.type === TabType.BROWSER)
      && isHydrated(tab.id)
      && Boolean(tab.workerId && tab.workingDir)
      && opts.metadata.get(tab.id)?.checkoutRoot === undefined,
    fetch: async (tab) => {
      const { workerId, workingDir } = tab
      if (!workerId || !workingDir)
        return
      const key = `${workerId}\0${workingDir}`
      const pending = checkouts.get(key)
      if (pending) {
        pending.tabs.push(tab)
        return pending.done
      }
      const tabs = [tab]
      const done = hydrateCheckout(key, workerId, workingDir, tabs)
      checkouts.set(key, { tabs, done })
      return done
    },
  })

  // Lazy option_groups loader for visible agent composers that have not yet
  // received optionGroups via FULL WatchEvents OptionGroupsChanged.
  createTabHydration({
    kind: 'batched',
    predicate: tab => tab.type === TabType.AGENT
      && Boolean(tab.workerId)
      && opts.metadata.get(tab.id)?.optionGroups === undefined
      && !optionGroupsResolved.has(hydrationKey(tab))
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
