import type { AgentInputQueueSnapshot, QueuedAgentInput } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentInputQueuePauseReason, AgentInputState, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'

/**
 * Pure browser-side policy for the agent input queue: input-state predicates,
 * row-action selection, and reorder geometry. The Worker derives which rows
 * may trade places (each row's `reorderSegment`) and which row actions are
 * legal (`canSteer`, `canPreempt`); this module interprets those fields for
 * the queue rows and keyboard shortcuts.
 *
 * Kept in its own module so the arithmetic and state rules run as fast pure
 * unit tests without mounting components, drag libraries, or icons (pointer
 * drag gestures are covered end to end in
 * `tests/e2e/108-agent-input-queue.spec.ts`).
 */

/**
 * The sortable id of a row, which is also the row's key.
 *
 * Prefixed, and NOT the `queued-input-<id>` test id: solid-dnd registers a
 * droppable under the same string, so the two namespaces must not be able to
 * collide.
 */
export function dragIdOf(item: QueuedAgentInput): string {
  return `qi-${item.id}`
}

/** Lock inputs that the provider can already read. */
export function isLockedInputState(state: AgentInputState): boolean {
  return state === AgentInputState.DISPATCHING || state === AgentInputState.AWAITING_ECHO
}

/**
 * How long the queue panel holds back the row of an input that the agent could
 * take at once, in milliseconds.
 *
 * A message to an idle agent passes through the queue: the Worker stores it as
 * QUEUED, marks it DISPATCHING, and removes it when the provider accepts the
 * turn. With Codex, the row read "Queued" for about 12 ms, and then
 * "Dispatching" for one or two frames of a recording. A row for that interval
 * opened the queue panel and closed it again, and the panel shares its height
 * with the tiles, so every tile of the workspace moved down and back. The Send
 * button already shows the send meanwhile. A delivery
 * that takes longer than this delay shows its row, because a slow or stuck
 * delivery is then worth a look.
 */
export const IMMEDIATE_INPUT_REVEAL_DELAY_MS = 500

/**
 * Whether the queue panel may keep the row of `item` hidden, in the queue that
 * `snapshot` states.
 *
 * The panel holds back the row of a new input only while the input is on its
 * way to the provider:
 *
 * - The Worker states `dispatchesNow` on the head that its automatic drain
 *   delivers now. The drain's own guard decides that, so a pause, a schedule, a
 *   turn or background work that the input waits for, and an agent that is still
 *   starting each leave the flag unset, and the row shows at once.
 * - A DISPATCHING or AWAITING_ECHO input is already with the provider.
 *
 * A row shows at once also when another input shares its reorder segment,
 * because a move can involve both, so no move of a visible row crosses a hidden
 * one. A hidden row offers no action (see {@link queueRowAction}), so the
 * panel and the keyboard chord stay on one answer. The Worker states every one
 * of these facts, so the browser derives none of them.
 */
export function mayHoldBackQueueRow(item: QueuedAgentInput, snapshot: AgentInputQueueSnapshot): boolean {
  if (!item.dispatchesNow && !isLockedInputState(item.state))
    return false
  return !snapshot.items.some(other => other.id !== item.id && shareReorderSegment(item, other))
}

/** Whether an input's delivery failed or may have failed, which waits for an explicit retry. */
export function isDeliveryFailedState(state: AgentInputState): boolean {
  return state === AgentInputState.FAILED || state === AgentInputState.DELIVERY_UNCERTAIN
}

/** Find the first input that does not await an echo, or return -1. */
export function queueHeadIndex(items: readonly QueuedAgentInput[]): number {
  return items.findIndex(item => item.state !== AgentInputState.AWAITING_ECHO)
}

/**
 * Who asked a send to deliver its message into the running turn:
 * - `default`: "Send and Steer" is on, so the composer steers each message
 *   that the running turn can take. It never preempts, because a preemption
 *   cancels the running turn.
 * - `requested`: the user pressed the chord that steers.
 */
export type SteerRequest = 'default' | 'requested'

/** An action that the queue offers on a row. */
export type QueueRowAction = 'steer' | 'preempt'

/**
 * The action that the queue offers on one row, or `undefined` when it offers
 * none.
 *
 * At most one action is offered: STEER offers Steer, PREEMPT offers Preempt,
 * and NONE, UNSPECIFIED or an absent dispatch offers neither.
 *
 * `canSteer` and `canPreempt` come from the Worker, which sets them with the
 * same expression that its guards apply, so the browser never re-derives the
 * precondition. The Worker sets them on the head, and on each row behind the
 * head that a steer or a preemption can move to the head first: a steered
 * message goes into the running turn, and the messages that wait for the turn
 * to end still follow it.
 *
 * A row that the Worker delivers now offers no action. The Worker steers a
 * question answer into the turn that asked for it by itself, and such a head
 * carries `canSteer` also: a Steer would race the Worker's own steer, on a row
 * that the panel may hold back.
 */
export function queueRowAction(
  dispatch: QueuedInputDispatch | undefined,
  item: QueuedAgentInput,
): QueueRowAction | undefined {
  return item.dispatchesNow
    ? undefined
    : workerAdmittedAction(dispatch, item)
}

/**
 * The action that the agent's provider takes on a queued input during a turn,
 * or `undefined` when it takes none: STEER steers, PREEMPT preempts, and NONE,
 * UNSPECIFIED or an absent dispatch does neither.
 */
export function dispatchRowAction(dispatch: QueuedInputDispatch | undefined): QueueRowAction | undefined {
  if (dispatch === QueuedInputDispatch.STEER)
    return 'steer'
  if (dispatch === QueuedInputDispatch.PREEMPT)
    return 'preempt'
  return undefined
}

