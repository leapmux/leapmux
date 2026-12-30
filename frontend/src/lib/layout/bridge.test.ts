import type { LayoutBridge } from './bridge'
import { create } from '@bufbuild/protobuf'
import { createComputed, createRoot } from 'solid-js'
import { afterEach, describe, expect, it } from 'vitest'
import { SplitDirection } from '~/generated/proto/leapmux/v1/common_pb'
import {
  AddFloatingWindowCommandSchema,
  GridCellSeedSchema,
  LayoutCommandSchema,
  MakeGridCommandSchema,
  ReplaceGridWithLeafCommandSchema,
  SplitTileCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import {
  commandTouchesWorkspacePlacement,
  extractCreatedTileIds,
  getLayoutBridge,
  setLayoutBridge,
  withLayoutBridge,
  withLayoutBridgeAndState,
} from './bridge'
import { emptyLayoutState } from './state'

describe('layout bridge', () => {
  afterEach(() => {
    setLayoutBridge(null)
  })

  it('notifies Solid observers when bridge is installed or cleared', () => {
    setLayoutBridge(null)
    createRoot((dispose) => {
      const seen: boolean[] = []
      createComputed(() => {
        seen.push(getLayoutBridge() !== null)
      })
      expect(seen).toEqual([false])

      const stub: LayoutBridge = {
        workspaceId: () => 'ws-1',
        confirmedState: () => emptyLayoutState('u-1'),
        speculativeState: () => emptyLayoutState('u-1'),
        enqueue: () => 1,
        commit: async () => ({ kind: 'unknown', idempotencyKey: 'k' }),
        submitConfirmed: async () => ({ kind: 'unknown', idempotencyKey: 'k' }),
        flushNow: () => {},
        steps: () => [],
        awaitPlacement: () => undefined,
      }
      setLayoutBridge(stub)
      expect(seen).toEqual([false, true])
      expect(withLayoutBridge(b => b.workspaceId(), null)).toBe('ws-1')
      expect(withLayoutBridgeAndState(stub, s => s.userId, '')).toBe('u-1')

      setLayoutBridge(null)
      expect(seen).toEqual([false, true, false])
      expect(withLayoutBridge(b => b.workspaceId(), 'fallback')).toBe('fallback')
      dispose()
    })
  })

  it('extracts created tile IDs for all tile-creating commands', () => {
    expect(extractCreatedTileIds(create(LayoutCommandSchema, {
      kind: {
        case: 'splitTile',
        value: create(SplitTileCommandSchema, {
          tileId: 'root',
          direction: SplitDirection.VERTICAL,
          childAId: 'a',
          childBId: 'b',
        }),
      },
    }))).toEqual(['a', 'b'])

    expect(extractCreatedTileIds(create(LayoutCommandSchema, {
      kind: {
        case: 'makeGrid',
        value: create(MakeGridCommandSchema, {
          tileId: 'root',
          rows: 1,
          cols: 2,
          cells: [
            create(GridCellSeedSchema, { nodeId: 'c0', position: '0,0' }),
            create(GridCellSeedSchema, { nodeId: 'c1', position: '0,1' }),
          ],
        }),
      },
    }))).toEqual(['c0', 'c1'])

    expect(extractCreatedTileIds(create(LayoutCommandSchema, {
      kind: {
        case: 'replaceGridWithLeaf',
        value: create(ReplaceGridWithLeafCommandSchema, {
          gridNodeId: 'g',
          replacementLeafId: 'leaf-new',
        }),
      },
    }))).toEqual(['leaf-new'])

    expect(extractCreatedTileIds(create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, {
          windowId: 'fw',
          workspaceId: 'ws',
          rootNodeId: 'fw-root',
          x: 0,
          y: 0,
          width: 200,
          height: 200,
          opacity: 1,
        }),
      },
    }))).toEqual(['fw-root'])
  })

  it('detects placement-affecting commands for a workspace', () => {
    const addFw = create(LayoutCommandSchema, {
      kind: {
        case: 'addFloatingWindow',
        value: create(AddFloatingWindowCommandSchema, { workspaceId: 'ws-1', windowId: 'fw', rootNodeId: 'r' }),
      },
    })
    expect(commandTouchesWorkspacePlacement(addFw, 'ws-1', null)).toBe(true)
    expect(commandTouchesWorkspacePlacement(addFw, 'ws-2', null)).toBe(false)
  })
})
