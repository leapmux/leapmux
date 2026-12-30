import type { CollisionDetector, DragEventHandler } from '@thisbeyond/solid-dnd'
import type { LucideIcon } from 'lucide-solid'
import type { Accessor, Component } from 'solid-js'
import type { TabTitleLookup } from './agentMessageSender'
import type { AgentInputQueueSnapshot, QueuedAgentInput, QueuedInputDispatch } from '~/generated/proto/leapmux/v1/agent_pb'
import { closestCenter, DragDropProvider, SortableProvider } from '@thisbeyond/solid-dnd'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import Pencil from 'lucide-solid/icons/pencil'
import PencilOff from 'lucide-solid/icons/pencil-off'
import RotateCcw from 'lucide-solid/icons/rotate-ccw'
import SendHorizontal from 'lucide-solid/icons/send-horizontal'
import SquarePen from 'lucide-solid/icons/square-pen'
import Trash from 'lucide-solid/icons/trash'
import TriangleExclamationPoint from 'lucide-solid/icons/triangle-exclamation-point'
import UserPen from 'lucide-solid/icons/user-pen'
import Zap from 'lucide-solid/icons/zap'
import { createEffect, createMemo, createSignal, on, onCleanup, Show } from 'solid-js'
import { AgentProviderIcon } from '~/components/common/AgentProviderIcon'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { DragHandle } from '~/components/common/DragHandle'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { createDragCancelGuard, GuardedPointerSensor } from '~/components/shell/guardedPointerSensor'
import { AgentInputKind, AgentInputQueuePauseReason, AgentInputState } from '~/generated/proto/leapmux/v1/agent_pb'
import { formatLocalDateTime } from '~/lib/dateFormat'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedSortableRow } from '~/lib/dragRow'
import { formatBytes } from '~/lib/formatBytes'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import * as styles from './AgentInputQueue.css'
import { dragIdOf, isDeliveryFailedState, isLockedInputState, movableSegmentIds, queueHeadIndex, queueRowAction, requiresLoginRecovery, resolveQueueDrop, resolveQueueMove, shareReorderSegment } from './agentInputQueuePolicy'
import { agentMessageSenderLabel } from './agentMessageSender'
import { ClippedMarkdownPreview } from './ClippedMarkdownPreview'
import { capitalize } from './rendererUtils'

export interface AgentInputQueueProps {
  snapshot?: AgentInputQueueSnapshot
  clientId: string
  activeEditInputId?: string
  /**
   * The action that a row offers while the turn runs. STEER offers Steer,
   * PREEMPT offers Preempt (the agent takes no steer at this moment), and
   * anything else offers neither.
   */
  queuedInputDispatch: QueuedInputDispatch
  /**
   * The title of a tab that the browser holds, by its id. A message from another
   * agent states its sender by the title of the sender's tab.
   */
  tabTitle?: TabTitleLookup
  /**
   * The time from which the panel shows the row of an input, on the clock of
   * `performance.now()`, or `undefined` to show the row at once (see `revealTime`
   * of the queue store). Without it, the panel shows every row at once.
   */
  revealTimeOf?: (inputId: string) => number | undefined
  onEdit: (item: QueuedAgentInput, takeover: boolean) => void
  onCancelEdit: (item: QueuedAgentInput) => void
  onDelete: (item: QueuedAgentInput) => void
  onMove: (item: QueuedAgentInput, beforeInputId: string) => void
  onRetry: (item: QueuedAgentInput, confirmUncertain: boolean) => void
  onSteer: (item: QueuedAgentInput) => void
  onPreempt: (item: QueuedAgentInput) => void
}

/**
 * The operation a queued input performs.
 *
 * A table with `satisfies`, not a `switch` with a `default`. A new
 * `AgentInputKind` then fails the frontend typecheck instead of rendering as
 * "Message" and telling the user the wrong thing. `UNSPECIFIED` and
 * `USER_MESSAGE` both read "Message" on purpose.
 */
