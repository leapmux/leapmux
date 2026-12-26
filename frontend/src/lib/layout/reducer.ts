import type { LayoutFloatingWindow, LayoutNode, LayoutState, LayoutTab } from './state'
import type {
  AddCheckoutPinCommand,
  AddFloatingWindowCommand,
  CloseFloatingWindowCommand,
  CloseTabsCommand,
  CloseTileCommand,
  LayoutCommand,
  MakeGridCommand,
  MoveTabCommand,
  RemoveCheckoutPinCommand,
  ReorderTabsCommand,
  ReplaceGridWithLeafCommand,
  RewriteWorkspaceLayoutCommand,
  SetTabAttentionModeCommand,
  SetTabParentCommand,
  SetTabPinnedCommand,
  SetTabPresentationCommand,
  SplitTileCommand,
  SwapTilesCommand,
  UpdateFloatingWindowCommand,
  UpdateGridRatiosCommand,
  UpdateSplitRatiosCommand,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import {
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { after as lexoAfter, first as lexoFirst, mid as lexoMid } from '~/lib/lexorank'
import { cmpStr } from '~/lib/sync/id'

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

function sortTabsDeterministically(tabs: LayoutTab[]): void {
  tabs.sort((a, b) => {
    const c1 = cmpStr(a.tileId, b.tileId)
    if (c1 !== 0)
      return c1
    if (a.pinned !== b.pinned)
      return a.pinned ? -1 : 1
    const c2 = cmpStr(a.position, b.position)
    if (c2 !== 0)
      return c2
    return cmpStr(a.tabId, b.tabId)
  })
}

function nextTileTabPosition(existing: readonly LayoutTab[], pinned: boolean): string {
  let maxPos = ''
  for (const t of existing) {
    if (t.pinned !== pinned)
      continue
    if (cmpStr(t.position, maxPos) > 0)
      maxPos = t.position
  }
  return maxPos === ''
    ? lexoFirst()
    : lexoAfter(maxPos)
}

function listTabsByTile(tabs: Readonly<Record<string, LayoutTab>>, tileId: string): LayoutTab[] {
  const out: LayoutTab[] = []
  for (const t of Object.values(tabs)) {
    if (t.tileId === tileId)
      out.push(t)
  }
  return out
}

function migrateTabsOntoTile(
  tabs: Record<string, LayoutTab>,
  workspaceId: string,
  destTileId: string,
  moving: readonly LayoutTab[],
  existingOnDest: readonly LayoutTab[],
): void {
  let nextPinnedPos = nextTileTabPosition(existingOnDest, true)
  let nextUnpinnedPos = nextTileTabPosition(existingOnDest, false)
  let placedPinned = false
  let placedUnpinned = false
  for (const t of moving) {
    let pos: string
    if (t.pinned) {
      if (placedPinned)
        nextPinnedPos = lexoAfter(nextPinnedPos)
      pos = nextPinnedPos
      placedPinned = true
    }
    else {
      if (placedUnpinned)
        nextUnpinnedPos = lexoAfter(nextUnpinnedPos)
      pos = nextUnpinnedPos
      placedUnpinned = true
    }
    tabs[t.tabId] = {
      ...t,
      workspaceId,
      tileId: destTileId,
      position: pos,
    }
  }
}

function attentionModeAfterDetach(mode: TabAttentionMode): TabAttentionMode {
  return mode === TabAttentionMode.DELEGATED
    ? TabAttentionMode.NORMAL
    : mode
}

function hasBlockedPinnedTab(state: LayoutState, closedIds: ReadonlySet<string>): boolean {
  for (const t of Object.values(state.tabs)) {
    if (t.pinned && (closedIds.has(t.tabId) || (t.nativeRootAgentId !== '' && closedIds.has(t.nativeRootAgentId))))
      return true
  }
  return false
}
function applyTabCloseMutations(
  tabs: Record<string, LayoutTab>,
  closedIds: ReadonlySet<string>,
  reparents: readonly SetTabParentCommand[],
): boolean {
  for (const rp of reparents) {
    const cid = rp.tab?.tabId ?? ''
    if (!cid || closedIds.has(cid))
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
 * Pure deterministic reducer mirroring all 20 Hub commands in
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
  if (!tileId || !childAId || !childBId || childAId === childBId || childAId === tileId || childBId === tileId)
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
    if (!cid || cid === tileId || seenIds.has(cid) || state.nodes[cid])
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
  additionalCloseTabs: { tabId: string }[],
): Set<string> | null {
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
  if (!windowId || !workspaceId || !rootNodeId || !validFloatingGeometry(x, y, width, height, opacity))
    return state
  if (!state.workspaces[workspaceId] || state.floatingWindows[windowId] || state.nodes[rootNodeId])
    return state

  return {
    ...state,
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

  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, fw.rootNodeId)

  const physicalTabs: LayoutTab[] = []
  for (const t of Object.values(state.tabs)) {
    if (subtree.has(t.tileId))
      physicalTabs.push(t)
  }
  const closedIds = collectStructuralClosedIds(state, physicalTabs, cmd.additionalCloseTabs)
  if (!closedIds || hasBlockedPinnedTab(state, closedIds))
    return state

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!applyTabCloseMutations(tabs, closedIds, cmd.reparents))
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

function reduceCloseTile(state: LayoutState, cmd: CloseTileCommand): LayoutState {
  const { tileId, recursive } = cmd
  if (!tileId)
    return state
  const tile = state.nodes[tileId]
  if (!tile || !state.workspaces[tile.workspaceId])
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

  const subtreeTabs: LayoutTab[] = []
  for (const t of Object.values(state.tabs)) {
    if (subtree.has(t.tileId))
      subtreeTabs.push(t)
  }
  sortTabsDeterministically(subtreeTabs)

  const migrateTo = cmd.migrateTabsToTileId ?? ''
  const migrating = migrateTo !== ''

  if (migrating) {
    if (cmd.additionalCloseTabs.length > 0 || cmd.tabGuards.length > 0 || cmd.enforceExpectedPhysicalTabs || cmd.reparents.length > 0)
      return state
    if (!(isRoot && recursive && migrateTo === tileId)) {
      if (subtree.has(migrateTo))
        return state
      const destNode = state.nodes[migrateTo]
      if (!destNode || destNode.kind !== NodeKind.LEAF || destNode.workspaceId !== tile.workspaceId)
        return state
    }
  }

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!migrating) {
    const closedIds = collectStructuralClosedIds(state, subtreeTabs, cmd.additionalCloseTabs)
    if (!closedIds || hasBlockedPinnedTab(state, closedIds) || !applyTabCloseMutations(tabs, closedIds, cmd.reparents))
      return state
  }

  const nodes: Record<string, LayoutNode> = { ...state.nodes }

  if (isRoot) {
    if (tile.kind !== NodeKind.LEAF) {
      nodes[tileId] = makeLeafNode(tileId, tile.workspaceId)
    }
    if (migrating && subtreeTabs.length > 0) {
      if (migrateTo === tileId) {
        if (tile.kind !== NodeKind.LEAF)
          migrateTabsOntoTile(tabs, tile.workspaceId, tileId, subtreeTabs, [])
      }
      else {
        const existingDest = listTabsByTile(tabs, migrateTo)
        migrateTabsOntoTile(tabs, tile.workspaceId, migrateTo, subtreeTabs, existingDest)
      }
    }
    for (const nid of subtree) {
      if (nid !== tileId)
        delete nodes[nid]
    }
    return { ...state, nodes, tabs }
  }

  const collapse = findInverseSplitCollapse(state.nodes, children, tileId)
  if (collapse) {
    const destNode = state.nodes[collapse.destId]!
    nodes[collapse.destId] = makeLeafNode(destNode.nodeId, destNode.workspaceId, destNode.parentId, destNode.position)
    const siblingTabs = listTabsByTile(tabs, collapse.siblingId)
    for (const t of siblingTabs) {
      tabs[t.tabId] = { ...t, workspaceId: destNode.workspaceId, tileId: collapse.destId }
    }
    if (migrating && subtreeTabs.length > 0) {
      if (migrateTo === collapse.siblingId) {
        migrateTabsOntoTile(tabs, destNode.workspaceId, collapse.destId, subtreeTabs, siblingTabs)
      }
      else {
        const existingDest = listTabsByTile(tabs, migrateTo)
        migrateTabsOntoTile(tabs, tile.workspaceId, migrateTo, subtreeTabs, existingDest)
      }
    }
    for (const nid of subtree)
      delete nodes[nid]
    delete nodes[collapse.siblingId]
    for (const inter of collapse.intermediates)
      delete nodes[inter]
    return { ...state, nodes, tabs }
  }

  if (migrating && subtreeTabs.length > 0) {
    const existingDest = listTabsByTile(tabs, migrateTo)
    migrateTabsOntoTile(tabs, tile.workspaceId, migrateTo, subtreeTabs, existingDest)
  }
  for (const nid of subtree)
    delete nodes[nid]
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
    if (!replacementLeafId || state.nodes[replacementLeafId])
      return state
  }

  const children = buildChildrenIndex(state.nodes)
  const subtree = collectSubtree(children, gridNodeId)

  const subtreeTabs: LayoutTab[] = []
  for (const t of Object.values(state.tabs)) {
    if (subtree.has(t.tileId))
      subtreeTabs.push(t)
  }
  sortTabsDeterministically(subtreeTabs)

  const survivingLeafId = isRoot ? gridNodeId : replacementLeafId
  const migrateTo = cmd.migrateTabsToLeafId
  const migrating = migrateTo !== ''

  if (migrating) {
    if (cmd.additionalCloseTabs.length > 0 || cmd.tabGuards.length > 0 || cmd.enforceExpectedPhysicalTabs || cmd.reparents.length > 0)
      return state
    if (migrateTo !== survivingLeafId) {
      if (subtree.has(migrateTo))
        return state
      const destNode = state.nodes[migrateTo]
      if (!destNode || destNode.kind !== NodeKind.LEAF || destNode.workspaceId !== gridNode.workspaceId)
        return state
    }
  }

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  if (!migrating) {
    const closedIds = collectStructuralClosedIds(state, subtreeTabs, cmd.additionalCloseTabs)
    if (!closedIds || hasBlockedPinnedTab(state, closedIds) || !applyTabCloseMutations(tabs, closedIds, cmd.reparents))
      return state
  }

  const nodes: Record<string, LayoutNode> = { ...state.nodes }
  if (isRoot) {
    nodes[gridNodeId] = makeLeafNode(gridNodeId, gridNode.workspaceId)
  }
  else {
    nodes[replacementLeafId] = makeLeafNode(replacementLeafId, gridNode.workspaceId, gridNode.parentId, gridNode.position)
  }

  if (migrating && subtreeTabs.length > 0) {
    const existingDest = migrateTo === survivingLeafId
      ? []
      : listTabsByTile(tabs, migrateTo)
    migrateTabsOntoTile(tabs, gridNode.workspaceId, migrateTo, subtreeTabs, existingDest)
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
    if (!nid || (rec.workspaceId && rec.workspaceId !== workspaceId))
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
      if (!wid || !rid || (fw.workspaceId && fw.workspaceId !== workspaceId))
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
    if (!tid || !p.tileId || !p.position || seenTabs.has(tid))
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
      position: p.position,
    }
  }

  return {
    ...state,
    nodes,
    floatingWindows,
    tabs,
  }
}

