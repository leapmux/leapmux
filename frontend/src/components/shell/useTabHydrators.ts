import type { HubUserId } from '~/lib/browserStorage'
import type { AgentTab, Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { batch, createComputed, createEffect, createMemo, onCleanup, untrack } from 'solid-js'
import { createStore } from 'solid-js/store'
import { workerAgent } from '~/api/workerRpc'
import { MAX_CHECKOUT_ROOT_PATHS } from '~/generated/contracts/wire'
import { TabHydrationStatus, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resolveSettingsTabFields } from '~/hooks/agentEvents'
import { storageAccountUserId } from '~/lib/browserStorage'
import { readCheckoutRoots } from '~/lib/checkoutDiscovery'
import { createExponentialBackoff } from '~/lib/retry'
import { sameKeys } from '~/lib/sameKeys'
import { updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { tabKey } from '~/stores/tab.helpers'
import { watchTabWrites } from '~/stores/tabMetadata.store'

/** No axis is in flight. Shared so the common case allocates nothing. */
const EMPTY_PENDING_AXES: ReadonlySet<string> = new Set()

/**
 * Lazy per-tab metadata hydrators for fields that Option 1b
 * (`WatchWorkerPrivateEvents`) intentionally omits from its bootstrap:
 *
 * 1. `FILE` / `BROWSER` checkout roots (`readCheckoutRoots`), coalesced per
 *    `(workerId, workingDir)` once the tab payload has hydrated `workingDir`.
 * 2. `AGENT` `optionGroups` (`ListAgents`), loaded lazily only when something
 *    on the screen needs them (`needsOptionCatalog`) and `optionGroups` has not
 *    yet been populated by `AgentOptionGroupsChanged` on `FULL` `WatchEvents`.
 *
 * Agent metadata, terminal metadata, and file/image/artifact/browser payloads
 * are bootstrapped and maintained by `WatchWorkerPrivateEvents` (`M1-24`), so
 * this hook issues zero background `ListAgents` / `ListTerminals` /
 * `GetTabPayload` loops.
 */
export interface UseTabHydratorsOpts {
  catalogFallbackReplayId: (agentId: string, workerId: string) => bigint | undefined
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
  discoverCheckouts?: typeof readCheckoutRoots
  /** An on-screen agent receives its catalog through the chat replay first. */
  needsOptionCatalog?: (tab: AgentTab) => boolean
  /** The sidebar and review dialog also offer presets for agents off screen. */
  needsPermissionPresets?: (tab: AgentTab) => boolean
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

  const isHydrated = (tabId: string): boolean => opts.metadata.get(tabId)?.hydrated === true

  interface CatalogRead {
    tab: Tab
    replayId: bigint
  }

  const tabCatalogKey = (tab: Tab) => JSON.stringify([tab.workerId, tab.id])
  const catalogReadKey = ({ tab, replayId }: CatalogRead) => JSON.stringify([tab.workerId, tab.id, replayId.toString()])
  const [resolvedCatalogs, setResolvedCatalogs] = createStore<Record<string, bigint | undefined>>({})
  const catalogInflight = new Set<string>()
  const catalogRetry = createExponentialBackoff<string>({ initialMs: 500, maxMs: 10_000, maxAttempts: 8 })
  onCleanup(() => catalogRetry.cancelAll())

  function catalogRead(tab: Tab): CatalogRead | undefined {
    if (tab.type !== TabType.AGENT || !tab.workerId || opts.metadata.get(tab.id)?.optionGroups !== undefined)
      return undefined
    // A background tab has no chat replay to report a missing catalog.
    // Zero identifies that read. A real replay supersedes it on activation.
    const background = opts.needsOptionCatalog?.(tab) === false
    if (background && !opts.needsPermissionPresets?.(tab))
      return undefined
    const replayId = background ? 0n : opts.catalogFallbackReplayId(tab.id, tab.workerId)
    if (replayId === undefined || resolvedCatalogs[tabCatalogKey(tab)] === replayId)
      return undefined
    return { tab, replayId }
  }

  const matchingCatalogs = createMemo(() => {
    const keys = new Set<string>()
    const byWorker = new Map<string, CatalogRead[]>()
    for (const tab of placedTabs()) {
      const read = catalogRead(tab)
      if (!read)
        continue
      const workerId = tab.workerId!
      let group = byWorker.get(workerId)
      if (!group) {
        group = []
        byWorker.set(workerId, group)
      }
      group.push(read)
      keys.add(catalogReadKey(read))
    }
    return { keys, byWorker }
  }, {
    keys: new Set<string>(),
    byWorker: new Map<string, CatalogRead[]>(),
  }, {
    equals: (previous, next) => sameKeys(previous.keys, next.keys),
  })

  function currentCatalogTab(request: CatalogRead) {
    const tab = resolveTab(request.tab)
    return tab && catalogRead(tab)?.replayId === request.replayId ? tab : undefined
  }

  function scheduleCatalogRetry(workerId: string) {
    catalogRetry.schedule(workerId, () => {
      const pending = matchingCatalogs().byWorker.get(workerId)
      if (pending?.length)
        void hydrateCatalogs(workerId, pending)
      else
        catalogRetry.reset(workerId)
    })
  }

  async function hydrateCatalogs(workerId: string, requests: CatalogRead[]) {
    const fresh = requests.filter(request => !catalogInflight.has(catalogReadKey(request)))
    if (!fresh.length)
      return
    const tabIds = fresh.map(({ tab }) => tab.id)
    for (const request of fresh)
      catalogInflight.add(catalogReadKey(request))

    try {
      const landed = watchTabWrites(opts.metadata, tabIds)
      const response = await workerAgent.listAgents(workerId, { tabIds })
      if (!isCurrent())
        return
      const byId = new Map(response.agents.map(agent => [agent.id, agent]))
      const absent = new Set(response.verdicts.filter(v => v.status === TabHydrationStatus.ABSENT).map(v => v.tabId))
      const current = fresh.flatMap((request) => {
        const tab = currentCatalogTab(request)
        return tab ? [{ tab, replayId: request.replayId }] : []
      })
      if (!current.length)
        return
      let retryMissing = false
      batch(() => {
        for (const { tab, replayId } of current) {
          const snapshot = byId.get(tab.id)
          if (snapshot && !landed.catalog(tab.id) && snapshot.optionGroups.length > 0) {
            updateSettingsLabelCache(snapshot.agentProvider, snapshot.optionGroups)
            opts.metadata.patch(tab.id, resolveSettingsTabFields(
              opts.view.getAgentTab(tab.id),
              snapshot.optionGroups,
              opts.settingsPendingAxes?.(tab.id) ?? EMPTY_PENDING_AXES,
            ))
          }
          if (snapshot || absent.has(tab.id))
            setResolvedCatalogs(tabCatalogKey(tab), replayId)
          else
            retryMissing = true
        }
      })
      if (retryMissing)
        scheduleCatalogRetry(workerId)
      else
        catalogRetry.reset(workerId)
    }
    catch {
      if (fresh.some(currentCatalogTab))
        scheduleCatalogRetry(workerId)
    }
    finally {
      for (const request of fresh)
        catalogInflight.delete(catalogReadKey(request))
    }
  }

  const previousCatalogKeys = new Map<string, Set<string>>()
  createEffect(() => {
    const { byWorker } = matchingCatalogs()
    for (const [workerId, group] of byWorker) {
      const keys = new Set(group.map(catalogReadKey))
      if (!sameKeys(previousCatalogKeys.get(workerId) ?? new Set<string>(), keys))
        catalogRetry.reset(workerId)
      previousCatalogKeys.set(workerId, keys)
      void hydrateCatalogs(workerId, group)
    }
    for (const workerId of previousCatalogKeys.keys()) {
      if (!byWorker.has(workerId))
        previousCatalogKeys.delete(workerId)
    }
  })

  let catalogOnline: ReadonlySet<string> = new Set()
  createEffect(() => {
    const online = opts.onlineWorkerIds?.()
    if (!online)
      return
    const cameOnline = [...online].filter(id => !catalogOnline.has(id))
    catalogOnline = online
    untrack(() => {
      const { byWorker } = matchingCatalogs()
      for (const workerId of cameOnline) {
        const group = byWorker.get(workerId)
        if (group?.length) {
          catalogRetry.reset(workerId)
          void hydrateCatalogs(workerId, group)
        }
      }
    })
  })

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
        const result = await (opts.discoverCheckouts ?? readCheckoutRoots)(worker, paths, signal).catch(() => new Map<string, string>())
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
}
