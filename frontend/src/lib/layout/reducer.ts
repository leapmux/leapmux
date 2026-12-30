import type { LayoutFloatingWindow, LayoutLocation, LayoutNode, LayoutState, LayoutTab } from './state'
import type { TabIdent } from '~/generated/proto/leapmux/v1/common_pb'
import type {
  AddCheckoutPinCommand,
  AddFloatingWindowCommand,
  CloseFloatingWindowCommand,
  CloseTabsCommand,
  CloseTileCommand,
  LayoutCommand,
  LayoutEffects,
  MakeGridCommand,
  MoveLocationCommand,
  MoveTabCommand,
  MoveTabsAndCloseCommand,
  RemoveCheckoutPinCommand,
  ReorderTabsCommand,
  ReplaceGridWithLeafCommand,
  RewriteWorkspaceLayoutCommand,
  SetLocationOrderCommand,
  SetTabAttentionModeCommand,
  SetTabParentCommand,
  SetTabPinnedCommand,
  SetTabPresentationCommand,
  SidebarTabRef,
  SplitTileCommand,
  SwapTilesCommand,
  UpdateFloatingWindowCommand,
  UpdateGridRatiosCommand,
  UpdateSplitRatiosCommand,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { create, equals } from '@bufbuild/protobuf'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { CloseFloatingWindowCommandSchema, CloseTileCommandSchema, LayoutEffectsSchema, NodeKind, ReplaceGridWithLeafCommandSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import {
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
  TabInsertion,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { insertAt, isValidRank } from '~/lib/lexorank'
import { cmpStr } from '~/lib/sync/id'
import { locationKey } from './state'

export const MAX_GRID_DIMENSION = 20
const RATIO_TOLERANCE = 1e-9

export function equalRatios(n: number): number[] {
  if (n <= 0)
    return []
  const r = 1.0 / n
  return Array.from<number>({ length: n }).fill(r)
}

export function validRatios(values: readonly number[], expectedLen = 0): boolean {
  if (values.length === 0)
    return false
  if (expectedLen > 0 && values.length !== expectedLen)
    return false
  let sum = 0
  for (const v of values) {
    if (!Number.isFinite(v) || v < 0)
      return false
    sum += v
  }
  return Math.abs(sum - 1.0) < RATIO_TOLERANCE
}

export function validFloatingGeometry(
  x: number,
  y: number,
  width: number,
  height: number,
  opacity: number,
): boolean {
  return Number.isFinite(x)
    && Number.isFinite(y)
    && Number.isFinite(width) && width > 0
    && Number.isFinite(height) && height > 0
    && Number.isFinite(opacity) && opacity >= 0 && opacity <= 1
}

export function parseGridCellPosition(pos: string, rows: number, cols: number): number | null {
  if (rows <= 0 || cols <= 0 || rows > MAX_GRID_DIMENSION || cols > MAX_GRID_DIMENSION)
    return null
  const comma = pos.indexOf(',')
  if (comma <= 0 || comma === pos.length - 1)
    return null
  const row = parseCanonicalGridCoord(pos.slice(0, comma))
  const col = parseCanonicalGridCoord(pos.slice(comma + 1))
  if (row === null || col === null || row >= rows || col >= cols)
    return null
  return row * cols + col
}

function parseCanonicalGridCoord(s: string): number | null {
  if (s.length === 0)
    return null
  if (s.length > 1 && s[0] === '0')
    return null
  let v = 0
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i) - 48
    if (c < 0 || c > 9)
      return null
    v = v * 10 + c
    if (v > MAX_GRID_DIMENSION)
      return null
  }
  return v
}

export function isOrdinaryTab(tab: LayoutTab | undefined): tab is LayoutTab {
  return tab !== undefined && tab.nativeRootAgentId === ''
}

export function canParentTabType(tabType: TabType): boolean {
  return tabType === TabType.AGENT || tabType === TabType.TERMINAL
}

export function canParentTab(tab: LayoutTab | undefined): tab is LayoutTab {
  return isOrdinaryTab(tab) && canParentTabType(tab.tabType)
}

export function buildChildrenIndex(nodes: Readonly<Record<string, LayoutNode>>): Map<string, string[]> {
  const children = new Map<string, string[]>()
  for (const n of Object.values(nodes)) {
    if (!n.parentId)
      continue
    const list = children.get(n.parentId)
    if (list)
      list.push(n.nodeId)
    else
      children.set(n.parentId, [n.nodeId])
  }
  return children
}

export function collectSubtree(children: ReadonlyMap<string, readonly string[]>, rootId: string): Set<string> {
  const subtree = new Set<string>([rootId])
  const queue = [rootId]
  for (let i = 0; i < queue.length; i++) {
    const cur = queue[i]!
    for (const child of children.get(cur) ?? []) {
      if (subtree.has(child))
        continue
      subtree.add(child)
      queue.push(child)
    }
  }
  return subtree
}

export function isAncestor(
  nodes: Readonly<Record<string, LayoutNode>>,
  ancestorId: string,
  nodeId: string,
): boolean {
  const seen = new Set<string>()
  let cur = nodeId
  while (cur) {
    if (cur === ancestorId)
      return true
    if (seen.has(cur))
      return false
    seen.add(cur)
    const n = nodes[cur]
    if (!n)
      return false
    cur = n.parentId
  }
  return false
}

export function subtreeHasOtherLive(
  children: ReadonlyMap<string, readonly string[]>,
  tabs: Readonly<Record<string, LayoutTab>>,
  rootId: string,
): boolean {
  const subtree = collectSubtree(children, rootId)
  if (subtree.size > 1)
    return true
  for (const t of Object.values(tabs)) {
    if (subtree.has(t.tileId))
      return true
  }
  return false
}

export interface InverseSplitCollapse {
  readonly siblingId: string
  readonly destId: string
  readonly intermediates: readonly string[]
}

/**
 * Mirrors `backend/internal/hub/layout/validate.go:findInverseSplitCollapse`:
 * closing one child of a 2-child SPLIT whose surviving sibling is a LEAF
 * collapses the SPLIT (and any single-child ancestor SPLIT chain) back into a LEAF.
 */
export function findInverseSplitCollapse(
  nodes: Readonly<Record<string, LayoutNode>>,
  children: ReadonlyMap<string, readonly string[]>,
  tileId: string,
): InverseSplitCollapse | null {
  const closing = nodes[tileId]
  if (!closing || !closing.parentId)
    return null
  const parent = nodes[closing.parentId]
  if (!parent || parent.kind !== NodeKind.SPLIT)
    return null
  const liveChildren = children.get(closing.parentId) ?? []
  if (liveChildren.length !== 2)
    return null
  let siblingId = ''
  for (const cid of liveChildren) {
    if (cid !== tileId)
      siblingId = cid
  }
  if (!siblingId)
    return null
  const sibling = nodes[siblingId]
  if (!sibling || sibling.kind !== NodeKind.LEAF)
    return null

  let destId = closing.parentId
  const intermediates: string[] = []
  let cur = parent
  while (cur.parentId) {
    const up = nodes[cur.parentId]
    if (!up || up.kind !== NodeKind.SPLIT)
      break
    const upChildren = children.get(cur.parentId) ?? []
    if (upChildren.length !== 1 || upChildren[0] !== destId)
      break
    intermediates.push(destId)
    destId = cur.parentId
    cur = up
  }

  return { siblingId, destId, intermediates }
}

function validLayoutId(id: string) {
  return !!id && !id.includes('\0')
}

function migrateTabsOntoTile(tabs: Record<string, LayoutTab>, workspaceId: string, tileId: string, moving: readonly LayoutTab[]) {
  for (const row of moving)
    tabs[row.tabId] = { ...row, workspaceId, tileId }
}

function compareRank(a: LayoutTab, b: LayoutTab) {
  return cmpStr(a.position, b.position) || cmpStr(a.tabId, b.tabId)
}

function placeTab(state: LayoutState, row: LayoutTab, insertion: TabInsertion, relativeId = ''): Record<string, LayoutTab> | undefined {
  const moving = state.tabs[row.tabId]!
  if (insertion === TabInsertion.UNSPECIFIED) {
    if (relativeId)
      return undefined
    if (row.workspaceId === moving.workspaceId)
      return { ...state.tabs, [row.tabId]: row }
    insertion = TabInsertion.LAST
  }
  const others = Object.values(state.tabs).filter(t => t.workspaceId === row.workspaceId && t.tabId !== row.tabId)
  const peers = others.filter(t => t.pinned === row.pinned).sort(compareRank)
  let index: number
  if (insertion === TabInsertion.FIRST || insertion === TabInsertion.LAST) {
    if (relativeId)
      return undefined
    index = insertion === TabInsertion.FIRST ? 0 : peers.length
  }
  else if (insertion === TabInsertion.BEFORE || insertion === TabInsertion.AFTER) {
    const ref = state.tabs[relativeId]
    if (!ref || ref.workspaceId !== row.workspaceId || ref.tabId === row.tabId)
      return undefined
    const after = insertion === TabInsertion.AFTER
    if (ref.pinned === row.pinned) {
      const anchor = peers.indexOf(ref)
      if (anchor < 0)
        return undefined
      index = anchor + Number(after)
    }
    else {
      const opposite = others.filter(t => t.pinned !== row.pinned).sort(compareRank)
      if (after === row.pinned || opposite.at(after ? -1 : 0) !== ref)
        return undefined
      index = row.pinned ? peers.length : 0
    }
  }
  else {
    return undefined
  }
  const tabs = { ...state.tabs, [row.tabId]: row }
  if (moving.workspaceId === row.workspaceId && moving.pinned === row.pinned
    && (!index || compareRank(peers[index - 1]!, moving) < 0)
    && (index === peers.length || compareRank(moving, peers[index]!) < 0)) {
    return tabs
  }
  const { rank, respaced } = insertAt(peers.map(t => t.position), index)
  tabs[row.tabId] = { ...row, position: rank }
  for (const [i, position] of respaced.entries()) {
    const peer = peers[i]!
    if (peer.position !== position)
      tabs[peer.tabId] = { ...peer, position }
  }
  return tabs
}

function attentionModeAfterDetach(mode: TabAttentionMode): TabAttentionMode {
  return mode === TabAttentionMode.DELEGATED
    ? TabAttentionMode.NORMAL
    : mode
}

/**
 * Returns the pinned tabs that a close of `closedIds` would remove: a closed tab
 * itself, or a native view of a closed agent, which the Worker retires with its
 * root agent, also on another tile or in another workspace.
 */
export function pinnedCloseBlockers(state: LayoutState, closedIds: ReadonlySet<string>): LayoutTab[] {
  return Object.values(state.tabs).filter(t =>
    t.pinned && (closedIds.has(t.tabId) || (t.nativeRootAgentId !== '' && closedIds.has(t.nativeRootAgentId))))
}
function applyTabCloseMutations(
  tabs: Record<string, LayoutTab>,
  closedIds: ReadonlySet<string>,
  reparents: readonly SetTabParentCommand[],
): boolean {
  for (const rp of reparents) {
    const cid = rp.tab?.tabId ?? ''
    if (!cid || rp.expectedParent || closedIds.has(cid))
      return false
    const child = tabs[cid]
    if (!isOrdinaryTab(child))
      return false
    const newParentId = rp.parentTabId
    if (newParentId) {
      if (newParentId === cid || closedIds.has(newParentId))
        return false
      const parent = tabs[newParentId]
      if (!canParentTab(parent) || parent.workspaceId !== child.workspaceId)
        return false
    }
  }
  for (const rp of reparents) {
    const cid = rp.tab!.tabId
    const child = tabs[cid]!
    tabs[cid] = {
      ...child,
      parentTabId: rp.parentTabId,
      parentRev: child.parentRev + 1n,
      attentionMode: rp.parentTabId
        ? child.attentionMode
        : attentionModeAfterDetach(child.attentionMode),
    }
  }
  for (const tid of closedIds) {
    delete tabs[tid]
  }
  return true
}

/**
 * Pure deterministic reducer mirroring the Hub commands in
 * `backend/internal/hub/layout/commands.go`.
 *
 * When a target entity (`node_id`, `window_id`, `tab_id`, or `workspace_id`) is
 * absent from `state`, returns `state` unchanged as a clean no-op and never
 * resurrects deleted entities.
 */
export function applyLayoutCommand(state: LayoutState, cmd: LayoutCommand): LayoutState
export function applyLayoutCommand(state: LayoutState | null, cmd: LayoutCommand): LayoutState | null
export function applyLayoutCommand(state: LayoutState | null, cmd: LayoutCommand): LayoutState | null {
  if (!state)
    return null
  switch (cmd.kind.case) {
    case 'splitTile':
      return reduceSplitTile(state, cmd.kind.value)
    case 'makeGrid':
      return reduceMakeGrid(state, cmd.kind.value)
    case 'closeTile':
      return reduceCloseTile(state, cmd.kind.value)
    case 'updateSplitRatios':
      return reduceUpdateSplitRatios(state, cmd.kind.value)
    case 'updateGridRatios':
      return reduceUpdateGridRatios(state, cmd.kind.value)
    case 'replaceGridWithLeaf':
      return reduceReplaceGridWithLeaf(state, cmd.kind.value)
    case 'rewriteWorkspaceLayout':
      return reduceRewriteWorkspaceLayout(state, cmd.kind.value)
    case 'addFloatingWindow':
      return reduceAddFloatingWindow(state, cmd.kind.value)
    case 'updateFloatingWindow':
      return reduceUpdateFloatingWindow(state, cmd.kind.value)
    case 'closeFloatingWindow':
      return reduceCloseFloatingWindow(state, cmd.kind.value)
    case 'moveTab':
      return reduceMoveTab(state, cmd.kind.value)
    case 'moveLocation':
      return reduceMoveLocation(state, cmd.kind.value)
    case 'setLocationOrder':
      return reduceSetLocationOrder(state, cmd.kind.value)
    case 'moveTabsAndClose':
      return reduceMoveTabsAndClose(state, cmd.kind.value)
    case 'reorderTabs':
      return reduceReorderTabs(state, cmd.kind.value)
    case 'setTabParent':
      return reduceSetTabParent(state, cmd.kind.value)
    case 'setTabPresentation':
      return reduceSetTabPresentation(state, cmd.kind.value)
    case 'setTabAttentionMode':
      return reduceSetTabAttentionMode(state, cmd.kind.value)
    case 'setTabPinned':
      return reduceSetTabPinned(state, cmd.kind.value)
    case 'closeTabs':
      return reduceCloseTabs(state, cmd.kind.value)
    case 'addCheckoutPin':
      return reduceAddCheckoutPin(state, cmd.kind.value)
    case 'removeCheckoutPin':
      return reduceRemoveCheckoutPin(state, cmd.kind.value)
    case 'swapTiles':
      return reduceSwapTiles(state, cmd.kind.value)
    default:
      return state
  }
}

function reduceSplitTile(state: LayoutState, cmd: SplitTileCommand): LayoutState {
  const { tileId, childAId, childBId, direction } = cmd
  if (!tileId || !validLayoutId(childAId) || !validLayoutId(childBId) || childAId === childBId || childAId === tileId || childBId === tileId)
    return state
  if (direction !== SplitDirection.HORIZONTAL && direction !== SplitDirection.VERTICAL)
    return state
  const ratios = cmd.ratios.length === 0
    ? equalRatios(2)
    : [...cmd.ratios]
  if (!validRatios(ratios, 2))
    return state

  const tile = state.nodes[tileId]
  if (!tile || tile.kind !== NodeKind.LEAF || !state.workspaces[tile.workspaceId])
    return state
  if (state.nodes[childAId] || state.nodes[childBId])
    return state

  const nodes: Record<string, LayoutNode> = {
    ...state.nodes,
    [childAId]: {
      nodeId: childAId,
      workspaceId: tile.workspaceId,
      kind: NodeKind.LEAF,
      parentId: tileId,
      position: 'a',
      direction: SplitDirection.UNSPECIFIED,
      ratios: [],
      gridRows: 0,
      gridCols: 0,
      rowRatios: [],
      colRatios: [],
    },
    [childBId]: {
      nodeId: childBId,
      workspaceId: tile.workspaceId,
      kind: NodeKind.LEAF,
      parentId: tileId,
      position: 'b',
      direction: SplitDirection.UNSPECIFIED,
      ratios: [],
      gridRows: 0,
      gridCols: 0,
      rowRatios: [],
      colRatios: [],
    },
    [tileId]: {
      ...tile,
      kind: NodeKind.SPLIT,
      direction,
      ratios,
      gridRows: 0,
      gridCols: 0,
      rowRatios: [],
      colRatios: [],
    },
  }

  let tabsChanged = false
  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  for (const t of Object.values(state.tabs)) {
    if (t.tileId === tileId) {
      tabs[t.tabId] = { ...t, workspaceId: tile.workspaceId, tileId: childAId }
      tabsChanged = true
    }
  }

  return {
    ...state,
    nodes,
    tabs: tabsChanged ? tabs : state.tabs,
  }
}

function reduceMakeGrid(state: LayoutState, cmd: MakeGridCommand): LayoutState {
  const { tileId, rows, cols, cells } = cmd
  if (!tileId || rows <= 0 || cols <= 0 || rows > MAX_GRID_DIMENSION || cols > MAX_GRID_DIMENSION)
    return state
  const rowRatios = cmd.rowRatios.length === 0
    ? equalRatios(rows)
    : [...cmd.rowRatios]
  const colRatios = cmd.colRatios.length === 0
    ? equalRatios(cols)
    : [...cmd.colRatios]
  if (!validRatios(rowRatios, rows) || !validRatios(colRatios, cols))
    return state
  const expectedCells = rows * cols
  if (cells.length !== expectedCells)
    return state

  const tile = state.nodes[tileId]
  if (!tile || tile.kind !== NodeKind.LEAF || !state.workspaces[tile.workspaceId])
    return state

  const seenIds = new Set<string>()
  const seenCoords = new Set<number>()
  let firstCellId = ''
  for (const cell of cells) {
    const cid = cell.nodeId
    if (!validLayoutId(cid) || cid === tileId || seenIds.has(cid) || state.nodes[cid])
      return state
    const idx = parseGridCellPosition(cell.position, rows, cols)
    if (idx === null || seenCoords.has(idx))
      return state
    seenIds.add(cid)
    seenCoords.add(idx)
    if (idx === 0)
      firstCellId = cid
  }
  if (!firstCellId)
    return state

  const nodes: Record<string, LayoutNode> = { ...state.nodes }
  for (const cell of cells) {
    nodes[cell.nodeId] = {
      nodeId: cell.nodeId,
      workspaceId: tile.workspaceId,
      kind: NodeKind.LEAF,
      parentId: tileId,
      position: cell.position,
      direction: SplitDirection.UNSPECIFIED,
      ratios: [],
      gridRows: 0,
      gridCols: 0,
      rowRatios: [],
      colRatios: [],
    }
  }
  nodes[tileId] = {
    ...tile,
    kind: NodeKind.GRID,
    direction: SplitDirection.UNSPECIFIED,
    ratios: [],
    gridRows: rows,
    gridCols: cols,
    rowRatios,
    colRatios,
  }

  let tabsChanged = false
  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  for (const t of Object.values(state.tabs)) {
    if (t.tileId === tileId) {
      tabs[t.tabId] = { ...t, workspaceId: tile.workspaceId, tileId: firstCellId }
      tabsChanged = true
    }
  }

  return {
    ...state,
    nodes,
    tabs: tabsChanged ? tabs : state.tabs,
  }
}

function makeLeafNode(nodeId: string, workspaceId: string, parentId = '', position = ''): LayoutNode {
  return {
    nodeId,
    workspaceId,
    kind: NodeKind.LEAF,
    parentId,
    position,
    direction: SplitDirection.UNSPECIFIED,
    ratios: [],
    gridRows: 0,
    gridCols: 0,
    rowRatios: [],
    colRatios: [],
  }
}

function collectStructuralClosedIds(
  state: LayoutState,
  physicalTabs: LayoutTab[],
  command: {
    readonly additionalCloseTabs: readonly TabIdent[]
    readonly expectedPhysicalTabs: readonly TabIdent[]
    readonly enforceExpectedPhysicalTabs: boolean
  },
): Set<string> | null {
  const { additionalCloseTabs, expectedPhysicalTabs } = command
  if (command.enforceExpectedPhysicalTabs) {
    const remaining = new Map(physicalTabs.map(tab => [tab.tabId, tab.tabType]))
    if (remaining.size !== expectedPhysicalTabs.length)
      return null
    for (const { tabId, tabType } of expectedPhysicalTabs) {
      const actual = remaining.get(tabId)
      if (actual === undefined || (tabType !== TabType.UNSPECIFIED && tabType !== actual))
        return null
      remaining.delete(tabId)
    }
  }
  const closedIds = new Set<string>()
  const physicalOrdinary = new Set<string>()
  for (const t of physicalTabs) {
    closedIds.add(t.tabId)
    if (!t.nativeRootAgentId)
      physicalOrdinary.add(t.tabId)
  }
  for (const ident of additionalCloseTabs) {
    const tid = ident.tabId
    if (!tid || !state.tabs[tid] || closedIds.has(tid))
      return null
    closedIds.add(tid)
  }
  // Structural closes may only add transitive ordinary descendants of physicalTabs.
  for (const ident of additionalCloseTabs) {
    const tid = ident.tabId
    const tab = state.tabs[tid]!
    if (tab.nativeRootAgentId)
      return null
    const seen = new Set<string>([tid])
    let cur = tab.parentTabId
    let reachedPhysical = false
    while (cur) {
      if (physicalOrdinary.has(cur)) {
        reachedPhysical = true
        break
      }
      if (seen.has(cur))
        break
      seen.add(cur)
      const parent = closedIds.has(cur)
        ? state.tabs[cur]
        : undefined
      if (!parent || parent.nativeRootAgentId)
        break
      cur = parent.parentTabId
    }
    if (!reachedPhysical)
      return null
  }
  return closedIds
}

function reduceUpdateSplitRatios(state: LayoutState, cmd: UpdateSplitRatiosCommand): LayoutState {
  const { nodeId, ratios } = cmd
  if (!nodeId || !validRatios(ratios, 0))
    return state
  const node = state.nodes[nodeId]
  if (!node || node.kind !== NodeKind.SPLIT || !state.workspaces[node.workspaceId])
    return state
  let childCount = 0
  for (const n of Object.values(state.nodes)) {
    if (n.parentId === nodeId)
      childCount++
  }
  if (childCount === 0 || !validRatios(ratios, childCount))
    return state
  return {
    ...state,
    nodes: {
      ...state.nodes,
      [nodeId]: {
        ...node,
        ratios: [...ratios],
      },
    },
  }
}

function reduceUpdateGridRatios(state: LayoutState, cmd: UpdateGridRatiosCommand): LayoutState {
  const { nodeId, rowRatios, colRatios } = cmd
  if (!nodeId || (rowRatios.length === 0 && colRatios.length === 0))
    return state
  const node = state.nodes[nodeId]
  if (!node || node.kind !== NodeKind.GRID || !state.workspaces[node.workspaceId])
    return state
  const nextRow = rowRatios.length > 0
    ? [...rowRatios]
    : node.rowRatios
  const nextCol = colRatios.length > 0
    ? [...colRatios]
    : node.colRatios
  if (rowRatios.length > 0 && !validRatios(rowRatios, node.gridRows))
    return state
  if (colRatios.length > 0 && !validRatios(colRatios, node.gridCols))
    return state
  return {
    ...state,
    nodes: {
      ...state.nodes,
      [nodeId]: { ...node, rowRatios: nextRow, colRatios: nextCol },
    },
  }
}

function reduceSwapTiles(state: LayoutState, cmd: SwapTilesCommand): LayoutState {
  const { tileAId, tileBId } = cmd
  if (!tileAId || !tileBId || tileAId === tileBId)
    return state
  const nodeA = state.nodes[tileAId]
  const nodeB = state.nodes[tileBId]
  if (!nodeA || !nodeB || nodeA.workspaceId !== nodeB.workspaceId)
    return state
  if (!state.workspaces[nodeA.workspaceId])
    return state
  if (!nodeA.parentId || !nodeB.parentId)
    return state
  if (isAncestor(state.nodes, tileAId, tileBId) || isAncestor(state.nodes, tileBId, tileAId))
    return state

  return {
    ...state,
    nodes: {
      ...state.nodes,
      [tileAId]: { ...nodeA, parentId: nodeB.parentId, position: nodeB.position },
      [tileBId]: { ...nodeB, parentId: nodeA.parentId, position: nodeA.position },
    },
  }
}

function reduceAddFloatingWindow(state: LayoutState, cmd: AddFloatingWindowCommand): LayoutState {
  const { windowId, workspaceId, rootNodeId, x, y, width, height, opacity } = cmd
  if (!validLayoutId(windowId) || !workspaceId || !validLayoutId(rootNodeId) || !validFloatingGeometry(x, y, width, height, opacity))
    return state
  if (!state.workspaces[workspaceId] || state.floatingWindows[windowId] || state.nodes[rootNodeId])
    return state

  const popOut = cmd.popOut
  const tab = popOut?.initialTab && resolveCommandTab(state, popOut.initialTab)
  if (popOut) {
    if (!tab || !popOut.initialTab?.tabType || !popOut.sourceTileId || tab.tileId !== popOut.sourceTileId || tab.workspaceId !== workspaceId)
      return state
  }
  const next: LayoutState = {
    ...state,
    tabs: tab ? { ...state.tabs, [tab.tabId]: { ...tab, tileId: rootNodeId } } : state.tabs,
    nodes: {
      ...state.nodes,
      [rootNodeId]: makeLeafNode(rootNodeId, workspaceId),
    },
    floatingWindows: {
      ...state.floatingWindows,
      [windowId]: {
        windowId,
        workspaceId,
        rootNodeId,
        x,
        y,
        width,
        height,
        opacity,
      },
    },
  }
  const parent = popOut?.cleanupMainParentSplitId
  if (!popOut || !parent)
    return next
  if (state.nodes[popOut.sourceTileId]?.parentId !== parent || state.nodes[parent]?.kind !== NodeKind.SPLIT
    || !isAncestor(state.nodes, state.workspaces[workspaceId]!.rootNodeId, popOut.sourceTileId)
    || (buildChildrenIndex(state.nodes).get(parent)?.length ?? 0) < 2) {
    return next
  }
  return reduceCloseTile(next, create(CloseTileCommandSchema, {
    tileId: popOut.sourceTileId,
    expectedWorkspaceId: workspaceId,
    enforceExpectedPhysicalTabs: true,
  }))
}

function reduceUpdateFloatingWindow(state: LayoutState, cmd: UpdateFloatingWindowCommand): LayoutState {
  const { windowId } = cmd
  if (!windowId)
    return state
  const fw = state.floatingWindows[windowId]
  if (!fw || !state.workspaces[fw.workspaceId])
    return state

  const x = cmd.x ?? fw.x
  const y = cmd.y ?? fw.y
  const width = cmd.width ?? fw.width
  const height = cmd.height ?? fw.height
  const opacity = cmd.opacity ?? fw.opacity
  if (!validFloatingGeometry(x, y, width, height, opacity))
    return state

  const targetWS = cmd.workspaceId ?? fw.workspaceId
  const movingWS = targetWS !== fw.workspaceId
  let nextNodes = state.nodes
  if (movingWS) {
    if (!state.workspaces[targetWS])
      return state
    const children = buildChildrenIndex(state.nodes)
    if (subtreeHasOtherLive(children, state.tabs, fw.rootNodeId))
      return state
    const rootNode = state.nodes[fw.rootNodeId]
    if (!rootNode)
      return state
    nextNodes = {
      ...state.nodes,
      [fw.rootNodeId]: { ...rootNode, workspaceId: targetWS },
    }
  }

  return {
    ...state,
    nodes: nextNodes,
    floatingWindows: {
      ...state.floatingWindows,
      [windowId]: {
        ...fw,
        workspaceId: targetWS,
        x,
        y,
        width,
        height,
        opacity,
      },
    },
  }
}

function reduceCloseFloatingWindow(state: LayoutState, cmd: CloseFloatingWindowCommand): LayoutState {
  const { windowId } = cmd
  if (!windowId)
    return state
  const fw = state.floatingWindows[windowId]
  if (!fw || !state.workspaces[fw.workspaceId])
    return state

  let closePayload: {
    readonly additionalCloseTabs: readonly TabIdent[]
    readonly expectedPhysicalTabs: readonly TabIdent[]
    readonly enforceExpectedPhysicalTabs: boolean
  } = {
    additionalCloseTabs: [],
    expectedPhysicalTabs: [],
    enforceExpectedPhysicalTabs: false,
  }
  let reparents: readonly SetTabParentCommand[] = []
  if (cmd.mode.case === 'emptySweep') {
    const sweep = cmd.mode.value
    if (!sweep.expectedWorkspaceId || sweep.expectedWorkspaceId !== fw.workspaceId
      || !sweep.expectedRootTileId || sweep.expectedRootTileId !== fw.rootNodeId
      || state.nodes[fw.rootNodeId]?.kind !== NodeKind.LEAF) {
      return state
    }
    closePayload = { additionalCloseTabs: [], expectedPhysicalTabs: [], enforceExpectedPhysicalTabs: true }
  }
  else if (cmd.mode.case === 'closeTabs') {
    const ct = cmd.mode.value
    if (ct.expectedWorkspaceId !== undefined && ct.expectedWorkspaceId !== fw.workspaceId)
      return state
    closePayload = ct
    reparents = ct.reparents
  }
  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, fw.rootNodeId)

  const physicalTabs: LayoutTab[] = []
  for (const t of Object.values(state.tabs)) {
    if (subtree.has(t.tileId))
      physicalTabs.push(t)
  }
  const closedIds = collectStructuralClosedIds(state, physicalTabs, closePayload)
  if (!closedIds || pinnedCloseBlockers(state, closedIds).length > 0)
    return state

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!applyTabCloseMutations(tabs, closedIds, reparents))
    return state

  const floatingWindows: Record<string, LayoutFloatingWindow> = { ...state.floatingWindows }
  delete floatingWindows[windowId]

  const nodes: Record<string, LayoutNode> = { ...state.nodes }
  for (const nid of subtree)
    delete nodes[nid]

  return {
    ...state,
    nodes,
    floatingWindows,
    tabs,
  }
}

