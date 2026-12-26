import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutCommandOutcome } from '~/lib/layout'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { SIDEBAR_TAB_PREFIX } from '~/components/shell/sectionDragUtils'
import { useCrossWorkspaceMove } from '~/components/shell/useCrossWorkspaceMove'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import {
  LayoutCommandCommittedSchema,
  LayoutCommandRejectedSchema,
  LayoutCommandRejectionReason,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { setLayoutBridge } from '~/lib/layout'
import { isFileTab } from '~/stores/tab.types'
import { deferred, flush } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestFloatingWindowStore, createTestLayoutStore, createTestTabStores } from '~/test-support/tabStores'

// No worker-RPC mocks: the move is layout-only, which is the property that makes
// it work with every worker offline. `~/api/workerRpc` is deliberately NOT in
// this module graph -- if it reappears, the import itself is the regression.

/** Tab key as the join builds it: `${type}:${id}` (type is the numeric TabType enum). */
function key(type: TabType, id: string): string {
  return `${type}:${id}`
}

const ACTIVE_WS = 'ws-active'
const ACTIVE_TILE = 'tile-active'
const TARGET_WS = 'ws-target'
const TARGET_TILE = 'tile-target'
const OTHER_WS = 'ws-other'
const OTHER_TILE = 'tile-other'

/**
 * Stand up the real stores over a bridge holding THREE workspaces, plus the
 * real move handler.
 *
 * The three exist so a move can be driven between any pair without one of them
 * being "the active workspace" — the distinction the refactor removed. Every
 * workspace's tabs come from the same projection, so a tab in `ws-other` is as
 * readable as one in `ws-active`, and the assertions below read them all
 * through the same `view`.
 */
function setup(activeWsId: string = ACTIVE_WS) {
  const harness = installTestLayoutBridge({ workspaceId: ACTIVE_WS, rootTileId: ACTIVE_TILE })
  seedWorkspace(harness, TARGET_WS, TARGET_TILE)
  seedWorkspace(harness, OTHER_WS, OTHER_TILE)
  const publisher = createCanonicalTabPublisher(harness)

  const stores = createTestTabStores(activeWsId)
  stores.layoutStore.setFocusedTile(ACTIVE_TILE)
  const floatingWindowStore = createTestFloatingWindowStore()
  const focusTile = vi.fn()
  const announceDetachedLinks = vi.fn()
  const ack = vi.fn()
  const attentionAck = { ack, pendingAckSeq: () => 0 }

  const { move } = useCrossWorkspaceMove({
    getActiveWorkspaceId: () => activeWsId,
    view: stores.view,
    selection: stores.selection,
    layoutStore: stores.layoutStore,
    floatingWindowStore,
    focusTile,
    announceDetachedLinks,
    attentionAck,
  })

  let seq = 0
  return {
    ...stores,
    harness,
    publisher,
    floatingWindowStore,
    focusTile,
    announceDetachedLinks,
    ack,
    move,
    add(type: TabType, id: string, tileId: string, meta: Record<string, unknown> = {}) {
      seq += 1
      addTestTab({
        type,
        id,
        tileId,
        position: `p${seq}`,
        workerId: 'w1',
      })
      if (Object.keys(meta).length > 0)
        stores.metadata.patch(id, meta)
    },
  }
}

