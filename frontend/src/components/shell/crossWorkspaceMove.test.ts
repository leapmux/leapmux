import type { LayoutCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutCommandOutcome } from '~/lib/layout'
import type { LayoutCommitOptions } from '~/lib/layout/bridge'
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
  LayoutCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { setLayoutBridge } from '~/lib/layout'
import { emitSplitTile } from '~/stores/layoutOps'
import { isFileTab } from '~/stores/tab.types'
import { useConfirmedAttentionPromotionAck } from '~/stores/tabOps'
import { deferred, flush, settle } from '~/test-support/async'
import { addTestTab, installTestLayoutBridge, seedWorkspace } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestLayoutStore, createTestTabStores } from '~/test-support/tabStores'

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
  const focusTile = vi.fn((tileId: string, workspaceId?: string) => stores.layoutStore.setFocusedTile(tileId, workspaceId))
  const announceDetachedLinks = vi.fn()
  const ack = vi.fn()
  const attentionAck = { ack, pendingAckSeq: () => 0 }
  useConfirmedAttentionPromotionAck({
    confirmedState: harness.bridge.confirmedState,
    metadata: stores.metadata,
    attentionAck,
  })

  const { move } = useCrossWorkspaceMove({
    getActiveWorkspaceId: () => activeWsId,
    view: stores.view,
    selection: stores.selection,
    layoutStore: stores.layoutStore,
    floatingWindowStore: stores.floatingWindowStore,
    focusTile,
    announceDetachedLinks,
  })

  let seq = 0
  return {
    ...stores,
    harness,
    publisher,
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

  it.each([false, true])('adopts only the arriving selection still valid after a newer layout (same workspace %s)', sameWorkspace => createRoot(async (dispose) => {
    try {
      const h = setup()
      const otherTile = sameWorkspace ? emitSplitTile(h.harness.bridge, TARGET_TILE, 'horizontal')!.childB : OTHER_TILE
      h.harness.ackPending()
      const targetTile = h.layoutStore.firstLeafIdFor(TARGET_WS)!
      h.add(TabType.AGENT, 'moving', ACTIVE_TILE)
      h.add(TabType.AGENT, 'mru', targetTile)
      h.add(TabType.AGENT, 'remembered', targetTile)
      h.selection.setActiveById(TabType.AGENT, 'remembered')
      h.metadata.touchMru('mru')
      const reply = deferred<LayoutCommandOutcome>()
      h.harness.onCommit = () => reply.promise

      h.move(TARGET_WS, key(TabType.AGENT, 'moving'))
      expect(h.selection.activeKeyForTile(targetTile)).toBe(key(TabType.AGENT, 'moving'))
      h.harness.ackPending()
      h.harness.applyRemoteCommand(create(LayoutCommandSchema, {
        kind: {
          case: 'moveTab',
          value: {
            tab: { tabType: TabType.AGENT, tabId: 'moving' },
            sourceWorkspaceId: TARGET_WS,
            sourceTileId: targetTile,
            targetWorkspaceId: sameWorkspace ? TARGET_WS : OTHER_WS,
            targetTileId: otherTile,
          },
        },
      }))
      expect(h.view.getAgentTab('moving')?.tileId).toBe(otherTile)
      reply.resolve({ kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n }) })
      await settle()

      const expectedWorkspace = key(TabType.AGENT, sameWorkspace ? 'moving' : 'remembered')
      expect.soft(h.selection.state.activeByWorkspace[TARGET_WS]).toBe(expectedWorkspace)
      expect.soft(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(expectedWorkspace)
      expect.soft(h.selection.state.activeByTile[targetTile]).toBe(key(TabType.AGENT, 'remembered'))
      expect(h.selection.activeKeyForTile(targetTile)).toBe(key(TabType.AGENT, 'remembered'))
    }
    finally {
      dispose()
    }
  }))

  it('keeps destination selection projected until the committed move has layout coverage', () => createRoot(async (dispose) => {
    try {
      const h = setup()
      h.add(TabType.AGENT, 'moving', ACTIVE_TILE)
      h.add(TabType.AGENT, 'remembered', TARGET_TILE)
      h.selection.setActiveById(TabType.AGENT, 'remembered')
      const commit = h.harness.bridge.commit
      let onCovered: LayoutCommitOptions['onSettled']
      using _commit = vi.spyOn(h.harness.bridge, 'commit').mockImplementation((command, opts) => {
        const { onSettled, ...options } = opts ?? {}
        onCovered = onSettled
        return commit(command, options)
      })

      h.move(TARGET_WS, key(TabType.AGENT, 'moving'))
      await settle()

      const moving = key(TabType.AGENT, 'moving')
      expect.soft(h.selection.activeKeyForTile(TARGET_TILE)).toBe(moving)
      expect.soft(h.selection.hasPendingSelection(TARGET_WS)).toBe(true)
      expect.soft(h.selection.state.activeByTile[TARGET_TILE]).toBe(key(TabType.AGENT, 'remembered'))
      onCovered?.({ kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 2n }) })
      expect(h.selection.hasPendingSelection(TARGET_WS)).toBe(false)
      expect(h.selection.state.activeByTile[TARGET_TILE]).toBe(moving)
    }
    finally {
      dispose()
    }
  }))

  it.each([false, true])('preserves destination intent after a refusal with a newer choice %s', async (newerChoice) => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        h.add(TabType.AGENT, 'moving', ACTIVE_TILE)
        h.add(TabType.AGENT, 'remembered', TARGET_TILE)
        h.add(TabType.AGENT, 'newer', TARGET_TILE)
        h.selection.setActiveById(TabType.AGENT, 'remembered')
        h.selection.setActiveById(TabType.AGENT, 'moving')
        const reply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = () => reply.promise
        h.move(TARGET_WS, key(TabType.AGENT, 'moving'))
        expect(h.selection.activeKeyForTile(TARGET_TILE)).toBe(key(TabType.AGENT, 'moving'))
        if (newerChoice) {
          h.selection.setActiveById(TabType.AGENT, 'newer')
          h.layoutStore.setFocusedTile(TARGET_TILE, TARGET_WS)
        }
        reply.resolve({ kind: 'rejected', reason: 'The source changed' })
        await settle()
        const expected = key(TabType.AGENT, newerChoice ? 'newer' : 'remembered')
        expect.soft(h.selection.state.activeByWorkspace[TARGET_WS]).toBe(expected)
        expect.soft(h.selection.activeKeyForTile(TARGET_TILE)).toBe(expected)
        expect.soft(h.layoutStore.focusedTileIdFor(TARGET_WS)).toBe(newerChoice ? TARGET_TILE : null)
        expect(h.selection.activeKeyForWorkspace(ACTIVE_WS)).toBe(key(TabType.AGENT, 'moving'))
      }
      finally {
        dispose()
      }
    })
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
        h.selection.setActiveById(TabType.AGENT, 'parent')
        const reply = deferred<LayoutCommandOutcome>()
        const commit = vi.fn(async (_cmd: LayoutCommand) => reply.promise)
        h.harness.onCommit = commit

        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))

        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'first-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'second-child')?.parentTabId).toBe('')
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(commit).toHaveBeenCalledTimes(1)
        expect(h.harness.pendingCommands).toHaveLength(1)
        expect(h.harness.pendingCommands[0]?.kind).toEqual({
          case: 'moveTab',
          value: expect.objectContaining({
            tab: expect.objectContaining({ tabType: TabType.AGENT, tabId: 'parent' }),
            targetTileId: TARGET_TILE,
            sourceWorkspaceId: ACTIVE_WS,
            sourceTileId: ACTIVE_TILE,
            targetWorkspaceId: TARGET_WS,
            insertion: 0,
            clearSeparatedParents: true,
          }),
        })

        reply.resolve(result === 'committed'
          ? {
              kind: 'committed',
              value: create(LayoutCommandCommittedSchema, { detachedLinkCount: 2 }),
            }
          : {
              kind: 'rejected',
              reason: create(LayoutCommandRejectedSchema, { reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE }),
            })
        await flush()
        await flush()

        if (result === 'committed') {
          expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(2)
          expect(h.focusTile).toHaveBeenCalledExactlyOnceWith(TARGET_TILE, TARGET_WS)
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
      // correct wherever the layout puts the tab.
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

  it('moves a tab into the active workspace without moving focus from its floating editor', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      const window = h.floatingWindowStore.addWindow()!
      h.harness.ackPending()
      h.add(TabType.AGENT, 'floating-editor', window.tileId)
      h.selection.setActiveById(TabType.AGENT, 'floating-editor')
      h.layoutStore.setFocusedTile(window.tileId, ACTIVE_WS)
      h.add(TabType.AGENT, 'a1', OTHER_TILE)

      h.move(ACTIVE_WS, key(TabType.AGENT, 'a1'))
      await flush()

      expect(h.view.forWorkspace(ACTIVE_WS).map(t => t.id)).toEqual(expect.arrayContaining(['a1', 'floating-editor']))
      expect(h.view.getById(TabType.AGENT, 'a1')?.tileId).toBe(ACTIVE_TILE)
      expect(h.focusTile).not.toHaveBeenCalled()
      expect(h.layoutStore.focusedTileIdFor(ACTIVE_WS)).toBe(window.tileId)
      expect(h.selection.activeKeyForTile(window.tileId)).toBe(key(TabType.AGENT, 'floating-editor'))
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

      // Appended last: the command carries no position, so the reducer puts the
      // tab after the resident one.
      expect(h.view.forTile(TARGET_TILE).map(t => t.id)).toEqual(['existing', 'a1'])
      dispose()
    })
  })

  it('uses the focused tile in the target workspace', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      // `h.layoutStore` projects the ACTIVE workspace, so it cannot address a
      // tile in the target. A store scoped to the target workspace can — which
      // is itself the point: the tree is in the projection, so any workspace's
      // layout is reachable without switching to it.
      const secondTile = createTestLayoutStore(TARGET_WS).splitTile(TARGET_TILE, 'horizontal')!
      h.add(TabType.AGENT, 'a1', ACTIVE_TILE)

      h.layoutStore.setFocusedTile(secondTile, TARGET_WS)
      h.move(TARGET_WS, key(TabType.AGENT, 'a1'))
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
  // "the tab never moved" toast and nothing to unwind -- the Hub's layout is the only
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

  it('moves a DELEGATED child optimistically and acks its live attentionSeq only once Hub confirms', async () => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        addTestTab({ type: TabType.AGENT, id: 'resident', tileId: TARGET_TILE, position: 'a', workerId: 'w1' })
        h.selection.setActiveById(TabType.AGENT, 'resident')
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))

        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: ACTIVE_TILE, position: 'a', workerId: 'w1' })
        addTestTab({
          type: TabType.AGENT,
          id: 'child',
          tileId: ACTIVE_TILE,
          position: 'b',
          workerId: 'w1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        })
        h.metadata.patch('child', { attentionSeq: 7n, ackSeq: 2n })

        const reply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = vi.fn(async () => reply.promise)

        h.move(TARGET_WS, key(TabType.AGENT, 'child'))

        // Move lands optimistically and synchronously; Worker attention ack waits for Hub confirmation.
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'child'))
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(TARGET_WS)
        expect(h.ack).not.toHaveBeenCalled()

        // Reject first: speculative move rolls back cleanly without any Worker attention ack.
        reply.resolve({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
          }),
        })
        await flush()
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.view.getById(TabType.AGENT, 'child')?.attentionMode).toBe(TabAttentionMode.DELEGATED)
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(h.ack).not.toHaveBeenCalled()

        // Now commit (with attentionSeq advancing mid-flight from 7 -> 11): live seq is acked on confirmation.
        const commitReply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = vi.fn(async () => commitReply.promise)
        h.move(TARGET_WS, key(TabType.AGENT, 'child'))
        h.metadata.patch('child', { attentionSeq: 11n })
        commitReply.resolve({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, { rev: 2n, detachedLinkCount: 1 }),
        })
        await settle()
        expect(h.view.getById(TabType.AGENT, 'child')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'child')?.attentionMode).toBe(TabAttentionMode.NORMAL)
        expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(1)
        expect(h.ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'agent', tabId: 'child' }, 11)
      }
      finally {
        dispose()
      }
    })
  })

  it('moves optimistically and acks detached DELEGATED child live attentionSeq only once Hub confirms', async () => {
    await createRoot(async (dispose) => {
      try {
        const h = setup()
        addTestTab({ type: TabType.AGENT, id: 'resident', tileId: TARGET_TILE, position: 'a', workerId: 'w1' })
        h.selection.setActiveById(TabType.AGENT, 'resident')
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'resident'))

        addTestTab({ type: TabType.AGENT, id: 'parent', tileId: ACTIVE_TILE, position: 'a', workerId: 'w1' })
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

        const reply = deferred<LayoutCommandOutcome>()
        h.harness.onCommit = vi.fn(async () => reply.promise)

        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))

        // Move applies optimistically; Worker attention ack waits for Hub confirmation.
        expect(h.focusTile).not.toHaveBeenCalled()
        expect(h.selection.activeKeyForWorkspace(TARGET_WS)).toBe(key(TabType.AGENT, 'parent'))
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(TARGET_WS)
        expect(h.ack).not.toHaveBeenCalled()

        // Reject first: parent and children roll back without any Worker attention ack.
        reply.resolve({
          kind: 'rejected',
          reason: create(LayoutCommandRejectedSchema, {
            reason: LayoutCommandRejectionReason.FORBIDDEN_WORKSPACE,
          }),
        })
        await flush()
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(ACTIVE_WS)
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.parentTabId).toBe('parent')
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.attentionMode).toBe(TabAttentionMode.DELEGATED)
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.parentTabId).toBe('parent')
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(h.announceDetachedLinks).not.toHaveBeenCalled()
        expect(h.ack).not.toHaveBeenCalled()

        // Now commit: only the detached DELEGATED child is acked on confirmation.
        h.harness.onCommit = vi.fn(async () => ({
          kind: 'committed' as const,
          value: create(LayoutCommandCommittedSchema, { rev: 2n, detachedLinkCount: 2 }),
        }))
        h.move(TARGET_WS, key(TabType.AGENT, 'parent'))
        await flush()
        expect(h.view.getById(TabType.AGENT, 'parent')?.workspaceId).toBe(TARGET_WS)
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'delegated-child')?.attentionMode).toBe(TabAttentionMode.NORMAL)
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.parentTabId).toBe('')
        expect(h.view.getById(TabType.AGENT, 'muted-child')?.attentionMode).toBe(TabAttentionMode.MUTED)
        expect(h.announceDetachedLinks).toHaveBeenCalledExactlyOnceWith(2)
        expect(h.ack).toHaveBeenCalledExactlyOnceWith({ workerId: 'w1', tabType: 'agent', tabId: 'delegated-child' }, 9)
      }
      finally {
        dispose()
      }
    })
  })

  it('omits insertion so MoveTabCommand appends within the dragged tab partition', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      addTestTab({ type: TabType.AGENT, id: 'dst-pin', tileId: TARGET_TILE, position: 'b', workerId: 'w1', pinned: true })
      addTestTab({ type: TabType.AGENT, id: 'dst-unpin', tileId: TARGET_TILE, position: 'z', workerId: 'w1', pinned: false })
      addTestTab({ type: TabType.AGENT, id: 'src-pin', tileId: ACTIVE_TILE, position: 'a', workerId: 'w1', pinned: true })

      h.move(TARGET_WS, key(TabType.AGENT, 'src-pin'))
      await flush()

      const cmd = h.harness.submittedCommands.at(-1)
      expect(cmd?.kind.case).toBe('moveTab')
      if (cmd?.kind.case === 'moveTab')
        expect(cmd.kind.value.insertion).toBe(0)
      expect(h.view.forTile(TARGET_TILE).map(t => [t.id, t.pinned])).toEqual([
        ['dst-pin', true],
        ['src-pin', true],
        ['dst-unpin', false],
      ])
      dispose()
    })
  })

  it('repairs source workspace focus when moving the last tab closes its floating window', async () => {
    await createRoot(async (dispose) => {
      const h = setup()
      const created = h.floatingWindowStore.addWindow()!
      h.harness.ackPending()
      h.add(TabType.AGENT, 'float-last', created.tileId)
      h.layoutStore.setFocusedTile(created.tileId, ACTIVE_WS)
      expect(h.layoutStore.focusedTileIdFor(ACTIVE_WS)).toBe(created.tileId)

      h.move(TARGET_WS, key(TabType.AGENT, 'float-last'))
      await flush()
      await flush()

      expect(h.floatingWindowStore.getWindow(created.windowId)).toBeNull()
      expect(h.layoutStore.focusedTileIdFor(ACTIVE_WS)).toBe(ACTIVE_TILE)
      dispose()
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