interface StructuralCloseTabPrep {
  readonly subtreeTabs: LayoutTab[]
  readonly tabs: Record<string, LayoutTab>
}

function prepareStructuralCloseTabs(
  state: LayoutState,
  workspaceId: string,
  subtree: ReadonlySet<string>,
  migrateTo: string,
  allowSelfMigrate: boolean,
  cmd: CloseTileCommand | ReplaceGridWithLeafCommand,
): StructuralCloseTabPrep | undefined {
  const subtreeTabs: LayoutTab[] = []
  for (const t of Object.values(state.tabs)) {
    if (subtree.has(t.tileId))
      subtreeTabs.push(t)
  }

  const migrating = migrateTo !== ''
  if (migrating) {
    if (cmd.additionalCloseTabs.length > 0 || cmd.tabGuards.length > 0 || cmd.enforceExpectedPhysicalTabs || cmd.reparents.length > 0)
      return undefined
    if (!allowSelfMigrate) {
      if (subtree.has(migrateTo))
        return undefined
      const destNode = state.nodes[migrateTo]
      if (!destNode || destNode.kind !== NodeKind.LEAF || destNode.workspaceId !== workspaceId)
        return undefined
    }
  }

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!migrating) {
    const closedIds = collectStructuralClosedIds(state, subtreeTabs, cmd)
    if (!closedIds || pinnedCloseBlockers(state, closedIds).length > 0 || !applyTabCloseMutations(tabs, closedIds, cmd.reparents))
      return undefined
  }

  return { subtreeTabs, tabs }
}

