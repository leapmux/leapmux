import type { LayoutCommandOutcome } from '~/lib/layout'
import { clone, create } from '@bufbuild/protobuf'
import { createComputed } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { SplitDirection, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema, LayoutCommandSchema, LayoutEffectsSchema, NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { applyLayoutCommand } from '~/lib/layout'
import { deferred } from './async'
import { addTestTab, withTestLayoutBridge } from './layoutBridge'

describe('test layout bridge', () => {
  it.each(['snapshot', 'acknowledgment'])('does not move a tab again after a covering %s', mode => withTestLayoutBridge(async (harness) => {
    const { bridge, rootTileId, workspaceId } = harness
    bridge.enqueue(create(LayoutCommandSchema, { kind: { case: 'splitTile', value: {
      tileId: rootTileId,
      childAId: 'left',
      childBId: 'right',
      direction: SplitDirection.HORIZONTAL,
      ratios: [0.5, 0.5],
    } } }))
    harness.ackPending()
    addTestTab({ id: 'agent', tileId: 'left', type: TabType.AGENT })
    const move = create(LayoutCommandSchema, { kind: { case: 'moveTab', value: {
      tab: { tabId: 'agent', tabType: TabType.AGENT },
      sourceWorkspaceId: workspaceId,
      targetWorkspaceId: workspaceId,
      sourceTileId: 'left',
      targetTileId: 'right',
    } } })
    // Another device moved the tab back after the Hub accepted our move.
    const newer = { ...harness.confirmedState, rev: 9n }
    const reply = deferred<LayoutCommandOutcome>()
    if (mode === 'snapshot') {
      harness.onCommit = () => reply.promise
    }
    else {
      createComputed(() => {
        if (harness.speculativeState.tabs.agent?.tileId === 'right' && harness.pendingCommands.length)
          harness.ackPending(undefined, newer)
      })
    }
    const result = bridge.commit(move)
    if (mode === 'snapshot') {
      expect(harness.speculativeState.tabs.agent?.tileId).toBe('right')
      harness.setConfirmedState(newer)
      reply.resolve({ kind: 'committed', value: create(LayoutCommandCommittedSchema, {
        rev: 8n,
        effects: { destinationTileId: 'right' },
      }) })
    }
    const outcome = await result
    expect(outcome.kind === 'committed' && outcome.value.effects?.destinationTileId).toBe('right')
    expect(harness.confirmedState).toBe(newer)
    expect(harness.speculativeState).toBe(newer)
    expect(harness.pendingCommands).toEqual([])
  }))

  it.each(['commit', 'submitConfirmed', 'early acknowledgment', 'early confirmed acknowledgment', 'remote command'] as const)(
    'uses the authoritative destination without predicted cleanup for %s',
    mode => withTestLayoutBridge(async (harness) => {
      const { bridge, rootTileId, workspaceId } = harness
      bridge.enqueue(create(LayoutCommandSchema, { kind: { case: 'splitTile', value: {
        tileId: rootTileId,
        childAId: 'left',
        childBId: 'right',
        direction: SplitDirection.HORIZONTAL,
        ratios: [0.5, 0.5],
      } } }))
      harness.ackPending()
      addTestTab({ id: 'popped', tileId: 'left', type: TabType.AGENT })
      addTestTab({ id: 'survivor', tileId: 'right', type: TabType.AGENT })
      const cmd = create(LayoutCommandSchema, { kind: { case: 'addFloatingWindow', value: {
        workspaceId,
        rootNodeId: 'floating-root',
        windowId: 'window',
        width: 400,
        height: 300,
        opacity: 1,
        popOut: {
          initialTab: { tabId: 'popped', tabType: TabType.AGENT },
          sourceTileId: 'left',
          cleanupMainParentSplitId: rootTileId,
        },
      } } })
      const before = harness.confirmedState
      const withoutCleanup = clone(LayoutCommandSchema, cmd)
      if (withoutCleanup.kind.case === 'addFloatingWindow' && withoutCleanup.kind.value.popOut)
        withoutCleanup.kind.value.popOut.cleanupMainParentSplitId = ''
      const authoritative = { ...applyLayoutCommand(before, withoutCleanup), rev: 8n }
      const effects = create(LayoutEffectsSchema, { destinationTileId: 'floating-root' })
      const early = mode === 'early acknowledgment' || mode === 'early confirmed acknowledgment'
      const confirmedOnly = mode === 'submitConfirmed' || mode === 'early confirmed acknowledgment'
      const onSettled = vi.fn(() => {
        expect(harness.confirmedState.nodes[rootTileId]?.kind).toBe(NodeKind.SPLIT)
        expect(harness.confirmedState.tabs.popped?.tileId).toBe('floating-root')
        expect(harness.confirmedState.rev).toBe(early ? 9n : 8n)
        expect(harness.speculativeState).toBe(harness.confirmedState)
      })
      if (mode === 'remote command') {
        harness.applyRemoteCommand(cmd, effects)
      }
      else {
        const reply = deferred<LayoutCommandOutcome>()
        harness.onCommit = () => reply.promise
        const pending = confirmedOnly ? bridge.submitConfirmed(cmd, { onSettled }) : bridge.commit(cmd, { onSettled })
        expect(harness.confirmedState).toBe(before)
        expect(harness.speculativeState.nodes[rootTileId]?.kind).toBe(confirmedOnly ? NodeKind.SPLIT : NodeKind.LEAF)
        if (early) {
          harness.ackPending(undefined, authoritative)
          expect(harness.speculativeState).toBe(authoritative)
          expect(onSettled).not.toHaveBeenCalled()
          harness.setConfirmedState({ ...authoritative, rev: 9n })
        }
        const outcome: LayoutCommandOutcome = { kind: 'committed', value: create(LayoutCommandCommittedSchema, { rev: 8n, effects }) }
        reply.resolve(outcome)
        expect(await pending).toBe(outcome)
        expect(harness.confirmedState.nodes[rootTileId]?.kind).toBe(NodeKind.SPLIT)
        expect(onSettled).toHaveBeenCalledExactlyOnceWith(outcome)
      }
      expect(harness.confirmedState.nodes[rootTileId]?.kind).toBe(NodeKind.SPLIT)
      expect(harness.confirmedState.tabs.survivor?.tileId).toBe('right')
      expect(harness.confirmedState.tabs.popped?.tileId).toBe('floating-root')
      expect(harness.speculativeState).toBe(harness.confirmedState)
    }),
  )

  it('forwards EnqueueOptions onAllocated, preserves idempotencyKey, and resolves awaitPlacement on promoted tiles', () => withTestLayoutBridge(async (harness) => {
    const { bridge, rootTileId, workspaceId } = harness
    const allocated: Array<{ seq: number, key: string }> = []
    const splitCmd = create(LayoutCommandSchema, { kind: { case: 'splitTile', value: {
      tileId: rootTileId,
      childAId: 'left',
      childBId: 'right',
      direction: SplitDirection.HORIZONTAL,
      ratios: [0.5, 0.5],
    } } })
    bridge.enqueue(splitCmd, {
      idempotencyKey: 'custom-split-key',
      onAllocated: (seq, key) => {
        allocated.push({ seq, key })
      },
    })
    expect(allocated).toEqual([{ seq: 1, key: 'custom-split-key' }])
    expect(bridge.steps()[0]?.idempotencyKey).toBe('custom-split-key')
    harness.ackPending()

    // Closing `left` promotes `right` back into `rootTileId`.
    const ack = deferred<bigint>()
    harness.onAwaitPlacement = (_wsId, _tileId, seq) => ack.promise.then((rev) => {
      harness.ackPending(seq)
      return rev
    })
    const closeCmd = create(LayoutCommandSchema, { kind: { case: 'closeTile', value: { tileId: 'left' } } })
    bridge.enqueue(closeCmd)
    const placement = bridge.awaitPlacement(workspaceId, rootTileId)
    expect(placement).toBeDefined()
    let settled = false
    void placement!.then(() => {
      settled = true
    })
    await Promise.resolve()
    expect(settled).toBe(false)

    ack.resolve(2n)
    await expect(placement).resolves.toBe(2n)
  }))
})
