import type { AgentInputQueueSnapshot, AgentInputState } from '~/generated/proto/leapmux/v1/agent_pb'
import { createStore, produce } from 'solid-js/store'
import { AgentInputQueuePauseReason } from '~/generated/proto/leapmux/v1/agent_pb'

interface AgentInputQueueState {
  byAgent: Record<string, AgentInputQueueSnapshot>
}

/**
 * The facts of an input's arrival in its agent's queue: when a snapshot first held
 * it, what that snapshot stated about the agent, and every state in which a
 * snapshot held the input since. The queue panel reads them to hold back the row
 * of an input that the agent could take at once (see `queueRowRevealTime` in
 * `~/components/chat/agentInputQueuePolicy`).
 */
export interface QueuedInputArrival {
  /** The time of the arrival, on the clock of `performance.now()`. */
  at: number
  /** Whether the snapshot that brought the input stated an active turn. */
  turnActive: boolean
  /** Whether the snapshot that brought the input stated a paused queue. */
  queuePaused: boolean
  /** Each state in which a snapshot held the input, in the order of first sight. */
  states: readonly AgentInputState[]
}

/**
 * Create the authoritative queue store. The live-agent check rejects an event
 * that arrives after a local or remote tab close removed its queue entry.
 */
export function createAgentInputQueueStore(isLiveAgent: (agentId: string) => boolean = () => true) {
  const [state, setState] = createStore<AgentInputQueueState>({ byAgent: {} })
  const applyListeners = new Set<(agentId: string, snapshot: AgentInputQueueSnapshot) => void>()
  // Not reactive: `apply` writes it together with the snapshot, so every reader that
  // tracks the snapshot reads an arrival that belongs to it.
  const arrivalsByAgent = new Map<string, Map<string, QueuedInputArrival>>()

  /**
   * Record the inputs that `snapshot` adds to the queue of `agentId`, add each new
   * state of a recorded input, and drop the records of the inputs that left the
   * queue.
   *
   * The first snapshot of an agent records each of its inputs as new too. An agent
   * whose queue never held an input has no snapshot here, so its first snapshot is
   * often the one that the first message brings.
   */
  const recordArrivals = (agentId: string, previous: AgentInputQueueSnapshot | undefined, snapshot: AgentInputQueueSnapshot): void => {
    const known = arrivalsByAgent.get(agentId)
    const previousIds = new Set(previous?.items.map(item => item.id) ?? [])
    const next = new Map<string, QueuedInputArrival>()
    const at = performance.now()
    for (const item of snapshot.items) {
      const recorded = known?.get(item.id)
      if (recorded) {
        next.set(item.id, recorded.states.includes(item.state)
          ? recorded
          : {
              ...recorded,
              states: [...recorded.states, item.state],
            })
      }
      else if (!previousIds.has(item.id)) {
        next.set(item.id, {
          at,
          turnActive: snapshot.activeTurn,
          queuePaused: snapshot.pauseReason !== AgentInputQueuePauseReason.UNSPECIFIED,
          states: [item.state],
        })
      }
    }
    if (next.size > 0)
      arrivalsByAgent.set(agentId, next)
    else
      arrivalsByAgent.delete(agentId)
  }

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
      if (current && current.revision > snapshot.revision)
        return false
      // Before the snapshot: an effect that the write below runs reads the arrivals.
      recordArrivals(agentId, current, snapshot)
      // Solid merges object values passed to a path setter. Replace the node
      // through a producer so omitted optional fields clear earlier values.
      setState('byAgent', produce((queues) => {
        queues[agentId] = snapshot
      }))
      for (const listener of applyListeners)
        listener(agentId, snapshot)
      return true
    },

    get(agentId: string): AgentInputQueueSnapshot | undefined {
      return state.byAgent[agentId]
    },

    /**
     * The facts of the arrival of the input `inputId` in the queue of `agentId`.
     * Undefined for an input that the queue no longer holds.
     */
    arrival(agentId: string, inputId: string): QueuedInputArrival | undefined {
      return arrivalsByAgent.get(agentId)?.get(inputId)
    },

    clearAgent(agentId: string) {
      arrivalsByAgent.delete(agentId)
      setState('byAgent', produce((queues) => {
        delete queues[agentId]
      }))
    },
  }
}
