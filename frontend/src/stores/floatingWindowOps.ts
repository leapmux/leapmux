import type { DraftTabStore } from './draftTabs.store'
import type { Tab } from './tab.types'
import type { TilePlacement } from './tilePlacement'
import type { LayoutBridge, LayoutCommandOutcome } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import {
  AddFloatingWindowCommandSchema,
  LayoutCommandSchema,
  UpdateFloatingWindowCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { projectLayoutCommand } from '~/lib/layout'
import { generateId } from '~/lib/sync/id'
import { submitLayout } from './layoutOps'
import { mainSplitCleanupId } from './tileOps'

export function emitAddFloatingWindow(
  bridge: LayoutBridge,
  geometry: { x: number, y: number, width: number, height: number, opacity?: number },
  initialTab?: Tab,
  placement?: TilePlacement,
  drafts?: DraftTabStore,
  onSettled?: (outcome: LayoutCommandOutcome) => void,
): { windowId: string, rootTileId: string } | null {
  const wsId = bridge.workspaceId()
  if (!wsId)
    return null
  const windowId = generateId()
  const rootTileId = generateId()
  const opacity = geometry.opacity ?? 1
  const state = bridge.speculativeState()
  if (!state || (initialTab && (!initialTab.tileId || initialTab.workspaceId !== wsId)))
    return null
  const source = initialTab?.tileId
  const cleanupMainParentSplitId = source && mainSplitCleanupId(state, source, !!drafts?.hasLiveDraftsOnTile(source))
  const cmd = create(LayoutCommandSchema, {
    kind: {
      case: 'addFloatingWindow',
      value: create(AddFloatingWindowCommandSchema, {
        windowId,
        workspaceId: wsId,
        rootNodeId: rootTileId,
        ...(source && initialTab && {
          popOut: {
            sourceTileId: source,
            initialTab: { tabId: initialTab.id, tabType: initialTab.type },
            ...(cleanupMainParentSplitId && { cleanupMainParentSplitId }),
          },
        }),
        x: geometry.x,
        y: geometry.y,
        width: geometry.width,
        height: geometry.height,
        opacity,
      }),
    },
  })
  if (initialTab) {
    const projected = projectLayoutCommand(state, cmd)
    if (!projected.accepted)
      return null
    submitLayout(bridge, cmd, placement, new Map(projected.effects?.promotions.map(p => [p.fromTileId, p.toTileId])), { drafts, onSettled })
  }
  else {
    bridge.enqueue(cmd)
  }
  return { windowId, rootTileId }
}

function emitUpdateFloatingWindow(
  bridge: LayoutBridge,
  windowId: string,
  coalescePrefix: string,
  patch: { x?: number, y?: number, width?: number, height?: number, opacity?: number },
): void {
  bridge.enqueue(create(LayoutCommandSchema, {
    kind: {
      case: 'updateFloatingWindow',
      value: create(UpdateFloatingWindowCommandSchema, { windowId, ...patch }),
    },
  }), { coalesceKey: `${coalescePrefix}:${windowId}` })
}

export function emitUpdatePosition(bridge: LayoutBridge, windowId: string, x: number, y: number): void {
  emitUpdateFloatingWindow(bridge, windowId, 'fw-pos', { x, y })
}

export function emitUpdateGeometry(
  bridge: LayoutBridge,
  windowId: string,
  x: number,
  y: number,
  width: number,
  height: number,
): void {
  emitUpdateFloatingWindow(bridge, windowId, 'fw-geom', { x, y, width, height })
}

export function emitUpdateOpacity(bridge: LayoutBridge, windowId: string, opacity: number): void {
  emitUpdateFloatingWindow(bridge, windowId, 'fw-opacity', { opacity })
}
