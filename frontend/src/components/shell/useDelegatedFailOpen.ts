import type { AgentActivityState } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DelegatedParentDescriptor, DelegatedParentHealth } from '~/lib/attentionPolicy'
import type { RenderedTab } from '~/lib/layout/project'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import {
  classifyDelegatedParentHealth,
  DELEGATED_FAIL_OPEN_GRACE_MS,
  effectiveTabAttentionMode,
} from '~/lib/attentionPolicy'
import { monotonicNow } from '~/lib/monotonicNow'
import { shallowEqualSets } from '~/lib/shallowEqual'

export interface UseDelegatedFailOpenOpts {
  renderedTabs: () => readonly RenderedTab[]
  metadata: Pick<TabMetadataStore, 'get'>
  getControlRequests: (tabId: string) => readonly unknown[]
  agentActivityStore: {
    publishedStateIfKnown: (agentId: string) => AgentActivityState | undefined
  }
  isWorkerOnline: (workerId: string) => boolean
  isWorkerStreamReady?: ((workerId: string) => boolean) | undefined
  isWorkspaceArchived?: ((workspaceId: string) => boolean) | undefined
  now?: () => number
  graceMs?: number
}

export interface DelegatedFailOpenAlertsOpts {
  isLayoutBootstrapped: () => boolean
  isWorkerBootstrapped: (workerId: string) => boolean
  /** Whether a snooze hides the prompt of the tab now. A hidden prompt makes no sound. */
  isSnoozed?: (tabId: string) => boolean
  onFailOpenActivated: (tabId: string) => void
}

export interface DelegatedFailOpenMonitor {
  /** Reactive helper reporting whether `tabId` is currently in active Tier-1 fail-open. */
  isFailOpen: (tabId: string) => boolean
  /**
   * Fires `onFailOpenActivated(tabId)` strictly on post-bootstrap `false -> true`
   * fail-open transitions, suppressing phantom alerts both at 0 ms during bootstrap
   * and after the 5 s grace window for tabs that were already waiting on a
   * `'grace'` parent during bootstrap.
   */
  useAlerts: (opts: DelegatedFailOpenAlertsOpts) => void
}

interface FailOpenTabWorkers {
  childWorkerId: string
  parentWorkerId: string
}

interface FailOpenSnapshot {
  failOpen: ReadonlySet<string>
  graceWaiting: ReadonlySet<string>
  earliestRemaining: number | null
  graceSinceByParent: ReadonlyMap<string, number>
  tabWorkers: ReadonlyMap<string, FailOpenTabWorkers>
}

interface FailOpenAlertState {
  failOpen: ReadonlySet<string>
  graceWaiting: ReadonlySet<string>
  tabWorkers: ReadonlyMap<string, FailOpenTabWorkers>
}

const EMPTY_TAB_ID_SET: ReadonlySet<string> = new Set()
const EMPTY_GRACE_SINCE_MAP: ReadonlyMap<string, number> = new Map()
const EMPTY_TAB_WORKERS_MAP: ReadonlyMap<string, FailOpenTabWorkers> = new Map()
const EMPTY_SNAPSHOT: FailOpenSnapshot = {
  failOpen: EMPTY_TAB_ID_SET,
  graceWaiting: EMPTY_TAB_ID_SET,
  earliestRemaining: null,
  graceSinceByParent: EMPTY_GRACE_SINCE_MAP,
  tabWorkers: EMPTY_TAB_WORKERS_MAP,
}
const EMPTY_ALERT_STATE: FailOpenAlertState = {
  failOpen: EMPTY_TAB_ID_SET,
  graceWaiting: EMPTY_TAB_ID_SET,
  tabWorkers: EMPTY_TAB_WORKERS_MAP,
}

function sameTabWorkers(
  a: ReadonlyMap<string, FailOpenTabWorkers>,
  b: ReadonlyMap<string, FailOpenTabWorkers>,
): boolean {
  if (a === b)
    return true
  if (a.size !== b.size)
    return false
  for (const [id, workers] of a) {
    const other = b.get(id)
    if (!other || other.childWorkerId !== workers.childWorkerId || other.parentWorkerId !== workers.parentWorkerId)
      return false
  }
  return true
}