/** The action that the Worker admits on `item`, whether or not the row offers it. */
function workerAdmittedAction(
  dispatch: QueuedInputDispatch | undefined,
  item: QueuedAgentInput,
): QueueRowAction | undefined {
  const action = dispatchRowAction(dispatch)
  const admitted = action === 'steer'
    ? item.canSteer
    : action === 'preempt' && item.canPreempt
  return admitted
    ? action
    : undefined
}

// A pause can outlive the proposal that identified the process.
export function requiresLoginRecovery(snapshot: AgentInputQueueSnapshot | undefined): boolean {
  return !!snapshot?.processRecovery || snapshot?.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY
}

/** The action that the keyboard chord takes, and the row that it acts on. */
export interface QueueAdvanceAction {
  action: QueueRowAction
  item: QueuedAgentInput
}

/**
 * The action that the keyboard chord takes, or `undefined` when it takes none.
 *
 * The Worker's `Advance` acts on the first row that the Worker admits the
 * action on (`advanceTarget` in `inputqueue/manager.go`), and this function
 * finds the same row. When the Worker delivers that row now, the row offers no
 * action (see {@link queueRowAction}), so the chord takes none either: the
 * chord then acts on no row other than the one whose button it matches.
 *
 * While a preemption waits for a compaction, the chord preempts for no other
 * row, as `preemptTarget` of the Worker: that row would take the place of the
 * waiting one.
 */
export function queueAdvanceAction(
  dispatch: QueuedInputDispatch | undefined,
  items: readonly QueuedAgentInput[],
): QueueAdvanceAction | undefined {
  if (dispatchRowAction(dispatch) === 'preempt' && items.some(item => item.preemptsAfterCompaction))
    return undefined
  for (const item of items) {
    const action = workerAdmittedAction(dispatch, item)
    if (action) {
      return item.dispatchesNow
        ? undefined
        : { action, item }
    }
  }
  return undefined
}

/**
 * Whether two rows sit in one reorder segment, so a move between them is legal.
 *
 * The Worker derives each row's `reorderSegment` from the same rule that
 * `Store.Move` enforces: a maximal run of contiguous, unlocked rows of one
 * reorder group. An immediate item and a future one never share a segment, two
 * future items share one only at exactly the same scheduled instant, and a
 * locked row (DISPATCHING or AWAITING_ECHO) carries 0, which matches nothing.
 * The browser compares the values and never derives them, because the
 * Worker's clock decides which items are still future.
 */
export function shareReorderSegment(a: QueuedAgentInput, b: QueuedAgentInput): boolean {
  return a.reorderSegment !== 0 && a.reorderSegment === b.reorderSegment
}

/** The move a reorder stands for, in the shape `MoveQueuedAgentInput` takes. */
export interface QueueMove {
  moved: QueuedAgentInput
  beforeInputId: string
}

/**
 * The move from one index to another, or `undefined` when the queue refuses it.
 *
 * The drag and the arrow buttons use this rule to permit or refuse a move.
 * The disabled state of each button uses the same rule.
 *
 * `beforeInputId` identifies the item that must follow the moved item.
 * MoveQueuedAgentInput defines this order. The Worker takes the item out of the list
 * first. It then puts the item back in front of `beforeInputId`. An empty
 * string moves the item to the end of its segment.
 *
 * A downward move points at the item after the target, because the removal
 * already shifted every item below the source up by one slot. An upward move
 * points at the target itself.
 *
 * A move stays inside ONE reorder segment (see {@link shareReorderSegment}):
 * the moved item and its target must share one. A downward move whose
 * follower is outside that segment -- absent, locked, or in another group --
 * takes the SEGMENT END (an empty `beforeInputId`), which the Worker resolves
 * as the end of the moved item's segment, not the queue's end. Specifying a locked
 * follower would be refused.
 */
export function resolveQueueMove(
  items: readonly QueuedAgentInput[],
  fromIndex: number,
  toIndex: number,
): QueueMove | undefined {
  const moved = items[fromIndex]
  const target = items[toIndex]
  if (!moved || !target || fromIndex === toIndex || !shareReorderSegment(moved, target))
    return undefined
  if (fromIndex < toIndex) {
    const follower = items[toIndex + 1]
    if (!follower || !shareReorderSegment(moved, follower))
      return { moved, beforeInputId: '' }
    return { moved, beforeInputId: follower.id }
  }
  return { moved, beforeInputId: target.id }
}

/**
 * The ids whose rows have at least one legal destination: their segment holds
 * another row. One pass, because every row asks the same question and a
 * per-row scan costs the square of the queue length on every snapshot.
 */
export function movableSegmentIds(items: readonly QueuedAgentInput[]): Set<string> {
  const sizes = new Map<number, number>()
  for (const item of items) {
    if (item.reorderSegment !== 0)
      sizes.set(item.reorderSegment, (sizes.get(item.reorderSegment) ?? 0) + 1)
  }
  const movable = new Set<string>()
  for (const item of items) {
    if ((sizes.get(item.reorderSegment) ?? 0) >= 2)
      movable.add(item.id)
  }
  return movable
}

/** {@link resolveQueueMove}, addressed by sortable id rather than by index. */
export function resolveQueueDrop(
  items: readonly QueuedAgentInput[],
  draggableId: string,
  droppableId: string,
): QueueMove | undefined {
  return resolveQueueMove(
    items,
    items.findIndex(candidate => dragIdOf(candidate) === draggableId),
    items.findIndex(candidate => dragIdOf(candidate) === droppableId),
  )
}
