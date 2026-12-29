import type { MessageInitShape } from '@bufbuild/protobuf'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  AgentInputKind,
  AgentInputProcessRecoverySchema,
  AgentInputQueuePauseReason,
  AgentInputQueueSnapshotSchema,
  AgentInputState,
  AgentMessageSenderSchema,
  AgentProvider,
  QueuedAgentInputSchema,
  QueuedInputDispatch,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { _resetMarkdownCache } from '~/lib/renderMarkdown'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { flush } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting, unhoverTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { pointerEvent } from '~/test-support/pointer'
import { AgentInputQueue } from './AgentInputQueue'
import { IMMEDIATE_INPUT_REVEAL_DELAY_MS } from './agentInputQueuePolicy'

/**
 * A row with the segment that the Worker sends for a queue of one immediate
 * run: 0 for a locked row, and 1 for every other row. A fixture with several
 * segments states them.
 */
function item(id: string, overrides: MessageInitShape<typeof QueuedAgentInputSchema> = {}) {
  const state = overrides.state ?? AgentInputState.QUEUED
  const lockedState = state === AgentInputState.DISPATCHING || state === AgentInputState.AWAITING_ECHO
  return create(QueuedAgentInputSchema, {
    id,
    text: `text ${id}`,
    kind: AgentInputKind.USER_MESSAGE,
    state,
    reorderSegment: lockedState ? 0 : 1,
    ...overrides,
  })
}

function snapshotOf(items: ReturnType<typeof item>[], recovery = false) {
  return create(AgentInputQueueSnapshotSchema, {
    items,
    ...(recovery
      ? {
          processRecovery: create(AgentInputProcessRecoverySchema, {
            outputGeneration: 1n,
            agentSessionId: 'session-1',
            agentProvider: AgentProvider.CODEX,
            processInstanceId: 'process-1',
          }),
        }
      : {}),
  })
}

function renderQueue(overrides: {
  items?: ReturnType<typeof item>[]
  queuedInputDispatch?: QueuedInputDispatch
  activeEditInputId?: string
  recovery?: boolean
  tabTitle?: (tabId: string) => string | undefined
} = {}) {
  const handlers = {
    onEdit: vi.fn(),
    onCancelEdit: vi.fn(),
    onDelete: vi.fn(),
    onMove: vi.fn(),
    onRetry: vi.fn(),
    onSteer: vi.fn(),
    onPreempt: vi.fn(),
  }
  // A SIGNAL, not a fixed value, because the Worker pushes a whole new snapshot
  // for every queue event -- new objects, new array, same ids. `push` replays
  // that, which is what the keyed-row cases below need.
  const [snapshot, setSnapshot] = createSignal(snapshotOf(overrides.items ?? [
    item('one'),
    item('two'),
  ], overrides.recovery))
  render(() => (
    <AgentInputQueue
      snapshot={snapshot()}
      clientId="client-a"
      {...(overrides.activeEditInputId !== undefined
        ? { activeEditInputId: overrides.activeEditInputId }
        : {})}
      queuedInputDispatch={overrides.queuedInputDispatch ?? QueuedInputDispatch.NONE}
      {...(overrides.tabTitle !== undefined
        ? { tabTitle: overrides.tabTitle }
        : {})}
      {...handlers}
    />
  ))
  return {
    ...handlers,
    /** Deliver a fresh snapshot, exactly as an `inputQueueChanged` event does. */
    push: (items: ReturnType<typeof item>[]) => setSnapshot(snapshotOf(items)),
  }
}

