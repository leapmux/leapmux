import type { LayoutState, LayoutTab } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutStateSnapshotSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'

/** Builds an unpinned agent tab at the root of `ws-1`, with `overrides`. */
export function makeLayoutTab(overrides: Partial<LayoutTab> & Pick<LayoutTab, 'tabId'>): LayoutTab {
  return {
    tabType: TabType.AGENT,
    workspaceId: 'ws-1',
    tileId: 'root-1',
    workerId: 'w-1',
    position: 'n',
    pinned: false,
    parentTabId: '',
    createdRev: 0n,
    parentRev: 1n,
    nativeRootAgentId: '',
    attentionMode: TabAttentionMode.NORMAL,
    ...overrides,
  }
}

/** The snapshot that the Hub sends for `state`. */
export function snapshotFromLayoutState(state: LayoutState | null | undefined) {
  if (!state)
    return undefined
  return create(LayoutStateSnapshotSchema, {
    userId: state.userId,
    rev: state.rev,
    workspaces: Object.values(state.workspaces).map(ws => ({
      workspaceId: ws.workspaceId,
      rootNodeId: ws.rootNodeId,
      locationsArranged: ws.locationsArranged,
      locationRanks: [...ws.locationRanks],
      pins: (ws.pins ?? []).map(p => ({ pinId: p.pinId, workerId: p.workerId })),
    })),
    nodes: Object.values(state.nodes).map(n => ({
      nodeId: n.nodeId,
      workspaceId: n.workspaceId,
      kind: n.kind,
      parentId: n.parentId,
      position: n.position,
      direction: n.direction ?? 0,
      ratios: [...n.ratios],
      gridRows: n.gridRows,
      gridCols: n.gridCols,
      rowRatios: [...n.rowRatios],
      colRatios: [...n.colRatios],
    })),
    floatingWindows: Object.values(state.floatingWindows).map(fw => ({
      windowId: fw.windowId,
      workspaceId: fw.workspaceId,
      rootNodeId: fw.rootNodeId,
      x: fw.x,
      y: fw.y,
      width: fw.width,
      height: fw.height,
      opacity: fw.opacity,
    })),
    tabs: Object.values(state.tabs).map(t => ({
      tab: { tabType: t.tabType, tabId: t.tabId },
      workspaceId: t.workspaceId,
      tileId: t.tileId,
      workerId: t.workerId,
      position: t.position,
      pinned: t.pinned,
      parentTabId: t.parentTabId,
      createdRev: t.createdRev,
      parentRev: t.parentRev,
      nativeRootAgentId: t.nativeRootAgentId,
      attentionMode: t.attentionMode,
      ...(t.displayMode !== undefined
        ? { displayMode: t.displayMode }
        : {}),
      ...(t.fileViewMode !== undefined
        ? { fileViewMode: t.fileViewMode }
        : {}),
      ...(t.fileDiffBase !== undefined
        ? { fileDiffBase: t.fileDiffBase }
        : {}),
      ...(t.artifactViewMode !== undefined
        ? { artifactViewMode: t.artifactViewMode }
        : {}),
    })),
  })
}
