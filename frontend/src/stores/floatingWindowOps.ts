import type { DraftTabStore } from './draftTabs.store'
import type { LayoutBridge } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import {
  AddFloatingWindowCommandSchema,
  LayoutCommandSchema,
  UpdateFloatingWindowCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { descendantsLeavesFirst, parentOf, withLayoutBridgeAndState } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { emitReplaceGridWithLeaf, remapRemovedNodes, submitLayout } from './layoutOps'
import { buildCloseFloatingWindowCommand } from './tileOps'

export function emitAddFloatingWindow(
  bridge: LayoutBridge,
  geometry: { x: number, y: number, width: number, height: number, opacity?: number },
): { windowId: string, rootTileId: string } | null {
  const wsId = bridge.workspaceId()
  if (!wsId)
    return null
  const windowId = generateId()
  const rootTileId = generateId()
  const opacity = geometry.opacity ?? 1
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'addFloatingWindow',
      value: create(AddFloatingWindowCommandSchema, {
        windowId,
        workspaceId: wsId,
        rootNodeId: rootTileId,
        x: geometry.x,
        y: geometry.y,
        width: geometry.width,
        height: geometry.height,
        opacity,
      }),
    },
  }))
  return { windowId, rootTileId }
}

export function emitRemoveFloatingWindow(
  bridge: LayoutBridge,
  windowId: string,
  drafts?: DraftTabStore,
  destination?: string,
): void {
  withLayoutBridgeAndState(bridge, (state) => {
    const fw = state.floatingWindows[windowId]
    if (!fw)
      return
    const removedNodeIds = fw.rootNodeId
      ? descendantsLeavesFirst(state, fw.rootNodeId)
      : []
    const cmd = buildCloseFloatingWindowCommand(windowId)
    submitLayout(bridge, cmd, drafts, destination
      ? remapRemovedNodes(removedNodeIds, destination)
      : new Map())
  }, undefined as void)
}

export function emitUpdatePosition(bridge: LayoutBridge, windowId: string, x: number, y: number): void {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateFloatingWindow',
      value: create(UpdateFloatingWindowCommandSchema, { windowId, x, y }),
    },
  }), { coalesceKey: `fw-pos:${windowId}` })
}

export function emitUpdateGeometry(
  bridge: LayoutBridge,
  windowId: string,
  x: number,
  y: number,
  width: number,
  height: number,
): void {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateFloatingWindow',
      value: create(UpdateFloatingWindowCommandSchema, { windowId, x, y, width, height }),
    },
  }), { coalesceKey: `fw-geom:${windowId}` })
}

export function emitUpdateOpacity(bridge: LayoutBridge, windowId: string, opacity: number): void {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateFloatingWindow',
      value: create(UpdateFloatingWindowCommandSchema, { windowId, opacity }),
    },
  }), { coalesceKey: `fw-opacity:${windowId}` })
}

export function emitFwReplaceGridWithLeaf(bridge: LayoutBridge, gridId: string, drafts?: DraftTabStore): string | null {
  return withLayoutBridgeAndState(bridge, state => parentOf(state, gridId) === ''
    ? null
    : emitReplaceGridWithLeaf(bridge, gridId, drafts), null)
}