describe('useCrossWorkspaceMove', () => {
  afterEach(() => {
    vi.clearAllMocks()
    setLayoutBridge(null)
  })

  it.each(['committed', 'rejected'] as const)('announces multiple detached links only after a %s move', async (result) => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        for (const tabId of ['parent', 'first-child', 'second-child']) {
          h.publisher.publish(TabType.AGENT, tabId, {
            workspaceId: ACTIVE_WS,
            tileId: ACTIVE_TILE,
            workerId: 'w1',
            position: tabId,
            parentTabId: tabId === 'parent'
              ? ''
              : 'parent',
          })
        }
        await flush()
        const reply = deferred<LayoutCommandOutcome>()
        const commit = vi.fn(async (_cmd: LayoutCommand) => reply.promise)
        h.harness.onCommit = commit

        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))

        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'first-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'second-child')?.parentTabId).toBe('')
        expect(h.focusTile).toHaveBeenCalledExactlyOnceWith(TARGET_TILE, TARGET_WS)
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(commit).toHaveBeenCalledTimes(1)
        expect(h.harness.pendingCommands).toHaveLength(1)
        expect(h.harness.pendingCommands[0]?.kind).toEqual({
          case: 'moveTab',
          value: expect.objectContaining({
            tab: expect.objectContaining({ tabType: TabType.AGENT, tabId: 'parent' }),
            targetTileId: TARGET_TILE,
            position: expect.any(String),
            clearSeparatedParents: true,
          }),
        })

        reply.resolve(result === 'committed'
          ? {
              kind: 'committed',
              value: create(LayoutCommandCommittedSchema, {}),
            }
          : {
              kind: 'rejected',
              reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE }),
            })
        await flush()
        await flush()

        if (result === 'committed') {
          expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(2)
        }
        else {
          expect(h.announceDetachedLinks).not.toHaveBeenCalled()
          expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(ACTIVE_WS)
          expect(h.view.getById(TabType.AGENT, 'first-child')?.parentTabId).toBe('parent')
          expect(h.view.getById(TabType.AGENT, 'second-child')?.parentTabId).toBe('parent')
        }
      }
      finally {
        dispose()
      }
    })
  })

  it('moves a tab to the target workspace focused tile and activates it there', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      // One tab, one place. The source workspace no longer lists it and the
      // target does — both read off the same projection, so there is no window
      // in which the two disagree.
      expect(h.view.forWorkspace(ACTIVE_WS).map(t => t.id)).toEqual([])
      expect(h.view.forWorkspace(TARGET_WS).map(t => t.id)).toEqual(['a1'])
      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(TARGET_TILE)
      expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'a1'))
      // Focus is filed under the DESTINATION workspace, not the one still on
      // screen: `setFocusedTile` keys by workspace, so passing the active one
      // would point this workspace at a tile outside its own tree and
      // `useFocusInvariant` would reset it to the first leaf.
      expect(h.focusTile).toHaveBeenCalledWith(TARGET_TILE, TARGET_WS)
      dispose()
    })
  })

  // The raw focus pointer has no liveness guarantee: only the active workspace's
  // focus is repaired by `useFocusInvariant`, so a destination the user last
  // visited before another client closed that tile keeps a dead id. Feeding it
  // to `tile_id` gets the batch rejected by the hub, which silently reverts the
  // optimistic move and drops the drag with no visible error. `focusedLeafIdFor`
  // is what makes that validation unforgettable rather than a caller's duty.
  it('ignores a remembered focus tile that is no longer a leaf in the target', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      // Pretend the user once focused a tile in TARGET_WS that has since gone.
      h.layoutStore.setFocusedTile('tile-that-was-closed', TARGET_WS)
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      // Falls through to the target's first real leaf rather than the ghost.
      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(TARGET_TILE)
      expect(h.focusTile).toHaveBeenCalledWith(TARGET_TILE, TARGET_WS)
      dispose()
    })
  })

  it('still prefers a remembered focus tile that IS a live leaf', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      // Split the target so it has a second real leaf to remember.
      const targetStore = createTestLayoutStore(TARGET_WS)
      const secondLeaf = targetStore.splitTile(TARGET_TILE, 'horizontal')!
      h.layoutStore.setFocusedTile(secondLeaf, TARGET_WS)
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(secondLeaf)
      dispose()
    })
  })

  it('carries the tab metadata across the move', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE, { title: 'Agent Olivia' })

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      // Metadata is keyed by tab id and has no workspace dimension, so a move
      // cannot lose it — there is nothing to copy between stores.
      const moved = h.view.getById(TabType.AGENT, 'a1')
      expect(moved?.title).toBe('Agent Olivia')
      expect(moved?.workerId).toBe('w1')
      expect(moved?.workspaceId).toBe(TARGET_WS)
      dispose()
    })
  })

  it('moves a FILE tab with its path intact and no worker round-trip', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.FILE, 'f1', ACTIVE_TILE, { filePath: '/repo/a.ts' })

      h.move(TARGET_WS, key(TabType.FILE, 'f1'))
      await flush()

      // The worker stores (user_id, tab_id) -> path with no workspace, so a
      // cross-workspace move touches nothing on it: the path row is already
      // correct wherever the CRDT puts the tab.
      const moved = h.view.getById(TabType.FILE, 'f1')
      expect(moved?.workspaceId).toBe(TARGET_WS)
      expect(moved && isFileTab(moved) && moved.filePath).toBe('/repo/a.ts')
      dispose()
    })
  })

  // The case the old implementation needed its whole isSourceActive /
  // isTargetActive fork for: neither end is the workspace on screen.
  it('moves a tab between two workspaces when NEITHER is the active one', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', OTHER_TILE)
      expect(h.view.getById(TabType.AGENT, 'a1')?.workspaceId).toBe(OTHER_WS)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.forWorkspace(OTHER_WS).map(t => t.id)).toEqual([])
      expect(h.view.forWorkspace(TARGET_WS).map(t => t.id)).toEqual(['a1'])
      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(TARGET_TILE)
      dispose()
    })
  })

  it('moves a tab from a non-active workspace INTO the active one', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', OTHER_TILE)

      h.move('__active__', key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.forWorkspace(ACTIVE_WS).map(t => t.id)).toEqual(['a1'])
      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(ACTIVE_TILE)
      expect(h.focusTile).toHaveBeenCalledWith(ACTIVE_TILE, ACTIVE_WS)
      dispose()
    })
  })

  it('is a no-op when source and target resolve to the same workspace', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(ACTIVE_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(ACTIVE_TILE)
      dispose()
    })
  })

  it('appends to the target tile rather than displacing what is there', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'existing', TARGET_TILE)
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      // Appended last: `positionAtInsertIdx` is called with the tile's current
      // length, so the arriving tab sorts after the resident one.
      expect(h.view.forTile(TARGET_TILE).map(t => t.id)).toEqual(['existing', 'a1'])
      dispose()
    })
  })

  it('lands on an explicit target tile when one is given', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      // `h.layoutStore` projects the ACTIVE workspace, so it cannot address a
      // tile in the target. A store scoped to the target workspace can — which
      // is itself the point: the tree is in the projection, so any workspace's
      // layout is reachable without switching to it.
      const secondTile = createTestLayoutStore(TARGET_WS).splitTile(TARGET_TILE, 'horizontal')!
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'), undefined, secondTile)
      await flush()

      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(secondTile)
      dispose()
    })
  })

  // The root fallback fires whenever the destination has no remembered focus —
  // dragging onto a sidebar row the user has never visited, or one whose focus
  // was never recorded. A workspace whose root has been split has a SPLIT at
  // `rootNodeId`, and tabs may only be anchored to LEAF nodes: emitting the
  // root id there produces a batch the hub rejects, which reverts the move and
  // silently drops the drag.
  it('lands on a leaf when the target workspace root is a split', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      // Split the target's root, then forget its focus so the fallback runs.
      const targetLayout = createTestLayoutStore(TARGET_WS)
      targetLayout.splitTile(TARGET_TILE, 'horizontal')
      const leaves = targetLayout.getAllTileIds()
      expect(leaves, 'the root is now a split with two leaves').toHaveLength(2)
      expect(leaves, 'and the root id is no longer a leaf').not.toContain(TARGET_TILE)

      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)
      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      const landedOn = h.view.getById(TabType.AGENT, 'a1')?.tileId
      expect(landedOn, 'the tab is anchored to a real leaf').toBeTruthy()
      expect(leaves).toContain(landedOn)
      dispose()
    })
  })

  it('does nothing when the dragged key names no tab', async () => {
    await createRoot(async (dispose) => {
      const h = setup()

      h.move(TARGET_WS, key(TabType.AGENT, 'ghost'))
      await flush()

      expect(h.view.forWorkspace(TARGET_WS)).toEqual([])
      dispose()
    })
  })

  // The whole point of dropping the worker RPC: a tab whose worker is offline
  // (or gone entirely) still moves. There is no RPC to fail, so there is no
  // "the tab never moved" toast and nothing to unwind -- the CRDT is the only
  // place a tab's workspace lives, and the worker learns nothing because it
  // stores nothing.
  it('moves a tab whose worker is unreachable', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.forWorkspace(ACTIVE_WS)).toEqual([])
      expect(h.view.getById(TabType.AGENT, 'a1')?.workspaceId).toBe(TARGET_WS)
      dispose()
    })
  })

  // The move used to be gated on a worker RPC that a worker-less tab skipped;
  // now there is no branch at all, so a tab the projection carries without a
  // worker moves like any other.
  it('moves a tab that names no worker', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: ACTIVE_TILE,
        position: 'p1',
      })

      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.getById(TabType.AGENT, 'a1')?.workspaceId).toBe(TARGET_WS)
      dispose()
    })
  })

  it('defers focus, selection, floating-window cleanup, and prior-attention ack until Hub confirms when a cross-workspace move detaches a DELEGATED tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        const { windowId, tileId: floatingTileId } = h.floatingWindowStore.addWindow()!
        h.harness.ackPending()
        addTestTab({ type: TabType.AGENT, id: 'resident', tileId: TARGET_TILE, position: 'a', workerId: 'w1' })
        h.selection.setActiveById(TabType.AGENT, 'resident')
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))

        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: ACTIVE_TILE, position: 'a', workerId: 'w1' })
        addTestTab({
          type: TabType.AGENT,
          id: 'child',
          tileId: floatingTileId,
          position: 'b',
          workerId: 'w1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })
        h.metadata.patch('child', { attentionSeq: 7n, ackSeq: 2n })
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()

        const reply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = vi.fn(async () => reply.promise)

        h.move(TARGET_WS, key(TabType.AGENT, 'child'))

        // Before Hub confirms: no premature focus, selection change, window disposal, or attention ack.
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.ack).not.toHaveBeenCalled()

        // Reject first: focus, destination selection, source floating window, and attention stay untouched.
        reply.resolve({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
          }),
        })
        await flush()
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.view.getById(TabType.AGENT, 'child')?.attentionMode).toBe(TabAttentionMode.DELEGATED)
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(h.ack).not.toHaveBeenCalled()

        // Now commit: focus, destination activation, emptied window removal, announcement, and prior-attention ack all run.
        h.harness.onCommit = vi.fn(async () => ({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, { rev: 2n }),
        }))
        h.move(TARGET_WS, key(TabType.AGENT, 'child'))
        await flush()
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'child')?.attentionMode).toBe(TabAttentionMode.NORMAL)
        expect(h.focusTile).toHaveBeenCalledExactlyOnceWith(TARGET_TILE, TARGET_WS)
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'child'))
        expect(h.floatingWindowStore.getWindow(windowId)).toBeNull()
        expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(1)
        expect(h.ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'agent', tabId: 'child' }, 7)
      }
      finally {
        dispose()
      }
    })
  })

  it('defers focus, selection, floating-window cleanup, and child attention ack until Hub confirms when moving a parent with a DELEGATED child', async () => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        const { windowId, tileId: floatingTileId } = h.floatingWindowStore.addWindow()!
        h.harness.ackPending()
        addTestTab({ type: TabType.AGENT, id: 'resident', tileId: TARGET_TILE, position: 'a', workerId: 'w1' })
        h.selection.setActiveById(TabType.AGENT, 'resident')
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))

        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: floatingTileId, position: 'a', workerId: 'w1' })
        addTestTab({
          type: TabType.AGENT,
          id: 'delegated-child',
          tileId: ACTIVE_TILE,
          position: 'b',
          workerId: 'w1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })
        addTestTab({
          type: TabType.AGENT,
          id: 'muted-child',
          tileId: ACTIVE_TILE,
          position: 'c',
          workerId: 'w1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.MUTED,
        })
        h.metadata.patch('delegated-child', { attentionSeq: 9n, ackSeq: 3n })
        h.metadata.patch('muted-child', { attentionSeq: 5n, ackSeq: 0n })
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()

        const reply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = vi.fn(async () => reply.promise)

        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))

        // Before Hub confirms: nothing mutates speculatively.
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.ack).not.toHaveBeenCalled()

        // Reject first: parent, children, focus, selection, floating window, and attention remain untouched.
        reply.resolve({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
          }),
        })
        await flush()
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))
        expect(h.floatingWindowStore.getWindow(windowId)).not.toBeNull()
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.parentTabId).toBe('parent')
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.attentionMode).toBe(TabAttentionMode.DELEGATED)
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.parentTabId).toBe('parent')
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(h.ack).not.toHaveBeenCalled()

        // Now commit: parent activates in destination, emptied floating window disappears, and only the detached DELEGATED child is acked.
        h.harness.onCommit = vi.fn(async () => ({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, { rev: 2n }),
        }))
        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))
        await flush()
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.attentionMode).toBe(TabAttentionMode.NORMAL)
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(h.focusTile).toHaveBeenCalledExactlyOnceWith(TARGET_TILE, TARGET_WS)
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'parent'))
        expect(h.floatingWindowStore.getWindow(windowId)).toBeNull()
        expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(2)
        expect(h.ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'agent', tabId: 'delegated-child' }, 9)
      }
      finally {
        dispose()
      }
    })
  })
})