describe('AgentInputQueue', () => {
  it('preserves the measured queue height only while moving rows', async () => {
    const { push } = renderQueue({
      items: [
        item('one'),
        item('two'),
        item('three'),
      ],
    })
    const queue = screen.getByTestId('agent-input-queue')
    const first = screen.getByTestId('queued-input-one')
    const measure = vi.spyOn(queue, 'getBoundingClientRect').mockImplementation(() => {
      expect(queue.firstElementChild).toBe(first)
      return new DOMRect(0, 0, 400, 166.5)
    })
    push([
      item('two'),
      item('three'),
      item('one'),
    ])
    expect(queue.lastElementChild).toBe(first)
    expect(queue.style.minHeight).toBe('166.5px')
    await flush()
    expect(queue.style.minHeight).toBe('')

    measure.mockReset()
    push([
      item('two'),
      item('three'),
      item('one', { text: 'edited' }),
    ])
    push([
      item('two'),
      item('three'),
    ])
    expect(measure).not.toHaveBeenCalled()
    expect(queue.style.minHeight).toBe('')
  })

  it('keeps recovery off the held row', async () => {
    const handlers = renderQueue({
      recovery: true,
      items: [
        item('held'),
      ],
    })
    const row = within(screen.getByTestId('queued-input-held'))
    expect(row.queryByRole('button', { name: 'Recover Login' })).toBeNull()
    expect(handlers.onRetry).not.toHaveBeenCalled()
    expect(handlers.onSteer).not.toHaveBeenCalled()
  })

  it('keeps uncertain input separate from process recovery', async () => {
    const handlers = renderQueue({
      recovery: true,
      items: [
        item('uncertain', { state: AgentInputState.DELIVERY_UNCERTAIN }),
      ],
    })
    const row = within(screen.getByTestId('queued-input-uncertain'))
    expect(row.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
    expect(row.queryByRole('button', { name: 'Recover Login' })).toBeNull()
    expect(handlers.onRetry).not.toHaveBeenCalled()
  })
  it('labels an awaiting-echo row and disables its actions', () => {
    renderQueue({
      items: [
        item('sent', { state: AgentInputState.AWAITING_ECHO }),
        item('next'),
      ],
    })
    const row = screen.getByTestId('queued-input-sent')
    expect(row).toHaveTextContent('Sent, waiting for the agent to read it')
    for (const name of [
      'Move Up',
      'Move Down',
      'Edit',
      'Delete',
    ])
      expect(within(row).getByRole('button', { name })).toBeDisabled()
    expect(screen.getByTestId('queue-drag-handle-sent').className).toContain('dragHandleInert')
    expect(row).toHaveAttribute('data-input-state', String(AgentInputState.AWAITING_ECHO))
  })

  it('offers Steer on the first queued row behind an awaiting-echo row', async () => {
    const handlers = renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        item('sent', { state: AgentInputState.AWAITING_ECHO }),
        item('next', { canSteer: true }),
      ],
    })
    await fireEvent.click(within(screen.getByTestId('queued-input-next')).getByRole('button', { name: 'Steer' }))
    expect(handlers.onSteer).toHaveBeenCalledWith(expect.objectContaining({ id: 'next' }))
  })

  it('disables takeover on an awaiting-echo row when another row has an edit owner', () => {
    renderQueue({
      items: [
        item('sent', { state: AgentInputState.AWAITING_ECHO }),
        item('edited', { editOwnerClientId: 'other' }),
      ],
    })
    expect(within(screen.getByTestId('queued-input-sent')).getByRole('button', { name: 'Take Over' })).toBeDisabled()
  })

  it('renders operation, state, text, and attachment metadata', () => {
    renderQueue({
      items: [
        item('compact', {
          text: '/compact',
          kind: AgentInputKind.COMPACT_CONTEXT,
          attachments: [
            {
              $typeName: 'leapmux.v1.QueuedAgentInputAttachment',
              filename: 'a.txt',
              mimeType: 'text/plain',
              size: 4n,
              order: 0,
            },
            {
              $typeName: 'leapmux.v1.QueuedAgentInputAttachment',
              filename: 'b.txt',
              mimeType: 'text/plain',
              size: 1536n,
              order: 1,
            },
          ],
        }),
      ],
    })
    expect(screen.getByText('/compact')).toBeInTheDocument()
    expect(screen.getByText(/Compact context · Queued · a\.txt \(4 B\), b\.txt \(1\.5 KiB\)/)).toBeInTheDocument()
  })

  it('renders the Answer label for a question answer input', () => {
    renderQueue({
      items: [
        item('answer', { text: 'Red', kind: AgentInputKind.QUESTION_ANSWER }),
      ],
    })
    expect(screen.getByText('Red')).toBeInTheDocument()
    expect(screen.getByText(/Answer · Queued/)).toBeInTheDocument()
  })

  it('moves an input up with the keyboard action', async () => {
    const handlers = renderQueue()
    const second = screen.getByTestId('queued-input-two')
    await fireEvent.click(within(second).getByRole('button', { name: 'Move Up' }))
    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'two' }), 'one')
  })

  // Move Down passes the item TWO slots below, because the Worker takes the
  // item out of the list before it looks the target up. `index + 1` would name
  // the item's own new position, which makes the button a silent no-op.
  it('moves an input down with the keyboard action', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
        item('three'),
      ],
    })
    const first = screen.getByTestId('queued-input-one')
    await fireEvent.click(within(first).getByRole('button', { name: 'Move Down' }))
    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }), 'three')
  })

  it('moves the second-to-last input to the end with the keyboard action', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
        item('three'),
      ],
    })
    const second = screen.getByTestId('queued-input-two')
    await fireEvent.click(within(second).getByRole('button', { name: 'Move Down' }))
    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'two' }), '')
  })

  // THREE rows, so two remain movable once the head dispatches. A two-row queue
  // whose head dispatches leaves the other row no destination at all, which the
  // case below covers.
  it('gives a dispatching row an inert grip, so it offers no drag it cannot do', () => {
    renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
        item('three'),
      ],
    })
    const dispatching = screen.getByTestId('queue-drag-handle-one')
    const movable = screen.getByTestId('queue-drag-handle-two')
    // Hidden rather than REMOVED, so the grip keeps its flex slot and the row's
    // text does not shift one column left. The element being in the document is
    // the half jsdom can check; `visibility: hidden` versus `display: none` is a
    // declaration in `./AgentInputQueue.css.ts`, and vitest loads no stylesheet.
    expect(dispatching).toBeInTheDocument()
    expect(dispatching.className).toContain('dragHandleInert')
    expect(movable.className).not.toContain('dragHandleInert')
  })

  it('withholds the drag activators from a dispatching row grip', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
        item('three'),
      ],
    })
    await flush()
    // An affordance that cannot drag must not behave like one. Hiding the grip
    // is only half of it: without withholding the activators, a press that
    // reached the hidden box would still lift the row.
    screen.getByTestId('queue-drag-handle-one').dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, pointerType: 'touch' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 10, y: 90, pointerType: 'touch' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 10, y: 90, pointerType: 'touch' }))
    expect(handlers.onMove).not.toHaveBeenCalled()
    expect(screen.getByTestId('queued-input-one').className).not.toContain('itemDragging')
  })

  // The queue has two ROWS and one movable row, so no legal destination exists:
  // `resolveQueueMove` refuses a DISPATCHING row at either end and refuses a
  // move onto the row itself. A row count cannot see this, which is why the
  // affordance follows the count of MOVABLE rows.
  it('offers no drag when the only other row is dispatching', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
      ],
    })
    await flush()
    const row = screen.getByTestId('queued-input-two')
    const grip = screen.getByTestId('queue-drag-handle-two')

    expect(row.className).not.toContain('itemDraggable')
    expect(grip.className).toContain('dragHandleInert')

    grip.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, pointerType: 'touch' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 10, y: 90, pointerType: 'touch' }))
    await flush()
    const dragStarted = row.className.includes('itemDragging')
    document.dispatchEvent(pointerEvent('pointerup', { x: 10, y: 90, pointerType: 'touch' }))

    expect(dragStarted).toBe(false)
    expect(handlers.onMove).not.toHaveBeenCalled()
  })

  // The head finishes dispatching, so a second movable row appears and the drag
  // affordance must come back on its own.
  it('restores the drag affordance once a dispatching head becomes queued', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
      ],
    })
    await flush()
    expect(screen.getByTestId('queued-input-two').className).not.toContain('itemDraggable')

    handlers.push([
      item('one'),
      item('two'),
    ])
    await flush()

    expect(screen.getByTestId('queued-input-two').className).toContain('itemDraggable')
    expect(screen.getByTestId('queue-drag-handle-two').className).not.toContain('dragHandleInert')
  })

  it('removes all drag wiring when the queue shrinks to one input', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
      ],
    })
    await flush()
    const row = screen.getByTestId('queued-input-one')
    const grip = screen.getByTestId('queue-drag-handle-one')

    expect(row.className).toContain('itemDraggable')
    expect(grip.className).not.toContain('dragHandleInert')

    handlers.push([
      item('one'),
    ])
    await flush()

    expect(row.className).not.toContain('itemDraggable')
    expect(grip.className).toContain('dragHandleInert')

    grip.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 10, pointerType: 'touch' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 10, y: 90, pointerType: 'touch' }))
    await flush()
    const dragStarted = row.className.includes('itemDragging')
    document.dispatchEvent(pointerEvent('pointerup', { x: 10, y: 90, pointerType: 'touch' }))

    expect(dragStarted).toBe(false)
    expect(handlers.onMove).not.toHaveBeenCalled()
  })

  it('turns a drop into onMove, which is the wiring the arithmetic tests cannot reach', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
      ],
    })
    await flush()
    // Drives the REAL sensor and the real solid-dnd context, so this covers
    // `onDragEnd`, the `SortableProvider` ids, and the `qi-` prefix on both
    // sides. Every rect is zero in jsdom, so `closestCenter` measures every
    // droppable at distance 0 and keeps the FIRST it saw -- the head. The drop
    // target is therefore deterministic, and the geometry stays with the
    // Playwright specs.
    screen.getByTestId('queued-input-two').dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 50, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 70, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 90, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 50, y: 90, pointerType: 'mouse' }))

    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'two' }), 'one')
  })

  it('drops onto the first slot the dispatching head leaves free', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
        item('three'),
      ],
    })
    await flush()
    // The head is a droppable like any other, so it used to win this collision:
    // the list previewed the move and `handleDragEnd` then discarded it, leaving
    // the row snapped back with no message. The collision detector takes every
    // DISPATCHING row out of the candidates, so the drop lands on the first
    // legal slot instead. Every rect is zero in jsdom, so `closestCenter` keeps
    // the FIRST candidate it saw -- which the filter makes `qi-two`.
    screen.getByTestId('queued-input-three').dispatchEvent(pointerEvent('pointerdown', { x: 50, y: 50, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 70, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 50, y: 90, pointerType: 'mouse' }))
    document.dispatchEvent(pointerEvent('pointerup', { x: 50, y: 90, pointerType: 'mouse' }))

    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'three' }), 'two')
  })

  it('keeps an armed Delete armed across a snapshot the Worker pushes', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
      ],
    })
    await fireEvent.click(within(screen.getByTestId('queued-input-one')).getByRole('button', { name: 'Delete' }))
    expect(screen.getByRole('button', { name: 'Confirm Delete?' })).toBeInTheDocument()

    // Any queue event at all delivers a whole new snapshot with new objects. A
    // reference-keyed list rebuilt every row here, so the armed state vanished
    // between the user's two clicks and the second click merely re-armed.
    handlers.push([
      item('one'),
      item('two', { state: AgentInputState.FAILED, error: 'offline' }),
    ])
    await flush()

    const armed = screen.getByRole('button', { name: 'Confirm Delete?' })
    expect(armed).toBeInTheDocument()
    await fireEvent.click(armed)
    expect(handlers.onDelete).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }))
  })

  it('follows a row into DISPATCHING without remounting it', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
        item('two'),
      ],
    })
    await flush()
    const grip = screen.getByTestId('queue-drag-handle-one')
    expect(grip.className).not.toContain('dragHandleInert')

    handlers.push([
      item('one', { state: AgentInputState.DISPATCHING }),
      item('two'),
    ])
    await flush()

    // The SAME node, because the row's key did not change. Every per-item read
    // in the row therefore has to go through the live accessor; one that
    // captured the item at mount would still report the row as draggable.
    expect(screen.getByTestId('queue-drag-handle-one')).toBe(grip)
    expect(grip.className).toContain('dragHandleInert')
    expect(within(screen.getByTestId('queued-input-two')).getByRole('button', { name: 'Move Up' })).toBeDisabled()
  })

  it('does not move an item across a dispatching head', () => {
    renderQueue({
      items: [
        item('one', { state: AgentInputState.DISPATCHING }),
        item('two'),
      ],
    })
    const second = screen.getByTestId('queued-input-two')
    expect(within(second).getByRole('button', { name: 'Move Up' })).toBeDisabled()
  })

  it('shows Take Over for an edit owned by another client', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { editOwnerClientId: 'client-b' }),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Take Over' }))
    expect(handlers.onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }), true)
  })

  it('requires takeover before editing a different item', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { editOwnerClientId: 'client-a' }),
        item('two'),
      ],
      activeEditInputId: 'one',
    })
    const second = screen.getByTestId('queued-input-two')

    await fireEvent.click(within(second).getByRole('button', { name: 'Take Over' }))

    expect(handlers.onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'two' }), true)
    expect(within(second).queryByRole('button', { name: /^Edit$/ })).not.toBeInTheDocument()
  })

  it('resumes an owned edit that this panel has not loaded', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { editOwnerClientId: 'client-a' }),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Resume Edit' }))
    expect(handlers.onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }), false)
  })

  it('cancels the owned edit that this panel loaded', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { editOwnerClientId: 'client-a' }),
      ],
      activeEditInputId: 'one',
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Cancel Edit' }))
    expect(handlers.onCancelEdit).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }))
  })

  // The steering precondition lives in the Worker, which reports it per item as
  // `canSteer`. These cases pin that the browser only reads the flag; the
  // precondition itself is covered by the store's own tests. A row behind the
  // head can carry it, because the Worker moves that row to the head first.
  it('offers Steer on every row that the Worker marks steerable', async () => {
    const handlers = renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        item('one', { canSteer: true }),
        item('two', { canSteer: true }),
        item('three', { canSteer: false }),
      ],
    })
    expect(screen.getAllByRole('button', { name: 'Steer' })).toHaveLength(2)
    expect(within(screen.getByTestId('queued-input-three')).queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()

    await fireEvent.click(within(screen.getByTestId('queued-input-two')).getByRole('button', { name: 'Steer' }))

    expect(handlers.onSteer).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'two' }))
  })

  it('does not offer Steer for a head that the Worker refuses to steer', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        item('one', { canSteer: false }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()
  })

  it('does not offer Steer when the provider does not support steering', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.NONE,
      items: [
        item('one', { canSteer: true }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()
  })

  // Preemption's precondition is Worker-computed per item exactly like
  // `canSteer`, and the button takes Steer's place ONLY where steering is not
  // offered: a provider either injects into the turn or cancels it.
  it('offers Preempt on every row the Worker marks preemptable when the provider cannot steer', async () => {
    const handlers = renderQueue({
      queuedInputDispatch: QueuedInputDispatch.PREEMPT,
      items: [
        item('one', { canPreempt: true }),
        item('two', { canPreempt: true }),
        item('three', { canPreempt: false }),
      ],
    })
    expect(screen.getAllByRole('button', { name: 'Preempt' })).toHaveLength(2)
    expect(within(screen.getByTestId('queued-input-three')).queryByRole('button', { name: 'Preempt' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()

    await fireEvent.click(within(screen.getByTestId('queued-input-two')).getByRole('button', { name: 'Preempt' }))

    expect(handlers.onPreempt).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'two' }))
  })

  it('does not offer Preempt when the provider can steer', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        item('one', { canPreempt: true, canSteer: true }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Preempt' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Steer' })).toBeInTheDocument()
  })

  // The other half of "exactly one": a provider that can only cancel the turn
  // offers no Steer, even for a head the Worker also marks steerable.
  it('does not offer Steer when the provider preempts', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.PREEMPT,
      items: [
        item('one', { canPreempt: true, canSteer: true }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Preempt' })).toBeInTheDocument()
  })

  it('offers neither action when the Worker states no dispatch', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.UNSPECIFIED,
      items: [
        item('one', { canPreempt: true, canSteer: true }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Steer' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Preempt' })).not.toBeInTheDocument()
  })

  // The CLI can preempt with an input of an agent that the app offers to steer,
  // so the row states the wait for each agent.
  it.each([QueuedInputDispatch.PREEMPT, QueuedInputDispatch.STEER])('says that a preempted input waits for the compaction (dispatch %s)', (queuedInputDispatch) => {
    const { push } = renderQueue({
      queuedInputDispatch,
      items: [
        item('one', { preemptsAfterCompaction: true }),
        item('two', { canPreempt: true }),
      ],
    })
    const waiting = screen.getByTestId('queued-input-one')
    expect(waiting).toHaveTextContent('Next, waiting for the compaction to end')
    expect(waiting).not.toHaveTextContent('Queued')
    expect(within(waiting).queryByRole('button', { name: 'Preempt' })).not.toBeInTheDocument()
    expect(screen.getByTestId('queued-input-two')).toHaveTextContent('Queued')

    push([
      item('one'),
      item('two', { canPreempt: true }),
    ])
    expect(screen.getByTestId('queued-input-one')).toHaveTextContent('Queued')
    expect(screen.getByTestId('queued-input-one')).not.toHaveTextContent('compaction')
  })

  it('does not offer Preempt for a head the Worker refuses to preempt', () => {
    renderQueue({
      queuedInputDispatch: QueuedInputDispatch.PREEMPT,
      items: [
        item('one', { canPreempt: false }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Preempt' })).not.toBeInTheDocument()
  })

  it('offers Retry for a failed head', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.FAILED, error: 'offline' }),
      ],
    })
    expect(screen.getByText('offline')).toBeInTheDocument()
    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(handlers.onRetry).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }), false)
  })

  it('does not offer Retry while the failed head is edited', () => {
    renderQueue({
      items: [
        item('one', { state: AgentInputState.FAILED, editOwnerClientId: 'client-a' }),
      ],
    })
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
  })

  it('marks a delivery-uncertain retry as requiring confirmation', async () => {
    const handlers = renderQueue({
      items: [
        item('one', { state: AgentInputState.DELIVERY_UNCERTAIN }),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(handlers.onRetry).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }), true)
  })

  it('keeps the first Delete click from deleting', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    expect(handlers.onDelete).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Delete' })).not.toBeInTheDocument()
  })

  it('deletes on the second Delete click', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await fireEvent.click(screen.getByRole('button', { name: 'Confirm Delete?' }))
    expect(handlers.onDelete).toHaveBeenCalledWith(expect.objectContaining({ id: 'one' }))
  })

  it('arms Delete as an outline, never as a filled danger button', async () => {
    renderQueue({
      items: [
        item('one'),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    const armed = screen.getByRole('button', { name: 'Confirm Delete?' })
    // `data-variant` alone paints a filled danger background. Keeping the
    // `outline` class is what reduces it to a danger BORDER, so the pair is
    // the contract, not either half.
    expect(armed).toHaveAttribute('data-variant', 'danger')
    expect(armed.classList.contains('outline')).toBe(true)
  })

  it('disarms Delete when the button loses focus', async () => {
    const handlers = renderQueue({
      items: [
        item('one'),
      ],
    })
    await fireEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await fireEvent.blur(screen.getByRole('button', { name: 'Confirm Delete?' }))
    await new Promise(resolve => setTimeout(resolve, 0))
    expect(screen.getByRole('button', { name: 'Delete' })).toBeInTheDocument()
    expect(handlers.onDelete).not.toHaveBeenCalled()
  })

  it('gives every row action a name although the row renders no button text', () => {
    renderQueue({
      items: [
        item('one'),
        item('two'),
      ],
      queuedInputDispatch: QueuedInputDispatch.STEER,
    })
    const first = screen.getByTestId('queued-input-one')
    for (const name of [
      'Move Up',
      'Move Down',
      'Edit',
      'Delete',
    ]) {
      // `getByRole` throws when the name matches nothing, so the lookup itself
      // proves the aria-label. The icon needs its own assertion: an EMPTY
      // button has no text content either, so the text check alone passes for a
      // square with nothing drawn in it.
      const button = within(first).getByRole('button', { name })
      expect(button.textContent).toBe('')
      expect(button.querySelector('svg')).not.toBeNull()
    }
  })

  it('puts Steer last, as the one action that keeps a visible label', () => {
    renderQueue({
      items: [
        item('one', { canSteer: true }),
        item('two'),
      ],
      queuedInputDispatch: QueuedInputDispatch.STEER,
    })
    const first = screen.getByTestId('queued-input-one')
    const buttons = within(first).getAllByRole('button')
    const steer = within(first).getByRole('button', { name: 'Steer' })
    expect(buttons[buttons.length - 1]).toBe(steer)
    expect(steer).toHaveTextContent('Steer')
  })
})

// Scheduled rows: each shows its own type and its full local timestamp, an
// immediate row shows no schedule, and a row with no legal destination in its
// reorder segment offers no drag grip or arrow.
describe('AgentInputQueue scheduled rows', () => {
  const group = '2030-01-01T09:00:00.000Z'

  it('labels each automatic retry kind and its own scheduled timestamp', () => {
    renderQueue({
      items: [
        item('usage', {
          kind: AgentInputKind.AUTO_RETRY_USAGE_LIMIT,
          scheduledAt: group,
          reorderSegment: 2,
        }),
        item('server', {
          kind: AgentInputKind.AUTO_RETRY_SERVER_ERROR,
          scheduledAt: '2030-01-01T10:30:00.000Z',
          reorderSegment: 3,
        }),
      ],
    })
    const usage = screen.getByTestId('queued-input-usage')
    expect(usage).toHaveTextContent('Auto-retry (usage limit)')
    expect(usage).toHaveTextContent('Scheduled for')
    expect(usage.textContent).toMatch(/1\/1\/2030/)
    const server = screen.getByTestId('queued-input-server')
    expect(server).toHaveTextContent('Auto-retry (server error)')
    expect(server.textContent).toMatch(/1\/1\/2030/)
  })

  it('shows no schedule text on an immediate row', () => {
    renderQueue({
      items: [
        item('now'),
      ],
    })
    expect(screen.getByTestId('queued-input-now')).not.toHaveTextContent('Scheduled for')
  })

  it('renders an unreadable timestamp as no schedule rather than Invalid Date', () => {
    renderQueue({
      items: [
        item('broken', { scheduledAt: 'not-a-time', reorderSegment: 2 }),
      ],
    })
    const row = screen.getByTestId('queued-input-broken')
    expect(row).not.toHaveTextContent('Scheduled for')
    expect(row).not.toHaveTextContent('Invalid Date')
  })

  it('keeps the schedule text on a past-due row that still waits', () => {
    const past = '2020-01-01T00:00:00.000Z'
    renderQueue({
      items: [
        item('waiting', { scheduledAt: past }),
      ],
    })
    expect(screen.getByTestId('queued-input-waiting')).toHaveTextContent('Scheduled for')
  })

  it('hides the drag grip and disables the arrows of a row with no compatible destination', () => {
    renderQueue({
      items: [
        item('only-immediate'),
        item('future', { scheduledAt: group, reorderSegment: 2 }),
      ],
    })
    const only = screen.getByTestId('queued-input-only-immediate')
    // Two rows exist, but they belong to different reorder groups, so neither
    // has a legal destination: an inert grip, and both arrows disabled.
    expect(within(only).getByTestId('queue-drag-handle-only-immediate').className).toContain('dragHandleInert')
    expect((within(only).getByRole('button', { name: 'Move Up' }) as HTMLButtonElement).disabled).toBe(true)
    expect((within(only).getByRole('button', { name: 'Move Down' }) as HTMLButtonElement).disabled).toBe(true)
    const future = screen.getByTestId('queued-input-future')
    expect(within(future).getByTestId('queue-drag-handle-future').className).toContain('dragHandleInert')
    expect((within(future).getByRole('button', { name: 'Move Up' }) as HTMLButtonElement).disabled).toBe(true)
    expect((within(future).getByRole('button', { name: 'Move Down' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('moves the first row down to the end of its segment when a locked row follows the segment', () => {
    const handlers = renderQueue({
      items: [
        item('a'),
        item('b'),
        item('sending', { state: AgentInputState.DISPATCHING }),
      ],
    })
    const first = screen.getByTestId('queued-input-a')
    expect(within(first).getByTestId('queue-drag-handle-a').className).not.toContain('dragHandleInert')
    const moveDown = within(first).getByRole('button', { name: 'Move Down' }) as HTMLButtonElement
    expect(moveDown.disabled).toBe(false)
    fireEvent.click(moveDown)
    // The empty id is the segment end, which the Worker resolves before the
    // locked row. Naming the locked row would be refused.
    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'a' }), '')
  })

  it('moves rows that share one scheduled instant', () => {
    const handlers = renderQueue({
      items: [
        item('a', { scheduledAt: group, reorderSegment: 2 }),
        item('b', { scheduledAt: group, reorderSegment: 2 }),
      ],
    })
    fireEvent.click(within(screen.getByTestId('queued-input-b')).getByRole('button', { name: 'Move Up' }))
    expect(handlers.onMove).toHaveBeenCalledWith(
      expect.objectContaining({ id: 'b' }),
      'a',
    )
  })
})

// A message that another agent sent states its sender in place of its kind, and
// the user cannot edit it: its text is the other agent's, and the agent reads it
// under that agent's name.
describe('AgentInputQueue a message from another agent', () => {
  // The refusal that the Worker states for an agent message, as it states it.
  const workerRefusal = 'an agent wrote this message, so it cannot be edited; delete it and send your own'
  const fromAgent = (id: string, overrides: MessageInitShape<typeof QueuedAgentInputSchema> = {}) => item(id, {
    kind: AgentInputKind.AGENT_MESSAGE,
    text: 'Run the tests',
    sender: create(AgentMessageSenderSchema, { tabId: 'sender-tab', provider: AgentProvider.CLAUDE_CODE }),
    editRefusal: workerRefusal,
    ...overrides,
  })

  it('states the title of the sending tab and its provider', () => {
    renderQueue({
      items: [
        fromAgent('agent'),
        item('user'),
      ],
      tabTitle: id => (id === 'sender-tab'
        ? 'Fix flaky spec'
        : undefined),
    })
    const sender = screen.getByTestId('queue-sender-agent')
    expect(sender).toHaveTextContent('Message from Fix flaky spec (Claude Code)')
    expect(sender.querySelector('svg')).not.toBeNull()
    expect(screen.getByTestId('queued-input-agent')).toHaveTextContent('Message from Fix flaky spec (Claude Code) · Queued')
    expect(screen.queryByTestId('queue-sender-user')).toBeNull()
    expect(screen.getByTestId('queued-input-user')).toHaveTextContent('Message · Queued')
  })

  it('states the Automation for its own input, and the user can edit it', () => {
    renderQueue({ items: [item('run', { kind: AgentInputKind.AUTOMATION })] })
    expect(screen.getByTestId('queued-input-run')).toHaveTextContent('Automation · Queued')
    expect(screen.queryByTestId('queue-sender-run')).toBeNull()
  })

  it('states the tab id when the browser holds no title for the sender', () => {
    renderQueue({
      items: [
        fromAgent('agent'),
      ],
    })
    expect(screen.getByTestId('queue-sender-agent')).toHaveTextContent('Message from sender-tab (Claude Code)')
  })

  it('offers no edit, and states the reason that the Worker gives', async () => {
    const handlers = renderQueue({
      items: [
        fromAgent('agent'),
        item('user'),
      ],
    })
    const row = within(screen.getByTestId('queued-input-agent'))
    expect(row.queryByRole('button', { name: 'Edit' })).not.toBeInTheDocument()
    const refused = row.getByRole('button', { name: 'An agent wrote this message, so it cannot be edited; delete it and send your own' })
    expect(refused).toBeDisabled()
    await fireEvent.click(refused)
    expect(handlers.onEdit).not.toHaveBeenCalled()
    expect(within(screen.getByTestId('queued-input-user')).getByRole('button', { name: 'Edit' })).toBeEnabled()
  })

  // The Worker decides which item refuses an edit; the kind decides nothing
  // here, so a rule that the Worker drops reaches the browser at once.
  it('offers the edit of any item whose snapshot states no refusal', () => {
    renderQueue({
      items: [
        fromAgent('agent', { editRefusal: '' }),
        item('refused', { editRefusal: 'the item cannot be edited' }),
      ],
    })
    expect(within(screen.getByTestId('queued-input-agent')).getByRole('button', { name: 'Edit' })).toBeEnabled()
    expect(within(screen.getByTestId('queued-input-refused')).getByRole('button', { name: 'The item cannot be edited' })).toBeDisabled()
  })

  it('keeps the other actions that manage the queue', async () => {
    const handlers = renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        item('user'),
        fromAgent('agent'),
      ],
    })
    const row = within(screen.getByTestId('queued-input-agent'))
    await fireEvent.click(row.getByRole('button', { name: 'Move Up' }))
    expect(handlers.onMove).toHaveBeenCalledWith(expect.objectContaining({ id: 'agent' }), 'user')
    expect(row.getByRole('button', { name: 'Delete' })).toBeEnabled()
  })

  it('offers Steer for an agent message that the Worker marks steerable', async () => {
    const handlers = renderQueue({
      queuedInputDispatch: QueuedInputDispatch.STEER,
      items: [
        fromAgent('agent', { canSteer: true }),
      ],
    })
    await fireEvent.click(within(screen.getByTestId('queued-input-agent')).getByRole('button', { name: 'Steer' }))
    expect(handlers.onSteer).toHaveBeenCalledWith(expect.objectContaining({ id: 'agent' }))
  })
})

describe('AgentInputQueue held-back rows', () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  /** The reveal time of a row that the queue store holds back from now for `delayMs`. */
  const revealIn = (delayMs = IMMEDIATE_INPUT_REVEAL_DELAY_MS) => performance.now() + delayMs

  /** Render a queue whose reveal times the test sets. `push` delivers a snapshot, as an `inputQueueChanged` event does. */
  function renderWithRevealTimes(items: ReturnType<typeof item>[], revealTimes: Map<string, number>) {
    const [snapshot, setSnapshot] = createSignal(snapshotOf(items))
    const rendered = render(() => (
      <AgentInputQueue
        snapshot={snapshot()}
        clientId="client-a"
        queuedInputDispatch={QueuedInputDispatch.NONE}
        revealTimeOf={inputId => revealTimes.get(inputId)}
        onEdit={vi.fn()}
        onCancelEdit={vi.fn()}
        onDelete={vi.fn()}
        onMove={vi.fn()}
        onRetry={vi.fn()}
        onSteer={vi.fn()}
        onPreempt={vi.fn()}
      />
    ))
    return {
      push: (next: ReturnType<typeof item>[]) => setSnapshot(snapshotOf(next)),
      unmount: rendered.unmount,
    }
  }

  it('opens no panel for a held-back row until its reveal time', () => {
    renderWithRevealTimes([
      item('sent'),
    ], new Map([
      [
        'sent',
        revealIn(),
      ],
    ]))
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()

    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS - 1)
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()

    vi.advanceTimersByTime(1)
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })

  it('never shows a held-back row that leaves the queue before its reveal time', () => {
    const queue = renderWithRevealTimes([
      item('sent'),
    ], new Map([
      [
        'sent',
        revealIn(),
      ],
    ]))
    vi.advanceTimersByTime(20)
    queue.push([
      item('sent', { state: AgentInputState.DISPATCHING }),
    ])
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()

    vi.advanceTimersByTime(30)
    queue.push([])
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
  })

  it('shows a slow delivery at its reveal time, in the state that it reached', () => {
    const queue = renderWithRevealTimes([
      item('slow'),
    ], new Map([
      [
        'slow',
        revealIn(),
      ],
    ]))
    vi.advanceTimersByTime(40)
    queue.push([
      item('slow', { state: AgentInputState.DISPATCHING }),
    ])

    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS - 40)
    expect(within(screen.getByTestId('queued-input-slow')).getByText(/Sending/)).toBeInTheDocument()
  })

  it('shows at once a row with no reveal time, beside a row that it holds back', () => {
    renderWithRevealTimes([
      item('waiting'),
      item('sent', { reorderSegment: 2 }),
    ], new Map([
      [
        'sent',
        revealIn(),
      ],
    ]))
    expect(screen.getByTestId('queued-input-waiting')).toBeInTheDocument()
    expect(screen.queryByTestId('queued-input-sent')).toBeNull()

    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })

  it('reveals two held-back rows each at its own time', () => {
    const revealTimes = new Map([
      [
        'first',
        revealIn(),
      ],
    ])
    const queue = renderWithRevealTimes([
      item('first'),
    ], revealTimes)
    vi.advanceTimersByTime(200)
    revealTimes.set('second', revealIn())
    queue.push([
      item('first'),
      item('second', { reorderSegment: 2 }),
    ])

    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS - 200)
    expect(screen.getByTestId('queued-input-first')).toBeInTheDocument()
    expect(screen.queryByTestId('queued-input-second')).toBeNull()

    vi.advanceTimersByTime(200)
    expect(screen.getByTestId('queued-input-second')).toBeInTheDocument()
  })

  it('leaves no timer behind when it unmounts with a row held back', () => {
    const queue = renderWithRevealTimes([
      item('sent'),
    ], new Map([
      [
        'sent',
        revealIn(),
      ],
    ]))
    expect(vi.getTimerCount()).toBe(1)
    queue.unmount()
    expect(vi.getTimerCount()).toBe(0)
  })
})

