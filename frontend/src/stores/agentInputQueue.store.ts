import type { AgentInputQueueSnapshot } from '~/generated/proto/leapmux/v1/agent_pb'
import { createStore, produce } from 'solid-js/store'
import { IMMEDIATE_INPUT_REVEAL_DELAY_MS, mayHoldBackQueueRow } from '~/components/chat/agentInputQueuePolicy'

/** The time from which the queue panel shows each row that it holds back, by input id, on the clock of `performance.now()`. */
type HeldBackRows = Record<string, number>

interface AgentInputQueueState {
  byAgent: Record<string, AgentInputQueueSnapshot>
  /**
   * The rows that the queue panel holds back, by agent. `apply` writes them in the same update as
   * the snapshot, so a reader never sees the rows of one snapshot beside another snapshot.
   */
  heldBackByAgent: Record<string, HeldBackRows>
}

/**
 * The rows of `snapshot` that the queue panel holds back, after `previous` held back `held`, or
 * `undefined` for none.
 *
 * - The row of an input that `previous` did not hold stays hidden until
 *   IMMEDIATE_INPUT_REVEAL_DELAY_MS after `now`, while the queue lets it (see mayHoldBackQueueRow).
 *   This includes the first snapshot of an agent, because a user can send a message before the
 *   watch of the agent replays its queue. An input that waited before the page loaded still waits,
 *   so its row shows at once.
 * - A held-back row shows for good when a snapshot no longer lets it stay hidden, and when its time
 *   comes. A row that a reader saw therefore never hides again.
 */
function nextHeldBackRows(
  previous: AgentInputQueueSnapshot | undefined,
  held: HeldBackRows | undefined,
  snapshot: AgentInputQueueSnapshot,
  now: number,
): HeldBackRows | undefined {
  const previousIds = new Set(previous?.items.map(item => item.id))
  const next: HeldBackRows = {}
  let holdsAny = false
  for (const item of snapshot.items) {
    const revealAt = previousIds.has(item.id)
      ? held?.[item.id]
      : now + IMMEDIATE_INPUT_REVEAL_DELAY_MS
    if (revealAt !== undefined && revealAt > now && mayHoldBackQueueRow(item, snapshot)) {
      next[item.id] = revealAt
      holdsAny = true
    }
  }
  return holdsAny
    ? next
    : undefined
}

/**
 * Whether `current` is a newer state of the queue than `snapshot`. A change of the queue raises its revision, and the
 * Worker numbers its observations of one revision.
 */
export function supersedesQueueSnapshot(current: AgentInputQueueSnapshot, snapshot: AgentInputQueueSnapshot): boolean {
  return current.revision > snapshot.revision
    || (current.revision === snapshot.revision && current.workerBootId === snapshot.workerBootId
      && current.observationSequence > snapshot.observationSequence)
}

/**
 * Create the authoritative queue store. The live-agent check rejects an event
 * that arrives after a local or remote tab close removed its queue entry.
 */
export function createAgentInputQueueStore(isLiveAgent: (agentId: string) => boolean = () => true) {
  const [state, setState] = createStore<AgentInputQueueState>({ byAgent: {}, heldBackByAgent: {} })
  const applyListeners = new Set<(agentId: string, snapshot: AgentInputQueueSnapshot) => void>()

  return {
    state,

    /**
     * Call `listener` with each snapshot that `apply` stores, whatever brought
     * it: an RPC response or a broadcast. Returns the function that removes
     * the listener.
     */
    onApply(listener: (agentId: string, snapshot: AgentInputQueueSnapshot) => void): () => void {
      applyListeners.add(listener)
      return () => applyListeners.delete(listener)
    },

    /** Apply `agentId`'s snapshot. The carrier states the agent, as the snapshot does not. */
    apply(agentId: string, snapshot: AgentInputQueueSnapshot | undefined): boolean {
      if (!agentId || !snapshot)
        return false
      if (!isLiveAgent(agentId))
        return false
      const current = state.byAgent[agentId]
      if (current && supersedesQueueSnapshot(current, snapshot))
        return false
      const held = nextHeldBackRows(current, state.heldBackByAgent[agentId], snapshot, performance.now())
      // Solid merges object values passed to a path setter. Replace the nodes
      // through a producer so omitted optional fields clear earlier values.
      setState(produce((draft) => {
        draft.byAgent[agentId] = snapshot
        if (held)
          draft.heldBackByAgent[agentId] = held
        else
          delete draft.heldBackByAgent[agentId]
      }))
      for (const listener of applyListeners)
        listener(agentId, snapshot)
      return true
    },

    get(agentId: string): AgentInputQueueSnapshot | undefined {
      return state.byAgent[agentId]
    },

    /**
     * The time from which the queue panel shows the row of the input `inputId` of `agentId`, on the
     * clock of `performance.now()`, or `undefined` when the panel shows the row at once.
     */
    revealTime(agentId: string, inputId: string): number | undefined {
      return state.heldBackByAgent[agentId]?.[inputId]
    },

    clearAgent(agentId: string) {
      setState(produce((draft) => {
        delete draft.byAgent[agentId]
        delete draft.heldBackByAgent[agentId]
      }))
    },
  }
}