function reduceMoveTab(state: LayoutState, cmd: MoveTabCommand): LayoutState {
  const tid = cmd.tab?.tabId ?? ''
  const targetTileId = cmd.targetTileId
  if (!tid || !targetTileId)
    return state
  const tab = state.tabs[tid]
  if (!tab)
    return state
  if (cmd.tab!.tabType !== TabType.UNSPECIFIED && tab.tabType !== cmd.tab!.tabType)
    return state
  const targetNode = state.nodes[targetTileId]
  if (!targetNode || targetNode.kind !== NodeKind.LEAF)
    return state
  if (!state.workspaces[tab.workspaceId] || !state.workspaces[targetNode.workspaceId])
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

  const pos = cmd.position || nextTileTabPosition(listTabsByTile(state.tabs, targetTileId), tab.pinned)
  const tabs: Record<string, LayoutTab> = {
    ...state.tabs,
    [tid]: {
      ...tab,
      workspaceId: targetNode.workspaceId,
      tileId: targetTileId,
      position: pos,
      parentTabId: clearOwnParent ? '' : tab.parentTabId,
      parentRev: clearOwnParent
        ? tab.parentRev + 1n
        : tab.parentRev,
      attentionMode: clearOwnParent
        ? attentionModeAfterDetach(tab.attentionMode)
        : tab.attentionMode,
    },
  }
  for (const ch of separatedChildren) {
    tabs[ch.tabId] = {
      ...ch,
      parentTabId: '',
      parentRev: ch.parentRev + 1n,
      attentionMode: attentionModeAfterDetach(ch.attentionMode),
    }
  }
  return { ...state, tabs }
}