describe('AgentInputQueue with the queue store', () => {
  const AGENT = 'agent-1'
  const FUTURE = '2099-01-01T00:00:00Z'

  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout', 'performance'],
    })
  })
  afterEach(() => {
    vi.useRealTimers()
  })

  /**
   * Render the panel of one agent from a real queue store. `apply` delivers the next snapshot, as the
   * Worker does: the watch of the agent replays the queue first, and every change sends a new snapshot.
   */
  function renderFromStore(queuedInputDispatch = QueuedInputDispatch.NONE) {
    const store = createAgentInputQueueStore()
    const handlers = {
    }
    let revision = 0n
    render(() => (
      <AgentInputQueue
        {...(store.get(AGENT) !== undefined
          ? {
              snapshot: store.get(AGENT)!,
            }
          : {})}
        clientId="client-a"
        queuedInputDispatch={queuedInputDispatch}
        revealTimeOf={inputId => store.revealTime(AGENT, inputId)}
        onEdit={vi.fn()}
        onCancelEdit={vi.fn()}
        onDelete={vi.fn()}
        onMove={vi.fn()}
        onRetry={vi.fn()}
        onSteer={vi.fn()}
        onPreempt={vi.fn()}
        {...handlers}
      />
    ))
    return {
      ...handlers,
      apply: (items: ReturnType<typeof item>[], fields: MessageInitShape<typeof AgentInputQueueSnapshotSchema> = {}) => {
        revision += 1n
        store.apply(AGENT, create(AgentInputQueueSnapshotSchema, { ...fields, revision, items }))
      },
    }
  }

  it('shows at once a row of the first snapshot that waits, as a queue does that waited before the page loaded', () => {
    const queue = renderFromStore()
    queue.apply([
      item('waited'),
    ])
    expect(screen.getByTestId('queued-input-waited')).toBeInTheDocument()
  })

  it('holds back the row of a message that the user sends before the first snapshot arrives', () => {
    const queue = renderFromStore()
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
    queue.apply([])
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
  })

  it('holds back the row of a message that an idle agent takes at once', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })

  // The Worker steers the answer into the turn that asked the question by itself. Its row would show
  // and leave the queue again within milliseconds, and a Steer from the row would race the Worker.
  it('holds back a question answer that the Worker steers into the running turn, and offers no Steer on it', () => {
    const queue = renderFromStore(QueuedInputDispatch.STEER)
    const turn = { activeTurn: true, activeTurnSteerable: true }
    queue.apply([], turn)
    queue.apply([
      item('answer', { kind: AgentInputKind.QUESTION_ANSWER, canSteer: true, dispatchesNow: true }),
    ], turn)
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(within(screen.getByTestId('queued-input-answer')).queryByRole('button', { name: 'Steer' })).toBeNull()
  })

  it('shows at once a row that the Worker offers to steer, as it does for an agent that runs background work', () => {
    const queue = renderFromStore(QueuedInputDispatch.STEER)
    queue.apply([])
    queue.apply([
      item('sent', { canSteer: true }),
    ])
    expect(within(screen.getByTestId('queued-input-sent')).getByRole('button', { name: 'Steer' })).toBeInTheDocument()
  })

  it('shows at once a row that the Worker offers to preempt', () => {
    const queue = renderFromStore(QueuedInputDispatch.PREEMPT)
    queue.apply([])
    queue.apply([
      item('sent', { canPreempt: true }),
    ])
    expect(within(screen.getByTestId('queued-input-sent')).getByRole('button', { name: 'Preempt' })).toBeInTheDocument()
  })

  it('shows at once a second input that arrives in the reorder segment of a waiting one, and the waiting one too', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('first', { dispatchesNow: true }),
    ])
    queue.apply([
      item('first', { dispatchesNow: true }),
      item('second'),
    ])
    expect(screen.getByTestId('queued-input-first')).toBeInTheDocument()
    expect(screen.getByTestId('queued-input-second')).toBeInTheDocument()
    expect(within(screen.getByTestId('queued-input-first')).getByRole('button', { name: 'Move Down' })).toBeEnabled()
  })

  it('shows a held-back row at once when a turn starts while the row still waits', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    queue.apply([
      item('sent'),
    ], { activeTurn: true })
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })

  it('keeps hiding the row when its own dispatch starts the turn', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    queue.apply([
      item('sent', { state: AgentInputState.DISPATCHING }),
    ], { activeTurn: true })
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
    queue.apply([], { activeTurn: true })
    vi.advanceTimersByTime(IMMEDIATE_INPUT_REVEAL_DELAY_MS)
    expect(screen.queryByTestId('agent-input-queue')).toBeNull()
  })

  it('shows a held-back row at once when the queue pauses', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    queue.apply([
      item('sent'),
    ], { pauseReason: AgentInputQueuePauseReason.MANUAL })
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })

  it('shows at once a row that waits for a login recovery, without a duplicate recovery action', () => {
    const recovery = create(AgentInputProcessRecoverySchema, {
      outputGeneration: 1n,
      agentSessionId: 'session-1',
      agentProvider: AgentProvider.CODEX,
      processInstanceId: 'process-1',
    })
    const queue = renderFromStore()
    queue.apply([
      item('later', { scheduledAt: FUTURE, reorderSegment: 2 }),
    ], { processRecovery: recovery })
    queue.apply([
      item('sent'),
      item('later', { scheduledAt: FUTURE, reorderSegment: 2 }),
    ], { processRecovery: recovery })
    expect(within(screen.getByTestId('queued-input-sent')).queryByRole('button', { name: 'Recover Login' })).toBeNull()
    expect(within(screen.getByTestId('queued-input-later')).queryByRole('button', { name: 'Recover Login' })).toBeNull()
    queue.apply([
      item('sent', { error: 'Held for login' }),
    ], { pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY })
    expect(screen.getByText('Held for login').closest('details')).toHaveProperty('open', false)
    queue.apply([
      item('sent', { state: AgentInputState.DELIVERY_UNCERTAIN, error: 'Unknown receipt' }),
    ], { pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY })
    expect(screen.getByText('Unknown receipt').closest('details')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
  })

  it('keeps showing a scheduled row whose schedule an edit clears', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('later', { scheduledAt: FUTURE }),
    ])
    expect(screen.getByTestId('queued-input-later')).toBeInTheDocument()
    queue.apply([
      item('later', { dispatchesNow: true }),
    ])
    expect(screen.getByTestId('queued-input-later')).toBeInTheDocument()
  })

  it('shows a held-back row at once when it fails, and keeps it after a retry', () => {
    const queue = renderFromStore()
    queue.apply([])
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    queue.apply([
      item('sent', { state: AgentInputState.FAILED }),
    ])
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
    queue.apply([
      item('sent', { dispatchesNow: true }),
    ])
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })
})