function reduceCloseTile(state: LayoutState, cmd: CloseTileCommand): LayoutState {
  const { tileId, recursive } = cmd
  if (!tileId)
    return state
  const tile = state.nodes[tileId]
  if (!tile || !state.workspaces[tile.workspaceId])
    return state

  if (cmd.expectedWorkspaceId !== undefined && cmd.expectedWorkspaceId !== tile.workspaceId)
    return state
  const isRoot = tile.parentId === ''
  if (isRoot && !recursive)
    return state
  if (!isRoot && tile.kind !== NodeKind.LEAF && !recursive)
    return state
  if (!isRoot && state.nodes[tile.parentId]?.kind === NodeKind.GRID)
    return state

  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, tileId)
  const migrateTo = cmd.migrateTabsToTileId ?? ''
  const migrating = migrateTo !== ''
  const prep = prepareStructuralCloseTabs(state, tile.workspaceId, subtree, migrateTo, isRoot && recursive && migrateTo === tileId, cmd)
  if (!prep)
    return state
  const { subtreeTabs, tabs } = prep

  const nodes: Record<string, LayoutNode> = { ...state.nodes }

  const collapse = findInverseSplitCollapse(state.nodes, children, tileId)
  if (isRoot && tile.kind !== NodeKind.LEAF)
    nodes[tileId] = makeLeafNode(tileId, tile.workspaceId)
  if (collapse) {
    const dest = nodes[collapse.destId]!
    nodes[dest.nodeId] = makeLeafNode(dest.nodeId, dest.workspaceId, dest.parentId, dest.position)
    for (const row of Object.values(tabs)) {
      if (row.tileId === collapse.siblingId)
        tabs[row.tabId] = { ...row, tileId: dest.nodeId }
    }
    delete nodes[collapse.siblingId]
    for (const id of collapse.intermediates)
      delete nodes[id]
  }
  if (migrating)
    migrateTabsOntoTile(tabs, tile.workspaceId, collapse?.siblingId === migrateTo ? collapse.destId : migrateTo, subtreeTabs)
  for (const id of subtree) {
    if (!isRoot || id !== tileId)
      delete nodes[id]
  }
  return { ...state, nodes, tabs }
}