const OPERATION_LABELS = {
  [AgentInputKind.UNSPECIFIED]: 'Message',
  [AgentInputKind.USER_MESSAGE]: 'Message',
  [AgentInputKind.CLEAR_CONTEXT]: 'Clear context',
  [AgentInputKind.COMPACT_CONTEXT]: 'Compact context',
  [AgentInputKind.PLAN_EXECUTION]: 'Execute plan',
  [AgentInputKind.AUTO_RETRY_USAGE_LIMIT]: 'Auto-retry (usage limit)',
  [AgentInputKind.CONTROL_FEEDBACK]: 'Your feedback',
  [AgentInputKind.QUESTION_ANSWER]: 'Answer',
  [AgentInputKind.AUTO_RETRY_SERVER_ERROR]: 'Auto-retry (server error)',
  // A row that states its sender shows the sender's tab instead.
  [AgentInputKind.AGENT_MESSAGE]: 'Message from another agent',
  [AgentInputKind.AUTOMATION]: 'Automation',
} satisfies Record<AgentInputKind, string>

/**
 * What the queue does with an input right now.
 *
 * The same table shape as `OPERATION_LABELS`, for the same reason.
 */
const STATE_LABELS = {
  [AgentInputState.UNSPECIFIED]: 'Queued',
  [AgentInputState.QUEUED]: 'Queued',
  [AgentInputState.DISPATCHING]: 'Sending',
  [AgentInputState.FAILED]: 'Failed',
  [AgentInputState.DELIVERY_UNCERTAIN]: 'Delivery uncertain',
  [AgentInputState.AWAITING_ECHO]: 'Sent, waiting for the agent to read it',
} satisfies Record<AgentInputState, string>

// A Worker ahead of this client sends an enum number that the generated table
// has no key for, so both lookups keep a runtime fallback. protobuf-es passes
// an unknown number through unchanged.
function operationLabel(kind: AgentInputKind): string {
  return OPERATION_LABELS[kind] ?? OPERATION_LABELS[AgentInputKind.UNSPECIFIED]
}

/**
 * The state of a row. A preempted input that waits for a compaction is not just
 * queued: it is the next one, and the running turn is not its reason to wait.
 */
function stateLabel(item: QueuedAgentInput): string {
  if (item.preemptsAfterCompaction)
    return 'Next, waiting for the compaction to end'
  return STATE_LABELS[item.state] ?? STATE_LABELS[AgentInputState.UNSPECIFIED]
}

function attachmentLabel(item: QueuedAgentInput): string {
  return item.attachments
    .map(attachment => `${attachment.filename} (${formatBytes(attachment.size)})`)
    .join(', ')
}

/**
 * The full local weekday/date/time/timezone text for a scheduled row, or ''
 * when the item is immediate. Parsed and validated first, so malformed data
 * never renders `Invalid Date`; an unreadable timestamp reads as no schedule
 * rather than as a wrong one.
 */
function scheduleLabel(item: QueuedAgentInput): string {
  if (!item.scheduledAt)
    return ''
  const at = new Date(item.scheduledAt)
  return Number.isNaN(at.getTime())
    ? ''
    : formatLocalDateTime(at)
}

/**
 * The class every icon-only row action carries: Oat's `outline` look plus this
 * row's square geometry.
 *
 * One constant, because `RowAction` and the Delete `ConfirmButton` must render
 * the same square. A second spelling let one of them drift.
 */
const ROW_ACTION_CLASS = `outline ${styles.iconAction}`

/**
 * One action in a queue row.
 *
 * The label never renders: it gives the button its name through the tooltip and
 * through the accessibility tree, which is where an icon-only control has to
 * state it. Every by-name lookup in the tests and in the E2E specs still
 * resolves, because an `aria-label` is what those lookups read.
 */
const RowAction: Component<{
  icon: LucideIcon
  label: string
  disabled?: boolean
  onClick: () => void
}> = props => (
  <Tooltip text={props.label} ariaLabel>
    <button
      class={ROW_ACTION_CLASS}
      type="button"
      disabled={props.disabled}
      onClick={() => props.onClick()}
    >
      <Icon icon={props.icon} size="xs" />
    </button>
  </Tooltip>
)

/**
 * One LABELLED action in a queue row: an icon beside a word.
 *
 * The sibling of {@link RowAction}, and it exists for the same reason
 * `ROW_ACTION_CLASS` does -- Steer and Preempt must render the same control, and
 * a second spelling of the wrapper is what lets one of them drift. Exactly one of
 * the two is ever offered, so a reader who compares them compares the styling
 * and the structure, which now live here once.
 *
 * `tooltip` and `label` are separate: the tooltip may state a whole sentence
 * (Preempt does), while the label is the word the button shows and, through
 * `ariaLabel`, the name every by-name lookup reads.
 */