describe('AgentInputQueue reveal clock', () => {
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('reveals a held-back row whose reveal time passes between two reads of the clock', () => {
    // The clock advances by one millisecond at each read, as a busy page does between two
    // computations that read it. Only the timers are fake, so the clock stays this mock.
    vi.useFakeTimers({
      toFake: ['setTimeout', 'clearTimeout'],
    })
    let now = 1000
    vi.spyOn(performance, 'now').mockImplementation(() => now++)
    const store = createAgentInputQueueStore()
    store.apply('agent-1', create(AgentInputQueueSnapshotSchema, { revision: 1n }))
    store.apply('agent-1', create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      items: [
        item('sent', { dispatchesNow: true }),
      ],
    }))
    // The next read of the clock lands one millisecond before the reveal time.
    now = store.revealTime('agent-1', 'sent')! - 1
    render(() => (
      <AgentInputQueue
        snapshot={store.get('agent-1')!}
        clientId="client-a"
        queuedInputDispatch={QueuedInputDispatch.NONE}
        revealTimeOf={inputId => store.revealTime('agent-1', inputId)}
        onEdit={vi.fn()}
        onCancelEdit={vi.fn()}
        onDelete={vi.fn()}
        onMove={vi.fn()}
        onRetry={vi.fn()}
        onSteer={vi.fn()}
        onPreempt={vi.fn()}
      />
    ))
    vi.advanceTimersByTime(10)
    expect(screen.getByTestId('queued-input-sent')).toBeInTheDocument()
  })
})

