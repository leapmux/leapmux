import type { LayoutEffects } from '~/generated/proto/leapmux/v1/layout_pb'
import type { LayoutCommandOutcome, LayoutCommitOptions, LayoutState } from '~/lib/layout'
import { createMemo, createSignal } from 'solid-js'
import { NodeKind } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout/bridge'

export interface TileTransfer {
  key: string
  moves: ReadonlyMap<string, string>
}

interface PendingTileTransfer extends TileTransfer {
  destinationParents: ReadonlyMap<string, string>
}

interface ProjectedTileTransfer extends PendingTileTransfer {
  confirmed?: LayoutState | null | undefined
  origins?: ReadonlyMap<string, string> | undefined
  unresolvedSources?: ReadonlySet<string> | undefined
}

export interface TilePlacementContext {
  workspaceId: string
  leftId?: string | undefined
  rightId?: string | undefined
}

export function projectTilePlacement<T extends TileTransfer>(
  confirmed: string,
  transfers: readonly T[],
  resolve = (_transfer: T, destination: string, _source: string): string | undefined => destination,
) {
  let tileId = confirmed
  let producer: string | undefined
  for (const transfer of transfers) {
    const next = transfer.moves.get(tileId)
    if (next && next !== tileId) {
      producer = transfer.key
      const destination = resolve(transfer, next, tileId)
      if (destination)
        tileId = destination
    }
  }
  return { tileId, producer }
}

function survivingDestination(state: LayoutState, context: TilePlacementContext, destination: string, previousParent?: string) {
  const node = state.nodes[destination]
  if (node?.workspaceId === context.workspaceId && node.kind === NodeKind.LEAF)
    return destination
  // If a later edit split or removed the destination, follow the caller's
  // neighbors only when they still identify one leaf in that position.
  const candidate = node ? destination : previousParent
  if (!candidate || state.nodes[candidate]?.workspaceId !== context.workspaceId)
    return undefined
  const neighbors = [context.leftId, context.rightId].flatMap(id => id && state.tabs[id] ? [state.tabs[id]!] : [])
  const leaf = neighbors[0]?.tileId
  if (!leaf || !neighbors.every(tab => tab.workspaceId === context.workspaceId && tab.tileId === leaf)
    || state.nodes[leaf]?.kind !== NodeKind.LEAF) {
    return undefined
  }
  // A second promotion can only replace the removed leaf's parent. A tab
  // elsewhere in that parent's subtree could have been moved independently.
  if (!node)
    return leaf === previousParent ? leaf : undefined
  for (let parent = state.nodes[leaf].parentId; parent; parent = state.nodes[parent]?.parentId ?? '') {
    if (parent === candidate)
      return leaf
  }
  return undefined
}

export function createTilePlacement() {
  const [pending, setPending] = createSignal<readonly PendingTileTransfer[]>([])

  const transfers = createMemo<readonly ProjectedTileTransfer[]>(() => {
    const entries = pending()
    if (!entries.length)
      return entries
    const bridge = getLayoutBridge()
    if (!bridge)
      return entries
    const confirmed = bridge.confirmedState()
    const steps = new Map(bridge.steps().map(step => [step.idempotencyKey, step]))
    return entries.map((entry) => {
      const step = steps.get(entry.key)
      const moves = new Map<string, string>()
      const origins = new Map<string, string>()
      if (step?.effect) {
        const { cmd, effect } = step
        for (const promotion of effect.promotions) {
          moves.set(promotion.fromTileId, promotion.toTileId)
          origins.set(promotion.toTileId, promotion.fromTileId)
        }
        if (cmd.kind.case === 'moveTabsAndClose') {
          for (const leaf of cmd.kind.value.leaves)
            moves.set(leaf.tileId, effect.destinationTileId)
          // Only a grid replacement produces the destination of a reviewed
          // move. A promotion into that position already identifies its origin.
          const firstLeaf = cmd.kind.value.leaves[0]
          if (cmd.kind.value.source.case === 'gridNodeId' && firstLeaf && !origins.has(effect.destinationTileId))
            origins.set(effect.destinationTileId, firstLeaf.tileId)
        }
        else if (cmd.kind.case === 'splitTile' || cmd.kind.case === 'makeGrid') {
          moves.set(cmd.kind.value.tileId, effect.destinationTileId)
          origins.set(effect.destinationTileId, cmd.kind.value.tileId)
        }
      }
      const unresolvedSources = new Set<string>()
      if (confirmed) {
        // An early acknowledgment or a peer's edit can remove the predicted
        // transfer from the fold before its result settles the original binding.
        for (const [source, destination] of entry.moves) {
          if (!moves.has(source) && confirmed.nodes[source]?.kind !== NodeKind.LEAF) {
            moves.set(source, destination)
            unresolvedSources.add(source)
          }
        }
      }
      return { ...entry, moves, origins, confirmed, unresolvedSources }
    })
  })

  function bind(
    moves: ReadonlyMap<string, string>,
    settle: (result: LayoutCommandOutcome, effects: LayoutEffects | undefined) => void,
  ): LayoutCommitOptions {
    let entry: PendingTileTransfer | undefined
    return {
      reportRejection: true,
      requeueOnBootChange: false,
      retryOnceOnUnknown: true,
      onAllocated: (_seq, key) => {
        const nodes = getLayoutBridge()?.speculativeState()?.nodes
        const destinationParents = new Map([...moves.values()].flatMap((id) => {
          const parent = nodes?.[id]?.parentId
          return parent ? [[id, parent] as const] : []
        }))
        const transfer = { key, moves, destinationParents }
        entry = transfer
        setPending(prev => [...prev, transfer])
      },
      onSettled: (outcome) => {
        if (!entry || !pending().includes(entry))
          return
        try {
          settle(outcome, outcome.kind === 'committed' ? outcome.value.effects : undefined)
        }
        finally {
          setPending(prev => prev.filter(item => item !== entry))
        }
      },
    }
  }

  function origin(tileId: string) {
    for (const { moves, origins } of transfers().toReversed())
      tileId = (origins ? origins.get(tileId) : [...moves].find(([, to]) => to === tileId)?.[0]) ?? tileId
    return tileId
  }

  return {
    bind,
    origin,
    pending,
    effective(tileId: string, context: TilePlacementContext) {
      return projectTilePlacement(tileId, transfers(), (entry, destination, source) => {
        if (!entry.confirmed || !entry.unresolvedSources?.has(source))
          return destination
        const original = entry.confirmed.nodes[source]
        if (original?.workspaceId === context.workspaceId)
          return survivingDestination(entry.confirmed, context, source)
        return survivingDestination(entry.confirmed, context, destination, entry.destinationParents.get(destination))
      })
    },
    confirmedDestination(from: string, to: string, context: TilePlacementContext) {
      const state = getLayoutBridge()?.confirmedState()
      const entry = pending().find(entry => entry.moves.has(from))
      return state && survivingDestination(state, context, to, entry?.destinationParents.get(to))
    },
    clear: () => setPending([]),
  }
}

export type TilePlacement = ReturnType<typeof createTilePlacement>
