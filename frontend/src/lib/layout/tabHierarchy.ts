import type { LayoutState, LayoutTab } from './state'
import type { LayoutCommand, SetTabParentCommand, TabCloseGuard } from '~/generated/proto/leapmux/v1/layout_pb'
import { create } from '@bufbuild/protobuf'
import { TabIdentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandSchema,
  TabCloseGuardSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { effectiveTabAttentionMode, resolveTabAttentionPolicy } from '~/lib/attentionPolicy'
import { isPlacedTile, ownershipHolds, registeredRoots, resolveTileWorkspace } from './project'
import { canParentTab, isOrdinaryTab } from './reducer'

export function ordinaryTabRecord(tab: LayoutTab | undefined): tab is LayoutTab {
  return isOrdinaryTab(tab)
}

/** Why an agent stopped, and whether the user hears of its end (`AgentInfo.quiet_turn_end`). */
export interface AgentSettle {
  readonly cause: AgentSettleCause | undefined
  readonly quietTurnEnd: boolean | undefined
}

/**
 * Whether an agent that settled may ring, by the attention mode of its tab. The end of a turn and the end of the
 * program of a quiet agent make no sound. A prompt of such an agent still does.
 */
export function canNotifyOnTabCompletion(
  state: LayoutState | null | undefined,
  agentId: string,
  settle: AgentSettle,
  confirmedState?: LayoutState | null,
): boolean {
  if (!state)
    return false
  if (settle.quietTurnEnd && (settle.cause === AgentSettleCause.TURN_ENDED || settle.cause === AgentSettleCause.PROCESS_EXIT))
    return false
  const tab = state.tabs[agentId]
  if (!ordinaryTabRecord(tab) || !isPlacedTile(state, tab.tileId))
    return false
  let attentionMode = effectiveTabAttentionMode(tab)
  if (attentionMode === TabAttentionMode.NORMAL && confirmedState) {
    const confirmedTab = confirmedState.tabs[agentId]
    if (confirmedTab) {
      const confirmedMode = effectiveTabAttentionMode(confirmedTab)
      if (confirmedMode === TabAttentionMode.DELEGATED || confirmedMode === TabAttentionMode.MUTED)
        attentionMode = confirmedMode
    }
  }
  return resolveTabAttentionPolicy({
    nativeRootAgentId: tab.nativeRootAgentId,
    attentionMode,
  }).allowTurnEndSound
}

export function tabWorkspaceClaims(state: LayoutState): (tileId: string) => string {
  const roots = registeredRoots(state)
  const byTile = new Map<string, string>()
  return (tileId) => {
    let claim = byTile.get(tileId)
    if (claim === undefined) {
      const { workspaceId, alive } = resolveTileWorkspace(state, tileId, roots)
      claim = alive ? workspaceId : ''
      byTile.set(tileId, claim)
    }
    return claim
  }
}

export function tabWorkspaces(state: LayoutState): (tileId: string) => string | undefined {
  const claimOf = tabWorkspaceClaims(state)
  return (tileId) => {
    const claimed = claimOf(tileId)
    return ownershipHolds(state, claimed, true)
      ? claimed
      : undefined
  }
}

export function canSetTabParent(state: LayoutState, tabId: string, parentId: string): boolean {
  return tabParentEligibility(state, tabId)(parentId)
}

export function tabParentEligibility(state: LayoutState, tabId: string): (parentId: string) => boolean {
  const child = state.tabs[tabId]
  if (!ordinaryTabRecord(child))
    return () => false
  const results = new Map<string, boolean>([
    ['', true],
    [tabId, false],
  ])
  let workspaceOf: ReturnType<typeof tabWorkspaces> | undefined
  let childWorkspace: string | undefined
  return (parentId: string) => {
    const known = results.get(parentId)
    if (known !== undefined)
      return known
    workspaceOf ??= tabWorkspaces(state)
    childWorkspace ??= workspaceOf(child.tileId)
    if (!childWorkspace) {
      results.set(parentId, false)
      return false
    }
    const path: string[] = []
    const seen = new Set([tabId])
    let ancestor = parentId
    let allowed = true
    while (ancestor) {
      const cached = results.get(ancestor)
      if (cached !== undefined) {
        allowed = cached
        break
      }
      if (seen.has(ancestor)) {
        allowed = false
        break
      }
      seen.add(ancestor)
      path.push(ancestor)
      const parent = state.tabs[ancestor]
      if (!canParentTab(parent) || workspaceOf(parent.tileId) !== childWorkspace) {
        allowed = false
        break
      }
      ancestor = parent.parentTabId
    }
    for (const id of path)
      results.set(id, allowed)
    return allowed
  }
}

export function directOrdinaryChildren(state: LayoutState, parentId: string): LayoutTab[] {
  return Object.values(state.tabs).filter(tab => ordinaryTabRecord(tab) && tab.parentTabId === parentId)
}

export interface TabCloseTopology {
  readonly ordinary: readonly LayoutTab[]
  readonly native: readonly LayoutTab[]
  readonly guards: readonly TabCloseGuard[]
}

/**
 * Expands `selectedIds` through the ordinary parent/child hierarchy (and, when
 * `includeNativeViews` is true, native subagent views whose root agent is
 * closing) and builds `TabCloseGuard` entries pinned to each ordinary tab's
 * current `parentRev`.
 */
export function planTabClose(
  state: LayoutState,
  selectedIds: readonly string[],
  includeNativeViews: boolean,
): TabCloseTopology {
  const claimOf = tabWorkspaceClaims(state)
  const selected = new Set(selectedIds)
  const groups = new Map<string, LayoutTab[]>()
  for (const tab of Object.values(state.tabs)) {
    if (!ordinaryTabRecord(tab) || !tab.parentTabId)
      continue
    const children = groups.get(tab.parentTabId)
    if (children)
      children.push(tab)
    else
      groups.set(tab.parentTabId, [tab])
  }

  const covered = new Set<string>()
  const ancestorBlocked = new Map<string, boolean>()
  const hasSelectedAncestor = (id: string): boolean => {
    const path: string[] = []
    const seen = new Set([id])
    let current = state.tabs[id]?.parentTabId ?? ''
    let blocked = false
    while (current) {
      const known = ancestorBlocked.get(current)
      if (known !== undefined) {
        blocked = known
        break
      }
      if (selected.has(current) || seen.has(current)) {
        blocked = true
        break
      }
      seen.add(current)
      path.push(current)
      current = state.tabs[current]?.parentTabId ?? ''
    }
    for (const tabId of path)
      ancestorBlocked.set(tabId, blocked)
    ancestorBlocked.set(id, blocked)
    return blocked
  }

  const specifiedNative = new Set<string>()
  const ordinary: LayoutTab[] = []
  const guards: TabCloseGuard[] = []

  for (const id of selectedIds) {
    const record = state.tabs[id]
    if (!record)
      continue
    if (!ordinaryTabRecord(record)) {
      specifiedNative.add(id)
      continue
    }
    if (hasSelectedAncestor(id) || covered.has(id))
      continue
    const queue = [record]
    for (let i = 0; i < queue.length; i++) {
      const tab = queue[i]!
      if (covered.has(tab.tabId))
        continue
      covered.add(tab.tabId)
      ordinary.push(tab)
      guards.push(create(TabCloseGuardSchema, {
        tab: create(TabIdentSchema, { tabType: tab.tabType, tabId: tab.tabId }),
        expectedParentTabId: tab.parentTabId,
        expectedWorkspaceId: claimOf(tab.tileId),
        expectedWorkerId: tab.workerId,
        expectedParentRev: tab.parentRev,
      }))
      queue.push(...(groups.get(tab.tabId) ?? []))
    }
  }

  const native = Object.values(state.tabs).filter(tab =>
    specifiedNative.has(tab.tabId)
    || (includeNativeViews && tab.nativeRootAgentId !== '' && covered.has(tab.nativeRootAgentId)),
  )

  return { ordinary, native, guards }
}

export function buildCloseTabsCommand(
  topology: TabCloseTopology,
  reparents: readonly SetTabParentCommand[] = [],
  opts?: { includeGuards?: boolean },
): LayoutCommand {
  const closedTabs = [
    ...topology.ordinary,
    ...topology.native,
  ]
  const includeGuards = opts?.includeGuards ?? true
  return create(LayoutCommandSchema, {
    kind: {
      case: 'closeTabs',
      value: create(CloseTabsCommandSchema, {
        tabs: closedTabs.map(tab => create(TabIdentSchema, { tabType: tab.tabType, tabId: tab.tabId })),
        guards: includeGuards
          ? [...topology.guards]
          : [],
        reparents: [...reparents],
      }),
    },
  })
}