function reduceReorderTabs(state: LayoutState, cmd: ReorderTabsCommand): LayoutState {
  const { tileId, placements } = cmd
  if (!tileId || placements.length === 0)
    return state
  const tile = state.nodes[tileId]
  if (!tile || tile.kind !== NodeKind.LEAF || !state.workspaces[tile.workspaceId])
    return state

  const seen = new Set<string>()
  for (const p of placements) {
    const tid = p.tab?.tabId ?? ''
    if (!tid || !p.position || seen.has(tid))
      return state
    if (p.tileId && p.tileId !== tileId)
      return state
    const existing = state.tabs[tid]
    if (!existing || existing.tileId !== tileId)
      return state
    if (p.tab!.tabType !== TabType.UNSPECIFIED && existing.tabType !== p.tab!.tabType)
      return state
    seen.add(tid)
  }

  const tabs: Record<string, LayoutTab> = { ...state.tabs }
  for (const p of placements) {
    const tid = p.tab!.tabId
    tabs[tid] = {
      ...tabs[tid]!,
      workspaceId: tile.workspaceId,
      tileId,
      position: p.position,
    }
  }
  return { ...state, tabs }
}

function reduceSetTabParent(state: LayoutState, cmd: SetTabParentCommand): LayoutState {
  const tid = cmd.tab?.tabId ?? ''
  if (!tid)
    return state
  const child = state.tabs[tid]
  if (!isOrdinaryTab(child) || !state.workspaces[child.workspaceId])
    return state
  if (cmd.tab!.tabType !== TabType.UNSPECIFIED && child.tabType !== cmd.tab!.tabType)
    return state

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

  return {
    ...state,
    tabs: {
      ...state.tabs,
      [tid]: {
        ...child,
        parentTabId: parentId,
        parentRev: child.parentRev + 1n,
        attentionMode: parentId
          ? child.attentionMode
          : attentionModeAfterDetach(child.attentionMode),
      },
    },
  }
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
  const tid = cmd.tab?.tabId ?? ''
  if (!tid)
    return state
  const tab = state.tabs[tid]
  if (!tab || !state.workspaces[tab.workspaceId])
    return state
  if (cmd.tab!.tabType !== TabType.UNSPECIFIED && tab.tabType !== cmd.tab!.tabType)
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
    else if (cmd.fileViewMode < TabFileViewMode.WORKING || cmd.fileViewMode > TabFileViewMode.SPLIT_DIFF) {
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
    else if (cmd.fileDiffBase < TabFileDiffBase.HEAD_VS_WORKING || cmd.fileDiffBase > TabFileDiffBase.HEAD_VS_STAGED) {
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
      [tid]: {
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
  const tid = cmd.tab?.tabId ?? ''
  if (!tid)
    return state
  const tab = state.tabs[tid]
  if (!tab || !state.workspaces[tab.workspaceId])
    return state
  if (cmd.tab!.tabType !== TabType.UNSPECIFIED && tab.tabType !== cmd.tab!.tabType)
    return state

  let position = tab.position
  if (tab.pinned !== cmd.pinned) {
    if (cmd.pinned) {
      let maxPinnedPos = ''
      for (const t of Object.values(state.tabs)) {
        if (t.tileId === tab.tileId && t.tabId !== tid && t.pinned && cmpStr(t.position, maxPinnedPos) > 0)
          maxPinnedPos = t.position
      }
      position = maxPinnedPos === ''
        ? lexoFirst()
        : lexoAfter(maxPinnedPos)
    }
    else {
      let minUnpinnedPos = ''
      for (const t of Object.values(state.tabs)) {
        if (t.tileId === tab.tileId && t.tabId !== tid && !t.pinned) {
          if (minUnpinnedPos === '' || cmpStr(t.position, minUnpinnedPos) < 0)
            minUnpinnedPos = t.position
        }
      }
      if (minUnpinnedPos === '') {
        position = lexoFirst()
      }
      else {
        const cand = lexoMid('', minUnpinnedPos)
        position = cand !== '' && cmpStr(cand, minUnpinnedPos) < 0
          ? cand
          : minUnpinnedPos
      }
    }
  }

  return {
    ...state,
    tabs: {
      ...state.tabs,
      [tid]: {
        ...tab,
        pinned: cmd.pinned,
        position,
      },
    },
  }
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

  if (hasBlockedPinnedTab(state, closedIds))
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
