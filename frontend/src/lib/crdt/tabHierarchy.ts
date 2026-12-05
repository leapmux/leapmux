import type { MessageInitShape } from '@bufbuild/protobuf'
import type { OpBuilderCtx } from './bridge'
import type { TabRecord, UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { TabClosePlan, TabCloseTargetSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { create } from '@bufbuild/protobuf'
import { StructuralTabClosePlanSchema, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { hlcIsZero } from './hlc'
import { newBatch, setTabParent, tombstoneTab } from './ops'
import { isPlacedTile } from './project'

export function ordinaryTabRecord(tab: TabRecord | undefined): tab is TabRecord {
  return Boolean(tab?.parentTabId && !tab.nativeRootAgentId && hlcIsZero(tab.tombstoneAt))
}

export function canNotifyOnTabCompletion(state: UserCrdtState | null | undefined, agentId: string): boolean {
  if (!state)
    return false
  const tab = state.tabs[agentId]
  return ordinaryTabRecord(tab) && tab.parentTabId?.value === '' && isPlacedTile(state, tab.tileId?.value ?? '')
}

export function tabWorkspaces(state: Pick<UserCrdtState, 'workspaces' | 'floatingWindows' | 'nodes'>): (tileId: string) => string | undefined {
  const rootWorkspace = new Map<string, string>()
  for (const ws of Object.values(state.workspaces))
    rootWorkspace.set(ws.rootNodeId, ws.workspaceId)
  for (const window of Object.values(state.floatingWindows)) {
    if (hlcIsZero(window.tombstoneAt) && window.workspaceId?.value)
      rootWorkspace.set(window.rootNodeId, window.workspaceId.value)
  }
  const byTile = new Map<string, string | undefined>()
  return (tileId) => {
    const trail: string[] = []
    const seen = new Set<string>()
    let current = tileId
    while (current && !byTile.has(current) && !rootWorkspace.has(current) && !seen.has(current)) {
      const node = state.nodes[current]
      if (!node || !hlcIsZero(node.tombstoneAt))
        break
      seen.add(current)
      trail.push(current)
      current = node.parentId
    }
    const workspace = rootWorkspace.get(current) ?? byTile.get(current)
    for (const visited of trail)
      byTile.set(visited, workspace)
    return workspace
  }
}

export function canSetTabParent(state: UserCrdtState, tabId: string, parentId: string): boolean {
  const child = state.tabs[tabId]
  if (!ordinaryTabRecord(child))
    return false
  if (parentId === '')
    return true
  const workspaceOf = tabWorkspaces(state)
  const childWorkspace = workspaceOf(child.tileId?.value ?? '')
  if (!childWorkspace)
    return false
  let ancestor = parentId
  const seen = new Set([tabId])
  while (ancestor) {
    if (seen.has(ancestor))
      return false
    seen.add(ancestor)
    const parent = state.tabs[ancestor]
    if (!ordinaryTabRecord(parent) || workspaceOf(parent.tileId?.value ?? '') !== childWorkspace)
      return false
    ancestor = parent.parentTabId?.value ?? ''
  }
  return true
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
  const workspaceOf = tabWorkspaces(state)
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
    let ancestor = record.parentTabId?.value ?? ''
    const seen = new Set([id])
    while (ancestor && !selected.has(ancestor) && !seen.has(ancestor)) {
      seen.add(ancestor)
      ancestor = state.tabs[ancestor]?.parentTabId?.value ?? ''
    }
    if (ancestor || covered.has(id))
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
        workspaceId: workspaceOf(tab.tileId?.value ?? '') ?? '',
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