function sameAlertState(a: FailOpenAlertState, b: FailOpenAlertState): boolean {
  return shallowEqualSets(a.failOpen, b.failOpen)
    && shallowEqualSets(a.graceWaiting, b.graceWaiting)
    && sameTabWorkers(a.tabWorkers, b.tabWorkers)
}

/**
 * Acyclic timed fail-open monitor for `DELEGATED` tabs.
 *
 * Mounted BEFORE `createTabView` and reads only raw projection rows,
 * `TabMetadataStore`, `controlStore`, `agentActivityStore`, and Worker liveness
 * signals so the SolidJS dependency graph stays strictly acyclic.
 */
export function useDelegatedFailOpen(opts: UseDelegatedFailOpenOpts): DelegatedFailOpenMonitor {
  const now = opts.now ?? monotonicNow
  const graceMs = opts.graceMs ?? DELEGATED_FAIL_OPEN_GRACE_MS
  const [tick, setTick] = createSignal(0)

  const snapshot = createMemo<FailOpenSnapshot>((prev) => {
    tick()
    const tabs = opts.renderedTabs()
    const delegatedTabs: RenderedTab[] = []
    const referencedParentIds = new Set<string>()

    for (const tab of tabs) {
      if (tab.nativeRootAgentId || effectiveTabAttentionMode(tab) !== TabAttentionMode.DELEGATED)
        continue
      if (opts.isWorkspaceArchived?.(tab.workspaceId))
        continue
      delegatedTabs.push(tab)
      if (tab.parentTabId)
        referencedParentIds.add(tab.parentTabId)
    }

    if (delegatedTabs.length === 0)
      return EMPTY_SNAPSHOT

    const tabsById = new Map<string, RenderedTab>()
    if (referencedParentIds.size > 0) {
      for (const tab of tabs) {
        if (referencedParentIds.has(tab.tabId))
          tabsById.set(tab.tabId, tab)
      }
    }

    const prevGraceSince = prev?.graceSinceByParent ?? EMPTY_GRACE_SINCE_MAP
    const nextGraceSince = new Map<string, number>()
    const currentNow = now()
    const parentHealth = new Map<string, DelegatedParentHealth>()
    for (const parentId of referencedParentIds) {
      const parentTab = tabsById.get(parentId)
      let descriptor: DelegatedParentDescriptor | undefined
      if (parentTab) {
        const meta = opts.metadata.get(parentId)
        descriptor = {
          tabId: parentTab.tabId,
          tabType: parentTab.tabType,
          workerId: parentTab.workerId,
          agentStatus: meta?.agentStatus,
          terminalStatus: meta?.terminalStatus,
          startupPrompt: meta?.startupPrompt,
        }
      }
      const health = classifyDelegatedParentHealth(descriptor, {
        isWorkerOnline: opts.isWorkerOnline,
        isWorkerStreamReady: opts.isWorkerStreamReady,
        getPublishedActivityStateIfKnown: id => opts.agentActivityStore.publishedStateIfKnown(id),
      })
      if (health === 'grace')
        nextGraceSince.set(parentId, prevGraceSince.get(parentId) ?? currentNow)
      parentHealth.set(parentId, health)
    }

    const failOpen = new Set<string>()
    const graceWaiting = new Set<string>()
    const tabWorkers = new Map<string, FailOpenTabWorkers>()
    let earliestRemaining: number | null = null

    for (const child of delegatedTabs) {
      if (opts.getControlRequests(child.tabId).length === 0)
        continue
      const parentId = child.parentTabId ?? ''
      const health: DelegatedParentHealth = parentId
        ? (parentHealth.get(parentId) ?? 'immediate_fail_open')
        : 'immediate_fail_open'

      const recordWorkers = () => {
        tabWorkers.set(child.tabId, {
          childWorkerId: child.workerId,
          parentWorkerId: parentId ? (tabsById.get(parentId)?.workerId ?? '') : '',
        })
      }

      if (health === 'immediate_fail_open') {
        failOpen.add(child.tabId)
        recordWorkers()
      }
      else if (health === 'grace') {
        const since = nextGraceSince.get(parentId) ?? currentNow
        const remaining = graceMs - (currentNow - since)
        if (remaining <= 0) {
          failOpen.add(child.tabId)
          recordWorkers()
        }
        else {
          graceWaiting.add(child.tabId)
          recordWorkers()
          earliestRemaining = earliestRemaining === null
            ? remaining
            : Math.min(earliestRemaining, remaining)
        }
      }
    }

    return {
      failOpen,
      graceWaiting,
      earliestRemaining,
      graceSinceByParent: nextGraceSince,
      tabWorkers,
    }
  })

  createEffect(() => {
    const delay = snapshot().earliestRemaining
    if (delay === null)
      return
    const timer = setTimeout(() => {
      setTick(t => t + 1)
    }, Math.max(1, Math.ceil(delay)))
    onCleanup(() => clearTimeout(timer))
  })

  const failOpenTabIds = createMemo<ReadonlySet<string>>(
    () => snapshot().failOpen,
    EMPTY_TAB_ID_SET,
    { equals: shallowEqualSets },
  )

  return {
    isFailOpen: (tabId: string) => failOpenTabIds().has(tabId),
    useAlerts: (alertOpts: DelegatedFailOpenAlertsOpts) => {
      const prevFailOpen = new Set<string>()
      const bootstrapGraceSuppressed = new Set<string>()
      const alertState = createMemo<FailOpenAlertState>(
        () => {
          const s = snapshot()
          return s.failOpen.size === 0 && s.graceWaiting.size === 0
            ? EMPTY_ALERT_STATE
            : { failOpen: s.failOpen, graceWaiting: s.graceWaiting, tabWorkers: s.tabWorkers }
        },
        EMPTY_ALERT_STATE,
        { equals: sameAlertState },
      )

      createEffect(() => {
        const { failOpen, graceWaiting, tabWorkers } = alertState()
        if (failOpen.size === 0 && graceWaiting.size === 0) {
          bootstrapGraceSuppressed.clear()
          prevFailOpen.clear()
          return
        }
        const layoutBootstrapped = alertOpts.isLayoutBootstrapped()

        const isTabBootstrapped = (tabId: string): boolean => {
          if (!layoutBootstrapped)
            return false
          const workers = tabWorkers.get(tabId)
          if (!workers)
            return false
          if (workers.childWorkerId && !alertOpts.isWorkerBootstrapped(workers.childWorkerId))
            return false
          if (workers.parentWorkerId && opts.isWorkerOnline(workers.parentWorkerId) && !alertOpts.isWorkerBootstrapped(workers.parentWorkerId))
            return false
          return true
        }

        // Clear suppression once a tab leaves both waiting and active fail-open.
        for (const tabId of bootstrapGraceSuppressed) {
          if (!graceWaiting.has(tabId) && !failOpen.has(tabId))
            bootstrapGraceSuppressed.delete(tabId)
        }

        // Drop stale entries from prevFailOpen so a future escalation can fire again.
        for (const tabId of prevFailOpen) {
          if (!failOpen.has(tabId))
            prevFailOpen.delete(tabId)
        }

        for (const tabId of graceWaiting) {
          if (!isTabBootstrapped(tabId))
            bootstrapGraceSuppressed.add(tabId)
        }

        for (const tabId of failOpen) {
          if (!isTabBootstrapped(tabId)) {
            prevFailOpen.add(tabId)
            continue
          }
          if (!prevFailOpen.has(tabId)) {
            prevFailOpen.add(tabId)
            if (!bootstrapGraceSuppressed.has(tabId) && !untrack(() => alertOpts.isSnoozed?.(tabId)))
              untrack(() => alertOpts.onFailOpenActivated(tabId))
          }
        }
      })
    },
  }
}
