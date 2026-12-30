import type { LayoutState, LayoutTab } from './state'
import type { LayoutRecords, LayoutSync } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { fromBinary, toBinary } from '@bufbuild/protobuf'
import { DEFAULT_MAX_MESSAGE_SIZE } from '~/generated/contracts/wire'
import { ContentCompression } from '~/generated/proto/leapmux/v1/agent_pb'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabArtifactViewMode, TabAttentionMode, TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { LayoutRecordsSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { isValidRank } from '~/lib/lexorank'
import { decompressZstdFrame } from '~/lib/zstd'
import { canParentTab, isOrdinaryTab, MAX_GRID_DIMENSION, parseGridCellPosition, validFloatingGeometry, validRatios } from './reducer'
import { emptyLayoutState, floatingWindowFromProto, locationKey, nodeFromProto, tabFromProto, workspaceFromProto } from './state'

export interface LayoutBaseline {
  id: string
  state: LayoutState
}

function check(condition: unknown): asserts condition {
  if (!condition)
    throw new Error('Invalid layout update')
}

const snapshotId = /^[a-zA-Z0-9]{48}$/u
const portableId = /^[a-zA-Z0-9_-]{1,128}$/u
const deviceId = /^(?:con|prn|aux|nul|com[0-9]|lpt[0-9])$/iu

function validId(id: string) {
  return id !== '' && !id.includes('\0')
}

function validTabId(id: string) {
  return portableId.test(id) && !deviceId.test(id)
}

export async function decodeLayoutRecords(sync: LayoutSync): Promise<LayoutRecords> {
  if (sync.body.case === 'records') {
    check(toBinary(LayoutRecordsSchema, sync.body.value).length <= DEFAULT_MAX_MESSAGE_SIZE)
    return sync.body.value
  }
  check(sync.body.case === 'compressedRecords')
  const { compression, data } = sync.body.value
  switch (compression) {
    case ContentCompression.ZSTD:
      return fromBinary(LayoutRecordsSchema, decompressZstdFrame(data, DEFAULT_MAX_MESSAGE_SIZE))
    default:
      throw new Error('Unsupported layout compression')
  }
}

function updateRecords<T>(prior: Readonly<Record<string, T>>, removed: string[], updates: T[], key: (item: T) => string) {
  if (!removed.length && !updates.length)
    return prior
  const result: Record<string, T> = Object.assign(Object.create(null), prior)
  const changed = new Set<string>()
  for (const id of removed) {
    check(Object.hasOwn(result, id))
    changed.add(id)
    delete result[id]
  }
  for (const item of updates) {
    const id = key(item)
    check(validId(id) && !changed.has(id))
    result[id] = item
    changed.add(id)
  }
  return result
}

function retainedRankBytes(prior: LayoutState['tabs'], records: LayoutRecords): number {
  const changed = new Set(records.removedTabIds)
  for (const group of records.groups) {
    for (const row of group.tabs) {
      if (row.tab)
        changed.add(row.tab.tabId)
    }
  }
  let retained = 0
  for (const tab of Object.values(prior)) {
    if (!changed.has(tab.tabId))
      retained += tab.position.length
  }
  return retained
}

function expandTabs(records: LayoutRecords, remaining: number) {
  const tabs: LayoutTab[] = []
  for (const group of records.groups) {
    check(validId(group.workspaceId) && validId(group.tileId))
    check(group.tabs.length > 0 && group.tabs.length <= remaining && group.tabs.length === group.sharedPrefixLengths.length)
    let previous = ''
    for (const [index, row] of group.tabs.entries()) {
      const prefix = group.sharedPrefixLengths[index]!
      check(!row.workspaceId && !row.tileId && !row.workerId)
      check(Number.isInteger(prefix) && prefix >= 0 && prefix <= previous.length)
      remaining -= prefix + row.position.length
      check(remaining >= 0)
      const position = previous.slice(0, prefix) + row.position
      check(isValidRank(position))
      previous = position
      check(row.tab && validTabId(row.tab.tabId) && row.tab.tabType > TabType.UNSPECIFIED && row.tab.tabType in TabType)
      check(!row.parentTabId || validTabId(row.parentTabId))
      check(!row.nativeRootAgentId || validTabId(row.nativeRootAgentId))
      check(row.displayMode === undefined || row.displayMode in TabDisplayMode)
      check(row.fileViewMode === undefined || row.fileViewMode in TabFileViewMode)
      check(row.fileDiffBase === undefined || row.fileDiffBase in TabFileDiffBase)
      check(row.artifactViewMode === undefined || row.artifactViewMode in TabArtifactViewMode)
      check(row.attentionMode in TabAttentionMode)
      const tab = tabFromProto({ ...row, workspaceId: group.workspaceId, tileId: group.tileId, workerId: group.workerId, position })
      check(tab)
      tabs.push(tab)
    }
  }
  return tabs
}

function validateLayout(state: LayoutState) {
  const roots = new Map<string, string>()
  function root(id: string, workspace: string) {
    check(!roots.has(id) && state.nodes[id]?.workspaceId === workspace && !state.nodes[id]?.parentId)
    roots.set(id, workspace)
  }
  for (const ws of Object.values(state.workspaces)) {
    root(ws.rootNodeId, ws.workspaceId)
    check(ws.locationsArranged || ws.locationRanks.length === 0)
    const locations = new Set<string>()
    for (const rank of ws.locationRanks) {
      check(validId(rank.workerId) && rank.locationId.length === 32)
      const key = locationKey(rank.locationId)
      check(!locations.has(key))
      locations.add(key)
    }
    const pins = new Set<string>()
    for (const pin of ws.pins) {
      check(validId(pin.pinId) && validId(pin.workerId) && !pins.has(pin.pinId))
      pins.add(pin.pinId)
    }
  }
  for (const win of Object.values(state.floatingWindows)) {
    check(validFloatingGeometry(win.x, win.y, win.width, win.height, win.opacity))
    root(win.rootNodeId, win.workspaceId)
  }
  const seen = new Set(roots.keys())
  const occupiedGridCells = new Map<string, Set<number>>()
  for (const node of Object.values(state.nodes)) {
    check(Object.hasOwn(state.workspaces, node.workspaceId))
    check(node.kind > NodeKind.UNSPECIFIED && node.kind in NodeKind)
    if (node.kind === NodeKind.SPLIT)
      check((node.direction === SplitDirection.HORIZONTAL || node.direction === SplitDirection.VERTICAL) && validRatios(node.ratios))
    if (node.kind === NodeKind.GRID) {
      check(node.gridRows > 0 && node.gridRows <= MAX_GRID_DIMENSION && node.gridCols > 0 && node.gridCols <= MAX_GRID_DIMENSION)
      check(validRatios(node.rowRatios, node.gridRows) && validRatios(node.colRatios, node.gridCols))
    }
    const chain = new Set<string>()
    let current = node
    while (!seen.has(current.nodeId)) {
      check(!chain.has(current.nodeId))
      chain.add(current.nodeId)
      const parent = state.nodes[current.parentId]
      check(parent && parent.workspaceId === node.workspaceId && parent.kind !== NodeKind.LEAF)
      if (parent.kind === NodeKind.GRID) {
        const cell = parseGridCellPosition(current.position, parent.gridRows, parent.gridCols)
        check(cell !== null)
        let occupied = occupiedGridCells.get(parent.nodeId)
        if (!occupied) {
          occupied = new Set()
          occupiedGridCells.set(parent.nodeId, occupied)
        }
        check(!occupied.has(cell))
        occupied.add(cell)
      }
      current = parent
    }
    for (const id of chain)
      seen.add(id)
  }
  const checkedParents = new Set<string>()
  for (const tab of Object.values(state.tabs)) {
    check(Object.hasOwn(state.workspaces, tab.workspaceId))
    // The projection can retain a temporarily unresolved placement. A known
    // destination must belong to the same workspace.
    const tile = state.nodes[tab.tileId]
    check(!tile || (tile.workspaceId === tab.workspaceId && tile.kind === NodeKind.LEAF))
    if (tab.nativeRootAgentId) {
      check(tab.tabType === TabType.AGENT && !tab.parentTabId && tab.nativeRootAgentId !== tab.tabId && validId(tab.workerId))
      // A filtered layout can omit the root or place it in a different workspace.
      const nativeRoot = state.tabs[tab.nativeRootAgentId]
      check(!nativeRoot || (isOrdinaryTab(nativeRoot) && nativeRoot.tabType === TabType.AGENT && nativeRoot.workerId === tab.workerId))
      continue
    }
    if (!tab.parentTabId || checkedParents.has(tab.tabId))
      continue
    const chain = new Set<string>()
    let current = tab
    while (current.parentTabId && !checkedParents.has(current.tabId)) {
      check(!chain.has(current.tabId))
      chain.add(current.tabId)
      const parent = state.tabs[current.parentTabId]
      // Preserve unresolved parent links for projection.
      if (!parent)
        break
      check(canParentTab(parent) && parent.workspaceId === tab.workspaceId)
      current = parent
    }
    for (const id of chain)
      checkedParents.add(id)
  }
}

export function sameLayoutGraph(a: LayoutState | undefined, b: LayoutState) {
  return a !== undefined && a.tabs === b.tabs && a.nodes === b.nodes
    && a.workspaces === b.workspaces && a.floatingWindows === b.floatingWindows
}

/** Construct and validate the full graph before publishing a single record. */
export function applyLayoutRecords(sync: LayoutSync, records: LayoutRecords, userId: string, baseline?: LayoutBaseline): LayoutBaseline {
  check(userId && sync.userId === userId && snapshotId.test(sync.snapshotId))
  if (sync.baseId) {
    check(snapshotId.test(sync.baseId) && baseline?.id === sync.baseId && sync.snapshotId !== sync.baseId)
    check(baseline.state.userId === userId && sync.rev >= baseline.state.rev)
  }
  const prior = sync.baseId ? baseline!.state : emptyLayoutState(userId)
  const retained = sync.baseId && records.groups.length ? retainedRankBytes(prior.tabs, records) : 0
  const state: LayoutState = {
    userId,
    rev: sync.rev,
    workspaces: updateRecords(prior.workspaces, records.removedWorkspaceIds, records.workspaces.map(workspaceFromProto), w => w.workspaceId),
    nodes: updateRecords(prior.nodes, records.removedNodeIds, records.nodes.map(nodeFromProto), n => n.nodeId),
    floatingWindows: updateRecords(prior.floatingWindows, records.removedWindowIds, records.floatingWindows.map(floatingWindowFromProto), w => w.windowId),
    tabs: updateRecords(prior.tabs, records.removedTabIds, expandTabs(records, DEFAULT_MAX_MESSAGE_SIZE - retained), t => t.tabId),
  }
  if (!sync.baseId || !sameLayoutGraph(prior, state))
    validateLayout(state)
  return { id: sync.snapshotId, state }
}