describe('AgentInputQueue message preview tooltip', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    _resetMarkdownCache()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  // The E2E helpers find the rows through the `queued-input-` prefix.
  it('gives the row prefix to the rows alone', () => {
    renderQueue({
      items: [
        item('first', { text: 'First' }),
        item('second', { text: 'Second' }),
      ],
    })
    expect(screen.getAllByTestId(/^queued-input-/).map(element => element.getAttribute('data-testid'))).toEqual([
      'queued-input-first',
      'queued-input-second',
    ])
  })

  it('shows a truncated Markdown tooltip when a queued message is clipped or spans multiple lines', async () => {
    const longSingleLine = `**${'x'.repeat(240)}**`
    renderQueue({
      items: [
        item('short', { text: 'Short follow-up' }),
        item('long', { text: longSingleLine }),
        item('multi', { text: 'First `line`\n\nSecond **line**\n\n- Third item' }),
        item('att', { text: '' }),
      ],
    })

    const shortLabel = screen.getByTestId('queue-preview-short')
    stubFitting(shortLabel)
    expect(hoverForTooltip(shortLabel)).toBeNull()
    unhoverTooltip(shortLabel)

    const longLabel = screen.getByTestId('queue-preview-long')
    expect(longLabel.querySelector('strong')?.textContent).toBe(`${'x'.repeat(198)}…`)
    stubClipped(longLabel)
    const longTooltip = hoverForTooltip(longLabel)
    expect(longTooltip).not.toBeNull()
    await settleWorkerReplies()
    expect(longTooltip?.querySelector('strong')?.textContent).toBe(`${'x'.repeat(198)}…`)
    unhoverTooltip(longLabel)

    const multiLabel = screen.getByTestId('queue-preview-multi')
    expect(multiLabel.textContent).toBe('First line')
    expect(multiLabel.querySelector('code')?.textContent).toBe('line')
    stubFitting(multiLabel)
    const multiTooltip = hoverForTooltip(multiLabel)
    expect(multiTooltip).not.toBeNull()
    await settleWorkerReplies()
    expect(multiTooltip?.textContent).toContain('First line')
    expect(multiTooltip?.querySelector('strong')?.textContent).toBe('line')
    expect(multiTooltip?.querySelector('li')?.textContent).toBe('Third item')
    unhoverTooltip(multiLabel)

    const attLabel = screen.getByTestId('queue-preview-att')
    expect(attLabel.textContent).toBe('(attachments only)')
    stubFitting(attLabel)
    expect(hoverForTooltip(attLabel)).toBeNull()
    unhoverTooltip(attLabel)
    stubClipped(attLabel)
    expect(hoverForTooltip(attLabel)?.textContent).toBe('(attachments only)')
    unhoverTooltip(attLabel)
  })
})
