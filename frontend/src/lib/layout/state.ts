import type { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import type {
  LayoutFloatingWindowRecord,
  LayoutNodeRecord,
  LayoutStateSnapshot,
  LayoutTabRecord,
  NodeKind,
  WorkspaceLayoutSummary,
} from '~/generated/proto/leapmux/v1/layout_pb'
import type {
  TabArtifactViewMode,
  TabAttentionMode,
  TabDisplayMode,
  TabFileDiffBase,
  TabFileViewMode,
} from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'

export interface LayoutCheckoutPin {
  readonly pinId: string
  readonly workerId: string
}

export interface LayoutLocation {
  readonly workerId: string
  readonly locationId: Uint8Array
}

export function locationKey(id: Uint8Array): string {
  return String.fromCharCode(...id)
}

export interface LayoutWorkspace {
  readonly locationsArranged: boolean
  readonly locationRanks: readonly LayoutLocation[]
  readonly workspaceId: string
  readonly rootNodeId: string
  readonly pins: readonly LayoutCheckoutPin[]
}

export interface LayoutNode {
  readonly nodeId: string
  readonly workspaceId: string
  readonly kind: NodeKind
  readonly parentId: string
  readonly position: string
  readonly direction: SplitDirection
  readonly ratios: readonly number[]
  readonly gridRows: number
  readonly gridCols: number
  readonly rowRatios: readonly number[]
  readonly colRatios: readonly number[]
}

export interface LayoutFloatingWindow {
  readonly windowId: string
  readonly workspaceId: string
  readonly rootNodeId: string
  readonly x: number
  readonly y: number
  readonly width: number
  readonly height: number
  readonly opacity: number
}

export interface LayoutTab {
  readonly tabType: TabType
  readonly tabId: string
  readonly workspaceId: string
  readonly tileId: string
  readonly workerId: string
  readonly position: string
  readonly pinned: boolean
  readonly parentTabId: string
  readonly createdRev: bigint
  readonly parentRev: bigint
  readonly nativeRootAgentId: string
  readonly attentionMode: TabAttentionMode
  readonly displayMode?: TabDisplayMode | undefined
  readonly fileViewMode?: TabFileViewMode | undefined
  readonly fileDiffBase?: TabFileDiffBase | undefined
  readonly artifactViewMode?: TabArtifactViewMode | undefined
}

/**
 * Immutable normalized client layout state decoded from `LayoutStateSnapshot`
 * and evolved optimistically by `applyLayoutCommand`.
 */
export interface LayoutState {
  readonly userId: string
  readonly rev: bigint
  readonly workspaces: Readonly<Record<string, LayoutWorkspace>>
  readonly nodes: Readonly<Record<string, LayoutNode>>
  readonly floatingWindows: Readonly<Record<string, LayoutFloatingWindow>>
  readonly tabs: Readonly<Record<string, LayoutTab>>
}

export function emptyLayoutState(userId = ''): LayoutState {
  return {
    userId,
    rev: 0n,
    workspaces: {},
    nodes: {},
    floatingWindows: {},
    tabs: {},
  }
}

/** Order pinned tabs before unpinned tabs. An absent `pinned` means unpinned. */
export function comparePinnedFirst(
  a: { readonly pinned?: boolean | undefined },
  b: { readonly pinned?: boolean | undefined },
): number {
  return Number(b.pinned ?? false) - Number(a.pinned ?? false)
}

export function workspaceFromProto(rec: WorkspaceLayoutSummary): LayoutWorkspace {
  return {
    workspaceId: rec.workspaceId,
    rootNodeId: rec.rootNodeId,
    locationsArranged: rec.locationsArranged,
    locationRanks: rec.locationRanks.map(({ workerId, locationId }) => ({ workerId, locationId })),
    pins: rec.pins.map(p => ({ pinId: p.pinId, workerId: p.workerId })),
  }
}

export function nodeFromProto(rec: LayoutNodeRecord): LayoutNode {
  return {
    nodeId: rec.nodeId,
    workspaceId: rec.workspaceId,
    kind: rec.kind,
    parentId: rec.parentId,
    position: rec.position,
    direction: rec.direction,
    ratios: [...rec.ratios],
    gridRows: rec.gridRows,
    gridCols: rec.gridCols,
    rowRatios: [...rec.rowRatios],
    colRatios: [...rec.colRatios],
  }
}

export function floatingWindowFromProto(rec: LayoutFloatingWindowRecord): LayoutFloatingWindow {
  return {
    windowId: rec.windowId,
    workspaceId: rec.workspaceId,
    rootNodeId: rec.rootNodeId,
    x: rec.x,
    y: rec.y,
    width: rec.width,
    height: rec.height,
    opacity: rec.opacity,
  }
}

export function tabFromProto(rec: LayoutTabRecord): LayoutTab | null {
  const tabId = rec.tab?.tabId ?? ''
  if (!tabId)
    return null
  return {
    tabType: rec.tab!.tabType,
    tabId,
    workspaceId: rec.workspaceId,
    tileId: rec.tileId,
    workerId: rec.workerId,
    position: rec.position,
    pinned: rec.pinned,
    parentTabId: rec.parentTabId,
    createdRev: rec.createdRev,
    parentRev: rec.parentRev,
    nativeRootAgentId: rec.nativeRootAgentId,
    attentionMode: effectiveTabAttentionMode({ attentionMode: rec.attentionMode }),
    displayMode: rec.displayMode,
    fileViewMode: rec.fileViewMode,
    fileDiffBase: rec.fileDiffBase,
    artifactViewMode: rec.artifactViewMode,
  }
}

export function layoutStateFromSnapshot(snapshot: LayoutStateSnapshot): LayoutState {
  const workspaces: Record<string, LayoutWorkspace> = {}
  for (const ws of snapshot.workspaces) {
    if (ws.workspaceId)
      workspaces[ws.workspaceId] = workspaceFromProto(ws)
  }

  const nodes: Record<string, LayoutNode> = {}
  for (const n of snapshot.nodes) {
    if (n.nodeId)
      nodes[n.nodeId] = nodeFromProto(n)
  }

  const floatingWindows: Record<string, LayoutFloatingWindow> = {}
  for (const fw of snapshot.floatingWindows) {
    if (fw.windowId)
      floatingWindows[fw.windowId] = floatingWindowFromProto(fw)
  }

  const tabs: Record<string, LayoutTab> = {}
  for (const t of snapshot.tabs) {
    const parsed = tabFromProto(t)
    if (parsed)
      tabs[parsed.tabId] = parsed
  }

  return {
    userId: snapshot.userId,
    rev: snapshot.rev,
    workspaces,
    nodes,
    floatingWindows,
    tabs,
  }
}

function ofWorkspace<T extends { readonly workspaceId: string }>(records: Readonly<Record<string, T>>, workspaceId: string): Record<string, T> {
  return Object.fromEntries(Object.entries(records).filter(([, record]) => record.workspaceId === workspaceId))
}

/** The part of a layout that belongs to one workspace. */
export function sliceLayoutState(state: LayoutState, workspaceId: string): LayoutState {
  return {
    userId: state.userId,
    rev: state.rev,
    workspaces: ofWorkspace(state.workspaces, workspaceId),
    nodes: ofWorkspace(state.nodes, workspaceId),
    floatingWindows: ofWorkspace(state.floatingWindows, workspaceId),
    tabs: ofWorkspace(state.tabs, workspaceId),
  }
}

/** A newer section list can archive a workspace before the stream removes its old graph. */
export function withArchivedLayouts(live: LayoutState | null, archived: readonly LayoutState[], archivedIds?: ReadonlySet<string>): LayoutState | null {
  if (!live)
    return null
  const stale = archivedIds && Object.keys(live.workspaces).some(id => archivedIds.has(id))
  const active = <T extends { workspaceId: string }>(rows: Readonly<Record<string, T>>) => stale
    ? Object.fromEntries(Object.entries(rows).filter(([, row]) => !archivedIds.has(row.workspaceId)))
    : rows
  const workspaces = active(live.workspaces)
  const added = archived.filter(layout => layout.userId === live.userId && !Object.keys(layout.workspaces).some(id => workspaces[id]))
  if (!stale && added.length === 0)
    return live
  // A transferred tab always belongs to the live destination.
  return {
    userId: live.userId,
    rev: live.rev,
    workspaces: Object.assign({}, ...added.map(layout => layout.workspaces), workspaces),
    nodes: Object.assign({}, ...added.map(layout => layout.nodes), active(live.nodes)),
    floatingWindows: Object.assign({}, ...added.map(layout => layout.floatingWindows), active(live.floatingWindows)),
    tabs: Object.assign({}, ...added.map(layout => layout.tabs), active(live.tabs)),
  }
}