function reduceReplaceGridWithLeaf(state: LayoutState, cmd: ReplaceGridWithLeafCommand): LayoutState {
  const { gridNodeId, replacementLeafId } = cmd
  if (!gridNodeId)
    return state
  const gridNode = state.nodes[gridNodeId]
  if (!gridNode || gridNode.kind !== NodeKind.GRID || !state.workspaces[gridNode.workspaceId])
    return state

  const isRoot = gridNode.parentId === ''
  if (isRoot) {
    if (replacementLeafId !== '')
      return state
  }
  else {
    if (!validLayoutId(replacementLeafId) || state.nodes[replacementLeafId])
      return state
  }

  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, gridNodeId)
  const survivingLeafId = isRoot ? gridNodeId : replacementLeafId
  const migrateTo = cmd.migrateTabsToLeafId
  const migrating = migrateTo !== ''
  const prep = prepareStructuralCloseTabs(state, gridNode.workspaceId, subtree, migrateTo, migrateTo === survivingLeafId, cmd)
  if (!prep)
    return state
  const { subtreeTabs, tabs } = prep

  const nodes: Record<string, LayoutNode> = { ...state.nodes }
  if (isRoot) {
    nodes[gridNodeId] = makeLeafNode(gridNodeId, gridNode.workspaceId)
  }
  else {
    nodes[replacementLeafId] = makeLeafNode(replacementLeafId, gridNode.workspaceId, gridNode.parentId, gridNode.position)
  }

  if (migrating && subtreeTabs.length > 0) {
    migrateTabsOntoTile(tabs, gridNode.workspaceId, migrateTo, subtreeTabs)
  }

  for (const nid of subtree) {
    if (isRoot && nid === gridNodeId)
      continue
    delete nodes[nid]
  }

  return { ...state, nodes, tabs }
}