describe('sidebar tab drag ID parsing', () => {
  it('should correctly encode sidebar tab draggable ID', () => {
    const wsId = 'ws-123'
    const tabType = TabType.AGENT
    const tabId = 'agent-456'
    const id = `${SIDEBAR_TAB_PREFIX}${wsId}:${tabType}:${tabId}`

    expect(id).toBe('sidebar-tab:ws-123:1:agent-456')
    expect(id.startsWith(SIDEBAR_TAB_PREFIX)).toBe(true)
  })

  it('should parse workspace ID and tab key from sidebar tab ID', () => {
    const id = `${SIDEBAR_TAB_PREFIX}ws-abc:${TabType.TERMINAL}:term-def`
    const rest = id.slice(SIDEBAR_TAB_PREFIX.length)
    const colonIdx = rest.indexOf(':')
    const wsId = rest.slice(0, colonIdx)
    const realTabKey = rest.slice(colonIdx + 1)

    expect(wsId).toBe('ws-abc')
    expect(realTabKey).toBe(`${TabType.TERMINAL}:term-def`)
  })

  it('should distinguish sidebar tab drags from tabbar tab drags', () => {
    const sidebarId = `${SIDEBAR_TAB_PREFIX}ws-1:1:agent-1`
    const tabbarId = '1:agent-1'

    expect(sidebarId.startsWith(SIDEBAR_TAB_PREFIX)).toBe(true)
    expect(tabbarId.startsWith(SIDEBAR_TAB_PREFIX)).toBe(false)
    expect(sidebarId.startsWith('ws-')).toBe(false) // should not be confused with workspace drag
  })
})
