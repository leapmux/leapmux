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

export interface LayoutWorkspace {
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
