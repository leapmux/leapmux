import type { LayoutEffects } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutCommandOutcome, LayoutCommitOptions } from '~/lib/layout'
import { createMemo, createSignal } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout/bridge'

export interface DraftTransfer {
  key: string
  moves: ReadonlyMap<string, string>
}

export function projectDraftPlacement(confirmed: string, transfers: readonly DraftTransfer[]) {
  let tileId = confirmed
  let producer: string | undefined
  for (const transfer of transfers) {
    const next = transfer.moves.get(tileId)
    if (next && next !== tileId) {
      tileId = next
      producer = transfer.key
    }
  }
  return { tileId, producer }
}

export function createDraftPlacement() {
  const [pending, setPending] = createSignal<readonly DraftTransfer[]>([])

  const transfers = createMemo(() => {
    const entries = pending()
    if (!entries.length)
      return entries
    const bridge = getLayoutBridge()
    if (!bridge)
      return entries
    const steps = new Map(bridge.steps().map(step => [step.idempotencyKey, step]))
    return entries.map((entry) => {
      const step = steps.get(entry.key)
      if (!step) {
        // The stream can acknowledge before the HTTP receipt. A surviving
        // leaf means the Hub kept the source, even if we predicted a collapse.
        const confirmed = bridge.confirmedState()
        const moves = new Map([...entry.moves].filter(([from]) => confirmed?.nodes[from]?.kind !== NodeKind.LEAF))
        return { key: entry.key, moves }
      }
      const { effect, cmd } = step
      const moves = new Map<string, string>()
      if (effect) {
        for (const promotion of effect.promotions)
          moves.set(promotion.fromTileId, promotion.toTileId)
        if (cmd.kind.case === 'moveTabsAndClose') {
          for (const leaf of cmd.kind.value.leaves)
            moves.set(leaf.tileId, effect.destinationTileId)
        }
        else if (cmd.kind.case === 'splitTile' || cmd.kind.case === 'makeGrid') {
          moves.set(cmd.kind.value.tileId, effect.destinationTileId)
        }
      }
      return { key: entry.key, moves }
    })
  })

  function bind(
    moves: ReadonlyMap<string, string>,
    settle: (result: LayoutCommandOutcome, effects: LayoutEffects | undefined) => void,
  ): LayoutCommitOptions {
    let entry: DraftTransfer | undefined
    return {
      reportRejection: true,
      requeueOnBootChange: false,
      retryOnceOnUnknown: true,
      onAllocated: (_seq, key) => {
        const transfer = { key, moves }
        entry = transfer
        setPending(prev => [...prev, transfer])
      },
      onSettled: (outcome) => {
        if (!entry || !pending().includes(entry))
          return
        setPending(prev => prev.filter(item => item !== entry))
        settle(outcome, outcome.kind === 'committed' ? outcome.value.effects : undefined)
      },
    }
  }

  function origin(tileId: string) {
    for (const { moves } of transfers().toReversed()) {
      for (const [from, to] of moves) {
        if (tileId === to) {
          tileId = from
          break
        }
      }
    }
    return tileId
  }

  return {
    bind,
    origin,
    pending,
    effective: (tileId: string) => projectDraftPlacement(tileId, transfers()),
    clear: () => setPending([]),
  }
}