function reduceRewriteWorkspaceLayout(state: LayoutState, cmd: RewriteWorkspaceLayoutCommand): LayoutState {
  const { workspaceId, replaceFloatingWindows } = cmd
  const ws = state.workspaces[workspaceId]
  if (!ws)
    return state
  if (!replaceFloatingWindows && cmd.floatingWindows.length > 0)
    return state

  const existingChildren = buildChildrenIndex(state.nodes)
  const preservedNodes = new Set<string>()
  if (!replaceFloatingWindows) {
    for (const fw of Object.values(state.floatingWindows)) {
      if (fw.workspaceId !== workspaceId)
        continue
      for (const nid of collectSubtree(existingChildren, fw.rootNodeId))
        preservedNodes.add(nid)
    }
  }

  const replacedNodes = new Set<string>()
  for (const n of Object.values(state.nodes)) {
    if (n.workspaceId === workspaceId && !preservedNodes.has(n.nodeId))
      replacedNodes.add(n.nodeId)
  }

  const newNodes = new Map<string, LayoutNode>()
  for (const rec of cmd.nodes) {
    const nid = rec.nodeId
    if (!validLayoutId(nid) || (rec.workspaceId && rec.workspaceId !== workspaceId))
      return state
    if (newNodes.has(nid) || preservedNodes.has(nid))
      return state
    if (!replacedNodes.has(nid) && state.nodes[nid])
      return state

    if (rec.kind === NodeKind.SPLIT) {
      if (rec.direction !== SplitDirection.HORIZONTAL && rec.direction !== SplitDirection.VERTICAL)
        return state
      if (!validRatios(rec.ratios, 0))
        return state
    }
    else if (rec.kind === NodeKind.GRID) {
      if (rec.gridRows <= 0 || rec.gridCols <= 0 || rec.gridRows > MAX_GRID_DIMENSION || rec.gridCols > MAX_GRID_DIMENSION)
        return state
      if (!validRatios(rec.rowRatios, rec.gridRows) || !validRatios(rec.colRatios, rec.gridCols))
        return state
    }
    else if (rec.kind !== NodeKind.LEAF) {
      return state
    }

    newNodes.set(nid, {
      nodeId: nid,
      workspaceId,
      kind: rec.kind,
      parentId: rec.parentId,
      position: rec.position,
      direction: rec.kind === NodeKind.SPLIT
        ? rec.direction
        : SplitDirection.UNSPECIFIED,
      ratios: rec.kind === NodeKind.SPLIT
        ? [...rec.ratios]
        : [],
      gridRows: rec.kind === NodeKind.GRID
        ? rec.gridRows
        : 0,
      gridCols: rec.kind === NodeKind.GRID
        ? rec.gridCols
        : 0,
      rowRatios: rec.kind === NodeKind.GRID
        ? [...rec.rowRatios]
        : [],
      colRatios: rec.kind === NodeKind.GRID
        ? [...rec.colRatios]
        : [],
    })
  }

  const wsRoot = newNodes.get(ws.rootNodeId)
  if (!wsRoot || wsRoot.parentId !== '')
    return state

  const registeredRoots = new Set<string>([ws.rootNodeId])
  const newFWs: LayoutFloatingWindow[] = []
  const seenFWIds = new Set<string>()
  if (replaceFloatingWindows) {
    for (const fw of cmd.floatingWindows) {
      const wid = fw.windowId
      const rid = fw.rootNodeId
      if (!validLayoutId(wid) || !validLayoutId(rid) || (fw.workspaceId && fw.workspaceId !== workspaceId))
        return state
      if (!validFloatingGeometry(fw.x, fw.y, fw.width, fw.height, fw.opacity))
        return state
      if (seenFWIds.has(wid))
        return state
      seenFWIds.add(wid)
      const existingFW = state.floatingWindows[wid]
      if (existingFW && existingFW.workspaceId !== workspaceId)
        return state
      const rootNode = newNodes.get(rid)
      if (!rootNode || rootNode.parentId !== '' || registeredRoots.has(rid))
        return state
      registeredRoots.add(rid)
      newFWs.push({
        windowId: wid,
        workspaceId,
        rootNodeId: rid,
        x: fw.x,
        y: fw.y,
        width: fw.width,
        height: fw.height,
        opacity: fw.opacity,
      })
    }
  }

  const childCountByParent = new Map<string, number>()
  const seenGridCells = new Map<string, Set<number>>()
  for (const [nid, n] of newNodes) {
    if (!n.parentId) {
      if (!registeredRoots.has(nid))
        return state
      continue
    }
    const parent = newNodes.get(n.parentId)
    if (!parent || parent.kind === NodeKind.LEAF)
      return state
    childCountByParent.set(n.parentId, (childCountByParent.get(n.parentId) ?? 0) + 1)
    if (parent.kind === NodeKind.GRID) {
      const cellIdx = parseGridCellPosition(n.position, parent.gridRows, parent.gridCols)
      if (cellIdx === null)
        return state
      let cells = seenGridCells.get(n.parentId)
      if (!cells) {
        cells = new Set<number>()
        seenGridCells.set(n.parentId, cells)
      }
      if (cells.has(cellIdx))
        return state
      cells.add(cellIdx)
    }
    const seen = new Set<string>([nid])
    let cur = n.parentId
    while (cur) {
      if (seen.has(cur))
        return state
      seen.add(cur)
      cur = newNodes.get(cur)?.parentId ?? ''
    }
  }
  for (const [nid, n] of newNodes) {
    if (n.kind === NodeKind.SPLIT) {
      const childCount = childCountByParent.get(nid) ?? 0
      if (childCount === 0 || !validRatios(n.ratios, childCount))
        return state
    }
  }

  const requiredTabs = new Map<string, LayoutTab>()
  for (const t of Object.values(state.tabs)) {
    if (t.workspaceId === workspaceId && !preservedNodes.has(t.tileId))
      requiredTabs.set(t.tabId, t)
  }
  if (cmd.tabPlacements.length !== requiredTabs.size)
    return state

  const seenTabs = new Set<string>()
  for (const p of cmd.tabPlacements) {
    const tid = p.tab?.tabId ?? ''
    if (!tid || !p.tileId || seenTabs.has(tid))
      return state
    const existing = requiredTabs.get(tid)
    if (!existing)
      return state
    if (p.tab!.tabType !== TabType.UNSPECIFIED && existing.tabType !== p.tab!.tabType)
      return state
    const target = newNodes.get(p.tileId)
    if (!target || target.kind !== NodeKind.LEAF)
      return state
    seenTabs.add(tid)
  }

  const nodes: Record<string, LayoutNode> = { ...state.nodes }
  for (const nid of replacedNodes) {
    if (!newNodes.has(nid))
      delete nodes[nid]
  }
  for (const [nid, n] of newNodes)
    nodes[nid] = n

  const floatingWindows: Record<string, LayoutFloatingWindow> = replaceFloatingWindows
    ? Object.fromEntries(Object.entries(state.floatingWindows).filter(([, fw]) => fw.workspaceId !== workspaceId))
    : state.floatingWindows
  if (replaceFloatingWindows) {
    for (const fw of newFWs)
      floatingWindows[fw.windowId] = fw
  }

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  for (const p of cmd.tabPlacements) {
    const tid = p.tab!.tabId
    tabs[tid] = {
      ...tabs[tid]!,
      workspaceId,
      tileId: p.tileId,
    }
  }

  return {
    ...state,
    nodes,
    floatingWindows,
    tabs,
  }
}

/** Returns the tab that a command identifies, when a command can change it. */
function resolveCommandTab(state: LayoutState, ident: TabIdent | undefined): LayoutTab | undefined {
  const tab = state.tabs[ident?.tabId ?? '']
  if (!tab || !state.workspaces[tab.workspaceId])
    return undefined
  if (ident!.tabType !== TabType.UNSPECIFIED && tab.tabType !== ident!.tabType)
    return undefined
  return tab
}

