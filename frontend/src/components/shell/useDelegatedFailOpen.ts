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

export interface DelegatedFailOpenMonitor {
  /** Reactive set of `DELEGATED` tab IDs currently in active Tier-1 fail-open. */
  failOpenTabIds: () => ReadonlySet<string>
  /** Reactive helper reporting whether `tabId` is currently in active Tier-1 fail-open. */
  isFailOpen: (tabId: string) => boolean
  /** Reactive set of `DELEGATED` tab IDs with live requests waiting on a `'grace'` parent. */
  graceWaitingTabIds: () => ReadonlySet<string>
}

export interface UseDelegatedFailOpenAlertsOpts {
  renderedTabs: () => readonly RenderedTab[]
  failOpenTabIds: () => ReadonlySet<string>
  graceWaitingTabIds: () => ReadonlySet<string>
  isWorkerOnline: (workerId: string) => boolean
  isLayoutBootstrapped: () => boolean
  isWorkerBootstrapped: (workerId: string) => boolean
  onFailOpenActivated: (tabId: string) => void
}

const EMPTY_TAB_ID_SET: ReadonlySet<string> = new Set()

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
  const graceSinceByParent = new Map<string, number>()
  const [tick, setTick] = createSignal(0)

  const snapshot = createMemo(() => {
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

    if (delegatedTabs.length === 0) {
      graceSinceByParent.clear()
      return { failOpen: EMPTY_TAB_ID_SET, graceWaiting: EMPTY_TAB_ID_SET, earliestRemaining: null }
    }

    const tabsById = new Map<string, RenderedTab>()
    if (referencedParentIds.size > 0) {
      for (const tab of tabs) {
        if (referencedParentIds.has(tab.tabId))
          tabsById.set(tab.tabId, tab)
      }
    }

    for (const parentId of graceSinceByParent.keys()) {
      if (!referencedParentIds.has(parentId))
        graceSinceByParent.delete(parentId)
    }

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
      if (health === 'grace') {
        if (!graceSinceByParent.has(parentId))
          graceSinceByParent.set(parentId, currentNow)
      }
      else {
        graceSinceByParent.delete(parentId)
      }
      parentHealth.set(parentId, health)
    }

    const failOpen = new Set<string>()
    const graceWaiting = new Set<string>()
    let earliestRemaining: number | null = null

    for (const child of delegatedTabs) {
      if (opts.getControlRequests(child.tabId).length === 0)
        continue
      const parentId = child.parentTabId ?? ''
      const health: DelegatedParentHealth = parentId
        ? (parentHealth.get(parentId) ?? 'immediate_fail_open')
        : 'immediate_fail_open'

      if (health === 'immediate_fail_open') {
        failOpen.add(child.tabId)
      }
      else if (health === 'grace') {
        const since = graceSinceByParent.get(parentId) ?? currentNow
        const remaining = graceMs - (currentNow - since)
        if (remaining <= 0) {
          failOpen.add(child.tabId)
        }
        else {
          graceWaiting.add(child.tabId)
          earliestRemaining = earliestRemaining === null
            ? remaining
            : Math.min(earliestRemaining, remaining)
        }
      }
    }

    return { failOpen, graceWaiting, earliestRemaining }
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

  const graceWaitingTabIds = createMemo<ReadonlySet<string>>(
    () => snapshot().graceWaiting,
    EMPTY_TAB_ID_SET,
    { equals: shallowEqualSets },
  )

  return {
    failOpenTabIds,
    isFailOpen: (tabId: string) => failOpenTabIds().has(tabId),
    graceWaitingTabIds,
  }
}

/**
 * Fires `onFailOpenActivated(tabId)` strictly on post-bootstrap `false -> true`
 * fail-open transitions, suppressing phantom alerts both at 0 ms during bootstrap
 * and after the 5 s grace window for tabs that were already waiting on a
 * `'grace'` parent during bootstrap.
 */
export function useDelegatedFailOpenAlerts(opts: UseDelegatedFailOpenAlertsOpts): void {
  const prevFailOpen = new Set<string>()
  const bootstrapGraceSuppressed = new Set<string>()

  createEffect(() => {
    const failOpen = opts.failOpenTabIds()
    const graceWaiting = opts.graceWaitingTabIds()
    if (failOpen.size === 0 && graceWaiting.size === 0) {
      bootstrapGraceSuppressed.clear()
      prevFailOpen.clear()
      return
    }
    const tabs = opts.renderedTabs()
    const layoutBootstrapped = opts.isLayoutBootstrapped()
    const tabsById = new Map<string, RenderedTab>()
    for (const tab of tabs)
      tabsById.set(tab.tabId, tab)

    const isTabBootstrapped = (tabId: string): boolean => {
      if (!layoutBootstrapped)
        return false
      const child = tabsById.get(tabId)
      if (!child)
        return false
      if (child.workerId && !opts.isWorkerBootstrapped(child.workerId))
        return false
      const parent = child.parentTabId
        ? tabsById.get(child.parentTabId)
        : undefined
      if (parent && parent.workerId && opts.isWorkerOnline(parent.workerId) && !opts.isWorkerBootstrapped(parent.workerId))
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
        if (!bootstrapGraceSuppressed.has(tabId))
          untrack(() => opts.onFailOpenActivated(tabId))
      }
    }
  })
}