const LabelledRowAction: Component<{
  icon: LucideIcon
  label: string
  tooltip: string
  onClick: () => void
}> = props => (
  <Tooltip text={props.tooltip} ariaLabel={props.label}>
    <button class={styles.steerAction} type="button" onClick={() => props.onClick()}>
      <Icon icon={props.icon} size="xs" />
      <span>{props.label}</span>
    </button>
  </Tooltip>
)

export const AgentInputQueue: Component<AgentInputQueueProps> = (props) => {
  const allItems = () => props.snapshot?.items ?? []
  // Each tick reads the clock again: a held-back row reaches its time with no new snapshot.
  const [revealTick, setRevealTick] = createSignal(0)
  /**
   * The rows that the panel shows, and the next time at which a held-back row
   * shows, from ONE read of the clock. A second read could fall after a reveal
   * time that the first read had not reached, and then no timer would remain to
   * show that row.
   */
  const reveal = createMemo(() => {
    revealTick()
    const now = performance.now()
    const visible: QueuedAgentInput[] = []
    let nextRevealAt = Number.POSITIVE_INFINITY
    for (const item of allItems()) {
      const revealAt = props.revealTimeOf?.(item.id)
      if (revealAt === undefined || now >= revealAt)
        visible.push(item)
      else
        nextRevealAt = Math.min(nextRevealAt, revealAt)
    }
    return { visible, nextRevealAt, now }
  })
  /**
   * The rows of the panel: every input of the queue, less the row of an input that
   * the queue store holds back (see mayHoldBackQueueRow). The panel opens on, numbers,
   * and moves these rows. A held-back row offers no head action and shares no
   * reorder segment, so no move of a visible row crosses it.
   */
  const items = createMemo(() => reveal().visible)
  // Read the rows again when the next held-back row reaches its time.
  createEffect(() => {
    const { nextRevealAt, now } = reveal()
    if (nextRevealAt === Number.POSITIVE_INFINITY)
      return
    const timer = setTimeout(() => setRevealTick(tick => tick + 1), nextRevealAt - now)
    onCleanup(() => clearTimeout(timer))
  })
  /**
   * Stable string keys, and a live lookup from a key to its item.
   *
   * `<For>` over the items themselves keys by object REFERENCE, and every
   * snapshot the Worker pushes replaces the whole array with freshly decoded
   * objects. Each of those pushes then disposed and rebuilt every row, which
   * threw away what the row's DOM was holding: an armed Delete button lost its
   * armed state between the user's two clicks, and a drag in flight lost its
   * drop preview. It also rebuilt every Tooltip, every sortable registration
   * and every drag activator of every row, on every queue event.
   *
   * Keys are strings, so the `<For>` inside `KeyedFor` reconciles only when a
   * row is added, removed, or reordered. Every other field is read INSIDE the
   * row through the `item()` accessor, where Solid updates in place.
   */
  const { keys, byKey } = createKeyedRows(items, dragIdOf)
  // O(1) per row, and one pass per change. A per-row `indexOf` would cost the
  // square of the queue length on every snapshot.
  const indexByKey = createMemo(() => new Map(keys().map((key, index) => [key, index])))
  // ONE scan for the whole list, not one scan per row. Each row asks the same
  // question, so a per-row scan costs the square of the queue length on every
  // snapshot that the Worker sends.
  const anyItemIsEdited = createMemo(() => items().some(candidate => !!candidate.editOwnerClientId))

  const handleDragEnd: DragEventHandler = ({ draggable, droppable }) => {
    if (!draggable || !droppable)
      return
    const drop = resolveQueueDrop(items(), String(draggable.id), String(droppable.id))
    if (drop)
      props.onMove(drop.moved, drop.beforeInputId)
  }

  /**
   * Keep only the rows of the dragged row's segment as collision candidates.
   *
   * `createSortable` registers a droppable for every row, whether or not the
   * queue can displace it, so the Worker's own row won the collision like any
   * other. `SortableProvider` then PREVIEWED that move -- the rows visibly
   * reflowed -- and `handleDragEnd` discarded it, because `resolveQueueMove`
   * refuses a target outside the segment. The row returned to its position
   * without an explanation.
   *
   * Filtering here keeps the preview and the drop on one answer: the pointer
   * lands on the first LEGAL slot instead. The filter compares the same
   * Worker-derived segments as `resolveQueueMove`, so it cannot offer a row
   * across a locked one.
   */
  const dropTarget: CollisionDetector = (draggable, droppables, context) => {
    const dragged = byKey().get(String(draggable.id))
    return closestCenter(
      draggable,
      droppables.filter((candidate) => {
        const item = byKey().get(String(candidate.id))
        return item !== undefined && dragged !== undefined && shareReorderSegment(dragged, item)
      }),
      context,
    )
  }

  const move = (fromIndex: number, toIndex: number) => {
    const resolved = resolveQueueMove(items(), fromIndex, toIndex)
    if (resolved)
      props.onMove(resolved.moved, resolved.beforeInputId)
  }

  // ONE scan for the whole list, for the same reason as `anyItemIsEdited`: every
  // row asks the same question, so a per-row scan costs the square of the queue
  // length on every snapshot. The segment scan replaces the old movable count:
  // a row has a destination exactly when its contiguous, unlocked, same-group
  // segment holds another row, so a lone immediate row ahead of a future item
  // no longer lifts only to snap back.
  const movableIds = createMemo(() => movableSegmentIds(items()))
  // The head comes from the whole queue, so a visible row never stands in for
  // a held-back head.
  const headId = createMemo(() => allItems()[queueHeadIndex(allItems())]?.id)

  /**
   * Whether this key's row can be dragged, resolved through the LIVE queue.
   *
   * Read through `byKey()` and never from an item the row captured at mount.
   * The row keeps its identity now, so a captured item would freeze this at the
   * state the row started with, and a row that becomes locked would keep a
   * live grip and live drag activators.
   *
   * The question is whether this row has a legal DESTINATION, which is what
   * `resolveQueueMove` answers for the two arrow buttons. That function permits
   * a move between two rows of one reorder segment only, so a destination
   * exists exactly when the row's segment holds a second row. A
   * count of the whole queue is not the same test: a queue of one locked
   * row and one queued row has two rows and no legal move, and the queued row
   * would lift and snap back with nothing saying why.
   *
   * Withholding the activators also removes the cursor and the visible touch
   * grip, so the row does not offer an operation that cannot change its
   * position.
   */
  const canDragKey = (key: string) => {
    const item = byKey().get(key)
    return !!item && movableIds().has(item.id)
  }

  /**
   * The per-row drag wiring, created in the FOR-ROW owner.
   *
   * Outside the `<Show>` that resolves the item, so a tick where the lookup
   * misses cannot dispose the sortable and drop a drag mid-gesture. The key is
   * the row's identity for the whole of its life, so the sortable id is fixed
   * at creation.
   */
  const setupRowDnd = (key: string) => {
    // A vertical list: the row must not travel sideways past the queue.
    const dragRow = createGuardedSortableRow(key, undefined, 'y')
    const [rowEl, setRowEl] = createSignal<HTMLElement>()
    // Fine-pointer presses on the row body drag it; touch presses do not, so a
    // swipe still scrolls the queue. The grip carries the raw activators, which
    // is the only route a touch drag takes.
    // oxlint-disable-next-line solid/reactivity -- attachDragActivators reads this inside its own createEffect
    attachDragActivators(() => (canDragKey(key)
      ? rowEl()
      : undefined), dragRow.bodyActivators, { touch: 'block' })
    return {
      dragRow,
      rowEl,
      setRowEl,
      canDrag: () => canDragKey(key),
    }
  }

  const renderRow = (item: Accessor<QueuedAgentInput>, key: string, dnd: ReturnType<typeof setupRowDnd>) => {
    const index = () => indexByKey().get(key) ?? -1
    const isHead = () => item().id === headId()
    const isLocked = () => isLockedInputState(item().state)
    // The keyboard chord reads the same rule (queueAdvanceAction), so it
    // cannot fire an action that the row hides.
    const rowAction = () => queueRowAction(props.queuedInputDispatch, item())
    const editedByMe = () => item().editOwnerClientId === props.clientId
    const editedByOther = () => !!item().editOwnerClientId && !editedByMe()
    // This row has no edit owner, so the shared scan needs no exclusion
    // for this row: it can only add a false term.
    const requiresTakeover = () => editedByOther() || (!item().editOwnerClientId && anyItemIsEdited())
    const retryable = () => isDeliveryFailedState(item().state)
    const heldDiagnostic = () => isHead() && item().state === AgentInputState.QUEUED
      && props.snapshot?.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY
    // The edit slot holds ONE button, and who owns the edit decides
    // which. A memo keeps the five cases in one place, so the icon,
    // the name and the handler of a case cannot drift apart.
    const editAction = createMemo(() => {
      // The Worker states, in the snapshot, each item that it refuses to
      // edit, such as a message that an agent wrote, with the words of its
      // refusal. The button stays, disabled, so that its tooltip says why the
      // row offers no edit. The browser keeps no rule of its own.
      const refusal = item().editRefusal
      if (refusal) {
        return {
          icon: PencilOff,
          label: capitalize(refusal),
          disabled: true,
          onClick: () => {},
        }
      }
      if (requiresTakeover()) {
        return {
          icon: UserPen,
          label: 'Take Over',
          disabled: isLocked(),
          onClick: () => props.onEdit(item(), true),
        }
      }
      if (!editedByMe()) {
        return {
          icon: Pencil,
          label: 'Edit',
          disabled: isLocked(),
          onClick: () => props.onEdit(item(), false),
        }
      }
      return props.activeEditInputId === item().id
        ? {
            icon: PencilOff,
            label: 'Cancel Edit',
            disabled: isLocked(),
            onClick: () => props.onCancelEdit(item()),
          }
        : {
            icon: SquarePen,
            label: 'Resume Edit',
            disabled: isLocked(),
            onClick: () => props.onEdit(item(), false),
          }
    })

    return (
      <div
        ref={(el) => {
          dnd.setRowEl(el)
          // Node registration only. Activation lives on the guarded
          // body and on the grip, never on the whole row.
          dnd.dragRow.ref(el)
        }}
        class={styles.item}
        classList={{
          [styles.itemDragging]: dnd.dragRow.isActiveDraggable,
          [styles.itemDraggable]: dnd.canDrag(),
        }}
        style={dnd.dragRow.style()}
        data-testid={`queued-input-${item().id}`}
        data-input-state={String(item().state)}
      >
        {/*
          Kept in the row whether or not this row can move, so a locked row
          does not shift its text one slot left. `dragHandleInert` hides it
          without removing its box, and the activators go away with it -- an
          affordance that cannot drag must not look like one.
        */}
        <DragHandle
          activators={() => (dnd.canDrag()
            ? dnd.dragRow.gripActivators()
            : undefined)}
          testId={`queue-drag-handle-${item().id}`}
          {...(dnd.canDrag()
            ? {}
            : { class: styles.dragHandleInert })}
        />
        <div class={styles.body}>
          <ClippedMarkdownPreview
            text={item().text || undefined}
            truncate
            fallback="(attachments only)"
            class={styles.preview}
            testId={`queue-preview-${item().id}`}
          />
          <div class={styles.metadata}>
            <Show when={item().sender} keyed fallback={operationLabel(item().kind)}>
              {sender => (
                <span class={styles.sender} data-testid={`queue-sender-${item().id}`}>
                  <AgentProviderIcon provider={sender.provider} size={12} />
                  {agentMessageSenderLabel(sender, props.tabTitle)}
                </span>
              )}
            </Show>
            {' · '}
            {stateLabel(item())}
            <Show when={scheduleLabel(item())}>
              {label => ` · Scheduled for ${label()}`}
            </Show>
            <Show when={item().attachments.length > 0}>
              {` · ${attachmentLabel(item())}`}
            </Show>
          </div>
          <Show when={item().error}>
            <Show when={heldDiagnostic()} fallback={<div class={styles.error}>{item().error}</div>}>
              <details>
                <summary>Details</summary>
                <div class={styles.error}>{item().error}</div>
              </details>
            </Show>
          </Show>
        </div>
        <div class={styles.actions}>
          <RowAction
            icon={ArrowUp}
            label="Move Up"
            disabled={!resolveQueueMove(items(), index(), index() - 1)}
            onClick={() => move(index(), index() - 1)}
          />
          <RowAction
            icon={ArrowDown}
            label="Move Down"
            disabled={!resolveQueueMove(items(), index(), index() + 1)}
            onClick={() => move(index(), index() + 1)}
          />
          <RowAction
            icon={editAction().icon}
            label={editAction().label}
            onClick={() => editAction().onClick()}
            disabled={editAction().disabled}
          />
          {/*
            Delete takes a second click, because an icon carries no word to read
            before the press and the queued input is gone for good. The armed
            state swaps the bin for a warning sign and turns the outline red,
            and `confirmTooltip` changes the button's name so a screen reader
            hears the armed state too.
          */}
          <ConfirmButton
            class={ROW_ACTION_CLASS}
            tooltip="Delete"
            confirmTooltip="Confirm Delete?"
            confirmLabel={<Icon icon={TriangleExclamationPoint} size="xs" />}
            disabled={isLocked()}
            onClick={() => props.onDelete(item())}
          >
            <Icon icon={Trash} size="xs" />
          </ConfirmButton>
          <Show when={isHead() && retryable() && !item().editOwnerClientId && !requiresLoginRecovery(props.snapshot)}>
            <RowAction
              icon={RotateCcw}
              label="Retry"
              onClick={() => props.onRetry(item(), item().state === AgentInputState.DELIVERY_UNCERTAIN)}
            />
          </Show>
          {/*
            Steer and Preempt stay last, so the one button that still shows a
            word sits at the end of the row and the squares before it keep an
            even rhythm. At most one of the two is offered: STEER offers Steer,
            PREEMPT offers Preempt, and NONE offers neither.

            `canSteer` and `canPreempt` come from the Worker, which computes
            them with the same expression that the store's guards apply. The
            browser must never re-implement that precondition: a new input kind
            would then offer a button that the Worker refuses. A row behind the
            head can offer one too, because the Worker moves that row to the
            head before it steers or preempts.
          */}
          <Show when={rowAction() === 'steer'}>
            <LabelledRowAction icon={SendHorizontal} label="Steer" tooltip="Steer" onClick={() => props.onSteer(item())} />
          </Show>
          <Show when={rowAction() === 'preempt'}>
            <LabelledRowAction
              icon={Zap}
              label="Preempt"
              tooltip="Interrupt the running turn and send this message next. A running compaction ends first."
              onClick={() => props.onPreempt(item())}
            />
          </Show>
        </div>
      </div>
    )
  }

  const QueueRows = () => {
    let queue!: HTMLDivElement
    // Solid can replace one child before reinserting the displaced row. A layout
    // read between those writes gives the chat a taller viewport and the browser
    // clamps its scrollTop. ResizeObserver sees only the final, unchanged size.
    // Hold the height before KeyedFor receives the new order. A separate render
    // effect can run after the DOM moves, when the chat has already scrolled.
    const rowKeys = createMemo(on(keys, (next, previous) => {
      if (previous?.length === next.length) {
        queue.style.minHeight = `${queue.getBoundingClientRect().height}px`
        queueMicrotask(() => {
          queue.style.minHeight = ''
        })
      }
      return next
    }))

    return (
      <div ref={queue} class={styles.root} data-testid="agent-input-queue">
        <KeyedFor each={rowKeys()} lookup={key => byKey().get(key)} rowSetup={setupRowDnd}>
          {renderRow}
        </KeyedFor>
      </div>
    )
  }

  const cancelGuard = createDragCancelGuard()

  return (
    <Show when={items().length > 0}>
      {/*
        The queue owns its OWN drag context, rather than registering with the
        shell's `SectionDragProvider` the way tab drags do. Nothing ever leaves
        this list -- an input reorders inside its own queue and nowhere else --
        so there is no cross-surface interaction to preserve, and reaching up to
        a sidebar-level context would couple the composer to the shell and break
        it in every test that renders the panel on its own. The shadowing this
        creates is confined to the list's own subtree.
      */}
      <DragDropProvider
        onDragStart={cancelGuard.onDragStart}
        onDragEnd={cancelGuard.onDragEnd(handleDragEnd)}
        collisionDetector={dropTarget}
      >
        {/* The stock pointer sensor plus this app's guards: a touch press only
            starts a drag from a grip, so a finger that swipes the queue still
            scrolls it. See ~/components/shell/guardedPointerSensor.ts. */}
        <GuardedPointerSensor onCancel={cancelGuard.onCancel} />
        <SortableProvider ids={keys()}>
          <QueueRows />
        </SortableProvider>
      </DragDropProvider>
    </Show>
  )
}