function reduceMoveTab(state: LayoutState, cmd: MoveTabCommand): LayoutState {
  const tab = resolveCommandTab(state, cmd.tab)
  const targetTileId = cmd.targetTileId
  const targetNode = state.nodes[targetTileId]
  if (!tab || !targetNode || targetNode.kind !== NodeKind.LEAF || !state.workspaces[targetNode.workspaceId])
    return state

  if (!cmd.tab?.tabType || cmd.sourceTileId !== tab.tileId || cmd.sourceWorkspaceId !== tab.workspaceId || cmd.targetWorkspaceId !== targetNode.workspaceId)
    return state
  if (cmd.cleanupFloatingWindowId && tab.tileId === targetTileId)
    return state
  const crossWorkspace = tab.workspaceId !== targetNode.workspaceId
  let clearOwnParent = false
  const separatedChildren: LayoutTab[] = []
  if (crossWorkspace && isOrdinaryTab(tab)) {
    if (tab.parentTabId) {
      if (!cmd.clearSeparatedParents)
        return state
      clearOwnParent = true
    }
    for (const candidate of Object.values(state.tabs)) {
      if (isOrdinaryTab(candidate) && candidate.parentTabId === tab.tabId)
        separatedChildren.push(candidate)
    }
    if (separatedChildren.length > 0 && !cmd.clearSeparatedParents)
      return state
  }

  const expected = cmd.expectedHierarchy
  if (expected) {
    if (!crossWorkspace || !cmd.clearSeparatedParents || !isOrdinaryTab(tab) || expected.parentTabId !== tab.parentTabId || expected.parentRev !== tab.parentRev)
      return state
    const children = new Map(separatedChildren.map(row => [row.tabId, row]))
    if (children.size !== expected.children.length)
      return state
    for (const ref of expected.children) {
      const child = children.get(ref.tab?.tabId ?? '')
      if (!child || child.workspaceId !== tab.workspaceId || !matchesRef(child, ref))
        return state
      children.delete(child.tabId)
    }
  }
  const tabs = placeTab(state, {
    ...tab,
    workspaceId: targetNode.workspaceId,
    tileId: targetTileId,
    parentTabId: clearOwnParent ? '' : tab.parentTabId,
    parentRev: clearOwnParent ? tab.parentRev + 1n : tab.parentRev,
    attentionMode: clearOwnParent ? attentionModeAfterDetach(tab.attentionMode) : tab.attentionMode,
  }, cmd.insertion, cmd.relativeTabId)
  if (!tabs)
    return state
  for (const ch of separatedChildren) {
    tabs[ch.tabId] = {
      ...ch,
      parentTabId: '',
      parentRev: ch.parentRev + 1n,
      attentionMode: attentionModeAfterDetach(ch.attentionMode),
    }
  }
  const next = { ...state, tabs }
  if (!cmd.cleanupFloatingWindowId)
    return next
  return reduceCloseFloatingWindow(next, create(CloseFloatingWindowCommandSchema, {
    windowId: cmd.cleanupFloatingWindowId,
    mode: {
      case: 'emptySweep',
      value: {
        expectedWorkspaceId: tab.workspaceId,
        expectedRootTileId: tab.tileId,
      },
    },
  }))
}

function matchesRef(tab: LayoutTab, ref: SidebarTabRef) {
  return tab.tabId === ref.tab?.tabId && tab.tabType === ref.tab.tabType
    && tab.parentTabId === ref.parentTabId && tab.parentRev === ref.parentRev && tab.nativeRootAgentId === ref.nativeRootAgentId
}

function reduceReorderTabs(state: LayoutState, cmd: ReorderTabsCommand): LayoutState {
  const source = resolveCommandTab(state, cmd.source?.tab)
  const anchor = resolveCommandTab(state, cmd.anchor?.tab)
  if (!source || !anchor || source === anchor || !cmd.source || !cmd.anchor
    || !matchesRef(source, cmd.source) || !matchesRef(anchor, cmd.anchor)
    || source.workspaceId !== cmd.workspaceId || anchor.workspaceId !== cmd.workspaceId
    || source.pinned !== cmd.pinned || anchor.pinned !== cmd.pinned
    || (!source.nativeRootAgentId && !anchor.nativeRootAgentId && source.parentTabId !== anchor.parentTabId)) {
    return state
  }
  const tabs = placeTab(state, source, cmd.after ? TabInsertion.AFTER : TabInsertion.BEFORE, anchor.tabId)
  return tabs ? { ...state, tabs } : state
}

function reduceSetTabParent(state: LayoutState, cmd: SetTabParentCommand): LayoutState {
  const child = resolveCommandTab(state, cmd.tab)
  if (!isOrdinaryTab(child))
    return state
  const expected = cmd.expectedParent
  if (!expected || expected.workspaceId !== child.workspaceId || expected.parentTabId !== child.parentTabId || expected.parentRev !== child.parentRev)
    return state
  const tid = child.tabId

  const parentId = cmd.parentTabId
  if (parentId) {
    if (parentId === tid)
      return state
    const parent = state.tabs[parentId]
    if (!canParentTab(parent) || parent.workspaceId !== child.workspaceId)
      return state
    const seen = new Set<string>([tid])
    let cur = parentId
    while (cur) {
      if (seen.has(cur))
        return state
      seen.add(cur)
      cur = state.tabs[cur]?.parentTabId ?? ''
    }
  }

  if (parentId === child.parentTabId)
    return { ...state }
  const tabs = placeTab(state, {
    ...child,
    parentTabId: parentId,
    parentRev: child.parentRev + 1n,
    attentionMode: parentId ? child.attentionMode : attentionModeAfterDetach(child.attentionMode),
  }, TabInsertion.LAST)
  return tabs ? { ...state, tabs } : state
}

function reduceSetTabAttentionMode(state: LayoutState, cmd: SetTabAttentionModeCommand): LayoutState {
  const tid = cmd.tab?.tabId ?? ''
  if (!tid)
    return state
  const tab = state.tabs[tid]
  if (!tab || !state.workspaces[tab.workspaceId])
    return state
  if (cmd.tab!.tabType !== TabType.UNSPECIFIED && tab.tabType !== cmd.tab!.tabType)
    return state
  const mode = cmd.attentionMode
  if (mode !== TabAttentionMode.NORMAL && mode !== TabAttentionMode.DELEGATED && mode !== TabAttentionMode.MUTED)
    return state
  if (mode === TabAttentionMode.DELEGATED && (!isOrdinaryTab(tab) || !tab.parentTabId))
    return state

  return {
    ...state,
    tabs: {
      ...state.tabs,
      [tid]: {
        ...tab,
        attentionMode: mode,
      },
    },
  }
}

function reduceSetTabPresentation(state: LayoutState, cmd: SetTabPresentationCommand): LayoutState {
  const tab = resolveCommandTab(state, cmd.tab)
  if (!tab)
    return state

  let displayMode = tab.displayMode
  if (cmd.displayMode !== undefined) {
    if (cmd.displayMode === TabDisplayMode.UNSPECIFIED) {
      displayMode = undefined
    }
    else if (cmd.displayMode < TabDisplayMode.RENDER || cmd.displayMode > TabDisplayMode.SPLIT) {
      return state
    }
    else {
      displayMode = cmd.displayMode
    }
  }

  let fileViewMode = tab.fileViewMode
  if (cmd.fileViewMode !== undefined) {
    if (cmd.fileViewMode === TabFileViewMode.UNSPECIFIED) {
      fileViewMode = undefined
    }
    else if (cmd.fileViewMode < TabFileViewMode.WORKING || cmd.fileViewMode > TabFileViewMode.MERGE_BASE) {
      return state
    }
    else {
      fileViewMode = cmd.fileViewMode
    }
  }

  let fileDiffBase = tab.fileDiffBase
  if (cmd.fileDiffBase !== undefined) {
    if (cmd.fileDiffBase === TabFileDiffBase.UNSPECIFIED) {
      fileDiffBase = undefined
    }
    else if (cmd.fileDiffBase < TabFileDiffBase.HEAD_VS_WORKING || cmd.fileDiffBase > TabFileDiffBase.MERGE_BASE_VS_HEAD) {
      return state
    }
    else {
      fileDiffBase = cmd.fileDiffBase
    }
  }

  let artifactViewMode = tab.artifactViewMode
  if (cmd.artifactViewMode !== undefined) {
    if (cmd.artifactViewMode === TabArtifactViewMode.UNSPECIFIED) {
      artifactViewMode = undefined
    }
    else if (cmd.artifactViewMode < TabArtifactViewMode.PREVIEW || cmd.artifactViewMode > TabArtifactViewMode.COMPARE) {
      return state
    }
    else {
      artifactViewMode = cmd.artifactViewMode
    }
  }

  return {
    ...state,
    tabs: {
      ...state.tabs,
      [tab.tabId]: {
        ...tab,
        displayMode,
        fileViewMode,
        fileDiffBase,
        artifactViewMode,
      },
    },
  }
}

function reduceSetTabPinned(state: LayoutState, cmd: SetTabPinnedCommand): LayoutState {
  const tab = resolveCommandTab(state, cmd.tab)
  if (!tab)
    return state

  if (cmd.expectedWorkspaceId !== undefined && cmd.expectedWorkspaceId !== tab.workspaceId)
    return state
  const { pinned } = cmd
  if (tab.pinned === pinned)
    return { ...state }
  const tabs = placeTab(state, { ...tab, pinned }, pinned ? TabInsertion.LAST : TabInsertion.FIRST)
  return tabs ? { ...state, tabs } : state
}

