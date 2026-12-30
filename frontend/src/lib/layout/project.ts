import type { LayoutFloatingWindow, LayoutNode, LayoutState, LayoutTab } from './state'
import type { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type {
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { createMemo } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { shallowEqual, shallowEqualArrays } from '~/lib/shallowEqual'
import { cmpStr } from '~/lib/sync/id'

export { cmpStr } from '~/lib/sync/id'

/**
 * Immutable tiling tree consumed by the renderer.
 *
 * `ProjectionCache` shares unchanged subtrees across calls, so callers must
 * never mutate a `RenderTree`.
 */
export interface RenderTree {
  readonly nodeId: string
  readonly kind: NodeKind
  readonly direction: number
  readonly ratios: readonly number[]
  readonly rows: number
  readonly cols: number
  readonly rowRatios: readonly number[]
  readonly colRatios: readonly number[]
  readonly children: readonly RenderTree[]
}

/** Immutable projected tab row. */
export interface RenderedTab {
  readonly workspaceId: string
  readonly tabType: TabType
  readonly tabId: string
  readonly workerId: string
  readonly tileId: string
  readonly position: string
  readonly pinned: boolean
  readonly displayMode?: TabDisplayMode | undefined
  readonly fileViewMode?: TabFileViewMode | undefined
  readonly fileDiffBase?: TabFileDiffBase | undefined
  readonly artifactViewMode?: TabArtifactViewMode | undefined
  readonly parentTabId?: string | undefined
  readonly parentRev: bigint
  readonly createdRev: bigint
  readonly nativeRootAgentId?: string | undefined
  readonly attentionMode: TabAttentionMode
}

/** Immutable projected floating window. */
export interface RenderedFloatingWindow {
  readonly windowId: string
  readonly x: number
  readonly y: number
  readonly width: number
  readonly height: number
  readonly opacity: number
  readonly innerTree: RenderTree
}

/** Immutable per-workspace projection. */
export interface WorkspaceProjection {
  readonly workspaceId: string
  readonly mainTree: RenderTree
  readonly floatingWindows: readonly RenderedFloatingWindow[]
}

/** Immutable projection of `LayoutState`. */
export interface Projection {
  readonly userId: string
  readonly workspaces: ReadonlyMap<string, WorkspaceProjection>
  readonly ownedTabs: readonly RenderedTab[]
  readonly renderedTabs: readonly RenderedTab[]
  readonly placedTiles: ReadonlySet<string>
}

interface CachedNode {
  rec: LayoutNode | undefined
  children: readonly RenderTree[]
  tree: RenderTree
}

interface CachedTab {
  rec: LayoutTab
  workspaceId: string
  row: RenderedTab
}

interface CachedWindow {
  rec: LayoutFloatingWindow
  innerTree: RenderTree
  window: RenderedFloatingWindow
}

interface CachedWorkspace {
  mainTree: RenderTree
  floatingWindows: readonly RenderedFloatingWindow[]
  projection: WorkspaceProjection
}

type TabSlot = 'owned' | 'rendered'

interface ProjectionParts {
  workspaces: ReadonlyMap<string, WorkspaceProjection>
  ownedTabs: readonly RenderedTab[]
  renderedTabs: readonly RenderedTab[]
  placedTiles: ReadonlySet<string>
}

function sameRenderTree(a: RenderTree, b: RenderTree): boolean {
  return a.nodeId === b.nodeId
    && a.kind === b.kind
    && a.direction === b.direction
    && a.rows === b.rows
    && a.cols === b.cols
    && shallowEqualArrays(a.ratios, b.ratios)
    && shallowEqualArrays(a.rowRatios, b.rowRatios)
    && shallowEqualArrays(a.colRatios, b.colRatios)
    && shallowEqualArrays(a.children, b.children)
}

function sameRenderedTab(a: RenderedTab, b: RenderedTab): boolean {
  return shallowEqual(a, b)
}

function sameRenderedWindow(a: RenderedFloatingWindow, b: RenderedFloatingWindow): boolean {
  return a.windowId === b.windowId
    && a.x === b.x
    && a.y === b.y
    && a.width === b.width
    && a.height === b.height
    && a.opacity === b.opacity
    && a.innerTree === b.innerTree
}

function sameWorkspaceMaps(
  a: ReadonlyMap<string, WorkspaceProjection>,
  b: ReadonlyMap<string, WorkspaceProjection>,
): boolean {
  if (a.size !== b.size)
    return false
  for (const [k, v] of a) {
    if (b.get(k) !== v)
      return false
  }
  return true
}

function sameSets(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
  if (a.size !== b.size)
    return false
  for (const v of a) {
    if (!b.has(v))
      return false
  }
  return true
}

/**
 * Structural-sharing reuse cache for `projectLayout`.
 *
 * Keeps untouched subtrees, windows, tabs, and workspaces identity-stable
 * (`===`) across ticks — including confirmed snapshot echoes whose fresh
 * decoded objects carry identical values.
 */
export class ProjectionCache {
  private userId = ''
  private nodes = new Map<string, CachedNode>()
  private tabs = new Map<string, CachedTab>()
  private windows = new Map<string, CachedWindow>()
  private workspaces = new Map<string, CachedWorkspace>()
  private nextNodes = new Map<string, CachedNode>()
  private nextTabs = new Map<string, CachedTab>()
  private nextWindows = new Map<string, CachedWindow>()
  private nextWorkspaces = new Map<string, CachedWorkspace>()
  private tabOrder = new Map<TabSlot, { raw: readonly RenderedTab[], sorted: readonly RenderedTab[] }>()
  private last: Projection | null = null

  begin(userId: string): void {
    if (this.userId !== userId)
      this.clear(userId)
    this.nextNodes = new Map()
    this.nextTabs = new Map()
    this.nextWindows = new Map()
    this.nextWorkspaces = new Map()
  }

  clear(userId = ''): void {
    this.userId = userId
    this.nodes = new Map()
    this.tabs = new Map()
    this.windows = new Map()
    this.workspaces = new Map()
    this.nextNodes = new Map()
    this.nextTabs = new Map()
    this.nextWindows = new Map()
    this.nextWorkspaces = new Map()
    this.tabOrder = new Map()
    this.last = null
  }

  tree(nodeId: string, rec: LayoutNode | undefined, children: readonly RenderTree[], build: () => RenderTree): RenderTree {
    const prev = this.nodes.get(nodeId)
    if (prev && prev.rec === rec && shallowEqualArrays(prev.children, children)) {
      this.nextNodes.set(nodeId, prev)
      return prev.tree
    }
    const fresh = build()
    const tree = prev && sameRenderTree(prev.tree, fresh)
      ? prev.tree
      : fresh
    this.nextNodes.set(nodeId, { rec, children, tree })
    return tree
  }

  window(rec: LayoutFloatingWindow, innerTree: RenderTree, build: () => RenderedFloatingWindow): RenderedFloatingWindow {
    const prev = this.windows.get(rec.windowId)
    if (prev && prev.rec === rec && prev.innerTree === innerTree) {
      this.nextWindows.set(rec.windowId, prev)
      return prev.window
    }
    const fresh = build()
    const window = prev && sameRenderedWindow(prev.window, fresh)
      ? prev.window
      : fresh
    this.nextWindows.set(rec.windowId, { rec, innerTree, window })
    return window
  }

  workspace(
    wsId: string,
    mainTree: RenderTree,
    floatingWindows: readonly RenderedFloatingWindow[],
    build: (windows: readonly RenderedFloatingWindow[]) => WorkspaceProjection,
  ): WorkspaceProjection {
    const prev = this.workspaces.get(wsId)
    if (prev && prev.mainTree === mainTree && shallowEqualArrays(prev.floatingWindows, floatingWindows)) {
      this.nextWorkspaces.set(wsId, prev)
      return prev.projection
    }
    const windows = prev && shallowEqualArrays(prev.floatingWindows, floatingWindows)
      ? prev.floatingWindows
      : floatingWindows
    const projection = build(windows)
    this.nextWorkspaces.set(wsId, { mainTree, floatingWindows: windows, projection })
    return projection
  }

  tab(rec: LayoutTab, workspaceId: string, build: () => RenderedTab): RenderedTab {
    const prev = this.tabs.get(rec.tabId)
    if (prev && prev.rec === rec && prev.workspaceId === workspaceId) {
      this.nextTabs.set(rec.tabId, prev)
      return prev.row
    }
    const fresh = build()
    const row = prev && sameRenderedTab(prev.row, fresh)
      ? prev.row
      : fresh
    this.nextTabs.set(rec.tabId, { rec, workspaceId, row })
    return row
  }

  retainTab(tabId: string): void {
    const prev = this.tabs.get(tabId)
    if (prev)
      this.nextTabs.set(tabId, prev)
  }

  sortedTabs(slot: TabSlot, raw: readonly RenderedTab[], sort: (rows: readonly RenderedTab[]) => readonly RenderedTab[]): readonly RenderedTab[] {
    const prev = this.tabOrder.get(slot)
    if (prev && shallowEqualArrays(prev.raw, raw))
      return prev.sorted
    const sorted = sort(raw)
    if (prev && shallowEqualArrays(prev.sorted, sorted)) {
      this.tabOrder.set(slot, { raw, sorted: prev.sorted })
      return prev.sorted
    }
    this.tabOrder.set(slot, { raw, sorted })
    return sorted
  }

  commit(
    workspaces: ReadonlyMap<string, WorkspaceProjection>,
    ownedTabs: readonly RenderedTab[],
    renderedTabs: readonly RenderedTab[],
    placedTiles: ReadonlySet<string>,
    build: (parts: ProjectionParts) => Projection,
  ): Projection {
    this.nodes = this.nextNodes
    this.tabs = this.nextTabs
    this.windows = this.nextWindows
    this.workspaces = this.nextWorkspaces

    const prev = this.last
    if (prev
      && prev.ownedTabs === ownedTabs
      && prev.renderedTabs === renderedTabs
      && sameWorkspaceMaps(prev.workspaces, workspaces)
      && sameSets(prev.placedTiles, placedTiles)) {
      return prev
    }
    const next = build({
      workspaces: prev && sameWorkspaceMaps(prev.workspaces, workspaces)
        ? prev.workspaces
        : workspaces,
      ownedTabs,
      renderedTabs,
      placedTiles: prev && sameSets(prev.placedTiles, placedTiles)
        ? prev.placedTiles
        : placedTiles,
    })
    this.last = next
    return next
  }
}

function leafOnly(nodeId: string): RenderTree {
  return {
    nodeId,
    kind: NodeKind.LEAF,
    direction: 0,
    ratios: [],
    rows: 0,
    cols: 0,
    rowRatios: [],
    colRatios: [],
    children: [],
  }
}

const EMPTY_TREE: RenderTree = leafOnly('')
const NO_CHILD_TREES: readonly RenderTree[] = []
const NO_WINDOWS: readonly RenderedFloatingWindow[] = []

/**
 * Map every registered root node_id (workspace + floating window roots) to its
 * owning workspace_id in ascending ID order (workspace roots outrank window roots).
 */
export function registeredRoots(state: LayoutState): Map<string, string> {
  const roots = new Map<string, string>()
  for (const wsId of Object.keys(state.workspaces).sort(cmpStr)) {
    const ws = state.workspaces[wsId]
    if (ws && ws.rootNodeId !== '' && !roots.has(ws.rootNodeId))
      roots.set(ws.rootNodeId, wsId)
  }
  for (const windowId of Object.keys(state.floatingWindows).sort(cmpStr)) {
    const fw = state.floatingWindows[windowId]
    if (fw && fw.rootNodeId !== '' && !roots.has(fw.rootNodeId))
      roots.set(fw.rootNodeId, fw.workspaceId)
  }
  return roots
}

export function resolveTileWorkspace(
  state: LayoutState,
  tileId: string,
  roots: ReadonlyMap<string, string>,
): { workspaceId: string, alive: boolean } {
  if (tileId === '')
    return { workspaceId: '', alive: false }
  const visited = new Set<string>()
  let cur = tileId
  for (;;) {
    if (visited.has(cur))
      return { workspaceId: '', alive: false }
    visited.add(cur)
    const wsId = roots.get(cur)
    if (wsId !== undefined)
      return { workspaceId: wsId, alive: true }
    const node = state.nodes[cur]
    if (!node || !node.parentId)
      return { workspaceId: '', alive: false }
    cur = node.parentId
  }
}

function tileIsLeaf(state: LayoutState, tileId: string): boolean {
  const rec = state.nodes[tileId]
  return rec !== undefined && rec.kind === NodeKind.LEAF
}

export function buildChildIndex(state: LayoutState): Map<string, LayoutNode[]> {
  const idx = new Map<string, LayoutNode[]>()
  for (const n of Object.values(state.nodes)) {
    const arr = idx.get(n.parentId)
    if (arr)
      arr.push(n)
    else
      idx.set(n.parentId, [n])
  }
  return idx
}

function buildTreeFromRoot(
  state: LayoutState,
  rootId: string,
  childIndex: Map<string, LayoutNode[]>,
  placedTiles: Set<string>,
  cache?: ProjectionCache,
): RenderTree {
  if (rootId === '')
    return EMPTY_TREE
  const rec = state.nodes[rootId]
  if (rec)
    return buildTree(rec, childIndex, new Set(), placedTiles, cache)
  placedTiles.add(rootId)
  const build = (): RenderTree => leafOnly(rootId)
  return cache
    ? cache.tree(rootId, undefined, NO_CHILD_TREES, build)
    : build()
}

function buildTree(
  rec: LayoutNode,
  childIndex: Map<string, LayoutNode[]>,
  seen: Set<string>,
  placedTiles: Set<string>,
  cache?: ProjectionCache,
): RenderTree {
  if (seen.has(rec.nodeId))
    return leafOnly(rec.nodeId)
  seen.add(rec.nodeId)

  const kind = rec.kind || NodeKind.LEAF
  const rows = rec.gridRows
  const cols = rec.gridCols
  let children: readonly RenderTree[] = NO_CHILD_TREES

  if (kind === NodeKind.LEAF) {
    placedTiles.add(rec.nodeId)
  }
  else if (kind === NodeKind.SPLIT) {
    const sorted = (childIndex.get(rec.nodeId) ?? []).slice().sort((a, b) => {
      const c = cmpStr(a.position, b.position)
      return c !== 0
        ? c
        : cmpStr(a.nodeId, b.nodeId)
    })
    const built = sorted.map(child => buildTree(child, childIndex, seen, placedTiles, cache))
    if (built.length === 1 && built[0] !== undefined)
      return built[0]
    children = built
  }
  else if (kind === NodeKind.GRID && rows > 0 && cols > 0) {
    const grid = new Map<string, LayoutNode>()
    for (const c of childIndex.get(rec.nodeId) ?? []) {
      const existing = grid.get(c.position)
      if (!existing || cmpStr(c.nodeId, existing.nodeId) < 0)
        grid.set(c.position, c)
    }
    const cells: RenderTree[] = []
    for (let r = 0; r < rows; r++) {
      for (let col = 0; col < cols; col++) {
        const entry = grid.get(`${r},${col}`)
        cells.push(entry
          ? buildTree(entry, childIndex, seen, placedTiles, cache)
          : EMPTY_TREE)
      }
    }
    children = cells
  }

  const build = (): RenderTree => buildNodeTree(rec, kind, rows, cols, children)
  return cache
    ? cache.tree(rec.nodeId, rec, children, build)
    : build()
}

function buildNodeTree(
  rec: LayoutNode,
  kind: NodeKind,
  rows: number,
  cols: number,
  children: readonly RenderTree[],
): RenderTree {
  const isGrid = kind === NodeKind.GRID && rows > 0 && cols > 0
  return {
    nodeId: rec.nodeId,
    kind,
    direction: rec.direction,
    ratios: kind === NodeKind.SPLIT
      ? normalizeRatios(rec.ratios, children.length)
      : [...rec.ratios],
    rows,
    cols,
    rowRatios: isGrid && rec.rowRatios.length !== rows
      ? normalizeRatios(rec.rowRatios, rows)
      : [...rec.rowRatios],
    colRatios: isGrid && rec.colRatios.length !== cols
      ? normalizeRatios(rec.colRatios, cols)
      : [...rec.colRatios],
    children,
  }
}

export function ownershipHolds(state: LayoutState, workspaceId: string, chainAlive: boolean): boolean {
  return workspaceId !== '' && chainAlive && state.workspaces[workspaceId] !== undefined
}

export function placedTileChecker(state: LayoutState): (tileId: string) => boolean {
  const roots = registeredRoots(state)
  const cache = new Map<string, boolean>()
  return (tileId) => {
    let placed = cache.get(tileId)
    if (placed === undefined) {
      if (!tileIsLeaf(state, tileId)) {
        placed = false
      }
      else {
        const { workspaceId, alive } = resolveTileWorkspace(state, tileId, roots)
        placed = ownershipHolds(state, workspaceId, alive)
      }
      cache.set(tileId, placed)
    }
    return placed
  }
}

export function isPlacedTile(state: LayoutState, tileId: string): boolean {
  if (!tileIsLeaf(state, tileId))
    return false
  const { workspaceId, alive } = resolveTileWorkspace(state, tileId, registeredRoots(state))
  return ownershipHolds(state, workspaceId, alive)
}

function normalizeRatios(ratios: readonly number[], n: number): number[] {
  if (n <= 0)
    return []
  const out: number[] = Array.from<number>({ length: n }).fill(1.0 / n)
  for (let i = 0; i < n && i < ratios.length; i++) {
    const r = ratios[i]
    if (r !== undefined && Number.isFinite(r) && r >= 0)
      out[i] = r
  }
  return out
}

/** Maps the record of a tab to its row in `workspaceId`. */
export function renderedTabFrom(rec: LayoutTab, workspaceId: string): RenderedTab {
  return {
    workspaceId,
    tabType: rec.tabType,
    tabId: rec.tabId,
    workerId: rec.workerId,
    tileId: rec.tileId,
    position: rec.position,
    pinned: rec.pinned,
    displayMode: rec.displayMode,
    fileViewMode: rec.fileViewMode,
    fileDiffBase: rec.fileDiffBase,
    artifactViewMode: rec.artifactViewMode,
    parentTabId: rec.nativeRootAgentId
      ? undefined
      : rec.parentTabId,
    createdRev: rec.createdRev,
    parentRev: rec.parentRev,
    nativeRootAgentId: rec.nativeRootAgentId || undefined,
    attentionMode: rec.attentionMode,
  }
}

export function projectLayout(state: LayoutState, cache?: ProjectionCache): Projection {
  cache?.begin(state.userId)
  const roots = registeredRoots(state)
  const childIndex = buildChildIndex(state)
  const placedTiles = new Set<string>()
  const tileMemo = new Map<string, { workspaceId: string, alive: boolean }>()

  const resolveTile = (tileId: string): { workspaceId: string, alive: boolean } => {
    let res = tileMemo.get(tileId)
    if (!res) {
      res = resolveTileWorkspace(state, tileId, roots)
      tileMemo.set(tileId, res)
    }
    return res
  }

  const windowsByWorkspace = new Map<string, RenderedFloatingWindow[]>()
  for (const fw of Object.values(state.floatingWindows)) {
    if (state.workspaces[fw.workspaceId] === undefined)
      continue
    const innerTree = buildTreeFromRoot(state, fw.rootNodeId, childIndex, placedTiles, cache)
    const build = (): RenderedFloatingWindow => ({
      windowId: fw.windowId,
      x: fw.x,
      y: fw.y,
      width: fw.width,
      height: fw.height,
      opacity: fw.opacity,
      innerTree,
    })
    const rendered = cache
      ? cache.window(fw, innerTree, build)
      : build()
    const list = windowsByWorkspace.get(fw.workspaceId)
    if (list)
      list.push(rendered)
    else
      windowsByWorkspace.set(fw.workspaceId, [rendered])
  }
  for (const list of windowsByWorkspace.values())
    list.sort((a, b) => cmpStr(a.windowId, b.windowId))

  const workspaces = new Map<string, WorkspaceProjection>()
  for (const [wsId, ws] of Object.entries(state.workspaces)) {
    const mainTree = buildTreeFromRoot(state, ws.rootNodeId, childIndex, placedTiles, cache)
    const floatingWindows = windowsByWorkspace.get(wsId) ?? NO_WINDOWS
    const build = (windows: readonly RenderedFloatingWindow[]): WorkspaceProjection =>
      ({ workspaceId: wsId, mainTree, floatingWindows: windows })
    workspaces.set(wsId, cache
      ? cache.workspace(wsId, mainTree, floatingWindows, build)
      : build(floatingWindows))
  }

  const ownedRaw: RenderedTab[] = []
  const renderedRaw: RenderedTab[] = []
  for (const t of Object.values(state.tabs)) {
    const { workspaceId, alive } = resolveTile(t.tileId)
    if (!ownershipHolds(state, workspaceId, alive)) {
      cache?.retainTab(t.tabId)
      continue
    }
    const leaf = tileIsLeaf(state, t.tileId)
    const build = () => renderedTabFrom(t, workspaceId)
    const row = cache
      ? cache.tab(t, workspaceId, build)
      : build()
    ownedRaw.push(row)
    if (leaf)
      renderedRaw.push(row)
  }

  const byTabId = (rows: readonly RenderedTab[]): readonly RenderedTab[] =>
    rows.slice().sort((a, b) => cmpStr(a.tabId, b.tabId))
  const ownedTabs = cache
    ? cache.sortedTabs('owned', ownedRaw, byTabId)
    : byTabId(ownedRaw)
  const renderedTabs = cache
    ? cache.sortedTabs('rendered', renderedRaw, byTabId)
    : byTabId(renderedRaw)

  const build = (parts: ProjectionParts): Projection => ({ userId: state.userId, ...parts })
  return cache
    ? cache.commit(workspaces, ownedTabs, renderedTabs, placedTiles, build)
    : build({
        workspaces,
        ownedTabs,
        renderedTabs,
        placedTiles,
      })
}

export function createLayoutProjectionMemo(state: () => LayoutState | null): () => Projection | null {
  const cache = new ProjectionCache()
  return createMemo(() => {
    const s = state()
    if (!s) {
      cache.clear()
      return null
    }
    return projectLayout(s, cache)
  })
}

export function parentOf(state: LayoutState, nodeId: string): string {
  return state.nodes[nodeId]?.parentId ?? ''
}

export function descendantsLeavesFirst(
  state: LayoutState,
  nodeId: string,
  childIndex?: Map<string, LayoutNode[]>,
): string[] {
  const out: string[] = []
  const seen = new Set<string>()
  const idx = childIndex ?? buildChildIndex(state)
  visit(state, nodeId, idx, seen, out)
  return out
}

function visit(
  state: LayoutState,
  nodeId: string,
  childIndex: Map<string, LayoutNode[]>,
  seen: Set<string>,
  out: string[],
): void {
  if (seen.has(nodeId))
    return
  seen.add(nodeId)
  if (!state.nodes[nodeId])
    return
  for (const n of childIndex.get(nodeId) ?? [])
    visit(state, n.nodeId, childIndex, seen, out)
  out.push(nodeId)
}
