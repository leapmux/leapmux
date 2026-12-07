import type { MessageInitShape } from '@bufbuild/protobuf'
import type { OpBuilderCtx } from './bridge'
import type { TabRecord, UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { TabClosePlan, TabCloseTargetSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { create } from '@bufbuild/protobuf'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { StructuralTabClosePlanSchema, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { hlcIsZero } from './hlc'
import { newBatch, setTabParent, tombstoneTab } from './ops'
import { isPlacedTile, ownershipHolds, registeredRoots, resolveTileWorkspace } from './project'

export function ordinaryTabRecord(tab: TabRecord | undefined): tab is TabRecord {
  return Boolean(tab?.parentTabId && !tab.nativeRootAgentId && hlcIsZero(tab.tombstoneAt))
}

/**
 * Whether `tab` is an ordinary live tab that may own child tabs.
 * Viewers (FILE, IMAGE, ARTIFACT) can be explicit children of an AGENT or
 * TERMINAL tab, never parents themselves.
 */
export function canParentTabRecord(tab: TabRecord | undefined): tab is TabRecord {
  return ordinaryTabRecord(tab) && (tab.tabType === TabType.AGENT || tab.tabType === TabType.TERMINAL)
}

export function canNotifyOnTabCompletion(state: UserCrdtState | null | undefined, agentId: string): boolean {
  if (!state)
    return false
  const tab = state.tabs[agentId]
  return ordinaryTabRecord(tab) && tab.parentTabId?.value === '' && isPlacedTile(state, tab.tileId?.value ?? '')
}

/**
 * The workspace that the live node chain of `tileId` claims, whether or not that workspace still exists. The Hub's
 * close proof compares this value, so a proof target carries it. An empty string means that the chain is dead.
 */
export function tabWorkspaceClaims(state: Pick<UserCrdtState, 'workspaces' | 'floatingWindows' | 'nodes'>): (tileId: string) => string {
  const fullState = state as UserCrdtState
  const roots = registeredRoots(fullState)
  const byTile = new Map<string, string>()
  return (tileId) => {
    let claim = byTile.get(tileId)
    if (claim === undefined) {
      const { workspaceId, alive } = resolveTileWorkspace(fullState, tileId, roots)
      claim = alive ? workspaceId : ''
      byTile.set(tileId, claim)
    }
    return claim
  }
}

/**
 * The workspace of `tileId` when its node chain is live and that workspace still exists. The projection counts a tab
 * as placed only under both conditions, so every hierarchy question and every review row uses this answer.
 */
export function tabWorkspaces(state: Pick<UserCrdtState, 'workspaces' | 'floatingWindows' | 'nodes'>): (tileId: string) => string | undefined {
  const fullState = state as UserCrdtState
  const claimOf = tabWorkspaceClaims(fullState)
  return (tileId) => {
    const claimed = claimOf(tileId)
    return ownershipHolds(fullState, claimed, true)
      ? claimed
      : undefined
  }
}

export function canSetTabParent(state: UserCrdtState, tabId: string, parentId: string): boolean {
  return tabParentEligibility(state, tabId)(parentId)
}

export function tabParentEligibility(state: UserCrdtState, tabId: string): (parentId: string) => boolean {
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
    childWorkspace ??= workspaceOf(child.tileId?.value ?? '')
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
      if (!canParentTabRecord(parent) || workspaceOf(parent.tileId?.value ?? '') !== childWorkspace) {
        allowed = false
        break
      }
      ancestor = parent.parentTabId?.value ?? ''
    }
    for (const id of path)
      results.set(id, allowed)
    return allowed
  }
}

export function clearSeparatedParents(ctx: OpBuilderCtx, state: UserCrdtState, workspaceAfterMove: ReadonlyMap<string, string>) {
  const workspaceOf = tabWorkspaces(state)
  const destination = (tab: TabRecord) => workspaceAfterMove.get(tab.tabId) ?? workspaceOf(tab.tileId?.value ?? '')
  return Object.values(state.tabs).flatMap((child) => {
    const parent = state.tabs[child.parentTabId?.value ?? '']
    return ordinaryTabRecord(child) && ordinaryTabRecord(parent) && destination(child) !== destination(parent)
      ? [
          setTabParent(ctx, child.tabType, child.tabId, ''),
        ]
      : []
  })
}

export function directOrdinaryChildren(state: UserCrdtState, parentId: string): TabRecord[] {
  return Object.values(state.tabs).filter(tab => ordinaryTabRecord(tab) && tab.parentTabId?.value === parentId)
}

export interface TabCloseTopology {
  ordinary: TabRecord[]
  native: TabRecord[]
  plans: TabClosePlan[]
}

export function planTabClose(state: UserCrdtState, selectedIds: readonly string[], includeNativeViews: boolean): TabCloseTopology {
  const claimOf = tabWorkspaceClaims(state)
  const selected = new Set(selectedIds)
  const groups = new Map<string, TabRecord[]>()
  for (const tab of Object.values(state.tabs)) {
    if (!ordinaryTabRecord(tab))
      continue
    const parent = tab.parentTabId?.value
    if (!parent)
      continue
    const children = groups.get(parent)
    if (children)
      children.push(tab)
    else
      groups.set(parent, [tab])
  }
  const covered = new Set<string>()
  const ancestorBlocked = new Map<string, boolean>()
  const hasSelectedAncestor = (id: string) => {
    const path: string[] = []
    const seen = new Set([id])
    let current = state.tabs[id]?.parentTabId?.value ?? ''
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
      current = state.tabs[current]?.parentTabId?.value ?? ''
    }
    for (const tabId of path)
      ancestorBlocked.set(tabId, blocked)
    ancestorBlocked.set(id, blocked)
    return blocked
  }
  const specifiedNative = new Set<string>()
  const ordinary: TabRecord[] = []
  const plans: TabCloseTopology['plans'] = []
  for (const id of selectedIds) {
    const record = state.tabs[id]
    if (!record || !hlcIsZero(record.tombstoneAt))
      continue
    if (!ordinaryTabRecord(record)) {
      specifiedNative.add(id)
      continue
    }
    if (hasSelectedAncestor(id) || covered.has(id))
      continue
    const queue = [record]
    const targets: MessageInitShape<typeof TabCloseTargetSchema>[] = []
    for (let i = 0; i < queue.length; i++) {
      const tab = queue[i]!
      if (covered.has(tab.tabId))
        continue
      covered.add(tab.tabId)
      ordinary.push(tab)
      targets.push({
        tab: { tabType: tab.tabType, tabId: tab.tabId },
        parentTabId: tab.parentTabId?.value ?? '',
        parentHlc: tab.parentTabId?.hlc,
        workerId: tab.workerId?.value ?? '',
        workspaceId: claimOf(tab.tileId?.value ?? ''),
      })
      queue.push(...(groups.get(tab.tabId) ?? []))
    }
    const [root, ...descendants] = targets
    if (root)
      plans.push(create(TabClosePlanSchema, { root, descendants }))
  }
  const native = Object.values(state.tabs).filter(tab =>
    hlcIsZero(tab.tombstoneAt) && (specifiedNative.has(tab.tabId)
      || (includeNativeViews && covered.has(tab.nativeRootAgentId?.value ?? ''))),
  )
  return { ordinary, native, plans }
}

export function guardedTabCloseBatch(
  ctx: OpBuilderCtx,
  topology: TabCloseTopology,
  layoutOps: ReturnType<typeof tombstoneTab>[],
  structures: MessageInitShape<typeof StructuralTabClosePlanSchema>[] = [],
) {
  const closedTabs = [
    ...topology.ordinary,
    ...topology.native,
  ]
  const closedIds = new Set(closedTabs.map(tab => tab.tabId))
  const ops = closedTabs.map(tab => tombstoneTab(ctx, tab.tabType, tab.tabId))
  // Inverse splits migrate the sibling tile's tabs. The expanded close set
  // can include some of those tabs, and only surviving tabs need new placement.
  ops.push(...layoutOps.filter(({ body }) => {
    if (body.case === 'tombstoneTab')
      return false
    return body.case !== 'setTabRegister' || !closedIds.has(body.value.tab?.tabId ?? '')
  }))
  const batch = newBatch(ops)
  batch.tabClosePlans = topology.plans
  batch.structuralTabClosePlans = structures.map(structure => create(StructuralTabClosePlanSchema, structure))
  return batch
}