function reduceCloseTabs(state: LayoutState, cmd: CloseTabsCommand): LayoutState {
  if (cmd.tabs.length === 0)
    return state
  const closedIds = new Set<string>()
  for (const ident of cmd.tabs) {
    const tid = ident.tabId
    if (!tid || closedIds.has(tid))
      return state
    const existing = state.tabs[tid]
    if (!existing)
      return state
    if (ident.tabType !== TabType.UNSPECIFIED && existing.tabType !== ident.tabType)
      return state
    closedIds.add(tid)
  }

  if (pinnedCloseBlockers(state, closedIds).length > 0)
    return state

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!applyTabCloseMutations(tabs, closedIds, cmd.reparents))
    return state
  return { ...state, tabs }
}

function reduceAddCheckoutPin(state: LayoutState, cmd: AddCheckoutPinCommand): LayoutState {
  const { workspaceId, workerId, pinId } = cmd
  if (!workspaceId || !workerId || !pinId)
    return state
  const ws = state.workspaces[workspaceId]
  if (!ws || ws.pins.some(p => p.pinId === pinId))
    return state
  return {
    ...state,
    workspaces: {
      ...state.workspaces,
      [workspaceId]: {
        ...ws,
        pins: [
          ...ws.pins,
          { pinId, workerId },
        ],
      },
    },
  }
}

function reduceRemoveCheckoutPin(state: LayoutState, cmd: RemoveCheckoutPinCommand): LayoutState {
  const { workspaceId, pinId } = cmd
  if (!workspaceId || !pinId)
    return state
  const ws = state.workspaces[workspaceId]
  if (!ws || !ws.pins.some(p => p.pinId === pinId))
    return state
  return {
    ...state,
    workspaces: {
      ...state.workspaces,
      [workspaceId]: {
        ...ws,
        pins: ws.pins.filter(p => p.pinId !== pinId),
      },
    },
  }
}

function reduceMoveTabsAndClose(state: LayoutState, cmd: MoveTabsAndCloseCommand): LayoutState {
  const { workspaceId, targetTileId, source } = cmd
  if (!state.workspaces[workspaceId] || !source.value || !validLayoutId(targetTileId))
    return state
  const window = source.case === 'floatingWindowId' ? state.floatingWindows[source.value] : undefined
  const root = source.case === 'floatingWindowId' ? window?.rootNodeId : source.value
  const node = root && state.nodes[root]
  if (!node || node.workspaceId !== workspaceId)
    return state
  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, node.nodeId)
  const leaves = new Set([...subtree].filter(id => state.nodes[id]?.kind === NodeKind.LEAF))
  if (!leaves.size || cmd.leaves.length !== leaves.size)
    return state
  const moving = Object.values(state.tabs).filter(t => subtree.has(t.tileId))
  const remaining = new Map(moving.map(t => [t.tabId, t]))
  for (const leaf of cmd.leaves) {
    if (!leaves.delete(leaf.tileId))
      return state
    for (const tab of leaf.tabs) {
      const row = remaining.get(tab.tabId)
      if (!row || row.tileId !== leaf.tileId || row.tabType !== tab.tabType)
        return state
      remaining.delete(tab.tabId)
    }
  }
  if (remaining.size)
    return state
  if (source.case === 'gridNodeId') {
    if (!node.parentId && targetTileId !== node.nodeId)
      return state
    return reduceReplaceGridWithLeaf(state, create(ReplaceGridWithLeafCommandSchema, {
      gridNodeId: node.nodeId,
      replacementLeafId: node.parentId ? targetTileId : '',
      migrateTabsToLeafId: targetTileId,
    }))
  }
  const dest = state.nodes[targetTileId]
  if (!dest || dest.kind !== NodeKind.LEAF || dest.workspaceId !== workspaceId || subtree.has(targetTileId))
    return state
  if (source.case === 'tileId') {
    if (state.nodes[node.parentId]?.kind !== NodeKind.SPLIT || (children.get(node.parentId)?.length ?? 0) < 2)
      return state
    return reduceCloseTile(state, create(CloseTileCommandSchema, { tileId: source.value, migrateTabsToTileId: targetTileId }))
  }
  if (!window || window.workspaceId !== workspaceId)
    return state
  const tabs = { ...state.tabs }
  migrateTabsOntoTile(tabs, workspaceId, targetTileId, moving)
  const placed = { ...state, tabs }
  const result = reduceCloseFloatingWindow(placed, create(CloseFloatingWindowCommandSchema, {
    windowId: window.windowId,
    mode: {
      case: 'closeTabs',
      value: {
        enforceExpectedPhysicalTabs: true,
        expectedWorkspaceId: workspaceId,
      },
    },
  }))
  return result === placed ? state : result
}

function sameLocations(a: readonly LayoutLocation[], b: readonly LayoutLocation[]) {
  return a.length === b.length && a.every((rank, i) => {
    const other = b[i]!
    return rank.workerId === other.workerId && other.locationId.length === 32
      && locationKey(rank.locationId) === locationKey(other.locationId)
  })
}

function reconcileLocations(state: LayoutState, cmd: SetLocationOrderCommand): LayoutLocation[] | undefined {
  const ws = state.workspaces[cmd.workspaceId]
  if (!ws || ws.locationsArranged !== cmd.expectedArranged || !sameLocations(ws.locationRanks, cmd.expectedLocations))
    return undefined
  const roots = new Map(Object.values(state.tabs).filter(t => t.workspaceId === ws.workspaceId && !t.parentTabId).map(t => [t.tabId, t]))
  const pins = new Map(ws.pins.map(p => [p.pinId, p.workerId]))
  const capacity = new Map<string, number>()
  for (const { workerId, tab, parentRev } of cmd.expectedRoots) {
    const row = roots.get(tab?.tabId ?? '')
    if (!row || row.workerId !== workerId || row.tabType !== tab?.tabType || row.parentRev !== parentRev)
      return undefined
    roots.delete(row.tabId)
    capacity.set(workerId, (capacity.get(workerId) ?? 0) + 1)
  }
  for (const { workerId, pinId } of cmd.expectedPins) {
    if (pins.get(pinId) !== workerId)
      return undefined
    pins.delete(pinId)
    capacity.set(workerId, (capacity.get(workerId) ?? 0) + 1)
  }
  if (roots.size || pins.size || cmd.removedLocationIds.some(id => id.length !== 32))
    return undefined
  const removed = new Set(cmd.removedLocationIds.map(locationKey))
  if (removed.size !== cmd.removedLocationIds.length)
    return undefined
  const known = new Set(ws.locationRanks.map(r => locationKey(r.locationId)))
  const rows = ws.locationRanks.filter(r => !removed.delete(locationKey(r.locationId)))
  if (removed.size)
    return undefined
  for (const { workerId } of rows) {
    if (!capacity.has(workerId))
      return undefined
    capacity.set(workerId, capacity.get(workerId)! - 1)
  }
  for (const { workerId, locationId } of cmd.addedLocations) {
    const available = capacity.get(workerId) ?? 0
    if (!workerId || locationId.length !== 32 || known.has(locationKey(locationId)) || available < 1)
      return undefined
    known.add(locationKey(locationId))
    capacity.set(workerId, available - 1)
    rows.push({ workerId, locationId })
  }
  return rows
}

function assignLocations(state: LayoutState, workspaceId: string, locationRanks: LayoutLocation[]) {
  const ws = state.workspaces[workspaceId]!
  if (ws.locationsArranged && sameLocations(ws.locationRanks, locationRanks))
    return { ...state }
  return { ...state, workspaces: { ...state.workspaces, [workspaceId]: { ...ws, locationsArranged: true, locationRanks } } }
}

function reduceSetLocationOrder(state: LayoutState, cmd: SetLocationOrderCommand) {
  if (!cmd.expectedArranged)
    return state
  const rows = reconcileLocations(state, cmd)
  return rows ? assignLocations(state, cmd.workspaceId, rows) : state
}

/** Drop an inventory once its entire membership change is present in this layout. */
export function locationMoveForState(state: LayoutState, cmd: MoveLocationCommand): MoveLocationCommand {
  const ws = state.workspaces[cmd.workspaceId]
  const { inventory } = cmd
  if (!ws?.locationsArranged || !inventory?.expectedArranged || inventory.workspaceId !== cmd.workspaceId
    || (!inventory.removedLocationIds.length && !inventory.addedLocations.length)) {
    return cmd
  }
  // Validate the captured changes against the current roots and pins, with
  // the locations as they stood before the maintenance request.
  const original = { ...ws, locationRanks: inventory.expectedLocations }
  const desired = reconcileLocations({ ...state, workspaces: { ...state.workspaces, [ws.workspaceId]: original } }, inventory)
  if (!desired)
    return cmd
  const expected = new Map(desired.map(rank => [locationKey(rank.locationId), rank.workerId]))
  if (expected.size !== ws.locationRanks.length || ws.locationRanks.some(rank => expected.get(locationKey(rank.locationId)) !== rank.workerId))
    return cmd
  return { ...cmd, inventory: undefined }
}

function reduceMoveLocation(state: LayoutState, move: MoveLocationCommand) {
  const cmd = locationMoveForState(state, move)
  const ws = state.workspaces[cmd.workspaceId]
  if (!ws || (!ws.locationsArranged && !cmd.inventory) || (cmd.inventory && cmd.inventory.workspaceId !== ws.workspaceId))
    return state
  const rows = cmd.inventory ? reconcileLocations(state, cmd.inventory) : [...ws.locationRanks]
  if (!rows || cmd.locationId.length !== 32 || cmd.anchorLocationId.length !== 32 || cmd.movableLocationIds.some(id => id.length !== 32))
    return state
  if (!cmd.inventory) {
    const activeWorkers = new Set<string>()
    for (const tab of Object.values(state.tabs)) {
      if (tab.workspaceId === ws.workspaceId && !tab.parentTabId)
        activeWorkers.add(tab.workerId)
    }
    for (const pin of ws.pins)
      activeWorkers.add(pin.workerId)
    if (rows.some(rank => !activeWorkers.has(rank.workerId)))
      return state
  }
  const mask = new Set(cmd.movableLocationIds.map(locationKey))
  if (mask.size !== cmd.movableLocationIds.length)
    return state
  const indices: number[] = []
  const selected = rows.filter((rank, i) => {
    if (!mask.has(locationKey(rank.locationId)))
      return false
    indices.push(i)
    return true
  })
  const source = locationKey(cmd.locationId)
  const anchor = locationKey(cmd.anchorLocationId)
  if (source === anchor || selected.length !== mask.size || !mask.has(source) || !mask.has(anchor))
    return state
  const from = selected.findIndex(rank => locationKey(rank.locationId) === source)
  const [moved] = selected.splice(from, 1)
  const to = selected.findIndex(rank => locationKey(rank.locationId) === anchor)
  selected.splice(to + Number(cmd.after), 0, moved!)
  for (const [i, slot] of indices.entries())
    rows[slot] = selected[i]!
  return assignLocations(state, cmd.workspaceId, rows)
}

export interface LayoutTransition {
  state: LayoutState
  accepted: boolean
  effects?: LayoutEffects
}

/** Only the current command's compact effects survive a speculative fold. */
export function projectLayoutCommand(state: LayoutState, cmd: LayoutCommand): LayoutTransition {
  const next = applyLayoutCommand(state, cmd)
  if (next === state)
    return { state, accepted: false }
  const { kind } = cmd
  const effects = create(LayoutEffectsSchema)
  let closedTile: string | undefined
  switch (kind.case) {
    case 'splitTile':
      effects.destinationTileId = kind.value.childAId
      break
    case 'makeGrid':
      effects.destinationTileId = kind.value.cells.find(c => c.position === '0,0')?.nodeId ?? ''
      break
    case 'addFloatingWindow':
      effects.destinationTileId = kind.value.rootNodeId
      closedTile = kind.value.popOut?.sourceTileId
      break
    case 'moveTabsAndClose':
      effects.destinationTileId = kind.value.targetTileId
      if (kind.value.source.case === 'tileId')
        closedTile = kind.value.source.value
      break
    case 'moveTab':
      effects.destinationTileId = kind.value.targetTileId
      break
    case 'closeTile':
      closedTile = kind.value.tileId
      effects.destinationTileId = kind.value.migrateTabsToTileId ?? ''
      break
    case 'replaceGridWithLeaf':
      effects.destinationTileId = kind.value.migrateTabsToLeafId
      break
    case 'setLocationOrder':
    case 'moveLocation': {
      const ws = next.workspaces[kind.value.workspaceId]!
      if (ws !== state.workspaces[ws.workspaceId]) {
        return { state: next, accepted: true, effects: create(LayoutEffectsSchema, {
          locationOrder: { workspaceId: ws.workspaceId, locations: [...ws.locationRanks] },
        }) }
      }
      break
    }
    default:
      break
  }
  if (state.nodes !== next.nodes)
    effects.removedNodeIds = Object.keys(state.nodes).filter(id => !next.nodes[id]).sort()
  if (state.floatingWindows !== next.floatingWindows)
    effects.removedWindowIds = Object.keys(state.floatingWindows).filter(id => !next.floatingWindows[id]).sort()
  if (closedTile && !next.nodes[closedTile]) {
    const promotion = findInverseSplitCollapse(state.nodes, buildChildrenIndex(state.nodes), closedTile)
    if (promotion) {
      effects.promotions = create(LayoutEffectsSchema, { promotions: [{ fromTileId: promotion.siblingId, toTileId: promotion.destId }] }).promotions
      if (effects.destinationTileId === promotion.siblingId)
        effects.destinationTileId = promotion.destId
    }
  }
  if (state.tabs !== next.tabs) {
    const changes = Object.values(next.tabs).filter(t => state.tabs[t.tabId]?.position !== t.position)
    if (changes.length) {
      changes.sort((a, b) => cmpStr(a.tabId, b.tabId))
      effects.rankChanges = create(LayoutEffectsSchema, {
        rankChanges: changes.map(({ tabId, tabType, position }) => ({ tab: { tabId, tabType }, position })),
      }).rankChanges
    }
  }
  return { state: next, accepted: true, effects }
}

/** Apply a committed result to its covered pre-state. The reducer still verifies the local topology. */
export function applyLayoutReceipt(state: LayoutState, command: LayoutCommand, effects?: LayoutEffects): LayoutState | undefined {
  let replay = command
  // A committed move alone does not prove the optional source removal.
  if (effects && !effects.removedNodeIds.length && !effects.removedWindowIds.length && !effects.promotions.length) {
    const { kind } = command
    if (kind.case === 'moveTab' && kind.value.cleanupFloatingWindowId)
      replay = { ...command, kind: { case: 'moveTab', value: { ...kind.value, cleanupFloatingWindowId: '' } } }
    else if (kind.case === 'addFloatingWindow' && kind.value.popOut?.cleanupMainParentSplitId)
      replay = { ...command, kind: { case: 'addFloatingWindow', value: { ...kind.value, popOut: { ...kind.value.popOut, cleanupMainParentSplitId: '' } } } }
  }
  const transition = projectLayoutCommand(state, replay)
  if (!transition.accepted)
    return undefined
  if (!effects)
    return transition.state
  const expected = transition.effects!
  if (!equals(LayoutEffectsSchema, effects, { ...expected, rankChanges: effects.rankChanges, locationOrder: effects.locationOrder }))
    return undefined

  const next = applyReceiptRanks(state, transition.state, command, expected.rankChanges, effects.rankChanges)
  if (!next)
    return undefined
  if (!expected.locationOrder || !effects.locationOrder)
    return expected.locationOrder === effects.locationOrder ? next : undefined
  const { workspaceId, locations } = effects.locationOrder
  if (workspaceId !== expected.locationOrder.workspaceId)
    return undefined
  const workers = new Map(expected.locationOrder.locations.map(loc => [locationKey(loc.locationId), loc.workerId]))
  for (const { workerId, locationId } of locations) {
    if (locationId.length !== 32)
      return undefined
    const key = locationKey(locationId)
    if (workers.get(key) !== workerId)
      return undefined
    workers.delete(key)
  }
  if (workers.size)
    return undefined
  return assignLocations(next, workspaceId, locations.map(({ workerId, locationId }) => ({ workerId, locationId })))
}

function applyReceiptRanks(
  before: LayoutState,
  next: LayoutState,
  command: LayoutCommand,
  predicted: LayoutEffects['rankChanges'],
  actual: LayoutEffects['rankChanges'],
): LayoutState | undefined {
  const { kind } = command
  const movedId = kind.case === 'reorderTabs'
    ? kind.value.source?.tab?.tabId
    : kind.case === 'moveTab' || kind.case === 'setTabPinned' || kind.case === 'setTabParent'
      ? kind.value.tab?.tabId
      : undefined
  const moved = movedId ? next.tabs[movedId] : undefined
  const positions = new Map<string, string>()
  for (const rank of actual) {
    const row = rank.tab && next.tabs[rank.tab.tabId]
    if (!moved || !row || row.tabType !== rank.tab?.tabType || row.workspaceId !== moved.workspaceId
      || row.pinned !== moved.pinned || !isValidRank(rank.position) || positions.has(row.tabId)) {
      return undefined
    }
    positions.set(row.tabId, rank.position)
  }
  for (const rank of predicted) {
    const id = rank.tab!.tabId
    if (!positions.has(id))
      positions.set(id, before.tabs[id]!.position)
  }
  if (!positions.size)
    return next
  const tabs = { ...next.tabs }
  for (const [id, position] of positions) {
    if (tabs[id]!.position !== position)
      tabs[id] = { ...tabs[id]!, position }
  }
  return { ...next, tabs }
}
